package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const MaxExtractedBinaryBytes = 256 << 20 // 256 MiB

var (
	ErrNoTrustedPublicKey = errors.New("no_trusted_public_key")
	ErrInvalidPublicKey   = errors.New("invalid_public_key")
	ErrSignatureInvalid   = errors.New("signature_invalid")
	ErrChecksumMismatch   = errors.New("checksum_mismatch")
	ErrChecksumMissing    = errors.New("checksum_missing")
	ErrInvalidArchive     = errors.New("invalid_archive")
)

// ParsePublicKey decodes a base64-encoded 32-byte Ed25519 public key.
func ParsePublicKey(raw string) (ed25519.PublicKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, ErrInvalidPublicKey
	}
	var decoded []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, decErr := enc.DecodeString(s); decErr == nil {
			decoded = b
			err = nil
			break
		} else {
			err = decErr
		}
	}
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, ErrInvalidPublicKey
	}
	return ed25519.PublicKey(decoded), nil
}

// ParsePrivateKey decodes a base64-encoded Ed25519 private key (either 32-byte
// seed or 64-byte full private key).
func ParsePrivateKey(raw string) (ed25519.PrivateKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty private key")
	}
	var decoded []byte
	var err error
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.RawURLEncoding} {
		if b, decErr := enc.DecodeString(s); decErr == nil {
			decoded = b
			err = nil
			break
		} else {
			err = decErr
		}
	}
	if err != nil {
		return nil, errors.New("invalid base64 private key")
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		// Derive the public key from the seed instead of trusting the appended bytes.
		key := ed25519.NewKeyFromSeed(decoded[:ed25519.SeedSize])
		if !key.Equal(ed25519.PrivateKey(decoded)) {
			return nil, errors.New("Ed25519 private key contains an inconsistent public key")
		}
		return key, nil
	default:
		return nil, fmt.Errorf("expected 32-byte seed or 64-byte Ed25519 private key, got %d bytes", len(decoded))
	}
}

// VerifyChecksumsSignature verifies a base64-encoded Ed25519 signature over the
// exact raw bytes of checksums.txt against at least one trusted public key.
func VerifyChecksumsSignature(checksumsRaw []byte, sigBase64 string, trusted []ed25519.PublicKey) error {
	if len(trusted) == 0 {
		return ErrNoTrustedPublicKey
	}
	sigText := strings.TrimSpace(sigBase64)
	if sigText == "" {
		return ErrSignatureInvalid
	}
	var sig []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if b, err := enc.DecodeString(sigText); err == nil {
			sig = b
			break
		}
	}
	if len(sig) != ed25519.SignatureSize {
		return ErrSignatureInvalid
	}
	for _, pub := range trusted {
		if len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, checksumsRaw, sig) {
			return nil
		}
	}
	return ErrSignatureInvalid
}

// ParseChecksums parses sha256sum output ("<64hex>  <filename>" or "<64hex> *<filename>").
func ParseChecksums(raw []byte) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			continue
		}
		if _, err := hex.DecodeString(sum); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
			continue
		}
		out[name] = sum
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// FileSHA256 computes the lowercase hex SHA-256 digest of a regular file.
func FileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFileSHA256 verifies a file's SHA-256 digest against expectedHex.
func VerifyFileSHA256(filePath, expectedHex string) error {
	expected := strings.ToLower(strings.TrimSpace(expectedHex))
	if len(expected) != 64 {
		return ErrChecksumMismatch
	}
	actual, err := FileSHA256(filePath)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		return ErrChecksumMismatch
	}
	return nil
}

// ExtractBinary extracts the ds-panel executable from a verified .tar.gz or .zip
// release archive into destPath with mode 0755.
func ExtractBinary(archivePath, destPath, targetOS string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return err
	}
	wantName := "ds-panel"
	if targetOS == "windows" {
		wantName = "ds-panel.exe"
	}
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		return extractFromTarGz(archivePath, destPath, wantName)
	case strings.HasSuffix(lower, ".zip"):
		return extractFromZip(archivePath, destPath, wantName)
	default:
		return ErrInvalidArchive
	}
}

func cleanArchiveMember(name string) (string, bool) {
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "\x00") {
		return "", false
	}
	cleaned := path.Clean(name)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return "", false
	}
	return cleaned, true
}

func extractFromTarGz(archivePath, destPath, wantName string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return ErrInvalidArchive
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	found := false
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ErrInvalidArchive
		}
		name, ok := cleanArchiveMember(hdr.Name)
		if !ok {
			return ErrInvalidArchive
		}
		// Reject symlinks/hardlinks outright in release tarballs.
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return ErrInvalidArchive
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if path.Base(name) != wantName || strings.Contains(name, "/") {
			continue
		}
		if hdr.Size <= 0 || hdr.Size > MaxExtractedBinaryBytes {
			return ErrInvalidArchive
		}
		if err := writeExecutableFromReader(destPath, tr, hdr.Size); err != nil {
			return err
		}
		found = true
		break
	}
	if !found {
		return ErrInvalidArchive
	}
	return nil
}

func extractFromZip(archivePath, destPath, wantName string) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return ErrInvalidArchive
	}
	defer zr.Close()

	for _, entry := range zr.File {
		name, ok := cleanArchiveMember(entry.Name)
		if !ok {
			return ErrInvalidArchive
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			return ErrInvalidArchive
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		if path.Base(name) != wantName || strings.Contains(name, "/") {
			continue
		}
		if entry.UncompressedSize64 == 0 || entry.UncompressedSize64 > MaxExtractedBinaryBytes {
			return ErrInvalidArchive
		}
		rc, err := entry.Open()
		if err != nil {
			return ErrInvalidArchive
		}
		werr := writeExecutableFromReader(destPath, rc, int64(entry.UncompressedSize64))
		rc.Close()
		return werr
	}
	return ErrInvalidArchive
}

func writeExecutableFromReader(destPath string, src io.Reader, expectedSize int64) error {
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(src, MaxExtractedBinaryBytes+1))
	if err != nil || n == 0 || n > MaxExtractedBinaryBytes || (expectedSize > 0 && n != expectedSize) {
		out.Close()
		os.Remove(destPath)
		return ErrInvalidArchive
	}
	if err := out.Chmod(0755); err != nil {
		out.Close()
		os.Remove(destPath)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(destPath)
		return err
	}
	return out.Close()
}
