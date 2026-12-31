package mofang

import (
	"context"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"ds-panel/internal/upstream"
)

const Limit = 1000

var validID = regexp.MustCompile("^[1-9][0-9]{0,18}$")

func ValidID(id string) bool { return validID.MatchString(id) }

// Parallel preserves order by assigning each worker distinct output indexes.
func Parallel(ctx context.Context, n int, fn func(context.Context, int) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	workers := min(5, n)
	for w := range workers {
		wg.Go(func() {
			for i := w; i < n && ctx.Err() == nil; i += workers {
				if err := fn(ctx, i); err != nil {
					once.Do(func() { first = err; cancel() })
					return
				}
			}
		})
	}
	wg.Wait()
	if first != nil {
		return first
	}
	return ctx.Err()
}

type Product struct {
	Fields Object
	Group  string
}

// Complete the required listing first. Optional enrichment has a separate
// budget, leaving time for snapshot validation and persistence.
func Catalog(ctx context.Context, products []Product, enrich func(context.Context, Object) Object) ([]upstream.CatalogItem, error) {
	seen := map[string]bool{}
	items := make([]upstream.CatalogItem, 0, len(products))
	rows := make([]Object, 0, len(products))
	for _, p := range products {
		id := p.Fields.Str("id", "product_id", "pid")
		if !ValidID(id) {
			return nil, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: ErrResponse}
		}
		if seen[id] {
			continue
		}
		if len(items) >= Limit {
			return nil, &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: ErrResponse}
		}
		seen[id] = true
		item := upstream.CatalogItem{RemoteSKU: id, Group: Clean(p.Group, 64), Costs: map[string]string{}, Stock: -1}
		rows = append(rows, p.Fields)
		items = append(items, item)
	}
	var optional context.Context
	cancel := func() {}
	if enrich != nil {
		budget := 30 * time.Second
		if end, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(end)-5*time.Second)
		}
		if budget > 0 {
			optional, cancel = context.WithTimeout(ctx, budget)
		}
	}
	defer cancel()
	err := Parallel(ctx, len(items), func(ctx context.Context, i int) error {
		item := &items[i]
		p := rows[i]
		apply(item, p)
		if optional != nil && optional.Err() == nil && (len(item.Costs) < 3 || len(item.Systems) == 0 || item.CPU == 0) && !p.Flag("hidden", "is_hidden") {
			if detail := enrich(optional, p); detail != nil {
				apply(item, detail)
			}
		}
		if item.Name == "" {
			return &upstream.CatalogError{Stage: upstream.StageValidate, Category: upstream.CatCatalogInvalid, Err: ErrResponse}
		}
		item.Available = !p.Flag("hidden", "is_hidden") && item.Stock != 0 && len(item.Costs) > 0
		return nil
	})
	if err != nil {
		return nil, WrapStageError(upstream.StageProductConfig, err)
	}
	return items, nil
}

func applyProduct(item *upstream.CatalogItem, p Object) {
	if item.Name == "" {
		item.Name = Clean(p.Str("name", "product_name"), 96)
	}
	if item.Description == "" {
		item.Description = Clean(p.Str("description", "desc", "product_description"), 2048)
	}
	if item.Group == "" {
		item.Group = Clean(p.Str("group_name", "product_group_name"), 64)
	}
	if item.Region == "" {
		item.Region = Clean(p.Str("region", "area", "location"), 96)
	}
	if p.Flag("stock_control") {
		item.Stock = max(0, p.Int("qty", "stock"))
	}
	if p.Flag("hidden", "is_hidden") {
		item.Stock = 0
	}
	prices(item.Costs, map[string]any(p), 0)
	specs(item, item.Description)
	for k, dest := range map[string]*int{"cpu": &item.CPU, "memory_mb": &item.MemoryMB, "disk_gb": &item.DiskGB, "bandwidth": &item.BandwidthMbps, "ip_count": &item.IPCount} {
		if n := p.Int(k); n > 0 {
			*dest = n
		}
	}
	options(item, map[string]any(p), false, 0)
}

func apply(item *upstream.CatalogItem, p Object) {
	applyProduct(item, p)
	if product := Obj(p.Value("products", "product")); product != nil {
		child := product
		if nested := Obj(product[item.RemoteSKU]); nested != nil {
			child = nested
		}
		if id := child.Str("id", "pid"); id == "" || id == item.RemoteSKU {
			applyProduct(item, child)
		}
	} else if list := p.Rows("products"); len(list) > 0 {
		for _, row := range list {
			if o := Obj(row); o.Str("id", "pid") == item.RemoteSKU {
				applyProduct(item, o)
				break
			}
		}
	}
}

