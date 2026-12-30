package identity

import (
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/access"
)

func (r *request) rotate(id string, fresh bool) error {
	if err := r.exec("UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL", hashToken(r.token)); err != nil {
		return err
	}
	token := Token()
	var sid string
	err := r.row(`INSERT INTO sessions(user_id,token_hash,auth_version,expires_at,reauthenticated_at)
 SELECT id,$1,auth_version,now()+interval '12 hours',CASE WHEN $3 THEN now() END
 FROM users WHERE id=$2 AND status='active' RETURNING id`, hashToken(token), id, fresh).Scan(&sid)
	if err != nil {
		return err
	}
	r.out.Cookie = token
	return nil
}

// Incrementing the version also invalidates outstanding second-factor
// challenges and password reset grants, even if a stale token is presented.
func (r *request) revokeAll(id string) error {
	for _, stmt := range []string{
		"UPDATE users SET auth_version=auth_version+1 WHERE id=$1",
		"UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL",
		"DELETE FROM login_challenges WHERE user_id=$1",
		"DELETE FROM mfa_enrollments WHERE user_id=$1",
		"DELETE FROM password_recoveries WHERE user_id=$1",
	} {
		if err := r.exec(stmt, id); err != nil {
			return err
		}
	}
	return nil
}

func (r *request) register() error {
	email, err := Email(r.in.Email)
	if !r.allow(email) {
		return limited
	}
	if err != nil {
		return invalid
	}
	if code := ValidateNewPassword(r.in.Password, r.in.Confirm, email); code != "" {
		return problem{422, code}
	}
	var enabled bool
	if err := r.row("SELECT value::boolean FROM registration_setting FOR SHARE").Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return problem{403, "registration_closed"}
	}
	phc, err := Hash(r.ctx, r.in.Password)
	if err != nil {
		return err
	}
	r.out.Status = 202
	var id string
	err = r.row("INSERT INTO users(email_norm,password_hash) VALUES($1,$2) ON CONFLICT(email_norm) DO NOTHING RETURNING id", email, phc).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		r.event = "account.registration_ignored"
		return nil
	}
	if err != nil {
		return err
	}
	r.subject = id
	return r.exec("INSERT INTO user_roles SELECT $1,id FROM roles WHERE code='user'", id)
}

func (r *request) recoverPassword() error {
	email, err := Email(r.in.Email)
	if !r.allow(email) {
		return limited
	}
	if err != nil {
		return invalid
	}
	if code := ValidateNewPassword(r.in.Password, r.in.Confirm, email); code != "" {
		return problem{422, code}
	}
	// Pay the same password hashing cost regardless of account or grant existence.
	phc, err := Hash(r.ctx, r.in.Password)
	if err != nil {
		return err
	}
	var id string
	err = r.row(`SELECT id FROM users WHERE email_norm=$1 AND status='active' FOR UPDATE`, email).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	if err != nil {
		return err
	}
	r.subject = id
	var ok bool
	err = r.row(`DELETE FROM password_recoveries p USING users u WHERE p.user_id=u.id AND u.id=$1
 AND p.digest=$2 AND p.auth_version=u.auth_version AND p.expires_at>clock_timestamp() RETURNING true`,
		id, digest("reset", id, r.in.Code)).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	if err != nil {
		return err
	}
	if err := r.exec("UPDATE users SET password_hash=$2 WHERE id=$1", id, phc); err != nil {
		return err
	}
	if err := r.revokeAll(id); err != nil {
		return err
	}
	r.out.Clear = true
	return nil
}

func (r *request) profile() error {
	name := strings.TrimSpace(r.in.Name)
	if utf8.RuneCountInString(name) > 64 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return invalid
	}
	return r.exec("UPDATE users SET display_name=$2 WHERE id=$1", r.actor.ID, name)
}
func (r *request) me() error {
	r.out.Body["account"] = r.actor
	return nil
}
func (r *request) theme() error {
	switch r.in.Theme {
	case "system", "light", "dark":
	default:
		return denied
	}
	r.out.Status = 204
	return r.exec("UPDATE users SET theme_mode=$2 WHERE id=$1", r.actor.ID, r.in.Theme)
}
func (r *request) password() error {
	if !r.allow(r.actor.ID) {
		return limited
	}
	var phc string
	if err := r.row("SELECT password_hash FROM users WHERE id=$1", r.actor.ID).Scan(&phc); err != nil {
		return err
	}
	if !Verify(r.ctx, r.in.Current, phc) {
		return credentials
	}
	if code := ValidateNewPassword(r.in.Password, r.in.Confirm, r.actor.Email); code != "" {
		return problem{422, code}
	}
	if r.in.Current == r.in.Password {
		return problem{422, "password_unchanged"}
	}
	next, err := Hash(r.ctx, r.in.Password)
	if err != nil {
		return err
	}
	if err = r.exec("UPDATE users SET password_hash=$2 WHERE id=$1", r.actor.ID, next); err != nil {
		return err
	}
	if err = r.revokeAll(r.actor.ID); err != nil {
		return err
	}
	return r.rotate(r.actor.ID, false)
}
func (r *request) logout() error {
	r.out.Status = 204
	r.out.Clear = true
	return r.exec("UPDATE sessions SET revoked_at=now() WHERE id=$1", r.actor.SessionID)
}

type SessionInfo struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
	Seen    time.Time `json:"seen"`
	Expires time.Time `json:"expires"`
	Current bool      `json:"current"`
}

func (r *request) sessions() error {
	rows, err := r.tx.QueryContext(r.ctx, `SELECT s.id,s.created_at,s.last_seen_at,s.expires_at,s.id=$2 FROM sessions s JOIN users u ON `+access.ValidSession+`
 WHERE u.id=$1 ORDER BY s.last_seen_at DESC LIMIT 100`, r.actor.ID, r.actor.SessionID)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []SessionInfo{}
	for rows.Next() {
		var s SessionInfo
		if err := rows.Scan(&s.ID, &s.Created, &s.Seen, &s.Expires, &s.Current); err != nil {
			return err
		}
		items = append(items, s)
	}
	r.out.Body["sessions"] = items
	return rows.Err()
}
func (r *request) revoke() error {
	if r.in.Others && r.in.ID == "" {
		r.metadata["others"] = true
		return r.exec("UPDATE sessions SET revoked_at=now() WHERE user_id=$1 AND id<>$2 AND revoked_at IS NULL", r.actor.ID, r.actor.SessionID)
	}
	if r.in.Others || !uuid.MatchString(r.in.ID) {
		return invalid
	}
	var ok bool
	err := r.row("UPDATE sessions SET revoked_at=now() WHERE id=$1 AND user_id=$2 AND revoked_at IS NULL RETURNING true", r.in.ID, r.actor.ID).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return denied
	}
	r.out.Clear = r.in.ID == r.actor.SessionID
	return err
}
