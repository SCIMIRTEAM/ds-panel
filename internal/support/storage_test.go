package support

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAttachmentValidationSniffingAndDangerousTypes(t *testing.T) {
	png := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d}
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}
	webp := []byte("RIFF\x20\x00\x00\x00WEBPVP8 ")
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	plain := []byte("诊断日志：实例启动超时，错误码 timeout_504。\n第二行日志。")

	good := []struct {
		name     string
		data     []byte
		wantMIME string
	}{
		{"screen.png", png, "image/png"},
		{"../../evil\\dir/photo.jpg", jpeg, "image/jpeg"},
		{"capture.webp", webp, "image/webp"},
		{"invoice.pdf", pdf, "application/pdf"},
		{"trace.log", plain, "text/plain"},
	}
	for _, tc := range good {
		clean, mime, digest, err := ValidateAndSniff(tc.name, tc.data)
		if err != nil {
			t.Fatalf("%s unexpectedly failed: %v", tc.name, err)
		}
		if mime != tc.wantMIME {
			t.Fatalf("%s mime = %q, want %q", tc.name, mime, tc.wantMIME)
		}
		if len(digest) != 64 {
			t.Fatalf("expected 64-char sha256 digest, got %q", digest)
		}
		if strings.Contains(clean, "/") || strings.Contains(clean, "\\") || strings.Contains(clean, "..") {
			t.Fatalf("unsanitized filename: %q", clean)
		}
	}

	bad := []struct {
		name string
		data []byte
	}{
		{"empty.txt", nil},
		{"oversized.txt", bytes.Repeat([]byte("a"), MaxAttachmentBytes+1)},
		{"xss.html", []byte("plain text")},
		{"icon.svg", []byte("plain text")},
		{"run.sh", []byte("plain text")},
		{"app.exe", []byte("plain text")},
		{"disguised_html.txt", []byte("<html><body><script>alert(1)</script></body></html>")},
		{"disguised_svg.txt", []byte(`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"></svg>`)},
		{"disguised_script.txt", []byte("hello <script>alert(1)</script>")},
		{"disguised_js_url.txt", []byte("click javascript:alert(1)")},
		{"disguised_xml.txt", []byte(`<?xml version="1.0"?><foo/>`)},
		{"disguised_exe.txt", []byte("MZ\x90\x00\x03\x00")},
		{"disguised_elf.txt", []byte("\x7fELF\x02\x01\x01\x00")},
		{"disguised_shebang.txt", []byte("#!/bin/sh\nrm -rf /\n")},
		{"disguised_zip.txt", []byte("PK\x03\x04\x14\x00")},
		{"nul_bytes.txt", []byte("abc\x00def")},
		{"bad_utf8.txt", []byte{0xff, 0xfe, 0xfd}},
	}
	for _, tc := range bad {
		if _, _, _, err := ValidateAndSniff(tc.name, tc.data); err == nil {
			t.Fatalf("expected %s to be rejected", tc.name)
		}
	}
}

func TestAttachmentPrivateStoragePermissionsAndPathTraversal(t *testing.T) {
	dir := t.TempDir()
	store := NewAttachmentStore(dir)

	content := []byte("diagnostic log line 1\n")
	_, _, digest, err := ValidateAndSniff("diag.txt", content)
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.Save(content)
	if err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if !storageKeyPattern.MatchString(key) {
		t.Fatalf("storage key not random 64-hex: %q", key)
	}

	if runtime.GOOS != "windows" {
		dirInfo, err := os.Stat(store.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if dirInfo.Mode().Perm() != 0700 {
			t.Fatalf("attachments dir perm = %o, want 0700", dirInfo.Mode().Perm())
		}
		fileInfo, err := os.Stat(filepath.Join(store.Dir, key))
		if err != nil {
			t.Fatal(err)
		}
		if fileInfo.Mode().Perm() != 0600 {
			t.Fatalf("attachment file perm = %o, want 0600", fileInfo.Mode().Perm())
		}
	}

	got, err := store.Read(key, digest)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("read failed: err=%v len=%d", err, len(got))
	}

	// Wrong digest rejected.
	if _, err := store.Read(key, strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected digest mismatch error")
	}

	// Path traversal keys strictly rejected.
	for _, badKey := range []string{"", "../state/runtime.enc", "a/b", "..", strings.Repeat("g", 64), key + "/../" + key} {
		if _, err := store.Read(badKey, ""); err == nil {
			t.Fatalf("expected traversal key %q to fail", badKey)
		}
	}

	// Symlink inside attachments dir must be rejected.
	if runtime.GOOS != "windows" {
		outside := filepath.Join(dir, "secret.txt")
		if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
			t.Fatal(err)
		}
		symKey := strings.Repeat("a", 64)
		if err := os.Symlink(outside, filepath.Join(store.Dir, symKey)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Read(symKey, ""); err == nil {
			t.Fatal("expected symlink read to be rejected")
		}
	}
}

func TestContentDispositionAttachment(t *testing.T) {
	h := ContentDispositionAttachment(`report "2026"; evil.txt`)
	if !strings.HasPrefix(h, "attachment;") {
		t.Fatalf("must force attachment disposition, got %q", h)
	}
	if strings.Contains(h, "inline") {
		t.Fatalf("must not contain inline: %q", h)
	}
	cn := ContentDispositionAttachment("故障截图.png")
	if !strings.HasPrefix(cn, "attachment;") || !strings.Contains(cn, "filename*=UTF-8''") {
		t.Fatalf("expected RFC 5987 UTF-8 filename*, got %q", cn)
	}
}
