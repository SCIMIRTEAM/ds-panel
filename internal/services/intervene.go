package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"ds-panel/internal/catalog"
	"ds-panel/internal/ledger"
	"ds-panel/internal/orders"
	"ds-panel/internal/payments"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
	"github.com/lib/pq"
)

type LookupTarget struct {
	OperationID  string
	ServiceID    string
	AccountID    string
	PluginID     string
	OrderID      sql.NullString
	Action       string
	RequestKey   string
	RemoteTaskID string
	RemoteID     sql.NullString
	ReasonCode   string
	SvcExpiresAt sql.NullTime
}

// PrepareLookup reads the target operation inside an authorized read transaction
// before invoking LookupOperation outside any database transaction.
func (s Store) PrepareLookup(ctx context.Context, in InterventionInput) (LookupTarget, error) {
	if !catalog.ValidID(in.OperationID) || !cleanText(in.Reason, 256) || !cleanText(in.Evidence, 1000) {
		return LookupTarget{}, ErrInvalid
	}
	var t LookupTarget
	var state string
	err := s.Tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,
 op.request_key,op.remote_task_id,s.remote_id,op.reason_code,s.expires_at,op.state
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1`, in.OperationID).Scan(
		&t.OperationID, &t.ServiceID, &t.AccountID, &t.PluginID, &t.OrderID, &t.Action,
		&t.RequestKey, &t.RemoteTaskID, &t.RemoteID, &t.ReasonCode, &t.SvcExpiresAt, &state,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LookupTarget{}, ErrMissing
	}
	if err != nil {
		return LookupTarget{}, err
	}
	if state == "succeeded" || state == "refunded" || state == "running" {
		return LookupTarget{}, ErrConflict
	}
	return t, nil
}

// ApplyManualLookup persists the intervention audit and applies the real
// LookupOperation result obtained outside the transaction.
func (s Store) ApplyManualLookup(ctx context.Context, requestID string, in InterventionInput, res upstream.OperationResult, caps upstream.CapabilitySet) (OperationSummary, error) {
	var c claimedOp
	var svcStatus, suspendReason string
	var syncMinutes int
	var orderID sql.NullString
	var state string
	var now time.Time
	err := s.Tx.QueryRowContext(ctx, `SELECT op.order_item_id FROM service_operations op WHERE op.id=$1`, in.OperationID).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	if orderID.Valid {
		if _, err = s.Tx.ExecContext(ctx, "SELECT id FROM orders WHERE id=$1 FOR UPDATE", orderID.String); err != nil {
			return OperationSummary{}, err
		}
	}
	err = s.Tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,
 op.request_key,op.remote_task_id,s.remote_id,op.reason_code,op.state,op.lookup_attempts,
 coalesce(op.first_sent_at,clock_timestamp()),s.status,s.suspend_reason,a.sync_minutes,clock_timestamp()
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1 FOR UPDATE OF s, op`, in.OperationID).Scan(
		&c.id, &c.serviceID, &c.accountID, &c.pluginID, &c.orderID, &c.action,
		&c.requestKey, &c.remoteTaskID, &c.remoteID, &c.reasonCode, &state, &c.lookupAttempts,
		&c.firstSentAt, &svcStatus, &suspendReason, &syncMinutes, &now,
	)
	if err != nil {
		return OperationSummary{}, err
	}
	if state == "succeeded" || state == "refunded" || state == "running" {
		return OperationSummary{}, ErrConflict
	}

	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,request_id)
 VALUES($1,$2,$3,'lookup',$4,$5,$6)`, c.id, c.serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), requestID); err != nil {
		return OperationSummary{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message,actor,evidence)
 VALUES($1,$2,'manual_lookup',$3,$4,$5,$6,jsonb_build_object('reason',$7::text,'evidence',$8::text))`,
		c.id, c.serviceID, string(res.Outcome), string(res.ErrorCode), res.SafeMessage, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence)); err != nil {
		return OperationSummary{}, err
	}
	// If already in manual and lookup still returned unknown, stay in manual without resetting.
	if state == "manual" && res.Outcome == upstream.OutcomeUnknown {
		if _, err = s.Tx.ExecContext(ctx, `UPDATE service_operations SET lookup_attempts=lookup_attempts+1,error_code=$2,safe_message=$3,updated_at=clock_timestamp() WHERE id=$1`,
			c.id, string(res.ErrorCode), res.SafeMessage); err != nil {
			return OperationSummary{}, err
		}
	} else {
		if err = applyNormalizedToTx(ctx, s.Tx, c, svcStatus, suspendReason, syncMinutes, now.UTC(), res, caps, true, DefaultEscalationTimeout, nil); err != nil {
			return OperationSummary{}, err
		}
	}
	var out OperationSummary
	err = s.Tx.QueryRowContext(ctx, `SELECT id,action,state,error_code,safe_message,attempts FROM service_operations WHERE id=$1`, c.id).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	return out, err
}

