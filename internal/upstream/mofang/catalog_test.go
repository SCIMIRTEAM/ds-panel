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
