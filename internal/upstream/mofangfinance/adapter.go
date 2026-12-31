// Package mofangfinance implements the finance member API.
package mofangfinance

import (
	"context"
	"net/url"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

const PluginID = mofang.Finance

type Adapter struct{ *mofang.Client }

func New(load mofang.Loader, proxy *platform.OutboundProxy) *Adapter {
	return &Adapter{&mofang.Client{Plugin: PluginID, Load: load, Proxy: proxy}}
}

func cycle(unit string) string {
	return map[string]string{"month": "monthly", "quarter": "quarterly", "year": "annually"}[unit]
}

func pay(ctx context.Context, s *mofang.Session, d mofang.Object) bool {
	id := d.Str("invoice_id", "invoiceid")
	if mofang.Paid(d) || id == "" || id == "0" {
		return true
	}
	if !mofang.ValidID(id) {
		return false
	}
	res, err := s.Post(ctx, "/invoice/pay", mofang.Object{"invoice_id": id, "gateway": "credit", "use_credit": 1})
	return err == nil && res.Data().Str("code", "invoice_status") != "Unpaid"
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteSKU) || cycle(r.Cycle) == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	opts := r.Options
	if opts == nil {
		opts = map[string]string{}
	}
	cart, err := s.Post(ctx, "/cart/add_to_shop", mofang.Object{"checkout": 1, "pid": r.RemoteSKU, "billingcycle": cycle(r.Cycle), "configoption": opts})
	if err != nil {
		return mofang.Failure(err)
	}
	pos := cart.Data().Value("pos")
	if pos == nil {
		return mofang.Unconfirmed("")
	}
	order, err := s.Post(ctx, "/cart/settle", mofang.Object{"checkout": 1, "pos": pos})
	if err != nil {
		return mofang.Failure(err)
	}
	d := order.Data()
	invoice := d.Str("invoice_id", "invoiceid")
	if !mofang.ValidID(invoice) || !pay(ctx, s, d) {
		return mofang.Unconfirmed(invoice)
	}
	hosts, err := s.Get(ctx, "/host/list", url.Values{"invoice_id": {invoice}})
	if err != nil {
		return mofang.Unconfirmed(invoice)
	}
	for _, row := range hosts.Rows("list", "hosts", "host", "host_list") {
		h := mofang.Obj(row)
		if h.Str("invoice_id", "invoiceid") != invoice {
			continue
		}
		id := h.Str("id", "host_id", "hostid")
		if !mofang.ValidID(id) {
			continue
		}
		snap, _ := mofang.Snapshot(id, h.Str("domainstatus", "status"), h.Unix("nextduedate"))
		if snap.ExpiresAt == nil || !snap.Found {
			snap, _ = details(ctx, s, id)
		}
		snap.RemoteID = id
		return mofang.Confirm(snap, time.Time{}, invoice)
	}
	return mofang.Unconfirmed(invoice)
}

func (a *Adapter) Renew(ctx context.Context, r upstream.RenewRequest) (upstream.OperationResult, error) {
	id := r.Instance.RemoteID
	if !mofang.ValidID(id) || cycle(r.CycleUnit) == "" || r.CycleCount > 1 {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	prev := r.PreviousExpiresAt
	if prev.IsZero() {
		snap, err := details(ctx, s, id)
		if err != nil || snap.ExpiresAt == nil {
			return mofang.Unconfirmed("")
		}
		prev = *snap.ExpiresAt
	}
	order, err := s.Post(ctx, "/host/renew", mofang.Object{"hostid": id, "billingcycles": cycle(r.CycleUnit)})
	if err != nil {
		return mofang.Failure(err)
	}
	invoice := order.Data().Str("invoice_id", "invoiceid")
	if !pay(ctx, s, order.Data()) {
		return mofang.Unconfirmed(invoice)
	}
	snap, _ := details(ctx, s, id)
	snap.RemoteID = id
	return mofang.Confirm(snap, prev, invoice)
}
func details(ctx context.Context, s *mofang.Session, id string) (upstream.ServiceSnapshot, error) {
	res, err := s.Get(ctx, "/host/details", url.Values{"host_id": {id}})
	if err != nil {
		return upstream.ServiceSnapshot{}, err
	}
	h := mofang.Obj(res.Data()["host_data"])
	return mofang.Snapshot(id, h.Str("domainstatus"), h.Unix("nextduedate"))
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

func (a *Adapter) Power(ctx context.Context, r upstream.PowerRequest) (upstream.OperationResult, error) {
	switch r.Action {
	case "on", "off", "reboot", "hard_off":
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
	body["id"], body["func"], body["is_api"] = r.RemoteID, action, 1
	_, err = s.Post(ctx, "/provision/default", body)
	return mofang.Control(r.RemoteID, err)
}
