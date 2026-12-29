package install

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
)

// Vault provides record encryption without exposing the site's root key.
type Vault struct {
	store Store
	site  string
}

type sealedRecord struct {
	Version             int
	WrappedKey, Payload []byte
}

func (v Vault) SealSeed(user string, seed []byte) ([]byte, error) {
	root, err := readPrivate(v.store.KeyFile)
	if err != nil {
		return nil, ErrMaintenance
	}
	defer clear(root)
	wrapping, err := aead(root)
	if err != nil {
		return nil, err
	}
	dek := make([]byte, 32)
	rand.Read(dek)
	defer clear(dek)
	data, err := aead(dek)
	if err != nil {
		return nil, err
	}
	binding := envelope{Version: 1, SiteID: v.site, InstallID: user}
	return json.Marshal(sealedRecord{1, wrapping.Seal(nil, nil, dek, binding.aad("totp-dek")),
		data.Seal(nil, nil, seed, binding.aad("totp-seed"))})
}
func (v Vault) OpenSeed(user string, b []byte) ([]byte, error) {
	var r sealedRecord
	if json.Unmarshal(b, &r) != nil || r.Version != 1 {
		return nil, ErrMaintenance
	}
	root, err := readPrivate(v.store.KeyFile)
	if err != nil {
		return nil, ErrMaintenance
	}
	defer clear(root)
	wrapping, err := aead(root)
	if err != nil {
		return nil, err
	}
	binding := envelope{Version: r.Version, SiteID: v.site, InstallID: user}
	dek, err := wrapping.Open(nil, nil, r.WrappedKey, binding.aad("totp-dek"))
	if err != nil {
		return nil, ErrMaintenance
	}
	defer clear(dek)
	data, err := aead(dek)
	if err != nil {
		return nil, err
	}
	return data.Open(nil, nil, r.Payload, binding.aad("totp-seed"))
}

// SealSecret encrypts recoverable plugin/channel secrets under a fresh DEK
// wrapped by the site root key, with AAD bound to site and secret scope.
func (v Vault) SealSecret(scope string, plaintext []byte) (nonce []byte, ciphertext []byte, err error) {
	root, err := readPrivate(v.store.KeyFile)
	if err != nil {
		return nil, nil, ErrMaintenance
	}
	defer clear(root)
	wrapping, err := aead(root)
	if err != nil {
		return nil, nil, err
	}
	dek := make([]byte, 32)
	if _, err = rand.Read(dek); err != nil {
		return nil, nil, err
	}
	defer clear(dek)
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	binding := envelope{Version: 1, SiteID: v.site, InstallID: scope}
	wrappedDEK := wrapping.Seal(nil, nil, dek, binding.aad("secret-dek"))
	payload := gcm.Seal(nil, nonce, plaintext, binding.aad("secret-payload"))
	ciphertext, err = json.Marshal(sealedRecord{Version: 1, WrappedKey: wrappedDEK, Payload: payload})
	return nonce, ciphertext, err
}

func (v Vault) OpenSecret(scope string, nonce, ciphertext []byte) ([]byte, error) {
	var r sealedRecord
	if json.Unmarshal(ciphertext, &r) != nil || r.Version != 1 {
		return nil, ErrMaintenance
	}
	root, err := readPrivate(v.store.KeyFile)
	if err != nil {
		return nil, ErrMaintenance
	}
	defer clear(root)
	wrapping, err := aead(root)
	if err != nil {
		return nil, err
	}
	binding := envelope{Version: r.Version, SiteID: v.site, InstallID: scope}
	dek, err := wrapping.Open(nil, nil, r.WrappedKey, binding.aad("secret-dek"))
	if err != nil {
		return nil, ErrMaintenance
	}
	defer clear(dek)
	block, err := aes.NewCipher(dek)
	if err != nil {
		return nil, ErrMaintenance
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrMaintenance
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, ErrMaintenance
	}
	return gcm.Open(nil, nonce, r.Payload, binding.aad("secret-payload"))
}
