package payments

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	HeaderSignature = "x-ds-signature"
	HeaderTimestamp = "x-ds-timestamp"
)

var currencyCodePattern = regexp.MustCompile(`^[A-Z]{3}$`)

// DemoProvider implements the Stage 09 demo-only payment provider
// ("demo-checkout"). It persists sessions and refunds in PostgreSQL so active
// queries and restart recovery work deterministically without external network
// calls. It strictly refuses to run outside environment="demo".
type DemoProvider struct {
	DB          *sql.DB
	Environment string
}

func (d *DemoProvider) PluginID() string { return DemoPluginID }

func (d *DemoProvider) guardDemo() error {
	if d == nil || d.Environment != "demo" {
		return ErrDemoForbidden
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

// SignDemoCallback produces the authentic HMAC-SHA256 signature and Unix
// timestamp headers over the exact raw callback payload.
func SignDemoCallback(secret []byte, ts time.Time, rawBody []byte) (timestamp, signature string) {
	tsStr := strconv.FormatInt(ts.UTC().Unix(), 10)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	return tsStr, "v1=" + hex.EncodeToString(mac.Sum(nil))
}

type demoCallbackPayload struct {
	EventKind   string `json:"eventKind"`
	EventKey    string `json:"eventKey"`
	AccountRef  string `json:"accountRef"`
	AttemptRef  string `json:"attemptRef,omitempty"`
	ProviderTxn string `json:"providerTxn,omitempty"`
	RefundNo    string `json:"refundNo,omitempty"`
	RemoteRef   string `json:"remoteRef,omitempty"`
	AmountMinor string `json:"amountMinor"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	OccurredAt  string `json:"occurredAt,omitempty"`
	FailureCode string `json:"failureCode,omitempty"`
}

func (d *DemoProvider) CreateCheckout(ctx context.Context, in PaymentIntent) (CheckoutResult, error) {
	if err := d.guardDemo(); err != nil {
		return CheckoutResult{}, err
	}
	if d.DB == nil {
		return CheckoutResult{}, errors.New("demo provider database unavailable")
	}
	if in.AttemptRef == "" || in.OrderID == "" || in.ChannelID == "" || in.AmountMinor <= 0 || !currencyCodePattern.MatchString(in.Currency) {
		return CheckoutResult{}, invalid
	}
	providerTxn := "DTXN-" + randomHex(12)
	expires := in.ExpiresAt.UTC()
	if expires.IsZero() {
		expires = time.Now().UTC().Add(30 * time.Minute)
	}
	_, err := d.DB.ExecContext(ctx, `INSERT INTO demo_payment_sessions(attempt_ref,channel_id,order_id,provider_txn,amount_minor,currency,status,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,'pending',$7)
 ON CONFLICT(attempt_ref) DO NOTHING`,
		in.AttemptRef, in.ChannelID, in.OrderID, providerTxn, in.AmountMinor, in.Currency, expires)
	if err != nil {
		return CheckoutResult{}, err
	}
	return CheckoutResult{
		CheckoutURL: "/checkout/demo/" + in.AttemptRef,
		RemoteRef:   "DCHK-" + in.AttemptRef,
		ExpiresAt:   expires,
	}, nil
}

func (d *DemoProvider) VerifyCallback(_ context.Context, in CallbackEnvelope) (VerifiedNotice, error) {
	if err := d.guardDemo(); err != nil {
		return VerifiedNotice{}, err
	}
	if len(in.Secret) < 16 {
		return VerifiedNotice{}, ErrChannelSecretMissing
	}
	if len(in.RawBody) == 0 || len(in.RawBody) > MaxCallbackBodyBytes {
		return VerifiedNotice{}, ErrCallbackPayload
	}
	tsHeader := strings.TrimSpace(in.Headers[HeaderTimestamp])
	sigHeader := strings.TrimSpace(in.Headers[HeaderSignature])
	if tsHeader == "" || sigHeader == "" {
		return VerifiedNotice{}, ErrCallbackSignature
	}
	tsUnix, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil || strconv.FormatInt(tsUnix, 10) != tsHeader {
		return VerifiedNotice{}, ErrCallbackSignature
	}
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	skew := in.MaxSkew
	if skew <= 0 {
		skew = DefaultCallbackSkew
	}
	diff := now.Sub(time.Unix(tsUnix, 0).UTC())
	if diff < 0 {
		diff = -diff
	}
	if diff > skew {
		return VerifiedNotice{}, ErrCallbackExpired
	}
	if !strings.HasPrefix(sigHeader, "v1=") {
		return VerifiedNotice{}, ErrCallbackSignature
	}
	gotSig, err := hex.DecodeString(strings.TrimPrefix(sigHeader, "v1="))
	if err != nil || len(gotSig) != sha256.Size {
		return VerifiedNotice{}, ErrCallbackSignature
	}
	mac := hmac.New(sha256.New, in.Secret)
	mac.Write([]byte(tsHeader))
	mac.Write([]byte("."))
	mac.Write(in.RawBody)
	expectedSig := mac.Sum(nil)
	if !hmac.Equal(gotSig, expectedSig) {
		return VerifiedNotice{}, ErrCallbackSignature
	}

	var p demoCallbackPayload
	dec := json.NewDecoder(bytes.NewReader(in.RawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return VerifiedNotice{}, ErrCallbackPayload
	}
	if dec.More() {
		return VerifiedNotice{}, ErrCallbackPayload
	}
	if p.EventKey == "" || len(p.EventKey) > 128 || p.AccountRef == "" || len(p.AccountRef) > 128 || !currencyCodePattern.MatchString(p.Currency) {
		return VerifiedNotice{}, ErrCallbackPayload
	}
	amt, err := strconv.ParseInt(p.AmountMinor, 10, 64)
	if err != nil || amt < 0 || strconv.FormatInt(amt, 10) != p.AmountMinor {
		return VerifiedNotice{}, ErrCallbackPayload
	}
	occ := now
	if p.OccurredAt != "" {
		parsed, err := time.Parse(time.RFC3339, p.OccurredAt)
		if err != nil {
			return VerifiedNotice{}, ErrCallbackPayload
		}
		occ = parsed.UTC()
	}

	switch p.EventKind {
	case "payment":
		switch p.Status {
		case "paid", "failed", "pending", "expired":
		default:
			return VerifiedNotice{}, ErrCallbackPayload
		}
		if p.AttemptRef == "" && p.ProviderTxn == "" {
			return VerifiedNotice{}, ErrCallbackPayload
		}
		if p.Status == "paid" && p.ProviderTxn == "" {
			return VerifiedNotice{}, ErrCallbackPayload
		}
	case "refund":
		switch p.Status {
		case "succeeded", "pending", "failed":
		default:
			return VerifiedNotice{}, ErrCallbackPayload
		}
		if p.RefundNo == "" {
			return VerifiedNotice{}, ErrCallbackPayload
		}
	default:
		return VerifiedNotice{}, ErrCallbackPayload
	}

	return VerifiedNotice{
		EventKind:   p.EventKind,
		EventKey:    p.EventKey,
		AccountRef:  p.AccountRef,
		AttemptRef:  p.AttemptRef,
		ProviderTxn: p.ProviderTxn,
		RefundNo:    p.RefundNo,
		RemoteRef:   p.RemoteRef,
		AmountMinor: amt,
		Currency:    p.Currency,
		Status:      p.Status,
		OccurredAt:  occ,
		FailureCode: strings.TrimSpace(p.FailureCode),
	}, nil
}

func (d *DemoProvider) QueryPayment(ctx context.Context, ref PaymentRef) (PaymentObservation, error) {
	if err := d.guardDemo(); err != nil {
		return PaymentObservation{}, err
	}
	if d.DB == nil {
		return PaymentObservation{}, errors.New("demo provider database unavailable")
	}
	var attemptRef, providerTxn, currency, status string
	var amount int64
	var expiresAt time.Time
	var paidAt sql.NullTime
	err := d.DB.QueryRowContext(ctx, `SELECT attempt_ref,provider_txn,amount_minor,currency,status,expires_at,paid_at
 FROM demo_payment_sessions WHERE channel_id=$1 AND (($2<>'' AND attempt_ref=$2) OR ($3<>'' AND provider_txn=$3))
 LIMIT 1`, ref.ChannelID, ref.AttemptRef, ref.ProviderTxn).Scan(
		&attemptRef, &providerTxn, &amount, &currency, &status, &expiresAt, &paidAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PaymentObservation{
			AccountRef:  ref.AccountRef,
			AttemptRef:  ref.AttemptRef,
			ProviderTxn: ref.ProviderTxn,
			Status:      "unknown",
			ObservedAt:  time.Now().UTC(),
		}, nil
	}
	if err != nil {
		return PaymentObservation{}, err
	}
	now := time.Now().UTC()
	if status == "pending" && !expiresAt.After(now) {
		status = "expired"
	}
	obsAt := now
	if paidAt.Valid {
		obsAt = paidAt.Time.UTC()
	}
	return PaymentObservation{
		AccountRef:  ref.AccountRef,
		AttemptRef:  attemptRef,
		ProviderTxn: providerTxn,
		AmountMinor: amount,
		Currency:    currency,
		Status:      status,
		ObservedAt:  obsAt,
	}, nil
}

func (d *DemoProvider) Refund(ctx context.Context, in RefundIntent) (RefundResult, error) {
	if err := d.guardDemo(); err != nil {
		return RefundResult{}, err
	}
	if d.DB == nil {
		return RefundResult{}, errors.New("demo provider database unavailable")
	}
	if in.RefundNo == "" || in.ProviderTxn == "" || in.AmountMinor <= 0 || !currencyCodePattern.MatchString(in.Currency) {
		return RefundResult{}, invalid
	}
	// Check if already recorded for idempotency.
	var existingRemote, existingStatus string
	var existingAmt int64
	var existingCur string
	err := d.DB.QueryRowContext(ctx, `SELECT remote_ref,status,amount_minor,currency FROM demo_payment_refunds
 WHERE refund_no=$1 AND channel_id=$2`, in.RefundNo, in.ChannelID).Scan(&existingRemote, &existingStatus, &existingAmt, &existingCur)
	if err == nil {
		return RefundResult{
			Status:      existingStatus,
			RemoteRef:   existingRemote,
			AmountMinor: existingAmt,
			Currency:    existingCur,
			ObservedAt:  time.Now().UTC(),
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RefundResult{}, err
	}

	mode := "immediate"
	if in.Config != nil {
		if m, ok := in.Config["refundMode"].(string); ok && m != "" {
			mode = m
		}
	}
	status := "succeeded"
	failCode := ""
	switch mode {
	case "pending":
		status = "pending"
	case "failed":
		status = "failed"
		failCode = "demo_refund_rejected"
	case "immediate":
		status = "succeeded"
	default:
		status = "succeeded"
	}
	remoteRef := "DREF-" + randomHex(10)
	_, err = d.DB.ExecContext(ctx, `INSERT INTO demo_payment_refunds(refund_no,channel_id,provider_txn,remote_ref,amount_minor,currency,status)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, in.RefundNo, in.ChannelID, in.ProviderTxn, remoteRef, in.AmountMinor, in.Currency, status)
	if err != nil {
		return RefundResult{}, err
	}
	return RefundResult{
		Status:      status,
		RemoteRef:   remoteRef,
		AmountMinor: in.AmountMinor,
		Currency:    in.Currency,
		FailureCode: failCode,
		ObservedAt:  time.Now().UTC(),
	}, nil
}

func (d *DemoProvider) QueryRefund(ctx context.Context, ref RefundRef) (RefundObservation, error) {
	if err := d.guardDemo(); err != nil {
		return RefundObservation{}, err
	}
	if d.DB == nil {
		return RefundObservation{}, errors.New("demo provider database unavailable")
	}
	var refundNo, providerTxn, remoteRef, currency, status string
	var amount int64
	var updated time.Time
	err := d.DB.QueryRowContext(ctx, `SELECT refund_no,provider_txn,remote_ref,amount_minor,currency,status,updated_at
 FROM demo_payment_refunds WHERE channel_id=$1 AND (($2<>'' AND refund_no=$2) OR ($3<>'' AND remote_ref=$3))
 LIMIT 1`, ref.ChannelID, ref.RefundNo, ref.RemoteRef).Scan(
		&refundNo, &providerTxn, &remoteRef, &amount, &currency, &status, &updated,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RefundObservation{
			RefundNo:   ref.RefundNo,
			RemoteRef:  ref.RemoteRef,
			Status:     "unknown",
			ObservedAt: time.Now().UTC(),
		}, nil
	}
	if err != nil {
		return RefundObservation{}, err
	}
	failCode := ""
	if status == "failed" {
		failCode = "demo_refund_rejected"
	}
	return RefundObservation{
		RefundNo:    refundNo,
		RemoteRef:   remoteRef,
		ProviderTxn: providerTxn,
		AmountMinor: amount,
		Currency:    currency,
		Status:      status,
		FailureCode: failCode,
		ObservedAt:  updated.UTC(),
	}, nil
}

// BuildDemoCallbackBytes builds a strict JSON payload and signed headers for
// demo-checkout simulations and contract tests.
func BuildDemoCallbackBytes(secret []byte, ts time.Time, p demoCallbackPayload) ([]byte, map[string]string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, nil, err
	}
	tsH, sigH := SignDemoCallback(secret, ts, raw)
	return raw, map[string]string{
		HeaderTimestamp: tsH,
		HeaderSignature: sigH,
	}, nil
}

