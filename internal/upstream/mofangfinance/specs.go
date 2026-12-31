package mofangfinance

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

func (c *Client) resetWarnings() {
	c.warnMu.Lock()
	c.warns = nil
	c.warnMu.Unlock()
}

func (c *Client) noteWarn(s string) {
	c.warnMu.Lock()
	defer c.warnMu.Unlock()
	if len(c.warns) >= 40 {
		return
	}
	c.warns = append(c.warns, s)
}

func (c *Client) Warnings() []string {
	c.warnMu.Lock()
	defer c.warnMu.Unlock()
	return append([]string(nil), c.warns...)
}

func runPool(n, workers int, fn func(i int)) {
	if n <= 0 {
		return
	}
	if workers < 1 {
		workers = 1
	}
	if workers > n {
		workers = n
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			fn(i)
		}(i)
	}
	wg.Wait()
}

// canonCycle maps panel cycle names onto the keys the console stores.
// Unknown names are kept so a custom cycle is not dropped.
func canonCycle(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "monthly"
	}
	switch strings.ToLower(s) {
	case "monthly", "month", "m":
		return "monthly"
	case "quarterly", "quarter":
		return "quarterly"
	case "semiannually", "semi-annually", "semiannual":
		return "semiannually"
	case "annually", "annual", "yearly", "year":
		return "annually"
	case "biennially", "biennial":
		return "biennially"
	case "triennially", "triennial":
		return "triennially"
	}
	switch s {
	case "月", "月付", "月结":
		return "monthly"
	case "季", "季付", "季结":
		return "quarterly"
	case "半年", "半年付":
		return "semiannually"
	case "年", "年付", "一年", "一年付":
		return "annually"
	case "两年", "两年付":
		return "biennially"
	case "三年", "三年付":
		return "triennially"
	}
	return s
}

func normalizePriceMap(in map[string]int64) map[string]int64 {
	out := map[string]int64{}
	for k, v := range in {
		if v <= 0 {
			continue
		}
		ck := canonCycle(k)
		if prev, ok := out[ck]; !ok || v > prev {
			out[ck] = v
		}
	}
	return out
}

func pricesFromList(m map[string]any) map[string]int64 {
	out := map[string]int64{}
	add := func(cycle string, v any) {
		if v == nil || strOf(v) == "" {
			return
		}
		if _, isMap := v.(map[string]any); isMap {
			return
		}
		cents := yuanToCents(v)
		if cents <= 0 {
			return
		}
		ck := canonCycle(cycle)
		if prev, ok := out[ck]; !ok || cents > prev {
			out[ck] = cents
		}
	}
	bc := strOf(m["billingcycle"])
	price := firstNonNil(m["product_price"], m["sale_price"])
	if _, isMap := price.(map[string]any); bc != "" && !isMap {
		add(bc, price)
	} else if bc == "" && !isMap {
		add("monthly", price)
	}
	for _, key := range []string{"pricing", "prices", "product_price", "sale_price"} {
		obj, ok := m[key].(map[string]any)
		if !ok {
			continue
		}
		for k, v := range obj {
			add(k, v)
		}
	}
	return out
}

func findProductMap(top map[string]any) map[string]any {
	if top == nil {
		return nil
	}
	d := dataOf(top)
	for _, src := range []map[string]any{d, top} {
		if src == nil {
			continue
		}
		switch p := src["products"].(type) {
		case map[string]any:
			return p
		case []any:
			if len(p) > 0 {
				if m, ok := p[0].(map[string]any); ok {
					return m
				}
			}
		}
	}
	if _, ok := d["configoptions"]; ok {
		return d
	}
	if _, ok := d["cycle"]; ok {
		return d
	}
	return nil
}

