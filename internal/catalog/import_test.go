package catalog

import (
	"testing"

	"ds-panel/internal/upstream"
)

func TestCatalogSnapshots(t *testing.T) {
	item := upstream.CatalogItem{RemoteSKU: "example", Name: "示例", Stock: -1, Available: true, Costs: map[string]string{"month": "9223372036854775807"}}
	if !validSnapshot([]upstream.CatalogItem{item}) || !validSnapshot([]upstream.CatalogItem{}) {
		t.Fatal("complete snapshot rejected")
	}
	if validSnapshot(nil) || validSnapshot([]upstream.CatalogItem{item, item}) {
		t.Fatal("missing or duplicate snapshot accepted")
	}
	for _, change := range []func(*upstream.CatalogItem){
		func(i *upstream.CatalogItem) { i.RemoteSKU = "" },
		func(i *upstream.CatalogItem) { i.Stock = -2 },
		func(i *upstream.CatalogItem) { i.CPU = -1 },
		func(i *upstream.CatalogItem) { i.Costs = map[string]string{"month": "9223372036854775808"} },
		func(i *upstream.CatalogItem) { i.Costs = map[string]string{"other": "1"} },
		func(i *upstream.CatalogItem) { i.Systems = []string{"x\x00"} },
	} {
		bad := item
		change(&bad)
		if validSnapshot([]upstream.CatalogItem{bad}) {
			t.Errorf("invalid item accepted: %+v", bad)
		}
	}
}
