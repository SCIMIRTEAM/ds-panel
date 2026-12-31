package mofangv10

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

func groupNames(ctx context.Context, s *mofang.Session) (map[string]string, error) {
	first, err := s.Get(ctx, "/product/group/first", nil)
	if err != nil {
		return nil, err
	}
	rows, state := first.List("list", "first_group", "groups", "product_group_first")
	if state == mofang.ListInvalid || state == mofang.ListMissing {
		return nil, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
	}
	if len(rows) > mofang.Limit {
		return nil, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: mofang.ErrResponse}
	}
	sub := make([][]any, len(rows))
	err = mofang.Parallel(ctx, len(rows), func(ctx context.Context, i int) error {
		id := mofang.Obj(rows[i]).Str("id")
		if !mofang.ValidID(id) {
			return &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: mofang.ErrResponse}
		}
		second, err := s.Get(ctx, "/product/group/second", url.Values{"id": {id}})
		if err != nil {
			return mofang.WrapStageError(upstream.StageGroups, err)
		}
		list, subState := second.List("list", "second_group", "groups", "product_group_second")
		if subState == mofang.ListInvalid {
			return &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
		}
		sub[i] = list
		return nil
	})
	if err != nil {
		return nil, mofang.WrapStageError(upstream.StageGroups, err)
	}
	names := map[string]string{}
	for i, groups := range sub {
		parent := mofang.Obj(rows[i])
		if len(groups) == 0 {
			names[parent.Str("id")] = parent.Str("name", "group_name")
		}
		for _, row := range groups {
			g := mofang.Obj(row)
			name := g.Str("name", "group_name")
			if name == "" {
				name = parent.Str("name", "group_name")
			}
			names[g.Str("id")] = name
		}
	}
	return names, nil
}

func (a *Adapter) fetchCatalog(ctx context.Context, ref upstream.AccountRef, withConfig bool) ([]upstream.CatalogItem, int, error) {
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		if errors.Is(err, upstream.ErrNoAdapter) {
			return nil, 0, &upstream.CatalogError{Stage: upstream.StageLogin, Category: upstream.CatAuthFailed, Err: err}
		}
		return nil, 0, mofang.WrapStageError(upstream.StageLogin, err)
	}
	names, err := groupNames(ctx, s)
	if errors.Is(err, mofang.ErrMissing) {
		return nil, 0, upstream.ErrUnsupported
	}
	if err != nil {
		return nil, 0, mofang.WrapStageError(upstream.StageGroups, err)
	}
	products := []mofang.Product{}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		result, err := s.Get(ctx, "/product", url.Values{"page": {strconv.Itoa(page)}, "limit": {"100"}})
		if errors.Is(err, mofang.ErrMissing) {
			return nil, 0, upstream.ErrUnsupported
		}
		if err != nil {
			return nil, 0, mofang.WrapStageError(upstream.StageGroups, err)
		}
		rows, state := result.List("list", "products", "product")
		if state == mofang.ListInvalid || state == mofang.ListMissing {
			return nil, 0, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
		}
		count := result.Data().Int("count", "total")
		if len(products)+len(rows) > mofang.Limit || count > mofang.Limit {
			return nil, 0, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: mofang.ErrResponse}
		}
		for _, row := range rows {
			p := mofang.Obj(row)
			id := p.Str("id", "product_id")
			if !mofang.ValidID(id) || seen[id] {
				return nil, 0, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: mofang.ErrResponse}
			}
			seen[id] = true
			name := names[p.Str("product_group_id", "product_group_second_id", "group_id", "gid")]
			products = append(products, mofang.Product{Fields: p, Group: name})
		}
		if count > 0 && len(products) < count {
			if len(rows) == 0 {
				return nil, 0, &upstream.CatalogError{Stage: upstream.StageGroups, Category: upstream.CatUpstreamUnrecognized, Err: mofang.ErrResponse}
			}
			continue
		}
		if count > 0 || len(rows) < 100 || len(products) == mofang.Limit {
			break
		}
	}
	var enrich func(context.Context, mofang.Object) mofang.Object
	if withConfig {
		enrich = func(ctx context.Context, p mofang.Object) mofang.Object {
			id := p.Str("id", "product_id")
			detail, _ := s.Get(ctx, "/product/"+id, nil)
			data := detail.Data()
			if data == nil {
				data = mofang.Object{}
			}
			module := moduleName(data)
			if module == "" {
				module = moduleName(p)
			}
			var paths []string
			common := "/idcsmart_common/product/" + id + "/configoption"
			finance := "/product/" + id + "/remf_finance_common/order_page"
			switch module {
			case "idcsmart_common":
				paths = []string{common}
			case "remf_finance_common":
				paths = []string{finance}
			case "":
				paths = []string{common, finance}
			}
			for _, path := range paths {
				cfg, err := s.Get(ctx, path, nil)
				if err != nil {
					continue
				}
				for k, v := range cfg.Data() {
					data[k] = v
				}
				break
			}
			return data
		}
	}
	items, err := mofang.Catalog(ctx, products, enrich)
	if err != nil {
		return nil, 0, err
	}
	return items, len(names), nil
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
