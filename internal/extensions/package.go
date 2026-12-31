package extensions

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	MaxPackageBytes  = 10 << 20 // 10 MiB compressed archive
	MaxUnpackedBytes = 20 << 20 // 20 MiB total uncompressed content
	MaxPackageFiles  = 128
)

var (
	wasmMagic = []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}

	ErrInvalidPackage    = errors.New("invalid plugin package")
	ErrSignatureRequired = errors.New("signed package required")
	ErrInvalidSignature  = errors.New("invalid package signature")
	ErrUntrustedKey      = errors.New("signing key is not trusted or revoked")
	ErrTestKeyForbidden  = errors.New("test trust keys are forbidden in production")
	ErrPublisherMismatch = errors.New("signing key publisher does not match manifest")
)

type SignatureEnvelope struct {
	ID            string `json:"id"`
	Version       string `json:"version"`
	PackageDigest string `json:"packageDigest"`
	Size          int    `json:"size"`
	KeyID         string `json:"keyId"`
	Publisher     string `json:"publisher"`
	Signature     string `json:"signature"`
	PublishedAt   string `json:"publishedAt,omitempty"`
	Revoked       bool   `json:"revoked"`
}

type TrustedKey struct {
	KeyID     string
	Publisher string
	PublicKey []byte
	Status    string
	IsTestKey bool
}

type VerifiedPackage struct {
	Manifest          Manifest
	Digest            string
	Size              int
	KeyID             string
	SignatureVerified bool
	EntryBytes        []byte
	SettingsSchemaRaw []byte
	SettingsSchema    map[string]any
}

// SigningPayload produces the canonical message signed by an Ed25519 publisher key.
func SigningPayload(env SignatureEnvelope) []byte {
	return []byte(fmt.Sprintf(
		"ds-panel-plugin-v1\n%s\n%s\n%s\n%s\n%s\n%d",
		env.ID, env.Version, env.Publisher, env.KeyID, strings.ToLower(env.PackageDigest), env.Size,
	))
}

func SignPackage(zipBytes []byte, manifest Manifest, keyID string, priv ed25519.PrivateKey) SignatureEnvelope {
	sum := sha256.Sum256(zipBytes)
	env := SignatureEnvelope{
		ID:            manifest.ID,
		Version:       manifest.Version,
		PackageDigest: hex.EncodeToString(sum[:]),
		Size:          len(zipBytes),
		KeyID:         keyID,
		Publisher:     manifest.Publisher,
	}
	sig := ed25519.Sign(priv, SigningPayload(env))
	env.Signature = base64.StdEncoding.EncodeToString(sig)
	return env
}