var tags = regexp.MustCompile(`(?s)<[^>]*>`)
var scripts = regexp.MustCompile(`(?is)<(?:script|style)\b[^>]*>.*?</(?:script|style)\s*>`)

func Clean(s string, n int) string {
	s = html.UnescapeString(s)
	s = tags.ReplaceAllString(scripts.ReplaceAllString(s, " "), " ")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), " ")
	r := []rune(s)
	return strings.TrimSpace(string(r[:min(n, len(r))]))
}

func Cycle(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "monthly", "month", "月", "月付", "1月", "1个月", "一个月":
		return "month"
	case "quarterly", "quarter", "季度", "季付", "3月", "3个月", "三个月":
		return "quarter"
	case "annually", "yearly", "year", "年付", "1年", "一年", "12个月":
		return "year"
	}
	return ""
}

func Period(o Object) string {
	for _, k := range []string{"billingcycle", "billing_cycle", "cycle", "name", "billing_cycle_name", "duration_name", "pay_cycle", "price_cycle", "billing_cycle_unit"} {
		if c := Cycle(o.Str(k)); c != "" {
			return c
		}
	}
	n := o.Int("duration", "num", "cycle_num")
	switch strings.ToLower(o.Str("duration_unit", "unit", "cycle_unit")) {
	case "month", "monthly", "月":
		return map[int]string{1: "month", 3: "quarter", 12: "year"}[n]
	case "year", "年":
		if n == 1 {
			return "year"
		}
	}
	return ""
}

// Parse decimal amounts without a floating point round trip.
var decimal = regexp.MustCompile(`^[0-9]{1,18}(\.[0-9]+)?$`)

func minor(s string) string {
	if !decimal.MatchString(s) {
		return ""
	}
	whole, frac, _ := strings.Cut(s, ".")
	frac += "000"
	value, err := strconv.ParseInt(whole+frac[:2], 10, 64)
	if err != nil {
		return ""
	}
	if frac[2] >= '5' {
		value++
	}
	if value < 0 {
		return ""
	}
	return strconv.FormatInt(value, 10)
}

func prices(costs map[string]string, v any, depth int) {
	if depth > 5 {
		return
	}
	if rows, ok := v.([]any); ok {
		for _, row := range rows {
			prices(costs, row, depth+1)
		}
		return
	}
	o := Obj(v)
	if o == nil {
		return
	}
	if cycle := Period(o); cycle != "" {
		for _, key := range []string{"product_price", "sale_price", "price", "amount", "base_price", "renew_price"} {
			if amt := minor(o.Str(key)); amt != "" {
				costs[cycle] = amt
				break
			}
		}
	}
	for key, val := range o {
		if cycle := Cycle(key); cycle != "" {
			raw := Text(val)
			if raw == "" {
				raw = Obj(val).Str("price", "sale_price", "product_price", "amount")
			}
			if amt := minor(raw); amt != "" {
				costs[cycle] = amt
			}
		} else if depth > 0 && ValidID(key) {
			prices(costs, val, depth+1)
		}
	}
	for _, k := range []string{"price", "prices", "pricing", "product_price", "sale_price", "product_pricings", "billingcycle", "billing_cycle", "billing_cycles", "cycle", "cycles", "duration", "durations", "duration_list", "price_list", "product_pricing", "pricing_list", "cycle_list", "pay_cycles", "product_price_list"} {
		if val := o[k]; val != nil {
			prices(costs, val, depth+1)
		}
	}
}

var (
	cpu       = regexp.MustCompile(`(?i)(?:cpu|处理器|核心)\s*[:：]?\s*(\d+)|(\d+)\s*(?:核|v?cpu)`)
	mem       = regexp.MustCompile(`(?i)(?:内存|memory|ram)\s*[:：]?\s*(\d+)\s*([gmt]?)`)
	disk      = regexp.MustCompile(`(?i)(?:硬盘|系统盘|磁盘|disk|存储|ssd)\s*[:：]?\s*(\d+)\s*([gt]?)`)
	bandwidth = regexp.MustCompile(`(?i)(?:带宽|频宽|bandwidth|网络)\s*[:：]?\s*(\d+)\s*([gm]?)`)
	ips       = regexp.MustCompile(`(?i)(?:ipv4|独立ip|ip地址|ip)\s*[:：]?\s*(\d+)|(\d+)\s*个?\s*(?:独立)?ip`)
	region    = regexp.MustCompile(`(?i)(?:地区|地域|区域|机房|节点|region)\s*[:：]?\s*([^\s,，;；|]+)`)
)