// SetDemoSessionState updates a persisted demo session (e.g. for delayed capture
// without webhook, allowing QueryPayment tests) in demo environments only.
func (d *DemoProvider) SetDemoSessionState(ctx context.Context, channelID, attemptRef, status string) (string, int64, string, error) {
	if err := d.guardDemo(); err != nil {
		return "", 0, "", err
	}
	if status != "paid" && status != "failed" && status != "expired" {
		return "", 0, "", fmt.Errorf("invalid demo session status: %s", status)
	}
	var providerTxn, currency string
	var amount int64
	err := d.DB.QueryRowContext(ctx, `UPDATE demo_payment_sessions
 SET status=$3,paid_at=CASE WHEN $3='paid' THEN coalesce(paid_at,clock_timestamp()) ELSE paid_at END,updated_at=clock_timestamp()
 WHERE channel_id=$1 AND attempt_ref=$2 RETURNING provider_txn,amount_minor,currency`,
		channelID, attemptRef, status).Scan(&providerTxn, &amount, &currency)
	return providerTxn, amount, currency, err
}

// SetDemoRefundState updates a pending demo refund's remote state so QueryRefund
// or subsequent refund callbacks can observe async completion or failure.
func (d *DemoProvider) SetDemoRefundState(ctx context.Context, channelID, refundNo, status string) (string, string, int64, string, error) {
	if err := d.guardDemo(); err != nil {
		return "", "", 0, "", err
	}
	if status != "succeeded" && status != "failed" && status != "pending" {
		return "", "", 0, "", fmt.Errorf("invalid demo refund status: %s", status)
	}
	var remoteRef, providerTxn, currency string
	var amount int64
	err := d.DB.QueryRowContext(ctx, `UPDATE demo_payment_refunds
 SET status=$3,updated_at=clock_timestamp()
 WHERE channel_id=$1 AND refund_no=$2 RETURNING remote_ref,provider_txn,amount_minor,currency`,
		channelID, refundNo, status).Scan(&remoteRef, &providerTxn, &amount, &currency)
	return remoteRef, providerTxn, amount, currency, err
}