func configFromProduct(prod map[string]any) (*zConfig, error) {
	cfg := &zConfig{}
	if prod == nil {
		return cfg, nil
	}
	cloned := map[string]any{}
	for k, v := range prod {
		cloned[k] = v
	}
	if cloned["configoptions"] == nil {
		cloned["configoptions"] = firstNonNil(cloned["config_options"], cloned["configoption"])
	}
	if opts, ok := cloned["configoptions"].([]any); !ok || len(opts) == 0 {
		if grouped := groupOptions(cloned["config_groups"]); len(grouped) > 0 {
			cloned["configoptions"] = grouped
		}
	}
	if arr, ok := cloned["configoptions"].([]any); ok {
		norm := make([]any, 0, len(arr))
		for _, item := range arr {
			m, _ := item.(map[string]any)
			if m == nil {
				continue
			}
			if strOf(m["name"]) == "" {
				m["name"] = strOf(firstNonNil(m["option_name"], m["optionname"]))
			}
			if intOf(m["type"]) == 0 {
				m["type"] = intOf(firstNonNil(m["option_type"], m["optiontype"]))
			}
			if sub := normalizeSub(m["sub"]); sub != nil {
				m["sub"] = sub
			}
			norm = append(norm, m)
		}
		cloned["configoptions"] = norm
	}
	cloned["cycle"] = cyclesToList(cloned["cycle"])
	b, err := json.Marshal(cloned)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &cfg.Products); err != nil {
		return nil, err
	}
	return cfg, nil
}

func groupOptions(v any) []any {
	var out []any
	switch g := v.(type) {
	case []any:
		for _, item := range g {
			m, _ := item.(map[string]any)
			if m == nil {
				continue
			}
			switch opts := m["options"].(type) {
			case []any:
				out = append(out, opts...)
			case map[string]any:
				out = append(out, mapValues(opts)...)
			default:
				if m["option_name"] != nil || m["name"] != nil || m["id"] != nil {
					out = append(out, m)
				}
			}
		}
	case map[string]any:
		if _, ok := g["options"]; ok {
			return groupOptions([]any{g})
		}
		for _, item := range g {
			out = append(out, groupOptions([]any{item})...)
		}
	}
	return out
}

func mapValues(m map[string]any) []any {
	out := make([]any, 0, len(m))
	for id, v := range m {
		vm, ok := v.(map[string]any)
		if !ok {
			continue
		}
		if strOf(vm["id"]) == "" {
			vm["id"] = id
		}
		out = append(out, vm)
	}
	return out
}

// normalizeSub turns an id-keyed sub object into an array. OS-family objects stay as-is.
func normalizeSub(v any) any {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return v
	}
	for _, val := range m {
		vm, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if _, ok := vm["child"]; ok {
			return v
		}
		if _, ok := vm["area"]; ok {
			return v
		}
	}
	return mapValues(m)
}

func cyclesToList(v any) []any {
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		return x
	case map[string]any:
		list := make([]any, 0, len(x))
		for k, raw := range x {
			m, _ := raw.(map[string]any)
			if m == nil {
				m = map[string]any{"product_price": raw}
			} else {
				m = cloneMap(m)
			}
			if strOf(m["billingcycle"]) == "" {
				m["billingcycle"] = k
			}
			if m["product_price"] == nil {
				m["product_price"] = firstNonNil(m["price"], m["amount"])
			}
			list = append(list, m)
		}
		return list
	default:
		return nil
	}
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func applyLooseResources(p *Product, m map[string]any) {
	if p == nil || m == nil {
		return
	}
	if p.CPU == 0 {
		p.CPU = positiveInt(firstNonNil(m["cpu"], m["cpu_num"], m["vcpu"], m["cores"]))
	}
	if p.MemoryMB == 0 {
		if v, ok := m["memory_mb"]; ok {
			p.MemoryMB = positiveInt(v)
		} else {
			p.MemoryMB = parseMem(firstNonNil(m["memory"], m["ram"]))
		}
	}
	if p.DiskGB == 0 {
		if v, ok := m["disk_gb"]; ok {
			p.DiskGB = positiveInt(v)
		} else {
			p.DiskGB = parseGB(firstNonNil(m["disk"], m["system_disk"], m["ssd"]))
		}
	}
	if p.BandwidthMbps == 0 {
		if v, ok := m["bandwidth_mbps"]; ok {
			p.BandwidthMbps = positiveInt(v)
		} else {
			p.BandwidthMbps = parseBW(firstNonNil(m["bandwidth"], m["bw"], m["net"]))
		}
	}
}

func positiveInt(v any) int {
	n := intOf(v)
	if n < 0 {
		return 0
	}
	return n
}

func parseMem(v any) int {
	s := strings.ToUpper(strOf(v))
	if s == "" {
		return 0
	}
	n := firstInt(s)
	if n <= 0 {
		return 0
	}
	if strings.Contains(s, "G") {
		return n * 1024
	}
	if strings.Contains(s, "M") {
		return n
	}
	if n < 512 {
		return n * 1024
	}
	return n
}