// PrepareLink validates a provision operation and remote ID uniqueness before
// verifying the remote instance via SyncStatus outside the transaction.
func (s Store) PrepareLink(ctx context.Context, in LinkInput) (LookupTarget, error) {
	remoteID := strings.TrimSpace(in.RemoteID)
	if !catalog.ValidID(in.OperationID) || !cleanText(remoteID, 128) || !cleanText(in.Reason, 256) || !cleanText(in.Evidence, 1000) {
		return LookupTarget{}, ErrInvalid
	}
	var t LookupTarget
	var state string
	err := s.Tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,s.remote_id,op.state
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1`, in.OperationID).Scan(
		&t.OperationID, &t.ServiceID, &t.AccountID, &t.PluginID, &t.OrderID, &t.Action, &t.RemoteID, &state,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LookupTarget{}, ErrMissing
	}
	if err != nil {
		return LookupTarget{}, err
	}
	if t.Action != "provision" || t.RemoteID.Valid || (state != "manual" && state != "uncertain" && state != "checking") {
		return LookupTarget{}, ErrConflict
	}
	var taken bool
	if err = s.Tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT FROM services WHERE account_id=$1 AND remote_id=$2)", t.AccountID, remoteID).Scan(&taken); err != nil {
		return LookupTarget{}, err
	}
	if taken {
		return LookupTarget{}, ErrRemoteLinked
	}
	return t, nil
}

// ApplyManualLink binds a verified remote resource to an unlinked provision
// operation, enforcing account + remoteId uniqueness and verified remote state.
func (s Store) ApplyManualLink(ctx context.Context, requestID string, in LinkInput, snap upstream.ServiceSnapshot) (OperationSummary, error) {
	remoteID := strings.TrimSpace(in.RemoteID)
	if !snap.Found || snap.RemoteID != remoteID {
		return OperationSummary{}, ErrRemoteNotFound
	}
	var orderID sql.NullString
	err := s.Tx.QueryRowContext(ctx, "SELECT order_item_id FROM service_operations WHERE id=$1", in.OperationID).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	if orderID.Valid {
		if _, err = s.Tx.ExecContext(ctx, "SELECT id FROM orders WHERE id=$1 FOR UPDATE", orderID.String); err != nil {
			return OperationSummary{}, err
		}
	}
	var serviceID, accountID, action, state string
	var curRemote sql.NullString
	var syncMinutes int
	err = s.Tx.QueryRowContext(ctx, `SELECT op.service_id,op.account_id,op.action,op.state,s.remote_id,a.sync_minutes
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1 FOR UPDATE OF s, op`, in.OperationID).Scan(
		&serviceID, &accountID, &action, &state, &curRemote, &syncMinutes,
	)
	if err != nil {
		return OperationSummary{}, err
	}
	if action != "provision" || curRemote.Valid || (state != "manual" && state != "uncertain" && state != "checking") {
		return OperationSummary{}, ErrConflict
	}

	status := snap.Status
	trusted := status
	if status != upstream.StatusActive && status != upstream.StatusSuspended && status != upstream.StatusTerminated {
		status = upstream.StatusUnknown
		trusted = upstream.StatusProvisioning
	}
	_, err = s.Tx.ExecContext(ctx, `UPDATE services SET remote_id=$2,status=$3,last_trusted_status=$4,raw_remote_status=$5,
 expires_at=coalesce($6,expires_at),remote_revision=GREATEST(remote_revision,$7),observed_at=$8,last_change_at=$8,
 last_sync_at=clock_timestamp(),next_sync_at=clock_timestamp()+make_interval(mins=>$9),version=version+1,updated_at=clock_timestamp()
 WHERE id=$1`, serviceID, remoteID, status, trusted, snap.RawStatus, snap.ExpiresAt, snap.Revision, snap.ObservedAt.UTC(), syncMinutes)
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23505" {
			return OperationSummary{}, ErrRemoteLinked
		}
		return OperationSummary{}, err
	}
	if orderID.Valid {
		if _, err = s.Tx.ExecContext(ctx, `UPDATE orders SET delivery_state='succeeded',version=version+1 WHERE id=$1 AND pay_state='paid'`, orderID.String); err != nil {
			return OperationSummary{}, err
		}
	}
	if _, err = s.Tx.ExecContext(ctx, `UPDATE service_operations SET state='succeeded',result_outcome='succeeded',
 error_code='',safe_message='经人工核实并关联已有远端资源',lease_until=NULL,completed_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1`, in.OperationID); err != nil {
		return OperationSummary{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,remote_id,request_id)
 VALUES($1,$2,$3,'link_resource',$4,$5,$6,$7)`,
		in.OperationID, serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), remoteID, requestID); err != nil {
		return OperationSummary{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,message,actor,evidence)
 VALUES($1,$2,'manual_link','succeeded','人工核实并关联已有资源',$3,jsonb_build_object('remoteId',$4::text,'reason',$5::text,'evidence',$6::text))`,
		in.OperationID, serviceID, s.User, remoteID, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence)); err != nil {
		return OperationSummary{}, err
	}
	var out OperationSummary
	err = s.Tx.QueryRowContext(ctx, `SELECT id,action,state,error_code,safe_message,attempts FROM service_operations WHERE id=$1`, in.OperationID).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	return out, err
}

// ManualRetry re-queues a confirmed unexecuted operation reusing the exact
// original operationId, idempotencyKey, expectedVersion and frozen payload.
func (s Store) ManualRetry(ctx context.Context, requestID string, in InterventionInput) (OperationSummary, error) {
	if !catalog.ValidID(in.OperationID) || !cleanText(in.Reason, 256) || !cleanText(in.Evidence, 1000) {
		return OperationSummary{}, ErrInvalid
	}
	var orderID sql.NullString
	err := s.Tx.QueryRowContext(ctx, "SELECT order_item_id FROM service_operations WHERE id=$1", in.OperationID).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	}
	if err != nil {
		return OperationSummary{}, err
	}
	var payState string
	if orderID.Valid {
		if err = s.Tx.QueryRowContext(ctx, "SELECT pay_state FROM orders WHERE id=$1 FOR UPDATE", orderID.String).Scan(&payState); err != nil {
			return OperationSummary{}, err
		}
		if payState != "paid" {
			return OperationSummary{}, ErrRetryNotAllowed
		}
	}
	var serviceID, action, state, outcome string
	err = s.Tx.QueryRowContext(ctx, `SELECT op.service_id,op.action,op.state,op.result_outcome
 FROM service_operations op JOIN services s ON s.id=op.service_id WHERE op.id=$1 FOR UPDATE OF s, op`, in.OperationID).Scan(
		&serviceID, &action, &state, &outcome,
	)
	if err != nil {
		return OperationSummary{}, err
	}
	// Only allow retry when upstream explicitly rejected / confirmed unexecuted.
	if !(state == "rejected" || (state == "manual" && outcome == "rejected")) {
		return OperationSummary{}, ErrRetryNotAllowed
	}
	if _, err = s.Tx.ExecContext(ctx, `UPDATE service_operations SET state='queued',result_outcome='',error_code='',
 safe_message='经人工确认未执行，已按原操作键重新入队',checkpoint=CASE WHEN checkpoint IS NOT NULL THEN '{}'::jsonb ELSE NULL END,
 first_sent_at=NULL,next_check_at=clock_timestamp(),lease_until=NULL,completed_at=NULL,updated_at=clock_timestamp() WHERE id=$1`, in.OperationID); err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23505" {
			return OperationSummary{}, ErrOperationBusy
		}
		return OperationSummary{}, err
	}
	if orderID.Valid {
		if _, err = s.Tx.ExecContext(ctx, `UPDATE orders SET delivery_state='processing',version=version+1 WHERE id=$1 AND pay_state='paid'`, orderID.String); err != nil {
			return OperationSummary{}, err
		}
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,request_id)
 VALUES($1,$2,$3,'retry',$4,$5,$6)`, in.OperationID, serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), requestID); err != nil {
		return OperationSummary{}, err
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,message,actor,evidence)
 VALUES($1,$2,'manual_retry','经人工确认未执行，按原操作键重试',$3,jsonb_build_object('reason',$4::text,'evidence',$5::text))`,
		in.OperationID, serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence)); err != nil {
		return OperationSummary{}, err
	}
	var out OperationSummary
	err = s.Tx.QueryRowContext(ctx, `SELECT id,action,state,error_code,safe_message,attempts FROM service_operations WHERE id=$1`, in.OperationID).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	return out, err
}

// ManualRefund executes an audited full order refund for a confirmed
// unexecuted provision/renew operation, mutually exclusive with retry.
func (s Store) ManualRefund(ctx context.Context, requestID, key string, in InterventionInput) (payments.Result, error) {
	if !validKey.MatchString(key) {
		return payments.Result{}, ErrKeyRequired
	}
	if !catalog.ValidID(in.OperationID) || !cleanText(in.Reason, 256) || !cleanText(in.Evidence, 1000) {
		return payments.Result{}, ErrInvalid
	}
	var orderID sql.NullString
	err := s.Tx.QueryRowContext(ctx, "SELECT order_item_id FROM service_operations WHERE id=$1", in.OperationID).Scan(&orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return payments.Result{}, ErrMissing
	}
	if err != nil {
		return payments.Result{}, err
	}
	if !orderID.Valid {
		return payments.Result{}, ErrRefundNotAllowed
	}
	// Canonical lock order: orders -> payments -> accounts -> services -> service_operations.
	var orderVer int64
	var payState, deliveryState string
	err = s.Tx.QueryRowContext(ctx, "SELECT version,pay_state,delivery_state FROM orders WHERE id=$1 FOR UPDATE", orderID.String).Scan(&orderVer, &payState, &deliveryState)
	if err != nil {
		return payments.Result{}, err
	}
	var serviceID, action, state, outcome string
	var remoteID sql.NullString
	err = s.Tx.QueryRowContext(ctx, `SELECT op.service_id,op.action,op.state,op.result_outcome,s.remote_id
 FROM service_operations op JOIN services s ON s.id=op.service_id WHERE op.id=$1`, in.OperationID).Scan(
		&serviceID, &action, &state, &outcome, &remoteID,
	)
	if err != nil {
		return payments.Result{}, err
	}
	if payState != "paid" || !(state == "rejected" || (state == "manual" && outcome == "rejected")) {
		return payments.Result{}, ErrRefundNotAllowed
	}
	if action == "provision" && remoteID.Valid {
		return payments.Result{}, ErrRefundNotAllowed
	}
	if deliveryState == "uncertain" {
		if err = s.Tx.QueryRowContext(ctx, "UPDATE orders SET delivery_state='failed',version=version+1 WHERE id=$1 RETURNING version", orderID.String).Scan(&orderVer); err != nil {
			return payments.Result{}, err
		}
	}
	payStore := payments.Store{
		Store:     ledger.Store{Tx: s.Tx, Currency: s.Currency},
		Actor:     s.User,
		RequestID: requestID,
	}
	res, err := payStore.Reverse(ctx, payments.Refund{
		Change: orders.Change{ID: orderID.String, Version: orderVer},
		Reason: "undelivered",
	}, key)
	if err != nil {
		return payments.Result{}, err
	}
	// Re-verify under service -> operation locks (rolling back Reverse if violated).
	var verifiedState string
	var verifiedRemote sql.NullString
	if err = s.Tx.QueryRowContext(ctx, `SELECT s.remote_id,op.state FROM services s
 JOIN service_operations op ON op.service_id=s.id WHERE s.id=$1 AND op.id=$2 FOR UPDATE OF s, op`, serviceID, in.OperationID).Scan(&verifiedRemote, &verifiedState); err != nil {
		return payments.Result{}, err
	}
	if verifiedState != "refunded" || (action == "provision" && verifiedRemote.Valid) {
		return payments.Result{}, ErrRefundNotAllowed
	}
	if !res.Replay {
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,request_id)
 VALUES($1,$2,$3,'refund',$4,$5,$6)`, in.OperationID, serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), requestID); err != nil {
			return payments.Result{}, err
		}
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,message,actor,evidence)
 VALUES($1,$2,'manual_refund','refunded','经人工确认未执行并触发整单退款',$3,jsonb_build_object('reason',$4::text,'evidence',$5::text))`,
			in.OperationID, serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence)); err != nil {
			return payments.Result{}, err
		}
	}
	return res, nil
}

// PrepareClose validates an operation eligible for audited manual closeout
// before running live SyncStatus outside the database transaction.
func (s Store) PrepareClose(ctx context.Context, in CloseoutInput) (LookupTarget, error) {
	if !catalog.ValidID(in.OperationID) || !cleanText(in.Reason, 256) || !cleanText(in.Evidence, 1000) ||
		(in.Resolution != "verified_succeeded" && in.Resolution != "confirmed_unexecuted") {
		return LookupTarget{}, ErrInvalid
	}
	var t LookupTarget
	var state string
	err := s.Tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,
 op.request_key,op.remote_task_id,s.remote_id,op.reason_code,s.expires_at,op.state
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1`, in.OperationID).Scan(
		&t.OperationID, &t.ServiceID, &t.AccountID, &t.PluginID, &t.OrderID, &t.Action,
		&t.RequestKey, &t.RemoteTaskID, &t.RemoteID, &t.ReasonCode, &t.SvcExpiresAt, &state,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return LookupTarget{}, ErrMissing
	}
	if err != nil {
		return LookupTarget{}, err
	}
	if state != "manual" && state != "uncertain" && state != "checking" {
		return LookupTarget{}, ErrConflict
	}
	if in.Resolution == "verified_succeeded" && !t.RemoteID.Valid {
		// Provision without a remoteId must use manualLink (which verifies the
		// remote resource exists and is unique); never fake success without evidence.
		return LookupTarget{}, ErrEvidenceMismatch
	}
	if in.Resolution == "confirmed_unexecuted" && t.Action == "provision" && t.RemoteID.Valid {
		return LookupTarget{}, ErrEvidenceMismatch
	}
	return t, nil
}

