package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

type payload = map[string]any
type commerceAction struct {
	event, permission string
	input             any
	perform           func(context.Context, catalog.Store, access.Account) (payload, string, error)
}

func change[T any](event string, save func(catalog.Store, context.Context, T) (string, error)) commerceAction {
	var in T
	return commerceAction{"admin." + event, "catalog.manage", &in, func(ctx context.Context, s catalog.Store, _ access.Account) (payload, string, error) {
		id, err := save(s, ctx, in)
		return payload{"id": id}, id, err
	}}
}
func commerceRoute(route string, r *http.Request, run *install.Runtime) (commerceAction, bool) {
	switch route {
	case "GET products", "GET admin/products":
		admin := route == "GET admin/products"
		event, permission := "shop.read", "shop.use"
		if admin {
			event, permission = "admin.products.read", "catalog.manage"
		}
		return commerceAction{event, permission, nil, func(ctx context.Context, s catalog.Store, _ access.Account) (payload, string, error) {
			list, err := s.List(ctx, admin)
			return payload{"catalog": list}, "", err
		}}, true
	case "POST admin/products":
		return change("product.save", catalog.Store.Save), true
	case "POST admin/products/status":
		return change("product.status", catalog.Store.Transition), true
	case "POST admin/prices":
		return change("price.append", catalog.Store.AddPrice), true
	case "POST admin/mappings":
		return change("mapping.append", catalog.Store.AddMapping), true
	case "POST admin/upstreams":
		return change("upstream.save", catalog.Store.SaveAccount), true
	}
	return commerceAction{}, false
}
func commerce(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	op, ok := commerceRoute(route, r, run)
	if !ok {
		return false
	}
	if op.input != nil && !decode(w, r, op.input, 64<<10) {
		return true
	}
	ctx := r.Context()
	result, err := identity.Authorized(ctx, run.DB, token, op.event, op.permission, func(tx *sql.Tx, actor access.Account) (payload, string, error) {
		return op.perform(ctx, catalog.Store{Tx: tx, Currency: run.Settings.Currency}, actor)
	})
	if err != nil {
		reject(w, 503, "unavailable")
	} else {
		respond(w, result.Status, result.Body)
	}
	return true
}
