// Package mofangfinance implements the finance member API.
package mofangfinance

import (
	"context"
	"net/url"
	"strconv"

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

func pay(ctx context.Context, s *mofang.Session, id string) (mofang.Object, error) {
	return s.PayInvoice(ctx, id)
}

func positions(v any) []int {
	rows, ok := v.([]any)
	if !ok {
		rows = []any{v}
	}
	if len(rows) == 0 || len(rows) > 100 {
		return nil
	}
	out := make([]int, len(rows))
	for i, row := range rows {
		n, err := strconv.ParseUint(mofang.Text(row), 10, 31)
		if err != nil {
			return nil
		}
		out[i] = int(n)
	}
	return out
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteSKU) || cycle(r.Cycle) == "" {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := a.Begin(ctx, r.AccountID, "provision", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" {
		return f.Confirm(ctx, upstream.ServiceSnapshot{})
	}
	if f.Step == "adding" || f.Step == "settling" {
		return mofang.Unconfirmed("")
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	if f.Step == "" {
		opts := map[string]string{}
		body := mofang.Object{"checkout": 1, "pid": r.RemoteSKU, "billingcycle": cycle(r.Cycle), "configoption": opts}
		if r.CustomerRef != "" {
			body["host"] = r.CustomerRef
		}
		for k, v := range r.Options {
			if k == "host" {
				body["host"] = v
			} else {
				opts[k] = v
			}
		}
		if !f.Mark(ctx, "adding") {
			return mofang.Unconfirmed("")
		}
		cart, err := s.Post(ctx, "/cart/add_to_shop", body)
		if err != nil {
			return f.FirstStepFailure(ctx, err)
		}
		posVal := cart.Data().Value("pos")
		if posVal == nil {
			posVal = cart.Value("pos")
		}
		if !f.RecordPositions(ctx, "added", positions(posVal)) {
			return mofang.Unconfirmed("")
		}
	}
	if f.Step == "added" {
		if len(f.Positions) == 0 || !f.Mark(ctx, "settling") {
			return mofang.Unconfirmed("")
		}
		order, err := s.Post(ctx, "/cart/settle", mofang.Object{"checkout": 1, "pos": f.Positions})
		if err != nil {
			return mofang.Unconfirmed("")
		}
		d := order.Data()
		if !f.RecordOrder(ctx, "settled", d.Str("invoice_id", "invoiceid"), mofang.Paid(d)) {
			return mofang.Unconfirmed("")
		}
	}
	invoice := f.Order
	if !mofang.ValidID(invoice) || !f.Pay(ctx, s, pay) {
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
		if snap.Status != upstream.StatusActive || snap.ExpiresAt == nil || !snap.Found {
			snap, _ = details(ctx, s, id)
		}
		snap.RemoteID = id
		return f.Confirm(ctx, snap)
	}
	return mofang.Unconfirmed(invoice)
}

func (a *Adapter) Renew(ctx context.Context, r upstream.RenewRequest) (upstream.OperationResult, error) {
	return a.RenewHost(ctx, r, details, func(context.Context, *mofang.Session) (string, mofang.Object, error) {
		return "/host/renew", mofang.Object{"hostid": r.Instance.RemoteID, "billingcycles": cycle(r.CycleUnit)}, nil
	}, pay)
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
	id := r.OSID
	if image := mofang.ParseImage(id); image.ID != "" {
		id = image.ID
	}
	if !mofang.ValidID(id) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	body := mofang.Object{"os": id, "port": 22}
	if r.Password != "" {
		body["password"] = r.Password
	}
	return a.control(ctx, r.Instance, "reinstall", body)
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
