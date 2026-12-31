package mofangfinance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModuleActionsReadsFlatDcimCloudButtons(t *testing.T) {
	acts, ok := moduleActions(map[string]any{"module_button": map[string]any{
		"on":         map[string]any{"name": "开机", "type": "default"},
		"off":        map[string]any{"name": "关机"},
		"reboot":     map[string]any{"name": "重启"},
		"hard_off":   map[string]any{"name": "断电"},
		"crack_pass": map[string]any{"name": "重置密码"},
		"reinstall":  map[string]any{"name": "重装系统"},
		"novnc":      map[string]any{"name": "VNC"},
		"rescue":     map[string]any{"name": "救援模式"},
	}})
	if !ok {
		t.Fatal("expected module_button to count as read")
	}
	set := map[string]bool{}
	for _, a := range acts {
		set[a] = true
	}
	for _, want := range []string{"on", "off", "reboot", "hard_off", "crack_pass", "reinstall", "vnc", "rescue"} {
		if !set[want] {
			t.Fatalf("missing %s in %v", want, acts)
		}
	}
	if set["default"] {
		t.Fatalf("type=default is not an operation: %v", acts)
	}
}

func TestEmptyModuleButtonIsNotADenial(t *testing.T) {
	acts, ok := moduleActions(map[string]any{"module_button": map[string]any{"control": []any{}}})
	if !ok || len(acts) != 0 {
		t.Fatalf("acts=%v ok=%v", acts, ok)
	}
	_, ok = moduleActions(map[string]any{"id": 1})
	if ok {
		t.Fatal("missing module_button must stay unread")
	}
	acts, ok = moduleActions(map[string]any{"module_button": map[string]any{"control": []any{"on", "off", "novnc"}}})
	if !ok || len(acts) != 3 {
		t.Fatalf("control list %v", acts)
	}
}

func TestDcimCloudOpsStayOnProvision(t *testing.T) {
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		fn, _ := m["func"].(string)
		hits = append(hits, r.Method+" "+r.URL.Path+" "+fn)
		if strings.HasPrefix(r.URL.Path, "/dcim") {
			t.Errorf("dcimcloud called %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/provision/default":
			if fn == "vnc" {
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"url": "https://vnc.example/x"}})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{}})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"control": "dcim"}})
	ctx := WithHostType(context.Background(), "dcimcloud")
	if err := c.Power(ctx, "999001762", PowerOn); err != nil {
		t.Fatal(err)
	}
	if err := c.Power(ctx, "999001762", PowerOff); err != nil {
		t.Fatal(err)
	}
	if err := c.Power(ctx, "999001762", PowerReboot); err != nil {
		t.Fatal(err)
	}
	if err := c.Power(ctx, "999001762", PowerHardOff); err != nil {
		t.Fatal(err)
	}
	if err := c.ResetPassword(ctx, "999001762", "Abcdefg1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Reinstall(ctx, "999001762", "4383710", "Abcdefg1"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.VNC(ctx, "999001762"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rescue(ctx, "999001762", true, "Tmp-pass-1"); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(hits, "\n")
	for _, want := range []string{"/provision/default on", "/provision/default off", "/provision/default reboot", "/provision/default hard_off", "/provision/default crack_pass", "/provision/default reinstall", "/provision/default vnc", "/provision/default rescue_system"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in\n%s", want, joined)
		}
	}
}

func TestDcimCloud406DoesNotSwitchChannel(t *testing.T) {
	var dcim bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/dcim") {
			dcim = true
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/provision/default":
			w.Write([]byte(`{"status":406,"msg":"不能执行该操作"}`))
		case "/host/details":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"host_data": map[string]any{"id": 9, "domainstatus": "Active"}}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s"})
	err := c.Power(WithHostType(context.Background(), "dcimcloud"), "9", PowerOn)
	if err == nil {
		t.Fatal("expected the 406 to surface")
	}
	if dcim {
		t.Fatal("dcimcloud 406 must not retry /dcim")
	}
}
