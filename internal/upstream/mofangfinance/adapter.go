// Package mofangfinance implements the finance member API.
package mofangfinance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

const PluginID = mofang.Finance

// Durable steps stored in the operation checkpoint. Only the checkpoint column
// fields (step, positions, order, paid, previous, host, expires) are used, and
// every step is committed before the next upstream write.
const (
	stepAdding   = "adding"   // cart write sent, answer unknown
	stepSettling = "settling" // settle write sent, answer unknown
	stepSettled  = "settled"  // invoice known, payment not attempted
	stepPaying   = "paying"   // payment write sent, answer unknown
	stepPaid     = "paid"     // order paid or host already active
	stepRenewing = "renewing" // renew write sent, answer unknown
	stepRenewed  = "renewed"  // renew invoice known, payment not attempted
)

// errCheckpoint stops the operation when a durable save fails. The upstream
// answer stays unknown and the last committed checkpoint is kept.
var errCheckpoint = errors.New("检查点保存失败，已停止本次上游写入")

// Adapter bridges the provider-neutral contract onto the member API client.
// It uses mofang.Client for durable operation checkpoints and opens one member
// API Client per operation while sharing the login session per account.
type Adapter struct {
	*mofang.Client
	load  mofang.Loader
	proxy *platform.OutboundProxy
	// Options are merged into every account's adapter options (control=dcim,
	// cap_*). Empty by default.
	Options map[string]string

	mu       sync.Mutex
	sessions map[string]*session
}

func New(load mofang.Loader, proxy *platform.OutboundProxy) *Adapter {
	return &Adapter{
		Client:   &mofang.Client{Plugin: PluginID, Load: load, Proxy: proxy},
		load:     load,
		proxy:    proxy,
		sessions: map[string]*session{},
	}
}

func (a *Adapter) Version() string { return PluginID + "/v2" }

func (a *Adapter) Capabilities(context.Context, upstream.AccountRef) (upstream.CapabilitySet, error) {
	return upstream.CapabilitySet{
		Catalog: true, AdapterVersion: a.Version(), Cycles: []string{"month", "quarter", "year"},
		Provision: true, Renew: true, SyncStatus: true, Power: true, Reinstall: true,
		HostDetail: true, PowerStatus: true, OSList: true, ResetPassword: true, VNC: true, Monitor: true,
		Suspend: false, Resume: false, Terminate: false, Idempotent: false, AsyncQuery: true,
	}, nil
}

// open binds one operation to an authorized endpoint. Outbound requests always
// go through the SSRF-hardened proxy.
func (a *Adapter) open(ctx context.Context, id string) (*Client, error) {
	acc, err := a.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if !acc.Normalize(PluginID) || acc.Credentials.APISecret == "" {
		return nil, upstream.ErrNoAdapter
	}
	base, err := platform.ValidateEndpointPolicy(acc.Endpoint, a.proxy.Environment)
	if err != nil {
		return nil, err
	}
	style := "auto"
	switch acc.APIMode {
	case "v1":
		style = "v1"
	case "legacy":
		style = "frontend"
	}
	opts := map[string]string{"api_style": style}
	for k, v := range a.Options {
		opts[k] = v
	}
	cred := Credentials{BaseURL: base.Scheme + "://" + base.Host, Username: acc.Username, Secret: acc.Credentials.APISecret, Options: opts}
	key := strings.Join([]string{acc.Endpoint.ID, acc.Endpoint.BaseURL, acc.Username, style, strconv.FormatInt(acc.Version, 10)}, "|")
	a.mu.Lock()
	sess := a.sessions[key]
	if sess == nil {
		if len(a.sessions) >= 64 {
			a.sessions = map[string]*session{}
		}
		sess = &session{}
		a.sessions[key] = sess
	}
	a.mu.Unlock()
	return newClient(cred, acc.Endpoint, a.proxy, time.Duration(acc.TimeoutSeconds)*time.Second, sess), nil
}

