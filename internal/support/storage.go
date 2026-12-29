// Package support implements tickets, support queues and private attachment storage.
package support

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"ds-panel/internal/access"
)

const (
	MaxAttachmentBytes       = 5 * 1024 * 1024 // 5 MiB per attachment
	MaxAttachmentsPerMessage = 5
	MaxAttachmentsPerTicket  = 20
)

var (
	ErrInvalidAttachment  = access.Problem{Status: 400, Code: "invalid_attachment"}
	ErrAttachmentTooLarge = access.Problem{Status: 413, Code: "attachment_too_large"}
	ErrAttachmentLimit    = access.Problem{Status: 409, Code: "attachment_limit_exceeded"}
	ErrAttachmentNotFound = access.Problem{Status: 404, Code: "not_found"}
)

var storageKeyPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

var dangerousExtensions = map[string]bool{
	".html": true, ".htm": true, ".xhtml": true, ".shtml": true,
	".svg": true, ".svgz": true, ".xml": true, ".xsl": true,
	".js": true, ".mjs": true, ".cjs": true, ".jsx": true, ".ts": true, ".tsx": true,
	".css": true, ".wasm": true,
	".exe": true, ".dll": true, ".so": true, ".dylib": true, ".bin": true,
	".bat": true, ".cmd": true, ".com": true, ".scr": true, ".msi": true, ".ps1": true, ".vbs": true,
	".sh": true, ".bash": true, ".zsh": true, ".csh": true,
	".php": true, ".phtml": true, ".jsp": true, ".asp": true, ".aspx": true,
	".py": true, ".rb": true, ".pl": true, ".jar": true, ".war": true, ".apk": true,
	".zip": true, ".gz": true, ".tar": true, ".7z": true, ".rar": true,
}

var mimeExtensions = map[string]string{
	"image/png":       ".png",
	"image/jpeg":      ".jpg",
	"image/webp":      ".webp",
	"application/pdf": ".pdf",
	"text/plain":      ".txt",
}

// ValidateAndSniff verifies attachment size, rejects dangerous file extensions
// and payloads (HTML/SVG/XML/scripts/executables), determines the true MIME
// type strictly from content bytes (never trusting client headers), sanitizes
// the display filename, and computes the SHA-256 hex digest.
func ValidateAndSniff(rawName string, data []byte) (cleanName, detectedMIME, digestHex string, err error) {
	if len(data) == 0 {
		return "", "", "", ErrInvalidAttachment
	}
	if len(data) > MaxAttachmentBytes {
		return "", "", "", ErrAttachmentTooLarge
	}
	base := extractBaseName(rawName)
	ext := strings.ToLower(filepath.Ext(base))
	if dangerousExtensions[ext] {
		return "", "", "", ErrInvalidAttachment
	}

	detectedMIME, err = sniffSafeMIME(data)
	if err != nil {
		return "", "", "", err
	}
	cleanName = SanitizeFilename(base, detectedMIME)
	sum := sha256.Sum256(data)
	return cleanName, detectedMIME, hex.EncodeToString(sum[:]), nil
}

func sniffSafeMIME(data []byte) (string, error) {
	// 1. Strict magic-byte matching for allowed binary formats.
	if bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return "image/png", nil
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg", nil
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp", nil
	}
	if bytes.HasPrefix(data, []byte("%PDF-")) {
		return "application/pdf", nil
	}

	// 2. Reject known executable / archive / PostScript / script headers.
	for _, sig := range [][]byte{
		{'M', 'Z'},                     // PE / Windows EXE/DLL
		{0x7f, 'E', 'L', 'F'},          // ELF binary
		{0xca, 0xfe, 0xba, 0xbe},       // Mach-O / Java class
		{0xfe, 0xed, 0xfa, 0xce},       // Mach-O
		{0xcf, 0xfa, 0xed, 0xfe},       // Mach-O 64
		{'P', 'K', 0x03, 0x04},         // ZIP / Office / JAR
		{'#', '!'},                     // Shell / interpreter script
		{'%', '!', 'P', 'S'},           // PostScript
		{0x1f, 0x8b},                   // gzip
		{'R', 'a', 'r', '!'},           // RAR
		{'7', 'z', 0xbc, 0xaf, 0x27},   // 7z
	} {
		if bytes.HasPrefix(data, sig) {
			return "", ErrInvalidAttachment
		}
	}

	// 3. Only UTF-8 plain text without NUL/binary control chars or markup/script payloads.
	if !utf8.Valid(data) {
		return "", ErrInvalidAttachment
	}
	for _, b := range data {
		if b == 0 || (b < 0x20 && b != '\t' && b != '\n' && b != '\r') || b == 0x7f {
			return "", ErrInvalidAttachment
		}
	}

	sniffed := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	if sniffed != "text/plain" {
		return "", ErrInvalidAttachment
	}

	sample := data
	if len(sample) > 65536 {
		sample = sample[:65536]
	}
	lower := strings.ToLower(string(sample))
	trimmed := strings.TrimSpace(strings.TrimPrefix(lower, "\ufeff"))
	for _, prefix := range []string{"<!doctype", "<html", "<svg", "<?xml", "<script", "<iframe", "<object", "<embed", "<head", "<body"} {
		if strings.HasPrefix(trimmed, prefix) {
			return "", ErrInvalidAttachment
		}
	}
	for _, marker := range []string{"<script", "</script", "<svg", "<!doctype html", "<html", "<iframe", "<object", "<embed", "javascript:"} {
		if strings.Contains(lower, marker) {
			return "", ErrInvalidAttachment
		}
	}
	return "text/plain", nil
}

