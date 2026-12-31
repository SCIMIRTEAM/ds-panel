package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"ds-panel/internal/extensions"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

type rateBucket struct {
	windowStart time.Time
	count       int
}

// Worker executes queued/checking upstream operations and batched status syncs
// outside database transactions, using leases and fencing tokens.
type Worker struct {
	DB                *sql.DB
	Registry          *upstream.Registry
	Environment       string
	EscalationTimeout time.Duration
	Jitter            func(time.Duration) time.Duration
	SyncPerAccountMin int // max sync calls per account per minute (0 => default 30)

	mu      sync.Mutex
	buckets map[string]rateBucket
}

func (w *Worker) escalationTimeout() time.Duration {
	if w.EscalationTimeout > 0 {
		return w.EscalationTimeout
	}
	return DefaultEscalationTimeout
}

func (w *Worker) allowSync(accountID string, now time.Time) bool {
	limit := w.SyncPerAccountMin
	if limit <= 0 {
		limit = 30
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buckets == nil {
		w.buckets = map[string]rateBucket{}
	}
	b := w.buckets[accountID]
	if b.windowStart.IsZero() || now.Sub(b.windowStart) >= time.Minute {
		b = rateBucket{windowStart: now, count: 0}
	}
	if b.count >= limit {
		w.buckets[accountID] = b
		return false
	}
	b.count++
	w.buckets[accountID] = b
	return true
}

type claimedOp struct {
	id              string
	serviceID       string
	accountID       string
	pluginID        string
	orderID         sql.NullString
	action          string
	requestKey      string
	remoteTaskID    string
	remoteID        sql.NullString
	expectedVersion int64
	payloadRaw      []byte
	checkpoint      []byte
	reasonCode      string
	intentID        sql.NullString
	attempts        int
	lookupAttempts  int
	leaseToken      int64
	prevState       string
	hadFirstSent    bool
	firstSentAt     time.Time
	svcExpiresAt    sql.NullTime
}

func (w *Worker) claimOperation(ctx context.Context) (claimedOp, bool, error) {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return claimedOp{}, false, err
	}
	defer tx.Rollback()

	var c claimedOp
	var prevFirstSent sql.NullTime
	err = tx.QueryRowContext(ctx, `SELECT op.id,op.service_id,op.account_id,a.plugin_id,op.order_item_id,op.action,
 op.request_key,op.remote_task_id,s.remote_id,op.expected_version,op.request_payload,op.reason_code,
 op.intent_id::text,op.attempts,op.lookup_attempts,op.state,op.first_sent_at,s.expires_at
 FROM service_operations op
 JOIN services s ON s.id=op.service_id
 JOIN upstream_accounts a ON a.id=op.account_id
 WHERE (op.state IN ('queued','pending','checking') AND op.next_check_at<=statement_timestamp())
    OR (op.state='running' AND op.lease_until<=statement_timestamp())
 ORDER BY op.next_check_at,op.id LIMIT 1 FOR UPDATE OF op SKIP LOCKED`).Scan(
		&c.id, &c.serviceID, &c.accountID, &c.pluginID, &c.orderID, &c.action,
		&c.requestKey, &c.remoteTaskID, &c.remoteID, &c.expectedVersion, &c.payloadRaw, &c.reasonCode,
		&c.intentID, &c.attempts, &c.lookupAttempts, &c.prevState, &prevFirstSent, &c.svcExpiresAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return claimedOp{}, false, nil
	}
	if err != nil {
		return claimedOp{}, false, err
	}
	c.hadFirstSent = prevFirstSent.Valid
	err = tx.QueryRowContext(ctx, `UPDATE service_operations
 SET checkpoint=CASE WHEN first_sent_at IS NULL AND checkpoint IS NULL AND $2 THEN '{}'::jsonb ELSE checkpoint END,
 state='running',lease_until=clock_timestamp()+interval '30 seconds',lease_token=lease_token+1,
 attempts=attempts+1,first_sent_at=coalesce(first_sent_at,clock_timestamp()),updated_at=clock_timestamp()
 WHERE id=$1 RETURNING lease_token,attempts,first_sent_at,checkpoint`, c.id, c.checkpointed()).Scan(&c.leaseToken, &c.attempts, &c.firstSentAt, &c.checkpoint)
	if err != nil {
		return claimedOp{}, false, err
	}
	c.firstSentAt = c.firstSentAt.UTC()
	if err = tx.Commit(); err != nil {
		return claimedOp{}, false, err
	}
	return c, true, nil
}

func (c claimedOp) checkpointed() bool {
	return mofang.Builtin(c.pluginID) && (c.action == "provision" || c.action == "renew" || c.action == "terminate" && c.pluginID == mofang.V10)
}

