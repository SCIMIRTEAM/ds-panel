package mofang

import (
	"context"
	"strconv"
	"testing"

	"ds-panel/internal/upstream"
)

func TestLimitsAndPrices(t *testing.T) {
	for input, want := range map[string]string{"0.29": "29", "0.005": "1", "-1": "", "1e6": "", "92233720368547758.07": "9223372036854775807", "92233720368547758.08": ""} {
		if got := minor(input); got != want {
			t.Errorf("minor(%s) = %q", input, got)
		}
	}
	var products []Product
	for i := range Limit + 1 {
		products = append(products, Product{Fields: Object{"id": strconv.Itoa(i + 1), "name": "示例", "monthly": "1.01"}})
	}
	if _, err := Catalog(t.Context(), products, nil); err == nil {
		t.Fatal("accepted oversized catalog")
	}
	if items, err := Catalog(t.Context(), products[:Limit], nil); err != nil || len(items) != Limit {
		t.Fatal("rejected complete catalog")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Catalog(ctx, products[:1], nil); err == nil {
		t.Fatal("accepted cancelled snapshot")
	}
}

func TestStatus(t *testing.T) {
	for remote, want := range map[string]string{"Pending": upstream.StatusProvisioning, "Active": upstream.StatusActive, "Suspended": upstream.StatusSuspended, "Terminated": upstream.StatusTerminated, "Cancelled": upstream.StatusTerminated, "Fraud": upstream.StatusTerminated, "Failed": upstream.StatusTerminated, "Deleted": upstream.StatusTerminated, "Other": upstream.StatusUnknown} {
		snap, err := Snapshot("1", remote, 2200000000)
		if err != nil || snap.Status != want || snap.ExpiresAt.Unix() != 2200000000 {
			t.Error("status", remote)
		}
	}
}

func TestParseImageAndCatalogSystems(t *testing.T) {
	got := ParseImage("12|CentOS^CentOS-7.6.1810-x64")
	if got.ID != "12" || got.Group != "CentOS" || got.Name != "CentOS-7.6.1810-x64" {
		t.Fatalf("ParseImage encoded = %+v", got)
	}
	plain := ParseImage("Ubuntu 22.04 LTS")
	if plain.ID != "" || plain.Group != "" || plain.Name != "Ubuntu 22.04 LTS" {
		t.Fatalf("ParseImage plain = %+v", plain)
	}
	for _, malformed := range []string{"0|CentOS^Bad", "abc|CentOS^Bad", "12|CentOS^", "12|^Bad", "12|NoCaret"} {
		res := ParseImage(malformed)
		if res.ID != "" || res.Group != "" || res.Name != malformed {
			t.Fatalf("ParseImage(%q) = %+v", malformed, res)
		}
	}
	items, err := Catalog(t.Context(), []Product{{
		Fields: Object{
			"id": "10", "name": "云服务器", "monthly": "9.90",
			"config_groups": []any{map[string]any{
				"options": []any{map[string]any{
					"id": 99, "option_name": "操作系统",
					"sub": []any{
						map[string]any{"id": 501, "option_name": "12|CentOS^CentOS-7.6.1810-x64"},
						map[string]any{"id": 502, "option_name": "Ubuntu 22.04"},
					},
				}},
			}},
			"os_groups": []any{map[string]any{
				"name": "Debian",
				"sub":  []any{map[string]any{"id": 503, "name": "18|Debian^Debian-12"}},
			}},
		},
	}}, nil)
	if err != nil || len(items) != 1 {
		t.Fatalf("catalog: %v", err)
	}
	want := []string{"CentOS-7.6.1810-x64", "Ubuntu 22.04", "Debian-12"}
	if len(items[0].Systems) != len(want) {
		t.Fatalf("systems = %v, want %v", items[0].Systems, want)
	}
	for i := range want {
		if items[0].Systems[i] != want[i] {
			t.Fatalf("systems[%d] = %q, want %q", i, items[0].Systems[i], want[i])
		}
	}
}
