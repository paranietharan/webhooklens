package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var (
	ErrInvalidTargetURL = errors.New("invalid target URL")
	ErrBlockedTargetIP  = errors.New("target resolves to a blocked private, loopback, or metadata IP address")
)

var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),          // Current network
	netip.MustParsePrefix("10.0.0.0/8"),         // RFC1918 private
	netip.MustParsePrefix("100.64.0.0/10"),      // Carrier-grade NAT (RFC6598)
	netip.MustParsePrefix("127.0.0.0/8"),        // IPv4 loopback
	netip.MustParsePrefix("169.254.0.0/16"),     // Link-local & AWS/GCP/Azure IMDS (169.254.169.254)
	netip.MustParsePrefix("172.16.0.0/12"),      // RFC1918 private
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),     // RFC1918 private
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),        // Multicast
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved / broadcast
	netip.MustParsePrefix("::/128"),             // IPv6 unspecified
	netip.MustParsePrefix("::1/128"),            // IPv6 loopback
	netip.MustParsePrefix("fc00::/7"),           // IPv6 unique local (ULA)
	netip.MustParsePrefix("fe80::/10"),          // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),           // IPv6 multicast
	netip.MustParsePrefix("2001:db8::/32"),      // IPv6 documentation
}

// IsBlockedIP reports whether ip falls into any private, loopback, link-local,
// cloud metadata, multicast, or otherwise non-routable address range.
func IsBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	// Unmap IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1) so IPv4 rules apply.
	addr = addr.Unmap()

	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return true
	}

	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// ValidateTargetURL validates scheme, hostname, and resolves DNS to ensure the
// target URL does not point to private, loopback, or cloud metadata addresses.
func ValidateTargetURL(ctx context.Context, rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return fmt.Errorf("%w: URL is required", ErrInvalidTargetURL)
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidTargetURL, err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: only http and https schemes are allowed", ErrInvalidTargetURL)
	}

	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("%w: hostname is required", ErrInvalidTargetURL)
	}

	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return ErrBlockedTargetIP
	}

	if ip := net.ParseIP(host); ip != nil {
		if IsBlockedIP(ip) {
			return ErrBlockedTargetIP
		}
		return nil
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	ips, err := net.DefaultResolver.LookupIPAddr(lookupCtx, host)
	if err != nil {
		return fmt.Errorf("%w: failed to resolve host %q: %v", ErrInvalidTargetURL, host, err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("%w: host %q resolved to no IP addresses", ErrInvalidTargetURL, host)
	}

	for _, ipAddr := range ips {
		if IsBlockedIP(ipAddr.IP) {
			return ErrBlockedTargetIP
		}
	}
	return nil
}

var sharedSafeTransport = newSafeTransport()

func newSafeTransport() *http.Transport {
	dialer := &net.Dialer{
		Timeout:   5 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, c syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrBlockedTargetIP, err)
			}
			ip := net.ParseIP(host)
			if IsBlockedIP(ip) {
				return fmt.Errorf("%w: %s", ErrBlockedTargetIP, host)
			}
			return nil
		},
	}

	return &http.Transport{
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   20,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// NewSafeHTTPClient creates an http.Client sharing a single SSRF-hardened http.Transport
// (avoiding per-request connection pool leaks) and validating every redirect target.
func NewSafeHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: sharedSafeTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return ValidateTargetURL(req.Context(), req.URL.String())
		},
	}
}

// CopyCapturedHeaders copies non-hop-by-hop, non-redacted headers from a captured
// webhook's JSON header map onto an outbound HTTP request.
func CopyCapturedHeaders(dst http.Header, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return
	}
	skip := map[string]bool{
		"host":              true,
		"content-length":    true,
		"connection":        true,
		"transfer-encoding": true,
		"accept-encoding":   true,
	}
	for k, v := range parsed {
		if skip[strings.ToLower(k)] {
			continue
		}
		switch val := v.(type) {
		case string:
			if val != "[REDACTED]" {
				dst.Set(k, val)
			}
		case []any:
			for _, item := range val {
				if s, ok := item.(string); ok && s != "[REDACTED]" {
					dst.Add(k, s)
				}
			}
		}
	}
}
