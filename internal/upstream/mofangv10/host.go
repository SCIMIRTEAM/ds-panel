package mofangv10

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

var (
	ErrHostMismatch  = errors.New("V10 主机 ID 不匹配")
	ErrInvalidVNCURL = errors.New("V10 控制台地址无效")
)

// Actions returns the strictly allowed module operations matching V10 capabilities.
func Actions(module string, hasImages bool) []string {
	switch module {
	case ModuleCommon:
		return []string{"on", "off"}
	case ModuleFinance, ModuleFinanceDCIM:
		actions := []string{"on", "off", "reboot", "vnc", "status"}
		if module == ModuleFinance {
			actions = append(actions, "hard_off", "hard_reboot", "crack_pass")
			if hasImages {
				actions = append(actions, "reinstall")
			}
		}
		return actions
	}
	return []string{}
}

// NormalizeStatus maps V10 host statuses to canonical lowercase states.
func NormalizeStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "unpaid", "pending":
		return "pending"
	case "active", "suspended", "deleted", "failed":
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return "unknown"
}

type HostInfo struct {
	ID             string
	ProductID      string
	Name           string
	Status         string // pending, active, suspended, deleted, failed, unknown
	RawStatus      string
	Module         string
	ExpiresAt      *time.Time
	BillingCycle   string
	RenewAmount    int64
	SuspendReason  string
	RenewForbidden bool
	Username       string
	Password       string `json:"-"`
	Port           int
	ImageName      string
	IP             string
	IPs            []string
	IPCount        int
	Actions        []string
}

func readHost(ctx context.Context, s *mofang.Session, id string) (HostInfo, error) {
	if !mofang.ValidID(id) {
		return HostInfo{}, mofang.ErrResponse
	}
	res, err := s.Get(ctx, "/host/"+id, nil)
	if err != nil {
		return HostInfo{}, err
	}
	d := res.Data()
	h := mofang.Obj(d["host"])
	if h == nil {
		return HostInfo{}, mofang.ErrResponse
	}
	if h.Str("id") != id {
		return HostInfo{}, ErrHostMismatch
	}
	rawStatus := strings.TrimSpace(h.Str("status"))
	info := HostInfo{
		ID:             id,
		ProductID:      h.Str("product_id"),
		Name:           h.Str("name"),
		Status:         NormalizeStatus(rawStatus),
		RawStatus:      rawStatus,
		Module:         productModule(h),
		BillingCycle:   h.Str("billing_cycle"),
		SuspendReason:  h.Str("suspend_reason"),
		RenewForbidden: h.Flag("renew_forbidden"),
	}
	if info.Module == "" {
		info.Module = productModule(d)
	}
	if amt, err := parseCents(h.Str("renew_amount")); err == nil {
		info.RenewAmount = amt
	}
	if due := h.Unix("due_time"); due > 0 {
		t := time.Unix(due, 0).UTC()
		info.ExpiresAt = &t
	}
	if add := mofang.Obj(h["addition"]); add != nil {
		info.Username = add.Str("username")
		info.Password = add.Str("password")
		info.Port = add.Int("port")
		info.ImageName = add.Str("image_name")
	}
	return info, nil
}

// hostModule resolves a host's module via GET /host?keywords={id}&page=&limit=100
// with strict exact ID matching.
func hostModule(ctx context.Context, s *mofang.Session, id string) string {
	for page := 1; page <= 100; page++ {
		res, err := s.Get(ctx, "/host", url.Values{
			"keywords": {id},
			"page":     {strconv.Itoa(page)},
			"limit":    {"100"},
		})
		if err != nil {
			return ""
		}
		rows := res.Rows("list")
		for _, row := range rows {
			o := mofang.Obj(row)
			if o.Str("id") == id {
				return strings.TrimSpace(o.Str("module"))
			}
		}
		count := res.Data().Int("count", "total")
		if len(rows) == 0 || (count > 0 && page*100 >= count) || (count == 0 && len(rows) < 100) {
			return ""
		}
	}
	return ""
}

