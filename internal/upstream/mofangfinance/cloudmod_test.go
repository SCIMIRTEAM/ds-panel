package mofangfinance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeCloud is a small stand-in for the 魔方云 module panel: server-rendered
// tab pages plus form-posted functions.
type fakeCloud struct {
	groups  []map[string]string // id,name,desc
	applied string
	rules   map[string][]map[string]any
	nextID  int
	iso     string // mounted iso id
	boot    string
	isoList [][2]string
	posts   []string
	rescue  []string
}

func (f *fakeCloud) groupsPage() string {
	var b strings.Builder
	b.WriteString("<script>var host_type = 'host';</script><button id=\"securityGroup_btn\">新建</button><table><thead><tr><th>名称</th><th>描述</th></tr></thead><tbody>")
	for _, g := range f.groups {
		name := g["name"]
		if g["id"] == f.applied {
			name = "(当前) " + name
		}
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td><a data-id=\"%s\">规则</a></td></tr>", name, g["desc"], g["id"])
	}
	b.WriteString("</tbody></table>")
	return b.String()
}

func (f *fakeCloud) settingPage() string {
	var b strings.Builder
	b.WriteString("<div class=\"startupItem\"><select id=\"drive\">")
	for _, o := range [][2]string{{"d", "硬盘"}, {"c", "光驱"}, {"dc", "硬盘 → 光驱"}, {"cd", "光驱 → 硬盘"}} {
		sel := ""
		if o[0] == f.boot {
			sel = " selected"
		}
		fmt.Fprintf(&b, "<option value=\"%s\"%s>%s</option>", o[0], sel, o[1])
	}
	b.WriteString("</select></div><div class=\"mountingISO\"><select id=\"iso\"><option value=\"\">请选择</option>")
	for _, o := range f.isoList {
		fmt.Fprintf(&b, "<option value=\"%s\">%s</option>", o[0], o[1])
	}
	b.WriteString("</select>")
	if f.iso != "" {
		fmt.Fprintf(&b, "<div><span class=\"iso_item_text\">mounted.iso</span> <button class=\"x\" data-id=\"%s\">卸载</button></div>", f.iso)
	}
	b.WriteString("</div>")
	return b.String()
}

func newFakeCloudServer(t *testing.T, f *fakeCloud) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/zjmf_api_login":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "jwt": "tok"})
		case r.URL.Path == "/provision/custom/content":
			if r.URL.Query().Get("jwt") != "tok" {
				w.WriteHeader(500)
				return
			}
			switch r.URL.Query().Get("key") {
			case "security_groups":
				w.Write([]byte(f.groupsPage()))
			case "setting":
				w.Write([]byte(f.settingPage()))
			default:
				w.WriteHeader(404)
			}
		case strings.HasPrefix(r.URL.Path, "/provision/custom/"):
			r.ParseForm()
			fn := r.PostForm.Get("func")
			f.posts = append(f.posts, fn)
			w.Header().Set("Content-Type", "application/json")
			ok := func(extra map[string]any) {
				m := map[string]any{"status": 200, "msg": "ok"}
				for k, v := range extra {
					m[k] = v
				}
				json.NewEncoder(w).Encode(m)
			}
			fail := func(msg string) { json.NewEncoder(w).Encode(map[string]any{"status": 400, "msg": msg}) }
			switch fn {
			case "createSecurityGroup":
				f.nextID++
				f.groups = append(f.groups, map[string]string{"id": fmt.Sprint(100 + f.nextID), "name": r.PostForm.Get("name"), "desc": r.PostForm.Get("description")})
				ok(nil)
			case "linkSecurityGroup":
				f.applied = r.PostForm.Get("id")
				ok(nil)
			case "showSecurityRules":
				list := f.rules[r.PostForm.Get("id")]
				ok(map[string]any{"list": list})
			case "createSecurityRule":
				gid := r.PostForm.Get("id")
				for _, x := range f.rules[gid] {
					if x["port"] == r.PostForm.Get("port") && x["protocol"] == r.PostForm.Get("protocol") {
						fail("已存在相同规则")
						return
					}
				}
				f.nextID++
				f.rules[gid] = append(f.rules[gid], map[string]any{"id": 5000 + f.nextID, "direction": r.PostForm.Get("direction"), "protocol": r.PostForm.Get("protocol"), "port": r.PostForm.Get("port"), "ip": r.PostForm.Get("ip"), "description": r.PostForm.Get("description")})
				ok(nil)
			case "delSecurityRule":
				gid := r.PostForm.Get("group")
				var keep []map[string]any
				for _, x := range f.rules[gid] {
					if fmt.Sprint(x["id"]) != r.PostForm.Get("id") {
						keep = append(keep, x)
					}
				}
				f.rules[gid] = keep
				ok(nil)
			case "setBootOrder":
				f.boot = r.PostForm.Get("id")
				ok(nil)
			case "mountIso":
				if r.PostForm.Get("id") == "9" {
					fail("请先关机")
					return
				}
				f.iso = r.PostForm.Get("id")
				ok(nil)
			case "unmountIso":
				f.iso = ""
				ok(nil)
			case "exitRescue":
				f.rescue = append(f.rescue, "exit")
				ok(nil)
			default:
				fail("不支持的方法")
			}
		case r.URL.Path == "/provision/default":
			body := map[string]any{}
			json.NewDecoder(r.Body).Decode(&body)
			f.rescue = append(f.rescue, fmt.Sprint(body["func"], ":", body["system"], ":", body["temp_pass"]))
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"status": 200, "msg": "ok"})
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func cloudCtx() context.Context { return WithHostType(context.Background(), "dcimcloud") }

