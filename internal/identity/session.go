package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
)

var ErrCredentials = errors.New("invalid credentials")

func Token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func hashToken(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func Login(ctx context.Context, db *sql.DB, email, password, old string) (string, error) {
	normalized, _ := Email(email)
	var user, phc, status string
	var version int64
	err := db.QueryRowContext(ctx, "SELECT id,password_hash,status,auth_version FROM users WHERE email_norm=$1", normalized).Scan(&user, &phc, &status, &version)
	if !Verify(ctx, password, phc) || err != nil || status != "active" || normalized == "" {
		return "", ErrCredentials
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL", hashToken(old)); err != nil {
		return "", err
	}
	token := Token()
	var id string
	if err = tx.QueryRowContext(ctx, `INSERT INTO sessions(user_id,token_hash,auth_version,expires_at)
 SELECT id,$1,auth_version,now()+interval '12 hours' FROM users
 WHERE id=$2 AND auth_version=$3 AND status='active' RETURNING id`, hashToken(token), user, version).Scan(&id); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 VALUES($1,'session.login',$2,'success',gen_random_uuid())`, user, id); err != nil {
		return "", err
	}
	return token, tx.Commit()
}

type Account struct {
	Email string
	Theme string
}

const activeSession = `s.user_id=u.id AND s.auth_version=u.auth_version AND u.status='active'
 AND s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>now()
 AND s.last_seen_at>now()-interval '30 minutes'`

func Session(ctx context.Context, db *sql.DB, token string) (Account, error) {
	var user Account
	if len(token) != 43 {
		return user, nil
	}
	err := db.QueryRowContext(ctx, `UPDATE sessions s SET last_seen_at=now() FROM users u WHERE `+
		activeSession+` RETURNING u.email_norm,u.theme_mode`, hashToken(token)).Scan(&user.Email, &user.Theme)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, nil
	}
	return user, err
}

func SetTheme(ctx context.Context, db *sql.DB, token, theme string) error {
	if theme != "light" && theme != "dark" && theme != "system" {
		return ErrCredentials
	}
	var id string
	return db.QueryRowContext(ctx, `UPDATE users u SET theme_mode=$2 FROM sessions s WHERE `+
		activeSession+` RETURNING u.id`, hashToken(token), theme).Scan(&id)
}

func Logout(ctx context.Context, db *sql.DB, token string) error {
	result, err := db.ExecContext(ctx, `WITH revoked AS (
 UPDATE sessions SET revoked_at=now() WHERE token_hash=$1 AND revoked_at IS NULL
 AND expires_at>now() AND last_seen_at>now()-interval '30 minutes' RETURNING user_id,id)
 INSERT INTO audit_logs(actor,action,target,outcome,request_id)
 SELECT user_id,'session.logout',id::text,'success',gen_random_uuid() FROM revoked`, hashToken(token))
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		return ErrCredentials
	}
	return nil
}