// Each save commits before the next network write. A lost lease or a failed
// commit must stop dispatch, even if the previous request already succeeded.
func (w *Worker) resume(ctx context.Context, adapter upstream.Adapter, c claimedOp) (upstream.OperationResult, error) {
	var cp mofang.Checkpoint
	if json.Unmarshal(c.checkpoint, &cp) != nil {
		return mofang.Unconfirmed("")
	}
	ctx = mofang.WithCheckpoint(ctx, cp, func(ctx context.Context, next mofang.Checkpoint) error {
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		var ok bool
		return w.DB.QueryRowContext(ctx, `UPDATE service_operations SET checkpoint=$3::jsonb,updated_at=clock_timestamp()
 WHERE id=$1 AND lease_token=$2 AND state='running' AND lease_until>clock_timestamp() RETURNING true`, c.id, c.leaseToken, string(raw)).Scan(&ok)
	})
	return dispatchAdapter(ctx, adapter, c)
}

// ProcessOnce claims and processes at most one due upstream operation.
func (w *Worker) ProcessOnce(ctx context.Context) (bool, error) {
	c, ok, err := w.claimOperation(ctx)
	if err != nil || !ok {
		return false, err
	}
	adapter, resErr := w.Registry.Resolve(c.pluginID, w.Environment)
	if resErr != nil {
		norm := upstream.NormalizeResult(c.action, upstream.OperationResult{}, resErr, nil)
		return true, w.applyOperationResult(ctx, c, norm, upstream.CapabilitySet{}, false)
	}

	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	caps, capErr := adapter.Capabilities(callCtx, upstream.AccountRef{
		AccountID: c.accountID, PluginID: c.pluginID, Environment: w.Environment,
	})
	if capErr != nil {
		norm := upstream.NormalizeResult(c.action, upstream.OperationResult{}, capErr, nil)
		return true, w.applyOperationResult(ctx, c, norm, upstream.CapabilitySet{}, false)
	}

	var prevExp *time.Time
	var renewPayload struct {
		RemoteID          string     `json:"remoteId"`
		PreviousExpiresAt *time.Time `json:"previousExpiresAt"`
		CycleUnit         string     `json:"cycleUnit"`
		CycleCount        int        `json:"cycleCount"`
		TargetPeriodEnd   *time.Time `json:"targetPeriodEnd"`
	}
	if c.action == "renew" {
		_ = json.Unmarshal(c.payloadRaw, &renewPayload)
		if renewPayload.PreviousExpiresAt != nil {
			t := renewPayload.PreviousExpiresAt.UTC()
			prevExp = &t
		} else if c.svcExpiresAt.Valid {
			t := c.svcExpiresAt.Time.UTC()
			prevExp = &t
		}
	}

	initialDispatch := c.prevState == "queued" && !c.hadFirstSent
	var rawRes upstream.OperationResult
	var callErr error
	wasLookup := false

	if c.checkpointed() && c.checkpoint != nil {
		wasLookup = !initialDispatch
		rawRes, callErr = w.resume(callCtx, adapter, c)
	} else if initialDispatch {
		rawRes, callErr = dispatchAdapter(callCtx, adapter, c)
	} else {
		// Once a request may have been sent (including expired lease takeover),
		// always lookup first and never blindly resend a mutation.
		wasLookup = true
		if !caps.AsyncQuery {
			rawRes = upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrNotSupported,
				SafeMessage: "upstream adapter does not support operation lookup",
			}
		} else {
			rawRes, callErr = adapter.LookupOperation(callCtx, upstream.OperationRef{
				AccountID:      c.accountID,
				OperationID:    c.id,
				IdempotencyKey: c.requestKey,
				RemoteTaskID:   c.remoteTaskID,
				ServiceID:      c.serviceID,
				Action:         c.action,
			})
			// Only if a lease crashed before delivery AND upstream confirms not_found
			// AND action is not terminate AND adapter is idempotent may we safely resend
			// using the exact original key.
			if callErr == nil && rawRes.Outcome == upstream.OutcomeRejected && rawRes.ErrorCode == upstream.ErrNotFound {
				if c.prevState == "running" && c.action != "terminate" && c.action != "password" && caps.Idempotent {
					wasLookup = false
					rawRes, callErr = dispatchAdapter(callCtx, adapter, c)
				} else if c.action == "terminate" {
					// Never auto-resend terminate when lookup returns not_found; escalate to manual.
					rawRes = upstream.OperationResult{
						Outcome:     upstream.OutcomeUnknown,
						ErrorCode:   upstream.ErrNotFound,
						SafeMessage: "termination lookup returned not_found; manual verification required",
					}
				}
			}
		}
	}

	if caps.TerminationRequest && c.action == "terminate" && errors.Is(callErr, upstream.ErrUnsupported) {
		rawRes, callErr = mofang.Rejected(upstream.ErrNotSupported)
	}
	norm := upstream.NormalizeResult(c.action, rawRes, callErr, prevExp)
	return true, w.applyOperationResult(ctx, c, norm, caps, wasLookup)
}