// ApplyManualClose finalizes an audited manual closeout using live upstream
// SyncStatus evidence. It NEVER fabricates success without matching remote
// state/expiry evidence and NEVER bypasses the ledger.
func (s Store) ApplyManualClose(ctx context.Context, requestID string, in CloseoutInput, snap *upstream.ServiceSnapshot) (OperationSummary, error) {
	var orderID sql.NullString
	if err := s.Tx.QueryRowContext(ctx, "SELECT order_item_id FROM service_operations WHERE id=$1", in.OperationID).Scan(&orderID); errors.Is(err, sql.ErrNoRows) {
		return OperationSummary{}, ErrMissing
	} else if err != nil {
		return OperationSummary{}, err
	}
	if orderID.Valid {
		if _, err := s.Tx.ExecContext(ctx, "SELECT id FROM orders WHERE id=$1 FOR UPDATE", orderID.String); err != nil {
			return OperationSummary{}, err
		}
	}

	var c claimedOp
	var svcStatus, suspendReason, state string
	var syncMinutes int
	var payloadRaw []byte
	var now time.Time
	err := s.Tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,
 op.request_key,op.remote_task_id,s.remote_id,op.reason_code,op.state,op.request_payload,
 s.status,s.suspend_reason,s.expires_at,a.sync_minutes,clock_timestamp()
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE op.id=$1 FOR UPDATE OF s, op`, in.OperationID).Scan(
		&c.id, &c.serviceID, &c.accountID, &c.pluginID, &c.orderID, &c.action,
		&c.requestKey, &c.remoteTaskID, &c.remoteID, &c.reasonCode, &state, &payloadRaw,
		&svcStatus, &suspendReason, &c.svcExpiresAt, &syncMinutes, &now,
	)
	if err != nil {
		return OperationSummary{}, err
	}
	if state != "manual" && state != "uncertain" && state != "checking" {
		return OperationSummary{}, ErrConflict
	}
	now = now.UTC()

	var prevExp *time.Time
	if c.action == "renew" {
		var rp struct {
			PreviousExpiresAt *time.Time `json:"previousExpiresAt"`
		}
		_ = json.Unmarshal(payloadRaw, &rp)
		if rp.PreviousExpiresAt != nil {
			t := rp.PreviousExpiresAt.UTC()
			prevExp = &t
		} else if c.svcExpiresAt.Valid {
			t := c.svcExpiresAt.Time.UTC()
			prevExp = &t
		}
	}

	if in.Resolution == "verified_succeeded" {
		if snap == nil || !snap.Found || !c.remoteID.Valid {
			return OperationSummary{}, ErrEvidenceMismatch
		}
		obs := snap.ObservedAt.UTC()
		if obs.IsZero() {
			obs = now
		}
		verified := false
		switch c.action {
		case "renew":
			verified = snap.ExpiresAt != nil && (prevExp == nil || snap.ExpiresAt.UTC().After(*prevExp))
		case "suspend":
			verified = snap.Status == upstream.StatusSuspended
		case "resume":
			verified = snap.Status == upstream.StatusActive
		case "terminate":
			verified = snap.Status == upstream.StatusTerminated
		case "provision":
			verified = snap.Status == upstream.StatusActive && snap.ExpiresAt != nil
		}
		if !verified {
			return OperationSummary{}, ErrEvidenceMismatch
		}
		res := upstream.NormalizeResult(c.action, upstream.OperationResult{
			Outcome:     upstream.OutcomeSucceeded,
			RemoteID:    c.remoteID.String,
			EffectiveAt: &obs,
			ExpiresAt:   snap.ExpiresAt,
			Revision:    snap.Revision,
			SafeMessage: "经人工同步核验远端实况确认成功结案",
		}, nil, prevExp)
		if res.Outcome != upstream.OutcomeSucceeded {
			return OperationSummary{}, ErrEvidenceMismatch
		}
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,remote_id,request_id)
 VALUES($1,$2,$3,'close_verified',$4,$5,$6,$7)`,
			c.id, c.serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), c.remoteID.String, requestID); err != nil {
			return OperationSummary{}, err
		}
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,message,actor,evidence)
 VALUES($1,$2,'manual_close','succeeded','经人工同步核验远端实况确认成功结案',$3,jsonb_build_object('reason',$4::text,'evidence',$5::text,'remoteStatus',$6::text))`,
			c.id, c.serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), snap.Status); err != nil {
			return OperationSummary{}, err
		}
		if err = applyNormalizedToTx(ctx, s.Tx, c, svcStatus, suspendReason, syncMinutes, now, res, upstream.CapabilitySet{}, true, DefaultEscalationTimeout, nil); err != nil {
			return OperationSummary{}, err
		}
	} else {
		// confirmed_unexecuted: reject if live upstream evidence contradicts unexecuted claim!
		if c.action == "provision" && c.remoteID.Valid {
			return OperationSummary{}, ErrEvidenceMismatch
		}
		if snap != nil && snap.Found {
			switch c.action {
			case "renew":
				if snap.ExpiresAt != nil && prevExp != nil && snap.ExpiresAt.UTC().After(*prevExp) {
					return OperationSummary{}, ErrEvidenceMismatch
				}
			case "terminate":
				if snap.Status == upstream.StatusTerminated {
					return OperationSummary{}, ErrEvidenceMismatch
				}
			}
		}
		if c.action == "terminate" && c.pluginID == mofang.V10 {
			if _, err = s.Tx.ExecContext(ctx, `UPDATE services SET status=last_trusted_status,termination_intent_id=NULL,
 termination_reason='',termination_requested_at=NULL,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND status='terminating'`, c.serviceID); err != nil {
				return OperationSummary{}, err
			}
		}
		if _, err = s.Tx.ExecContext(ctx, `UPDATE service_operations SET state='rejected',result_outcome='rejected',
 error_code='manual_unexecuted',safe_message='经人工核实未执行，已结案等待重试或原路退款',lease_until=NULL,
 completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`, c.id); err != nil {
			return OperationSummary{}, err
		}
		if c.orderID.Valid {
			if _, err = s.Tx.ExecContext(ctx, `UPDATE orders SET delivery_state='failed',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
				return OperationSummary{}, err
			}
		}
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO manual_interventions(operation_id,service_id,actor,action,reason,evidence,request_id)
 VALUES($1,$2,$3,'close_unexecuted',$4,$5,$6)`,
			c.id, c.serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence), requestID); err != nil {
			return OperationSummary{}, err
		}
		if _, err = s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message,actor,evidence)
 VALUES($1,$2,'manual_close','rejected','manual_unexecuted','经人工核实未执行结案，不伪造成功且不绕过账本',$3,jsonb_build_object('reason',$4::text,'evidence',$5::text))`,
			c.id, c.serviceID, s.User, strings.TrimSpace(in.Reason), strings.TrimSpace(in.Evidence)); err != nil {
			return OperationSummary{}, err
		}
	}

	var out OperationSummary
	err = s.Tx.QueryRowContext(ctx, `SELECT id,action,state,error_code,safe_message,attempts FROM service_operations WHERE id=$1`, c.id).Scan(
		&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts,
	)
	return out, err
}
