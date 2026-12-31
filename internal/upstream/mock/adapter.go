// Package mock implements a network-free, PostgreSQL-backed upstream adapter
// strictly restricted to demo/test environments. It preserves operation keys,
// virtual clocks, remote instance IDs and operation history across restarts.
package mock

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ds-panel/internal/upstream"
)

const (
	ModeImmediate     = "immediate"
	ModeDelayed       = "delayed"
	ModeQuotaExceeded = "quota_exceeded"
	ModeDisconnect    = "disconnect"
	ModeOutOfOrder    = "out_of_order"
)

func ValidMode(mode string) bool {
	switch mode {
	case ModeImmediate, ModeDelayed, ModeQuotaExceeded, ModeDisconnect, ModeOutOfOrder:
		return true
	default:
		return false
	}
}

type Config struct {
	Mode           string `json:"mode"`
	DelaySeconds   int    `json:"delaySeconds"`
	SupportsResume bool   `json:"supportsResume"`
	SupportsLookup bool   `json:"supportsLookup"`
	UnknownStatus  bool   `json:"unknownStatus"`
}

func DefaultConfig() Config {
	return Config{
		Mode:           ModeImmediate,
		DelaySeconds:   5,
		SupportsResume: true,
		SupportsLookup: true,
		UnknownStatus:  false,
	}
}

type State struct {
	Config
	VirtualNow         time.Time `json:"virtualNow"`
	ClockOffsetSeconds int64     `json:"clockOffsetSeconds"`
	InstanceCount      int       `json:"instanceCount"`
	OperationCount     int       `json:"operationCount"`
}

type Adapter struct {
	DB *sql.DB
}

func (a Adapter) Version() string { return "mock/v1" }

func requireDemo(ctx context.Context, tx *sql.Tx) error {
	var demo bool
	if err := tx.QueryRowContext(ctx, "SELECT environment='demo' FROM installation WHERE singleton").Scan(&demo); err != nil {
		return err
	}
	if !demo {
		return upstream.ErrForbiddenMock
	}
	return nil
}

