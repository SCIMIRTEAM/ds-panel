package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"unicode/utf8"

	sdkv1 "ds-panel/sdk/v1"
)

type CatalogItem = sdkv1.CatalogItem

// CatalogLister is optional. An empty slice explicitly means an empty catalog.
// A nil result or malformed snapshot must never be treated as an empty catalog.
type CatalogLister interface {
	ListCatalog(context.Context, AccountRef) ([]CatalogItem, error)
}

func DecodeCatalog(raw []byte) ([]CatalogItem, error) {
	// Distinguish explicit zero stock and hidden items from missing fields.
	var result struct {
		Items []struct {
			CatalogItem
			Stock     *int  `json:"stock"`
			Available *bool `json:"available"`
		} `json:"items"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &result) != nil || result.Items == nil {
		return nil, errors.New("invalid catalog response")
	}
	items := make([]CatalogItem, len(result.Items))
	for i, row := range result.Items {
		if row.Stock == nil || row.Available == nil {
			return nil, errors.New("missing catalog availability")
		}
		items[i] = row.CatalogItem
		items[i].Stock = *row.Stock
		items[i].Available = *row.Available
	}
	return items, nil
}
