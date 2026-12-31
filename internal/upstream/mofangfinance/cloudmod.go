package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"ds-panel/internal/upstream/mofangfinance/htmlx"
)

// The member API runs the 魔方云 module (host type dcimcloud). The frontend
// API does not list that module's features in module_button. The panel renders
// its 安全组 and 设置 tabs as HTML from GET /provision/custom/content (the JWT
// goes in the query string) and runs every action as POST /provision/custom/:id
// with func=<name>. These functions speak exactly that, as the panel's own
// page does. Security groups belong to the upstream cloud account, one group is
// applied to a host at a time, and a rule only allows traffic.

// cloudBoot maps our boot order keys onto the panel's codes.
var cloudBoot = map[string]string{"hdd": "d", "cdrom": "c", "hdd_cdrom": "dc", "cdrom_hdd": "cd"}

// cloudFixedPort lists protocols whose port range the panel fixes.
var cloudFixedPort = map[string]bool{"all": true, "all_tcp": true, "all_udp": true, "icmp": true, "gre": true}

// isCloudModule is true for a frontend-API 魔方云 host.
func (c *Client) isCloudModule(ctx context.Context, hostID string) (bool, error) {
	if !c.legacy() {
		return false, nil
	}
	t := HostTypeOf(ctx)
	if t == "" {
		h, err := c.legacyHost(ctx, hostID)
		if err != nil {
			return false, fmt.Errorf("主机类型探测失败: %v", err)
		}
		t = h.HostType
	}
	account, known := SecurityGroupScope("zjmf", c.cred.Options, t)
	if !known {
		return false, errors.New("上游主机类型未知")
	}
	return account, nil
}

// cloudHTML reads one tab of the module client area. The panel answers a bad
// or expired token with a short non-HTML body, so one retry logs in again.
func (c *Client) cloudHTML(ctx context.Context, hostID, key string) (string, error) {
	start := time.Now()
	var last error
	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.login(ctx)
		if err != nil {
			return "", err
		}
		status, data, err := c.send(ctx, http.MethodGet, "/provision/custom/content",
			url.Values{"id": {hostID}, "key": {key}, "jwt": {tok}}, tok, "text/html, */*")
		if err != nil {
			last = errors.New("连接上游失败")
			break
		}
		if len(data) > 4<<20 {
			return "", errors.New("上游页面不完整")
		}
		body := string(data)
		if status == http.StatusOK && strings.Contains(body, "<") && !strings.HasPrefix(strings.TrimSpace(body), "{") {
			c.emitLog(ctx, http.MethodGet, "/provision/custom/content?key="+key, nil, nil, nil, time.Since(start))
			return body, nil
		}
		c.invalidateJWT(tok)
		last = fmt.Errorf("上游设置页不可用(%d)", status)
	}
	c.emitLog(ctx, http.MethodGet, "/provision/custom/content?key="+key, nil, nil, last, time.Since(start))
	return "", last
}

// cloudFn runs one module function. The panel puts its refusal reason in msg.
func (c *Client) cloudFn(ctx context.Context, hostID, fn string, form url.Values) (map[string]any, error) {
	f := url.Values{}
	for k, v := range form {
		f[k] = v
	}
	f.Set("func", fn)
	env, err := c.call(ctx, http.MethodPost, "/provision/custom/"+url.PathEscape(hostID), f, nil)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			if ae.Status == 406 && strings.Contains(ae.Msg, "不能执行") {
				return nil, c.notReady(ctx, hostID, err)
			}
			return nil, errors.New(ae.Msg)
		}
		return nil, err
	}
	top := map[string]any{}
	if env != nil && len(env.body) > 0 {
		if err := json.Unmarshal(env.body, &top); err != nil {
			return nil, errors.New("上游响应格式错误")
		}
	}
	return top, nil
}

var (
	reHostTyp = regexp.MustCompile(`(?m)(?:^|;)\s*(?:(?:var|let|const)\s+)?host_type\s*=\s*['"]([a-zA-Z0-9_-]+)['"]\s*(?:;|$)`)
	reCloudID = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
	reTag     = regexp.MustCompile(`(?s)<[^>]*>`)
	reISOSel  = regexp.MustCompile(`(?s)<select[^>]*id="iso"[^>]*>(.*?)</select>`)
	reOption  = regexp.MustCompile(`(?s)<option\s+value="([^"]*)"([^>]*)>(.*?)</option>`)
	reBootSel = regexp.MustCompile(`(?s)<select[^>]*id="drive"[^>]*>(.*?)</select>`)
	reISOItem = regexp.MustCompile(`(?s)iso_item_text">(.*?)</span>\s*<button[^>]*data-id="([^"]*)"`)
)

func cleanText(s string) string {
	return strings.TrimSpace(html.UnescapeString(reTag.ReplaceAllString(s, "")))
}

