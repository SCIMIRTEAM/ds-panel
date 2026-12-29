package payments

import (
	"crypto/rand"
	"errors"
	"testing"
	"time"
)

func testSecret(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDemoProviderProductionGate(t *testing.T) {
	reg := Registry{
		Environment: "production",
		Providers:   map[string]Provider{DemoPluginID: &DemoProvider{Environment: "production"}},
	}
	if _, err := reg.Get(DemoPluginID); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden in production, got %v", err)
	}
	p := &DemoProvider{Environment: "production"}
	if _, err := p.CreateCheckout(t.Context(), PaymentIntent{}); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden on CreateCheckout, got %v", err)
	}
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{}); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden on VerifyCallback, got %v", err)
	}
	if _, err := p.QueryPayment(t.Context(), PaymentRef{}); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden on QueryPayment, got %v", err)
	}
	if _, err := p.Refund(t.Context(), RefundIntent{}); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden on Refund, got %v", err)
	}
	if _, err := p.QueryRefund(t.Context(), RefundRef{}); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden on QueryRefund, got %v", err)
	}
}

func TestDemoProviderVerifyCallbackSignatureAndSkew(t *testing.T) {
	secret := testSecret(t)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	p := &DemoProvider{Environment: "demo"}

	raw, headers, err := BuildDemoCallbackBytes(secret, now, demoCallbackPayload{
		EventKind:   "payment",
		EventKey:    "ev-1",
		AccountRef:  "demo-merchant-1",
		AttemptRef:  "PA123456",
		ProviderTxn: "DTXN-999",
		AmountMinor: "8000",
		Currency:    "CNY",
		Status:      "paid",
		OccurredAt:  now.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}

	notice, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		ChannelID:  "ch-1",
		AccountRef: "demo-merchant-1",
		RawBody:    raw,
		Headers:    headers,
		Now:        now.Add(2 * time.Minute),
		Secret:     secret,
	})
	if err != nil {
		t.Fatalf("valid callback rejected: %v", err)
	}
	if notice.EventKey != "ev-1" || notice.AmountMinor != 8000 || notice.Currency != "CNY" || notice.ProviderTxn != "DTXN-999" {
		t.Fatalf("unexpected verified notice: %+v", notice)
	}

	// Tampered body must fail HMAC verification.
	tampered := append([]byte(nil), raw...)
	tampered[len(tampered)-2] ^= 0x01
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		RawBody: tampered, Headers: headers, Now: now, Secret: secret,
	}); !errors.Is(err, ErrCallbackSignature) {
		t.Fatalf("tampered payload accepted: %v", err)
	}

	// Wrong secret must fail.
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		RawBody: raw, Headers: headers, Now: now, Secret: testSecret(t),
	}); !errors.Is(err, ErrCallbackSignature) {
		t.Fatalf("wrong secret accepted: %v", err)
	}

	// Expired timestamp (>5m skew) must fail with ErrCallbackExpired.
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		RawBody: raw, Headers: headers, Now: now.Add(6 * time.Minute), Secret: secret,
	}); !errors.Is(err, ErrCallbackExpired) {
		t.Fatalf("expired callback accepted: %v", err)
	}

	// Float / non-integer amount string must fail.
	floatBody := []byte(`{"eventKind":"payment","eventKey":"ev-2","accountRef":"demo-merchant-1","attemptRef":"PA1","providerTxn":"T1","amountMinor":"80.00","currency":"CNY","status":"paid"}`)
	tsH, sigH := SignDemoCallback(secret, now, floatBody)
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		RawBody: floatBody, Headers: map[string]string{HeaderTimestamp: tsH, HeaderSignature: sigH}, Now: now, Secret: secret,
	}); !errors.Is(err, ErrCallbackPayload) {
		t.Fatalf("float amount accepted: %v", err)
	}

	// Unknown JSON field must fail.
	extraBody := []byte(`{"eventKind":"payment","eventKey":"ev-3","accountRef":"demo-merchant-1","attemptRef":"PA1","providerTxn":"T1","amountMinor":"8000","currency":"CNY","status":"paid","injected":true}`)
	tsH, sigH = SignDemoCallback(secret, now, extraBody)
	if _, err := p.VerifyCallback(t.Context(), CallbackEnvelope{
		RawBody: extraBody, Headers: map[string]string{HeaderTimestamp: tsH, HeaderSignature: sigH}, Now: now, Secret: secret,
	}); !errors.Is(err, ErrCallbackPayload) {
		t.Fatalf("unknown field accepted: %v", err)
	}
}