func cycleName(unit string) string {
	switch unit {
	case "month":
		return "monthly"
	case "quarter":
		return "quarterly"
	case "year":
		return "annually"
	}
	return ""
}

// checkpoint is the legacy remote task reference kept for LookupOperation.
type checkpoint struct {
	Kind     string // order | renew
	Invoice  string
	HostID   string
	PID      string
	Cycle    string
	Hostname string
	Settled  bool
	Verified bool
}

func encodeCheckpoint(cp checkpoint) string {
	v := url.Values{}
	v.Set("k", cp.Kind)
	for key, val := range map[string]string{"inv": cp.Invoice, "hid": cp.HostID, "pid": cp.PID, "cyc": cp.Cycle, "hn": cp.Hostname} {
		if val != "" {
			v.Set(key, val)
		}
	}
	if cp.Settled {
		v.Set("set", "1")
	}
	if cp.Verified {
		v.Set("ver", "1")
	}
	return "zjmf1:" + v.Encode()
}

func decodeCheckpoint(task string) (checkpoint, bool) {
	raw, ok := strings.CutPrefix(task, "zjmf1:")
	if !ok {
		return checkpoint{}, false
	}
	v, err := url.ParseQuery(raw)
	if err != nil || v.Get("k") == "" {
		return checkpoint{}, false
	}
	return checkpoint{Kind: v.Get("k"), Invoice: v.Get("inv"), HostID: v.Get("hid"), PID: v.Get("pid"),
		Cycle: v.Get("cyc"), Hostname: v.Get("hn"), Settled: v.Get("set") == "1", Verified: v.Get("ver") == "1"}, true
}

func rejected(code upstream.ErrorCode) (upstream.OperationResult, error) {
	return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: code}, nil
}

func unknown(code upstream.ErrorCode, msg string, task string) (upstream.OperationResult, error) {
	return upstream.OperationResult{Outcome: upstream.OutcomeUnknown, ErrorCode: code, SafeMessage: msg, RemoteTaskID: task}, nil
}

// pending keeps a settled operation open without ever writing upstream again.
func pending(hostID, invoice, msg string) (upstream.OperationResult, error) {
	res, err := mofang.Unconfirmed(invoice)
	res.RemoteID, res.SafeMessage = hostID, msg
	return res, err
}

// classify maps an upstream failure onto the contract.
func classify(err error, cp checkpoint) (upstream.OperationResult, error) {
	task := encodeCheckpoint(cp)
	var api *APIError
	switch {
	case errors.Is(err, upstream.ErrUnsupported), errors.Is(err, ErrNotSupported):
		return upstream.OperationResult{}, upstream.ErrUnsupported
	case errors.Is(err, ErrOrderRejected):
		if strings.Contains(err.Error(), "余额") {
			return rejected(upstream.ErrQuotaExceeded)
		}
		return rejected(upstream.ErrInvalidRequest)
	case errors.Is(err, ErrInvoiceUnpaid):
		return rejected(upstream.ErrQuotaExceeded)
	case errors.Is(err, ErrOrderMismatch):
		return unknown(upstream.ErrConflict, "上游账单与本单商品不一致，需人工核对", task)
	case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != 401 && api.Status != 406:
		return rejected(upstream.ErrInvalidRequest)
	case errors.As(err, &api) && api.Status == 401:
		return rejected(upstream.ErrUnauthorized)
	default:
		if cp.Invoice != "" {
			return upstream.OperationResult{Outcome: upstream.OutcomePending, RemoteTaskID: cp.Invoice,
				SafeMessage: "上游订单已生成，续查后完成付款与交付"}, nil
		}
		return unknown(upstream.ErrUnavailable, "上游结果未知，已停止重复下单", task)
	}
}

func rawOptions(options map[string]string) map[string]any {
	if len(options) == 0 {
		return nil
	}
	out := make(map[string]any, len(options))
	for k, v := range options {
		out[k] = v
	}
	return out
}

