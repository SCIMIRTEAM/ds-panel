// Package upstream defines the provider-neutral adapter contract and
// normalized operation results for external service delivery.
package upstream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

type Outcome string

const (
	OutcomeSucceeded Outcome = "succeeded"
	OutcomePending   Outcome = "pending"
	OutcomeRejected  Outcome = "rejected"
	OutcomeUnknown   Outcome = "unknown"
)

type ErrorCode string

const (
	ErrInvalidRequest  ErrorCode = "invalid_request"
	ErrUnauthorized    ErrorCode = "unauthorized"
	ErrQuotaExceeded   ErrorCode = "quota_exceeded"
	ErrRateLimited     ErrorCode = "rate_limited"
	ErrUnavailable     ErrorCode = "unavailable"
	ErrNotSupported    ErrorCode = "not_supported"
	ErrConflict        ErrorCode = "conflict"
	ErrNotFound        ErrorCode = "not_found"
	ErrInvalidEvidence ErrorCode = "invalid_evidence"
)

const (
	StatusProvisioning = "provisioning"
	StatusActive       = "active"
	StatusSuspended    = "suspended"
	StatusTerminating  = "terminating"
	StatusTerminated   = "terminated"
	StatusUnknown      = "unknown"
)

var (
	ErrForbiddenMock = errors.New("mock adapter is forbidden in non-demo environments")
	ErrNoAdapter     = errors.New("no active upstream adapter configured")
	ErrUnsupported   = errors.New("upstream operation not supported")
)

type AccountRef struct {
	SiteID      string
	AccountID   string
	PluginID    string
	Environment string
	Config      map[string]any
}

type InstanceRef struct {
	AccountID string `json:"accountId"`
	RemoteID  string `json:"remoteId"`
}

// OperationHeader carries the stable mutation identity persisted before the
// first upstream request and reused unchanged across retries and lookups.
type OperationHeader struct {
	OperationID     string `json:"operationId"`
	IdempotencyKey  string `json:"idempotencyKey"`
	ServiceID       string `json:"serviceId"`
	ExpectedVersion int64  `json:"expectedVersion"`
}

type PowerRequest struct {
	OperationHeader
	Instance InstanceRef `json:"instance"`
	Action   string      `json:"action"` // on, off, reboot, hard_off, hard_reboot
}

type PowerController interface {
	Power(context.Context, PowerRequest) (OperationResult, error)
}

type ReinstallRequest struct {
	OperationHeader
	Instance InstanceRef `json:"instance"`
	OSID     string      `json:"osId"`
	OSGroup  string      `json:"osGroup,omitempty"`
	Password string      `json:"-"`
}

type Reinstaller interface {
	Reinstall(context.Context, ReinstallRequest) (OperationResult, error)
}

type CapabilitySet struct {
	Power              bool     `json:"power,omitempty"`
	Reinstall          bool     `json:"reinstall,omitempty"`
	Catalog            bool     `json:"catalog,omitempty"`
	AdapterVersion     string   `json:"adapterVersion"`
	Cycles             []string `json:"cycles"`
	Provision          bool     `json:"provision"`
	Renew              bool     `json:"renew"`
	Suspend            bool     `json:"suspend"`
	Resume             bool     `json:"resume"`
	TerminationRequest bool     `json:"terminationRequest,omitempty"`
	Terminate          bool     `json:"terminate"`
	SyncStatus         bool     `json:"syncStatus"`
	Idempotent         bool     `json:"idempotent"`
	AsyncQuery         bool     `json:"asyncQuery"`
}

type ProvisionRequest struct {
	OperationHeader
	AccountID   string            `json:"accountId"`
	RemoteSKU   string            `json:"remoteSku"`
	Options     map[string]string `json:"options"`
	Cycle       string            `json:"cycle"`
	CustomerRef string            `json:"customerRef"`
}

type RenewRequest struct {
	OperationHeader
	Instance          InstanceRef `json:"instance"`
	PreviousExpiresAt time.Time   `json:"previousExpiresAt"`
	CycleUnit         string      `json:"cycleUnit"`
	CycleCount        int         `json:"cycleCount"`
	TargetPeriodEnd   time.Time   `json:"targetPeriodEnd"`
}

type SuspendRequest struct {
	OperationHeader
	Instance   InstanceRef `json:"instance"`
	ReasonCode string      `json:"reasonCode"`
}

type ResumeRequest struct {
	OperationHeader
	Instance   InstanceRef `json:"instance"`
	ReasonCode string      `json:"reasonCode"`
}

type TerminateRequest struct {
	OperationHeader
	Instance   InstanceRef `json:"instance"`
	IntentID   string      `json:"intentId"`
	ReasonCode string      `json:"reasonCode"`
}

type OperationRef struct {
	AccountID      string `json:"accountId"`
	OperationID    string `json:"operationId"`
	IdempotencyKey string `json:"idempotencyKey"`
	RemoteTaskID   string `json:"remoteTaskId"`
	ServiceID      string `json:"serviceId"`
	Action         string `json:"action"`
}

type OperationResult struct {
	Outcome        Outcome       `json:"outcome"`
	RemoteID       string        `json:"remoteId,omitempty"`
	RemoteTaskID   string        `json:"remoteTaskId,omitempty"`
	EffectiveAt    *time.Time    `json:"effectiveAt,omitempty"`
	ExpiresAt      *time.Time    `json:"expiresAt,omitempty"`
	Revision       int64         `json:"revision,omitempty"`
	RetryAfter     time.Duration `json:"retryAfter,omitempty"`
	ErrorCode      ErrorCode     `json:"errorCode,omitempty"`
	SafeMessage    string        `json:"safeMessage,omitempty"`
	EvidenceDigest string        `json:"evidenceDigest,omitempty"`
}

