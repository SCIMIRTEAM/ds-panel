// Package mofangv10 implements the V10 console member API.
package mofangv10

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

const PluginID = mofang.V10

type Adapter struct{ *mofang.Client }

func New(load mofang.Loader, proxy *platform.OutboundProxy) *Adapter {
	return &Adapter{&mofang.Client{Plugin: PluginID, Load: load, Proxy: proxy}}
}
func pay(ctx context.Context, s *mofang.Session, id string) (mofang.Object, error) {
	return s.Post(ctx, "/pay", s.WithOperatePassword(mofang.Object{"id": id, "gateway": s.Gateway(), "use_credit": 1}))
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteSKU) || !upstream.ValidCycle(r.Cycle) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := a.Begin(ctx, r.AccountID, "provision", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" {
		return f.Confirm(ctx, upstream.ServiceSnapshot{})
	}
	if f.Step == "settling" {
		return mofang.Unconfirmed("")
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	if f.Step == "" {
		opts := mofang.Object{}
		for k, v := range r.Options {
			opts[k] = v
		}
		opts["billing_cycle"] = r.Cycle
		if !f.Mark(ctx, "settling") {
			return mofang.Unconfirmed("")
		}
		settled, err := s.Post(ctx, "/product/settle", mofang.Object{"product_id": r.RemoteSKU, "config_options": opts, "qty": 1})
		if err != nil {
			return f.FirstStepFailure(ctx, err)
		}
		d := settled.Data()
		if !f.RecordOrder(ctx, "settled", d.Str("order_id", "id"), mofang.Paid(d)) {
			return mofang.Unconfirmed("")
		}
	}
	orderID := f.Order
	if !mofang.ValidID(orderID) || !f.Pay(ctx, s, pay) {
		return mofang.Unconfirmed(orderID)
	}
	order, err := s.Get(ctx, "/order/"+orderID, nil)
	if err != nil {
		return mofang.Unconfirmed(orderID)
	}
	data := order.Data()
	if nested := mofang.Obj(data["order"]); nested != nil {
		for k, v := range nested {
			if data[k] == nil {
				data[k] = v
			}
		}
	}
	if strings.EqualFold(data.Str("order_status", "status"), "Unpaid") {
		return mofang.Unconfirmed(orderID)
	}
	id := data.Str("host_id")
	if id == "" {
		id = mofang.Obj(data["host"]).Str("id", "host_id")
	}
	for _, row := range data.Rows("host", "hosts", "host_list", "host_ids") {
		if id != "" {
			break
		}
		h := mofang.Obj(row)
		id = h.Str("host_id", "rel_id", "id")
		if id == "" {
			id = mofang.Text(row)
		}
	}
	if id == "" {
		for _, row := range data.Rows("items", "order_item", "order_items") {
			if candidate := mofang.Obj(row).Str("host_id", "rel_id"); candidate != "" {
				id = candidate
				break
			}
		}
	}
	if !mofang.ValidID(id) {
		return mofang.Unconfirmed(orderID)
	}
	snap, _ := details(ctx, s, id)
	snap.RemoteID = id
	return f.Confirm(ctx, snap)
}

func renewCycle(d mofang.Object, unit string) string {
	for _, row := range d.Rows("billing_cycles", "billing_cycle", "cycle", "cycles", "list") {
		o := mofang.Obj(row)
		if mofang.Period(o) == unit {
			return o.Str("billing_cycle", "billingcycle", "cycle", "name", "id")
		}
		if mofang.Cycle(mofang.Text(row)) == unit {
			return mofang.Text(row)
		}
		if o["billing_cycles"] != nil {
			if match := renewCycle(o, unit); match != "" {
				return match
			}
		}
	}
	return ""
}
func (a *Adapter) Renew(ctx context.Context, r upstream.RenewRequest) (upstream.OperationResult, error) {
	return a.RenewHost(ctx, r, details, func(ctx context.Context, s *mofang.Session) (string, mofang.Object, error) {
		path := "/host/" + r.Instance.RemoteID + "/renew"
		res, err := s.Get(ctx, path, nil)
		if err != nil {
			return "", nil, err
		}
		d := res.Data()
		if d.Flag("renew_forbidden") || mofang.Obj(d["host"]).Flag("renew_forbidden") {
			return "", nil, upstream.ErrUnsupported
		}
		cycle := renewCycle(d, r.CycleUnit)
		if cycle == "" {
			cycle = renewCycle(mofang.Obj(d["host"]), r.CycleUnit)
		}
		if cycle == "" {
			return "", nil, nil
		}
		return path, s.WithOperatePassword(mofang.Object{"billing_cycle": cycle}), nil
	}, pay)
}