// saved turns a durable save result into an error the client stops on.
func saved(ok bool) error {
	if !ok {
		return errCheckpoint
	}
	return nil
}

// clearOrder drops a disputed invoice but keeps the settle guard, so a retry
// can never order again.
func clearOrder(ctx context.Context, f *mofang.Flow) error {
	if !f.Reset(ctx) || !f.Mark(ctx, stepSettling) {
		return errCheckpoint
	}
	return nil
}

// clearSettling ends the settle guard. An order with an invoice becomes paid;
// an explicitly rejected settle without an invoice resets the checkpoint.
func clearSettling(ctx context.Context, f *mofang.Flow) error {
	if mofang.ValidID(f.Order) {
		return saved(f.RecordOrder(ctx, stepPaid, f.Order, true))
	}
	return saved(f.Reset(ctx))
}

// order runs one order attempt (or resumes a settled invoice in frontend mode).
// Every callback lands on the durable flow before the next upstream write.
func (a *Adapter) order(ctx context.Context, c *Client, f *mofang.Flow, req OrderRequest, invoice string) (upstream.OperationResult, error) {
	c.UseOrderInvoice(invoice, false,
		func(ctx context.Context, inv string) error { return saved(f.RecordOrder(ctx, stepSettled, inv, false)) },
		func(ctx context.Context) error { return clearOrder(ctx, f) },
		func(ctx context.Context) error { return saved(f.Mark(ctx, stepSettled)) })
	c.UseSettleGuard(f.Step == stepSettling,
		func(ctx context.Context) error { return saved(f.Mark(ctx, stepSettling)) },
		func(ctx context.Context) error { return clearSettling(ctx, f) })
	c.UseCartPositions(func(ctx context.Context, pos []int) error { return saved(f.RecordPositions(ctx, stepSettling, pos)) })
	c.UsePaymentGuard(func(ctx context.Context) error { return saved(f.Mark(ctx, stepPaying)) })
	res, err := c.CreateOrder(ctx, req)
	if err != nil {
		return orderFailure(ctx, f, err)
	}
	hostID := res.HostID
	if !mofang.ValidID(hostID) {
		return a.reconcile(ctx, c, f, req.ProductID, req.Hostname)
	}
	snap, err := a.snapshot(ctx, c, hostID)
	if err != nil || snap.Status != upstream.StatusActive || snap.ExpiresAt == nil {
		return pending(hostID, f.Order, "主机已开通，状态待确认")
	}
	snap.RemoteID = hostID
	return f.Confirm(ctx, snap)
}

// orderFailure never reports a rejection once an order may exist upstream.
func orderFailure(ctx context.Context, f *mofang.Flow, err error) (upstream.OperationResult, error) {
	settled := mofang.ValidID(f.Order) || f.Step == stepSettling || f.Step == stepPaying || f.Step == stepPaid
	switch {
	case errors.Is(err, upstream.ErrUnsupported), errors.Is(err, ErrNotSupported):
		return upstream.OperationResult{}, upstream.ErrUnsupported
	case errors.Is(err, errCheckpoint):
		return mofang.Unconfirmed(f.Order)
	case errors.Is(err, ErrOrderMismatch):
		return unknown(upstream.ErrConflict, "上游账单与本单商品不一致，需人工核对", "")
	case errors.Is(err, ErrInvoiceUnpaid) && settled:
		if f.Order != "" {
			return pending("", f.Order, "上游订单已生成，账单待付款")
		}
		return rejected(upstream.ErrQuotaExceeded)
	case errors.Is(err, ErrOrderRejected):
		if settled || f.Step == stepSettling {
			return unknown(upstream.ErrUnavailable, "上游订单状态未知，需人工核对", f.Order)
		}
		if !f.Reset(ctx) {
			return mofang.Unconfirmed("")
		}
		if strings.Contains(err.Error(), "余额") {
			return rejected(upstream.ErrQuotaExceeded)
		}
		return rejected(upstream.ErrInvalidRequest)
	}
	var api *APIError
	switch {
	case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != 401 && api.Status != 406:
		if settled {
			return pending("", f.Order, "上游订单已生成，续查后完成付款与交付")
		}
		if !f.Reset(ctx) {
			return mofang.Unconfirmed("")
		}
		return rejected(upstream.ErrInvalidRequest)
	case errors.As(err, &api) && api.Status == 401:
		if settled {
			return pending("", f.Order, "上游订单已生成，续查后完成付款与交付")
		}
		if !f.Reset(ctx) {
			return mofang.Unconfirmed("")
		}
		return rejected(upstream.ErrUnauthorized)
	}
	if mofang.ValidID(f.Order) {
		return pending("", f.Order, "上游订单已生成，续查后完成付款与交付")
	}
	return unknown(upstream.ErrUnavailable, "上游结果未知，已停止重复下单", f.Order)
}

