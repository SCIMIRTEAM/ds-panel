package identity

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/lib/pq"
)

type userInfo struct {
	ID      string    `json:"id"`
	Email   string    `json:"email"`
	Name    string    `json:"name"`
	Status  string    `json:"status"`
	Created time.Time `json:"created"`
	MFA     bool      `json:"mfa"`
	Roles   []string  `json:"roles"`
}

const userColumns = `u.id,u.email_norm,u.display_name,u.status,u.created_at,u.mfa_secret IS NOT NULL,
 ARRAY(SELECT r.code FROM roles r JOIN user_roles ur ON r.id=ur.role_id WHERE ur.user_id=u.id ORDER BY 1)`

func (u *userInfo) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&u.ID, &u.Email, &u.Name, &u.Status, &u.Created, &u.MFA, pq.Array(&u.Roles))
}

func (r *request) users() error {
	if r.in.ID != "" {
		if !uuid.MatchString(r.in.ID) {
			return invalid
		}
		var user userInfo
		err := user.scan(r.row("SELECT "+userColumns+" FROM users u WHERE u.id=$1", r.in.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return denied
		}
		r.out.Body["user"] = user
		return err
	}
	sort := map[string]string{"": "u.created_at", "created": "u.created_at", "email": "u.email_norm", "status": "u.status", "name": "u.display_name"}[r.in.Sort]
	dir := map[string]string{"": " DESC", "asc": " ASC", "desc": " DESC"}[r.in.Direction]
	if sort == "" || dir == "" || len(r.in.Query) > 254 || !slices.Contains([]string{"", "active", "disabled"}, r.in.Status) {
		return invalid
	}
	rows, err := r.tx.QueryContext(r.ctx, `SELECT `+userColumns+` FROM users u WHERE
 ($1='' OR strpos(lower(u.email_norm),lower($1))>0 OR strpos(lower(u.display_name),lower($1))>0)
 AND ($2='' OR u.status=$2) AND ($3='' OR EXISTS(
 SELECT FROM user_roles ur JOIN roles ro ON ro.id=ur.role_id WHERE ur.user_id=u.id AND ro.code=$3))
 ORDER BY `+sort+dir+",u.id LIMIT 50 OFFSET $4", r.in.Query, r.in.Status, r.in.Role, r.in.Offset)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []userInfo{}
	for rows.Next() {
		var user userInfo
		if err := user.scan(rows); err != nil {
			return err
		}
		items = append(items, user)
	}
	r.out.Body["users"] = items
	return rows.Err()
}

func (r *request) registration() error {
	if r.in.Enabled == nil {
		return invalid
	}
	r.metadata["enabled"] = *r.in.Enabled
	r.subject = ""
	return r.exec("UPDATE registration_setting SET value=$1::boolean::text,revision=revision+1", *r.in.Enabled)
}

func (r *request) manage() error {
	id := r.in.ID
	if !uuid.MatchString(id) {
		return invalid
	}
	var target userInfo
	err := target.scan(r.row("SELECT "+userColumns+" FROM users u WHERE u.id=$1 FOR UPDATE", id))
	if errors.Is(err, sql.ErrNoRows) {
		return denied
	}
	if err != nil {
		return err
	}
	r.subject = id
	if !r.actor.CanManage(id, target.Roles) {
		return denied
	}
	if target.Status != "active" && r.event != "admin.status" {
		return denied
	}
	// The administrator advisory lock is held across this check and mutation.
	removing := r.event == "admin.roles" && !slices.Contains(r.in.Roles, "owner") ||
		r.event == "admin.status" && r.in.Enabled != nil && !*r.in.Enabled
	if target.Status == "active" && slices.Contains(target.Roles, "owner") && removing {
		var other bool
		if err := r.row(`SELECT EXISTS(SELECT FROM users u JOIN user_roles ur ON ur.user_id=u.id
 JOIN roles ro ON ro.id=ur.role_id WHERE u.status='active' AND ro.code='owner' AND u.id<>$1)`, id).Scan(&other); err != nil {
			return err
		}
		if !other {
			return problem{409, "last_owner"}
		}
	}
	switch r.event {
	case "admin.status":
		if r.in.Enabled == nil {
			return invalid
		}
		status := "disabled"
		if *r.in.Enabled {
			status = "active"
		}
		r.metadata["status"] = status
		if err := r.exec("UPDATE users SET status=$2 WHERE id=$1", id, status); err != nil {
			return err
		}
	case "admin.roles":
		roles := r.in.Roles
		if len(roles) == 0 || len(roles) > 6 {
			return invalid
		}
		slices.Sort(roles)
		if len(slices.Compact(roles)) != len(roles) {
			return invalid
		}
		for _, role := range roles {
			switch role {
			case "admin", "owner":
				if !r.actor.Has("owner.manage") {
					return denied
				}
			case "user", "support", "finance", "operations":
			default:
				return invalid
			}
		}
		if err := r.exec("DELETE FROM user_roles WHERE user_id=$1", id); err != nil {
			return err
		}
		result, err := r.tx.ExecContext(r.ctx, "INSERT INTO user_roles SELECT $1,id FROM roles WHERE code=ANY($2)", id, pq.Array(roles))
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count != int64(len(roles)) {
			return invalid
		}
		r.metadata["before"], r.metadata["roles"] = target.Roles, roles
	case "admin.revoke":
	case "admin.mfa_reset", "admin.recover":
		if id == r.actor.ID {
			return denied
		}
		if !slices.Contains([]string{"lost_access", "identity_verified", "security_incident"}, r.in.Reason) {
			return invalid
		}
		r.metadata["reason"] = r.in.Reason
		if r.event == "admin.mfa_reset" {
			if !target.MFA {
				return invalid
			}
			return r.removeFactor(id)
		}
		token := Token()
		if err := r.exec(`INSERT INTO password_recoveries(user_id,digest,auth_version,issued_by,expires_at)
 SELECT id,$2,auth_version,$3,now()+interval '15 minutes' FROM users WHERE id=$1
 ON CONFLICT(user_id) DO UPDATE SET digest=excluded.digest,auth_version=excluded.auth_version,
 issued_by=excluded.issued_by,expires_at=excluded.expires_at`, id, digest("reset", id, token), r.actor.ID); err != nil {
			return err
		}
		r.out.Body["recoveryToken"] = token
		return nil
	default:
		return denied
	}
	// Remove unredeemed recovery authorizations from a former operator.
	if r.event == "admin.roles" || r.event == "admin.status" || r.event == "admin.revoke" {
		if err := r.exec("DELETE FROM password_recoveries WHERE issued_by=$1", id); err != nil {
			return err
		}
	}
	if err := r.revokeAll(id); err != nil {
		return err
	}
	if r.actor.ID == id {
		r.out.Clear = true
	}
	return nil
}

// This gate does not create or mutate a balance or a ledger record.
func (r *request) adjustmentCheck() error {
	if !uuid.MatchString(r.in.ID) || !slices.Contains([]string{"duplicate", "reconciliation"}, r.in.Reason) {
		return invalid
	}
	var active bool
	if err := r.row("SELECT EXISTS(SELECT FROM users WHERE status='active' AND id=$1)", r.in.ID).Scan(&active); err != nil {
		return err
	}
	if !active {
		return denied
	}
	r.subject = r.in.ID
	r.metadata["reason"] = r.in.Reason
	r.out.Body["allowed"] = true
	return nil
}

type auditEntry struct {
	Actor     string          `json:"actor,omitempty"`
	Action    string          `json:"action"`
	Target    string          `json:"target,omitempty"`
	Outcome   string          `json:"outcome"`
	RequestID string          `json:"requestId"`
	Occurred  time.Time       `json:"occurredAt"`
	Metadata  json.RawMessage `json:"metadata,omitempty"`
}

func (r *request) auditList() error {
	own := r.event == "activity.read"
	if own && r.in.Target != "" && r.in.Target != r.actor.ID {
		return denied
	}
	rows, err := r.tx.QueryContext(r.ctx, `SELECT coalesce(actor::text,''),action,target,outcome,request_id,occurred_at,metadata
 FROM audit_logs WHERE (NOT $1 OR subject=$2 OR (subject IS NULL AND actor=$2 AND action IN ('session.login','session.logout')))
 AND ($3='' OR target=$3) AND ($4='' OR action=$4) AND ($5='' OR outcome=$5)
 AND ($6='' OR request_id::text=$6)
 ORDER BY occurred_at DESC,id LIMIT 50 OFFSET $7`, own, r.actor.ID, r.in.Target, r.in.Action, r.in.Outcome, r.in.RequestID, r.in.Offset)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []auditEntry{}
	for rows.Next() {
		var item auditEntry
		if err := rows.Scan(&item.Actor, &item.Action, &item.Target, &item.Outcome, &item.RequestID, &item.Occurred, &item.Metadata); err != nil {
			return err
		}
		if own {
			item.Actor = ""
			item.Target = ""
			item.Metadata = nil
		}
		items = append(items, item)
	}
	r.out.Body["events"] = items
	return rows.Err()
}