// Host reads full host details, resolves missing module from the host list, and
// fetches IP information from GET /console/v1/host/{id}/ip.
func (a *Adapter) Host(ctx context.Context, ref upstream.InstanceRef) (HostInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return HostInfo{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return HostInfo{}, err
	}
	info, err := readHost(ctx, s, ref.RemoteID)
	if err != nil {
		return HostInfo{}, err
	}
	if info.Status == "deleted" {
		info.Actions = Actions(info.Module, false)
		return info, nil
	}
	if info.Module == "" {
		info.Module = hostModule(ctx, s, ref.RemoteID)
	}
	if info.Module == "" {
		info.Module = "unknown"
	}
	info.Actions = Actions(info.Module, false)

	ipRes, err := s.Get(ctx, "/host/"+ref.RemoteID+"/ip", nil)
	if err != nil {
		if info.Status == "active" {
			return HostInfo{}, err
		}
		return info, nil
	}
	ipData := ipRes.Data()
	mainIP := strings.TrimSpace(ipData.Str("dedicate_ip"))
	extraIP := ipData.Str("assign_ip")
	info.IP = mainIP
	for _, rawIP := range strings.Split(mainIP+","+extraIP, ",") {
		ip := strings.TrimSpace(rawIP)
		if ip != "" && !slices.Contains(info.IPs, ip) {
			info.IPs = append(info.IPs, ip)
		}
	}
	info.IPCount = max(ipData.Int("ip_num"), len(info.IPs))
	return info, nil
}

func hostToSnapshot(info HostInfo) (upstream.ServiceSnapshot, error) {
	if info.RawStatus == "" {
		return upstream.ServiceSnapshot{}, mofang.ErrResponse
	}
	snap := upstream.ServiceSnapshot{
		RemoteID:      info.ID,
		RawStatus:     info.RawStatus,
		SuspendReason: info.SuspendReason,
		ExpiresAt:     info.ExpiresAt,
		ObservedAt:    time.Now().UTC(),
		Found:         true,
	}
	switch info.Status {
	case "active":
		snap.Status = upstream.StatusActive
	case "pending":
		snap.Status = upstream.StatusProvisioning
	case "suspended":
		snap.Status = upstream.StatusSuspended
	case "deleted":
		snap.Status = upstream.StatusTerminated
	case "failed":
		// Failed is never treated as deleted/terminated automatically.
		snap.Status = upstream.StatusUnknown
	default:
		snap.Status = upstream.StatusUnknown
		snap.RawStatus = "unknown"
	}
	return snap, nil
}

