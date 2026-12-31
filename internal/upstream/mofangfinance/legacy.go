package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The functions in this file speak the old 魔方财务 frontend API (no /v1):
// the one the frontend panel serves and the one already proven against a live panel.
// Response bodies are read in full, because some routes put fields next to
// status and others nest them under data.

func (c *Client) callFull(ctx context.Context, method, path string, body any) (map[string]any, error) {
	env, err := c.call(ctx, method, path, body, nil)
	if env == nil {
		return nil, err
	}
	top := map[string]any{}
	if len(env.body) > 0 {
		json.Unmarshal(env.body, &top)
	}
	return top, err
}

func dataOf(top map[string]any) map[string]any {
	if top == nil {
		return map[string]any{}
	}
	if d, ok := top["data"].(map[string]any); ok {
		return d
	}
	return top
}

func statusFailed(top map[string]any) bool {
	if top == nil {
		return false
	}
	s := strings.TrimSpace(fmt.Sprint(top["status"]))
	return s != "" && s != "<nil>" && s != "200" && s != "201" && s != "1001" && s != "success" && s != "1" && s != "0"
}

func statusMsg(top map[string]any) string {
	if top == nil {
		return ""
	}
	if s, ok := top["msg"].(string); ok && s != "" {
		return s
	}
	return fmt.Sprint(top["status"])
}

func (c *Client) legacyAccount(ctx context.Context) (*Account, error) {
	top, err := c.callFull(ctx, http.MethodGet, "/user_info", nil)
	if err != nil {
		return nil, err
	}
	if statusFailed(top) {
		return nil, fmt.Errorf("user_info: %s", statusMsg(top))
	}
	d := dataOf(top)
	user, _ := d["user"].(map[string]any)
	client, _ := d["client"].(map[string]any)
	credit := firstNonNil(top["credit"], d["credit"], user["credit"], client["credit"])
	name := strOf(firstNonNil(d["email"], d["username"], user["email"], user["username"], client["email"], c.cred.Username))
	return &Account{Username: name, Balance: yuanToCents(credit), Currency: "CNY"}, nil
}

type cartGroup struct {
	ID   string
	Name string
}

func (c *Client) groupIndex(ctx context.Context) ([]cartGroup, error) {
	top, err := c.callFull(ctx, http.MethodGet, "/cart/all", nil)
	if err != nil {
		return nil, fmt.Errorf("cart/all: %w", err)
	}
	if statusFailed(top) {
		return nil, fmt.Errorf("cart/all: %s", statusMsg(top))
	}
	src := dataOf(top)
	if arr, ok := src["products"].([]any); ok {
		var groups []cartGroup
		for _, item := range arr {
			m, _ := item.(map[string]any)
			if m == nil {
				continue
			}
			if _, nested := m["products"].([]any); !nested {
				continue
			}
			id := idStr(m["id"])
			if id == "" {
				continue
			}
			groups = append(groups, cartGroup{ID: id, Name: strOf(m["name"])})
		}
		if len(groups) > 0 {
			return groups, nil
		}
	}
	// Documented first_group shape, used when the panel does not serve the products shape.
	var cat zCatalog
	if raw, ok := src["first_group"]; ok {
		b, _ := json.Marshal(map[string]any{"first_group": raw})
		json.Unmarshal(b, &cat)
	}
	var groups []cartGroup
	for _, fg := range cat.FirstGroup {
		for _, g := range fg.Group {
			name := g.Name
			if fg.Name != "" {
				name = fg.Name + " / " + g.Name
			}
			groups = append(groups, cartGroup{ID: string(g.ID), Name: name})
		}
	}
	return groups, nil
}

func (c *Client) legacyGroups(ctx context.Context) ([]Group, error) {
	gs, err := c.groupIndex(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Group, 0, len(gs))
	for _, g := range gs {
		out = append(out, Group{ID: g.ID, Name: g.Name})
	}
	return out, nil
}

func (c *Client) legacyProducts(ctx context.Context) ([]Product, error) {
	c.resetWarnings()
	gctx, gcancel := context.WithTimeout(ctx, upstreamCallTimeout)
	groups, err := c.groupIndex(gctx)
	gcancel()
	if err != nil {
		return nil, err
	}
	lists := make([][]Product, len(groups))
	errs := make([]error, len(groups))
	runPool(len(groups), pullWorkers, func(i int) {
		lists[i], errs[i] = c.productsInGroup(ctx, groups[i])
	})
	var out []Product
	for i, g := range groups {
		if errs[i] != nil {
			c.noteWarn(fmt.Sprintf("分组 %s %s: %s", g.ID, g.Name, errs[i].Error()))
			continue
		}
		out = append(out, lists[i]...)
	}
	runPool(len(out), pullWorkers, func(i int) {
		cfg, raw, err := c.legacyProductConfig(ctx, out[i].ID)
		if err != nil {
			c.noteWarn(fmt.Sprintf("商品 %s %s: %s", out[i].ID, out[i].Name, err.Error()))
		} else if cfg != nil {
			if out[i].Description == "" && cfg.Products.Description != "" {
				out[i].Description = stripTags(cfg.Products.Description)
			}
			applyConfig(&out[i], cfg)
			applyLooseResources(&out[i], raw)
		}
		fillSpecs(&out[i])
		out[i].Prices = normalizePriceMap(out[i].Prices)
	})
	if len(out) == 0 && len(c.Warnings()) > 0 {
		return nil, fmt.Errorf("没有读到上游商品: %s", strings.Join(c.Warnings(), "; "))
	}
	return out, nil
}

