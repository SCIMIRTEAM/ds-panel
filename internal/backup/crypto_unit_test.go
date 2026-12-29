package backup

import (
	"bytes"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestEncryptedStreamRoundtripAndTamper(t *testing.T) {
	dir := t.TempDir()
	passFile := filepath.Join(dir, "pass")
	if err := os.WriteFile(passFile, []byte("correct horse battery staple\n"), 0600); err != nil {
		t.Fatal(err)
	}
	wrongFile := filepath.Join(dir, "wrong")
	if err := os.WriteFile(wrongFile, []byte("wrong passphrase\n"), 0600); err != nil {
		t.Fatal(err)
	}
	plain := make([]byte, 2*chunkSize+12345)
	for i := range plain {
		plain[i] = byte((i*37 + i/1024) % 251)
	}
	var enc bytes.Buffer
	km := keyMaterial{passphraseFile: passFile}
	if err := writeEncrypted(&enc, bytes.NewReader(plain), km); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(enc.Bytes(), plain[:4096]) {
		t.Fatal("plaintext leaked into encrypted stream")
	}
	dec := func(input []byte, k keyMaterial) ([]byte, error) {
		var out bytes.Buffer
		err := readEncrypted(&out, bytes.NewReader(input), k)
		return out.Bytes(), err
	}
	got, err := dec(enc.Bytes(), km)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("roundtrip mismatch: %v", err)
	}
	if _, err := dec(enc.Bytes(), keyMaterial{passphraseFile: wrongFile}); !errors.Is(err, ErrCrypto) {
		t.Fatalf("wrong passphrase accepted: %v", err)
	}
	if _, err := dec(enc.Bytes(), keyMaterial{}); !errors.Is(err, ErrCrypto) {
		t.Fatalf("missing key accepted: %v", err)
	}
	// Bit flip near the end of the payload.
	tampered := append([]byte(nil), enc.Bytes()...)
	tampered[len(tampered)-10] ^= 0x40
	if _, err := dec(tampered, km); !errors.Is(err, ErrCrypto) {
		t.Fatal("tampered ciphertext accepted")
	}
	// Truncation and trailing garbage must both fail.
	if _, err := dec(enc.Bytes()[:len(enc.Bytes())-3], km); err == nil {
		t.Fatal("truncated stream accepted")
	}
	extra := append(append([]byte(nil), enc.Bytes()...), 0x01)
	if _, err := dec(extra, km); err == nil {
		t.Fatal("trailing garbage accepted")
	}

	// Exact multiple chunk boundary and empty input both roundtrip.
	for _, size := range []int{0, chunkSize, 2 * chunkSize} {
		buf := make([]byte, size)
		var e2, d2 bytes.Buffer
		if err := writeEncrypted(&e2, bytes.NewReader(buf), km); err != nil {
			t.Fatal(err)
		}
		if err := readEncrypted(&d2, &e2, km); err != nil || !bytes.Equal(d2.Bytes(), buf) {
			t.Fatalf("size %d roundtrip failed: %v", size, err)
		}
	}

	// Raw 32-byte key file (raw, hex, base64) support.
	rawKey := bytes.Repeat([]byte{0x5a}, 32)
	for _, content := range [][]byte{rawKey, []byte(hex.EncodeToString(rawKey) + "\n")} {
		kf := filepath.Join(dir, "enc.key")
		if err := os.WriteFile(kf, content, 0600); err != nil {
			t.Fatal(err)
		}
		var e3, d3 bytes.Buffer
		if err := writeEncrypted(&e3, bytes.NewReader([]byte("payload")), keyMaterial{keyFile: kf}); err != nil {
			t.Fatal(err)
		}
		if err := readEncrypted(&d3, io.LimitReader(&e3, 1<<20), keyMaterial{keyFile: kf}); err != nil || d3.String() != "payload" {
			t.Fatalf("key file roundtrip failed: %v", err)
		}
	}
}

func TestCleanArchiveName(t *testing.T) {
	for _, ok := range []string{"manifest.json", "files/attachments/abc", "a/b/c.txt"} {
		if _, err := cleanArchiveName(ok); err != nil {
			t.Errorf("rejected valid path %q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "..", "../x", "a/../b", "/abs", "./x", "a//b", "a/b/", `C:\win`, `a\..\b`, "a/..", "x\x00y"} {
		if _, err := cleanArchiveName(bad); err == nil {
			t.Errorf("accepted unsafe path %q", bad)
		}
	}
}