func extractBaseName(raw string) string {
	// Strip both Unix and Windows path separators before extracting basename.
	s := strings.ReplaceAll(raw, "\\", "/")
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.TrimSpace(s)
}

// SanitizeFilename produces a safe display filename without path separators,
// traversal segments, quotes, or control characters. It is never used as a
// filesystem path.
func SanitizeFilename(rawName, detectedMIME string) string {
	base := extractBaseName(rawName)
	var b strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' || r == '"' || r == '\'' || r == ';' || r == ':' || r == '*' || r == '?' || r == '<' || r == '>' || r == '|' {
			b.WriteByte('_')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.Trim(b.String(), " .")
	clean = strings.ReplaceAll(clean, "..", "_")
	if len([]rune(clean)) > 120 {
		rs := []rune(clean)
		clean = string(rs[:120])
	}
	fallbackExt := mimeExtensions[detectedMIME]
	if fallbackExt == "" {
		fallbackExt = ".bin"
	}
	if clean == "" || clean == "." || clean == ".." {
		return "attachment" + fallbackExt
	}
	if filepath.Ext(clean) == "" {
		clean += fallbackExt
	}
	return clean
}

// ContentDispositionAttachment builds a safe Content-Disposition: attachment header.
func ContentDispositionAttachment(filename string) string {
	safeASCII := make([]byte, 0, len(filename))
	nonASCII := false
	for _, r := range filename {
		if r >= 0x20 && r <= 0x7e && r != '"' && r != '\\' && r != ';' {
			safeASCII = append(safeASCII, byte(r))
		} else {
			nonASCII = true
			safeASCII = append(safeASCII, '_')
		}
	}
	asciiName := strings.Trim(string(safeASCII), " .")
	if asciiName == "" {
		asciiName = "attachment"
	}
	disp := mime.FormatMediaType("attachment", map[string]string{"filename": asciiName})
	if disp == "" {
		disp = fmt.Sprintf(`attachment; filename="%s"`, asciiName)
	}
	if nonASCII {
		disp += "; filename*=UTF-8''" + url.PathEscape(filename)
	}
	return disp
}

// AttachmentStore manages private on-disk storage under <DataDir>/attachments
// with mode 0700 directory and mode 0600 files addressed solely by random keys.
type AttachmentStore struct {
	Dir string
}

func NewAttachmentStore(dataDir string) AttachmentStore {
	if strings.TrimSpace(dataDir) == "" {
		return AttachmentStore{}
	}
	return AttachmentStore{Dir: filepath.Join(dataDir, "attachments")}
}

func (s AttachmentStore) ensureDir() error {
	if s.Dir == "" {
		return errors.New("attachment storage directory is not configured")
	}
	if err := os.MkdirAll(s.Dir, 0700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(s.Dir, 0700); err != nil {
			return err
		}
	}
	return nil
}

func (s AttachmentStore) resolvePath(storageKey string) (string, error) {
	if s.Dir == "" || !storageKeyPattern.MatchString(storageKey) {
		return "", ErrAttachmentNotFound
	}
	absDir, err := filepath.Abs(s.Dir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDir, storageKey)
	rel, err := filepath.Rel(absDir, target)
	if err != nil || rel != storageKey || !filepath.IsLocal(rel) {
		return "", ErrAttachmentNotFound
	}
	return target, nil
}

// Save writes raw bytes atomically to a random 64-char hex storage key inside
// the private 0700 attachments directory with mode 0600.
func (s AttachmentStore) Save(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxAttachmentBytes {
		return "", ErrInvalidAttachment
	}
	if err := s.ensureDir(); err != nil {
		return "", err
	}
	var rawKey [32]byte
	if _, err := rand.Read(rawKey[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(rawKey[:])
	target, err := s.resolvePath(key)
	if err != nil {
		return "", err
	}
	var tmpRand [8]byte
	if _, err := rand.Read(tmpRand[:]); err != nil {
		return "", err
	}
	tmpPath := filepath.Join(s.Dir, ".tmp-"+hex.EncodeToString(tmpRand[:]))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0600); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return "", err
	}
	cleanup = false
	return key, nil
}

// Read opens a regular file strictly inside the attachments directory by
// validated random storage_key and verifies its expected SHA-256 digest.
func (s AttachmentStore) Read(storageKey, expectedDigest string) ([]byte, error) {
	target, err := s.resolvePath(storageKey)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrAttachmentNotFound
		}
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxAttachmentBytes {
		return nil, ErrAttachmentNotFound
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, ErrAttachmentNotFound
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxAttachmentBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxAttachmentBytes {
		return nil, ErrAttachmentNotFound
	}
	if expectedDigest != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != expectedDigest {
			return nil, errors.New("attachment digest mismatch")
		}
	}
	return data, nil
}

// DeleteBestEffort cleans up an uncommitted blob if the DB insert fails.
func (s AttachmentStore) DeleteBestEffort(storageKey string) {
	if target, err := s.resolvePath(storageKey); err == nil {
		_ = os.Remove(target)
	}
}
