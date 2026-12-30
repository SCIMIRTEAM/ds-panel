package install

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"testing"
)

func TestEnvelope(t *testing.T) {
	root := make([]byte, 32)
	rand.Read(root)
	c := runtimeConfig{Marker: Marker{SiteID: newUUID(), InstallID: newUUID(), DBIdentity: digest([]byte(rand.Text()))}, ClaimID: newUUID(),
		Settings: Settings{Name: "测试", Origin: "http://127.0.0.1", Timezone: "UTC", Currency: "CNY", Mode: "production"}, Connection: connection{Password: token()}}
	b, err := seal(root, c)
	if err != nil || bytes.Contains(b, []byte(c.Connection.Password)) {
		t.Fatal("plaintext in envelope")
	}
	if v, err := unseal(root, b); err != nil || v != c {
		t.Fatal("cannot unseal")
	}
	for _, change := range []func(*envelope){
		func(e *envelope) { e.SiteID = newUUID() }, func(e *envelope) { e.InstallID = newUUID() }, func(e *envelope) { e.Version++ },
		func(e *envelope) { e.Payload[1] ^= 1 }, func(e *envelope) { e.WrappedKey[1] ^= 1 },
	} {
		var e envelope
		if err := json.Unmarshal(b, &e); err != nil {
			t.Fatal(err)
		}
		change(&e)
		bad, _ := json.Marshal(e)
		if _, err := unseal(root, bad); err == nil {
			t.Fatal("tampered envelope accepted")
		}
	}
	rand.Read(root)
	if _, err := unseal(root, b); err == nil {
		t.Fatal("accepted different root")
	}
}

func TestSeedEnvelope(t *testing.T) {
	s := testStore(t)
	key := make([]byte, 32)
	rand.Read(key)
	s.KeyFile = s.Data
	if writeNew(s.KeyFile, key) != nil {
		t.Fatal("private key creation")
	}
	v := Vault{s, newUUID()}
	id, seed := newUUID(), []byte(rand.Text())
	b, err := v.SealSeed(id, seed)
	if err != nil || bytes.Contains(b, seed) {
		t.Fatal("seed not protected")
	}
	if got, err := v.OpenSeed(id, b); err != nil || !bytes.Equal(seed, got) {
		t.Fatal("cannot read record")
	}
	if _, err := v.OpenSeed(newUUID(), b); err == nil {
		t.Fatal("record substitution")
	}
	v.site = newUUID()
	if _, err := v.OpenSeed(id, b); err == nil {
		t.Fatal("site substitution")
	}
}
