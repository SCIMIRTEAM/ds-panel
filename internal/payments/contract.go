package payments

import (
	"context"
	"errors"
	"time"

	"ds-panel/internal/access"
)

const (
	DemoPluginID          = "demo-checkout"
	DefaultCallbackSkew   = 5 * time.Minute
	MaxCallbackBodyBytes  = 64 << 10
)

var (
	ErrDemoForbidden        = access.Problem{Status: 403, Code: "demo_payment_forbidden"}
	ErrChannelDisabled      = access.Problem{Status: 409, Code: "channel_disabled"}
	ErrChannelSecretMissing = access.Problem{Status: 409, Code: "channel_secret_missing"}
	ErrCallbackSignature    = access.Problem{Status: 401, Code: "callback_signature_invalid"}
	ErrCallbackExpired      = access.Problem{Status: 401, Code: "callback_expired"}
	ErrCallbackPayload      = access.Problem{Status: 400, Code: "callback_invalid"}
	ErrCallbackConflict     = access.Problem{Status: 409, Code: "event_payload_conflict"}
	ErrRefundInProgress     = access.Problem{Status: 409, Code: "refund_in_progress"}
	ErrRefundExceedsLimit   = access.Problem{Status: 409, Code: "refund_exceeds_refundable"}
	ErrRefundNotAllowed     = access.Problem{Status: 409, Code: "refund_not_allowed"}
	ErrProviderUnsupported  = errors.New("unsupported payment provider")
)

// Provider is the provider-agnostic payment channel contract (PLAN.md 6.5).
// Implementations perform protocol formatting, cryptographic callback
// verification and remote queries; they never mutate core orders or ledger.
type Provider interface {
	PluginID() string
	CreateCheckout(ctx context.Context, in PaymentIntent) (CheckoutResult, error)
	VerifyCallback(ctx context.Context, in CallbackEnvelope) (VerifiedNotice, error)
	QueryPayment(ctx context.Context, ref PaymentRef) (PaymentObservation, error)
	Refund(ctx context.Context, in RefundIntent) (RefundResult, error)
	QueryRefund(ctx context.Context, ref RefundRef) (RefundObservation, error)
}

type PaymentIntent struct {
	ChannelID   string
	AccountRef  string
	OrderID     string
	OrderNo     string
	AttemptRef  string
	AmountMinor int64
	Currency    string
	ExpiresAt   time.Time
	Config      map[string]any
	Secret      []byte
}

type CheckoutResult struct {
	CheckoutURL string
	RemoteRef   string
	ProviderTxn string
	ExpiresAt   time.Time
}

type CallbackEnvelope struct {
	ChannelID  string
	AccountRef string
	RawBody    []byte
	Headers    map[string]string // lowercase header keys
	Now        time.Time
	MaxSkew    time.Duration
	Secret     []byte
}

type VerifiedNotice struct {
	EventKind   string // "payment" | "refund"
	EventKey    string
	AccountRef  string
	AttemptRef  string
	ProviderTxn string
	RefundNo    string
	RemoteRef   string
	AmountMinor int64
	Currency    string
	Status      string // payment: pending|paid|failed|expired ; refund: pending|succeeded|failed
	OccurredAt  time.Time
	FailureCode string
}

type PaymentRef struct {
	ChannelID   string
	AccountRef  string
	AttemptRef  string
	ProviderTxn string
	RemoteRef   string
	Config      map[string]any
	Secret      []byte
}

type PaymentObservation struct {
	AccountRef  string
	AttemptRef  string
	ProviderTxn string
	AmountMinor int64
	Currency    string
	Status      string // pending|paid|failed|expired|unknown
	ObservedAt  time.Time
	FailureCode string
}

type RefundIntent struct {
	ChannelID   string
	AccountRef  string
	RefundNo    string
	RequestKey  string
	ProviderTxn string
	AmountMinor int64
	Currency    string
	Reason      string
	Config      map[string]any
	Secret      []byte
}

type RefundResult struct {
	Status      string // pending|succeeded|failed|unknown
	RemoteRef   string
	AmountMinor int64
	Currency    string
	FailureCode string
	ObservedAt  time.Time
}

type RefundRef struct {
	ChannelID   string
	AccountRef  string
	RefundNo    string
	ProviderTxn string
	RemoteRef   string
	Config      map[string]any
	Secret      []byte
}

type RefundObservation struct {
	RefundNo    string
	RemoteRef   string
	ProviderTxn string
	AmountMinor int64
	Currency    string
	Status      string // pending|succeeded|failed|unknown
	FailureCode string
	ObservedAt  time.Time
}

// Registry maps plugin_id values to concrete Provider implementations while
// enforcing the production boundary against demo payment channels.
type Registry struct {
	Environment string
	Providers   map[string]Provider
}

func (r Registry) Get(pluginID string) (Provider, error) {
	if isDemoPlugin(pluginID) && r.Environment != "demo" {
		return nil, ErrDemoForbidden
	}
	p, ok := r.Providers[pluginID]
	if !ok || p == nil {
		return nil, ErrProviderUnsupported
	}
	return p, nil
}

func isDemoPlugin(pluginID string) bool {
	return pluginID == DemoPluginID || (len(pluginID) >= 4 && pluginID[:4] == "demo")
}
