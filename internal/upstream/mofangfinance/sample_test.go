package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func loadSample(t *testing.T) (*zConfig, Product) {
	t.Helper()
	raw, err := os.ReadFile("testdata/sample_product_config.json")
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromProduct(absorbGroups(top, findProductMap(top)))
	if err != nil {
		t.Fatal(err)
	}
	p := Product{ID: "88", Prices: map[string]int64{}}
	applyConfig(&p, cfg)
	return cfg, p
}

func TestSampleConfigGroups(t *testing.T) {
	cfg, p := loadSample(t)
	if len(cfg.Products.Configoptions) != 7 {
		t.Fatalf("options %d", len(cfg.Products.Configoptions))
	}
	if len(p.OSList) != 2 || p.OSList[0].ID != "1001" || p.OSList[0].Name != "Ubuntu-22.04-x64" {
		t.Fatalf("os %#v", p.OSList)
	}
	if p.CPU != 2 || p.MemoryMB != 2048 || p.BandwidthMbps != 5 || p.IPCount != 1 {
		t.Fatalf("specs cpu=%d mem=%d bw=%d ip=%d", p.CPU, p.MemoryMB, p.BandwidthMbps, p.IPCount)
	}
	if p.Fixed["103"] != "3001" || p.Fixed["104"] != "4001" || p.Fixed["105"] != "5001" || p.Fixed["107"] != "7001" {
		t.Fatalf("fixed %#v", p.Fixed)
	}
	if _, ok := p.Fixed["101"]; ok {
		t.Fatal("os was stored as fixed")
	}
	if _, ok := p.Fixed["102"]; ok {
		t.Fatal("multi area was stored as fixed")
	}
	var area *ConfigOption
	for i := range p.Options {
		if p.Options[i].Kind == "location" {
			area = &p.Options[i]
		}
		if p.Options[i].Kind == "os" && p.Options[i].Name != "操作系统" {
			t.Fatalf("os label %s", p.Options[i].Name)
		}
	}
	if area == nil || len(area.Choices) != 2 {
		t.Fatalf("area %#v", area)
	}
	co := buildConfigOption(cfg, OrderRequest{OSID: "1002", AreaID: "2002"})
	if co["101"] != "1002" || co["102"] != "2002" || co["103"] != "3001" || co["107"] != "7001" {
		t.Fatalf("configoption %#v", co)
	}
}

func TestSampleAddToShopSendsSubIDs(t *testing.T) {
	raw, err := os.ReadFile("testdata/sample_product_config.json")
	if err != nil {
		t.Fatal(err)
	}
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		body, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/cart/get_product_config":
			w.Write(raw)
		case "/cart/add_to_shop":
			json.Unmarshal(body, &posted)
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": "stop"})
		default:
			json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": r.URL.Path})
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	_, err = c.CreateOrder(context.Background(), OrderRequest{ProductID: "88", Cycle: "monthly", Hostname: "web", OSID: "1002", AreaID: "2001"})
	if err == nil {
		t.Fatal("expected settle to stop the order")
	}
	co, _ := posted["configoption"].(map[string]any)
	if co["101"] != "1002" || co["102"] != "2001" || co["103"] != "3001" || co["104"] != "4001" {
		t.Fatalf("posted %#v", posted["configoption"])
	}
}

func TestPending406IsNotHostGone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/provision/default":
			w.Write([]byte(`{"status":406,"msg":"不能执行该操作"}`))
		case "/host/details":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{"host_data": map[string]any{"id": 9, "domainstatus": "Pending"}}})
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s"})
	err := c.Power(context.Background(), "9", PowerOn)
	if err == nil || errors.Is(err, ErrHostGone) || err.Error() != "主机尚未开通，暂不能操作" {
		t.Fatalf("got %v", err)
	}
}

func TestFrontendSyncSkipsV1Module(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/zjmf_api_login":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case "/host/details":
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "data": map[string]any{
				"host_data": map[string]any{"id": 9, "domainstatus": "Active", "dedicatedip": "203.0.113.8", "module_button": map[string]any{"control": []any{"on", "off"}}},
			}})
		default:
			if r.URL.Path == "/v1/hosts/9/module" {
				t.Errorf("frontend style called %s", r.URL.Path)
			}
			w.Write([]byte(`<html>404</html>`))
		}
	}))
	defer srv.Close()
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	_, err := c.SecurityGroups(context.Background(), "9")
	if err == nil {
		t.Fatal("expected no security groups")
	}
	for _, p := range paths {
		if p == "/v1/hosts/9/module" {
			t.Fatalf("paths %v", paths)
		}
	}
}

func TestRawConfigGroupChoiceNames(t *testing.T) {
	name, fam := splitChoiceName("12|CentOS^CentOS-7.6.1810-x64")
	if name != "CentOS-7.6.1810-x64" || fam != "CentOS" {
		t.Fatalf("os name %q family %q", name, fam)
	}
	name, fam = splitChoiceName("5|香港")
	if name != "香港" || fam != "" {
		t.Fatalf("area name %q family %q", name, fam)
	}
	if name, fam := splitChoiceName("Ubuntu-22.04-x64"); name != "Ubuntu-22.04-x64" || fam != "" {
		t.Fatalf("plain name %q family %q", name, fam)
	}

	raw := []byte(`{
	  "status": 200,
	  "data": {
	    "products": {"id": 9, "name": "raw", "cycle": [{"billingcycle": "monthly", "product_price": "12.90", "setup_fee": "0"}]},
	    "config_groups": [{
	      "id": 1, "name": "配置",
	      "options": [
	        {"id": 101, "option_name": "os|操作系统", "option_type": 5, "sub": [
	          {"id": 9012, "option_name": "12|CentOS^CentOS-7.6.1810-x64"},
	          {"id": 9013, "option_name": "Debian-12-x64"}
	        ]},
	        {"id": 102, "option_name": "area|区域", "option_type": 12, "sub": [
	          {"id": 5, "option_name": "5|香港"}
	        ]}
	      ]
	    }]
	  }
	}`)
	var top map[string]any
	if err := json.Unmarshal(raw, &top); err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromProduct(absorbGroups(top, findProductMap(top)))
	if err != nil {
		t.Fatal(err)
	}
	p := Product{ID: "9", Prices: map[string]int64{}}
	applyConfig(&p, cfg)
	if len(p.OSList) != 2 {
		t.Fatalf("os %#v", p.OSList)
	}
	os := p.OSList[0]
	if os.ID != "9012" || os.Name != "CentOS-7.6.1810-x64" || os.Family != "CentOS" {
		t.Fatalf("os %#v", os)
	}
	if p.OSList[1].Name != "Debian-12-x64" || p.OSList[1].ID != "9013" {
		t.Fatalf("second %#v", p.OSList[1])
	}
	var area *ConfigOption
	for i := range p.Options {
		if p.Options[i].Kind == "location" {
			area = &p.Options[i]
		}
		if p.Options[i].Kind == "os" && p.Options[i].Name != "操作系统" {
			t.Fatalf("os label %s", p.Options[i].Name)
		}
	}
	if area == nil || len(area.Choices) != 1 || area.Choices[0].ID != "5" || area.Choices[0].Name != "香港" {
		t.Fatalf("area %#v", area)
	}
}