func (a *Adapter) SyncStatus(ctx context.Context, r upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	if !mofang.ValidID(r.RemoteID) {
		return upstream.ServiceSnapshot{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	info, err := readHost(ctx, s, r.RemoteID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	return hostToSnapshot(info)
}

func resolveHostModule(ctx context.Context, s *mofang.Session, id string) (HostInfo, string, error) {
	info, err := readHost(ctx, s, id)
	if err != nil {
		return HostInfo{}, "", err
	}
	module := info.Module
	if module == "" {
		module = hostModule(ctx, s, id)
	}
	return info, module, nil
}

func hostOperation(ctx context.Context, s *mofang.Session, id, action string, body mofang.Object) (mofang.Object, error) {
	_, module, err := resolveHostModule(ctx, s, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(Actions(module, true), action) {
		return nil, upstream.ErrUnsupported
	}
	path := "/" + module + "/" + id + "/" + action
	if module == ModuleCommon {
		path = "/" + ModuleCommon + "/host/" + id + "/provision/" + action
	}
	if action == "status" {
		return s.Get(ctx, path, nil)
	}
	if body == nil {
		body = mofang.Object{}
	}
	return s.Post(ctx, path, body)
}

func (a *Adapter) Power(ctx context.Context, r upstream.PowerRequest) (upstream.OperationResult, error) {
	switch r.Action {
	case "on", "off", "reboot", "hard_off", "hard_reboot":
	default:
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	if !mofang.ValidID(r.Instance.RemoteID) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	_, err = hostOperation(ctx, s, r.Instance.RemoteID, r.Action, mofang.Object{})
	if errors.Is(err, upstream.ErrUnsupported) {
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	return mofang.Control(r.Instance.RemoteID, err)
}

// PowerStatus queries GET /console/v1/{module}/{id}/status on supported modules
// (remf_finance_common and remf_finance_dcim).
func (a *Adapter) PowerStatus(ctx context.Context, ref upstream.InstanceRef) (upstream.PowerInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return upstream.PowerInfo{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return upstream.PowerInfo{}, err
	}
	res, err := hostOperation(ctx, s, ref.RemoteID, "status", nil)
	if err != nil {
		return upstream.PowerInfo{}, err
	}
	return upstream.MapUpstreamPower(res.Data().Str("status"), res.Data().Str("desc")), nil
}

func normalizePowerStatus(raw, desc string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "on", "running", "started", "boot":
		return "on"
	case "off", "stopped", "shutdown", "stop":
		return "off"
	case "pending", "waiting", "wait", "operating", "process", "restarting", "rebooting":
		return "waiting"
	}
	switch strings.ToLower(strings.TrimSpace(desc)) {
	case "开机", "运行中", "on", "running":
		return "on"
	case "关机", "已关机", "off", "stopped":
		return "off"
	}
	return "unknown"
}

// ResetPassword invokes crack_pass with {password, force:"off"} on remf_finance_common.
func (a *Adapter) ResetPassword(ctx context.Context, req upstream.ResetPasswordRequest) (upstream.OperationResult, error) {
	ref := req.Instance
	if !mofang.ValidID(ref.RemoteID) || req.Password == "" || strings.ContainsAny(req.Password, "\r\n\x00") {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	_, err = hostOperation(ctx, s, ref.RemoteID, "crack_pass", mofang.Object{
		"password": req.Password,
		"force":    "off",
	})
	if errors.Is(err, upstream.ErrUnsupported) {
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	return mofang.Control(ref.RemoteID, err)
}

// VNC invokes POST /{module}/{id}/vnc and validates data.url is a clean
// http/https URL with host and without userinfo.
func (a *Adapter) VNC(ctx context.Context, ref upstream.InstanceRef) (upstream.VNCInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return upstream.VNCInfo{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return upstream.VNCInfo{}, err
	}
	res, err := hostOperation(ctx, s, ref.RemoteID, "vnc", mofang.Object{})
	if err != nil {
		return upstream.VNCInfo{}, err
	}
	rawURL := strings.TrimSpace(res.Data().Str("url"))
	if !validVNCURL(rawURL) {
		return upstream.VNCInfo{}, ErrInvalidVNCURL
	}
	return upstream.VNCInfo{PageURL: rawURL}, nil
}

func validVNCURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, "\r\n\x00") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http"
}

func (a *Adapter) Reinstall(ctx context.Context, r upstream.ReinstallRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.Instance.RemoteID) || !mofang.ValidID(r.OSID) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	info, module, err := resolveHostModule(ctx, s, r.Instance.RemoteID)
	if err != nil {
		return mofang.Failure(err)
	}
	if module != ModuleFinance {
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	osGroup := strings.TrimSpace(r.OSGroup)
	if osGroup == "" && mofang.ValidID(info.ProductID) {
		osGroup = lookupFinanceOSGroup(ctx, s, info.ProductID, r.OSID)
	}
	if osGroup == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	_, err = s.Post(ctx, "/"+ModuleFinance+"/"+r.Instance.RemoteID+"/reinstall", mofang.Object{
		"os":       json.Number(r.OSID),
		"os_group": osGroup,
	})
	return mofang.Control(r.Instance.RemoteID, err)
}

func lookupFinanceOSGroup(ctx context.Context, s *mofang.Session, productID, osID string) string {
	res, err := s.Get(ctx, "/product/"+productID+"/remf_finance_common/order_page", nil)
	if err != nil {
		return ""
	}
	d := res.Data()
	if d == nil || (d["option"] == nil && res["option"] != nil) {
		d = res
	}
	for _, row := range d.Rows("option", "options") {
		o := mofang.Obj(row)
		if o == nil || o.Int("option_type") != 5 {
			continue
		}
		families := mofang.Obj(o["sub"])
		if families == nil {
			continue
		}
		keys := make([]string, 0, len(families))
		for k := range families {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, fam := range keys {
			fo := mofang.Obj(families[fam])
			for _, child := range fo.Rows("child", "children", "list") {
				co := mofang.Obj(child)
				if co != nil && co.Str("id") == osID && isFreeOption(co) {
					return fam
				}
			}
		}
	}
	return ""
}
