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
	rows := first.Rows("list", "first_group", "groups", "product_group_first")
	if rows == nil || len(rows) > mofang.Limit {
		return nil, mofang.ErrResponse
	}
	sub := make([][]any, len(rows))
	err = mofang.Parallel(ctx, len(rows), func(ctx context.Context, i int) error {
		id := mofang.Obj(rows[i]).Str("id")
		if !mofang.ValidID(id) {
			return mofang.ErrResponse
		}
		second, err := s.Get(ctx, "/product/group/second", url.Values{"id": {id}})
		if err != nil {
			return err
		}
		sub[i] = second.Rows("list", "second_group", "groups", "product_group_second")
		return nil
	})
	if err != nil {
		return nil, err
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

func (a *Adapter) ListCatalog(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	names, err := groupNames(ctx, s)
	if errors.Is(err, mofang.ErrMissing) {
		return nil, upstream.ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	products := []mofang.Product{}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		result, err := s.Get(ctx, "/product", url.Values{"page": {strconv.Itoa(page)}, "limit": {"100"}})
		if errors.Is(err, mofang.ErrMissing) {
			return nil, upstream.ErrUnsupported
		}
		if err != nil {
			return nil, err
		}
		rows := result.Rows("list", "products", "product")
		count := result.Data().Int("count", "total")
		if rows == nil || len(products)+len(rows) > mofang.Limit || count > mofang.Limit {
			return nil, mofang.ErrResponse
		}
		for _, row := range rows {
			p := mofang.Obj(row)
			id := p.Str("id", "product_id")
			if !mofang.ValidID(id) || seen[id] {
				return nil, mofang.ErrResponse
			}
			seen[id] = true
			name := names[p.Str("product_group_id", "product_group_second_id", "group_id", "gid")]
			products = append(products, mofang.Product{Fields: p, Group: name})
		}
		if count > 0 && len(products) < count {
			if len(rows) == 0 {
				return nil, mofang.ErrResponse
			}
			continue
		}
		if count > 0 || len(rows) < 100 || len(products) == mofang.Limit {
			break
		}
	}
	return mofang.Catalog(ctx, products, func(ctx context.Context, p mofang.Object) mofang.Object {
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
	})
}
