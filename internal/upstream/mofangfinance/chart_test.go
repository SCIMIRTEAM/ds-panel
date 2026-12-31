package mofangfinance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFrontendChartTypes(t *testing.T) {
	raw, err := os.ReadFile("testdata/sample_charts.json")
	if err != nil {
		t.Fatal(err)
	}
	var docs map[string]json.RawMessage
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatal(err)
	}
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Path == "/zjmf_api_login" {
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
			return
		}
		typ := r.URL.Query().Get("type")
		body, ok := docs[typ]
		if !ok {
			t.Errorf("unexpected chart type %s", typ)
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": typ})
			return
		}
		start, _ := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
		end, _ := strconv.ParseInt(r.URL.Query().Get("end"), 10, 64)
		if start < 1e12 || end < 1e12 || end <= start {
			t.Errorf("start/end must be milliseconds, got %d %d", start, end)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":200,"data":` + string(body) + `}`))
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	ctx := context.Background()
	start := time.Unix(1717243200, 0)
	end := start.Add(time.Hour)

	cpu, unit, err := c.MonitorChart(ctx, "9", "cpu", start, end)
	if err != nil || unit != "%" || len(cpu) != 2 || cpu[0].V["cpu"] != 12.5 || cpu[1].V["cpu"] != 20 {
		t.Fatalf("cpu %+v %s %v", cpu, unit, err)
	}
	wantT := time.Date(2024, 6, 1, 12, 0, 0, 0, time.Local).Unix()
	if cpu[0].T != wantT {
		t.Fatalf("cpu time %d want %d", cpu[0].T, wantT)
	}

	mem, unit, err := c.MonitorChart(ctx, "9", "memory", start, end)
	if err != nil || unit != "%" || len(mem) != 2 || mem[0].V["memory"] != 25 || mem[1].V["memory"] != 50 {
		t.Fatalf("memory %+v %s %v", mem, unit, err)
	}

	disk, unit, err := c.MonitorChart(ctx, "9", "disk", start, end)
	if err != nil || unit != "KB/s" || len(disk) != 2 || disk[0].V["read"] != 100 || disk[0].V["write"] != 40 || disk[0].T != 1717243200 {
		t.Fatalf("disk %+v %s %v", disk, unit, err)
	}

	net, unit, err := c.MonitorChart(ctx, "9", "net", start, end)
	if err != nil || unit != "Mbps" || len(net) != 2 || net[0].V["in"] != 1.5 || net[0].V["out"] != 0.5 || net[1].V["out"] != 0.25 {
		t.Fatalf("net %+v %s %v", net, unit, err)
	}
	joined := strings.Join(hits, "\n")
	for _, want := range []string{"type=cpu", "type=memory", "type=disk", "type=flow", "/provision/chart/9"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s in\n%s", want, joined)
		}
	}
}
