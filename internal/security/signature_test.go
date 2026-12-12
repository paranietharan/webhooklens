package security

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"testing"
	"time"

	"webhooklens/internal/models"
)

func TestVerifySignature(t *testing.T) {
	secret := "whsec_test_super_secret_key_123"
	body := []byte(`{"event":"order.paid","amount":4200}`)
	now := time.Unix(1734000000, 0).UTC()

	signHex := func(payload []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(payload)
		return hex.EncodeToString(mac.Sum(nil))
	}
	signBase64 := func(payload []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(payload)
		return base64.StdEncoding.EncodeToString(mac.Sum(nil))
	}

	stripeTS := fmt.Sprintf("%d", now.Unix())
	stripeSig := fmt.Sprintf("t=%s,v1=%s", stripeTS, signHex([]byte(stripeTS+"."+string(body))))
	expiredStripeTS := fmt.Sprintf("%d", now.Add(-10*time.Minute).Unix())
	expiredStripeSig := fmt.Sprintf("t=%s,v1=%s", expiredStripeTS, signHex([]byte(expiredStripeTS+"."+string(body))))

	tests := []struct {
		name    string
		cfg     *models.EndpointConfig
		headers http.Header
		want    string
	}{
		{
			name:    "none provider returns unverified",
			cfg:     &models.EndpointConfig{SignatureProvider: models.SignatureProviderNone},
			headers: http.Header{},
			want:    models.SignatureStatusUnverified,
		},
		{
			name: "github valid",
			cfg:  &models.EndpointConfig{SignatureProvider: models.SignatureProviderGitHub, SignatureSecret: &secret},
			headers: http.Header{
				"X-Hub-Signature-256": []string{"sha256=" + signHex(body)},
			},
			want: models.SignatureStatusValid,
		},
		{
			name: "github invalid",
			cfg:  &models.EndpointConfig{SignatureProvider: models.SignatureProviderGitHub, SignatureSecret: &secret},
			headers: http.Header{
				"X-Hub-Signature-256": []string{"sha256=deadbeef"},
			},
			want: models.SignatureStatusInvalid,
		},
		{
			name: "shopify valid",
			cfg:  &models.EndpointConfig{SignatureProvider: models.SignatureProviderShopify, SignatureSecret: &secret},
			headers: http.Header{
				"X-Shopify-Hmac-Sha256": []string{signBase64(body)},
			},
			want: models.SignatureStatusValid,
		},
		{
			name: "stripe valid within tolerance",
			cfg: &models.EndpointConfig{
				SignatureProvider:         models.SignatureProviderStripe,
				SignatureSecret:           &secret,
				SignatureToleranceSeconds: 300,
			},
			headers: http.Header{
				"Stripe-Signature": []string{stripeSig},
			},
			want: models.SignatureStatusValid,
		},
		{
			name: "stripe replay expired timestamp",
			cfg: &models.EndpointConfig{
				SignatureProvider:         models.SignatureProviderStripe,
				SignatureSecret:           &secret,
				SignatureToleranceSeconds: 300,
			},
			headers: http.Header{
				"Stripe-Signature": []string{expiredStripeSig},
			},
			want: models.SignatureStatusInvalid,
		},
		{
			name: "custom header valid with timestamp",
			cfg: &models.EndpointConfig{
				SignatureProvider:         models.SignatureProviderCustom,
				SignatureHeader:           "X-Custom-Sig",
				SignatureSecret:           &secret,
				SignatureToleranceSeconds: 300,
			},
			headers: http.Header{
				"X-Webhook-Timestamp": []string{stripeTS},
				"X-Custom-Sig":        []string{"sha256=" + signHex([]byte(stripeTS+"."+string(body)))},
			},
			want: models.SignatureStatusValid,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := VerifySignature(tc.cfg, tc.headers, body, now)
			if got != tc.want {
				t.Fatalf("VerifySignature() = %q, want %q", got, tc.want)
			}
		})
	}
}