func TestCloudModuleSecurityGroups(t *testing.T) {
	f := &fakeCloud{
		groups:  []map[string]string{{"id": "7", "name": "(旧) web", "desc": "old"}, {"id": "8", "name": "base", "desc": "d"}},
		applied: "8",
		rules:   map[string][]map[string]any{"8": {{"id": 1, "direction": "in", "protocol": "tcp", "port": "22", "ip": "0.0.0.0/0", "description": "ssh"}}},
	}
	srv := newFakeCloudServer(t, f)
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	ctx := cloudCtx()

	gs, err := c.SecurityGroups(ctx, "9")
	if err != nil || len(gs) != 2 || gs[1].ID != "8" || gs[1].Name != "base" {
		t.Fatalf("groups %+v %v", gs, err)
	}
	if ap, err := c.AppliedSecurityGroup(ctx, "9"); err != nil || ap != "8" {
		t.Fatalf("applied %q %v", ap, err)
	}

	id, err := c.CreateSecurityGroup(ctx, "9", SecurityGroup{Name: "我的组", Remark: "r"})
	if err != nil || id == "" {
		t.Fatalf("create %q %v", id, err)
	}
	if got := f.groups[len(f.groups)-1]["name"]; !strings.HasPrefix(got, "ds9-") {
		t.Fatalf("upstream name should be ds<host>-<rand>, got %q", got)
	}
	f.rules[id] = []map[string]any{}

	rid, err := c.CreateSecurityRule(ctx, "9", id, SecurityRule{Direction: "in", Protocol: "tcp", Port: "8080", CIDR: "1.2.3.0/24", Action: "accept", Remark: "x"})
	if err != nil || rid == "" {
		t.Fatalf("rule %q %v", rid, err)
	}
	rs, err := c.SecurityRules(ctx, "9", id)
	if err != nil || len(rs) != 1 || rs[0].ID != rid || rs[0].Port != "8080" || rs[0].CIDR != "1.2.3.0/24" || rs[0].Action != "accept" {
		t.Fatalf("rules %+v %v", rs, err)
	}
	if _, err := c.CreateSecurityRule(ctx, "9", id, SecurityRule{Direction: "in", Protocol: "tcp", Port: "9", Action: "drop"}); err == nil {
		t.Fatal("drop rules must be refused")
	}
	if _, err := c.CreateSecurityRule(ctx, "9", id, SecurityRule{Direction: "in", Protocol: "tcp", Port: "8080", Action: "accept"}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatalf("duplicate should surface the upstream reason, got %v", err)
	}
	// fixed-port protocols send the whole range
	if _, err := c.CreateSecurityRule(ctx, "9", id, SecurityRule{Direction: "in", Protocol: "icmp", Action: "accept"}); err != nil {
		t.Fatal(err)
	}
	if got := f.rules[id][1]["port"]; got != "1-65535" {
		t.Fatalf("icmp port %v", got)
	}
	if err := c.UpdateSecurityRule(ctx, "9", id, SecurityRule{ID: rid}); err == nil {
		t.Fatal("rule edit is not offered upstream")
	}
	if err := c.DeleteSecurityRule(ctx, "9", id, rid); err != nil {
		t.Fatal(err)
	}
	if len(f.rules[id]) != 1 {
		t.Fatalf("rule not deleted: %+v", f.rules[id])
	}
	if err := c.ApplySecurityGroup(ctx, "9", id); err != nil || f.applied != id {
		t.Fatalf("apply %v applied=%q", err, f.applied)
	}
	if ap, _ := c.AppliedSecurityGroup(ctx, "9"); ap != id {
		t.Fatalf("applied now %q", ap)
	}
}

