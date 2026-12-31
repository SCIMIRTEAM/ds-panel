package mofangv10

import (
	"encoding/json"
	"net/http"
	"testing"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func TestV10DisplayContractInterfaces(t *testing.T) {
	a := newTestAdapter(t, mofang.Config{}, mofang.Credentials{APISecret: "tok"}, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/auth":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"jwt": "tok"}})
		case "/console/v1/host/77":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"data": map[string]any{
					"host": map[string]any{
						"id": 77, "product_id": 5, "name": "v10-hk-1", "status": "Active",
						"due_time": 2000000000, "module": ModuleFinance,
						"addition": map[string]any{"username": "root", "port": 22, "image_name": "Debian 12"},
					},
				},
			})
		case "/console/v1/host/77/ip":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"data":   map[string]any{"dedicate_ip": "198.51.100.20", "assign_ip": "", "ip_num": 1},
			})
		case "/console/v1/remf_finance_common/77/status":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"status": "on", "desc": "运行中"}})
		case "/console/v1/remf_finance_common/77/vnc":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"url": "https://v10.example.invalid/vnc/77"}})
		case "/console/v1/remf_finance_common/77/crack_pass":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		case "/console/v1/product/5/remf_finance_common/order_page":
			json.NewEncoder(w).Encode(map[string]any{
				"status": 200,
				"option": []any{
					map[string]any{
						"option_type": 5,
						"sub": map[string]any{
							"Debian": map[string]any{
								"child": []any{
									map[string]any{"id": 91, "version": "Debian 12", "pricing": "0.00"},
								},
							},
						},
					},
				},
			})
		default:
			t.Logf("unexpected V10 route: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	ctx := t.Context()
	ref := upstream.InstanceRef{AccountID: "acct", RemoteID: "77"}

	caps, err := a.Capabilities(ctx, upstream.AccountRef{AccountID: "acct"})
	if err != nil || !caps.HostDetail || !caps.PowerStatus || !caps.OSList || !caps.ResetPassword || !caps.VNC {
		t.Fatalf("capabilities missing optional flags: %+v err=%v", caps, err)
	}
	detail, err := a.HostDetail(ctx, ref)
	if err != nil || detail.RemoteID != "77" || detail.IP != "198.51.100.20" || detail.Status != upstream.StatusActive || !detail.ActionsSet {
		t.Fatalf("HostDetail: %+v err=%v", detail, err)
	}
	pw, err := a.PowerStatus(ctx, ref)
	if err != nil || pw.Status != upstream.PowerOn {
		t.Fatalf("PowerStatus: %+v err=%v", pw, err)
	}
	oses, err := a.OSList(ctx, ref)
	if err != nil || len(oses) != 1 || oses[0].ID != "91" || oses[0].Family != "Debian" || oses[0].Name != "Debian 12" {
		t.Fatalf("OSList: %+v err=%v", oses, err)
	}
	vnc, err := a.VNC(ctx, ref)
	if err != nil || vnc.PageURL != "https://v10.example.invalid/vnc/77" {
		t.Fatalf("VNC: %+v err=%v", vnc, err)
	}
	res, err := a.ResetPassword(ctx, upstream.ResetPasswordRequest{Instance: ref, Password: "NewPass123!"})
	if err != nil || res.Outcome != upstream.OutcomeSucceeded {
		t.Fatalf("ResetPassword: %+v err=%v", res, err)
	}
}
