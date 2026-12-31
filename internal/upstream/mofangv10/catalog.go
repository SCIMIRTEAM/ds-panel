package mofangv10

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

const (
	ModuleCommon      = "idcsmart_common"
	ModuleFinance     = "remf_finance_common"
	ModuleFinanceDCIM = "remf_finance_dcim"
	ModuleCloud       = "mf_cloud"
)

var (
	errInvalidAmount    = errors.New("V10 金额缺失或无效")
	errDurationMismatch = errors.New("V10 询价时长与周期不符")
	errInvalidQuoteReq  = errors.New("V10 询价参数无效")

	unsignedDecimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	zeroDecimal     = regexp.MustCompile(`^0+(\.0+)?$`)

	specCPU       = regexp.MustCompile(`(?i)(?:cpu|处理器|核心)\s*[:：]?\s*(\d+)|(\d+)\s*(?:核|v?cpu)`)
	specMem       = regexp.MustCompile(`(?i)(?:内存|memory|ram)\s*[:：]?\s*(\d+)\s*([gmt]?)`)
	specDisk      = regexp.MustCompile(`(?i)(?:硬盘|系统盘|磁盘|disk|存储|ssd)\s*[:：]?\s*(\d+)\s*([gt]?)`)
	specBandwidth = regexp.MustCompile(`(?i)(?:带宽|频宽|bandwidth|网络)\s*[:：]?\s*(\d+)\s*([gm]?)`)
	specIPs       = regexp.MustCompile(`(?i)(?:ipv4|独立ip|ip地址|ip)\s*[:：]?\s*(\d+)|(\d+)\s*个?\s*(?:独立)?ip`)
	specRegion    = regexp.MustCompile(`(?i)(?:地区|地域|区域|机房|节点|region)\s*[:：]?\s*([^\s,，;；|]+)`)
)

// parseCentsSigned converts a decimal yuan string to minor units (cents)
// without floating-point rounding loss.
func parseCentsSigned(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errInvalidAmount
	}
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	if !unsignedDecimal.MatchString(s) {
		return 0, errInvalidAmount
	}
	whole, frac, _ := strings.Cut(s, ".")
	whole = strings.TrimLeft(whole, "0")
	if whole == "" {
		whole = "0"
	}
	if len(whole) > 18 {
		return 0, errInvalidAmount
	}
	frac += "000"
	value, err := strconv.ParseInt(whole+frac[:2], 10, 64)
	if err != nil || value < 0 {
		return 0, errInvalidAmount
	}
	if frac[2] >= '5' {
		if value == math.MaxInt64 {
			return 0, errInvalidAmount
		}
		value++
	}
	if neg {
		value = -value
	}
	return value, nil
}

func parseCents(raw string) (int64, error) {
	v, err := parseCentsSigned(raw)
	if err != nil || v < 0 {
		return 0, errInvalidAmount
	}
	return v, nil
}

func parseMinor(raw string) (string, bool) {
	v, err := parseCents(raw)
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(v, 10), true
}

func cycleMonths(cycle string) int {
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case "month", "monthly":
		return 1
	case "quarter", "quarterly":
		return 3
	case "semiannually", "halfyear":
		return 6
	case "year", "annually", "yearly":
		return 12
	}
	return 0
}

// MatchesDuration validates an upstream duration in seconds against a billing
// cycle using the 28-31 days/month rule. A zero duration means omitted.
func MatchesDuration(cycle string, seconds int) bool {
	m := cycleMonths(cycle)
	if m == 0 || seconds < 0 {
		return false
	}
	return seconds == 0 || (seconds >= m*28*86400 && seconds <= m*31*86400)
}

func monthsFromUnit(n int, unit string) int {
	if n <= 0 {
		return 0
	}
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "month", "monthly", "月":
		return n
	case "year", "yearly", "年":
		return n * 12
	}
	return 0
}

