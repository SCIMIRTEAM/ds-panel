package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"ds-panel/internal/catalog"
	"ds-panel/internal/upstream"
	"github.com/lib/pq"
)

type DirectOpTarget struct {
	ServiceID string
	AccountID string
	PluginID  string
	RemoteID  string
	Status    string
	Version   int64
}

// PrepareDirectOp authorizes ownership, checks adapter account state and
// returns an already-recorded operation for an idempotent replay, if any.
func (s Store) PrepareDirectOp(ctx context.Context, serviceID, reqKey string, admin bool) (DirectOpTarget, *OperationSummary, error) {
	if !catalog.ValidID(serviceID) || !validKey.MatchString(reqKey) {
		return DirectOpTarget{}, nil, ErrInvalid
	}
	if existing, found, err := s.existingOpSummary(ctx, reqKey, serviceID, admin); err != nil {
		return DirectOpTarget{}, nil, err
	} else if found {
		return DirectOpTarget{ServiceID: serviceID}, &existing, nil
	}
	var t DirectOpTarget
	var enabled bool
	err := s.Tx.QueryRowContext(ctx, `SELECT s.id,s.account_id,a.plugin_id,coalesce(s.remote_id,''),s.status,s.version,a.status='enabled'
 FROM services s JOIN upstream_accounts a ON a.id=s.account_id
 WHERE s.id=$1 AND ($2 OR s.user_id=$3)`, serviceID, admin, s.User).Scan(
		&t.ServiceID, &t.AccountID, &t.PluginID, &t.RemoteID, &t.Status, &t.Version, &enabled,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DirectOpTarget{}, nil, ErrMissing
		}
		return DirectOpTarget{}, nil, err
	}
	if !enabled || t.PluginID == "placeholder" {
		return DirectOpTarget{}, nil, ErrUpstreamDisabled
	}
	if t.RemoteID == "" || t.Status == upstream.StatusTerminated || t.Status == upstream.StatusTerminating || t.Status == upstream.StatusProvisioning {
		return DirectOpTarget{}, nil, ErrConflict
	}
	var busy bool
	if err := s.Tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM service_operations
 WHERE service_id=$1 AND state IN ('queued','running','pending','checking','uncertain','manual'))`, serviceID).Scan(&busy); err != nil {
		return DirectOpTarget{}, nil, err
	}
	if busy {
		return DirectOpTarget{}, nil, ErrOperationBusy
	}
	return t, nil, nil
}

func directOpMessage(action string, state string, code upstream.ErrorCode) string {
	if code == upstream.ErrNotSupported {
		return "当前上游不支持该操作"
	}
	switch state {
	case "succeeded":
		switch action {
		case "power":
			return "电源指令已执行"
		case "reinstall":
			return "系统重装已提交并确认"
		case "password":
			return "登录密码已重置"
		}
	case "pending", "checking":
		return "操作已受理，等待上游完成"
	case "rejected":
		return "上游未执行本次操作，请核对实例状态"
	case "manual":
		return "操作结果待人工核对，请勿重复提交"
	}
	return "操作结果待核对"
}

// RecordDirectOp stores the result of an upstream call made outside any DB
// transaction. Password is never part of payload.
func (s Store) RecordDirectOp(ctx context.Context, t DirectOpTarget, action, reqKey string, payload map[string]any, res upstream.OperationResult, asyncQuery bool) (OperationSummary, error) {
	if !catalog.ValidID(t.ServiceID) || !validKey.MatchString(reqKey) {
		return OperationSummary{}, ErrInvalid
	}
	if existing, found, err := s.existingOpSummary(ctx, reqKey, t.ServiceID, true); err != nil || found {
		return existing, err
	}
	state, outcome := "succeeded", "succeeded"
	errorCode := ""
	safeMsg := directOpMessage(action, "succeeded", "")
	now := time.Now().UTC()
	nextCheck := now
	var completed any = now
	if res.ErrorCode == upstream.ErrNotSupported || res.Outcome == upstream.OutcomeRejected {
		state, outcome = "rejected", "rejected"
		if res.ErrorCode != "" {
			errorCode = string(res.ErrorCode)
		}
		if res.ErrorCode == upstream.ErrNotSupported {
			safeMsg = directOpMessage(action, "rejected", upstream.ErrNotSupported)
		} else {
			safeMsg = directOpMessage(action, "rejected", "")
		}
	} else if res.Outcome == upstream.OutcomePending {
		state, outcome = "pending", "pending"
		safeMsg = directOpMessage(action, "pending", "")
		delay := res.RetryAfter
		if delay < 5*time.Second || delay > 2*time.Minute {
			delay = 10 * time.Second
		}
		nextCheck = now.Add(delay)
		completed = nil
	} else if res.Outcome != upstream.OutcomeSucceeded {
		errorCode = string(res.ErrorCode)
		if asyncQuery && res.ErrorCode != upstream.ErrNotSupported {
			state, outcome = "checking", "unknown"
			safeMsg = directOpMessage(action, "checking", "")
			nextCheck = now.Add(10 * time.Second)
		} else {
			state, outcome = "manual", "unknown"
			safeMsg = directOpMessage(action, "manual", "")
		}
		completed = nil
	}

	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return OperationSummary{}, err
	}
	firstSent := now
	var out OperationSummary
	err = s.Tx.QueryRowContext(ctx, `INSERT INTO service_operations(
 service_id,account_id,action,request_key,adapter_version,remote_task_id,state,expected_version,
 request_payload,actor,result_outcome,error_code,safe_message,result_digest,first_sent_at,next_check_at,completed_at)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,$11,$12,$13,$14,$15,$16,$17)
 RETURNING id,action,state,error_code,safe_message,attempts`,
		t.ServiceID, t.AccountID, action, reqKey, t.PluginID+"/v1", res.RemoteTaskID, state, t.Version,
		string(rawPayload), s.User, outcome, errorCode, safeMsg, res.EvidenceDigest, firstSent, nextCheck, completed,
	).Scan(&out.ID, &out.Action, &out.State, &out.ErrorCode, &out.SafeMessage, &out.Attempts)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" {
			return OperationSummary{}, ErrOperationBusy
		}
		return OperationSummary{}, err
	}
	for _, ev := range []struct{ kind, outcome, code, msg string }{
		{"created", "", "", ActionLabel(action) + "指令已提交"},
		{"result", outcome, errorCode, safeMsg},
	} {
		if _, err := s.Tx.ExecContext(ctx, `INSERT INTO service_operation_events(operation_id,service_id,kind,outcome,error_code,message,actor)
 VALUES($1,$2,$3,$4,$5,$6,$7)`, out.ID, t.ServiceID, ev.kind, ev.outcome, ev.code, ev.msg, s.User); err != nil {
			return OperationSummary{}, err
		}
	}

	if outcome == "succeeded" || outcome == "pending" {
		switch action {
		case "power":
			p := ""
			if v, ok := payload["action"].(string); ok {
				p = v
			}
			hint := upstream.TaskHintForAction(p)
			if _, err := s.Tx.ExecContext(ctx, `UPDATE services SET power_status=$2,power_task=$3,power_des=$4,
 power_updated_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND status<>'terminated'`,
				t.ServiceID, hint.Status, hint.Task, hint.Des); err != nil {
				return OperationSummary{}, err
			}
		case "reinstall":
			hint := upstream.TaskHint(upstream.TaskReinstalling)
			osLabel, _ := payload["osLabel"].(string)
			if osLabel != "" {
				if _, err := s.Tx.ExecContext(ctx, `UPDATE services SET power_status=$2,power_task=$3,power_des=$4,
 power_updated_at=clock_timestamp(),remote_detail=jsonb_set(remote_detail,'{os}',to_jsonb($5::text),true),updated_at=clock_timestamp()
 WHERE id=$1 AND status<>'terminated'`, t.ServiceID, hint.Status, hint.Task, hint.Des, osLabel); err != nil {
					return OperationSummary{}, err
				}
			} else if _, err := s.Tx.ExecContext(ctx, `UPDATE services SET power_status=$2,power_task=$3,power_des=$4,
 power_updated_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1 AND status<>'terminated'`,
				t.ServiceID, hint.Status, hint.Task, hint.Des); err != nil {
				return OperationSummary{}, err
			}
		}
		if _, err := s.Tx.ExecContext(ctx, `INSERT INTO service_sync_queue(service_id,account_id,run_at,requested_manual,updated_at)
 VALUES($1,$2,clock_timestamp()+interval '15 seconds',false,clock_timestamp())
 ON CONFLICT(service_id) DO NOTHING`, t.ServiceID, t.AccountID); err != nil {
			return OperationSummary{}, err
		}
	}
	return out, nil
}
