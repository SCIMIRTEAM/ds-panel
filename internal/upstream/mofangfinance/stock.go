package mofangfinance

import (
	"context"
	"strings"
	"sync"
)

// ProductStocks reads stock and cost for the given upstream product ids only.
// It uses the same 8-worker pool and single-flight login as a full catalog pull.
func (c *Client) ProductStocks(ctx context.Context, ids []string) ([]Offer, error) {
	out := make([]Offer, len(ids))
	var mu sync.Mutex
	runPool(len(ids), pullWorkers, func(i int) {
		off, err := c.oneOffer(ctx, ids[i])
		if err != nil {
			off = Offer{ID: ids[i], Error: err.Error()}
		}
		mu.Lock()
		out[i] = off
		mu.Unlock()
	})
	return out, nil
}

func (c *Client) oneOffer(ctx context.Context, id string) (Offer, error) {
	if c.legacy() {
		cfg, raw, err := c.legacyProductConfig(ctx, id)
		return offerFrom(id, cfg, raw, err)
	}
	cfg, err := c.productConfig(ctx, id)
	return offerFrom(id, cfg, nil, err)
}

func offerFrom(id string, cfg *zConfig, raw map[string]any, err error) (Offer, error) {
	if err != nil {
		if missingProduct(err) {
			return Offer{ID: id}, nil
		}
		return Offer{}, err
	}
	off := Offer{ID: id, Found: true, Stock: -1, Prices: map[string]int64{}}
	if cfg != nil {
		if cfg.Products.StockControl == 1 {
			off.Stock = cfg.Products.Qty
		}
		for _, cy := range cfg.Products.Cycle {
			key := canonCycle(cy.Billingcycle)
			if key == "" {
				continue
			}
			off.Prices[key] = int64(cy.ProductPrice + cy.SetupFee)
		}
	}
	if cfg != nil && (cfg.Products.Hidden == 1 || cfg.Products.Retired == 1) {
		off.Hidden = true
	}
	if cfg != nil {
		st := strings.ToLower(cfg.Products.Status)
		if st == "hidden" || st == "retired" {
			off.Hidden = true
		}
	}
	if raw != nil {
		if intOf(raw["hidden"]) == 1 || intOf(raw["retired"]) == 1 {
			off.Hidden = true
		}
		st := strings.ToLower(strOf(raw["status"]))
		if st == "hidden" || st == "retired" {
			off.Hidden = true
		}
	}
	return off, nil
}

func missingProduct(err error) bool {
	s := strings.ToLower(err.Error())
	for _, part := range []string{"不存在", "没有找到", "not found", "404", "invalid product", "产品已删除", "已下架"} {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}