// EnsureAccount creates or updates mock_accounts configuration inside an
// existing transaction on a demo site.
func EnsureAccount(ctx context.Context, tx *sql.Tx, accountID string, cfg *Config) error {
	if err := requireDemo(ctx, tx); err != nil {
		return err
	}
	c := DefaultConfig()
	if cfg == nil {
		_, err := tx.ExecContext(ctx, `INSERT INTO mock_accounts(account_id,mode,delay_seconds,supports_resume,supports_lookup,unknown_status)
 VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(account_id) DO NOTHING`,
			accountID, c.Mode, c.DelaySeconds, c.SupportsResume, c.SupportsLookup, c.UnknownStatus)
		return err
	}
	c = *cfg
	if c.Mode == "" {
		c.Mode = ModeImmediate
	}
	if !ValidMode(c.Mode) || c.DelaySeconds < 0 || c.DelaySeconds > 3600 {
		return errors.New("invalid mock configuration")
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO mock_accounts(account_id,mode,delay_seconds,supports_resume,supports_lookup,unknown_status)
 VALUES($1,$2,$3,$4,$5,$6)
 ON CONFLICT(account_id) DO UPDATE SET mode=EXCLUDED.mode,delay_seconds=EXCLUDED.delay_seconds,
 supports_resume=EXCLUDED.supports_resume,supports_lookup=EXCLUDED.supports_lookup,
 unknown_status=EXCLUDED.unknown_status,updated_at=clock_timestamp()`,
		accountID, c.Mode, c.DelaySeconds, c.SupportsResume, c.SupportsLookup, c.UnknownStatus)
	return err
}

// AdvanceClock shifts the mock account's persistent virtual clock forward.
func AdvanceClock(ctx context.Context, tx *sql.Tx, accountID string, deltaSeconds int64) (time.Time, error) {
	if err := requireDemo(ctx, tx); err != nil {
		return time.Time{}, err
	}
	var vnow time.Time
	err := tx.QueryRowContext(ctx, `UPDATE mock_accounts SET clock_offset_seconds=clock_offset_seconds+$2,updated_at=clock_timestamp()
 WHERE account_id=$1 RETURNING clock_timestamp()+make_interval(secs=>clock_offset_seconds::double precision)`,
		accountID, deltaSeconds).Scan(&vnow)
	return vnow.UTC(), err
}

// ReadState returns the current persisted mock settings and virtual clock.
func ReadState(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, accountID string) (State, error) {
	var s State
	err := q.QueryRowContext(ctx, `SELECT m.mode,m.delay_seconds,m.supports_resume,m.supports_lookup,m.unknown_status,
 m.clock_offset_seconds,clock_timestamp()+make_interval(secs=>m.clock_offset_seconds::double precision),
 (SELECT count(*) FROM mock_instances i WHERE i.account_id=m.account_id),
 (SELECT count(*) FROM mock_operations o WHERE o.account_id=m.account_id)
 FROM mock_accounts m WHERE m.account_id=$1`, accountID).Scan(
		&s.Mode, &s.DelaySeconds, &s.SupportsResume, &s.SupportsLookup, &s.UnknownStatus,
		&s.ClockOffsetSeconds, &s.VirtualNow, &s.InstanceCount, &s.OperationCount,
	)
	if err == nil {
		s.VirtualNow = s.VirtualNow.UTC()
	}
	return s, err
}

type accountRow struct {
	mode             string
	delaySeconds     int
	supportsResume   bool
	supportsLookup   bool
	unknownStatus    bool
	staleSyncPending bool
	staleSnapshotRaw []byte
	vnow             time.Time
}

func lockAccount(ctx context.Context, tx *sql.Tx, accountID string) (accountRow, error) {
	if err := requireDemo(ctx, tx); err != nil {
		return accountRow{}, err
	}
	// Auto-initialize mock_accounts row if the upstream account is a mock account.
	_, err := tx.ExecContext(ctx, `INSERT INTO mock_accounts(account_id)
 SELECT id FROM upstream_accounts WHERE id=$1 AND plugin_id='mock'
 ON CONFLICT(account_id) DO NOTHING`, accountID)
	if err != nil {
		return accountRow{}, err
	}
	var r accountRow
	err = tx.QueryRowContext(ctx, `SELECT mode,delay_seconds,supports_resume,supports_lookup,unknown_status,
 stale_sync_pending,stale_snapshot,clock_timestamp()+make_interval(secs=>clock_offset_seconds::double precision)
 FROM mock_accounts WHERE account_id=$1 FOR UPDATE`, accountID).Scan(
		&r.mode, &r.delaySeconds, &r.supportsResume, &r.supportsLookup, &r.unknownStatus,
		&r.staleSyncPending, &r.staleSnapshotRaw, &r.vnow,
	)
	if err == nil {
		r.vnow = r.vnow.UTC()
	}
	return r, err
}

func (a Adapter) Capabilities(ctx context.Context, account upstream.AccountRef) (upstream.CapabilitySet, error) {
	if account.Environment != "" && account.Environment != "demo" {
		return upstream.CapabilitySet{}, upstream.ErrForbiddenMock
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return upstream.CapabilitySet{}, err
	}
	defer tx.Rollback()
	acc, err := lockAccount(ctx, tx, account.AccountID)
	if err != nil {
		return upstream.CapabilitySet{}, err
	}
	if err := tx.Commit(); err != nil {
		return upstream.CapabilitySet{}, err
	}
	return upstream.CapabilitySet{
		Catalog:        true,
		AdapterVersion: a.Version(),
		Cycles:         []string{"month", "quarter", "year"},
		Provision:      true,
		Renew:          true,
		Suspend:        true,
		Resume:         acc.supportsResume,
		Terminate:      true,
		SyncStatus:     true,
		Power:          true,
		Reinstall:      true,
		ResetPassword:  true,
		VNC:            true,
		Monitor:        true,
		OSList:         true,
		HostDetail:     true,
		PowerStatus:    true,
		Idempotent:     true,
		AsyncQuery:     acc.supportsLookup,
	}, nil
}

type storedOp struct {
	requestKey   string
	operationID  string
	remoteTaskID string
	action       string
	remoteID     string
	serviceRef   string
	outcome      string
	errorCode    string
	safeMessage  string
	effectiveAt  sql.NullTime
	expiresAt    sql.NullTime
	revision     int64
	completeAt   sql.NullTime
	payload      []byte
}

func loadOp(ctx context.Context, tx *sql.Tx, accountID, requestKey, remoteTaskID string) (storedOp, bool, error) {
	var op storedOp
	query := `SELECT request_key,operation_id,remote_task_id,action,remote_id,service_ref,outcome,error_code,safe_message,
 effective_at,expires_at,revision,complete_at,payload FROM mock_operations WHERE account_id=$1 AND `
	arg := requestKey
	if requestKey != "" {
		query += "request_key=$2 FOR UPDATE"
	} else {
		query += "remote_task_id=$2 FOR UPDATE"
		arg = remoteTaskID
	}
	err := tx.QueryRowContext(ctx, query, accountID, arg).Scan(
		&op.requestKey, &op.operationID, &op.remoteTaskID, &op.action, &op.remoteID, &op.serviceRef,
		&op.outcome, &op.errorCode, &op.safeMessage, &op.effectiveAt, &op.expiresAt, &op.revision,
		&op.completeAt, &op.payload,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return op, false, nil
	}
	return op, err == nil, err
}

func opToResult(op storedOp, vnow time.Time) upstream.OperationResult {
	res := upstream.OperationResult{
		Outcome:      upstream.Outcome(op.outcome),
		RemoteID:     op.remoteID,
		RemoteTaskID: op.remoteTaskID,
		Revision:     op.revision,
		ErrorCode:    upstream.ErrorCode(op.errorCode),
		SafeMessage:  op.safeMessage,
	}
	if op.effectiveAt.Valid {
		t := op.effectiveAt.Time.UTC()
		res.EffectiveAt = &t
	}
	if op.expiresAt.Valid {
		t := op.expiresAt.Time.UTC()
		res.ExpiresAt = &t
	}
	if res.Outcome == upstream.OutcomePending && op.completeAt.Valid && op.completeAt.Time.After(vnow) {
		res.RetryAfter = op.completeAt.Time.Sub(vnow)
	}
	return res
}

type pendingPayload struct {
	RemoteSKU  string            `json:"remoteSku,omitempty"`
	Options    map[string]string `json:"options,omitempty"`
	Cycle      string            `json:"cycle,omitempty"`
	CycleCount int               `json:"cycleCount,omitempty"`
	ReasonCode string            `json:"reasonCode,omitempty"`
	IntentID   string            `json:"intentId,omitempty"`
}

func captureStaleSnapshot(ctx context.Context, tx *sql.Tx, accountID, remoteID string) error {
	var snap upstream.ServiceSnapshot
	var expires time.Time
	err := tx.QueryRowContext(ctx, `SELECT remote_id,status,raw_status,suspend_reason,expires_at,revision,updated_at
 FROM mock_instances WHERE account_id=$1 AND remote_id=$2`, accountID, remoteID).Scan(
		&snap.RemoteID, &snap.Status, &snap.RawStatus, &snap.SuspendReason, &expires, &snap.Revision, &snap.ObservedAt,
	)
	if err != nil {
		return err
	}
	exp := expires.UTC()
	snap.ExpiresAt = &exp
	snap.ObservedAt = snap.ObservedAt.UTC()
	snap.Found = true
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE mock_accounts SET stale_sync_pending=true,stale_snapshot=$2::jsonb WHERE account_id=$1`, accountID, string(raw))
	return err
}

