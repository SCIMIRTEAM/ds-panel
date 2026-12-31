package mofangfinance

import (
	"crypto/rand"
	"errors"
	"math/big"
	"regexp"
)

const alnumPasswordError = "密码需为 8–20 位，只能包含大写字母、小写字母和数字，不能使用符号"

var alnumPasswordRe = regexp.MustCompile("^[A-Za-z0-9]+$")

// validateAlnumPassword rejects passwords the member API refuses before
// anything is sent upstream: 8–20 ASCII letters and digits, with at least one
// uppercase letter, one lowercase letter and one digit.
func validateAlnumPassword(p string) error {
	if len(p) < 8 || len(p) > 20 || !alnumPasswordRe.MatchString(p) {
		return errors.New(alnumPasswordError)
	}
	var up, low, dig bool
	for i := 0; i < len(p); i++ {
		switch c := p[i]; {
		case c >= 'A' && c <= 'Z':
			up = true
		case c >= 'a' && c <= 'z':
			low = true
		case c >= '0' && c <= '9':
			dig = true
		}
	}
	if !(up && low && dig) {
		return errors.New(alnumPasswordError)
	}
	return nil
}

const (
	alnumUpper   = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	alnumLower   = "abcdefghijkmnopqrstuvwxyz"
	alnumDigit   = "23456789"
	alnumSymbols = alnumUpper + alnumLower + alnumDigit
)

// randPick returns one character of set, or 0 when the system source fails.
func randPick(set string) byte {
	v, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
	if err != nil {
		return 0
	}
	return set[v.Int64()]
}

// randString returns n characters from an unambiguous alphabet.
func randString(n int) string {
	if n <= 0 {
		return ""
	}
	out := make([]byte, n)
	for i := range out {
		b := randPick(alnumSymbols)
		if b == 0 {
			return ""
		}
		out[i] = b
	}
	return string(out)
}

// randAlnumPassword returns a password that satisfies the member API policy:
// one upper, one lower and one digit, then shuffled. It returns "" when the
// system source fails or the requested length cannot satisfy the policy.
func randAlnumPassword(n int) string {
	if n < 8 {
		n = 8
	}
	p := []byte{randPick(alnumUpper), randPick(alnumLower), randPick(alnumDigit)}
	for len(p) < n {
		p = append(p, randPick(alnumSymbols))
	}
	for i := len(p) - 1; i > 0; i-- {
		v, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return ""
		}
		j := int(v.Int64())
		p[i], p[j] = p[j], p[i]
	}
	if validateAlnumPassword(string(p)) != nil {
		return ""
	}
	return string(p)
}