func dispatchAdapter(ctx context.Context, adapter upstream.Adapter, c claimedOp) (upstream.OperationResult, error) {
	header := upstream.OperationHeader{
		OperationID:     c.id,
		IdempotencyKey:  c.requestKey,
		ServiceID:       c.serviceID,
		ExpectedVersion: c.expectedVersion,
	}
	switch c.action {
	case "provision":
		var p struct {
			RemoteSKU   string            `json:"remoteSku"`
			Options     map[string]string `json:"options"`
			Cycle       string            `json:"cycle"`
			CustomerRef string            `json:"customerRef"`
		}
		if err := json.Unmarshal(c.payloadRaw, &p); err != nil {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid frozen provision payload"}, nil
		}
		return adapter.Provision(ctx, upstream.ProvisionRequest{
			OperationHeader: header,
			AccountID:       c.accountID,
			RemoteSKU:       p.RemoteSKU,
			Options:         p.Options,
			Cycle:           p.Cycle,
			CustomerRef:     p.CustomerRef,
		})

	case "renew":
		var p struct {
			RemoteID          string    `json:"remoteId"`
			PreviousExpiresAt time.Time `json:"previousExpiresAt"`
			CycleUnit         string    `json:"cycleUnit"`
			CycleCount        int       `json:"cycleCount"`
			TargetPeriodEnd   time.Time `json:"targetPeriodEnd"`
		}
		if err := json.Unmarshal(c.payloadRaw, &p); err != nil {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid frozen renew payload"}, nil
		}
		rid := p.RemoteID
		if rid == "" {
			rid = c.remoteID.String
		}
		return adapter.Renew(ctx, upstream.RenewRequest{
			OperationHeader:   header,
			Instance:          upstream.InstanceRef{AccountID: c.accountID, RemoteID: rid},
			PreviousExpiresAt: p.PreviousExpiresAt,
			CycleUnit:         p.CycleUnit,
			CycleCount:        p.CycleCount,
			TargetPeriodEnd:   p.TargetPeriodEnd,
		})

	case "suspend":
		var p struct {
			RemoteID   string `json:"remoteId"`
			ReasonCode string `json:"reasonCode"`
		}
		_ = json.Unmarshal(c.payloadRaw, &p)
		rid := p.RemoteID
		if rid == "" {
			rid = c.remoteID.String
		}
		return adapter.Suspend(ctx, upstream.SuspendRequest{
			OperationHeader: header,
			Instance:        upstream.InstanceRef{AccountID: c.accountID, RemoteID: rid},
			ReasonCode:      p.ReasonCode,
		})

	case "resume":
		var p struct {
			RemoteID   string `json:"remoteId"`
			ReasonCode string `json:"reasonCode"`
		}
		_ = json.Unmarshal(c.payloadRaw, &p)
		rid := p.RemoteID
		if rid == "" {
			rid = c.remoteID.String
		}
		return adapter.Resume(ctx, upstream.ResumeRequest{
			OperationHeader: header,
			Instance:        upstream.InstanceRef{AccountID: c.accountID, RemoteID: rid},
			ReasonCode:      p.ReasonCode,
		})

	case "power":
		var p struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(c.payloadRaw, &p); err != nil || !upstream.ValidPowerAction(p.Action) {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid power action"}, nil
		}
		pc, ok := adapter.(upstream.PowerController)
		if !ok {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrNotSupported, SafeMessage: "upstream does not support power"}, upstream.ErrUnsupported
		}
		return pc.Power(ctx, upstream.PowerRequest{
			OperationHeader: header,
			Instance:        upstream.InstanceRef{AccountID: c.accountID, RemoteID: c.remoteID.String},
			Action:          p.Action,
		})

	case "reinstall":
		var p struct {
			OSID    string `json:"osId"`
			OSGroup string `json:"osGroup"`
		}
		if err := json.Unmarshal(c.payloadRaw, &p); err != nil || p.OSID == "" {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "invalid reinstall payload"}, nil
		}
		ri, ok := adapter.(upstream.Reinstaller)
		if !ok {
			return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrNotSupported, SafeMessage: "upstream does not support reinstall"}, upstream.ErrUnsupported
		}
		return ri.Reinstall(ctx, upstream.ReinstallRequest{
			OperationHeader: header,
			Instance:        upstream.InstanceRef{AccountID: c.accountID, RemoteID: c.remoteID.String},
			OSID:            p.OSID,
			OSGroup:         p.OSGroup,
		})

	case "password":
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "password operation requires explicit redelivery"}, nil

	case "terminate":
		var p struct {
			RemoteID   string `json:"remoteId"`
			IntentID   string `json:"intentId"`
			ReasonCode string `json:"reasonCode"`
		}
		_ = json.Unmarshal(c.payloadRaw, &p)
		rid := p.RemoteID
		if rid == "" {
			rid = c.remoteID.String
		}
		intent := p.IntentID
		if intent == "" {
			intent = c.intentID.String
		}
		return adapter.Terminate(ctx, upstream.TerminateRequest{
			OperationHeader: header,
			Instance:        upstream.InstanceRef{AccountID: c.accountID, RemoteID: rid},
			IntentID:        intent,
			ReasonCode:      p.ReasonCode,
		})
	default:
		return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: upstream.ErrInvalidRequest, SafeMessage: "unknown action"}, nil
	}
}