// hostOfInvoice reads which host belongs to a settled invoice with a single
// read-only host list request. It never orders, settles or pays.
func (a *Adapter) hostOfInvoice(ctx context.Context, c *Client, invoice, pid, hostname string) (string, error) {
	if !c.legacy() {
		q := url.Values{"page": {"1"}, "limit": {"50"}}
		if hostname != "" {
			q.Set("keywords", hostname)
		}
		env, err := c.call(ctx, http.MethodGet, "/v1/hosts", q, nil)
		if err != nil {
			return "", err
		}
		var wrap struct {
			List []map[string]any `json:"list"`
			Host []map[string]any `json:"host"`
		}
		if len(env.Data) > 0 {
			json.Unmarshal(env.Data, &wrap)
		}
		mine := wrap.List
		if len(mine) == 0 {
			mine = wrap.Host
		}
		return matchInvoiceHost(mine, invoice, pid)
	}
	q := url.Values{"page": {"1"}, "limit": {strconv.Itoa(hostPageSize)}}
	if mofang.ValidID(invoice) {
		q.Set("invoice_id", invoice)
	}
	top, err := c.callFull(ctx, http.MethodGet, "/host/list", q)
	if err != nil {
		return "", err
	}
	rows, _, err := hostPage(top, 1)
	if err != nil {
		return "", err
	}
	mine := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		if row, ok := r.(map[string]any); ok {
			mine = append(mine, row)
		}
	}
	return matchInvoiceHost(mine, invoice, pid)
}

func matchInvoiceHost(mine []map[string]any, invoice, pid string) (string, error) {
	mine = hostsForOrder(mine, anyInt(invoice), "")
	if len(mine) != 1 {
		return "", errors.New("账单对应主机不可见或不唯一")
	}
	if verdict, detail := verifyProduct(mine, pid); verdict == verifyMismatch {
		return "", fmt.Errorf("%w: %s", ErrOrderMismatch, detail)
	}
	return idStr(mine[0]["id"]), nil
}

// reconcile continues an order that already has an invoice (or reached the
// payment stage) read-only: it never orders, settles or pays again.
func (a *Adapter) reconcile(ctx context.Context, c *Client, f *mofang.Flow, pid, hostname string) (upstream.OperationResult, error) {
	hostID := f.Host
	if !mofang.ValidID(hostID) {
		found, err := a.hostOfInvoice(ctx, c, f.Order, pid, hostname)
		if errors.Is(err, ErrOrderMismatch) {
			return unknown(upstream.ErrConflict, "上游账单与本单商品不一致，需人工核对", f.Order)
		}
		if err != nil || !mofang.ValidID(found) {
			return pending("", f.Order, "上游订单已生成，续查后完成付款与交付")
		}
		hostID = found
	}
	snap, err := a.snapshot(ctx, c, hostID)
	if err != nil || snap.Status != upstream.StatusActive || snap.ExpiresAt == nil {
		return pending(hostID, f.Order, "主机已开通，状态待确认")
	}
	snap.RemoteID = hostID
	return f.Confirm(ctx, snap)
}

