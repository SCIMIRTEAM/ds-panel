// Package services orchestrates upstream service lifecycle mutations,
// status synchronization, backoff lookups and audited manual intervention.
package services

import (
	"crypto/rand"
	"encoding/binary"
	"regexp"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mock"
	"ds-panel/internal/upstream/mofang"
	"ds-panel/internal/upstream/rest"
)

const DefaultEscalationTimeout = 30 * time.Minute

var (
	backoffSteps = []time.Duration{
		5 * time.Second,
		30 * time.Second,
		2 * time.Minute,
		10 * time.Minute,
	}
	validKey = regexp.MustCompile("^[a-zA-Z0-9._:-]{1,128}$")

	ErrInvalid              = access.Problem{Status: 422, Code: "invalid_service"}
	ErrMissing              = access.Problem{Status: 404, Code: "not_found"}
	ErrConflict             = access.Problem{Status: 409, Code: "service_conflict"}
	ErrTerminating          = access.Problem{Status: 409, Code: "service_terminating"}
	ErrOperationBusy        = access.Problem{Status: 409, Code: "operation_busy"}
	ErrRiskSuspendLocked    = access.Problem{Status: 409, Code: "risk_suspend_locked"}
	ErrReasonMismatch       = access.Problem{Status: 409, Code: "reason_mismatch"}
	ErrOverdueUnpaid        = access.Problem{Status: 409, Code: "overdue_unpaid"}
	ErrOperationUnsupported = access.Problem{Status: 409, Code: "operation_unsupported"}
	ErrResumeNotSupported   = access.Problem{Status: 409, Code: "resume_not_supported"}
	ErrConfirmMismatch      = access.Problem{Status: 422, Code: "confirm_mismatch"}
	ErrRemoteNotFound       = access.Problem{Status: 409, Code: "remote_not_found"}
	ErrRemoteLinked         = access.Problem{Status: 409, Code: "remote_already_linked"}
	ErrRetryNotAllowed      = access.Problem{Status: 409, Code: "retry_not_allowed"}
	ErrRefundNotAllowed     = access.Problem{Status: 409, Code: "refund_not_allowed"}
	ErrMockForbidden        = access.Problem{Status: 403, Code: "mock_forbidden"}
	ErrUpstreamDisabled     = access.Problem{Status: 409, Code: "upstream_disabled"}
	ErrKeyRequired          = access.Problem{Status: 400, Code: "idempotency_required"}
	ErrEvidenceMismatch     = access.Problem{Status: 409, Code: "evidence_mismatch"}
)

// BackoffDelay computes the 5s / 30s / 2m / 10m lookup retry backoff with
// +/-15% jitter while honoring any upstream RetryAfter hint.
func BackoffDelay(lookupAttempt int, retryAfter time.Duration, jitter func(time.Duration) time.Duration) time.Duration {
	if lookupAttempt < 0 {
		lookupAttempt = 0
	}
	idx := lookupAttempt
	if idx >= len(backoffSteps) {
		idx = len(backoffSteps) - 1
	}
	base := backoffSteps[idx]
	if jitter == nil {
		jitter = cryptoJitter
	}
	delay := base + jitter(base)
	if delay < time.Second {
		delay = time.Second
	}
	if retryAfter > delay {
		delay = retryAfter
	}
	return delay
}

func cryptoJitter(base time.Duration) time.Duration {
	span := int64(base) * 15 / 100
	if span <= 0 {
		return 0
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0
	}
	v := int64(binary.BigEndian.Uint64(b[:]) % uint64(2*span+1))
	return time.Duration(v - span)
}