func (w *Worker) applyOperationResult(ctx context.Context, c claimedOp, res upstream.OperationResult, caps upstream.CapabilitySet, wasLookup bool) error {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Canonical lock order: orders -> services -> service_operations.
	if c.orderID.Valid {
		if _, err = tx.ExecContext(ctx, "SELECT id FROM orders WHERE id=$1 FOR UPDATE", c.orderID.String); err != nil {
			return err
		}
	}
	var svcStatus, suspendReason string
	var syncMinutes int
	err = tx.QueryRowContext(ctx, `SELECT s.status,s.suspend_reason,a.sync_minutes
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id WHERE s.id=$1 FOR UPDATE OF s`, c.serviceID).Scan(&svcStatus, &suspendReason, &syncMinutes)
	if err != nil {
		return err
	}
	var now time.Time
	err = tx.QueryRowContext(ctx, `SELECT clock_timestamp() FROM service_operations
 WHERE id=$1 AND lease_token=$2 AND state='running' AND lease_until>clock_timestamp() FOR UPDATE`, c.id, c.leaseToken).Scan(&now)
	if errors.Is(err, sql.ErrNoRows) {
		return nil // Lease lost; fenced out safely.
	}
	if err != nil {
		return err
	}
	now = now.UTC()

	if err = applyNormalizedToTx(ctx, tx, c, svcStatus, suspendReason, syncMinutes, now, res, caps, wasLookup, w.escalationTimeout(), w.Jitter); err != nil {
		return err
	}
	return tx.Commit()
}