func (c *Client) productsInGroup(ctx context.Context, g cartGroup) ([]Product, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamCallTimeout)
	defer cancel()
	top, err := c.callFull(ctx, http.MethodGet, "/cart/index", url.Values{"gid": {g.ID}})
	if err != nil {
		return nil, fmt.Errorf("gid=%s: %w", g.ID, err)
	}
	if statusFailed(top) {
		return nil, fmt.Errorf("gid=%s: %s", g.ID, statusMsg(top))
	}
	raw, _ := top["products"].([]any)
	if raw == nil {
		raw, _ = dataOf(top)["products"].([]any)
	}
	out := []Product{}
	for _, item := range raw {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		id := idStr(firstNonNil(m["id"], m["pid"]))
		if id == "" {
			continue
		}
		p := Product{
			ID: id, GroupID: g.ID, GroupName: g.Name, Name: strOf(m["name"]),
			Description: stripTags(strOf(m["description"])), Type: strOf(m["type"]),
			Prices: pricesFromList(m), Stock: -1, IPCount: 1,
		}
		applyLooseResources(&p, m)
		if intOf(m["stock_control"]) == 1 {
			p.Stock = intOf(m["qty"])
		}
		out = append(out, p)
	}
	return out, nil
}

func (c *Client) legacyProductConfig(ctx context.Context, id string) (*zConfig, map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, upstreamCallTimeout)
	defer cancel()
	top, err := c.callFull(ctx, http.MethodGet, "/cart/get_product_config", url.Values{"pid": {id}})
	if err != nil {
		return nil, nil, err
	}
	if statusFailed(top) {
		return nil, nil, fmt.Errorf("get_product_config: %s", statusMsg(top))
	}
	prod := absorbGroups(top, findProductMap(top))
	cfg, err := configFromProduct(prod)
	if err != nil {
		return nil, prod, err
	}
	return cfg, prod, nil
}

// The legacy panel reports business errors both in numeric APIError
// envelopes and in string statuses. Never clear a checkpoint on transport,
// server, malformed or ambiguous responses.
type checkoutOutcome int

const (
	checkoutUnknown checkoutOutcome = iota
	checkoutRejected
	checkoutPaid
	checkoutOK
)

func classifyCheckout(top map[string]any, err error) checkoutOutcome {
	var msg string
	if err != nil {
		var api *APIError
		if !errors.As(err, &api) || (api.Status != 400 && api.Status != 422) {
			return checkoutUnknown
		}
		msg = api.Msg
	} else {
		switch strOf(top["status"]) {
		case "200", "201", "success":
			return checkoutOK
		case "1001":
			return checkoutPaid
		case "", "0":
			return checkoutUnknown
		}
		msg = statusMsg(top)
	}
	switch strings.TrimSpace(msg) {
	case "已支付", "已付款", "账单已支付", "账单已付款", "该账单已支付", "该账单已付款", "订单已支付", "订单已付款":
		return checkoutPaid
	case "库存不足", "商品库存不足", "产品库存不足", "商品已售罄", "已售罄", "商品已下架", "商品不存在", "参数错误", "购物车为空", "余额不足", "上游余额不足":
		return checkoutRejected
	}
	return checkoutUnknown
}

