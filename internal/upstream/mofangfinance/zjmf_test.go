package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// fakeHost is the state one host keeps inside the fake member API below.
type fakeHost struct {
	power    string
	password string
	os       string
	logins   atomic.Int32
}

// newFakeMemberAPI serves the frontend member API routes a console uses every
// day: login, host details and the /provision/default control channel. It
// replaces the upstream mock server, which is not part of this repository.
func newFakeMemberAPI(t *testing.T, f *fakeHost) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			if r.Header.Get("Origin") == "" || r.Referer() == "" {
				t.Error("login must carry Origin and Referer")
			}
			f.logins.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/host/details":
			if r.URL.Query().Get("host_id") != "9" {
				t.Errorf("host_id %q", r.URL.Query().Get("host_id"))
			}
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{
				"host_data": map[string]any{
					"id": 9, "product_id": 11, "product_name": "入门云", "domain": "web-01", "type": "cloud",
					"domainstatus": "Active", "nextduedate": "2000000000", "billingcycle": "monthly", "amount": "29.00",
					"dedicatedip": "203.0.113.10", "assignedips": "203.0.113.11, 203.0.113.12",
					"username": "root", "password": f.password, "os": f.os, "port": 22, "ip_num": 2,
					"config_option": []any{
						map[string]any{"name": "CPU", "value": "2"},
						map[string]any{"name": "内存", "value": "2"},
						map[string]any{"name": "带宽", "value": "10"},
						map[string]any{"name": "数据盘", "value": "20"},
						map[string]any{"name": "系统盘", "value": "40"},
					},
					"module_button": map[string]any{"control": []any{"on", "off", "reboot", "hard_off", "vnc", "reinstall", "crack_pass"}},
				},
				"cloud_os": []any{map[string]any{"id": 1001, "name": "Ubuntu-22.04-x64", "group_name": "Ubuntu"}},
			}})
		case "/provision/default":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			if body["is_api"] != float64(1) || body["id"] != float64(9) {
				t.Errorf("control fields %v", body)
			}
			switch body["func"] {
			case "on", "reboot":
				f.power = "on"
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
			case "off", "hard_off":
				f.power = "off"
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
			case "status":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"status": f.power}})
			case "vnc":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"url": "wss://console.example/vnc/9"}})
			case "reinstall":
				f.password, _ = body["password"].(string)
				if osID, _ := body["os"].(string); osID == "1001" {
					f.os = "Ubuntu-22.04-x64"
				}
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
			case "crack_pass":
				f.password, _ = body["password"].(string)
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
			default:
				json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": "不支持的操作"})
			}
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMemberAPIHostOperations(t *testing.T) {
	f := &fakeHost{power: "on", password: "Abcdefg1", os: "Debian-12-x64"}
	srv := newFakeMemberAPI(t, f)
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "demo", Secret: "s3cret", Options: map[string]string{"api_style": "frontend"}})
	ctx := context.Background()

	h, err := c.Host(ctx, "9")
	if err != nil {
		t.Fatal(err)
	}
	if h.Status != "active" || h.Hostname != "web-01" || h.ProductID != "11" || h.IP != "203.0.113.10" {
		t.Fatalf("host %+v", h)
	}
	if len(h.IPs) != 2 || h.IPs[1] != "203.0.113.12" {
		t.Fatalf("assigned ips %+v", h.IPs)
	}
	if h.CPU != 2 || h.MemoryMB != 2048 || h.Bandwidth != 10 || h.DataDiskGB != 20 || h.DiskGB != 40 || h.IPCount != 2 {
		t.Fatalf("resources %+v", h)
	}
	if h.ExpiresAt == nil || h.ExpiresAt.Unix() != 2000000000 || h.Amount != 2900 {
		t.Fatalf("billing %+v", h)
	}
	if !h.ActionsSet || len(h.Actions) == 0 {
		t.Fatalf("module buttons %+v", h.Actions)
	}

	if err := c.Power(ctx, "9", PowerOff); err != nil {
		t.Fatal(err)
	}
	if st, err := c.Status(ctx, "9"); err != nil || st != PowerOff {
		t.Fatalf("status after off %q %v", st, err)
	}
	if err := c.Power(ctx, "9", PowerOn); err != nil {
		t.Fatal(err)
	}
	if st, err := c.Status(ctx, "9"); err != nil || st != PowerOn {
		t.Fatalf("status after on %q %v", st, err)
	}

	info, err := c.VNC(ctx, "9")
	if err != nil || info.WebsocketURL != "wss://console.example/vnc/9" || info.PageURL != "" {
		t.Fatalf("vnc %+v %v", info, err)
	}

	oses, err := c.OSList(ctx, "9")
	if err != nil || len(oses) != 1 || oses[0].ID != "1001" || oses[0].Family != "Ubuntu" {
		t.Fatalf("os list %+v %v", oses, err)
	}

	if err := c.Reinstall(ctx, "9", "1001", "Zyxwvu987"); err != nil {
		t.Fatal(err)
	}
	if h, err = c.Host(ctx, "9"); err != nil || h.Password != "Zyxwvu987" || h.OS != "Ubuntu-22.04-x64" {
		t.Fatalf("after reinstall %+v %v", h, err)
	}
	if err := c.ResetPassword(ctx, "9", "Abcdefg1"); err != nil {
		t.Fatal(err)
	}
	if h, err = c.Host(ctx, "9"); err != nil || h.Password != "Abcdefg1" {
		t.Fatalf("after reset %+v %v", h, err)
	}
	if f.logins.Load() != 1 {
		t.Errorf("one login must serve the whole session, got %d", f.logins.Load())
	}
}