func specs(item *upstream.CatalogItem, s string) {
	for _, pair := range []struct {
		re   *regexp.Regexp
		dest *int
	}{{cpu, &item.CPU}, {mem, &item.MemoryMB}, {disk, &item.DiskGB}, {bandwidth, &item.BandwidthMbps}, {ips, &item.IPCount}} {
		if *pair.dest != 0 {
			continue
		}
		m := pair.re.FindStringSubmatch(s)
		if m == nil {
			continue
		}
		if m[1] == "" {
			m[1] = m[2]
		}
		n, _ := strconv.Atoi(m[1])
		unit := strings.ToLower(m[2])
		if pair.re == mem && (unit == "g" || unit == "" && n < 512) || pair.re == disk && unit == "t" {
			n *= 1024
		}
		if pair.re == bandwidth && unit == "g" {
			n *= 1000
		}
		if n > 0 && n <= 2147483647 {
			*pair.dest = n
		}
	}
	if m := region.FindStringSubmatch(s); item.Region == "" && m != nil {
		item.Region = Clean(m[1], 96)
	}
}

func options(item *upstream.CatalogItem, v any, system bool, depth int) {
	if depth > 8 {
		return
	}
	if rows, ok := v.([]any); ok {
		for _, row := range rows {
			options(item, row, system, depth+1)
		}
		return
	}
	o := Obj(v)
	rawName := o.Str("option_name", "optionname", "name", "label", "os_name", "image_name", "title")
	if rawName == "" {
		rawName = Text(v)
	}
	name := Clean(rawName, 96)
	hasChildren := false
	for _, key := range []string{"systems", "os_list", "images", "image", "os", "image_list", "config_groups", "configoption", "config_options", "configoptions", "config_option", "option", "options", "sub", "suboptions", "sub_options", "sub_options_list", "sub_option", "children", "list", "os_groups", "image_groups"} {
		if o[key] != nil {
			hasChildren = true
			break
		}
	}
	if system && !hasChildren {
		parsed := Clean(ParseImage(Clean(rawName, 256)).Name, 96)
		if parsed != "" && len(item.Systems) < 100 && !slices.Contains(item.Systems, parsed) {
			item.Systems = append(item.Systems, parsed)
		}
	}
	if depth > 0 && !system {
		value := o.Str("value", "option_value", "default_value", "default")
		if value == "" {
			if rows := o.Rows("sub", "suboptions", "sub_options", "options", "option", "children"); len(rows) > 0 {
				value = Obj(rows[0]).Str("name", "option_name", "optionname", "value")
			}
		}
		specs(item, name+" "+Clean(value, 96))
	}
	os := system || strings.Contains(name, "操作系统") || strings.Contains(name, "镜像") || name == "系统" || strings.EqualFold(name, "os")
	for _, key := range []string{"systems", "os_list", "images", "image", "os", "image_list", "config_groups", "configoption", "config_options", "configoptions", "config_option", "option", "options", "sub", "suboptions", "sub_options", "sub_options_list", "sub_option", "children", "list", "os_groups", "image_groups"} {
		if child := o[key]; child != nil {
			images := os || slices.Contains([]string{"systems", "os_list", "images", "image", "os", "image_list", "os_groups", "image_groups"}, key)
			options(item, child, images, depth+1)
		}
	}
}

// ImageOption is independent of the suboption ID used in configoption.
type ImageOption struct {
	ID, Group, Name string
}

func ParseImage(value string) ImageOption {
	trimmed := strings.TrimSpace(value)
	id, rest, encoded := strings.Cut(trimmed, "|")
	group, name, ok := strings.Cut(rest, "^")
	id, group, name = strings.TrimSpace(id), strings.TrimSpace(group), strings.TrimSpace(name)
	if encoded && ValidID(id) && ok && group != "" && name != "" {
		return ImageOption{id, group, name}
	}
	return ImageOption{Name: trimmed}
}