func (c *Client) legacyCreateOrder(ctx context.Context, req OrderRequest) (*OrderResult, error) {
	pid := strings.TrimSpace(req.ProductID)
	invID := anyInt(c.orderInvoice)
	if invID == 0 && c.settling {
		return nil, fmt.Errorf("上次向上游结算的结果未知，已停止重复下单，请在供应商后台核对未付款账单")
	}
	hint := ""
	alreadyPaid := false
	result := &OrderResult{InvoiceID: c.orderInvoice}
	if invID == 0 {
		add := map[string]any{
			"pid": pid, "billingcycle": firstNonEmpty(req.Cycle, "monthly"), "currencyid": 1,
			"qty": 1, "checkout": 1, "configoption": map[string]any{},
		}
		co := map[string]any{}
		for k, v := range req.RawConfig {
			if v != nil && v != "" {
				co[k] = v
			}
		}
		if cfg, _, err := c.legacyProductConfig(ctx, pid); err == nil {
			co = buildConfigOption(cfg, req)
		}
		add["configoption"] = co
		if req.Hostname != "" {
			add["host"] = req.Hostname
			add["hostname"] = req.Hostname
		}
		if req.Password != "" {
			add["password"] = req.Password
		}
		addRaw, err := c.callFull(ctx, http.MethodPost, "/cart/add_to_shop", add)
		if err != nil {
			return nil, fmt.Errorf("加入上游购物车失败: %w", err)
		}
		if statusFailed(addRaw) {
			// The panel answered with a business error and nothing was created:
			// an explicit first-step rejection.
			return nil, fmt.Errorf("%w: 加入上游购物车失败: %s", ErrOrderRejected, statusMsg(addRaw))
		}
		pos := cartPos(addRaw, pid)
		if c.savePositions != nil {
			if err := c.savePositions(ctx, []int{pos}); err != nil {
				return nil, err
			}
		}
		if c.markSettling != nil {
			if err := c.markSettling(ctx); err != nil {
				return nil, err
			}
		}
		settle, err := c.callFull(ctx, http.MethodPost, "/cart/settle", map[string]any{"checkout": 1, "pos": []int{pos}})
		sd := dataOf(settle)
		invID = anyInt(firstNonNil(settle["invoiceid"], sd["invoiceid"], settle["invoice_id"], sd["invoice_id"]))
		hint = firstHostID(firstNonNil(settle["hostid"], sd["hostid"]))
		result.HostID = hint
		result.OrderID = idStr(firstNonNil(settle["orderid"], sd["orderid"], settle["order_id"], sd["order_id"]))
		if invID > 0 {
			result.InvoiceID = strconv.FormatInt(invID, 10)
		}
		switch classifyCheckout(settle, err) {
		case checkoutRejected:
			if result.InvoiceID != "" || result.OrderID != "" || hint != "" {
				return result, errors.New("上游拒绝结算但返回了订单标识，需核对")
			}
			if c.clearSettling != nil {
				if e := c.clearSettling(ctx); e != nil {
					return nil, e
				}
			}
			return nil, ErrOrderRejected
		case checkoutPaid:
			alreadyPaid = true
		case checkoutUnknown:
			if err != nil {
				return result, fmt.Errorf("上游结算失败: %w", err)
			}
			return result, errors.New("上游结算结果未知")
		}
		if invID == 0 && hint == "" {
			return result, errors.New("上游结算未返回账单号和主机号，结果未知")
		}
		if invID != 0 && c.saveOrder != nil {
			if err := c.saveOrder(ctx, strconv.FormatInt(invID, 10)); err != nil {
				return result, fmt.Errorf("上游账单 #%d 已生成，但本地保存失败，已停止付款: %w", invID, err)
			}
		}
	}
	hosts, complete, err := c.listHosts(ctx)
	if err != nil {
		return result, fmt.Errorf("读取上游主机列表失败（账单 #%d 已保存，重试只查询不再下单）: %w", invID, err)
	}
	mine := hostsForOrder(hosts, invID, hint)
	// Some panels only list a host after its invoice is paid. With a durable
	// payment guard and a known invoice we can pay first and verify after.
	payUnlisted := c.markPaying != nil && invID != 0 && len(mine) == 0
	if !payUnlisted {
		// A panel without a total may still identify this invoice positively.
		// Never use a partial list to infer that it still needs payment.
		if !complete && len(mine) == 0 {
			return result, errors.New("上游列表不完整，无法确认账单对应主机，已停止付款")
		}
		if len(mine) != 1 || (hint != "" && idStr(mine[0]["id"]) != normID(hint)) {
			return result, errors.New("账单对应主机不可见或不唯一，已停止付款")
		}
		linked := anyInt(firstNonNil(mine[0]["invoice_id"], mine[0]["invoiceid"]))
		if invID > 0 && linked != 0 && linked != invID { // panels without invoice_id on hosts fall back to the hint match
			return result, ErrOrderMismatch
		}
		switch verdict, detail := verifyProduct(mine, pid); verdict {
		case verifyMismatch:
			if c.clearOrder != nil {
				if e := c.clearOrder(ctx); e != nil {
					return result, e
				}
			}
			// The operation journal retains the disputed invoice. Do not copy it
			// back into the cleared instance checkpoint.
			return result, fmt.Errorf("%w: #%d 对应 %s，本单应为 pid %s；已停止付款", ErrOrderMismatch, invID, detail, pid)
		case verifyUnknown:
			return result, fmt.Errorf("无法确认上游账单 #%d 的商品，已停止付款", invID)
		}
	}
	if !c.orderVerified && c.markOrder != nil {
		if err := c.markOrder(ctx); err != nil {
			return result, fmt.Errorf("保存核对结果失败: %w", err)
		}
	}
	if len(mine) == 1 {
		result.HostID = idStr(mine[0]["id"])
	}
	if invID != 0 && !alreadyPaid && !anyActive(mine) {
		if c.markPaying != nil {
			if err := c.markPaying(ctx); err != nil {
				return result, err
			}
		}
		_, payErr := c.legacyPay(ctx, result.InvoiceID)
		again, _, listErr := c.listHosts(ctx)
		if listErr != nil {
			return result, fmt.Errorf("付款后主机核对失败: %w", listErr)
		}
		mine = hostsForOrder(again, invID, "")
		if len(mine) != 1 || (result.HostID != "" && idStr(mine[0]["id"]) != result.HostID) {
			return result, errors.New("上游付款后主机不可见或不唯一")
		}
		result.HostID = idStr(mine[0]["id"])
		if verdict, _ := verifyProduct(mine, pid); verdict != verifyOK {
			return result, errors.New("上游付款后主机商品不匹配")
		}
		if payErr != nil && !anyActive(mine) {
			return result, fmt.Errorf("上游账单 #%d 付款失败: %w", invID, payErr)
		}
	}
	if c.clearSettling != nil {
		if err := c.clearSettling(ctx); err != nil {
			return result, err
		}
	}
	return result, nil
}

func isPayRouteMissing(err error) bool {
	if errors.Is(err, ErrRouteMissing) {
		return true
	}
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusNotFound || ae.Status == http.StatusMethodNotAllowed)
}

func (c *Client) legacyPay(ctx context.Context, invoiceID string) ([]string, error) {
	id := anyInt(invoiceID)
	top, err := c.callFull(ctx, http.MethodPost, "/apply_credit", map[string]any{"invoiceid": id, "use_credit": 1, "enough": 1})
	if isPayRouteMissing(err) {
		top, err = c.callFull(ctx, http.MethodPost, "/invoice/pay", map[string]any{"invoice_id": invoiceID, "gateway": "credit", "use_credit": 1})
	}
	switch classifyCheckout(top, err) {
	case checkoutPaid, checkoutOK:
		return nil, nil
	case checkoutRejected:
		return nil, ErrInvoiceUnpaid
	}
	if err != nil {
		return nil, err
	}
	return nil, errors.New("余额支付结果未知")
}

const hostPageSize = 50