// lookupOrder reads the host of a settled invoice without any durable flow.
func (a *Adapter) lookupOrder(ctx context.Context, c *Client, cp checkpoint) (upstream.OperationResult, error) {
	hostID := cp.HostID
	if !mofang.ValidID(hostID) {
		found, err := a.hostOfInvoice(ctx, c, cp.Invoice, cp.PID, cp.Hostname)
		if errors.Is(err, ErrOrderMismatch) {
			return unknown(upstream.ErrConflict, "上游账单与本单商品不一致，需人工核对", encodeCheckpoint(cp))
		}
		if err != nil || !mofang.ValidID(found) {
			return pending("", cp.Invoice, "上游订单已生成，续查后完成付款与交付")
		}
		hostID = found
	}
	snap, err := a.snapshot(ctx, c, hostID)
	if err != nil || snap.Status != upstream.StatusActive || snap.ExpiresAt == nil {
		return pending(hostID, cp.Invoice, "主机已开通，状态待确认")
	}
	res, err := mofang.Confirm(snap, time.Time{}, cp.Invoice)
	res.RemoteID = hostID
	return res, err
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	cycle := cycleName(r.Cycle)
	if !mofang.ValidID(r.RemoteSKU) || cycle == "" {
		return rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := a.Begin(ctx, r.AccountID, "provision", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" {
		return f.Confirm(ctx, upstream.ServiceSnapshot{})
	}
	// A cart or settle write whose answer was lost must never be sent again.
	if f.Step == stepAdding || f.Step == stepSettling {
		return unknown(upstream.ErrUnavailable, "上次下单或结算结果未知，已停止重复下单，需人工核对", f.Order)
	}
	c, err := a.open(ctx, r.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	req := OrderRequest{ProductID: r.RemoteSKU, Cycle: cycle, Hostname: r.CustomerRef, RawConfig: rawOptions(r.Options)}
	if !mofang.ValidID(f.Order) {
		if f.Step != "" {
			return mofang.Unconfirmed("")
		}
		if !f.Mark(ctx, stepAdding) {
			return mofang.Unconfirmed("")
		}
		return a.order(ctx, c, f, req, "")
	}
	// An invoice exists: continue an unpaid settled invoice in frontend mode, or
	// only read the host (never order, settle or re-pay).
	if f.Step == stepSettled && c.legacy() {
		return a.order(ctx, c, f, req, f.Order)
	}
	return a.reconcile(ctx, c, f, r.RemoteSKU, r.CustomerRef)
}

func (a *Adapter) Renew(ctx context.Context, r upstream.RenewRequest) (upstream.OperationResult, error) {
	id, cycle := r.Instance.RemoteID, cycleName(r.CycleUnit)
	if !mofang.ValidID(id) || cycle == "" || r.CycleCount < 0 || r.CycleCount > 1 {
		return rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := a.Begin(ctx, r.Instance.AccountID, "renew", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" {
		return f.Confirm(ctx, upstream.ServiceSnapshot{})
	}
	c, err := a.open(ctx, r.Instance.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	if f.Step != "" {
		// A renew or payment write whose answer was lost is never sent again.
		// Only a known unpaid renew invoice may be paid; everything else only reads.
		if f.Step == stepRenewed && mofang.ValidID(f.Order) {
			c.UseRenewInvoice(f.Order, func(ctx context.Context, inv string) error {
				return saved(f.RecordOrder(ctx, stepRenewed, inv, false))
			})
			c.UsePaymentGuard(func(ctx context.Context) error { return saved(f.Mark(ctx, stepPaying)) })
			if err := c.Renew(ctx, id, cycle); err != nil {
				return renewFailure(f, err)
			}
		}
		return a.confirmRenew(ctx, c, f, id)
	}
	prev := r.PreviousExpiresAt
	if prev.IsZero() {
		snap, err := a.snapshot(ctx, c, id)
		if err != nil || snap.ExpiresAt == nil {
			return mofang.Unconfirmed("")
		}
		prev = *snap.ExpiresAt
	}
	f.Previous = prev.Unix()
	if !f.Mark(ctx, stepRenewing) {
		return mofang.Unconfirmed("")
	}
	c.UseRenewInvoice("", func(ctx context.Context, inv string) error {
		return saved(f.RecordOrder(ctx, stepRenewed, inv, false))
	})
	c.UsePaymentGuard(func(ctx context.Context) error { return saved(f.Mark(ctx, stepPaying)) })
	if err := c.Renew(ctx, id, cycle); err != nil {
		return renewFailure(f, err)
	}
	return a.confirmRenew(ctx, c, f, id)
}

// confirmRenew reads the host and confirms the new expiry. It never writes.
func (a *Adapter) confirmRenew(ctx context.Context, c *Client, f *mofang.Flow, id string) (upstream.OperationResult, error) {
	snap, err := a.snapshot(ctx, c, id)
	if err != nil || snap.ExpiresAt == nil {
		return pending(id, f.Order, "续费已受理，到期时间待确认")
	}
	snap.RemoteID = id
	prev := time.Unix(f.Previous, 0)
	if f.Previous <= 0 {
		prev = time.Time{}
	}
	res, err := mofang.Confirm(snap, prev, f.Order)
	if res.Outcome == upstream.OutcomeSucceeded && !f.MarkConfirmed(ctx, id, res.ExpiresAt.Unix()) {
		return mofang.Unconfirmed(f.Order)
	}
	return res, err
}

func renewFailure(f *mofang.Flow, err error) (upstream.OperationResult, error) {
	switch {
	case errors.Is(err, upstream.ErrUnsupported), errors.Is(err, ErrNotSupported):
		return upstream.OperationResult{}, upstream.ErrUnsupported
	case errors.Is(err, errCheckpoint):
		return mofang.Unconfirmed(f.Order)
	case errors.Is(err, ErrOrderMismatch):
		return unknown(upstream.ErrConflict, "续费账单与主机不一致，需人工核对", f.Order)
	case errors.Is(err, ErrInvoiceUnpaid) && mofang.ValidID(f.Order):
		return pending("", f.Order, "续费账单已生成，待付款")
	}
	var api *APIError
	if mofang.ValidID(f.Order) {
		if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != 401 && api.Status != 406 {
			return pending("", f.Order, "续费账单已生成，待付款")
		}
		return pending("", f.Order, "续费账单已生成，续查后完成付款")
	}
	if errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != 401 && api.Status != 406 {
		return rejected(upstream.ErrInvalidRequest)
	}
	if errors.As(err, &api) && api.Status == 401 {
		return rejected(upstream.ErrUnauthorized)
	}
	return unknown(upstream.ErrUnavailable, "续费结果未知，已停止重复续费", "")
}

// LookupOperation continues a multi-step order from a legacy remote task id.
// It never orders again: a settle whose answer was lost stays unconfirmed.
func (a *Adapter) LookupOperation(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	cp, ok := decodeCheckpoint(ref.RemoteTaskID)
	if !ok {
		return unknown(upstream.ErrUnavailable, "上游订单状态未知，需人工核对", "")
	}
	c, err := a.open(ctx, ref.AccountID)
	if err != nil {
		return classify(err, cp)
	}
	switch cp.Kind {
	case "order":
		if !mofang.ValidID(cp.Invoice) {
			return unknown(upstream.ErrUnavailable, "上次结算结果未知，已停止重复下单，需人工核对", encodeCheckpoint(cp))
		}
		return a.lookupOrder(ctx, c, cp)
	case "renew":
		if !mofang.ValidID(cp.Invoice) || !mofang.ValidID(cp.HostID) {
			return unknown(upstream.ErrUnavailable, "续费账单未知，需人工核对", encodeCheckpoint(cp))
		}
		snap, err := a.snapshot(ctx, c, cp.HostID)
		if err != nil || snap.ExpiresAt == nil {
			return pending(cp.HostID, cp.Invoice, "续费已受理，到期时间待确认")
		}
		res, err := mofang.Confirm(snap, time.Time{}, cp.Invoice)
		res.RemoteID = cp.HostID
		return res, err
	default:
		return unknown(upstream.ErrUnavailable, "未知的上游任务类型", "")
	}
}

func (a *Adapter) snapshot(ctx context.Context, c *Client, hostID string) (upstream.ServiceSnapshot, error) {
	h, err := c.Host(ctx, hostID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	snap := upstream.ServiceSnapshot{RemoteID: hostID, Found: true, ObservedAt: time.Now().UTC(), RawStatus: h.DomainStatus, Status: upstream.StatusUnknown}
	switch NormalizeStatus(h.DomainStatus) {
	case "active":
		snap.Status = upstream.StatusActive
	case "pending":
		snap.Status = upstream.StatusProvisioning
	case "suspended":
		snap.Status = upstream.StatusSuspended
	case "deleted", "cancelled":
		snap.Status = upstream.StatusTerminated
	}
	if h.ExpiresAt != nil {
		t := h.ExpiresAt.UTC()
		snap.ExpiresAt = &t
	}
	return snap, nil
}

func (a *Adapter) SyncStatus(ctx context.Context, r upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	if !mofang.ValidID(r.RemoteID) {
		return upstream.ServiceSnapshot{}, errors.New("invalid instance reference")
	}
	c, err := a.open(ctx, r.AccountID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	snap, err := a.snapshot(ctx, c, r.RemoteID)
	if errors.Is(err, ErrHostGone) {
		return upstream.ServiceSnapshot{RemoteID: r.RemoteID, ObservedAt: time.Now().UTC(), Status: upstream.StatusTerminated}, nil
	}
	return snap, err
}

func (a *Adapter) Power(ctx context.Context, r upstream.PowerRequest) (upstream.OperationResult, error) {
	switch r.Action {
	case PowerOn, PowerOff, PowerReboot, PowerHardOff:
	default:
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	return a.control(ctx, r.Instance, func(c *Client) error { return c.Power(ctx, r.Instance.RemoteID, r.Action) })
}

func (a *Adapter) Reinstall(ctx context.Context, r upstream.ReinstallRequest) (upstream.OperationResult, error) {
	if r.OSID == "" || !mofang.ValidID(r.Instance.RemoteID) {
		return rejected(upstream.ErrInvalidRequest)
	}
	osID := r.OSID
	if image := mofang.ParseImage(osID); image.ID != "" {
		osID = image.ID
	} else if i := strings.IndexByte(osID, '|'); i > 0 {
		osID = osID[:i]
	}
	if !mofang.ValidID(osID) {
		return rejected(upstream.ErrInvalidRequest)
	}
	return a.control(ctx, r.Instance, func(c *Client) error {
		return c.Reinstall(ctx, r.Instance.RemoteID, osID, r.Password)
	})
}

// imageID accepts both a plain upstream id and the "12|CentOS^CentOS-7.6.1810-x64" form.
func imageID(osID, group string) string {
	if group == "" {
		return osID
	}
	if strings.ContainsAny(osID, "|^") {
		return osID
	}
	return osID + "|" + group
}

func (a *Adapter) control(ctx context.Context, r upstream.InstanceRef, fn func(*Client) error) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteID) {
		return rejected(upstream.ErrInvalidRequest)
	}
	c, err := a.open(ctx, r.AccountID)
	if err != nil {
		return classify(err, checkpoint{})
	}
	if err := fn(c); err != nil {
		return classify(err, checkpoint{})
	}
	now := time.Now().UTC()
	return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: r.RemoteID, EffectiveAt: &now}, nil
}

func (a *Adapter) Suspend(context.Context, upstream.SuspendRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}

func (a *Adapter) Resume(context.Context, upstream.ResumeRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}

func (a *Adapter) Terminate(context.Context, upstream.TerminateRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
