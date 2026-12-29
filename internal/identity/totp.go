package identity

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type Vault interface {
	SealSeed(string, []byte) ([]byte, error)
	OpenSeed(string, []byte) ([]byte, error)
}

var base32Text = base32.StdEncoding.WithPadding(base32.NoPadding)

func provision(email string) ([]byte, string, string) {
	seed := make([]byte, 20)
	rand.Read(seed)
	secret := base32Text.EncodeToString(seed)
	uri := "otpauth://totp/DS-Panel:" + url.PathEscape(email) + "?" + url.Values{
		"secret": {secret}, "issuer": {"DS-Panel"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"},
	}.Encode()
	return seed, secret, uri
}

// RFC 6238 with the six-digit HOTP truncation from RFC 4226.
func totp(seed []byte, step int64) string {
	mac := hmac.New(sha1.New, seed)
	mac.Write(binary.BigEndian.AppendUint64(nil, uint64(step)))
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := binary.BigEndian.Uint32(sum[offset:]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1000000)
}

func matchStep(seed []byte, code string, now time.Time, last int64) (int64, bool) {
	current := now.Unix() / 30
	matched := int64(-1)
	for i := current - 1; i <= current+1; i++ {
		if subtle.ConstantTimeCompare([]byte(totp(seed, i)), []byte(code)) == 1 {
			matched = i
		}
	}
	return matched, matched > last
}

func recoveryCode() string {
	var raw [16]byte
	rand.Read(raw[:])
	s := base32Text.EncodeToString(raw[:])
	return s[:6] + "-" + s[6:11] + "-" + s[11:16] + "-" + s[16:21] + "-" + s[21:]
}

func digest(use, id, value string) []byte {
	sum := sha256.Sum256([]byte("ds-panel/v1/" + use + "/" + id + "/" + value))
	return sum[:]
}
func codeDigest(user, code string) []byte {
	return digest("mfa-recovery", user, strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(code), "-", "")))
}