// hostPage accepts the two legacy response shapes, but never interprets a
// missing, null or ambiguous collection as an empty account.
func hostPage(top map[string]any, page int) ([]any, int, error) {
	if status := strOf(top["status"]); status != "200" && status != "201" {
		return nil, -1, errors.New("host/list: invalid response status")
	}
	sources := []map[string]any{top}
	if raw, exists := top["data"]; exists {
		d, ok := raw.(map[string]any)
		if !ok {
			return nil, -1, errors.New("host/list: invalid data")
		}
		sources = append(sources, d)
	}
	var rows []any
	total := -1
	for _, src := range sources {
		for _, key := range []string{"list", "host"} {
			if v, exists := src[key]; exists {
				list, ok := v.([]any)
				if !ok || rows != nil {
					return nil, -1, errors.New("host/list: invalid collection")
				}
				rows = list
			}
		}
		for _, key := range []string{"count", "total", "page", "current_page"} {
			v, exists := src[key]
			if !exists {
				continue
			}
			n, err := strconv.Atoi(strOf(v))
			if err != nil || n < 0 {
				return nil, -1, fmt.Errorf("host/list: invalid %s", key)
			}
			if key == "page" || key == "current_page" {
				if n != page {
					return nil, -1, errors.New("host/list: wrong page")
				}
			} else {
				if total >= 0 && n != total {
					return nil, -1, errors.New("host/list: conflicting totals")
				}
				total = n
			}
		}
	}
	if rows == nil || len(rows) > hostPageSize {
		return nil, -1, errors.New("host/list: missing or oversized page")
	}
	return rows, total, nil
}

func (c *Client) listHosts(ctx context.Context) ([]map[string]any, bool, error) {
	var hosts []map[string]any
	seen := make(map[string]bool)
	total := -1
	for page := 1; page <= 200; page++ {
		q := url.Values{"page": {strconv.Itoa(page)}, "limit": {strconv.Itoa(hostPageSize)}}
		top, err := c.callFull(ctx, http.MethodGet, "/host/list", q)
		if err != nil {
			return nil, false, err
		}
		rows, n, err := hostPage(top, page)
		if err != nil {
			return nil, false, err
		}
		if page == 1 {
			total = n
		}
		if n != total || (total >= 0 && len(hosts)+len(rows) > total) {
			return nil, false, errors.New("host/list: inconsistent total")
		}
		for _, raw := range rows {
			row, ok := raw.(map[string]any)
			id := idStr(row["id"])
			num, err := strconv.ParseInt(id, 10, 64)
			if !ok || err != nil || num <= 0 || strconv.FormatInt(num, 10) != id || seen[id] {
				return nil, false, errors.New("host/list: invalid or duplicate host id")
			}
			seen[id] = true
			hosts = append(hosts, row)
		}
		if len(hosts) == total {
			return hosts, true, nil
		}
		if len(rows) == 0 {
			if total >= 0 {
				return nil, false, errors.New("host/list: truncated list")
			}
			// Even a final empty page cannot prove completeness without a total.
			return hosts, false, nil
		}
	}
	return nil, false, errors.New("host/list: page limit exceeded")
}

func (c *Client) ListHostIDs(ctx context.Context) (map[string]string, bool, error) {
	if !c.legacy() {
		return nil, false, ErrNotSupported
	}
	hosts, complete, err := c.listHosts(ctx)
	if err != nil {
		return nil, false, err
	}
	out := make(map[string]string, len(hosts))
	for _, h := range hosts {
		status, _ := firstNonNil(h["domainstatus"], h["status"]).(string)
		if strings.TrimSpace(status) == "" {
			complete = false
		}
		out[idStr(h["id"])] = strings.ToLower(strings.TrimSpace(status))
	}
	return out, complete, nil
}

func hostsForOrder(hosts []map[string]any, invID int64, hint string) []map[string]any {
	hint = normID(hint)
	var out []map[string]any
	for _, it := range hosts {
		if invID != 0 && anyInt(firstNonNil(it["invoice_id"], it["invoiceid"])) == invID {
			out = append(out, it)
			continue
		}
		if hint != "" && idStr(it["id"]) == hint {
			out = append(out, it)
		}
	}
	return out
}

func anyActive(hosts []map[string]any) bool {
	for _, it := range hosts {
		if strings.EqualFold(strOf(firstNonNil(it["domainstatus"], it["status"])), "active") {
			return true
		}
	}
	return false
}

type verifyKind int

const (
	verifyUnknown verifyKind = iota
	verifyOK
	verifyMismatch
)

func verifyProduct(mine []map[string]any, pid string) (verifyKind, string) {
	if len(mine) == 0 {
		return verifyUnknown, ""
	}
	pid = normID(pid)
	verdict := verifyUnknown
	for _, it := range mine {
		got := normID(idStr(firstNonNil(it["productid"], it["pid"], it["product_id"])))
		if got == "" {
			continue
		}
		if got != pid {
			return verifyMismatch, "pid " + got
		}
		verdict = verifyOK
	}
	return verdict, ""
}

func cartPos(resp map[string]any, pid string) int {
	pid = normID(pid)
	for _, src := range []map[string]any{resp, dataOf(resp)} {
		for _, k := range []string{"pos", "position", "cart_index", "index", "i"} {
			if n, ok := asIntOK(src[k]); ok && n >= 0 {
				return n
			}
		}
		for _, k := range []string{"cart_products", "cart", "products", "shop"} {
			arr, _ := src[k].([]any)
			for i := len(arr) - 1; i >= 0; i-- {
				it, _ := arr[i].(map[string]any)
				if it == nil {
					continue
				}
				if normID(idStr(firstNonNil(it["productid"], it["pid"], it["product_id"]))) == pid {
					return i
				}
			}
		}
	}
	return 0
}

func absorbGroups(top, prod map[string]any) map[string]any {
	if prod == nil {
		prod = map[string]any{}
	}
	if prod["config_groups"] != nil {
		return prod
	}
	d := dataOf(top)
	if g := firstNonNil(d["config_groups"], top["config_groups"]); g != nil {
		cloned := map[string]any{}
		for k, v := range prod {
			cloned[k] = v
		}
		cloned["config_groups"] = g
		return cloned
	}
	return prod
}