func applyMutation(ctx context.Context, tx *sql.Tx, accountID string, acc accountRow, op *storedOp, p pendingPayload) error {
	switch op.action {
	case "provision":
		expires := upstream.AddCycle(acc.vnow, p.Cycle, 1)
		opts, _ := json.Marshal(p.Options)
		if len(opts) == 0 || string(opts) == "null" {
			opts = []byte("{}")
		}
		var remoteID string
		var gotExp time.Time
		var rev int64
		err := tx.QueryRowContext(ctx, `INSERT INTO mock_instances(account_id,remote_id,service_ref,remote_sku,options,status,raw_status,expires_at,revision,updated_at)
 VALUES($1,$2,$3,$4,$5::jsonb,'active','running',$6,1,$7)
 ON CONFLICT(account_id,service_ref) DO UPDATE SET updated_at=mock_instances.updated_at
 RETURNING remote_id,expires_at,revision`,
			accountID, op.remoteID, op.serviceRef, p.RemoteSKU, string(opts), expires, acc.vnow).Scan(&remoteID, &gotExp, &rev)
		if err != nil {
			return err
		}
		op.remoteID = remoteID
		op.outcome = string(upstream.OutcomeSucceeded)
		op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
		op.expiresAt = sql.NullTime{Time: gotExp.UTC(), Valid: true}
		op.revision = rev
		op.safeMessage = "模拟实例已开通"
		return nil

	case "renew":
		var status string
		var curExp time.Time
		var rev int64
		err := tx.QueryRowContext(ctx, `SELECT status,expires_at,revision FROM mock_instances WHERE account_id=$1 AND remote_id=$2 FOR UPDATE`,
			accountID, op.remoteID).Scan(&status, &curExp, &rev)
		if errors.Is(err, sql.ErrNoRows) {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrNotFound)
			op.safeMessage = "模拟实例不存在"
			return nil
		}
		if err != nil {
			return err
		}
		if status == upstream.StatusTerminated {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrConflict)
			op.safeMessage = "已终止的模拟实例无法续费"
			return nil
		}
		if acc.mode == ModeOutOfOrder {
			if err := captureStaleSnapshot(ctx, tx, accountID, op.remoteID); err != nil {
				return err
			}
		}
		base := curExp.UTC()
		if acc.vnow.After(base) {
			base = acc.vnow
		}
		nextExp := upstream.AddCycle(base, p.Cycle, p.CycleCount)
		err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET expires_at=$3,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, op.remoteID, nextExp, acc.vnow).Scan(&rev)
		if err != nil {
			return err
		}
		op.outcome = string(upstream.OutcomeSucceeded)
		op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
		op.expiresAt = sql.NullTime{Time: nextExp, Valid: true}
		op.revision = rev
		op.safeMessage = "模拟实例已续费"
		return nil

	case "suspend":
		var status string
		var rev int64
		err := tx.QueryRowContext(ctx, `SELECT status,revision FROM mock_instances WHERE account_id=$1 AND remote_id=$2 FOR UPDATE`,
			accountID, op.remoteID).Scan(&status, &rev)
		if errors.Is(err, sql.ErrNoRows) {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrNotFound)
			op.safeMessage = "模拟实例不存在"
			return nil
		}
		if err != nil {
			return err
		}
		if status == upstream.StatusTerminated {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrConflict)
			op.safeMessage = "已终止的模拟实例无法暂停"
			return nil
		}
		if acc.mode == ModeOutOfOrder {
			if err := captureStaleSnapshot(ctx, tx, accountID, op.remoteID); err != nil {
				return err
			}
		}
		if status != upstream.StatusSuspended {
			err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET status='suspended',raw_status='paused',suspend_reason=$3,revision=revision+1,updated_at=$4
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, op.remoteID, p.ReasonCode, acc.vnow).Scan(&rev)
			if err != nil {
				return err
			}
		}
		op.outcome = string(upstream.OutcomeSucceeded)
		op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
		op.revision = rev
		op.safeMessage = "模拟实例已暂停"
		return nil

	case "resume":
		if !acc.supportsResume {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrNotSupported)
			op.safeMessage = "模拟适配器不支持恢复"
			return nil
		}
		var status string
		var rev int64
		err := tx.QueryRowContext(ctx, `SELECT status,revision FROM mock_instances WHERE account_id=$1 AND remote_id=$2 FOR UPDATE`,
			accountID, op.remoteID).Scan(&status, &rev)
		if errors.Is(err, sql.ErrNoRows) {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrNotFound)
			op.safeMessage = "模拟实例不存在"
			return nil
		}
		if err != nil {
			return err
		}
		if status == upstream.StatusTerminated {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrConflict)
			op.safeMessage = "已终止的模拟实例无法恢复"
			return nil
		}
		if status != upstream.StatusActive {
			err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET status='active',raw_status='running',suspend_reason='',revision=revision+1,updated_at=$3
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, op.remoteID, acc.vnow).Scan(&rev)
			if err != nil {
				return err
			}
		}
		op.outcome = string(upstream.OutcomeSucceeded)
		op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
		op.revision = rev
		op.safeMessage = "模拟实例已恢复"
		return nil

	case "terminate":
		if p.IntentID == "" {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrInvalidRequest)
			op.safeMessage = "缺少终止意图 ID"
			return nil
		}
		var status string
		var rev int64
		err := tx.QueryRowContext(ctx, `SELECT status,revision FROM mock_instances WHERE account_id=$1 AND remote_id=$2 FOR UPDATE`,
			accountID, op.remoteID).Scan(&status, &rev)
		if errors.Is(err, sql.ErrNoRows) {
			op.outcome = string(upstream.OutcomeRejected)
			op.errorCode = string(upstream.ErrNotFound)
			op.safeMessage = "模拟实例不存在"
			return nil
		}
		if err != nil {
			return err
		}
		if acc.mode == ModeOutOfOrder && status != upstream.StatusTerminated {
			if err := captureStaleSnapshot(ctx, tx, accountID, op.remoteID); err != nil {
				return err
			}
		}
		if status != upstream.StatusTerminated {
			err = tx.QueryRowContext(ctx, `UPDATE mock_instances SET status='terminated',raw_status='destroyed',revision=revision+1,updated_at=$3
 WHERE account_id=$1 AND remote_id=$2 RETURNING revision`, accountID, op.remoteID, acc.vnow).Scan(&rev)
			if err != nil {
				return err
			}
		}
		op.outcome = string(upstream.OutcomeSucceeded)
		op.effectiveAt = sql.NullTime{Time: acc.vnow, Valid: true}
		op.revision = rev
		op.safeMessage = "模拟实例已终止"
		return nil
	default:
		return errors.New("unsupported mock action")
	}
}

