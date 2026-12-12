package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"webhooklens/internal/models"
)

// IsValidSignatureProvider reports whether provider is a supported signature mode.
func IsValidSignatureProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "", models.SignatureProviderNone, models.SignatureProviderCustom,
		models.SignatureProviderGitHub, models.SignatureProviderStripe, models.SignatureProviderShopify:
		return true
	default:
		return false
	}
}

// VerifySignature verifies an incoming webhook payload's HMAC-SHA256 signature
// according to the endpoint's configured provider. It returns one of:
// models.SignatureStatusValid, models.SignatureStatusInvalid, or models.SignatureStatusUnverified.
func VerifySignature(cfg *models.EndpointConfig, headers http.Header, body []byte, now time.Time) string {
	if cfg == nil {
		return models.SignatureStatusUnverified
	}
	provider := strings.ToLower(strings.TrimSpace(cfg.SignatureProvider))
	if provider == "" || provider == models.SignatureProviderNone {
		return models.SignatureStatusUnverified
	}
	if cfg.SignatureSecret == nil || *cfg.SignatureSecret == "" {
		return models.SignatureStatusUnverified
	}

	secret := []byte(*cfg.SignatureSecret)
	tolerance := time.Duration(cfg.SignatureToleranceSeconds) * time.Second
	if tolerance <= 0 {
		tolerance = 5 * time.Minute
	}

	switch provider {
	case models.SignatureProviderGitHub:
		if verifyGitHub(headers.Get("X-Hub-Signature-256"), secret, body) {
			return models.SignatureStatusValid
		}
		return models.SignatureStatusInvalid

	case models.SignatureProviderStripe:
		if verifyStripe(headers.Get("Stripe-Signature"), secret, body, now, tolerance) {
			return models.SignatureStatusValid
		}
		return models.SignatureStatusInvalid

	case models.SignatureProviderShopify:
		if verifyShopify(headers.Get("X-Shopify-Hmac-Sha256"), secret, body) {
			return models.SignatureStatusValid
		}
		return models.SignatureStatusInvalid

	case models.SignatureProviderCustom:
		headerName := strings.TrimSpace(cfg.SignatureHeader)
		if headerName == "" {
			headerName = "X-Webhook-Signature"
		}
		if verifyCustom(headers, headerName, secret, body, now, tolerance) {
			return models.SignatureStatusValid
		}
		return models.SignatureStatusInvalid

	default:
		return models.SignatureStatusUnverified
	}
}

func verifyGitHub(sigHeader string, secret, body []byte) bool {
	if !strings.HasPrefix(sigHeader, "sha256=") {
		return false
	}
	providedHex := strings.TrimPrefix(sigHeader, "sha256=")
	provided, err := hex.DecodeString(providedHex)
	if err != nil {
		return false
	}
	return hmac.Equal(computeHMACSHA256(secret, body), provided)
}

func verifyShopify(sigHeader string, secret, body []byte) bool {
	if sigHeader == "" {
		return false
	}
	provided, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigHeader))
	if err != nil {
		return false
	}
	return hmac.Equal(computeHMACSHA256(secret, body), provided)
}

func verifyStripe(sigHeader string, secret, body []byte, now time.Time, tolerance time.Duration) bool {
	if sigHeader == "" {
		return false
	}

	var timestampStr string
	var v1Sigs []string
	for _, part := range strings.Split(sigHeader, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		switch kv[0] {
		case "t":
			timestampStr = kv[1]
		case "v1":
			v1Sigs = append(v1Sigs, kv[1])
		}
	}

	if timestampStr == "" || len(v1Sigs) == 0 {
		return false
	}

	unixTS, err := strconv.ParseInt(timestampStr, 10, 64)
	if err != nil {
		return false
	}
	if !withinTolerance(time.Unix(unixTS, 0), now, tolerance) {
		return false
	}

	signedPayload := make([]byte, 0, len(timestampStr)+1+len(body))
	signedPayload = append(signedPayload, []byte(timestampStr)...)
	signedPayload = append(signedPayload, '.')
	signedPayload = append(signedPayload, body...)
	expected := computeHMACSHA256(secret, signedPayload)

	for _, sigHex := range v1Sigs {
		provided, err := hex.DecodeString(sigHex)
		if err != nil {
			continue
		}
		if hmac.Equal(expected, provided) {
			return true
		}
	}
	return false
}

func verifyCustom(headers http.Header, headerName string, secret, body []byte, now time.Time, tolerance time.Duration) bool {
	sigHeader := strings.TrimSpace(headers.Get(headerName))
	if sigHeader == "" {
		return false
	}

	// Optional replay-window timestamp check when X-Webhook-Timestamp is present
	payload := body
	if tsHeader := strings.TrimSpace(headers.Get("X-Webhook-Timestamp")); tsHeader != "" {
		unixTS, err := strconv.ParseInt(tsHeader, 10, 64)
		if err != nil || !withinTolerance(time.Unix(unixTS, 0), now, tolerance) {
			return false
		}
		payload = []byte(fmt.Sprintf("%s.%s", tsHeader, string(body)))
	}

	sigHex := strings.TrimPrefix(sigHeader, "sha256=")
	provided, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	return hmac.Equal(computeHMACSHA256(secret, payload), provided)
}

func computeHMACSHA256(secret, payload []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return mac.Sum(nil)
}

func withinTolerance(ts, now time.Time, tolerance time.Duration) bool {
	diff := math.Abs(now.Sub(ts).Seconds())
	return diff <= tolerance.Seconds()
}
