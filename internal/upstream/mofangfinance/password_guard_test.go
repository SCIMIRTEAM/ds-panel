package mofangfinance

import (
	"context"
	"strings"
	"testing"
)

func TestPasswordGuardBeforeUpstream(t *testing.T) {
	// Unroutable base URL: any upstream call would fail with a network error,
	// so the password message proves the guard ran first.
	for _, style := range []string{"frontend", "v1"} {
		c := newTestClient(Credentials{BaseURL: "http://127.0.0.1:1", Options: map[string]string{"api_style": style}})
		ctx := context.Background()
		for _, pw := range []string{"Abcdef1!", "Abcd ef1", "abcdefg1", "Abcdefgh1abcdefghijk2"} {
			if _, err := c.CreateOrder(ctx, OrderRequest{ProductID: "1", Password: pw}); err == nil || !strings.Contains(err.Error(), alnumPasswordError) {
				t.Errorf("%s create %q: %v", style, pw, err)
			}
			if err := c.ResetPassword(ctx, "1", pw); err == nil || err.Error() != alnumPasswordError {
				t.Errorf("%s reset %q: %v", style, pw, err)
			}
			if err := c.Reinstall(ctx, "1", "1", pw); err == nil || err.Error() != alnumPasswordError {
				t.Errorf("%s reinstall %q: %v", style, pw, err)
			}
		}
		for _, pw := range []string{"", "ValidPass12", randAlnumPassword(12)} {
			if err := checkPassword(pw); err != nil {
				t.Errorf("valid %q rejected: %v", pw, err)
			}
		}
	}
}