func host(ctx context.Context, s *mofang.Session, id string) (mofang.Object, error) {
	res, err := s.Get(ctx, "/host/"+id, nil)
	if err != nil {
		return nil, err
	}
	d := res.Data()
	if h := mofang.Obj(d["host"]); h != nil {
		if moduleName(h) == "" {
			h["module"] = moduleName(d)
		}
		return h, nil
	}
	return d, nil
}
func details(ctx context.Context, s *mofang.Session, id string) (upstream.ServiceSnapshot, error) {
	h, err := host(ctx, s, id)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	status := h.Str("status")
	switch strings.ToLower(status) {
	case "failed", "fraud":
		status = "unknown"
	}
	return mofang.Snapshot(id, status, h.Unix("due_time"))
}
func (a *Adapter) SyncStatus(ctx context.Context, r upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	if !mofang.ValidID(r.RemoteID) {
		return upstream.ServiceSnapshot{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	return details(ctx, s, r.RemoteID)
}

func moduleName(d mofang.Object) string {
	for _, o := range []mofang.Object{d, mofang.Obj(d["product"])} {
		if m := o.Str("module", "module_name", "server_module"); m != "" {
			return m
		}
		if m := mofang.Obj(o["module"]).Str("name", "module"); m != "" {
			return m
		}
	}
	return ""
}

func (a *Adapter) Power(ctx context.Context, r upstream.PowerRequest) (upstream.OperationResult, error) {
	switch r.Action {
	case "on", "off", "reboot", "hard_off", "hard_reboot":
		return a.control(ctx, r.Instance, r.Action, mofang.Object{})
	default:
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
}
func (a *Adapter) Reinstall(ctx context.Context, r upstream.ReinstallRequest) (upstream.OperationResult, error) {
	if r.OSID == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	return a.control(ctx, r.Instance, "reinstall", mofang.ReinstallBody(r))
}
func (a *Adapter) control(ctx context.Context, r upstream.InstanceRef, action string, body mofang.Object) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteID) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	h, err := host(ctx, s, r.RemoteID)
	if err != nil {
		return mofang.Failure(err)
	}
	module := moduleName(h)
	var path string
	switch module {
	case "idcsmart_common":
		path = "/idcsmart_common/host/" + r.RemoteID + "/provision/" + action
	case "mf_cloud", "mf_dcim", "mf_finance", "remf_finance_common", "idcsmart_cloud", "idcsmart_dcim":
		path = "/" + module + "/" + r.RemoteID + "/" + action
	default:
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	_, err = s.Post(ctx, path, s.WithOperatePassword(body))
	return mofang.Control(r.RemoteID, err)
}

// A refund record describes an application. Even its approval does not
// establish that the host has actually been terminated.
func pendingRequest(d mofang.Object) bool {
	for _, key := range []string{"refund", "refund_record", "record", "request", "refund_info", "list"} {
		if child := mofang.Obj(d[key]); child != nil && pendingRequest(child) {
			return true
		}
		if rows, ok := d[key].([]any); ok {
			for _, row := range rows {
				if pendingRequest(mofang.Obj(row)) {
					return true
				}
			}
		}
	}
	if d.Flag("pending", "is_refunding", "has_pending", "is_pending") {
		return true
	}
	switch strings.ToLower(d.Str("refund_status", "status")) {
	case "pending", "processing", "refunding", "suspending", "pending_review", "pendingreview", "waiting", "approved", "1":
		return true
	}
	return false
}

func (a *Adapter) Terminate(ctx context.Context, r upstream.TerminateRequest) (upstream.OperationResult, error) {
	id := r.Instance.RemoteID
	n, err := strconv.ParseInt(id, 10, 64)
	if !mofang.ValidID(id) || err != nil {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := a.Begin(ctx, r.Instance.AccountID, "terminate", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" && mofang.ValidID(f.Host) && f.Expires > 0 {
		eff := time.Unix(f.Expires, 0).UTC()
		return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: f.Host, EffectiveAt: &eff}, nil
	}
	s, err := a.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	info, err := s.Get(ctx, "/refund/host/"+id+"/refund", nil)
	if f.Step != "" {
		snap, readErr := details(ctx, s, id)
		if readErr == nil && snap.Status == upstream.StatusTerminated {
			eff := snap.ObservedAt.UTC()
			if !f.MarkConfirmed(ctx, id, eff.Unix()) {
				return mofang.Unconfirmed(id)
			}
			return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: id, EffectiveAt: &eff}, nil
		}
		if f.Step == "requested" {
			return mofang.Unconfirmed(id)
		}
		if err == nil && pendingRequest(info.Data()) {
			_ = f.Mark(ctx, "requested")
			return mofang.Unconfirmed(id)
		}
		return mofang.Unconfirmed("")
	}
	if errors.Is(err, mofang.ErrMissing) {
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	if err != nil {
		return mofang.Failure(err)
	}
	if !pendingRequest(info.Data()) {
		if !f.Mark(ctx, "requesting") {
			return mofang.Unconfirmed("")
		}
		body := s.WithSecurityVerification(mofang.Object{"host_id": n, "type": "Immediate", "suspend_reason": r.ReasonCode})
		res, err := s.Post(ctx, "/refund", body)
		if errors.Is(err, mofang.ErrHTTPMissing) {
			if !f.Reset(ctx) {
				return mofang.Unconfirmed("")
			}
			return upstream.OperationResult{}, upstream.ErrUnsupported
		}
		if err != nil {
			return f.FirstStepFailure(ctx, err)
		}
		if res.Flag("need_security_verify") || res.Data().Flag("need_security_verify") {
			return f.ResetRejected(ctx, upstream.ErrUnauthorized)
		}
	}
	if !f.Mark(ctx, "requested") {
		return mofang.Unconfirmed("")
	}
	return mofang.Unconfirmed(id)
}
