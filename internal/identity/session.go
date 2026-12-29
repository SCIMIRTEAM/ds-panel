package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"

	"ds-panel/internal/access"
)

func Token() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func hashToken(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func Session(ctx context.Context, db *sql.DB, token string) (access.Account, error) {
	if len(token) != 43 {
		return access.Account{}, nil
	}
	return access.Lookup(ctx, db, hashToken(token))
}
