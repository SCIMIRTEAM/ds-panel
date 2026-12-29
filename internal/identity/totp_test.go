package identity

import (
	"bytes"
	"crypto/rand"
	"testing"
	"time"
)

func TestStepsAndRecoveryDomains(t *testing.T) {
	seed := make([]byte, 20)
	rand.Read(seed)
	now := time.Now()
	step := now.Unix() / 30
	for _, delta := range []int64{-1, 0, 1} {
		value := totp(seed, step+delta)
		if len(value) != 6 {
			t.Fatal("invalid length")
		}
		used, ok := matchStep(seed, value, now, -1)
		if !ok {
			t.Fatal("clock skew not allowed")
		}
		if _, ok := matchStep(seed, value, now, used); ok {
			t.Fatal("replay")
		}
	}
	code := recoveryCode()
	if bytes.Equal(codeDigest("one", code), codeDigest("two", code)) {
		t.Fatal("cross-account digest")
	}
}
