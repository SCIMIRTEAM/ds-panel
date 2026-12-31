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

// Power status values describe runtime power, distinct from lifecycle Status
// (provisioning/active/suspended/terminated).
const (
	PowerOn      = "on"
	PowerOff     = "off"
	PowerSuspend = "suspend"
	PowerRescue  = "rescue"
	PowerWaiting = "waiting"
	PowerProcess = "process"
	PowerUnknown = "unknown"
)

// Power task values describe an in-flight runtime operation.
const (
	TaskBooting           = "booting"
	TaskShuttingDown      = "shutting_down"
	TaskRebooting         = "rebooting"
	TaskReinstalling      = "reinstalling"
	TaskResettingPassword = "resetting_password"
	TaskOperating         = "operating"
)

const (
	PowerActionOn         = "on"
	PowerActionOff        = "off"
	PowerActionReboot     = "reboot"
	PowerActionHardOff    = "hard_off"
	PowerActionHardReboot = "hard_reboot"
)

func ValidPowerAction(action string) bool {
	switch action {
	case PowerActionOn, PowerActionOff, PowerActionReboot, PowerActionHardOff, PowerActionHardReboot:
		return true
	default:
		return false
	}
}

// PowerInfo is normalized runtime power state. Task is non-empty while an
// upstream power transition is still in progress; Label is a display label.
type PowerInfo struct {
	Status string `json:"status"`
	Task   string `json:"task,omitempty"`
	Des    string `json:"des,omitempty"`
	Label  string `json:"label"`
	Busy   bool   `json:"busy"`
}

