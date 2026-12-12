package security

import (
	"context"
	"net"
	"testing"
)

func TestIsBlockedIP(t *testing.T) {
	tests := []struct {
		name    string
		ip      string
		blocked bool
	}{
		{"ipv4 loopback", "127.0.0.1", true},
		{"ipv6 loopback", "::1", true},
		{"rfc1918 10/8", "10.0.0.5", true},
		{"rfc1918 172.16/12", "172.16.10.20", true},
		{"rfc1918 192.168/16", "192.168.1.1", true},
		{"aws imds metadata", "169.254.169.254", true},
		{"cgnat", "100.64.0.1", true},
		{"ipv4-mapped ipv6 loopback", "::ffff:127.0.0.1", true},
		{"ipv4-mapped ipv6 metadata", "::ffff:169.254.169.254", true},
		{"ipv6 ula", "fd12:3456:789a::1", true},
		{"unspecified", "0.0.0.0", true},
		{"public cloudflare dns", "1.1.1.1", false},
		{"public google dns", "8.8.8.8", false},
		{"public ipv6", "2606:4700:4700::1111", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ip := net.ParseIP(tc.ip)
			if got := IsBlockedIP(ip); got != tc.blocked {
				t.Fatalf("IsBlockedIP(%s) = %v, want %v", tc.ip, got, tc.blocked)
			}
		})
	}
}

func TestValidateTargetURL(t *testing.T) {
	tests := []struct {
		name    string
		rawURL  string
		wantErr bool
	}{
		{"empty", "", true},
		{"ftp scheme", "ftp://example.com/hook", true},
		{"file scheme", "file:///etc/passwd", true},
		{"localhost", "http://localhost:8080/hook", true},
		{"subdomain localhost", "https://api.localhost/hook", true},
		{"loopback ip", "http://127.0.0.1/hook", true},
		{"metadata ip", "http://169.254.169.254/latest/meta-data/", true},
		{"private ip", "http://10.0.0.1/internal", true},
		{"public ip literal", "https://1.1.1.1/webhook", false},
	}

	ctx := context.Background()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTargetURL(ctx, tc.rawURL)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateTargetURL(%q) err = %v, wantErr = %v", tc.rawURL, err, tc.wantErr)
			}
		})
	}
}
