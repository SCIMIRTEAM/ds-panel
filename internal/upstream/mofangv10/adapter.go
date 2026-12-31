// Package mofangv10 implements the V10 console member API.
package mofangv10

import (
	"context"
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
func pay(ctx context.Context, s *mofang.Session, d mofang.Object) bool {
	id := d.Str("order_id", "id")
	if mofang.Paid(d) || id == "" || id == "0" {
		return true
	}
	if !mofang.ValidID(id) {
		return false
	}
	res, err := s.Post(ctx, "/pay", s.WithOperatePassword(mofang.Object{"id": id, "gateway": "credit", "use_credit": 1}))
	return err == nil && res.Data().Str("code", "order_status") != "Unpaid" && res.Str("code") != "Unpaid"
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteSKU) || !upstream.ValidCycle(r.Cycle) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	opts := mofang.Object{}
	for k, v := range r.Options {
		opts[k] = v
	}
	opts["billing_cycle"] = r.Cycle
	settled, err := s.Post(ctx, "/product/settle", mofang.Object{"product_id": r.RemoteSKU, "config_options": opts, "qty": 1})
	if err != nil {
		return mofang.Failure(err)
	}
	d := settled.Data()
	orderID := d.Str("order_id", "id")
	if !mofang.ValidID(orderID) || !pay(ctx, s, d) {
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
	return mofang.Confirm(snap, time.Time{}, orderID)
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
	id := r.Instance.RemoteID
	if !mofang.ValidID(id) || !upstream.ValidCycle(r.CycleUnit) || r.CycleCount > 1 {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	path := "/host/" + id + "/renew"
	res, err := s.Get(ctx, path, nil)
	if err != nil {
		return mofang.Failure(err)
	}
	d := res.Data()
	if d.Flag("renew_forbidden") || mofang.Obj(d["host"]).Flag("renew_forbidden") {
		return mofang.Rejected(upstream.ErrNotSupported)
	}
	cycle := renewCycle(d, r.CycleUnit)
	if cycle == "" {
		cycle = renewCycle(mofang.Obj(d["host"]), r.CycleUnit)
	}
	if cycle == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	prev := r.PreviousExpiresAt
	if prev.IsZero() {
		snap, err := details(ctx, s, id)
		if err != nil || snap.ExpiresAt == nil {
			return mofang.Unconfirmed("")
		}
		prev = *snap.ExpiresAt
	}
	order, err := s.Post(ctx, path, s.WithOperatePassword(mofang.Object{"billing_cycle": cycle}))
	if err != nil {
		return mofang.Failure(err)
	}
	orderID := order.Data().Str("order_id")
	if orderID != "" && !pay(ctx, s, order.Data()) {
		return mofang.Unconfirmed(orderID)
	}
	snap, _ := details(ctx, s, id)
	snap.RemoteID = id
	return mofang.Confirm(snap, prev, orderID)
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
	return mofang.Snapshot(id, h.Str("status"), h.Unix("due_time"))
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
