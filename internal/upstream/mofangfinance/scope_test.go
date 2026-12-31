package mofangfinance

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestCloudScopeTransientDetails(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			fmt.Fprint(w, `{"status":200,"jwt":"ok"}`)
		case "/host/details":
			if calls.Add(1) == 1 {
				fmt.Fprint(w, `{"status":500,"msg":"temporary"}`)
				return
			}
			fmt.Fprint(w, `{"status":200,"data":{"host_data":{"id":9,"type":"dcimcloud"}}}`)
		case "/provision/custom/content":
			fmt.Fprint(w, `<button id="securityGroup_btn"></button><table><tbody><tr><td>(当前) group</td><td>one</td><td data-id="1"></td></tr></tbody></table>`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL})
	if _, err := c.AppliedSecurityGroup(context.Background(), "9"); err == nil || errors.Is(err, ErrNotSupported) {
		t.Fatal("transient error classified as per-host")
	}
	if id, err := c.AppliedSecurityGroup(context.Background(), "9"); err != nil || id != "1" || calls.Load() != 2 {
		t.Fatalf("second probe failed: %v", err)
	}
}