func (a Adapter) execute(ctx context.Context, accountID, action, remoteID string, header upstream.OperationHeader, p pendingPayload) (upstream.OperationResult, error) {
	if header.OperationID == "" || header.IdempotencyKey == "" || header.ServiceID == "" || header.ExpectedVersion < 1 {
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "缺少操作请求头"}, nil
	}
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	defer tx.Rollback()
	acc, err := lockAccount(ctx, tx, accountID)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	existing, found, err := loadOp(ctx, tx, accountID, header.IdempotencyKey, "")
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if found && existing.outcome != string(upstream.OutcomeRejected) {
		if existing.outcome == string(upstream.OutcomePending) && existing.completeAt.Valid && !acc.vnow.Before(existing.completeAt.Time) {
			var saved pendingPayload
			_ = json.Unmarshal(existing.payload, &saved)
			if err := applyMutation(ctx, tx, accountID, acc, &existing, saved); err != nil {
				return upstream.OperationResult{}, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE mock_operations SET remote_id=$3,outcome=$4,error_code=$5,safe_message=$6,
 effective_at=$7,expires_at=$8,revision=$9 WHERE account_id=$1 AND request_key=$2`,
				accountID, existing.requestKey, existing.remoteID, existing.outcome, existing.errorCode, existing.safeMessage,
				existing.effectiveAt, existing.expiresAt, existing.revision); err != nil {
				return upstream.OperationResult{}, err
			}
		}
		if err := tx.Commit(); err != nil {
			return upstream.OperationResult{}, err
		}
		return opToResult(existing, acc.vnow), nil
	}

	rawPayload, err := json.Marshal(p)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	op := storedOp{
		requestKey:   header.IdempotencyKey,
		operationID:  header.OperationID,
		remoteTaskID: "mock-task-" + strings.ReplaceAll(header.OperationID, "-", "")[:16],
		action:       action,
		remoteID:     remoteID,
		serviceRef:   header.ServiceID,
		payload:      rawPayload,
	}

	simulateDisconnect := false
	switch {
	case action == "resume" && !acc.supportsResume:
		op.outcome = string(upstream.OutcomeRejected)
		op.errorCode = string(upstream.ErrNotSupported)
		op.safeMessage = "模拟适配器不支持恢复"
	case acc.mode == ModeQuotaExceeded:
		op.outcome = string(upstream.OutcomeRejected)
		op.errorCode = string(upstream.ErrQuotaExceeded)
		op.safeMessage = "模拟上游额度不足"
	case acc.mode == ModeDelayed:
		if action == "provision" && op.remoteID == "" {
			op.remoteID = "mock-vm-" + strings.ReplaceAll(header.ServiceID, "-", "")[:12]
		}
		op.outcome = string(upstream.OutcomePending)
		op.completeAt = sql.NullTime{Time: acc.vnow.Add(time.Duration(acc.delaySeconds) * time.Second), Valid: true}
		op.safeMessage = fmt.Sprintf("模拟操作已受理，预计 %d 秒后完成", acc.delaySeconds)
	default:
		if action == "provision" && op.remoteID == "" {
			op.remoteID = "mock-vm-" + strings.ReplaceAll(header.ServiceID, "-", "")[:12]
		}
		if err := applyMutation(ctx, tx, accountID, acc, &op, p); err != nil {
			return upstream.OperationResult{}, err
		}
		if acc.mode == ModeDisconnect && op.outcome == string(upstream.OutcomeSucceeded) {
			simulateDisconnect = true
		}
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO mock_operations(account_id,request_key,operation_id,remote_task_id,action,remote_id,service_ref,
 outcome,error_code,safe_message,effective_at,expires_at,revision,complete_at,payload,created_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15::jsonb,$16)
 ON CONFLICT(account_id,request_key) DO UPDATE SET remote_id=EXCLUDED.remote_id,outcome=EXCLUDED.outcome,
 error_code=EXCLUDED.error_code,safe_message=EXCLUDED.safe_message,effective_at=EXCLUDED.effective_at,
 expires_at=EXCLUDED.expires_at,revision=EXCLUDED.revision,complete_at=EXCLUDED.complete_at,payload=EXCLUDED.payload`,
		accountID, op.requestKey, op.operationID, op.remoteTaskID, op.action, op.remoteID, op.serviceRef,
		op.outcome, op.errorCode, op.safeMessage, op.effectiveAt, op.expiresAt, op.revision, op.completeAt, string(rawPayload), acc.vnow)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return upstream.OperationResult{}, err
	}
	if simulateDisconnect {
		// Mutation was accepted and durably committed, but response was lost in transit.
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrUnavailable,
			SafeMessage: "模拟上游已受理后断连",
		}, nil
	}
	return opToResult(op, acc.vnow), nil
}

