// Command restfixture runs a disposable local Generic REST contract server for
// Playwright E2E tests. It prints {"url":"...","token":"..."} on stdout and
// exits cleanly when stdin closes.
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"

	"ds-panel/internal/upstream/resttest"
)

func main() {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	token := hex.EncodeToString(b)
	srv := resttest.New("Authorization", "Bearer "+token)
	defer srv.Close()

	// Control endpoint on a separate loopback port so E2E can switch modes cleanly.
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Mode           string `json:"mode"`
			SupportsLookup *bool  `json:"supportsLookup"`
			SupportsResume *bool  `json:"supportsResume"`
			UnknownStatus  bool   `json:"unknownStatus"`
			CompleteAll    bool   `json:"completeAll"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if in.CompleteAll {
			srv.CompleteAllPending()
		}
		lookup := true
		if in.SupportsLookup != nil {
			lookup = *in.SupportsLookup
		}
		resume := true
		if in.SupportsResume != nil {
			resume = *in.SupportsResume
		}
		srv.SetBehavior(resttest.Behavior{
			Mode:           resttest.Mode(in.Mode),
			SupportsLookup: lookup,
			SupportsResume: resume,
			UnknownStatus:  in.UnknownStatus,
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"instances":%d}`, srv.InstanceCount())
	}))
	defer ctrl.Close()

	line, _ := json.Marshal(map[string]string{
		"url":        srv.URL(),
		"controlUrl": ctrl.URL,
		"token":      token,
	})
	fmt.Println(string(line))
	_, _ = io.ReadAll(os.Stdin)
}
