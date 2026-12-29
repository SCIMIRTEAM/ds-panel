package identity

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

func (r *request) login() error {
	email, _ := Email(r.in.Email)
	if !r.allow(email) {
		return limited
	}
	var id, phc, status string
	var mfa bool
	err := r.row("SELECT id,password_hash,status,mfa_secret IS NOT NULL FROM users WHERE email_norm=$1 FOR UPDATE", email).Scan(&id, &phc, &status, &mfa)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	r.subject = id
	if !Verify(r.ctx, r.in.Password, phc) || id == "" || status != "active" {
		return credentials
	}
	if !mfa {
		r.actor.ID = id
		return r.rotate(id, false)
	}
	if err := r.exec("UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL", hashToken(r.token)); err != nil {
		return err
	}
	if err := r.exec("DELETE FROM login_challenges WHERE expires_at<=now()"); err != nil {
		return err
	}
	challenge := "c_" + Token()
	if err := r.exec(`INSERT INTO login_challenges(digest,user_id,auth_version,expires_at)
 SELECT $1,id,auth_version,now()+interval '5 minutes' FROM users WHERE id=$2`, hashToken(challenge), id); err != nil {
		return err
	}
	r.out.Cookie = challenge
	r.event = "mfa.challenge"
	r.out.Status = 202
	r.out.Body["challenge"] = true
	return nil
}

func (r *request) challenge() error {
	var id string
	err := r.row(`SELECT u.id FROM users u JOIN login_challenges c ON c.user_id=u.id
 WHERE c.digest=$1 AND c.expires_at>clock_timestamp() AND c.auth_version=u.auth_version
 AND u.status='active' AND u.mfa_secret IS NOT NULL FOR UPDATE OF u`, hashToken(r.token)).Scan(&id)
	if !r.allow(id) {
		return limited
	}
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	if err != nil {
		return err
	}
	r.subject = id
	if err := r.checkFactor(id); err != nil {
		return err
	}
	r.actor.ID = id
	var consumed bool
	err = r.row("DELETE FROM login_challenges WHERE digest=$1 AND expires_at>clock_timestamp() RETURNING true", hashToken(r.token)).Scan(&consumed)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	if err != nil {
		return err
	}
	if err := r.audit("session.login", "success"); err != nil {
		return err
	}
	return r.rotate(id, false)
}

func (r *request) reauthenticate() error {
	if !r.allow(r.actor.ID) {
		return limited
	}
	var phc string
	if err := r.row("SELECT password_hash FROM users WHERE id=$1", r.actor.ID).Scan(&phc); err != nil {
		return err
	}
	if !Verify(r.ctx, r.in.Password, phc) {
		return credentials
	}
	if r.actor.MFA {
		if err := r.checkFactor(r.actor.ID); err != nil {
			return err
		}
		if err := r.audit("mfa.verify", "success"); err != nil {
			return err
		}
	}
	return r.rotate(r.actor.ID, true)
}

// Both callers hold the user row lock through verification and rotation.
func (r *request) checkFactor(id string) error {
	code := strings.TrimSpace(r.in.Code)
	if len(code) != 6 {
		var ok bool
		err := r.row("DELETE FROM mfa_recovery_codes WHERE user_id=$1 AND digest=$2 RETURNING true", id, codeDigest(id, code)).Scan(&ok)
		if errors.Is(err, sql.ErrNoRows) {
			return credentials
		}
		if err != nil {
			return err
		}
		r.actor.ID = id
		return r.audit("mfa.recovery_used", "success")
	}
	var encrypted []byte
	var last int64
	if err := r.row("SELECT mfa_secret,mfa_step FROM users WHERE id=$1", id).Scan(&encrypted, &last); err != nil {
		return err
	}
	seed, err := r.vault.OpenSeed(id, encrypted)
	if err != nil {
		return err
	}
	defer clear(seed)
	step, ok := matchStep(seed, code, time.Now(), last)
	if !ok {
		return credentials
	}
	var advanced bool
	err = r.row("UPDATE users SET mfa_step=$2 WHERE id=$1 AND mfa_step<$2 RETURNING true", id, step).Scan(&advanced)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	return err
}

func (r *request) enroll() error {
	if r.actor.MFA {
		return denied
	}
	seed, secret, uri := provision(r.actor.Email)
	defer clear(seed)
	sealed, err := r.vault.SealSeed(r.actor.ID, seed)
	if err != nil {
		return err
	}
	err = r.exec(`INSERT INTO mfa_enrollments(user_id,session_id,sealed,expires_at)
 VALUES($1,$2,$3,now()+interval '5 minutes')
 ON CONFLICT(user_id) DO UPDATE SET session_id=excluded.session_id,sealed=excluded.sealed,expires_at=excluded.expires_at`,
		r.actor.ID, r.actor.SessionID, sealed)
	r.out.Body["secret"], r.out.Body["uri"] = secret, uri
	return err
}
func (r *request) activate() error {
	if !r.allow(r.actor.ID) {
		return limited
	}
	if r.actor.MFA {
		return denied
	}
	var encrypted []byte
	err := r.row(`DELETE FROM mfa_enrollments WHERE user_id=$1 AND session_id=$2 AND expires_at>clock_timestamp()
 RETURNING sealed`, r.actor.ID, r.actor.SessionID).Scan(&encrypted)
	if errors.Is(err, sql.ErrNoRows) {
		return credentials
	}
	if err != nil {
		return err
	}
	seed, err := r.vault.OpenSeed(r.actor.ID, encrypted)
	if err != nil {
		return err
	}
	defer clear(seed)
	step, ok := matchStep(seed, r.in.Code, time.Now(), -1)
	if !ok {
		return credentials
	}
	if err = r.exec("UPDATE users SET mfa_secret=$2,mfa_step=$3 WHERE id=$1", r.actor.ID, encrypted, step); err != nil {
		return err
	}
	return r.replaceCodes()
}
func (r *request) regenerate() error {
	if !r.actor.MFA {
		return denied
	}
	return r.replaceCodes()
}
func (r *request) replaceCodes() error {
	id := r.actor.ID
	if err := r.exec("DELETE FROM mfa_recovery_codes WHERE user_id=$1", id); err != nil {
		return err
	}
	codes := make([]string, 10)
	for i := range codes {
		codes[i] = recoveryCode()
		if err := r.exec("INSERT INTO mfa_recovery_codes VALUES($1,$2)", id, codeDigest(id, codes[i])); err != nil {
			return err
		}
	}
	r.out.Body["codes"] = codes
	if err := r.revokeAll(id); err != nil {
		return err
	}
	return r.rotate(id, false)
}
func (r *request) removeFactor(id string) error {
	if err := r.exec("DELETE FROM mfa_recovery_codes WHERE user_id=$1", id); err != nil {
		return err
	}
	if err := r.exec("UPDATE users SET mfa_secret=NULL,mfa_step=-1 WHERE id=$1", id); err != nil {
		return err
	}
	return r.revokeAll(id)
}
func (r *request) disableMFA() error {
	if !r.actor.MFA {
		return denied
	}
	if err := r.removeFactor(r.actor.ID); err != nil {
		return err
	}
	return r.rotate(r.actor.ID, false)
}