type ServiceSnapshot struct {
	RemoteID      string     `json:"remoteId"`
	Status        string     `json:"status"`
	RawStatus     string     `json:"rawStatus"`
	SuspendReason string     `json:"suspendReason,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	Revision      int64      `json:"revision"`
	ObservedAt    time.Time  `json:"observedAt"`
	Found         bool       `json:"found"`
}

type Adapter interface {
	Version() string
	Capabilities(ctx context.Context, account AccountRef) (CapabilitySet, error)
	Provision(ctx context.Context, req ProvisionRequest) (OperationResult, error)
	Renew(ctx context.Context, req RenewRequest) (OperationResult, error)
	Suspend(ctx context.Context, req SuspendRequest) (OperationResult, error)
	Resume(ctx context.Context, req ResumeRequest) (OperationResult, error)
	Terminate(ctx context.Context, req TerminateRequest) (OperationResult, error)
	SyncStatus(ctx context.Context, ref InstanceRef) (ServiceSnapshot, error)
	LookupOperation(ctx context.Context, ref OperationRef) (OperationResult, error)
}

func ValidCycle(cycle string) bool {
	return cycle == "month" || cycle == "quarter" || cycle == "year"
}

// AddCycle calculates the expected next billing period end in UTC.
func AddCycle(base time.Time, cycle string, count int) time.Time {
	if count <= 0 {
		count = 1
	}
	u := base.UTC()
	switch cycle {
	case "quarter":
		return u.AddDate(0, 3*count, 0)
	case "year":
		return u.AddDate(count, 0, 0)
	default:
		return u.AddDate(0, count, 0)
	}
}

func ValidServiceStatus(status string) bool {
	switch status {
	case StatusProvisioning, StatusActive, StatusSuspended, StatusTerminating, StatusTerminated, StatusUnknown:
		return true
	default:
		return false
	}
}

// NormalizeResult enforces evidence requirements for every outcome.
// Transport or context errors are never translated into confirmed rejections.
func NormalizeResult(action string, res OperationResult, callErr error, prevExpiresAt *time.Time) OperationResult {
	if callErr != nil {
		code := ErrUnavailable
		msg := "upstream request interrupted; lookup required"
		if errors.Is(callErr, ErrUnsupported) {
			code = ErrNotSupported
			msg = "upstream adapter does not support this operation"
		} else if errors.Is(callErr, ErrForbiddenMock) {
			return OperationResult{
				Outcome:     OutcomeRejected,
				ErrorCode:   ErrUnauthorized,
				SafeMessage: "demo adapter is forbidden in non-demo environments",
			}
		}
		return OperationResult{
			Outcome:     OutcomeUnknown,
			ErrorCode:   code,
			SafeMessage: msg,
		}
	}
	if res.EffectiveAt != nil {
		t := res.EffectiveAt.UTC()
		res.EffectiveAt = &t
	}
	if res.ExpiresAt != nil {
		t := res.ExpiresAt.UTC()
		res.ExpiresAt = &t
	}
	switch res.Outcome {
	case OutcomeSucceeded:
		if !hasRequiredEvidence(action, res, prevExpiresAt) {
			return OperationResult{
				Outcome:      OutcomeUnknown,
				RemoteID:     res.RemoteID,
				RemoteTaskID: res.RemoteTaskID,
				ErrorCode:    ErrInvalidEvidence,
				SafeMessage:  "upstream reported success without required evidence",
			}
		}
		res.ErrorCode = ""
		res.EvidenceDigest = digestResult(action, res)
		return res
	case OutcomePending:
		if res.RemoteTaskID == "" {
			return OperationResult{
				Outcome:     OutcomeUnknown,
				ErrorCode:   ErrInvalidEvidence,
				SafeMessage: "pending response missing remote task reference",
			}
		}
		if res.RetryAfter < 0 {
			res.RetryAfter = 0
		}
		res.EvidenceDigest = digestResult(action, res)
		return res
	case OutcomeRejected:
		if res.ErrorCode == "" {
			return OperationResult{
				Outcome:     OutcomeUnknown,
				ErrorCode:   ErrInvalidEvidence,
				SafeMessage: "rejected response missing error classification",
			}
		}
		res.EvidenceDigest = digestResult(action, res)
		return res
	default:
		res.Outcome = OutcomeUnknown
		if res.ErrorCode == "" {
			res.ErrorCode = ErrUnavailable
		}
		res.EvidenceDigest = digestResult(action, res)
		return res
	}
}

func hasRequiredEvidence(action string, res OperationResult, prevExpiresAt *time.Time) bool {
	switch action {
	case "provision":
		return res.RemoteID != "" && res.ExpiresAt != nil && !res.ExpiresAt.IsZero()
	case "renew":
		if res.ExpiresAt == nil || res.ExpiresAt.IsZero() {
			return false
		}
		if prevExpiresAt != nil && !res.ExpiresAt.After(*prevExpiresAt) {
			return false
		}
		return true
	case "suspend", "resume", "power", "reinstall":
		return res.EffectiveAt != nil && !res.EffectiveAt.IsZero()
	case "terminate":
		return res.EffectiveAt != nil && !res.EffectiveAt.IsZero() && res.ErrorCode != ErrNotFound
	default:
		return false
	}
}

func digestResult(action string, res OperationResult) string {
	var eff, exp string
	if res.EffectiveAt != nil {
		eff = res.EffectiveAt.UTC().Format(time.RFC3339Nano)
	}
	if res.ExpiresAt != nil {
		exp = res.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	raw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s", action, res.Outcome, res.RemoteID, res.RemoteTaskID, eff, exp, res.Revision, res.ErrorCode)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
