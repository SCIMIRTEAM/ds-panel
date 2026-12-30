package upgrade_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ds-panel/internal/buildinfo"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upgrade"
)

func TestVersionCompareAndUpgradeOrder(t *testing.T) {
	ordered := []string{
		"0.0.1", "0.1.0-alpha", "0.1.0-alpha.1", "0.1.0-alpha.beta", "0.1.0-beta", "0.1.0-beta.2", "0.1.0-beta.11",
		"0.1.0-rc.1", "0.1.0", "0.2.0-rc1", "0.2.0", "1.0.0", "v1.2.3",
	}
	for i := 0; i < len(ordered); i++ {
		for j := 0; j < len(ordered); j++ {
			got, err := upgrade.CompareVersions(ordered[i], ordered[j])
			if err != nil {
				t.Fatalf("compare %s %s: %v", ordered[i], ordered[j], err)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got != want {
				t.Fatalf("CompareVersions(%q, %q) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}
	if c, _ := upgrade.CompareVersions("1.2.3+build.1", "v1.2.3+build.2"); c != 0 {
		t.Fatalf("build metadata must be ignored, got %d", c)
	}
	for _, bad := range []string{"", "v", "dev", "1.2", "01.2.3", "1.2.3-01", "1.2.3+", "v1.2.3.4", "1.2.3\n", "2.3.4;rm -rf"} {
		if _, err := upgrade.ParseVersion(bad); err == nil {
			t.Fatalf("expected invalid version error for %q", bad)
		}
	}
	if _, err := upgrade.CompareVersions("v1.0.0", "not-a-version"); !errors.Is(err, upgrade.ErrInvalidVersion) {
		t.Fatalf("expected ErrInvalidVersion, got %v", err)
	}

	if isDG, err := upgrade.CheckUpgradeOrder("v0.1.0", "v0.2.0", false); err != nil || isDG {
		t.Fatalf("normal upgrade rejected: %v %v", isDG, err)
	}
	if _, err := upgrade.CheckUpgradeOrder("v0.2.0", "v0.2.0", false); !errors.Is(err, upgrade.ErrAlreadyInstalled) {
		t.Fatalf("same version should return ErrAlreadyInstalled, got %v", err)
	}
	if _, err := upgrade.CheckUpgradeOrder("v0.2.0", "v0.1.0-rc1", false); !errors.Is(err, upgrade.ErrDowngradeNotAllowed) {
		t.Fatalf("downgrade must be rejected by default, got %v", err)
	}
	if isDG, err := upgrade.CheckUpgradeOrder("v0.2.0", "v0.1.0-rc1", true); err != nil || !isDG {
		t.Fatalf("explicit allowDowngrade failed: isDG=%v err=%v", isDG, err)
	}
	if isDG, err := upgrade.CheckUpgradeOrder("dev", "0.1.0", false); err != nil || isDG {
		t.Fatalf("dev build upgrade to release failed: %v %v", isDG, err)
	}
}

func TestDefaultReleaseTrust(t *testing.T) {
	t.Setenv("DS_UPGRADE_PUBLIC_KEYS", "")
	cfg := upgrade.ConfigFromEnv(install.Store{Data: t.TempDir()}, "", nil)
	keys := upgrade.NewManager(cfg).TrustedPublicKeys()
	if len(keys) != 1 || base64.StdEncoding.EncodeToString(keys[0]) != buildinfo.ReleasePublicKey {
		t.Fatal("default update settings must trust only the built-in release key")
	}
}

func TestSignatureKeyParsingAndChecksums(t *testing.T) {
	// TEST-ONLY ephemeral Ed25519 keypair generated in memory, never persisted or trusted by release builds.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	parsedPub, err := upgrade.ParsePublicKey(pubB64)
	if err != nil || !bytes.Equal(parsedPub, pub) {
		t.Fatalf("ParsePublicKey failed: %v", err)
	}
	for _, raw := range []string{base64.StdEncoding.EncodeToString(priv.Seed()), base64.StdEncoding.EncodeToString(priv)} {
		parsedPriv, err := upgrade.ParsePrivateKey(raw)
		if err != nil {
			t.Fatalf("ParsePrivateKey failed: %v", err)
		}
		checksums := []byte(fmt.Sprintf("%s  ds-panel_0.2.0_linux_amd64.tar.gz\n", strings.Repeat("a", 64)))
		sig := ed25519.Sign(parsedPriv, checksums)
		if err := upgrade.VerifyChecksumsSignature(checksums, base64.StdEncoding.EncodeToString(sig), []ed25519.PublicKey{pub}); err != nil {
			t.Fatalf("valid signature rejected: %v", err)
		}
		// Tampered payload must fail.
		if err := upgrade.VerifyChecksumsSignature(append(checksums, '\n'), base64.StdEncoding.EncodeToString(sig), []ed25519.PublicKey{pub}); !errors.Is(err, upgrade.ErrSignatureInvalid) {
			t.Fatalf("tampered checksums must fail signature, got %v", err)
		}
	}
	if err := upgrade.VerifyChecksumsSignature([]byte("x"), "AAAA", nil); !errors.Is(err, upgrade.ErrNoTrustedPublicKey) {
		t.Fatalf("empty trusted key list must fail closed, got %v", err)
	}
	// A different TEST-ONLY key must not verify.
	_, otherPriv, _ := ed25519.GenerateKey(rand.Reader)
	mismatched := append(otherPriv.Seed(), pub...)
	if _, err := upgrade.ParsePrivateKey(base64.StdEncoding.EncodeToString(mismatched)); err == nil {
		t.Fatal("accepted a private key with an unrelated public key")
	}
	otherSig := base64.StdEncoding.EncodeToString(ed25519.Sign(otherPriv, []byte("data")))
	if err := upgrade.VerifyChecksumsSignature([]byte("data"), otherSig, []ed25519.PublicKey{pub}); !errors.Is(err, upgrade.ErrSignatureInvalid) {
		t.Fatalf("wrong signing key must fail, got %v", err)
	}
	if _, err := upgrade.ParsePublicKey("not-base64!!!"); !errors.Is(err, upgrade.ErrInvalidPublicKey) {
		t.Fatalf("expected ErrInvalidPublicKey, got %v", err)
	}

	// Checksums sha256sum format and file verification.
	dir := t.TempDir()
	archivePath := filepath.Join(dir, "ds-panel_0.2.0_linux_amd64.tar.gz")
	rawArchive := buildTestTarGz(t, "ds-panel", "#!/bin/sh\necho ds-panel v0.2.0\n")
	if err := os.WriteFile(archivePath, rawArchive, 0644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawArchive)
	sumHex := hex.EncodeToString(sum[:])
	checksums := []byte(fmt.Sprintf("%s  ds-panel_0.2.0_linux_amd64.tar.gz\n%s *LICENSE\n", sumHex, strings.Repeat("b", 64)))
	parsed, err := upgrade.ParseChecksums(checksums)
	if err != nil || parsed["ds-panel_0.2.0_linux_amd64.tar.gz"] != sumHex || parsed["LICENSE"] != strings.Repeat("b", 64) {
		t.Fatalf("ParseChecksums unexpected result: %v %v", parsed, err)
	}
	if err := upgrade.VerifyFileSHA256(archivePath, sumHex); err != nil {
		t.Fatalf("VerifyFileSHA256 failed: %v", err)
	}
	if err := upgrade.VerifyFileSHA256(archivePath, strings.Repeat("0", 64)); !errors.Is(err, upgrade.ErrChecksumMismatch) {
		t.Fatalf("wrong sha256 must return ErrChecksumMismatch, got %v", err)
	}

	// Extract binary from valid archive and reject unsafe members.
	outBin := filepath.Join(dir, "out", "ds-panel")
	if err := upgrade.ExtractBinary(archivePath, outBin, "linux"); err != nil {
		t.Fatalf("ExtractBinary failed: %v", err)
	}
	info, _ := os.Stat(outBin)
	if info == nil || info.Mode().Perm()&0100 == 0 {
		t.Fatalf("extracted binary must be executable: %+v", info)
	}
	// Symlink entry must be rejected.
	badTar := buildSymlinkTarGz(t)
	badPath := filepath.Join(dir, "bad.tar.gz")
	_ = os.WriteFile(badPath, badTar, 0644)
	if err := upgrade.ExtractBinary(badPath, outBin, "linux"); !errors.Is(err, upgrade.ErrInvalidArchive) {
		t.Fatalf("symlink in tarball must be rejected, got %v", err)
	}
	// Traversal member name must be rejected.
	travPath := filepath.Join(dir, "trav.tar.gz")
	_ = os.WriteFile(travPath, buildTraversalTarGz(t), 0644)
	if err := upgrade.ExtractBinary(travPath, outBin, "linux"); !errors.Is(err, upgrade.ErrInvalidArchive) {
		t.Fatalf("path traversal in tarball must be rejected, got %v", err)
	}
}

func TestMarkdownReleaseNotesSafeRendering(t *testing.T) {
	md := strings.Join([]string{
		"# 标题 H1",
		"###### 深层标题",
		"",
		"修复 **认证问题** 与 `token` 泄露，详见 [发布页](https://example.invalid/releases/1)。",
		"- [恶意链接](javascript:alert(1)) 与 [数据链接](data:text/html,<script>alert(1)</script>)",
		"- [相对路径](/foo/bar) 与 [正常链接](http://example.invalid/path)",
		"",
		"<script>window.__xss = 1</script>",
		"<img src=x onerror=\"window.__xss=2\">",
		"",
		"```sh",
		"echo '<script>not executed</script>'",
		"```",
	}, "\n")
	blocks := upgrade.ParseReleaseNotes(md)
	if len(blocks) == 0 {
		t.Fatal("expected parsed blocks")
	}
	sawHeading := false
	for _, b := range blocks {
		if b.Kind == "heading" {
			sawHeading = true
			if b.Level < 2 || b.Level > 4 {
				t.Fatalf("heading level out of safe range: %d", b.Level)
			}
		}
		for _, s := range b.Spans {
			if s.Kind == "link" {
				low := strings.ToLower(s.Href)
				if !strings.HasPrefix(low, "https://") && !strings.HasPrefix(low, "http://") {
					t.Fatalf("unsafe href produced: %q", s.Href)
				}
			}
			if strings.Contains(s.Text, "javascript:") {
				t.Fatalf("unsafe javascript label handling: %+v", s)
			}
		}
		for _, item := range b.Items {
			for _, s := range item {
				if s.Kind == "link" && (strings.Contains(s.Href, "javascript:") || strings.HasPrefix(s.Href, "data:") || strings.HasPrefix(s.Href, "/")) {
					t.Fatalf("unsafe list link href: %q", s.Href)
				}
			}
		}
	}
	if !sawHeading {
		t.Fatal("expected heading block")
	}
	// Raw HTML must remain literal text spans, never Href or code execution nodes.
	foundScriptText := false
	for _, b := range blocks {
		for _, s := range b.Spans {
			if strings.Contains(s.Text, "<script>") {
				foundScriptText = true
				if s.Kind != "text" {
					t.Fatalf("script tag must be plain text span: %+v", s)
				}
			}
		}
	}
	if !foundScriptText {
		t.Fatal("expected raw HTML to be preserved as inert text")
	}
	for _, bad := range []string{"javascript:alert(1)", "JaVaScRiPt:alert(1)", "data:text/html,hi", "vbscript:x", "https://user:pass@example.invalid", "https://example.invalid/a b", ""} {
		if _, ok := upgrade.SafeReleaseLink(bad); ok {
			t.Fatalf("SafeReleaseLink accepted unsafe URL %q", bad)
		}
	}
	if _, ok := upgrade.SafeReleaseLink("https://example.invalid/releases/tag/v1.0.0?a=1"); !ok {
		t.Fatal("expected valid https link to pass")
	}
}

func TestSourceURLAndDownloadSSRFPolicy(t *testing.T) {
	for _, tc := range []struct {
		url   string
		local bool
		ok    bool
	}{
		{"https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases", false, true},
		{"http://api.github.com/repos/x", false, false},
		{"https://127.0.0.1/releases", false, false},
		{"https://10.1.2.3/releases", false, false},
		{"https://169.254.169.254/latest", false, false},
		{"http://127.0.0.1:8080/releases", true, true},
		{"http://localhost:8080/releases", true, true},
		{"http://10.0.0.1/releases", true, false},
		{"https://192.168.1.10/releases", true, false},
		{"https://user:pass@example.invalid/releases", false, false},
		{"https://example.invalid/releases?per_page=100", false, false},
	} {
		_, _, err := upgrade.ValidateSourceURL(tc.url, tc.local)
		if (err == nil) != tc.ok {
			t.Fatalf("ValidateSourceURL(%q, %v) err=%v, want ok=%v", tc.url, tc.local, err, tc.ok)
		}
	}

	// Local mock source must only be reachable when Environment == demo and AllowLocal set.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("payload-bytes"))
	}))
	defer srv.Close()

	prodProxy := &platform.OutboundProxy{Environment: "production"}
	var buf bytes.Buffer
	if _, err := prodProxy.Download(t.Context(), platform.DownloadRequest{URL: srv.URL, AllowLocal: true}, &buf); err == nil {
		t.Fatal("production proxy must refuse loopback download even when AllowLocal requested")
	}
	demoProxy := &platform.OutboundProxy{Environment: "demo"}
	buf.Reset()
	res, err := demoProxy.Download(t.Context(), platform.DownloadRequest{URL: srv.URL, AllowLocal: true}, &buf)
	if err != nil || res.StatusCode != http.StatusOK || buf.String() != "payload-bytes" {
		t.Fatalf("demo loopback download failed: res=%+v err=%v", res, err)
	}

	// LookupIP-based SSRF blocking for non-local downloads.
	lookupBlocked := &platform.OutboundProxy{
		Environment: "production",
		LookupIP: func(_ context.Context, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	}
	buf.Reset()
	_, err = lookupBlocked.Download(t.Context(), platform.DownloadRequest{
		URL: "https://releases.example.invalid/pkg.tar.gz", AllowLocal: false,
	}, &buf)
	if !errors.Is(err, platform.ErrSSRFBlocked) {
		t.Fatalf("resolved loopback IP for non-local download must be blocked, got %v", err)
	}
}

func buildTestTarGz(t *testing.T, name, body string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct{ n, b string }{{name, body}, {"LICENSE", "Apache-2.0"}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.n, Mode: 0755, Size: int64(len(f.b)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.b)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildSymlinkTarGz(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "ds-panel", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0777})
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func buildTraversalTarGz(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	content := "x"
	_ = tw.WriteHeader(&tar.Header{Name: "../ds-panel", Typeflag: tar.TypeReg, Size: int64(len(content)), Mode: 0755})
	_, _ = tw.Write([]byte(content))
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}