type cloudGroup struct {
	ID, Name, Remark string
	Used             bool
}

// Accept only explicit, complete rows. DOM repair of a truncated table could
// otherwise turn a partial response into an apparently valid inventory.
func parseCloudGroups(page string) (groups []cloudGroup, hostType string, err error) {
	invalid := errors.New("上游安全组页面不完整或格式无法识别")
	z := htmlx.NewTokenizer(strings.NewReader(page))
	var marker, table, body, complete, row, cell, script, applied bool
	var col int
	var group cloudGroup
	ids := map[string]bool{}
	for {
		kind := z.Next()
		if kind == htmlx.ErrorToken {
			if z.Err() != io.EOF || !marker || !complete || table || body || row || cell {
				return nil, "", invalid
			}
			return groups, hostType, nil
		}
		t := z.Token()
		switch kind {
		case htmlx.TextToken:
			if script && !table {
				for _, m := range reHostTyp.FindAllStringSubmatch(t.Data, -1) {
					if hostType != "" {
						return nil, "", invalid
					}
					hostType = m[1]
				}
			} else if cell && !script {
				switch col {
				case 1:
					group.Name += t.Data
				case 2:
					group.Remark += t.Data
				}
			}
		case htmlx.StartTagToken:
			switch t.Data {
			case "script":
				script = true
			case "table":
				if table {
					return nil, "", invalid
				}
				table = true
			case "tbody":
				if !table || body || complete {
					return nil, "", invalid
				}
				body = true
			case "tr":
				if body {
					if row {
						return nil, "", invalid
					}
					row = true
					col = 0
					group = cloudGroup{}
				}
			case "td":
				if body {
					if !row || cell {
						return nil, "", invalid
					}
					cell = true
					col++
				}
			}
			for _, a := range t.Attr {
				if !table && (t.Data == "button" || t.Data == "a") && a.Key == "id" && a.Val == "securityGroup_btn" {
					marker = true
				}
				// A description can itself contain links, scripts and data-id attributes.
				if cell && col == 3 && (t.Data == "td" || t.Data == "button" || t.Data == "a") && a.Key == "data-id" {
					if !reCloudID.MatchString(a.Val) || group.ID != "" && group.ID != a.Val {
						return nil, "", invalid
					}
					group.ID = a.Val
				}
			}
		case htmlx.EndTagToken:
			switch t.Data {
			case "script":
				script = false
			case "td":
				if body {
					if !cell {
						return nil, "", invalid
					}
					cell = false
				}
			case "tr":
				if !body {
					continue
				}
				if !row || cell || col != 3 || group.ID == "" || ids[group.ID] {
					return nil, "", invalid
				}
				group.Name = strings.TrimSpace(group.Name)
				group.Used = strings.HasPrefix(group.Name, "(当前)")
				group.Name = strings.TrimSpace(strings.TrimPrefix(group.Name, "(当前)"))
				if group.Name == "" || group.Used && applied {
					return nil, "", invalid
				}
				applied = applied || group.Used
				group.Remark = strings.TrimSpace(group.Remark)
				groups = append(groups, group)
				ids[group.ID] = true
				row = false
			case "tbody":
				if !body || row {
					return nil, "", invalid
				}
				body = false
				complete = true
			case "table":
				if body || !table {
					return nil, "", invalid
				}
				table = false
			}
		}
	}
}

func panelText(s string, max int) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(" ._-", r) {
			return r
		}
		return -1
	}, s)
	return truncRunes(strings.TrimSpace(clean), max)
}

func (c *Client) cloudGroups(ctx context.Context, hostID string) ([]cloudGroup, string, error) {
	page, err := c.cloudHTML(ctx, hostID, "security_groups")
	if err != nil {
		return nil, "", err
	}
	return parseCloudGroups(page)
}

// cloudSGHost refuses host kinds whose rule form we have not seen (Hyper-V and
// lightweight hosts take actions, IP ranges and priorities).
func cloudSGHost(hostType string) error {
	if hostType != "" && hostType != "host" {
		return fmt.Errorf("%w: 该主机类型(%s)的安全组暂不支持", ErrNotSupported, hostType)
	}
	return nil
}

