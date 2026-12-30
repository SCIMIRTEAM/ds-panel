// Package identity owns credentials and authenticated sessions.
package identity

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Accept only a known parameter suite before allocating any hash memory.
const prefix = "$argon2id$v=19$m=65536,t=3,p=2$"

var slots = make(chan struct{}, 2)

func Email(input string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(input))
	a, err := mail.ParseAddress(s)
	if err != nil || len(s) > 254 || a.Address != s || a.Name != "" || strings.ContainsAny(s, "\r\n\t ") {
		return "", errors.New("invalid email")
	}
	return s, nil
}

// ValidateNewPassword returns a public error code for new credentials only.
func ValidateNewPassword(password, confirm, email string) string {
	if len(password) > 256 {
		return "password_too_long"
	}
	if !utf8.ValidString(password) || strings.IndexFunc(password, unicode.IsControl) >= 0 {
		return "password_invalid"
	}
	if utf8.RuneCountInString(password) < 7 {
		return "password_too_short"
	}
	var lower, upper, symbol bool
	for _, r := range password {
		switch {
		case unicode.IsLower(r):
			lower = true
		case unicode.IsUpper(r):
			upper = true
		case !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsSpace(r):
			symbol = true
		}
	}
	switch {
	case !upper:
		return "password_upper"
	case !lower:
		return "password_lower"
	case !symbol:
		return "password_symbol"
	case email != "" && strings.Contains(strings.ToLower(password), email):
		return "password_email"
	case password != confirm:
		return "password_mismatch"
	}
	return ""
}

func derive(ctx context.Context, password string, salt []byte) ([]byte, error) {
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 2, 32), nil
}

func Hash(ctx context.Context, password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	hash, err := derive(ctx, password, salt)
	if err != nil {
		return "", err
	}
	return prefix + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(hash), nil
}

// Verify also performs a derivation for absent accounts.
func Verify(ctx context.Context, password, phc string) bool {
	body, known := strings.CutPrefix(phc, prefix)
	s, h, _ := strings.Cut(body, "$")
	salt, e1 := base64.RawStdEncoding.DecodeString(s)
	want, e2 := base64.RawStdEncoding.DecodeString(h)
	valid := known && e1 == nil && e2 == nil && len(salt) == 16 && len(want) == 32
	if !valid {
		salt = make([]byte, 16)
	}
	got, err := derive(ctx, password, salt)
	return err == nil && valid && subtle.ConstantTimeCompare(got, want) == 1
}
