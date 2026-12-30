package catalog

import (
	"context"
	"encoding/json"
)

type Listing struct {
	Products []*Product `json:"products"`
	Accounts []Account  `json:"accounts,omitempty"`
}

// Read each collection in one query, without joining the two revision
// histories into a cartesian product. Public responses omit upstream data.
func (s Store) List(ctx context.Context, admin bool) (Listing, error) {
	list := Listing{Products: []*Product{}}
	byID := map[string]*Product{}
	rows, err := s.Tx.QueryContext(ctx, "SELECT "+fields+" FROM products WHERE $1 OR status='published' ORDER BY created_at DESC,id", admin)
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := readProduct(rows)
		if err != nil {
			return list, err
		}
		list.Products = append(list.Products, &p)
		byID[p.ID] = &p
	}
	if err = rows.Err(); err != nil {
		return list, err
	}
	if err = s.prices(ctx, admin, byID); err != nil {
		return list, err
	}
	if !admin {
		for _, p := range list.Products {
			if i := p.Source; i != nil {
				p.Specs = &PublicSpecs{CPU: i.CPU, MemoryMB: i.MemoryMB, DiskGB: i.DiskGB, BandwidthMbps: i.BandwidthMbps, IPCount: i.IPCount, Region: i.Region}
				p.Source = nil
				p.CostChanged = false
			}
		}
		return list, err
	}
	if err = s.mappings(ctx, byID); err != nil {
		return list, err
	}
	rows, err = s.Tx.QueryContext(ctx, "SELECT id,name,plugin_id,status,sync_minutes,version FROM upstream_accounts ORDER BY name")
	if err != nil {
		return list, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Account
		if err = rows.Scan(&a.ID, &a.Name, &a.PluginID, &a.Status, &a.SyncMinutes, &a.Version); err != nil {
			return list, err
		}
		list.Accounts = append(list.Accounts, a)
	}
	return list, rows.Err()
}
func (s Store) prices(ctx context.Context, admin bool, products map[string]*Product) error {
	query := "SELECT "
	if !admin {
		query += "DISTINCT ON(product_id,cycle) "
	}
	query += `product_id,cycle,amount_minor,renew_minor,currency,revision,valid_from FROM product_prices
 WHERE currency=$1 AND ($2 OR valid_from<=statement_timestamp()) ORDER BY product_id,cycle,revision DESC`
	rows, err := s.Tx.QueryContext(ctx, query, s.Currency, admin)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var p Price
		if err = rows.Scan(&id, &p.Cycle, &p.Amount, &p.Renew, &p.Currency, &p.Revision, &p.ValidFrom); err != nil {
			return err
		}
		p.ValidFrom = p.ValidFrom.UTC()
		if product := products[id]; product != nil && (admin || product.Source == nil || product.Source.Costs[p.Cycle] != "") {
			product.Prices = append(product.Prices, p)
		}
	}
	return rows.Err()
}
func (s Store) mappings(ctx context.Context, products map[string]*Product) error {
	rows, err := s.Tx.QueryContext(ctx, "SELECT product_id,account_id,remote_sku,option_map,revision FROM product_mappings ORDER BY product_id,revision DESC")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var m Mapping
		var raw []byte
		if err = rows.Scan(&m.ProductID, &m.AccountID, &m.RemoteSKU, &raw, &m.Revision); err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &m.OptionMap); err != nil {
			return err
		}
		if product := products[m.ProductID]; product != nil {
			product.Mappings = append(product.Mappings, m)
		}
	}
	return rows.Err()
}