func applyNormalizedToTx(
	ctx context.Context, tx *sql.Tx, c claimedOp, svcStatus, suspendReason string, syncMinutes int,
	now time.Time, res upstream.OperationResult, caps upstream.CapabilitySet, wasLookup bool,
	escalationTimeout time.Duration, jitter func(time.Duration) time.Duration,
) error {
	eventKind := "result"
	if wasLookup {
		eventKind = "lookup"
	}
	eff := now
	if res.EffectiveAt != nil && !res.EffectiveAt.IsZero() {
		eff = res.EffectiveAt.UTC()
	}

	switch res.Outcome {
	case upstream.OutcomeSucceeded:
		switch c.action {
		case "provision":
			if _, err := tx.ExecContext(ctx, `UPDATE services SET remote_id=$2,status='active',last_trusted_status='active',
 raw_remote_status='running',expires_at=$3,remote_revision=GREATEST(remote_revision,$4),
 observed_at=$5,last_change_at=$5,last_sync_at=clock_timestamp(),
 next_sync_at=clock_timestamp()+make_interval(mins=>$6),version=version+1,updated_at=clock_timestamp()
 WHERE id=$1`, c.serviceID, res.RemoteID, res.ExpiresAt, res.Revision, eff, syncMinutes); err != nil {
				return err
			}
			if c.orderID.Valid {
				if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_state='succeeded',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
					return err
				}
			}

		case "renew":
			// Only extend expiry using confirmed remote expiry; never auto-unseal risk_control.
			if _, err := tx.ExecContext(ctx, `UPDATE services SET expires_at=$2,remote_revision=GREATEST(remote_revision,$3),
 observed_at=$4,last_change_at=$4,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1`, c.serviceID, res.ExpiresAt, res.Revision, eff); err != nil {
				return err
			}
			if c.orderID.Valid {
				if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_state='succeeded',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
					return err
				}
			}

		case "suspend":
			if _, err := tx.ExecContext(ctx, `UPDATE services SET status='suspended',last_trusted_status='suspended',
 raw_remote_status='paused',suspend_reason=$2,remote_revision=GREATEST(remote_revision,$3),
 observed_at=$4,last_change_at=$4,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND status<>'terminated'`, c.serviceID, c.reasonCode, res.Revision, eff); err != nil {
				return err
			}

		case "resume":
			if _, err := tx.ExecContext(ctx, `UPDATE services SET status='active',last_trusted_status='active',
 raw_remote_status='running',suspend_reason='',remote_revision=GREATEST(remote_revision,$2),
 observed_at=$3,last_change_at=$3,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND status<>'terminated'`, c.serviceID, res.Revision, eff); err != nil {
				return err
			}

		case "power", "reinstall", "password":
			if _, err := tx.ExecContext(ctx, `UPDATE services SET last_sync_at=clock_timestamp(),last_sync_result='ok',last_sync_error='',updated_at=clock_timestamp()
 WHERE id=$1 AND status<>'terminated'`, c.serviceID); err != nil {
				return err
			}

		case "terminate":
			if _, err := tx.ExecContext(ctx, `UPDATE services SET status='terminated',last_trusted_status='terminated',
 raw_remote_status='destroyed',remote_revision=GREATEST(remote_revision,$2),
 observed_at=$3,last_change_at=$3,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1`, c.serviceID, res.Revision, eff); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1", c.serviceID); err != nil {
				return err
			}
		}

		if _, err := tx.ExecContext(ctx, `UPDATE service_operations SET state='succeeded',result_outcome='succeeded',
 remote_task_id=CASE WHEN $2<>'' THEN $2 ELSE remote_task_id END,error_code='',safe_message=$3,result_digest=$4,
 lease_until=NULL,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`,
			c.id, res.RemoteTaskID, res.SafeMessage, res.EvidenceDigest); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,message,evidence)
 VALUES($1,$2,$3,'succeeded',$4,jsonb_build_object('remoteId',$5::text,'revision',$6::bigint))`,
			c.id, c.serviceID, eventKind, res.SafeMessage, res.RemoteID, res.Revision); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES($1,$2,'success',gen_random_uuid(),jsonb_build_object('operationId',$3::text,'remoteId',$4::text))`,
			"service."+c.action, c.serviceID, c.id, res.RemoteID); err != nil {
			return err
		}
		evMap := map[string]string{
			"provision": "service.provisioned", "renew": "service.renewed",
			"suspend": "service.suspended", "resume": "service.resumed", "terminate": "service.terminated",
		}
		if evType := evMap[c.action]; evType != "" {
			var seq int64
			_ = tx.QueryRowContext(ctx, "SELECT version FROM services WHERE id=$1", c.serviceID).Scan(&seq)
			if seq < 1 {
				seq = 1
			}
			_, _ = extensions.EmitEvent(ctx, tx, evType, c.serviceID, seq, "", map[string]any{
				"serviceId": c.serviceID, "operationId": c.id, "remoteId": res.RemoteID, "observedAt": eff.Format(time.RFC3339),
			})
		}

		// After a confirmed renewal, only an overdue-suspended instance may auto-resume;
		// risk_control / admin_hold / user_request suspended instances NEVER auto-unseal.
		if c.action == "renew" && svcStatus == upstream.StatusSuspended && suspendReason == "overdue" && caps.Resume && c.remoteID.Valid {
			var nextVer int64
			if err := tx.QueryRowContext(ctx, "SELECT version FROM services WHERE id=$1", c.serviceID).Scan(&nextVer); err != nil {
				return err
			}
			resumePayload, _ := json.Marshal(map[string]any{"remoteId": c.remoteID.String, "reasonCode": "payment_received"})
			var resumeOpID string
			err := tx.QueryRowContext(ctx, `INSERT INTO service_operations(
 service_id,account_id,action,request_key,adapter_version,state,expected_version,request_payload,reason_code)
 VALUES($1,$2,'resume',$3,$4,'queued',$5,$6::jsonb,'payment_received')
 ON CONFLICT DO NOTHING RETURNING id`,
				c.serviceID, c.accountID, "auto-resume:"+c.id, c.pluginID+"/v1", nextVer, string(resumePayload)).Scan(&resumeOpID)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if resumeOpID != "" {
				if _, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,message)
 VALUES($1,$2,'created','续费确认到账，自动排队恢复欠费暂停实例')`, resumeOpID, c.serviceID); err != nil {
					return err
				}
			}
		}
		return nil

	case upstream.OutcomePending:
		if now.Sub(c.firstSentAt) >= escalationTimeout {
			return escalateOperation(ctx, tx, c, res, "操作超时未完成，已转人工处置")
		}
		delay := BackoffDelay(c.lookupAttempts, res.RetryAfter, jitter)
		nextCheck := now.Add(delay)
		if _, err := tx.ExecContext(ctx, `UPDATE service_operations SET state='pending',result_outcome='pending',
 remote_task_id=CASE WHEN $2<>'' THEN $2 ELSE remote_task_id END,error_code='',safe_message=$3,result_digest=$4,
 lookup_attempts=lookup_attempts+1,next_check_at=$5,lease_until=NULL,updated_at=clock_timestamp() WHERE id=$1`,
			c.id, res.RemoteTaskID, res.SafeMessage, res.EvidenceDigest, nextCheck); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,message,evidence)
 VALUES($1,$2,'backoff','pending',$3,jsonb_build_object('nextCheckAt',$4::text,'remoteTaskId',$5::text))`,
			c.id, c.serviceID, res.SafeMessage, nextCheck.Format(time.RFC3339), res.RemoteTaskID)
		return err

	case upstream.OutcomeRejected:
		if c.action == "terminate" && caps.TerminationRequest {
			if _, err := tx.ExecContext(ctx, `UPDATE services SET status=last_trusted_status,termination_intent_id=NULL,
 termination_reason='',termination_requested_at=NULL,version=version+1,updated_at=clock_timestamp()
 WHERE id=$1 AND status='terminating' AND termination_intent_id=$2`, c.serviceID, c.intentID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE service_operations SET state='rejected',result_outcome='rejected',
 remote_task_id=CASE WHEN $2<>'' THEN $2 ELSE remote_task_id END,error_code=$3,safe_message=$4,result_digest=$5,
 lease_until=NULL,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`,
			c.id, res.RemoteTaskID, string(res.ErrorCode), res.SafeMessage, res.EvidenceDigest); err != nil {
			return err
		}
		if c.orderID.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_state='failed',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message)
 VALUES($1,$2,$3,'rejected',$4,$5)`, c.id, c.serviceID, eventKind, string(res.ErrorCode), res.SafeMessage); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES($1,$2,'failure',gen_random_uuid(),jsonb_build_object('operationId',$3::text,'error',$4::text))`,
			"service."+c.action, c.serviceID, c.id, string(res.ErrorCode))
		return err

	default: // OutcomeUnknown
		if (!caps.AsyncQuery && !(c.checkpointed() && c.checkpoint != nil)) || res.ErrorCode == upstream.ErrNotSupported || now.Sub(c.firstSentAt) >= escalationTimeout ||
			(c.action == "terminate" && res.ErrorCode == upstream.ErrNotFound) {
			msg := "远端执行结果不明且无法继续自动对查，已转人工处置"
			if res.SafeMessage != "" {
				msg = res.SafeMessage
			}
			return escalateOperation(ctx, tx, c, res, msg)
		}
		delay := BackoffDelay(c.lookupAttempts, res.RetryAfter, jitter)
		nextCheck := now.Add(delay)
		if _, err := tx.ExecContext(ctx, `UPDATE service_operations SET state='checking',result_outcome='unknown',
 remote_task_id=CASE WHEN $2<>'' THEN $2 ELSE remote_task_id END,error_code=$3,safe_message=$4,result_digest=$5,
 lookup_attempts=lookup_attempts+1,next_check_at=$6,lease_until=NULL,updated_at=clock_timestamp() WHERE id=$1`,
			c.id, res.RemoteTaskID, string(res.ErrorCode), res.SafeMessage, res.EvidenceDigest, nextCheck); err != nil {
			return err
		}
		if c.orderID.Valid {
			if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_state='uncertain',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message,evidence)
 VALUES($1,$2,'backoff','unknown',$3,$4,jsonb_build_object('nextCheckAt',$5::text))`,
			c.id, c.serviceID, string(res.ErrorCode), res.SafeMessage, nextCheck.Format(time.RFC3339))
		return err
	}
}

