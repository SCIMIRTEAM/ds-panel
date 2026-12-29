package identity

import (
	"crypto/rand"
	"strings"
	"testing"
)

func TestPassword(t *testing.T) {
	email, err := Email(" Admin@Example.Invalid ")
	if err != nil || email != "admin@example.invalid" {
		t.Fatal("normalization")
	}
	if _, err := Email("A <a@example.invalid>"); err == nil {
		t.Fatal("display address accepted")
	}
	secret := rand.Text() + "aA3!"
	if !Strong(secret, secret, email) || Strong(secret, "", email) || Strong(strings.Repeat("a", 20), strings.Repeat("a", 20), email) {
		t.Fatal("password policy")
	}
	a, err := Hash(t.Context(), secret)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Hash(t.Context(), secret)
	if err != nil || a == b || !strings.HasPrefix(a, prefix) || !Verify(t.Context(), secret, a) || Verify(t.Context(), secret, b+"x") || Verify(t.Context(), rand.Text(), a) {
		t.Fatal("PHC verification")
	}
}