type Service struct {
	ID                     string             `json:"id"`
	ServiceNo              string             `json:"serviceNo"`
	UserID                 string             `json:"userId,omitempty"`
	OriginOrderID          string             `json:"originOrderId"`
	ProductID              string             `json:"productId"`
	AccountID              string             `json:"accountId,omitempty"`
	AccountName            string             `json:"accountName,omitempty"`
	PluginID               string             `json:"pluginId,omitempty"`
	RemoteID               string             `json:"remoteId,omitempty"`
	Name                   string             `json:"name"`
	Cycle                  string             `json:"cycle"`
	Options                map[string]string  `json:"options"`
	Status                 string             `json:"status"`
	LastTrustedStatus      string             `json:"lastTrustedStatus"`
	RawRemoteStatus        string             `json:"rawRemoteStatus,omitempty"`
	SuspendReason          string             `json:"suspendReason,omitempty"`
	ExpiresAt              *time.Time         `json:"expiresAt,omitempty"`
	RemoteRevision         int64              `json:"remoteRevision"`
	ObservedAt             *time.Time         `json:"observedAt,omitempty"`
	LastChangeAt           *time.Time         `json:"lastChangeAt,omitempty"`
	LastSyncAt             *time.Time         `json:"lastSyncAt,omitempty"`
	TerminationIntentID    string             `json:"terminationIntentId,omitempty"`
	TerminationReason      string             `json:"terminationReason,omitempty"`
	TerminationRequestedAt *time.Time         `json:"terminationRequestedAt,omitempty"`
	Version                int64              `json:"version"`
	CreatedAt              time.Time          `json:"createdAt"`
	ActiveOperation        *OperationSummary  `json:"activeOperation,omitempty"`
	Operations             []Operation        `json:"operations,omitempty"`
	IP                     string             `json:"ip,omitempty"`
	IPs                    []string           `json:"ips,omitempty"`
	Username               string             `json:"username,omitempty"`
	Port                   int                `json:"port,omitempty"`
	OS                     string             `json:"os,omitempty"`
	CPU                    int                `json:"cpu,omitempty"`
	MemoryMB               int                `json:"memoryMB,omitempty"`
	DiskGB                 int                `json:"diskGB,omitempty"`
	DataDiskGB             int                `json:"dataDiskGB,omitempty"`
	BandwidthMbps          int                `json:"bandwidthMbps,omitempty"`
	IPCount                int                `json:"ipCount,omitempty"`
	Power                  upstream.PowerInfo `json:"power"`
	DaysLeft               *int               `json:"daysLeft,omitempty"`
	Actions                []string           `json:"actions"`
	Capabilities           map[string]bool    `json:"capabilities,omitempty"`
	LastSyncResult         string             `json:"lastSyncResult,omitempty"`
	LastSyncError          string             `json:"lastSyncError,omitempty"`
}

type OperationSummary struct {
	ID          string `json:"id"`
	Action      string `json:"action"`
	State       string `json:"state"`
	ErrorCode   string `json:"errorCode,omitempty"`
	SafeMessage string `json:"safeMessage,omitempty"`
	Attempts    int    `json:"attempts"`
}

type OperationEvent struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Outcome    string         `json:"outcome,omitempty"`
	ErrorCode  string         `json:"errorCode,omitempty"`
	Message    string         `json:"message"`
	Actor      string         `json:"actor,omitempty"`
	Evidence   map[string]any `json:"evidence,omitempty"`
	OccurredAt time.Time      `json:"occurredAt"`
}

type Intervention struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Action    string    `json:"action"`
	Reason    string    `json:"reason"`
	Evidence  string    `json:"evidence"`
	RemoteID  string    `json:"remoteId,omitempty"`
	RequestID string    `json:"requestId"`
	CreatedAt time.Time `json:"createdAt"`
}

