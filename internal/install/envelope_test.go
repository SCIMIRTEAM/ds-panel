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
		Settings: Settings{"测试", "http://127.0.0.1", "UTC", "CNY", "production"}, Connection: connection{Password: token()}}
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
