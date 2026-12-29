// Package access resolves permissions from current membership on each request.
package access

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/lib/pq"
)

type Account struct {
	ID          string   `json:"id"`
	Email       string   `json:"email"`
	Name        string   `json:"name"`
	Theme       string   `json:"theme"`
	MFA         bool     `json:"mfa"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	Recent      bool     `json:"recent"`
	SessionID   string   `json:"-"`
}

func (a Account) Has(permission string) bool {
	return a.ID != "" && slices.Contains(a.Permissions, permission)
}
func (a Account) CanManage(id string, roles []string) bool {
	if !a.Has("users.manage") {
		return false
	}
	if a.Has("owner.manage") {
		return true
	}
	return id != a.ID && !slices.Contains(roles, "owner") && !slices.Contains(roles, "admin")
}

type Reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const ValidSession = `s.user_id=u.id AND s.auth_version=u.auth_version AND u.status='active'
 AND s.revoked_at IS NULL AND s.expires_at>clock_timestamp()
 AND s.last_seen_at>clock_timestamp()-interval '30 minutes'`

func Lookup(ctx context.Context, db Reader, hash []byte) (Account, error) {
	var a Account
	err := db.QueryRowContext(ctx, `SELECT u.id,u.email_norm,u.display_name,u.theme_mode,u.mfa_secret IS NOT NULL,s.id,
 coalesce(s.reauthenticated_at>clock_timestamp()-interval '5 minutes',false),
 ARRAY(SELECT r.code FROM roles r JOIN user_roles ur ON ur.role_id=r.id WHERE ur.user_id=u.id ORDER BY 1),
 ARRAY(SELECT DISTINCT p.code FROM permissions p JOIN role_permissions rp ON rp.permission_id=p.id
 JOIN user_roles ur ON ur.role_id=rp.role_id WHERE ur.user_id=u.id ORDER BY 1)
 FROM sessions s JOIN users u ON `+ValidSession+` WHERE s.token_hash=$1`, hash).Scan(
		&a.ID, &a.Email, &a.Name, &a.Theme, &a.MFA, &a.SessionID, &a.Recent, pq.Array(&a.Roles), pq.Array(&a.Permissions))
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, nil
	}
	return a, err
}