func (c *Client) cloudSecurityGroups(ctx context.Context, hostID string) ([]SecurityGroup, error) {
	gs, ht, err := c.cloudGroups(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if err := cloudSGHost(ht); err != nil {
		return nil, err
	}
	out := make([]SecurityGroup, 0, len(gs))
	for _, g := range gs {
		out = append(out, SecurityGroup{ID: g.ID, Name: g.Name, Remark: g.Remark})
	}
	return out, nil
}

// cloudCreateGroup creates a group under a unique name and finds its id by
// that name, because the panel only answers 创建成功. The caller keeps the
// customer's own name; the panel only sees ds<host>-<random>.
func (c *Client) cloudCreateGroup(ctx context.Context, hostID string, g SecurityGroup) (string, error) {
	gs, ht, err := c.cloudGroups(ctx, hostID)
	if err != nil {
		return "", err
	}
	if err := cloudSGHost(ht); err != nil {
		return "", err
	}
	before := make(map[string]bool)
	for _, old := range gs {
		before[old.ID] = true
	}
	if hostID == "" || hostID != panelText(hostID, 23) {
		return "", errors.New("无效的主机标识")
	}
	name := "ds" + hostID + "-" + strings.ToLower(randString(6))
	desc := "upstream " + panelText(g.Name, 24)
	if _, err := c.cloudFn(ctx, hostID, "createSecurityGroup", url.Values{"name": {name}, "description": {desc}}); err != nil {
		return "", err
	}
	after, afterType, err := c.cloudGroups(ctx, hostID)
	if err != nil {
		return "", err
	}
	if afterType != ht {
		return "", errors.New("上游主机类型变化")
	}
	for _, x := range after {
		if x.Name == name && x.ID != "" && !before[x.ID] {
			return x.ID, nil
		}
	}
	return "", errors.New("安全组已创建，但上游列表里没有找到")
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func (c *Client) cloudAppliedGroup(ctx context.Context, hostID string) (string, error) {
	gs, ht, err := c.cloudGroups(ctx, hostID)
	if err != nil {
		return "", err
	}
	if err := cloudSGHost(ht); err != nil {
		return "", err
	}
	for _, g := range gs {
		if g.Used {
			return g.ID, nil
		}
	}
	return "", nil
}

func (c *Client) cloudRules(ctx context.Context, hostID, groupID string) ([]SecurityRule, error) {
	top, err := c.cloudFn(ctx, hostID, "showSecurityRules", url.Values{"id": {groupID}})
	if err != nil {
		return nil, err
	}
	list, ok := top["list"].([]any)
	if !ok {
		return nil, errors.New("上游规则列表缺失")
	}
	seen := map[string]bool{}
	out := make([]SecurityRule, 0, len(list))
	for _, x := range list {
		m, _ := x.(map[string]any)
		id := idStr(m["id"])
		protocol, _ := m["protocol"].(string)
		direction, _ := m["direction"].(string)
		ip, _ := m["ip"].(string)
		if !reCloudID.MatchString(id) || seen[id] || protocol == "" || (direction != "in" && direction != "out") || ip == "" || (protocol == "tcp" || protocol == "udp") && strOf(m["port"]) == "" {
			return nil, errors.New("上游规则列表不完整")
		}
		seen[id] = true
		out = append(out, SecurityRule{
			ID: id, Direction: direction, Protocol: protocol, Port: strOf(m["port"]),
			CIDR: ip, Action: "accept", Remark: strOf(m["description"]),
		})
	}
	return out, nil
}

// cloudCreateRule adds a rule and finds its id by comparing the rule list
// before and after, because the panel only answers 创建成功.
func (c *Client) cloudCreateRule(ctx context.Context, hostID, groupID string, r SecurityRule) (string, error) {
	if r.Action != "" && r.Action != "accept" {
		return "", fmt.Errorf("%w: 该主机的安全组只支持放行规则", ErrNotSupported)
	}
	before, err := c.cloudRules(ctx, hostID, groupID)
	if err != nil {
		return "", err
	}
	known := map[string]bool{}
	for _, b := range before {
		known[b.ID] = true
	}
	port := strings.TrimSpace(r.Port)
	if cloudFixedPort[r.Protocol] || port == "" {
		port = "1-65535"
	}
	ip := strings.TrimSpace(r.CIDR)
	if ip == "" {
		ip = "0.0.0.0/0"
	}
	form := url.Values{"id": {groupID}, "direction": {r.Direction}, "protocol": {r.Protocol}, "port": {port}, "ip": {ip}, "description": {panelText(r.Remark, 60)}}
	if _, err := c.cloudFn(ctx, hostID, "createSecurityRule", form); err != nil {
		return "", err
	}
	after, err := c.cloudRules(ctx, hostID, groupID)
	if err != nil {
		return "", err
	}
	match := ""
	for _, a := range after {
		if !known[a.ID] && a.Direction == r.Direction && a.Protocol == r.Protocol && a.Port == port && a.CIDR == ip {
			if match != "" {
				return "", errors.New("上游新增规则不唯一")
			}
			match = a.ID
		}
	}
	if match != "" {
		return match, nil
	}
	return "", errors.New("规则已创建，但上游列表里没有找到")
}

func (c *Client) cloudDeleteRule(ctx context.Context, hostID, groupID, ruleID string) error {
	_, err := c.cloudFn(ctx, hostID, "delSecurityRule", url.Values{"id": {ruleID}, "group": {groupID}})
	return err
}

func (c *Client) cloudSetting(ctx context.Context, hostID string) (isos []ISO, mounted []ISO, boot string, err error) {
	page, err := c.cloudHTML(ctx, hostID, "setting")
	if err != nil {
		return nil, nil, "", err
	}
	if !strings.Contains(page, "startupItem") && !strings.Contains(page, "mountingISO") {
		return nil, nil, "", errors.New("上游设置页格式无法识别")
	}
	isos = []ISO{}
	if m := reISOSel.FindStringSubmatch(page); m != nil {
		for _, o := range reOption.FindAllStringSubmatch(m[1], -1) {
			if strings.TrimSpace(o[1]) == "" {
				continue
			}
			isos = append(isos, ISO{ID: o[1], Name: cleanText(o[3])})
		}
	}
	mounted = []ISO{}
	for _, m := range reISOItem.FindAllStringSubmatch(page, -1) {
		mounted = append(mounted, ISO{ID: m[2], Name: cleanText(m[1])})
	}
	if m := reBootSel.FindStringSubmatch(page); m != nil {
		for _, o := range reOption.FindAllStringSubmatch(m[1], -1) {
			if strings.Contains(o[2], "selected") {
				boot = o[1]
			}
		}
	}
	return isos, mounted, boot, nil
}

func bootKey(code string) string {
	for k, v := range cloudBoot {
		if v == code {
			return k
		}
	}
	return ""
}

// SystemState reads the live ISO and boot order from the 设置 tab.
func (c *Client) SystemState(ctx context.Context, hostID string) (*SystemState, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return nil, err
	} else if !cloud {
		return nil, ErrNotSupported
	}
	_, mounted, boot, err := c.cloudSetting(ctx, hostID)
	if err != nil {
		return nil, err
	}
	st := &SystemState{BootOrder: bootKey(boot)}
	if len(mounted) > 0 {
		st.ISO, st.ISOName = mounted[0].ID, mounted[0].Name
	}
	return st, nil
}

// AppliedSecurityGroup is the group the panel marks 当前 for this host.
func (c *Client) AppliedSecurityGroup(ctx context.Context, hostID string) (string, error) {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return "", err
	} else if !cloud {
		return "", ErrNotSupported
	}
	return c.cloudAppliedGroup(ctx, hostID)
}

