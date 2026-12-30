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
	// An existing password without symbols must still verify.
	secret := rand.Text() + "aA3"
	a, err := Hash(t.Context(), secret)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Hash(t.Context(), secret)
	if err != nil || a == b || !strings.HasPrefix(a, prefix) || !Verify(t.Context(), secret, a) || Verify(t.Context(), secret, b+"x") || Verify(t.Context(), rand.Text(), a) {
		t.Fatal("PHC verification")
	}
}

func TestValidateNewPassword(t *testing.T) {
	for _, tc := range []struct{ password, want string }{
		{"Aaaaaa!", ""},
		{"Éé中文文文！", ""},
		{"Aa中中中!", "password_too_short"},
		{"aaaaaa!", "password_upper"},
		{"AAAAAA!", "password_lower"},
		{"Aa12345", "password_symbol"},
		{"Aa123中 ", "password_symbol"},
		{"Aa1234!\n", "password_invalid"},
		{"Admin@example.invalid!", "password_email"},
		{"Aa" + strings.Repeat("é", 126) + "!!", ""},
		{"Aa" + strings.Repeat("é", 126) + "!!!", "password_too_long"},
	} {
		if got := ValidateNewPassword(tc.password, tc.password, "admin@example.invalid"); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.password, got, tc.want)
		}
	}
}
