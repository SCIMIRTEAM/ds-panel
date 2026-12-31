package mofangfinance

import (
	"context"
	"errors"
	"net/url"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

type group struct {
	id, name string
	products []any
}

func groups(o mofang.Object) ([]group, error) {
	rows := o.Rows("first_group", "products", "groups", "list")
	if rows == nil {
		return nil, mofang.ErrResponse
	}
	out := []group{}
	for _, raw := range rows {
		parent := mofang.Obj(raw)
		children := parent.Rows("second", "second_group")
		if len(children) == 0 {
			children = []any{raw}
		}
		for _, child := range children {
			g := mofang.Obj(child)
			id := g.Str("id", "gid", "group_id")
			if !mofang.ValidID(id) || len(out) >= mofang.Limit {
				return nil, mofang.ErrResponse
			}
			out = append(out, group{id, g.Str("name", "group_name"), g.Rows("products", "product", "list")})
		}
	}
	return out, nil
}

func (a *Adapter) ListCatalog(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	path := "/cart/all"
	if s.Mode == "v1" {
		path = "/v1/products"
	}
	all, err := s.Get(ctx, path, nil)
	if errors.Is(err, mofang.ErrMissing) {
		return nil, upstream.ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	if s.Mode == "v1" {
		rows := all.Rows("products", "list")
		if len(rows) > 0 && mofang.Obj(rows[0]).Rows("products", "product", "second", "list") == nil {
			products := make([]mofang.Product, 0, len(rows))
			for _, row := range rows {
				products = append(products, mofang.Product{Fields: mofang.Obj(row)})
			}
			return mofang.Catalog(ctx, products, nil)
		}
	}
	list, err := groups(all)
	if err != nil {
		return nil, err
	}
	if s.Mode == "legacy" {
		err = mofang.Parallel(ctx, len(list), func(ctx context.Context, i int) error {
			g := &list[i]
			result, err := s.Get(ctx, "/cart/index", url.Values{"gid": {g.id}})
			if err != nil {
				return err
			}
			// Some releases place products beside status, others inside data.
			rows := result.Rows("products")
			if rows == nil {
				return mofang.ErrResponse
			}
			byID := map[string]mofang.Object{}
			for _, raw := range g.products {
				p := mofang.Obj(raw)
				byID[p.Str("id", "pid")] = p
			}
			for _, raw := range rows {
				p := mofang.Obj(raw)
				if p == nil {
					return mofang.ErrResponse
				}
				for k, v := range byID[p.Str("id", "pid")] {
					if p[k] == nil {
						p[k] = v
					}
				}
			}
			g.products = rows
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	products := []mofang.Product{}
	for _, g := range list {
		for _, row := range g.products {
			products = append(products, mofang.Product{Group: g.name, Fields: mofang.Obj(row)})
		}
	}
	if s.Mode == "v1" {
		return mofang.Catalog(ctx, products, nil)
	}
	return mofang.Catalog(ctx, products, func(ctx context.Context, p mofang.Object) mofang.Object {
		result, _ := s.Get(ctx, "/cart/get_product_config", url.Values{"pid": {p.Str("id", "pid", "product_id")}})
		return result.Data()
	})
}