func (c *Client) legacyHost(ctx context.Context, hostID string) (*Host, error) {
	top, err := c.callFull(ctx, http.MethodGet, "/host/details", url.Values{"host_id": {hostID}})
	if err != nil {
		if is406(err) {
			return nil, fmt.Errorf("%w: %s", ErrHostGone, err.Error())
		}
		return nil, err
	}
	if statusFailed(top) {
		return nil, fmt.Errorf("host/details: %s", statusMsg(top))
	}
	d := dataOf(top)
	raw, _ := d["host_data"].(map[string]any)
	if raw == nil {
		raw, _ = d["host"].(map[string]any)
	}
	if raw == nil {
		return nil, fmt.Errorf("host/details: 没有 host_data")
	}
	if s, ok := raw["assignedips"].(string); ok {
		parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' })
		arr := []any{}
		for _, p := range parts {
			if p != "" {
				arr = append(arr, p)
			}
		}
		raw["assignedips"] = arr
	}
	b, _ := json.Marshal(raw)
	var z zHost
	if err := json.Unmarshal(b, &z); err != nil {
		return nil, err
	}
	if z.ID == "" {
		z.ID = flexStr(hostID)
	}
	if z.ProductID == "" {
		z.ProductID = flexStr(idStr(firstNonNil(raw["productid"], raw["pid"])))
	}
	h := hostFrom(z)
	h.DomainStatus = z.Domainstatus
	if h.StatusDesc == "" {
		h.StatusDesc = strOf(firstNonNil(raw["domainstatus_desc"], raw["domainstatusdesc"]))
	}
	if h.SuspendReason == "" {
		h.SuspendReason = strOf(firstNonNil(raw["suspendreason"], raw["suspend_reason"]))
	}
	h.HostType = strings.ToLower(strOf(firstNonNil(raw["type"], d["type"])))
	if actions, ok := moduleActions(raw); ok {
		h.Actions = actions
		h.ActionsSet = true
	} else if actions, ok = moduleActions(d); ok {
		h.Actions = actions
		h.ActionsSet = true
	}
	return h, nil
}

// canonicalOp maps a panel button id or label onto the id the console stores.
// Structural tokens such as type=default are not buttons. Other ids (security
// groups, ISO, boot order) are kept so the panel's own list is not trimmed.
func canonicalOp(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	switch low {
	case "default", "control", "console", "func", "function", "name", "type":
		return ""
	case "novnc":
		return "vnc"
	case "hardoff":
		return "hard_off"
	case "hardreboot":
		return "hard_reboot"
	case "crack", "crackpass", "repassword":
		return "crack_pass"
	case "rescue_system":
		return "rescue"
	}
	switch s {
	case "开机":
		return "on"
	case "关机":
		return "off"
	case "重启":
		return "reboot"
	case "硬关机", "强制关机", "断电":
		return "hard_off"
	case "硬重启", "强制重启":
		return "hard_reboot"
	case "重置密码", "破解密码":
		return "crack_pass"
	case "重装系统", "重装":
		return "reinstall"
	case "救援", "救援模式", "救援系统":
		return "rescue"
	}
	return low
}

func moduleActions(raw map[string]any) ([]string, bool) {
	if raw == nil {
		return nil, false
	}
	v, ok := raw["module_button"]
	if !ok || v == nil {
		return nil, false
	}
	mb, _ := v.(map[string]any)
	if mb == nil {
		return nil, true
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		op := canonicalOp(s)
		if op == "" || seen[op] {
			return
		}
		seen[op] = true
		out = append(out, op)
	}
	structural := map[string]bool{"control": true, "console": true, "func": true, "function": true, "name": true, "type": true}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case string:
			add(x)
		case []any:
			for _, item := range x {
				walk(item)
			}
		case map[string]any:
			// dcimcloud often lists buttons as top-level keys, or as objects
			// whose func/name is the operation. type=default is not an op.
			// When func is set, the name is a label for that same button.
			if fn := strOf(firstNonNil(x["func"], x["function"])); fn != "" {
				add(fn)
			} else if name := strOf(x["name"]); name != "" {
				add(name)
			}
			for k, item := range x {
				if !structural[strings.ToLower(k)] {
					add(k)
				}
				if structural[strings.ToLower(k)] && k != "control" && k != "console" {
					continue
				}
				walk(item)
			}
		}
	}
	walk(mb)
	return out, true
}

func (c *Client) legacyOSList(ctx context.Context, hostID string) ([]OS, error) {
	top, err := c.callFull(ctx, http.MethodGet, "/host/details", url.Values{"host_id": {hostID}})
	if err != nil {
		return nil, err
	}
	d := dataOf(top)
	raw, _ := d["cloud_os"].([]any)
	out := []OS{}
	for _, item := range raw {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		id := idStr(firstNonNil(m["id"], m["os_id"]))
		name := strOf(firstNonNil(m["name"], m["os_name"]))
		fam := strOf(firstNonNil(m["group_name"], m["group"]))
		if fam == "" {
			if f := strings.Fields(name); len(f) > 0 {
				fam = f[0]
			}
		}
		if id == "" {
			continue
		}
		out = append(out, OS{ID: id, Name: name, Family: fam, Version: name})
	}
	return out, nil
}

func hostFrom(z zHost) *Host {
	h := &Host{ID: string(z.ID), ProductID: string(z.ProductID), Name: z.ProductName, Hostname: z.Domain,
		Status: NormalizeStatus(z.Domainstatus), DomainStatus: z.Domainstatus, StatusDesc: z.DomainstatusDesc,
		SuspendReason: z.SuspendReason, PowerStatus: z.PowerStatus, IP: z.Dedicatedip, IPs: z.Assignedips,
		Username: z.Username, Password: z.Password, Port: z.Port, OS: z.OS, Cycle: z.Billingcycle,
		Amount: int64(z.Amount), IPCount: z.IPNum}
	if z.Nextduedate > 0 {
		t := time.Unix(int64(z.Nextduedate), 0)
		h.ExpiresAt = &t
	}
	for _, o := range z.ConfigOption {
		v := firstInt(string(o.Value))
		switch optionKind(0, o.Name) {
		case "cpu":
			h.CPU = v
		case "memory":
			h.MemoryMB = v
			if v > 0 && v < 128 {
				h.MemoryMB = v * 1024
			}
		case "bandwidth":
			h.Bandwidth = v
		case "disk":
			h.DataDiskGB = v
		case "sysdisk":
			h.DiskGB = v
		}
	}
	return h
}