func (a Adapter) Provision(ctx context.Context, req upstream.ProvisionRequest) (upstream.OperationResult, error) {
	return a.execute(ctx, req.AccountID, "provision", "", req.OperationHeader, pendingPayload{
		RemoteSKU: req.RemoteSKU, Options: req.Options, Cycle: req.Cycle,
	})
}

func (a Adapter) Renew(ctx context.Context, req upstream.RenewRequest) (upstream.OperationResult, error) {
	return a.execute(ctx, req.Instance.AccountID, "renew", req.Instance.RemoteID, req.OperationHeader, pendingPayload{
		Cycle: req.CycleUnit, CycleCount: req.CycleCount,
	})
}

func (a Adapter) Suspend(ctx context.Context, req upstream.SuspendRequest) (upstream.OperationResult, error) {
	return a.execute(ctx, req.Instance.AccountID, "suspend", req.Instance.RemoteID, req.OperationHeader, pendingPayload{
		ReasonCode: req.ReasonCode,
	})
}

func (a Adapter) Resume(ctx context.Context, req upstream.ResumeRequest) (upstream.OperationResult, error) {
	return a.execute(ctx, req.Instance.AccountID, "resume", req.Instance.RemoteID, req.OperationHeader, pendingPayload{
		ReasonCode: req.ReasonCode,
	})
}