// InspectPackage validates zip safety, manifest.json, settings schema, Wasm
// entry header and external Ed25519 signature against trusted_keys without
// executing any code from the package.
func InspectPackage(
	zipBytes []byte,
	env *SignatureEnvelope,
	environment string,
	lookupKey func(keyID string) (TrustedKey, bool, error),
) (*VerifiedPackage, error) {
	if len(zipBytes) == 0 || len(zipBytes) > MaxPackageBytes {
		return nil, fmt.Errorf("%w: package size out of bounds", ErrInvalidPackage)
	}
	digestBytes := sha256.Sum256(zipBytes)
	digestHex := hex.EncodeToString(digestBytes[:])

	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, fmt.Errorf("%w: malformed zip archive", ErrInvalidPackage)
	}
	if len(zr.File) == 0 || len(zr.File) > MaxPackageFiles {
		return nil, fmt.Errorf("%w: file count out of bounds", ErrInvalidPackage)
	}

	files := make(map[string][]byte, len(zr.File))
	seenLower := map[string]struct{}{}
	var totalUnpacked int64

	for _, f := range zr.File {
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: symlink forbidden: %s", ErrInvalidPackage, f.Name)
		}
		if mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice) != 0 {
			return nil, fmt.Errorf("%w: special file forbidden: %s", ErrInvalidPackage, f.Name)
		}
		if f.FileInfo().IsDir() {
			trimmed := strings.TrimSuffix(f.Name, "/")
			if trimmed == "" {
				continue
			}
			if _, err := safeRelPath(trimmed); err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
			}
			continue
		}
		cleaned, err := safeRelPath(f.Name)
		if err != nil {
			return nil, fmt.Errorf("%w: unsafe entry %q: %v", ErrInvalidPackage, f.Name, err)
		}
		lower := strings.ToLower(cleaned)
		if _, dup := seenLower[lower]; dup {
			return nil, fmt.Errorf("%w: duplicate entry %q", ErrInvalidPackage, cleaned)
		}
		seenLower[lower] = struct{}{}

		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("%w: unreadable entry %q", ErrInvalidPackage, cleaned)
		}
		remaining := int64(MaxUnpackedBytes) - totalUnpacked
		limited := io.LimitReader(rc, remaining+1)
		content, readErr := io.ReadAll(limited)
		rc.Close()
		if readErr != nil {
			return nil, fmt.Errorf("%w: failed reading %q", ErrInvalidPackage, cleaned)
		}
		totalUnpacked += int64(len(content))
		if totalUnpacked > MaxUnpackedBytes {
			return nil, fmt.Errorf("%w: unpacked size exceeds %d bytes", ErrInvalidPackage, MaxUnpackedBytes)
		}
		files[cleaned] = content
	}

	manifestRaw, ok := files["manifest.json"]
	if !ok {
		return nil, fmt.Errorf("%w: missing manifest.json", ErrInvalidPackage)
	}
	manifest, err := ParseManifest(manifestRaw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
	}

	entryBytes, ok := files[manifest.Entry]
	if !ok || len(entryBytes) == 0 {
		return nil, fmt.Errorf("%w: missing entry %q", ErrInvalidPackage, manifest.Entry)
	}
	if manifest.Kind != "theme" && (len(entryBytes) < len(wasmMagic) || !bytes.Equal(entryBytes[:len(wasmMagic)], wasmMagic)) {
		return nil, fmt.Errorf("%w: entry %q is not a valid WebAssembly module", ErrInvalidPackage, manifest.Entry)
	}

	if manifest.Kind == "theme" {
		if len(files) != 2 {
			return nil, fmt.Errorf("%w: unexpected theme assets", ErrInvalidPackage)
		}
		themeDoc, err := ValidateTheme(entryBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
		}
		if len(manifest.Areas) > 0 && len(themeDoc.Areas) > 0 && !SameAreaSet(manifest.Areas, themeDoc.Areas) {
			return nil, fmt.Errorf("%w: manifest areas mismatch theme.json areas", ErrInvalidPackage)
		}
		if len(manifest.Areas) > 0 && themeDoc.Pages != nil {
			if (themeDoc.Pages.Home != nil && !slices.Contains(manifest.Areas, "home")) ||
				(themeDoc.Pages.Portal != nil && !slices.Contains(manifest.Areas, "portal")) ||
				(themeDoc.Pages.Admin != nil && !slices.Contains(manifest.Areas, "admin")) {
				return nil, fmt.Errorf("%w: theme pages outside declared manifest areas", ErrInvalidPackage)
			}
		}
	}
	var schemaRaw []byte
	var schemaMap map[string]any
	if manifest.Settings != nil {
		var exists bool
		schemaRaw, exists = files[manifest.Settings.Path]
		if !exists {
			return nil, fmt.Errorf("%w: missing settings schema %q", ErrInvalidPackage, manifest.Settings.Path)
		}
		schemaMap, err = ValidateSettingsSchema(schemaRaw)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
		}
	}

	// Verify external signature envelope against registered trust root.
	if env == nil || env.Signature == "" || env.KeyID == "" {
		return nil, ErrSignatureRequired
	}
	if env.Revoked {
		return nil, ErrUntrustedKey
	}
	if env.ID != manifest.ID || env.Version != manifest.Version || env.Size != len(zipBytes) ||
		!strings.EqualFold(env.PackageDigest, digestHex) {
		return nil, fmt.Errorf("%w: envelope metadata mismatch", ErrInvalidSignature)
	}
	if env.Publisher != "" && env.Publisher != manifest.Publisher {
		return nil, ErrPublisherMismatch
	}
	envCopy := *env
	envCopy.Publisher = manifest.Publisher
	key, found, err := lookupKey(env.KeyID)
	if err != nil {
		return nil, err
	}
	if !found || key.Status != "active" || len(key.PublicKey) != ed25519.PublicKeySize {
		return nil, ErrUntrustedKey
	}
	if key.Publisher != manifest.Publisher {
		return nil, ErrPublisherMismatch
	}
	if key.IsTestKey && environment != "demo" {
		return nil, ErrTestKeyForbidden
	}
	sigBytes, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return nil, ErrInvalidSignature
	}
	if !ed25519.Verify(ed25519.PublicKey(key.PublicKey), SigningPayload(envCopy), sigBytes) {
		return nil, ErrInvalidSignature
	}

	return &VerifiedPackage{
		Manifest:          manifest,
		Digest:            digestHex,
		Size:              len(zipBytes),
		KeyID:             key.KeyID,
		SignatureVerified: true,
		EntryBytes:        entryBytes,
		SettingsSchemaRaw: schemaRaw,
		SettingsSchema:    schemaMap,
	}, nil
}

// StorePackage stages and atomically publishes a verified plugin archive into
// the read-only plugins directory under dataDir.
func StorePackage(dataDir, pluginID, version string, zipBytes []byte) (string, error) {
	if dataDir == "" {
		return "", errors.New("missing data directory")
	}
	stagingDir := filepath.Join(dataDir, "staging")
	targetDir := filepath.Join(dataDir, "plugins", pluginID, version)
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return "", err
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(stagingDir, "pkg-*.tmp")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(zipBytes); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	_ = os.Chmod(tmpName, 0o400)
	finalPath := filepath.Join(targetDir, "package.zip")
	_ = os.Chmod(finalPath, 0o600)
	if err := os.Rename(tmpName, finalPath); err != nil {
		return "", err
	}
	_ = os.Chmod(finalPath, 0o400)
	rel := filepath.ToSlash(filepath.Join("plugins", pluginID, version, "package.zip"))
	return rel, nil
}

// ReadEntryFromDisk loads and digest-checks a stored plugin package before
// compiling its Wasm entry module.
func ReadEntryFromDisk(dataDir, relPath, expectedDigest, entryPath string) ([]byte, error) {
	cleaned, err := safeRelPath(relPath)
	if err != nil {
		return nil, err
	}
	full := filepath.Join(dataDir, filepath.FromSlash(cleaned))
	zipBytes, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(zipBytes)
	if hex.EncodeToString(sum[:]) != expectedDigest {
		return nil, fmt.Errorf("%w: package digest changed on disk", ErrInvalidPackage)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if f.Name == entryPath {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, MaxUnpackedBytes))
		}
	}
	return nil, fmt.Errorf("%w: entry %q missing from stored package", ErrInvalidPackage, entryPath)
}

func ParseSizeLabel(n int) string { return strconv.Itoa(n) }