func renewBody(hostID int64, cycle string) map[string]any {
	return map[string]any{
		"id": hostID, "hid": hostID, "hostid": hostID,
		"billingcycles": cycle, "billingcycle": cycle,
	}
}

func (c *Client) legacyRenew(ctx context.Context, hostID, cycle string) error {
	invID := anyInt(c.renewInvoice)
	if c.renewInvoice != "" && (invID <= 0 || strconv.FormatInt(invID, 10) != c.renewInvoice) {
		return ErrOrderMismatch
	}
	if invID == 0 {
		top, err := c.callFull(ctx, http.MethodPost, "/host/renew", renewBody(anyInt(hostID), cycle))
		if err != nil {
			return err
		}
		if statusFailed(top) {
			return fmt.Errorf("续费: %s", statusMsg(top))
		}
		d := dataOf(top)
		invID = anyInt(firstNonNil(top["invoiceid"], d["invoiceid"], d["invoice_id"]))
		if invID == 0 {
			return nil
		}
		if c.saveRenew != nil {
			if err := c.saveRenew(ctx, strconv.FormatInt(invID, 10)); err != nil {
				return fmt.Errorf("上游续费账单 #%d 已生成，但本地保存失败，已停止付款: %w", invID, err)
			}
		}
	}
	if c.markPaying != nil {
		if err := c.markPaying(ctx); err != nil {
			return err
		}
	}
	if _, err := c.legacyPay(ctx, strconv.FormatInt(invID, 10)); err != nil {
		return fmt.Errorf("续费账单 #%d 付款失败: %w", invID, err)
	}
	return nil
}

func (c *Client) legacyTerminate(context.Context, string) error {
	// The frontend API has no suspend, unsuspend or terminate. Deletion stays local.
	return nil
}

func (c *Client) dcim() bool { return c.opt("control", "") == "dcim" }

// routeDCIM picks the dedicated /dcim channel. 魔方云 (host type dcimcloud)
// stays on POST /provision/default even when the supplier default is DCIM.
func (c *Client) routeDCIM(ctx context.Context) bool {
	if IsDcimCloud(HostTypeOf(ctx)) {
		return false
	}
	return c.dcim()
}

func skipDCIMFallback(ctx context.Context) bool {
	return IsDcimCloud(HostTypeOf(ctx))
}

// TookDCIM reports that a cloud-channel 406 was retried on /dcim and succeeded.
func (c *Client) TookDCIM() bool { return c.usedDCIM }

func (c *Client) provision(ctx context.Context, hostID string, body map[string]any) (map[string]any, error) {
	body["id"] = anyInt(hostID)
	body["is_api"] = 1
	if c.routeDCIM(ctx) {
		if top, err, ok := c.dcimProvision(ctx, hostID, body); ok {
			return top, err
		}
	}
	top, err := c.callFull(ctx, http.MethodPost, "/provision/default", body)
	if err != nil {
		if is406(err) {
			nerr := c.notReady(ctx, hostID, err)
			if errors.Is(nerr, ErrHostGone) && !c.routeDCIM(ctx) && !skipDCIMFallback(ctx) {
				if alt, aerr, ok := c.dcimProvision(ctx, hostID, body); ok && aerr == nil {
					c.usedDCIM = true
					return alt, nil
				}
			}
			return nil, nerr
		}
		return nil, err
	}
	if statusFailed(top) {
		msg := statusMsg(top)
		if !c.routeDCIM(ctx) && !skipDCIMFallback(ctx) && (is406Msg(msg) || upstreamGone(msg)) {
			nerr := c.notReady(ctx, hostID, &APIError{Status: 406, Msg: msg})
			if errors.Is(nerr, ErrHostGone) {
				if alt, aerr, ok := c.dcimProvision(ctx, hostID, body); ok && aerr == nil {
					c.usedDCIM = true
					return alt, nil
				}
			}
			return top, nerr
		}
		return top, fmt.Errorf("%s", msg)
	}
	return top, nil
}

func is406Msg(msg string) bool {
	return strings.Contains(msg, "406") || strings.Contains(msg, "不能执行")
}

func upstreamGone(msg string) bool {
	s := strings.ToLower(msg)
	return strings.Contains(s, "406") || strings.Contains(msg, "不能执行")
}

func (c *Client) dcimProvision(ctx context.Context, hostID string, body map[string]any) (map[string]any, error, bool) {
	fn, _ := body["func"].(string)
	id := anyInt(hostID)
	switch fn {
	case "on", "off", "reboot":
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/"+fn, map[string]any{"id": id})
		if err != nil {
			return nil, err, true
		}
		if statusFailed(top) {
			return top, fmt.Errorf("%s", statusMsg(top)), true
		}
		return top, nil, true
	case "hard_off":
		return c.dcimProvision(ctx, hostID, map[string]any{"func": "off"})
	case "hard_reboot":
		return c.dcimProvision(ctx, hostID, map[string]any{"func": "reboot"})
	case "status":
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/status", map[string]any{"id": id})
		if err != nil {
			return nil, err, true
		}
		if statusFailed(top) {
			return top, fmt.Errorf("%s", statusMsg(top)), true
		}
		return top, nil, true
	case "vnc":
		top, err := c.callFull(ctx, http.MethodGet, "/dcim/novnc?id="+url.QueryEscape(hostID), nil)
		return top, err, true
	case "reinstall":
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/reinstall", map[string]any{
			"id": id, "os": body["os"], "password": body["password"], "port": 22, "action": 0, "part_type": 0,
		})
		if err != nil {
			return nil, err, true
		}
		if statusFailed(top) {
			return top, fmt.Errorf("%s", statusMsg(top)), true
		}
		return top, nil, true
	case "crack_pass":
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/crack_pass", map[string]any{"id": id, "password": body["password"]})
		if err != nil {
			return nil, err, true
		}
		if statusFailed(top) {
			return top, fmt.Errorf("%s", statusMsg(top)), true
		}
		return top, nil, true
	default:
		return nil, nil, false
	}
}