func escalateOperation(ctx context.Context, tx *sql.Tx, c claimedOp, res upstream.OperationResult, msg string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE service_operations SET state='manual',result_outcome='unknown',
 remote_task_id=CASE WHEN $2<>'' THEN $2 ELSE remote_task_id END,error_code=$3,safe_message=$4,result_digest=$5,
 lease_until=NULL,updated_at=clock_timestamp() WHERE id=$1`,
		c.id, res.RemoteTaskID, string(res.ErrorCode), msg, res.EvidenceDigest); err != nil {
		return err
	}
	if c.orderID.Valid {
		if _, err := tx.ExecContext(ctx, `UPDATE orders SET delivery_state='uncertain',version=version+1 WHERE id=$1 AND pay_state='paid'`, c.orderID.String); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message)
 VALUES($1,$2,'escalated','unknown',$3,$4)`, c.id, c.serviceID, string(res.ErrorCode), msg); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
 VALUES('service.operation_manual',$1,'failure',gen_random_uuid(),jsonb_build_object('operationId',$2::text,'action',$3::text,'error',$4::text))`,
		c.serviceID, c.id, c.action, string(res.ErrorCode)); err != nil {
		return err
	}
	var seq int64
	_ = tx.QueryRowContext(ctx, "SELECT version FROM services WHERE id=$1", c.serviceID).Scan(&seq)
	if seq < 1 {
		seq = 1
	}
	_, _ = extensions.EmitEvent(ctx, tx, "operation.uncertain", c.serviceID, seq, "", map[string]any{
		"serviceId": c.serviceID, "operationId": c.id, "action": c.action, "errorCode": string(res.ErrorCode),
	})
	return nil
}

// EnqueueDueSyncs schedules periodic batch syncs for active, suspended and unknown instances.
func (w *Worker) EnqueueDueSyncs(ctx context.Context) error {
	_, err := w.DB.ExecContext(ctx, `INSERT INTO service_sync_queue(service_id,account_id,run_at,requested_manual,updated_at)
 SELECT s.id,s.account_id,clock_timestamp(),false,clock_timestamp()
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.status IN ('active','suspended','unknown') AND s.remote_id IS NOT NULL
   AND s.next_sync_at<=clock_timestamp() AND a.status='enabled' AND a.plugin_id<>'placeholder'
 ORDER BY s.next_sync_at,s.id LIMIT 20
 ON CONFLICT(service_id) DO NOTHING`)
	return err
}

type claimedSync struct {
	serviceID  string
	accountID  string
	pluginID   string
	remoteID   string
	leaseToken int64
}

func (w *Worker) claimSync(ctx context.Context) (claimedSync, bool, error) {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return claimedSync{}, false, err
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `SELECT q.service_id,q.account_id,a.plugin_id,coalesce(s.remote_id,'')
 FROM service_sync_queue q
 JOIN services s ON s.id=q.service_id
 JOIN upstream_accounts a ON a.id=q.account_id
 WHERE (q.lease_until IS NULL AND q.run_at<=statement_timestamp())
    OR (q.lease_until IS NOT NULL AND q.lease_until<=statement_timestamp())
 ORDER BY q.requested_manual DESC,q.run_at,q.service_id LIMIT 10 FOR UPDATE OF q SKIP LOCKED`)
	if err != nil {
		return claimedSync{}, false, err
	}
	var chosen claimedSync
	var found bool
	now := time.Now().UTC()
	for rows.Next() {
		var item claimedSync
		if err = rows.Scan(&item.serviceID, &item.accountID, &item.pluginID, &item.remoteID); err != nil {
			rows.Close()
			return claimedSync{}, false, err
		}
		if w.allowSync(item.accountID, now) {
			chosen = item
			found = true
			break
		}
	}
	rows.Close()
	if !found {
		return claimedSync{}, false, nil
	}
	if err = tx.QueryRowContext(ctx, `UPDATE service_sync_queue
 SET lease_until=clock_timestamp()+interval '30 seconds',lease_token=lease_token+1,attempts=attempts+1,updated_at=clock_timestamp()
 WHERE service_id=$1 RETURNING lease_token`, chosen.serviceID).Scan(&chosen.leaseToken); err != nil {
		return claimedSync{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return claimedSync{}, false, err
	}
	return chosen, true, nil
}

// SyncOnce claims and executes one status sync item with monotonicity protection.
func (w *Worker) SyncOnce(ctx context.Context) (bool, error) {
	c, ok, err := w.claimSync(ctx)
	if err != nil || !ok {
		return false, err
	}
	if c.remoteID == "" {
		_, _ = w.DB.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1 AND lease_token=$2", c.serviceID, c.leaseToken)
		return true, nil
	}
	adapter, err := w.Registry.Resolve(c.pluginID, w.Environment)
	if err != nil {
		_, _ = w.DB.ExecContext(ctx, `UPDATE service_sync_queue SET lease_until=NULL,run_at=clock_timestamp()+interval '5 minutes',
 last_error='adapter_unavailable',updated_at=clock_timestamp() WHERE service_id=$1 AND lease_token=$2`, c.serviceID, c.leaseToken)
		return true, nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	snap, host, callErr := readStatusOrDetail(callCtx, adapter, c.accountID, c.remoteID)
	return true, w.applySyncSnapshot(ctx, c, snap, host, callErr)
}

func (w *Worker) applySyncSnapshot(ctx context.Context, c claimedSync, snap upstream.ServiceSnapshot, host *upstream.HostDetail, callErr error) error {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var svc struct {
		status            string
		lastTrustedStatus string
		remoteRevision    int64
		observedAt        sql.NullTime
		lastChangeAt      sql.NullTime
		syncMinutes       int
		activeOp          bool
	}
	err = tx.QueryRowContext(ctx, `SELECT s.status,s.last_trusted_status,s.remote_revision,s.observed_at,s.last_change_at,
 a.sync_minutes,EXISTS(SELECT FROM service_operations WHERE service_id=s.id AND state IN ('queued','running','pending','checking','uncertain','manual'))
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id WHERE s.id=$1 FOR UPDATE OF s`, c.serviceID).Scan(
		&svc.status, &svc.lastTrustedStatus, &svc.remoteRevision, &svc.observedAt, &svc.lastChangeAt, &svc.syncMinutes, &svc.activeOp,
	)
	if err != nil {
		return err
	}
	var validLease bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM service_sync_queue
 WHERE service_id=$1 AND lease_token=$2 AND lease_until>clock_timestamp())`, c.serviceID, c.leaseToken).Scan(&validLease)
	if err != nil || !validLease {
		return err
	}

	if callErr != nil {
		if _, err = tx.ExecContext(ctx, `UPDATE service_sync_queue SET lease_until=NULL,
 run_at=clock_timestamp()+interval '30 seconds',last_error='sync_failed',updated_at=clock_timestamp()
 WHERE service_id=$1 AND lease_token=$2`, c.serviceID, c.leaseToken); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE services SET last_sync_at=clock_timestamp(),
 last_sync_result='failed',last_sync_error='sync_failed',updated_at=clock_timestamp() WHERE id=$1`, c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Rule 1: A terminated instance can NEVER be revived by any sync observation.
	if svc.status == upstream.StatusTerminated {
		if _, err = tx.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1", c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Rule 2: Do not overwrite local state while a serialized mutation or termination is in progress.
	if svc.activeOp || svc.status == upstream.StatusTerminating {
		if _, err = tx.ExecContext(ctx, `UPDATE service_sync_queue SET lease_until=NULL,requested_manual=false,
 run_at=clock_timestamp()+interval '30 seconds',updated_at=clock_timestamp() WHERE service_id=$1`, c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Rule 3: A single not_found observation does NOT equal confirmed termination.
	if !snap.Found {
		if _, err = tx.ExecContext(ctx, `UPDATE services SET status='unknown',raw_remote_status='not_found',
 last_sync_at=clock_timestamp(),last_sync_result='mismatch',last_sync_error='remote_not_found',
 next_sync_at=clock_timestamp()+make_interval(mins=>$2),
 version=version+1,updated_at=clock_timestamp() WHERE id=$1`, c.serviceID, svc.syncMinutes); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1", c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Rule 4: Monotonicity & revision ordering protection.
	stale := false
	indeterminate := false
	if snap.Revision > 0 && svc.remoteRevision > 0 && snap.Revision < svc.remoteRevision {
		stale = true
	}
	if !snap.ObservedAt.IsZero() {
		if svc.observedAt.Valid && snap.ObservedAt.UTC().Before(svc.observedAt.Time.UTC()) {
			stale = true
		}
		if svc.lastChangeAt.Valid && snap.ObservedAt.UTC().Before(svc.lastChangeAt.Time.UTC()) {
			stale = true
		}
	} else if snap.Revision == 0 {
		indeterminate = true
	}

	if stale {
		// Reject stale out-of-order observation without mutating status or expiry.
		if _, err = tx.ExecContext(ctx, `UPDATE services SET last_sync_at=clock_timestamp(),
 last_sync_result='stale',last_sync_error='',
 next_sync_at=clock_timestamp()+make_interval(mins=>$2),updated_at=clock_timestamp() WHERE id=$1`, c.serviceID, svc.syncMinutes); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1", c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}
	if indeterminate {
		// Unable to establish ordering: reschedule follow-up check instead of guessing.
		if _, err = tx.ExecContext(ctx, `UPDATE service_sync_queue SET lease_until=NULL,requested_manual=false,
 run_at=clock_timestamp()+interval '15 seconds',last_error='indeterminate_order',updated_at=clock_timestamp()
 WHERE service_id=$1`, c.serviceID); err != nil {
			return err
		}
		return tx.Commit()
	}

	// Rule 5: Unrecognized remote status => show "待核对" alongside last_trusted_status.
	normalized := snap.Status
	if normalized != upstream.StatusActive && normalized != upstream.StatusSuspended &&
		normalized != upstream.StatusTerminated && normalized != upstream.StatusProvisioning &&
		normalized != upstream.StatusTerminating {
		normalized = upstream.StatusUnknown
	}

	if normalized == upstream.StatusUnknown {
		if _, err = tx.ExecContext(ctx, `UPDATE services SET status='unknown',raw_remote_status=$2,
 remote_revision=GREATEST(remote_revision,$3),observed_at=$4,last_sync_at=clock_timestamp(),
 last_sync_result='mismatch',last_sync_error='unrecognized_status',
 next_sync_at=clock_timestamp()+make_interval(mins=>$5),version=version+1,updated_at=clock_timestamp()
 WHERE id=$1`, c.serviceID, snap.RawStatus, snap.Revision, snap.ObservedAt.UTC(), svc.syncMinutes); err != nil {
			return err
		}
	} else {
		// Preserve risk_control/admin_hold suspend reason if still suspended.
		if _, err = tx.ExecContext(ctx, `UPDATE services SET status=$2,last_trusted_status=$2,raw_remote_status=$3,
 expires_at=coalesce($4,expires_at),remote_revision=GREATEST(remote_revision,$5),observed_at=$6,
 last_sync_at=clock_timestamp(),last_sync_result='ok',last_sync_error='',
 next_sync_at=clock_timestamp()+make_interval(mins=>$7),
 version=version+1,updated_at=clock_timestamp() WHERE id=$1`,
			c.serviceID, normalized, snap.RawStatus, snap.ExpiresAt, snap.Revision, snap.ObservedAt.UTC(), svc.syncMinutes); err != nil {
			return err
		}
	}
	if host != nil {
		if err = applyHostMetaSyncTx(ctx, tx, c.serviceID, *host); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM service_sync_queue WHERE service_id=$1", c.serviceID); err != nil {
		return err
	}
	return tx.Commit()
}

// Drain processes due operations, schedules periodic syncs and runs due syncs.
func (w *Worker) Drain(ctx context.Context) error {
	for range 32 {
		worked, err := w.ProcessOnce(ctx)
		if err != nil {
			return err
		}
		if !worked {
			break
		}
	}
	if err := w.EnqueueDueSyncs(ctx); err != nil {
		return err
	}
	for range 32 {
		worked, err := w.SyncOnce(ctx)
		if err != nil {
			return err
		}
		if !worked {
			break
		}
	}
	return nil
}