func (a Adapter) Terminate(ctx context.Context, req upstream.TerminateRequest) (upstream.OperationResult, error) {
	return a.execute(ctx, req.Instance.AccountID, "terminate", req.Instance.RemoteID, req.OperationHeader, pendingPayload{
		IntentID: req.IntentID, ReasonCode: req.ReasonCode,
	})
}

func (a Adapter) LookupOperation(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	defer tx.Rollback()
	acc, err := lockAccount(ctx, tx, ref.AccountID)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if !acc.supportsLookup {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrNotSupported,
			SafeMessage: "模拟适配器已关闭对查",
		}, nil
	}
	op, found, err := loadOp(ctx, tx, ref.AccountID, ref.IdempotencyKey, ref.RemoteTaskID)
	if err != nil {
		return upstream.OperationResult{}, err
	}
	if !found && ref.RemoteTaskID != "" && ref.IdempotencyKey != "" {
		op, found, err = loadOp(ctx, tx, ref.AccountID, "", ref.RemoteTaskID)
		if err != nil {
			return upstream.OperationResult{}, err
		}
	}
	if !found && ref.Action == "provision" && ref.ServiceID != "" {
		err = tx.QueryRowContext(ctx, `SELECT request_key,operation_id,remote_task_id,action,remote_id,service_ref,outcome,error_code,safe_message,
 effective_at,expires_at,revision,complete_at,payload FROM mock_operations
 WHERE account_id=$1 AND service_ref=$2 AND action='provision' ORDER BY created_at DESC LIMIT 1 FOR UPDATE`,
			ref.AccountID, ref.ServiceID).Scan(
			&op.requestKey, &op.operationID, &op.remoteTaskID, &op.action, &op.remoteID, &op.serviceRef,
			&op.outcome, &op.errorCode, &op.safeMessage, &op.effectiveAt, &op.expiresAt, &op.revision,
			&op.completeAt, &op.payload,
		)
		if err == nil {
			found = true
		} else if !errors.Is(err, sql.ErrNoRows) {
			return upstream.OperationResult{}, err
		}
	}
	if !found {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeRejected,
			ErrorCode:   upstream.ErrNotFound,
			SafeMessage: "模拟上游未找到该操作",
		}, nil
	}
	if op.outcome == string(upstream.OutcomePending) && op.completeAt.Valid && !acc.vnow.Before(op.completeAt.Time) {
		var saved pendingPayload
		_ = json.Unmarshal(op.payload, &saved)
		if err := applyMutation(ctx, tx, ref.AccountID, acc, &op, saved); err != nil {
			return upstream.OperationResult{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mock_operations SET remote_id=$3,outcome=$4,error_code=$5,safe_message=$6,
 effective_at=$7,expires_at=$8,revision=$9 WHERE account_id=$1 AND request_key=$2`,
			ref.AccountID, op.requestKey, op.remoteID, op.outcome, op.errorCode, op.safeMessage,
			op.effectiveAt, op.expiresAt, op.revision); err != nil {
			return upstream.OperationResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return upstream.OperationResult{}, err
	}
	return opToResult(op, acc.vnow), nil
}

func (a Adapter) SyncStatus(ctx context.Context, ref upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	defer tx.Rollback()
	acc, err := lockAccount(ctx, tx, ref.AccountID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	if acc.mode == ModeOutOfOrder && acc.staleSyncPending && len(acc.staleSnapshotRaw) > 0 {
		var stale upstream.ServiceSnapshot
		if json.Unmarshal(acc.staleSnapshotRaw, &stale) == nil && stale.RemoteID == ref.RemoteID {
			if _, err := tx.ExecContext(ctx, `UPDATE mock_accounts SET stale_sync_pending=false WHERE account_id=$1`, ref.AccountID); err != nil {
				return upstream.ServiceSnapshot{}, err
			}
			if err := tx.Commit(); err != nil {
				return upstream.ServiceSnapshot{}, err
			}
			return stale, nil
		}
	}
	var snap upstream.ServiceSnapshot
	var expires time.Time
	err = tx.QueryRowContext(ctx, `SELECT remote_id,status,raw_status,suspend_reason,expires_at,revision,updated_at
 FROM mock_instances WHERE account_id=$1 AND remote_id=$2`, ref.AccountID, ref.RemoteID).Scan(
		&snap.RemoteID, &snap.Status, &snap.RawStatus, &snap.SuspendReason, &expires, &snap.Revision, &snap.ObservedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		if err := tx.Commit(); err != nil {
			return upstream.ServiceSnapshot{}, err
		}
		return upstream.ServiceSnapshot{RemoteID: ref.RemoteID, Found: false, ObservedAt: acc.vnow}, nil
	}
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	if err := tx.Commit(); err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	exp := expires.UTC()
	snap.ExpiresAt = &exp
	snap.ObservedAt = snap.ObservedAt.UTC()
	snap.Found = true
	if acc.unknownStatus && snap.Status != upstream.StatusTerminated {
		snap.Status = upstream.StatusUnknown
		snap.RawStatus = "remote_unrecognized_state"
	}
	return snap, nil
}

func (a Adapter) ListCatalog(ctx context.Context, account upstream.AccountRef) ([]upstream.CatalogItem, error) {
	if account.Environment != "demo" {
		return nil, upstream.ErrForbiddenMock
	}
	return []upstream.CatalogItem{
		{RemoteSKU: "demo-1", Group: "通用型", Name: "轻量计算", Description: "日常开发与测试", CPU: 2, MemoryMB: 2048, DiskGB: 40, BandwidthMbps: 10, IPCount: 1, Region: "一区", Costs: map[string]string{"month": "1000", "quarter": "2800", "year": "10000"}, Stock: 12, Available: true, Systems: []string{"标准系统", "精简系统"}},
		{RemoteSKU: "demo-2", Group: "通用型", Name: "标准计算", CPU: 4, MemoryMB: 8192, DiskGB: 80, BandwidthMbps: 30, IPCount: 1, Region: "二区", Costs: map[string]string{"month": "3000"}, Stock: -1, Available: true},
		{RemoteSKU: "demo-3", Group: "存储型", Name: "大容量存储", CPU: 4, MemoryMB: 4096, DiskGB: 500, BandwidthMbps: 50, IPCount: 2, Region: "一区", Costs: map[string]string{"month": "4000"}, Stock: 0, Available: true},
	}, nil
}
