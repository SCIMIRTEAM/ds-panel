package mofangfinance

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"ds-panel/internal/upstream"
)

func TestFinanceDisplayContractInterfaces(t *testing.T) {
	a := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/host/header", "/host/details":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"data": map[string]any{
					"host_data": map[string]any{
						"id": 42, "domain": "hk-node-1", "productname": "香港 2H2G",
						"domainstatus": "Active", "dedicatedip": "203.0.113.10",
						"username": "root", "password": "secret-pw", "port": 22,
						"os": "Ubuntu 22.04", "nextduedate": 2000000000,
						"cpu": 2, "memory": 2048, "disk": 40, "bw": 50,
					},
					"cloud_os": []any{
						map[string]any{"id": 11, "group_name": "Ubuntu", "name": "Ubuntu 22.04 LTS"},
						map[string]any{"id": 12, "group_name": "Debian", "name": "Debian 12"},
					},
				},
			})
		case "/provision/default":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			switch body["func"] {
			case "status":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"status": "on", "des": "运行中"}})
			case "vnc":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"url": "https://console.example.invalid/vnc?t=1", "vnc_pass": "vp123"}})
			case "crack_pass":
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
			default:
				json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{}})
			}
		case "/provision/chart/42":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"data": map[string]any{
					"unit": "%",
					"list": []any{
						map[string]any{"time": 1700000000, "value": 12.5},
						map[string]any{"time": 1700000300, "value": 25.0},
					},
				},
			})
		case "/host/log", "/host/logs", "/v1/hosts/42/logs":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"data": map[string]any{
					"list": []any{
						map[string]any{"id": 1, "description": "开机成功", "user": "owner", "create_time": 1700000000},
					},
				},
			})
		default:
			t.Logf("unexpected finance route: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	ref := upstream.InstanceRef{AccountID: "acct", RemoteID: "42"}

	caps, err := a.Capabilities(ctx, upstream.AccountRef{AccountID: "acct"})
	if err != nil || !caps.HostDetail || !caps.PowerStatus || !caps.OSList || !caps.ResetPassword || !caps.VNC || !caps.Monitor {
		t.Fatalf("capabilities missing optional flags: %+v err=%v", caps, err)
	}
	detail, err := a.HostDetail(ctx, ref)
	if err != nil || detail.RemoteID != "42" || detail.IP != "203.0.113.10" || detail.Status != upstream.StatusActive || detail.ObservedAt.IsZero() {
		t.Fatalf("HostDetail: %+v err=%v", detail, err)
	}
	pw, err := a.PowerStatus(ctx, ref)
	if err != nil || pw.Status != upstream.PowerOn || pw.Label == "" {
		t.Fatalf("PowerStatus: %+v err=%v", pw, err)
	}
	oses, err := a.OSList(ctx, ref)
	if err != nil || len(oses) != 2 || oses[0].ID != "11" {
		t.Fatalf("OSList: %+v err=%v", oses, err)
	}
	vnc, err := a.VNC(ctx, ref)
	if err != nil || vnc.PageURL == "" {
		t.Fatalf("VNC: %+v err=%v", vnc, err)
	}
	res, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: "Abcdefg1"})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("ResetPassword: %+v err=%v", res, err)
	}
	pts, unit, err := a.MonitorChart(ctx, ref, "cpu", time.Unix(1699999000, 0), time.Unix(1700001000, 0))
	if err != nil || len(pts) == 0 || unit == "" {
		t.Fatalf("MonitorChart: pts=%d unit=%q err=%v", len(pts), unit, err)
	}
	logs, err := a.Logs(ctx, ref)
	if err != nil || len(logs) != 1 || logs[0].Detail != "开机成功" {
		t.Fatalf("Logs: %+v err=%v", logs, err)
	}
}