func (c *Client) legacyPower(ctx context.Context, hostID, action string) error {
	_, err := c.provision(ctx, hostID, map[string]any{"func": action})
	return err
}

func (c *Client) legacyPowerDetail(ctx context.Context, hostID string) (string, string, error) {
	top, err := c.provision(ctx, hostID, map[string]any{"func": "status"})
	if err != nil {
		return "", "", err
	}
	st, des := ParseProvisionPower(top["data"])
	if st == "" && des == "" {
		st, des = ParseProvisionPower(dataOf(top))
	}
	return st, des, nil
}

func (c *Client) legacyStatus(ctx context.Context, hostID string) (string, error) {
	st, des, err := c.legacyPowerDetail(ctx, hostID)
	if err != nil {
		return "", err
	}
	return MapUpstreamPower(st, des).Status, nil
}

func (c *Client) legacyReinstall(ctx context.Context, hostID, osID, password string) error {
	if c.routeDCIM(ctx) {
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/reinstall", map[string]any{
			"id": anyInt(hostID), "os": osID, "password": password, "port": 22, "action": 0, "part_type": 0,
		})
		if err != nil {
			return err
		}
		if statusFailed(top) {
			return fmt.Errorf("重装: %s", statusMsg(top))
		}
		return nil
	}
	_, err := c.provision(ctx, hostID, map[string]any{"func": "reinstall", "os": osID, "password": password, "port": 22})
	return err
}

func (c *Client) legacyResetPassword(ctx context.Context, hostID, password string) error {
	if c.routeDCIM(ctx) {
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/crack_pass", map[string]any{"id": anyInt(hostID), "password": password})
		if err != nil {
			return err
		}
		if statusFailed(top) {
			return fmt.Errorf("重置密码: %s", statusMsg(top))
		}
		return nil
	}
	_, err := c.provision(ctx, hostID, map[string]any{"func": "crack_pass", "password": password})
	return err
}

func (c *Client) legacyVNC(ctx context.Context, hostID string) (*VNCInfo, error) {
	if c.routeDCIM(ctx) {
		top, err := c.callFull(ctx, http.MethodGet, "/dcim/novnc?id="+url.QueryEscape(hostID), nil)
		if err != nil {
			return nil, err
		}
		d := dataOf(top)
		return c.vncInfo(strOf(firstNonNil(d["url"], top["url"])), ""), nil
	}
	top, err := c.provision(ctx, hostID, map[string]any{"func": "vnc"})
	if err != nil {
		return nil, err
	}
	d := dataOf(top)
	urlStr := strOf(firstNonNil(d["url"], top["url"]))
	if urlStr == "" {
		return nil, fmt.Errorf("上游未返回 VNC 地址")
	}
	return c.vncInfo(urlStr, ""), nil
}

func (c *Client) legacyRescue(ctx context.Context, hostID string, enable bool) error {
	if !enable {
		return fmt.Errorf("%w: 前台接口没有退出救援", ErrNotSupported)
	}
	if c.routeDCIM(ctx) {
		top, err := c.callFull(ctx, http.MethodPost, "/dcim/rescue", map[string]any{"id": anyInt(hostID), "system": 1})
		if err != nil {
			return err
		}
		if statusFailed(top) {
			return fmt.Errorf("救援: %s", statusMsg(top))
		}
		return nil
	}
	_, err := c.provision(ctx, hostID, map[string]any{"func": "rescue"})
	return err
}

// chartSeries accepts the documented flat list and the live shape list[series][points].
// Memory with two series is total then used (HIMYSITE); the result is a percent.
// Disk series are read then write. Flow series are in then out.
// The unit is the one the console should print. At most 240 points are returned.
func chartSeries(metric, unit string, raw json.RawMessage) ([]MetricPoint, string) {
	raw = bytesTrim(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, displayUnit(metric, unit, false)
	}
	var nested [][]map[string]any
	if json.Unmarshal(raw, &nested) == nil && len(nested) > 0 {
		pts, converted := combineSeries(metric, unit, nested)
		return thinPoints(pts, 240), displayUnit(metric, unit, converted)
	}
	var flat []map[string]any
	json.Unmarshal(raw, &flat)
	return thinPoints(chartPoints(metric, flat), 240), displayUnit(metric, unit, false)
}

