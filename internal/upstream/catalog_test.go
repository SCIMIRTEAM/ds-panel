package upstream

import "testing"

func TestDecodeCatalogAvailability(t *testing.T) {
	for _, raw := range []string{`{}`, `{"items":null}`, `{"items":[{"available":true}]}`, `{"items":[{"stock":0}]}`, `{"items":[{"stock":null,"available":false}]}`} {
		if _, err := DecodeCatalog([]byte(raw)); err == nil {
			t.Fatalf("accepted incomplete response %s", raw)
		}
	}
	items, err := DecodeCatalog([]byte(`{"items":[{"stock":0,"available":false},{"stock":-1,"available":true}]}`))
	if err != nil || len(items) != 2 || items[0].Stock != 0 || items[0].Available || items[1].Stock != -1 || !items[1].Available {
		t.Fatal("wrong stock or availability")
	}
}