func parseGB(v any) int {
	s := strings.ToUpper(strOf(v))
	if s == "" {
		return 0
	}
	n := firstInt(s)
	if strings.Contains(s, "T") {
		return n * 1024
	}
	return n
}

func parseBW(v any) int {
	s := strings.ToUpper(strOf(v))
	if s == "" {
		return 0
	}
	n := firstInt(s)
	if strings.Contains(s, "G") {
		return n * 1000
	}
	return n
}

func fillSpecs(p *Product) {
	if p == nil {
		return
	}
	s := parseSpecs(p.Name + "\n" + p.Description)
	if p.CPU == 0 {
		p.CPU = s.cpu
	}
	if p.MemoryMB == 0 {
		p.MemoryMB = s.memMB
	}
	if p.DiskGB == 0 {
		p.DiskGB = s.diskGB
	}
	if p.BandwidthMbps == 0 {
		p.BandwidthMbps = s.bw
	}
}

type parsedSpecs struct {
	cpu, memMB, diskGB, bw int
}

var (
	shorthandRe = regexp.MustCompile(`(?i)(\d+)\s*H\s*(\d+)\s*G(?:\s*[-–—]\s*(\d+)\s*M\b)?`)
	cpuLabelRe  = regexp.MustCompile(`(?:处理器|CPU|cpu)\s*[:：]?\s*(\d+)\s*核`)
	cpuBareRe   = regexp.MustCompile(`(\d+)\s*核`)
	memLabelRe  = regexp.MustCompile(`(?i)内存\s*[:：]?\s*(\d+(?:\.\d+)?)\s*(GB|G|MB|M)?`)
	bwLabelRe   = regexp.MustCompile(`(?i)(?:宽带|带宽)\s*[:：]\s*(\d+(?:\.\d+)?)\s*(GBPS|G|MBPS|M)?`)
	bwTailRe    = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GBPS|G|MBPS|M)\s*带宽`)
	diskLabelRe = regexp.MustCompile(`(?i)(?:硬盘|系统盘|磁盘)\s*[:：]\s*(\d+)\s*(TB|T|GB|G)?`)
	diskSSDRe   = regexp.MustCompile(`(?i)(\d+)\s*(TB|T|GB|G)\s*SSD`)
	memBareRe   = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(GB|G)\b`)
)

func parseSpecs(text string) parsedSpecs {
	var s parsedSpecs
	if m := shorthandRe.FindStringSubmatch(text); m != nil {
		s.cpu = atoi(m[1])
		s.memMB = atoi(m[2]) * 1024
		if m[3] != "" {
			s.bw = atoi(m[3])
		}
	}
	if m := cpuLabelRe.FindStringSubmatch(text); m != nil {
		s.cpu = atoi(m[1])
	} else if s.cpu == 0 {
		if m := cpuBareRe.FindStringSubmatch(text); m != nil {
			s.cpu = atoi(m[1])
		}
	}
	if m := memLabelRe.FindStringSubmatch(text); m != nil {
		s.memMB = memAmount(m[1], m[2])
	}
	if m := bwLabelRe.FindStringSubmatch(text); m != nil {
		s.bw = bwAmount(m[1], m[2])
	} else if m := bwTailRe.FindStringSubmatch(text); m != nil {
		s.bw = bwAmount(m[1], m[2])
	}
	if m := diskLabelRe.FindStringSubmatch(text); m != nil {
		s.diskGB = gbAmount(m[1], m[2])
	} else if m := diskSSDRe.FindStringSubmatch(text); m != nil {
		s.diskGB = gbAmount(m[1], m[2])
	}
	if s.memMB == 0 {
		if m := memBareRe.FindStringSubmatch(text); m != nil {
			n := gbAmount(m[1], m[2])
			if s.diskGB == 0 || n != s.diskGB {
				s.memMB = n * 1024
			}
		}
	}
	return s
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func memAmount(num, unit string) int {
	n := atoi(num)
	switch strings.ToUpper(unit) {
	case "M", "MB":
		return n
	default:
		return n * 1024
	}
}

func bwAmount(num, unit string) int {
	n := atoi(num)
	switch strings.ToUpper(unit) {
	case "G", "GBPS":
		return n * 1000
	default:
		return n
	}
}

func gbAmount(num, unit string) int {
	n := atoi(num)
	switch strings.ToUpper(unit) {
	case "T", "TB":
		return n * 1024
	default:
		return n
	}
}