// HostDetail is a point-in-time read of a remote instance's details. Status is
// the normalized lifecycle status and PowerStatus the raw runtime power string
// (or PowerInfo when the adapter already normalized it). Password and Headers
// are sensitive and must never be persisted in plain JSON caches or logs.
type HostDetail struct {
	RemoteID      string     `json:"remoteId"`
	Name          string     `json:"name,omitempty"`
	Hostname      string     `json:"hostname,omitempty"`
	Status        string     `json:"status,omitempty"`
	RawStatus     string     `json:"rawStatus,omitempty"`
	SuspendReason string     `json:"suspendReason,omitempty"`
	Revision      int64      `json:"revision,omitempty"`
	PowerStatus   string     `json:"powerStatus,omitempty"`
	PowerDes      string     `json:"powerDes,omitempty"`
	IP            string     `json:"ip,omitempty"`
	IPs           []string   `json:"ips,omitempty"`
	Username      string     `json:"username,omitempty"`
	Password      string     `json:"password,omitempty"`
	Port          int        `json:"port,omitempty"`
	OS            string     `json:"os,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	CPU           int        `json:"cpu,omitempty"`
	MemoryMB      int        `json:"memoryMB,omitempty"`
	DiskGB        int        `json:"diskGB,omitempty"`
	DataDiskGB    int        `json:"dataDiskGB,omitempty"`
	BandwidthMbps int        `json:"bandwidthMbps,omitempty"`
	IPCount       int        `json:"ipCount,omitempty"`
	Actions       []string   `json:"actions,omitempty"`
	ActionsSet    bool       `json:"actionsSet,omitempty"`
	ObservedAt    time.Time  `json:"observedAt"`
}

// HostDetailReader is an optional adapter capability. It reads IP addresses,
// login metadata, configuration specs, lifecycle status, expiry and optional
// upstream action names without mutating the remote instance. Found instances
// should return a populated HostDetail with ObservedAt set; missing instances
// may return ErrNotFound in OperationResult-style errors or a HostDetail whose
// Status is StatusTerminated only when upstream explicitly confirms deletion.
type HostDetailReader interface {
	HostDetail(ctx context.Context, ref InstanceRef) (HostDetail, error)
}

type HostDetailer = HostDetailReader

// PowerStatusReader reads live power state without changing it. Adapters that
// implement only HostDetailReader may return power status from HostDetail.
type PowerStatusReader interface {
	PowerStatus(ctx context.Context, ref InstanceRef) (PowerInfo, error)
}

type PowerStatusProvider = PowerStatusReader

// OSImage is one reinstallable operating system image. ID is passed back as
// ReinstallRequest.OSID; Family and Version are optional display grouping.
type OSImage struct {
	ID      string `json:"id"`
	Family  string `json:"family,omitempty"`
	Version string `json:"version,omitempty"`
	Name    string `json:"name"`
}

type OS = OSImage

// OSLister is optional. It lists images currently offered for this instance.
type OSLister interface {
	OSList(ctx context.Context, ref InstanceRef) ([]OSImage, error)
}

type OSListReader = OSLister

// ResetPasswordRequest resets the guest login password. Password is write-only
// and must never be logged or stored in operation request_payload. Adapters
// should honor OperationHeader.IdempotencyKey and return EffectiveAt on
// confirmed execution (or Pending + RemoteTaskID when asynchronous).
type ResetPasswordRequest struct {
	OperationHeader
	Instance InstanceRef `json:"instance"`
	Password string      `json:"-"`
}

type PasswordResetRequest = ResetPasswordRequest

type PasswordResetter interface {
	ResetPassword(context.Context, ResetPasswordRequest) (OperationResult, error)
}

type ResetPasswordProvider = PasswordResetter

// VNCInfo describes how to open a remote console. PageURL is a browser-ready
// console page URL (mode "page"). Alternatively WebsocketURL is a raw VNC-over-
// WebSocket endpoint (mode "proxy"); Headers are only for the server-side proxy
// handshake and must never be returned to browsers. Password is the optional
// console credential shown to the authorized caller.
type VNCInfo struct {
	PageURL      string            `json:"pageUrl,omitempty"`
	WebsocketURL string            `json:"websocketUrl,omitempty"`
	Password     string            `json:"password,omitempty"`
	Headers      map[string]string `json:"-"`
}

type VNCProvider interface {
	VNC(ctx context.Context, ref InstanceRef) (VNCInfo, error)
}

type VNCConsole = VNCProvider

// MetricPoint is one time-series sample. T is Unix seconds and V holds named
// series values (for example cpu, memory, read/write, in/out).
type MetricPoint struct {
	T int64              `json:"t"`
	V map[string]float64 `json:"v"`
}

// MonitorChart is optional. Metric is one of cpu, memory, disk, net; start and
// end bound the query window. Implementations return points ordered by T and a
// unit string such as "%", "KB/s" or "Mbps". Return ErrUnsupported if a metric
// is unavailable.
type MonitorChart interface {
	MonitorChart(ctx context.Context, ref InstanceRef, metric string, start, end time.Time) ([]MetricPoint, string, error)
}

// HostLog is one upstream-side instance log row. Adapters that cannot read
// upstream logs simply do not implement HostLogger.
type HostLog struct {
	ID       string    `json:"id"`
	Detail   string    `json:"detail"`
	Operator string    `json:"operator,omitempty"`
	IP       string    `json:"-"`
	Time     time.Time `json:"time"`
}

type HostLogger interface {
	Logs(ctx context.Context, ref InstanceRef) ([]HostLog, error)
}

type CapabilitySet struct {
	Power              bool     `json:"power,omitempty"`
	Reinstall          bool     `json:"reinstall,omitempty"`
	ResetPassword      bool     `json:"resetPassword,omitempty"`
	VNC                bool     `json:"vnc,omitempty"`
	Monitor            bool     `json:"monitor,omitempty"`
	OSList             bool     `json:"osList,omitempty"`
	HostDetail         bool     `json:"hostDetail,omitempty"`
	PowerStatus        bool     `json:"powerStatus,omitempty"`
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
	case "suspend", "resume", "power", "reinstall", "password":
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