func canonicalCycle(name string, num int, unit string) string {
	if c := mofang.Cycle(name); c != "" {
		return c
	}
	switch monthsFromUnit(num, unit) {
	case 1:
		return "month"
	case 3:
		return "quarter"
	case 12:
		return "year"
	}
	return ""
}

func joinGroup(first, second string) string {
	first = strings.TrimSpace(first)
	second = strings.TrimSpace(second)
	switch {
	case first != "" && second != "":
		return first + " / " + second
	case second != "":
		return second
	default:
		return first
	}
}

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
			return nil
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
		firstName := parent.Str("name", "group_name")
		if len(groups) == 0 {
			if id := parent.Str("id"); id != "" {
				names[id] = firstName
			}
			continue
		}
		for _, row := range groups {
			g := mofang.Obj(row)
			if id := g.Str("id"); id != "" {
				names[id] = joinGroup(firstName, g.Str("name", "group_name"))
			}
		}
	}
	return names, nil
}

type stockState struct {
	hidden       bool
	stockControl bool
	qty          int
}

func hasAnyKey(o mofang.Object, keys ...string) bool {
	if o == nil {
		return false
	}
	for _, k := range keys {
		if _, ok := o[k]; ok && o[k] != nil {
			return true
		}
	}
	return false
}

func (st *stockState) apply(o mofang.Object) {
	if o == nil {
		return
	}
	if hasAnyKey(o, "hidden", "is_hidden") {
		st.hidden = o.Flag("hidden", "is_hidden")
	}
	if hasAnyKey(o, "stock_control") {
		st.stockControl = o.Flag("stock_control")
	}
	if hasAnyKey(o, "qty", "stock") {
		st.qty = o.Int("qty", "stock")
	}
}

func (st stockState) stock() int {
	if st.hidden {
		return 0
	}
	if !st.stockControl {
		return -1
	}
	return max(0, st.qty)
}

func productModule(o mofang.Object) string {
	if o == nil {
		return ""
	}
	for _, candidate := range []mofang.Object{o, mofang.Obj(o["product"])} {
		if m := strings.TrimSpace(candidate.Str("module", "module_name", "server_module")); m != "" {
			return m
		}
		if m := strings.TrimSpace(mofang.Obj(candidate["module"]).Str("name", "module")); m != "" {
			return m
		}
	}
	return ""
}

