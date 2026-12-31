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
	rows, state := o.List("first_group", "products", "groups", "list")
	if state == mofang.ListInvalid || state == mofang.ListMissing {
		return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
	}
	if state == mofang.ListNull {
		return []group{}, nil
	}
	out := []group{}
	seen := map[string]bool{}
	for _, raw := range rows {
		parent := mofang.Obj(raw)
		if parent == nil {
			return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
		}
		children, childState := parent.OwnList("second", "second_group")
		if childState == mofang.ListInvalid {
			return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
		}
		if len(children) == 0 {
			children = []any{raw}
		}
		for _, child := range children {
			g := mofang.Obj(child)
			id := g.Str("id", "gid", "group_id")
			if !mofang.ValidID(id) || len(out) >= mofang.Limit {
				return nil, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: mofang.ErrResponse}
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			prods, prodState := g.OwnList("products", "product", "list")
			if prodState == mofang.ListInvalid {
				return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
			}
			out = append(out, group{id, g.Str("name", "group_name"), prods})
		}
	}
	return out, nil
}

func (a *Adapter) fetchCatalog(ctx context.Context, ref upstream.AccountRef, withConfig bool) ([]upstream.CatalogItem, int, error) {
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		if errors.Is(err, upstream.ErrNoAdapter) {
			return nil, 0, &upstream.CatalogError{Stage: upstream.StageLogin, Category: upstream.CatAuthFailed, Err: err}
		}
		return nil, 0, mofang.WrapStageError(upstream.StageLogin, err)
	}
	path := "/cart/all"
	if s.Mode == "v1" {
		path = "/v1/products"
	}
	all, err := s.Get(ctx, path, nil)
	if errors.Is(err, mofang.ErrMissing) {
		return nil, 0, upstream.ErrUnsupported
	}
	if err != nil {
		return nil, 0, mofang.WrapStageError(upstream.StageGroups, err)
	}
	if s.Mode == "v1" {
		rows, state := all.List("products", "list")
		if state == mofang.ListInvalid {
			return nil, 0, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
		}
		if state == mofang.ListNull {
			return []upstream.CatalogItem{}, 0, nil
		}
		if len(rows) > 0 && mofang.Obj(rows[0]).Rows("products", "product", "second", "list") == nil {
			products := make([]mofang.Product, 0, len(rows))
			for _, row := range rows {
				products = append(products, mofang.Product{Fields: mofang.Obj(row)})
			}
			items, err := mofang.Catalog(ctx, products, nil)
			if err != nil {
				return nil, 0, err
			}
			names := map[string]bool{}
			for _, item := range items {
				if item.Group != "" {
					names[item.Group] = true
				}
			}
			return items, len(names), nil
		}
	}
	list, err := groups(all)
	if err != nil {
		return nil, 0, err
	}
	if s.Mode == "legacy" {
		err = mofang.Parallel(ctx, len(list), func(ctx context.Context, i int) error {
			g := &list[i]
			result, err := s.Get(ctx, "/cart/index", url.Values{"gid": {g.id}})
			if err != nil {
				return mofang.WrapStageError(upstream.StageGroups, err)
			}
			// Some releases place products beside status, others inside data.
			// An empty group may return products: null, [], or omit products.
			rows, state := result.List("products")
			if state == mofang.ListInvalid {
				return &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
			}
			if state == mofang.ListMissing {
				rows, state = result.List("list", "product")
				if state == mofang.ListInvalid {
					return &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
				}
			}
			if len(rows) == 0 {
				g.products = nil
				return nil
			}
			byID := map[string]mofang.Object{}
			for _, raw := range g.products {
				p := mofang.Obj(raw)
				byID[p.Str("id", "pid")] = p
			}
			for _, raw := range rows {
				p := mofang.Obj(raw)
				if p == nil {
					return &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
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
			return nil, 0, mofang.WrapStageError(upstream.StageGroups, err)
		}
	}
	products := []mofang.Product{}
	for _, g := range list {
		for _, row := range g.products {
			products = append(products, mofang.Product{Group: g.name, Fields: mofang.Obj(row)})
		}
	}
	var enrich func(context.Context, mofang.Object) mofang.Object
	if s.Mode != "v1" && withConfig {
		enrich = func(ctx context.Context, p mofang.Object) mofang.Object {
			result, _ := s.Get(ctx, "/cart/get_product_config", url.Values{"pid": {p.Str("id", "pid", "product_id")}})
			return result.Data()
		}
	}
	items, err := mofang.Catalog(ctx, products, enrich)
	if err != nil {
		return nil, 0, err
	}
	return items, len(list), nil
}

func (a *Adapter) ListCatalog(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	items, _, err := a.fetchCatalog(ctx, ref, true)
	return items, err
}

func (a *Adapter) TestCatalog(ctx context.Context, ref upstream.AccountRef) (upstream.CatalogOverview, error) {
	items, groupCount, err := a.fetchCatalog(ctx, ref, false)
	if err != nil {
		return upstream.CatalogOverview{}, err
	}
	return upstream.CatalogOverview{Groups: groupCount, Products: len(items)}, nil
}