func TestCloudModuleSettings(t *testing.T) {
	f := &fakeCloud{boot: "d", isoList: [][2]string{{"3", "ubuntu.iso"}, {"9", "locked.iso"}}}
	srv := newFakeCloudServer(t, f)
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	ctx := cloudCtx()

	isos, err := c.ISOs(ctx, "9")
	if err != nil || len(isos) != 2 || isos[0].ID != "3" || isos[0].Name != "ubuntu.iso" {
		t.Fatalf("isos %+v %v", isos, err)
	}
	st, err := c.SystemState(ctx, "9")
	if err != nil || st.BootOrder != "hdd" || st.ISO != "" {
		t.Fatalf("state %+v %v", st, err)
	}
	for in, code := range map[string]string{"cdrom": "c", "hdd_cdrom": "dc", "cdrom_hdd": "cd", "hdd": "d"} {
		if err := c.SetBootOrder(ctx, "9", in); err != nil || f.boot != code {
			t.Fatalf("boot %s -> %q %v", in, f.boot, err)
		}
		if st, _ := c.SystemState(ctx, "9"); st.BootOrder != in {
			t.Fatalf("state after %s: %+v", in, st)
		}
	}
	if err := c.SetBootOrder(ctx, "9", "zz"); err == nil {
		t.Fatal("unknown boot order must fail")
	}
	if err := c.MountISO(ctx, "9", "3"); err != nil || f.iso != "3" {
		t.Fatalf("mount %v %q", err, f.iso)
	}
	if st, _ := c.SystemState(ctx, "9"); st.ISO != "3" || st.ISOName != "mounted.iso" {
		t.Fatalf("mounted state %+v", st)
	}
	if err := c.MountISO(ctx, "9", ""); err != nil || f.iso != "" {
		t.Fatalf("unmount %v %q", err, f.iso)
	}
	if err := c.MountISO(ctx, "9", "9"); err == nil || !strings.Contains(err.Error(), "关机") {
		t.Fatalf("mount failure should carry the panel reason, got %v", err)
	}
	// unmounting with nothing mounted is a no-op, not an error
	f.posts = nil
	if err := c.MountISO(ctx, "9", ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range f.posts {
		if p == "unmountIso" {
			t.Fatal("nothing mounted: no unmount call expected")
		}
	}
}

func TestCloudModuleRescue(t *testing.T) {
	f := &fakeCloud{}
	srv := newFakeCloudServer(t, f)
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	ctx := cloudCtx()
	if err := c.Rescue(ctx, "9", true, ""); err == nil {
		t.Fatal("rescue needs a temporary password")
	}
	if err := c.Rescue(ctx, "9", true, "Tmp-1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Rescue(ctx, "9", false, ""); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.rescue, ",") != "rescue_system:2:Tmp-1,exit" {
		t.Fatalf("rescue calls %v", f.rescue)
	}
}

func TestCloudModuleRefusesOtherHostKinds(t *testing.T) {
	f := &fakeCloud{}
	srv := newFakeCloudServer(t, f)
	c := newTestClient(Credentials{BaseURL: srv.URL, Username: "u", Secret: "s", Options: map[string]string{"api_style": "frontend"}})
	if err := cloudSGHost("hyperv"); err == nil {
		t.Fatal("hyper-v groups take actions and priorities; must be refused")
	}
	if err := cloudSGHost("host"); err != nil {
		t.Fatal(err)
	}
	// non-cloud host types never reach the tab endpoints
	if _, err := c.SystemState(WithHostType(context.Background(), "dcim"), "9"); err == nil {
		t.Fatal("dcim host has no cloud settings tab")
	}
}

func TestCloudGroupDescriptionCannotChooseIDOrHostType(t *testing.T) {
	const head = `<button id="securityGroup_btn">create</button><table><tbody>`
	const row = `<tr><td>(当前) safe</td><td>host_type='fake'; <script>var host_type = 'evil';</script><a data-id="98">fake</a></td><td><button data-id="7">规则</button></td></tr>`
	const end = `</tbody></table><script>var host_type='host';</script>`
	gs, host, err := parseCloudGroups(head + row + end)
	if err != nil || len(gs) != 1 || gs[0].ID != "7" || !gs[0].Used || host != "host" {
		t.Fatal("untrusted group metadata", err)
	}
	for _, bad := range []string{head + row, head + row + row + end, head + row + "<tr><td>partial</td></tr>" + end, head + strings.Replace(row, `data-id="7"`, `data-id="x"`, 1) + end, head + strings.Replace(row, "fake</a>", "fake</a></td><td data-id='8'>", 1) + end} {
		if _, _, err := parseCloudGroups(bad); err == nil {
			t.Fatal("accepted incomplete or ambiguous snapshot")
		}
	}
}

func TestCloudSanitizesOutgoingText(t *testing.T) {
	f := &fakeCloud{rules: map[string][]map[string]any{}}
	c := newTestClient(Credentials{BaseURL: newFakeCloudServer(t, f).URL, Options: map[string]string{"api_style": "frontend"}})
	name := "组<>'\"&=" + strings.Repeat("测", 50)
	if _, err := c.CreateSecurityGroup(cloudCtx(), "9", SecurityGroup{Name: name, Remark: name}); err != nil {
		t.Fatal(err)
	}
	if f.groups[0]["desc"] != "upstream 组"+strings.Repeat("测", 23) {
		t.Fatal("description not sanitized")
	}
	if got := ruleForm(SecurityRule{Remark: name}).Get("description"); got != "组"+strings.Repeat("测", 50) {
		t.Fatal("rule description not sanitized")
	}
}