// ApplySecurityGroup links a group to the host (linkSecurityGroup). The panel
// has no unlink: applying another group replaces the current one.
func (c *Client) ApplySecurityGroup(ctx context.Context, hostID, groupID string) error {
	if cloud, err := c.isCloudModule(ctx, hostID); err != nil {
		return err
	} else if !cloud {
		return ErrNotSupported
	}
	if strings.TrimSpace(groupID) == "" {
		return errors.New("安全组 ID 为空")
	}
	_, err := c.cloudFn(ctx, hostID, "linkSecurityGroup", url.Values{"id": {groupID}})
	return err
}

func (c *Client) cloudISOs(ctx context.Context, hostID string) ([]ISO, error) {
	isos, _, _, err := c.cloudSetting(ctx, hostID)
	return isos, err
}

// cloudMountISO mounts an ISO, or with an empty id unmounts whatever is mounted
// (the panel's unmountIso needs the mounted ISO's id).
func (c *Client) cloudMountISO(ctx context.Context, hostID, isoID string) error {
	if isoID != "" {
		_, err := c.cloudFn(ctx, hostID, "mountIso", url.Values{"id": {isoID}})
		return err
	}
	_, mounted, _, err := c.cloudSetting(ctx, hostID)
	if err != nil {
		return err
	}
	for _, m := range mounted {
		if _, err := c.cloudFn(ctx, hostID, "unmountIso", url.Values{"id": {m.ID}}); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) cloudSetBoot(ctx context.Context, hostID, order string) error {
	code, ok := cloudBoot[order]
	if !ok {
		return errors.New("无效的启动项")
	}
	_, err := c.cloudFn(ctx, hostID, "setBootOrder", url.Values{"id": {code}})
	return err
}

// cloudRescue starts rescue the way the panel's own form does (func=rescue_system,
// system 1=Windows 2=Linux, temp_pass) and leaves it with the module's exitRescue.
func (c *Client) cloudRescue(ctx context.Context, hostID string, enable bool, password string) error {
	if !enable {
		_, err := c.cloudFn(ctx, hostID, "exitRescue", nil)
		return err
	}
	if strings.TrimSpace(password) == "" {
		return errors.New("缺少救援临时密码")
	}
	_, err := c.provision(ctx, hostID, map[string]any{"func": "rescue_system", "system": 2, "temp_pass": password})
	return err
}
