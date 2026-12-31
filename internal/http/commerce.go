package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/url"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/orders"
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
	return orderRoute(route, r, run.Settings.Mode == "production")
}
func (a *auth) commerce(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	if a.catalogRoute(w, r, run, token, route) {
		return true
	}
	op, ok := commerceRoute(route, r, run)
	if !ok {
		return false
	}
	if op.input != nil && !decode(w, r, op.input, 64<<10) {
		return true
	}
	ctx := r.Context()
	if route == "POST orders" {
		if in, ok := op.input.(*orders.Purchase); ok && catalog.ValidID(in.QuoteID) {
			var sku, cycle, currency string
			var amt int64
			_ = run.DB.QueryRowContext(ctx, `SELECT p.sku,q.snapshot->>'cycle',q.currency,q.amount_minor
 FROM quotes q JOIN products p ON p.id=q.product_id WHERE q.id=$1`, in.QuoteID).Scan(&sku, &cycle, &currency, &amt)
			if !a.runSyncHook(w, r, run, token, "order.beforeCreate", "shop.use", map[string]any{
				"quoteId": in.QuoteID, "sku": sku, "cycle": cycle, "currency": currency, "amountMinor": amt,
			}) {
				return true
			}
		}
	}
	recent := false
	if route == "POST admin/upstreams" {
		if acc, ok := op.input.(*catalog.Account); ok && (strings.TrimSpace(acc.APISecret) != "" || strings.TrimSpace(acc.OperatePassword) != "") {
			recent = true
		}
	}
	var result identity.Result
	var err error
	if recent {
		result, err = identity.Audited(ctx, run.DB, token, op.event, op.permission, true, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			audit.Metadata["secretRotated"] = true
			return op.perform(ctx, catalog.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, Vault: run.Vault}, actor)
		})
	} else {
		result, err = identity.Authorized(ctx, run.DB, token, op.event, op.permission, func(tx *sql.Tx, actor access.Account) (payload, string, error) {
			return op.perform(ctx, catalog.Store{Tx: tx, Currency: run.Settings.Currency, Environment: run.Settings.Mode, Vault: run.Vault}, actor)
		})
	}
	if err != nil {
		reject(w, 503, "unavailable")
	} else {
		if route == "GET products" && result.Status == 200 {
			if tags := a.pluginHost(run).RunDecorationHook(ctx, "catalog.decorate", map[string]any{"surface": "shop"}); len(tags) > 0 {
				result.Body["decorations"] = tags
			}
		}
		switch result.Body["error"] {
		case "payment_unconfigured":
			result.Body["message"] = "正式站尚未启用支付渠道，请联系站点管理员配置收款。"
		case "quote_expired", "quote_changed":
			result.Body["message"] = "报价已过期或配置已变更，请获取新报价并重新确认。"
		case "mock_forbidden":
			result.Body["message"] = "正式站严禁启用 Mock / 演示适配器。"
		}
		respond(w, result.Status, result.Body)
	}
	return true
}

func orderRoute(route string, r *http.Request, production bool) (commerceAction, bool) {
	switch route {
	case "POST quotes":
		var in catalog.Selection
		return commerceAction{"quote.create", "shop.use", &in, func(ctx context.Context, s catalog.Store, a access.Account) (payload, string, error) {
			q, err := s.Quote(ctx, a.ID, in)
			return payload{"quote": q}, q.ID, err
		}}, true
	case "POST orders":
		var in orders.Purchase
		return commerceAction{"order.create", "shop.use", &in, func(ctx context.Context, s catalog.Store, a access.Account) (payload, string, error) {
			key := ""
			if keys := r.Header.Values("Idempotency-Key"); len(keys) == 1 {
				key = keys[0]
			}
			o, err := (orders.Store{Store: s, User: a.ID}).Create(ctx, in, key)
			return payload{"order": o}, o.ID, err
		}}, true
	case "GET orders", "GET admin/orders":
		admin := route == "GET admin/orders"
		event, permission := "orders.read", "shop.use"
		if admin {
			event, permission = "admin.orders.read", "order.summary"
		}
		return commerceAction{event, permission, nil, func(ctx context.Context, s catalog.Store, a access.Account) (payload, string, error) {
			filters, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, "", access.Problem{Status: 400, Code: "invalid_filter"}
			}
			list, err := (orders.Store{Store: s, User: a.ID}).List(ctx, filters, admin, admin && !a.Has("orders.read"))
			return payload{"orders": list}, "", err
		}}, true
	case "POST orders/cancel", "POST admin/orders/cancel", "POST orders/pay":
		var in orders.Change
		admin, pay := route == "POST admin/orders/cancel", route == "POST orders/pay"
		event, permission := "order.cancel", "shop.use"
		if admin {
			event, permission = "admin.order.cancel", "orders.cancel"
		}
		if pay {
			event = "order.payment"
		}
		return commerceAction{event, permission, &in, func(ctx context.Context, s catalog.Store, a access.Account) (payload, string, error) {
			store := orders.Store{Store: s, User: a.ID}
			if pay {
				id, err := store.CheckPayment(ctx, in, production)
				return nil, id, err
			}
			id, err := store.Cancel(ctx, in, admin)
			return payload{"id": id}, id, err
		}}, true
	}
	return commerceAction{}, false
}