func (a *Adapter) ListCatalog(ctx context.Context, ref upstream.AccountRef) ([]upstream.CatalogItem, error) {
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return nil, err
	}
	names, _ := groupNames(ctx, s)
	if names == nil {
		names = map[string]string{}
	}

	products := []mofang.Object{}
	seen := map[string]bool{}
	// Paginate all products without group id filter so ungrouped products are included too.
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
		if rows == nil || count > mofang.Limit {
			return nil, mofang.ErrResponse
		}
		before := len(seen)
		for _, row := range rows {
			p := mofang.Obj(row)
			id := p.Str("id", "product_id")
			if !mofang.ValidID(id) {
				return nil, mofang.ErrResponse
			}
			if seen[id] {
				continue
			}
			if len(products) >= mofang.Limit {
				return nil, mofang.ErrResponse
			}
			seen[id] = true
			products = append(products, p)
		}
		if len(rows) == 0 || (count > 0 && len(seen) >= count) || (count == 0 && len(rows) < 100) || len(products) >= mofang.Limit {
			break
		}
		if before == len(seen) {
			return nil, mofang.ErrResponse
		}
	}

	items := make([]upstream.CatalogItem, len(products))
	budget := 35 * time.Second
	if end, ok := ctx.Deadline(); ok {
		budget = min(budget, time.Until(end)-2*time.Second)
	}
	optional, cancel := context.WithTimeout(ctx, max(time.Second, budget))
	defer cancel()

	err = mofang.Parallel(ctx, len(products), func(ctx context.Context, i int) error {
		row := products[i]
		id := row.Str("id", "product_id")
		item := upstream.CatalogItem{
			RemoteSKU: id,
			Costs:     map[string]string{},
			Stock:     -1,
		}
		var st stockState
		applyBasicFields(&item, row, names)
		st.apply(row)
		extractPrices(item.Costs, row)
		extractSpecs(&item, item.Description)

		module := ""
		if optional.Err() == nil {
			if detailRes, err := s.Get(optional, "/product/"+id, nil); err == nil {
				detailData := detailRes.Data()
				prod := mofang.Obj(detailData["product"])
				hasNested := prod != nil
				if !hasNested {
					prod = detailData
				}
				did := prod.Str("id", "product_id")
				if did == "" || did == id {
					applyBasicFields(&item, prod, names)
					st.apply(prod)
					extractPrices(item.Costs, prod)
					if hasNested {
						extractPrices(item.Costs, detailData)
					}
					extractSpecs(&item, item.Description)
					module = productModule(prod)
					if module == "" {
						module = strings.TrimSpace(prod.Str("res_module"))
					}
				}
			}
		}
		if module == "" {
			module = strings.TrimSpace(row.Str("res_module"))
		}
		if module == "" {
			module = productModule(row)
		}

		if optional.Err() == nil {
			if stockRes, err := s.Get(optional, "/product/"+id+"/stock", nil); err == nil {
				data := stockRes.Data()
				st.apply(data)
				if prod := mofang.Obj(data["product"]); prod != nil {
					st.apply(prod)
				}
			}
		}
		item.Stock = st.stock()

		if optional.Err() == nil && !st.hidden {
			switch module {
			case ModuleCommon:
				enrichCommon(optional, s, id, &item)
			case ModuleFinance, ModuleFinanceDCIM:
				enrichFinance(optional, s, id, &item)
			case ModuleCloud:
				enrichCloud(optional, s, id, &item)
			default:
				probeConfigOptionHTMLSafe(optional, s, id)
			}
		}

		if item.Name == "" {
			return mofang.ErrResponse
		}
		item.Available = !st.hidden && item.Stock != 0 && len(item.Costs) > 0
		items[i] = item
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

func applyBasicFields(item *upstream.CatalogItem, p mofang.Object, names map[string]string) {
	if p == nil {
		return
	}
	if item.Name == "" {
		item.Name = mofang.Clean(p.Str("name", "product_name"), 96)
	}
	if item.Description == "" {
		item.Description = mofang.Clean(p.Str("description", "desc", "product_description"), 2048)
	}
	if item.Group == "" {
		gid := p.Str("product_group_id", "product_group_id_second", "product_group_second_id", "group_id", "gid")
		group := names[gid]
		if group == "" {
			group = joinGroup(p.Str("product_group_name_first"), p.Str("product_group_name_second"))
		}
		if group == "" {
			group = p.Str("group_name", "product_group_name")
		}
		item.Group = mofang.Clean(group, 64)
	}
	if item.Region == "" {
		item.Region = mofang.Clean(p.Str("region", "area", "location"), 96)
	}
	for k, dest := range map[string]*int{
		"cpu":       &item.CPU,
		"memory_mb": &item.MemoryMB,
		"disk_gb":   &item.DiskGB,
		"bandwidth": &item.BandwidthMbps,
		"ip_count":  &item.IPCount,
	} {
		if *dest == 0 {
			if n := p.Int(k); n > 0 {
				*dest = n
			}
		}
	}
}

func addSystem(item *upstream.CatalogItem, name string) {
	name = mofang.Clean(name, 96)
	if name != "" && len(item.Systems) < 100 && !slices.Contains(item.Systems, name) {
		item.Systems = append(item.Systems, name)
	}
}

func isFreeOption(o mofang.Object) bool {
	if o == nil {
		return false
	}
	if o.Flag("hidden") {
		return false
	}
	if c := strings.TrimSpace(o.Str("charge")); c != "" && !zeroDecimal.MatchString(c) {
		return false
	}
	if m := strings.TrimSpace(o.Str("is_market")); m != "" && !zeroDecimal.MatchString(m) {
		return false
	}
	for _, k := range []string{"price", "pricing"} {
		if p := strings.TrimSpace(o.Str(k)); p != "" && !zeroDecimal.MatchString(p) {
			return false
		}
	}
	return true
}

func isOSOptionName(name string) bool {
	clean := strings.ToLower(strings.TrimSpace(name))
	compact := strings.NewReplacer("_", "", "-", "", " ", "").Replace(clean)
	switch compact {
	case "image", "imageid", "osimage", "osimageid", "operatingsystemid", "os", "osid", "osgroup", "operatingsystem", "systemimage", "操作系统", "系统镜像", "镜像", "系统版本", "系统镜像版本", "系统":
		return true
	}
	return strings.Contains(name, "操作系统") || strings.Contains(name, "镜像")
}

func enrichCommon(ctx context.Context, s *mofang.Session, id string, item *upstream.CatalogItem) {
	res, err := s.Get(ctx, "/idcsmart_common/product/"+id+"/configoption", nil)
	if err != nil {
		return
	}
	d := res.Data()
	if d == nil {
		return
	}
	// Structured cycles map: {"monthly": "12.34", ...}
	if cycles := mofang.Obj(d["cycles"]); cycles != nil {
		for k, v := range cycles {
			if c := mofang.Cycle(k); c != "" {
				if amt, ok := parseMinor(mofang.Text(v)); ok {
					item.Costs[c] = amt
				}
			}
		}
	}
	// Custom cycles: [{id, name, cycle_time, cycle_unit, amount, cycle_amount}]
	for _, row := range d.Rows("custom_cycles", "billing_cycles") {
		o := mofang.Obj(row)
		if o == nil {
			continue
		}
		c := canonicalCycle(
			o.Str("billing_cycle", "billingcycle", "cycle", "name"),
			o.Int("cycle_time", "duration", "num"),
			o.Str("cycle_unit", "duration_unit", "unit"),
		)
		if c == "" {
			continue
		}
		if amt, ok := parseMinor(o.Str("cycle_amount", "amount", "price", "sale_price")); ok {
			item.Costs[c] = amt
		}
	}
	// Config options: extract OS sub-options and specs.
	for _, row := range d.Rows("configoptions") {
		o := mofang.Obj(row)
		if o == nil {
			continue
		}
		optName := o.Str("option_name", "name")
		if isOSOptionName(optName) {
			for _, sub := range o.Rows("subs", "sub") {
				so := mofang.Obj(sub)
				if isFreeOption(so) {
					addSystem(item, so.Str("option_name", "name"))
				}
			}
			continue
		}
		if subs := o.Rows("subs", "sub"); len(subs) > 0 {
			extractSpecs(item, optName+" "+mofang.Obj(subs[0]).Str("option_name", "name"))
		}
	}
	for _, row := range d.Rows("images", "os_list") {
		if o := mofang.Obj(row); o != nil {
			addSystem(item, o.Str("name", "image_name", "os_name"))
		} else {
			addSystem(item, mofang.Text(row))
		}
	}
}

func enrichFinance(ctx context.Context, s *mofang.Session, id string, item *upstream.CatalogItem) {
	res, err := s.Get(ctx, "/product/"+id+"/remf_finance_common/order_page", nil)
	if err != nil {
		return
	}
	// Proxy order_page may return product/option either under data or at top level.
	d := res.Data()
	if d == nil || (d["product"] == nil && d["option"] == nil && (res["product"] != nil || res["option"] != nil)) {
		d = res
	}
	extractPrices(item.Costs, d)
	if prod := mofang.Obj(d["product"]); prod != nil {
		extractPrices(item.Costs, prod)
		for _, row := range prod.Rows("cycle", "cycles") {
			o := mofang.Obj(row)
			if o == nil {
				continue
			}
			c := canonicalCycle(o.Str("billingcycle", "billing_cycle", "billingcycle_zh", "name"), 0, "")
			if c == "" {
				continue
			}
			if amt, ok := parseMinor(o.Str("price", "sale_price", "product_price", "amount")); ok {
				item.Costs[c] = amt
			}
		}
	}
	for _, row := range d.Rows("option", "options") {
		o := mofang.Obj(row)
		if o == nil {
			continue
		}
		optType := o.Int("option_type")
		optName := o.Str("option_name", "name")
		if optType == 5 {
			extractFinanceImages(item, o["sub"])
			continue
		}
		if isOSOptionName(optName) {
			for _, sub := range o.Rows("sub") {
				so := mofang.Obj(sub)
				if isFreeOption(so) {
					addSystem(item, so.Str("version", "option_name", "name"))
				}
			}
			continue
		}
		if subs := o.Rows("sub"); len(subs) > 0 {
			extractSpecs(item, optName+" "+mofang.Obj(subs[0]).Str("option_name", "name"))
		}
	}
}

func extractFinanceImages(item *upstream.CatalogItem, raw any) {
	if families := mofang.Obj(raw); families != nil {
		keys := make([]string, 0, len(families))
		for k := range families {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, fam := range keys {
			fo := mofang.Obj(families[fam])
			for _, child := range fo.Rows("child", "children", "list") {
				co := mofang.Obj(child)
				if isFreeOption(co) {
					addSystem(item, co.Str("version", "option_name", "name"))
				}
			}
		}
		return
	}
	if list, ok := raw.([]any); ok {
		for _, row := range list {
			co := mofang.Obj(row)
			if isFreeOption(co) {
				addSystem(item, co.Str("version", "option_name", "name"))
			}
		}
	}
}

func enrichCloud(ctx context.Context, s *mofang.Session, id string, item *upstream.CatalogItem) {
	if imgRes, err := s.Get(ctx, "/product/"+id+"/mf_cloud/image", nil); err == nil {
		for _, groupRow := range imgRes.Rows("list", "images") {
			goObj := mofang.Obj(groupRow)
			if goObj == nil {
				continue
			}
			images := goObj.Rows("image", "images", "list")
			if len(images) == 0 && goObj.Str("name") != "" {
				if isFreeOption(goObj) {
					addSystem(item, goObj.Str("name", "image_name"))
				}
				continue
			}
			for _, imRow := range images {
				im := mofang.Obj(imRow)
				if isFreeOption(im) {
					addSystem(item, im.Str("name", "image_name"))
				}
			}
		}
	}

	durRes, err := s.Post(ctx, "/product/"+id+"/mf_cloud/duration", mofang.Object{"id": json.Number(id)})
	if errors.Is(err, mofang.ErrMissing) || errors.Is(err, mofang.ErrResponse) {
		durRes, err = s.Get(ctx, "/product/"+id+"/mf_cloud/duration", nil)
	}
	if err != nil {
		return
	}
	for _, row := range durRes.Rows("list", "durations", "duration") {
		o := mofang.Obj(row)
		if o == nil {
			continue
		}
		c := canonicalCycle(o.Str("name", "billing_cycle", "cycle"), o.Int("num", "duration"), o.Str("unit", "duration_unit"))
		if c == "" {
			continue
		}
		if amt, ok := parseMinor(o.Str("price", "sale_price", "product_price", "amount")); ok {
			item.Costs[c] = amt
		}
	}
}

// probeConfigOptionHTMLSafe calls GET /product/{id}/config_option for unknown
// modules and explicitly discards HTML data.content (or raw HTML responses)
// without parsing it as structured config or failing the catalog.
func probeConfigOptionHTMLSafe(ctx context.Context, s *mofang.Session, id string) {
	res, err := s.Get(ctx, "/product/"+id+"/config_option", nil)
	if err != nil {
		return
	}
	// GET /product/{id}/config_option only returns module-rendered HTML in
	// data.content; never treat it as structured pricing or OS options.
	_ = res.Data().Str("content")
}

func extractPrices(costs map[string]string, o mofang.Object) {
	if o == nil {
		return
	}
	// Single-cycle + price pair on list/detail rows.
	if c := canonicalCycle(o.Str("billingcycle", "billing_cycle", "cycle", "pay_cycle", "price_cycle"), o.Int("duration", "num"), o.Str("duration_unit", "unit")); c != "" {
		for _, key := range []string{"product_price", "sale_price", "price", "amount", "base_price"} {
			if amt, ok := parseMinor(o.Str(key)); ok {
				costs[c] = amt
				break
			}
		}
	}
	// Direct cycle keys: monthly/quarterly/annually/yearly.
	for k, v := range o {
		if c := mofang.Cycle(k); c != "" {
			raw := mofang.Text(v)
			if raw == "" {
				raw = mofang.Obj(v).Str("price", "sale_price", "product_price", "amount")
			}
			if amt, ok := parseMinor(raw); ok {
				costs[c] = amt
			}
		}
	}
	// Nested price arrays or maps.
	for _, key := range []string{"prices", "pricing", "product_pricings", "billing_cycles", "cycles", "durations", "price_list"} {
		switch nested := o[key].(type) {
		case []any:
			for _, row := range nested {
				extractPrices(costs, mofang.Obj(row))
			}
		case map[string]any:
			extractPrices(costs, mofang.Object(nested))
		}
	}
}

func extractSpecs(item *upstream.CatalogItem, s string) {
	if s == "" {
		return
	}
	for _, pair := range []struct {
		re   *regexp.Regexp
		dest *int
	}{{specCPU, &item.CPU}, {specMem, &item.MemoryMB}, {specDisk, &item.DiskGB}, {specBandwidth, &item.BandwidthMbps}, {specIPs, &item.IPCount}} {
		if *pair.dest != 0 {
			continue
		}
		m := pair.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		val := m[1]
		unit := ""
		if val == "" && len(m) > 2 {
			val = m[2]
		} else if len(m) > 2 {
			unit = strings.ToLower(m[2])
		}
		n, _ := strconv.Atoi(val)
		if pair.re == specMem && (unit == "g" || (unit == "" && n < 512)) || pair.re == specDisk && unit == "t" {
			n *= 1024
		}
		if pair.re == specBandwidth && unit == "g" {
			n *= 1000
		}
		if n > 0 && n <= 2147483647 {
			*pair.dest = n
		}
	}
	if item.Region == "" {
		if m := specRegion.FindStringSubmatch(s); m != nil {
			item.Region = mofang.Clean(m[1], 96)
		}
	}
}

type QuoteRequest struct {
	AccountID     string
	ProductID     string
	Cycle         string         // local cycle for duration validation ("month", "quarter", "year", etc.)
	UpstreamCycle string         // upstream cycle identifier (defaults from Cycle if empty)
	ConfigOption  map[string]any // idcsmart_common / generic configoption map
	ConfigOptions map[string]any // optional full config_options override (e.g. mf_cloud)
}

type Quote struct {
	Price      int64 // minor currency units (cents)
	RenewPrice int64 // minor currency units (cents), defaults to Price when omitted
	Duration   int   // seconds
}

// Quote queries POST /console/v1/product/{id}/config_option and validates price,
// renew_price, and duration (28-31 days per month).
func (a *Adapter) Quote(ctx context.Context, req QuoteRequest) (Quote, error) {
	if !mofang.ValidID(req.ProductID) {
		return Quote{}, errInvalidQuoteReq
	}
	var configOptions mofang.Object
	if req.ConfigOptions != nil {
		configOptions = mofang.Object(req.ConfigOptions)
	} else {
		upCycle := strings.TrimSpace(req.UpstreamCycle)
		if upCycle == "" {
			upCycle = defaultUpstreamCycle(req.Cycle)
		}
		if upCycle == "" {
			return Quote{}, errInvalidQuoteReq
		}
		opts := req.ConfigOption
		if opts == nil {
			opts = map[string]any{}
		}
		var cycleVal any = upCycle
		if mofang.ValidID(upCycle) {
			cycleVal = json.Number(upCycle)
		}
		configOptions = mofang.Object{
			"configoption": opts,
			"cycle":        cycleVal,
		}
	}
	s, err := a.Open(ctx, req.AccountID)
	if err != nil {
		return Quote{}, err
	}
	res, err := s.Post(ctx, "/product/"+req.ProductID+"/config_option", mofang.Object{
		"qty":            1,
		"config_options": configOptions,
	})
	if err != nil {
		return Quote{}, err
	}
	d := res.Data()
	price, err := parseCents(d.Str("price"))
	if err != nil {
		return Quote{}, err
	}
	renew := price
	if rawRenew := d.Str("renew_price"); rawRenew != "" {
		renew, err = parseCents(rawRenew)
		if err != nil {
			return Quote{}, err
		}
	}
	duration := d.Int("duration")
	if req.Cycle != "" && !MatchesDuration(req.Cycle, duration) {
		return Quote{}, errDurationMismatch
	}
	return Quote{Price: price, RenewPrice: renew, Duration: duration}, nil
}

type CommonCalculateRequest struct {
	AccountID           string
	ProductID           string
	ConfigOption        map[string]any
	CascadeConfigOption map[string]any
}

type CustomCycleQuote struct {
	ID     string
	Name   string
	Months int
	Price  int64 // minor currency units (cents)
}

type CommonCalculateResult struct {
	Cycles       map[string]int64
	CustomCycles []CustomCycleQuote
}

// CalculateCommon calls POST /console/v1/idcsmart_common/product/{id}/configoption/calculate
// to obtain standard and custom cycle prices for generic products.
func (a *Adapter) CalculateCommon(ctx context.Context, req CommonCalculateRequest) (CommonCalculateResult, error) {
	if !mofang.ValidID(req.ProductID) {
		return CommonCalculateResult{}, errInvalidQuoteReq
	}
	s, err := a.Open(ctx, req.AccountID)
	if err != nil {
		return CommonCalculateResult{}, err
	}
	opts := req.ConfigOption
	if opts == nil {
		opts = map[string]any{}
	}
	body := mofang.Object{"configoption": opts}
	if len(req.CascadeConfigOption) > 0 {
		body["cascade_configoption"] = req.CascadeConfigOption
	}
	res, err := s.Post(ctx, "/idcsmart_common/product/"+req.ProductID+"/configoption/calculate", body)
	if err != nil {
		return CommonCalculateResult{}, err
	}
	d := res.Data()
	out := CommonCalculateResult{Cycles: map[string]int64{}}
	if cycles := mofang.Obj(d["cycles"]); cycles != nil {
		for k, v := range cycles {
			raw := mofang.Text(v)
			if raw == "" {
				continue
			}
			amt, err := parseCents(raw)
			if err != nil {
				return CommonCalculateResult{}, err
			}
			out.Cycles[k] = amt
		}
	}
	for _, row := range d.Rows("custom_cycles") {
		o := mofang.Obj(row)
		if o == nil {
			continue
		}
		id := o.Str("id")
		if !mofang.ValidID(id) {
			continue
		}
		rawAmt := o.Str("cycle_amount", "amount", "price")
		if rawAmt == "" {
			continue
		}
		amt, err := parseCents(rawAmt)
		if err != nil {
			return CommonCalculateResult{}, err
		}
		out.CustomCycles = append(out.CustomCycles, CustomCycleQuote{
			ID:     id,
			Name:   o.Str("name"),
			Months: monthsFromUnit(o.Int("cycle_time"), o.Str("cycle_unit")),
			Price:  amt,
		})
	}
	return out, nil
}

func (a *Adapter) TestCatalog(ctx context.Context, ref upstream.AccountRef) (upstream.CatalogOverview, error) {
	items, err := a.ListCatalog(ctx, ref)
	if err != nil {
		return upstream.CatalogOverview{}, mofang.WrapStageError(upstream.StageGroups, err)
	}
	groups := map[string]bool{}
	for _, item := range items {
		if item.Group != "" {
			groups[item.Group] = true
		}
	}
	return upstream.CatalogOverview{Groups: len(groups), Products: len(items)}, nil
}
