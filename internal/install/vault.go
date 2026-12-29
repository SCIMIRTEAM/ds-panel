package install

import (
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