func combineSeries(metric, unit string, nested [][]map[string]any) ([]MetricPoint, bool) {
	if metric == "memory" && len(nested) >= 2 && !strings.Contains(unit, "%") {
		total := chartPoints("memory", nested[0])
		used := chartPoints("memory", nested[1])
		usedAt := map[int64]float64{}
		for _, p := range used {
			usedAt[p.T] = p.V["memory"]
		}
		for i := range total {
			tot := total[i].V["memory"]
			u := usedAt[total[i].T]
			if total[i].T == 0 && i < len(used) {
				u = used[i].V["memory"]
			}
			pct := 0.0
			if tot > 0 {
				pct = math.Round(u/tot*1000) / 10
			}
			total[i].V = map[string]float64{"memory": pct}
		}
		return total, true
	}
	points := chartPoints(metric, nested[0])
	if len(nested) < 2 || metric == "memory" || metric == "cpu" {
		return points, false
	}
	second, key := "write", "write"
	if metric == "net" {
		second, key = "out", "out"
	}
	extra := chartPoints(second, nested[1])
	byTime := len(points) > 0
	for _, p := range points {
		if p.T == 0 {
			byTime = false
			break
		}
	}
	if byTime {
		at := map[int64]float64{}
		for _, p := range extra {
			if v, ok := p.V[key]; ok {
				at[p.T] = v
			}
		}
		for i := range points {
			if v, ok := at[points[i].T]; ok {
				points[i].V[key] = v
			}
		}
		return points, false
	}
	for i := range points {
		if i < len(extra) {
			if v, ok := extra[i].V[key]; ok {
				points[i].V[key] = v
			}
		}
	}
	return points, false
}

func displayUnit(metric, raw string, memoryPercent bool) string {
	if metric == "cpu" || metric == "memory" && (memoryPercent || strings.TrimSpace(raw) == "" || strings.Contains(raw, "%")) {
		return "%"
	}
	u := strings.TrimSpace(raw)
	if u != "" {
		return u
	}
	switch metric {
	case "disk":
		return "KB/s"
	case "net":
		return "Mbps"
	case "memory":
		return "%"
	}
	return ""
}

func thinPoints(pts []MetricPoint, max int) []MetricPoint {
	if max < 2 || len(pts) <= max {
		return pts
	}
	out := make([]MetricPoint, 0, max)
	step := float64(len(pts)-1) / float64(max-1)
	last := -1
	for i := 0; i < max; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx == last {
			continue
		}
		last = idx
		out = append(out, pts[idx])
	}
	return out
}

func (c *Client) legacyAddon(ctx context.Context, hostID, kind string, qty int) error {
	var page struct {
		Host []struct {
			ID         flexStr `json:"id"`
			Name       string  `json:"option_name"`
			Type       int     `json:"option_type"`
			Qty        int     `json:"qty"`
			QtyMinimum int     `json:"qty_minimum"`
		} `json:"host"`
	}
	if _, err := c.call(ctx, http.MethodGet, "/upgrade/upgrade_config_page", url.Values{"hid": {hostID}}, &page); err != nil {
		return err
	}
	var id string
	cur, min := 0, 0
	for _, o := range page.Host {
		if upgradeMatch(kind, o.Type, o.Name) {
			id, cur, min = string(o.ID), o.Qty, o.QtyMinimum
			break
		}
	}
	if id == "" {
		return fmt.Errorf("上游没有可升降级的%s配置项", kind)
	}
	next := cur + qty
	if next < min {
		next = min
	}
	if _, err := c.call(ctx, http.MethodPost, "/upgrade/upgrade_config_post", url.Values{"hid": {hostID}, "configoption[" + id + "]": {strconv.Itoa(next)}}, nil); err != nil {
		return err
	}
	env, err := c.call(ctx, http.MethodPost, "/upgrade/checkout_config_upgrade", url.Values{"hid": {hostID}}, nil)
	if err != nil {
		return err
	}
	return c.payInvoiceFrom(ctx, env)
}

type listedHost struct {
	ID       flexStr `json:"id"`
	Domain   string  `json:"domain"`
	Hostname string  `json:"hostname"`
}

func parseHostList(raw json.RawMessage) []listedHost {
	raw = bytesTrim(raw)
	if len(raw) == 0 {
		return nil
	}
	var wrap struct {
		Host json.RawMessage `json:"host"`
		List json.RawMessage `json:"list"`
	}
	json.Unmarshal(raw, &wrap)
	body := bytesTrim(wrap.List)
	if len(body) == 0 {
		body = bytesTrim(wrap.Host)
	}
	if len(body) == 0 {
		body = raw
	}
	if body[0] == '[' {
		var xs []listedHost
		json.Unmarshal(body, &xs)
		return xs
	}
	var one listedHost
	json.Unmarshal(body, &one)
	if one.ID != "" {
		return []listedHost{one}
	}
	return nil
}

func bytesTrim(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\n' || b[0] == '\t') {
		b = b[1:]
	}
	return b
}

func strOf(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case nil:
		return ""
	default:
		s := strings.TrimSpace(fmt.Sprint(x))
		if s == "<nil>" {
			return ""
		}
		return s
	}
}

func idStr(v any) string { return normID(strOf(v)) }

func normID(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "#"))
	if i := strings.IndexByte(s, '.'); i > 0 && s[i+1:] == "0" {
		s = s[:i]
	}
	return s
}

func anyInt(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(normID(x), 10, 64)
		return n
	default:
		n, _ := strconv.ParseInt(normID(strOf(v)), 10, 64)
		return n
	}
}

func intOf(v any) int { return int(anyInt(v)) }

func asIntOK(v any) (int, bool) {
	if v == nil {
		return 0, false
	}
	return int(anyInt(v)), true
}

func firstNonNil(vals ...any) any {
	for _, v := range vals {
		if v != nil && strOf(v) != "" {
			return v
		}
	}
	return nil
}

func firstHostID(v any) string {
	switch x := v.(type) {
	case []any:
		if len(x) > 0 {
			return idStr(x[0])
		}
	case nil:
		return ""
	default:
		return idStr(x)
	}
	return ""
}

func yuanToCents(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x*100 + 0.5)
	case json.Number:
		f, _ := x.Float64()
		return int64(f*100 + 0.5)
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(x), "元"))
		f, _ := strconv.ParseFloat(s, 64)
		return int64(f*100 + 0.5)
	default:
		f, _ := strconv.ParseFloat(strOf(v), 64)
		return int64(f*100 + 0.5)
	}
}