type Operation struct {
	ID              string           `json:"id"`
	ServiceID       string           `json:"serviceId"`
	ServiceNo       string           `json:"serviceNo"`
	ServiceName     string           `json:"serviceName"`
	ServiceStatus   string           `json:"serviceStatus"`
	AccountID       string           `json:"accountId"`
	AccountName     string           `json:"accountName"`
	PluginID        string           `json:"pluginId"`
	OrderID         string           `json:"orderId,omitempty"`
	OrderNo         string           `json:"orderNo,omitempty"`
	OrderPayState   string           `json:"orderPayState,omitempty"`
	OrderDelivery   string           `json:"orderDeliveryState,omitempty"`
	Action          string           `json:"action"`
	RequestKey      string           `json:"requestKey"`
	AdapterVersion  string           `json:"adapterVersion"`
	RemoteID        string           `json:"remoteId,omitempty"`
	RemoteTaskID    string           `json:"remoteTaskId,omitempty"`
	State           string           `json:"state"`
	ExpectedVersion int64            `json:"expectedVersion"`
	ReasonCode      string           `json:"reasonCode,omitempty"`
	IntentID        string           `json:"intentId,omitempty"`
	ResultOutcome   string           `json:"resultOutcome,omitempty"`
	ErrorCode       string           `json:"errorCode,omitempty"`
	SafeMessage     string           `json:"safeMessage,omitempty"`
	Attempts        int              `json:"attempts"`
	LookupAttempts  int              `json:"lookupAttempts"`
	FirstSentAt     *time.Time       `json:"firstSentAt,omitempty"`
	NextCheckAt     time.Time        `json:"nextCheckAt"`
	CompletedAt     *time.Time       `json:"completedAt,omitempty"`
	CreatedAt       time.Time        `json:"createdAt"`
	Events          []OperationEvent `json:"events,omitempty"`
	Interventions   []Intervention   `json:"interventions,omitempty"`
}

type UpstreamSummary struct {
	Mofang           *mofang.Summary         `json:"mofang,omitempty"`
	ID               string                  `json:"id"`
	Name             string                  `json:"name"`
	PluginID         string                  `json:"pluginId"`
	Status           string                  `json:"status"`
	SyncMinutes      int                     `json:"syncMinutes"`
	Version          int64                   `json:"version"`
	ServiceCount     int                     `json:"serviceCount"`
	Capabilities     *upstream.CapabilitySet `json:"capabilities,omitempty"`
	Mock             *mock.State             `json:"mock,omitempty"`
	Rest             *rest.ConfigSummary     `json:"rest,omitempty"`
	LastCatalogError *upstream.CatalogIssue  `json:"lastCatalogError,omitempty"`
	LastSyncAt       *time.Time              `json:"lastSyncAt,omitempty"`
	NextSyncAt       *time.Time              `json:"nextSyncAt,omitempty"`
	LastSyncStatus   string                  `json:"lastSyncStatus,omitempty"`
	LastSyncError    string                  `json:"lastSyncError,omitempty"`
	StockSyncedAt    *time.Time              `json:"stockSyncedAt,omitempty"`
}

type RenewInput struct {
	ServiceID string `json:"serviceId"`
	Version   int64  `json:"version"`
	Cycle     string `json:"cycle"`
}

type SuspendInput struct {
	ServiceID string `json:"serviceId"`
	Version   int64  `json:"version"`
	Reason    string `json:"reason"`
}

type ResumeInput struct {
	ServiceID string `json:"serviceId"`
	Version   int64  `json:"version"`
	Reason    string `json:"reason"`
}

type TerminateInput struct {
	ServiceID string `json:"serviceId"`
	Version   int64  `json:"version"`
	ConfirmNo string `json:"confirmNo"`
	Reason    string `json:"reason"`
}

type SyncInput struct {
	ServiceID string `json:"serviceId"`
}

type InterventionInput struct {
	OperationID string `json:"operationId"`
	Reason      string `json:"reason"`
	Evidence    string `json:"evidence"`
}

type LinkInput struct {
	OperationID string `json:"operationId"`
	RemoteID    string `json:"remoteId"`
	Reason      string `json:"reason"`
	Evidence    string `json:"evidence"`
}

type CloseoutInput struct {
	OperationID string `json:"operationId"`
	Resolution  string `json:"resolution"` // "verified_succeeded" | "confirmed_unexecuted"
	Reason      string `json:"reason"`
	Evidence    string `json:"evidence"`
}

type MockControlInput struct {
	AccountID      string `json:"accountId"`
	Mode           string `json:"mode"`
	DelaySeconds   *int   `json:"delaySeconds"`
	SupportsResume *bool  `json:"supportsResume"`
	SupportsLookup *bool  `json:"supportsLookup"`
	UnknownStatus  *bool  `json:"unknownStatus"`
	AdvanceSeconds int64  `json:"advanceSeconds"`
}
