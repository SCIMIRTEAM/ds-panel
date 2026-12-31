// Package mofangv10 implements the V10 console member API.
package mofangv10

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/platform"
	"ds-panel/internal/upstream"
	"ds-panel/internal/upstream/mofang"
)

const PluginID = mofang.V10

var (
	errInvoiceUnpaid      = errors.New("V10 订单未付清")
	errPaymentUnconfirmed = errors.New("V10 未确认付款")
	errOrderMismatch      = errors.New("V10 订单信息不匹配")
	errOrderNotReady      = errors.New("V10 订单信息未就绪")
	errRenewAmbiguous     = errors.New("V10 续费周期不明确")
	errRenewNoCycle       = errors.New("V10 无对应续费周期")
)

type renewHint struct {
	hostID        string
	prevExpiresAt time.Time
	paid          bool
}

type Adapter struct {
	*mofang.Client
	mu         sync.Mutex
	renewHints map[string]renewHint
}

func New(load mofang.Loader, proxy *platform.OutboundProxy) *Adapter {
	return &Adapter{
		Client:     &mofang.Client{Plugin: PluginID, Load: load, Proxy: proxy},
		renewHints: map[string]renewHint{},
	}
}

func (a *Adapter) Capabilities(context.Context, upstream.AccountRef) (upstream.CapabilitySet, error) {
	caps := mofang.Capabilities(PluginID)
	caps.AsyncQuery = true
	caps.HostDetail = true
	caps.PowerStatus = true
	caps.OSList = true
	caps.ResetPassword = true
	caps.VNC = true
	return caps, nil
}

func (a *Adapter) putRenewHint(accountID, key string, hint renewHint) {
	if key == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.renewHints == nil || len(a.renewHints) >= 1024 {
		a.renewHints = map[string]renewHint{}
	}
	a.renewHints[accountID+":"+key] = hint
}

func (a *Adapter) getRenewHint(accountID, key string) (renewHint, bool) {
	if key == "" {
		return renewHint{}, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	h, ok := a.renewHints[accountID+":"+key]
	return h, ok
}

// Balance fetches GET /console/v1/account and converts data.account.credit
// (yuan) into minor currency units (cents).
func (a *Adapter) Balance(ctx context.Context, accountID string) (int64, error) {
	s, err := a.Open(ctx, accountID)
	if err != nil {
		return 0, err
	}
	res, err := s.Get(ctx, "/account", nil)
	if err != nil {
		return 0, err
	}
	acct := mofang.Obj(res.Data()["account"])
	if acct == nil {
		return 0, mofang.ErrResponse
	}
	return parseCentsSigned(acct.Str("credit"))
}

// pay sends POST /console/v1/pay with {id, gateway} only (no use_credit and no
// client_operate_password) and only accepts top-level code == "Paid".
func pay(ctx context.Context, s *mofang.Session, orderID string) error {
	if !mofang.ValidID(orderID) {
		return errOrderMismatch
	}
	res, err := s.Post(ctx, "/pay", mofang.Object{
		"id":      json.Number(orderID),
		"gateway": s.Gateway(),
	})
	if err != nil {
		return err
	}
	switch res.Str("code") {
	case "Paid":
		return nil
	case "Unpaid":
		return errInvoiceUnpaid
	default:
		return errPaymentUnconfirmed
	}
}

type orderInfo struct {
	ID     string
	Status string
	HostID string
}

func readOrder(ctx context.Context, s *mofang.Session, orderID string) (orderInfo, error) {
	if !mofang.ValidID(orderID) {
		return orderInfo{}, errOrderMismatch
	}
	res, err := s.Get(ctx, "/order/"+orderID, nil)
	if err != nil {
		return orderInfo{}, err
	}
	ord := mofang.Obj(res.Data()["order"])
	if ord == nil {
		return orderInfo{}, errOrderNotReady
	}
	oid := ord.Str("id")
	if oid != "" && oid != orderID {
		return orderInfo{}, errOrderMismatch
	}
	var hostID string
	for _, row := range ord.Rows("items") {
		h := mofang.Obj(row).Str("host_id")
		if !mofang.ValidID(h) {
			continue
		}
		if hostID != "" && h != hostID {
			return orderInfo{}, errOrderMismatch
		}
		hostID = h
	}
	return orderInfo{
		ID:     orderID,
		Status: ord.Str("status"),
		HostID: hostID,
	}, nil
}

func defaultUpstreamCycle(cycle string) string {
	switch strings.ToLower(strings.TrimSpace(cycle)) {
	case "month", "monthly":
		return "monthly"
	case "quarter", "quarterly":
		return "quarterly"
	case "year", "annually", "yearly":
		return "annually"
	}
	return ""
}

func buildProvisionOptions(cycle string, options map[string]string) mofang.Object {
	if _, isCloud := options["duration_id"]; isCloud {
		out := mofang.Object{
			"billing_cycle": "recurring_prepayment",
			"auto_renew":    0,
		}
		for k, v := range options {
			if k == "auto_renew" || k == "password" || k == "re_password" {
				continue
			}
			if mofang.ValidID(v) || v == "0" {
				out[k] = json.Number(v)
			} else {
				out[k] = v
			}
		}
		return out
	}

	upCycle := defaultUpstreamCycle(cycle)
	if c := strings.TrimSpace(options["cycle"]); c != "" {
		upCycle = c
	} else if c := strings.TrimSpace(options["billing_cycle"]); c != "" {
		upCycle = c
	}
	cfg := mofang.Object{}
	for k, v := range options {
		if k == "cycle" || k == "billing_cycle" || k == "auto_renew" || k == "password" || k == "re_password" {
			continue
		}
		if mofang.ValidID(v) || v == "0" {
			cfg[k] = json.Number(v)
		} else {
			cfg[k] = v
		}
	}
	var cycleVal any = upCycle
	if mofang.ValidID(upCycle) {
		cycleVal = json.Number(upCycle)
	}
	return mofang.Object{
		"configoption": cfg,
		"cycle":        cycleVal,
		"auto_renew":   0,
	}
}

func finishProvisionOrder(ctx context.Context, s *mofang.Session, orderID string) (upstream.OperationResult, error) {
	ord, err := readOrder(ctx, s, orderID)
	if errors.Is(err, errOrderMismatch) {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrInvalidEvidence,
			SafeMessage:  "V10 订单信息不匹配",
		}, nil
	}
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 订单查询失败，待核对",
		}, nil
	}
	return finishProvisionFromOrder(ctx, s, orderID, ord)
}

func finishProvisionFromOrder(ctx context.Context, s *mofang.Session, orderID string, ord orderInfo) (upstream.OperationResult, error) {
	if ord.Status != "" && ord.Status != "Paid" {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 订单付款尚未同步",
		}, nil
	}
	if ord.HostID == "" {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 订单尚未返回主机号",
		}, nil
	}
	info, err := readHost(ctx, s, ord.HostID)
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteID:     ord.HostID,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 主机信息待确认",
		}, nil
	}
	if info.Status == "failed" {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteID:     ord.HostID,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 上游开通失败",
		}, nil
	}
	if info.Status == "active" && info.ExpiresAt != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeSucceeded,
			RemoteID:     ord.HostID,
			RemoteTaskID: orderID,
			ExpiresAt:    info.ExpiresAt,
		}, nil
	}
	return upstream.OperationResult{
		Outcome:      upstream.OutcomePending,
		RemoteID:     ord.HostID,
		RemoteTaskID: orderID,
		SafeMessage:  "V10 主机开通中",
	}, nil
}

func (a *Adapter) Provision(ctx context.Context, r upstream.ProvisionRequest) (upstream.OperationResult, error) {
	if !mofang.ValidID(r.RemoteSKU) || !upstream.ValidCycle(r.Cycle) {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	s, err := a.Open(ctx, r.AccountID)
	if err != nil {
		return mofang.Failure(err)
	}
	settled, err := s.Post(ctx, "/product/settle", mofang.Object{
		"product_id":     json.Number(r.RemoteSKU),
		"config_options": buildProvisionOptions(r.Cycle, r.Options),
		"qty":            1,
	})
	if err != nil {
		return mofang.Failure(err)
	}
	orderID := settled.Data().Str("order_id")
	if !mofang.ValidID(orderID) {
		return mofang.Unconfirmed("")
	}
	// Checkpoint semantics: once settle returned an order ID, no subsequent
	// failure may return Rejected or cause re-settlement.
	if err := pay(ctx, s, orderID); err != nil {
		if errors.Is(err, errInvoiceUnpaid) {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomePending,
				RemoteTaskID: orderID,
				SafeMessage:  "V10 订单待支付",
			}, nil
		}
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 订单付款结果待核对",
		}, nil
	}
	return finishProvisionOrder(ctx, s, orderID)
}

func exactRenewNames(cycleUnit string) []string {
	switch cycleUnit {
	case "month":
		return []string{"month", "monthly", "月付"}
	case "quarter":
		return []string{"quarter", "quarterly", "季付"}
	case "year":
		return []string{"year", "annually", "yearly", "年付"}
	}
	return nil
}

// matchRenewCycle selects the upstream billing_cycle from GET /host/{id}/renew:
// exact cycle match takes priority; otherwise a unique matching duration is used.
func matchRenewCycle(d mofang.Object, cycleUnit string) (string, error) {
	if d == nil {
		return "", errRenewNoCycle
	}
	rows := d.Rows("host")
	if len(rows) == 0 {
		rows = d.Rows("billing_cycles", "cycles", "list")
	}
	exact := exactRenewNames(cycleUnit)
	var match string
	matches := 0
	for _, raw := range rows {
		row := mofang.Obj(raw)
		if row == nil {
			continue
		}
		cycle := strings.TrimSpace(row.Str("billing_cycle"))
		if cycle == "" {
			continue
		}
		if _, err := parseCents(row.Str("price")); err != nil {
			continue
		}
		dur := row.Int("duration")
		if !MatchesDuration(cycleUnit, dur) {
			continue
		}
		for _, name := range exact {
			if strings.EqualFold(cycle, name) {
				return cycle, nil
			}
		}
		if dur > 0 {
			matches++
			match = cycle
		}
	}
	if matches > 1 {
		return "", errRenewAmbiguous
	}
	if match == "" {
		return "", errRenewNoCycle
	}
	return match, nil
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
	before, err := readHost(ctx, s, id)
	if err != nil {
		return mofang.Failure(err)
	}
	if before.RenewForbidden {
		return mofang.Rejected(upstream.ErrNotSupported)
	}
	if before.ExpiresAt == nil {
		return mofang.Rejected(upstream.ErrInvalidRequest)
	}
	prev := r.PreviousExpiresAt
	if prev.IsZero() {
		prev = *before.ExpiresAt
	}

	path := "/host/" + id + "/renew"
	renewPage, err := s.Get(ctx, path, nil)
	if err != nil {
		return mofang.Failure(err)
	}
	d := renewPage.Data()
	if renewPage.Flag("renew_forbidden") || d.Flag("renew_forbidden") || mofang.Obj(d["host"]).Flag("renew_forbidden") {
		return mofang.Rejected(upstream.ErrNotSupported)
	}
	cycle, err := matchRenewCycle(d, r.CycleUnit)
	if err != nil {
		res, _ := mofang.Rejected(upstream.ErrInvalidRequest)
		res.SafeMessage = err.Error()
		return res, nil
	}

	postRes, err := s.Post(ctx, path, s.WithOperatePassword(mofang.Object{"billing_cycle": cycle}))
	if err != nil {
		return mofang.Failure(err)
	}

	orderID := postRes.Data().Str("order_id")
	if orderID != "" && orderID != "0" {
		if !mofang.ValidID(orderID) {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				RemoteID:    id,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "V10 续费订单号无效",
			}, nil
		}
		a.putRenewHint(r.Instance.AccountID, orderID, renewHint{hostID: id, prevExpiresAt: prev})
		if err := pay(ctx, s, orderID); err != nil {
			if errors.Is(err, errInvoiceUnpaid) {
				return upstream.OperationResult{
					Outcome:      upstream.OutcomePending,
					RemoteID:     id,
					RemoteTaskID: orderID,
					SafeMessage:  "V10 续费订单待支付",
				}, nil
			}
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteID:     id,
				RemoteTaskID: orderID,
				ErrorCode:    upstream.ErrUnavailable,
				SafeMessage:  "V10 续费付款结果待核对",
			}, nil
		}
		a.putRenewHint(r.Instance.AccountID, orderID, renewHint{hostID: id, prevExpiresAt: prev, paid: true})
		after, err := readHost(ctx, s, id)
		if err == nil && after.ExpiresAt != nil && after.ExpiresAt.After(prev) {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeSucceeded,
				RemoteID:     id,
				RemoteTaskID: orderID,
				ExpiresAt:    after.ExpiresAt,
			}, nil
		}
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteID:     id,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 续费后到期时间尚未推进",
		}, nil
	}

	// No order_id returned: verify whether host due_time advanced.
	taskID := "host:" + id
	a.putRenewHint(r.Instance.AccountID, taskID, renewHint{hostID: id, prevExpiresAt: prev})
	after, err := readHost(ctx, s, id)
	if err == nil && after.ExpiresAt != nil && after.ExpiresAt.After(prev) {
		return upstream.OperationResult{
			Outcome:   upstream.OutcomeSucceeded,
			RemoteID:  id,
			ExpiresAt: after.ExpiresAt,
		}, nil
	}
	return upstream.OperationResult{
		Outcome:      upstream.OutcomePending,
		RemoteID:     id,
		RemoteTaskID: taskID,
		SafeMessage:  "V10 续费后到期时间尚未推进",
	}, nil
}

// LookupOperation resumes a pending/uncertain provision or renewal using the
// persisted order ID in RemoteTaskID, never calling /product/settle or
// /host/{id}/renew again.
func (a *Adapter) LookupOperation(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	switch ref.Action {
	case "provision":
		return a.lookupProvision(ctx, ref)
	case "renew":
		return a.lookupRenew(ctx, ref)
	default:
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
}

func (a *Adapter) lookupProvision(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	orderID := strings.TrimSpace(ref.RemoteTaskID)
	if !mofang.ValidID(orderID) {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrInvalidEvidence,
			SafeMessage: "V10 缺少订单号，无法对查",
		}, nil
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 对查连接失败",
		}, nil
	}
	ord, err := readOrder(ctx, s, orderID)
	if errors.Is(err, errOrderMismatch) {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrInvalidEvidence,
			SafeMessage:  "V10 订单信息不匹配",
		}, nil
	}
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 订单查询失败，待核对",
		}, nil
	}
	if ord.Status != "" && ord.Status != "Paid" {
		if err := pay(ctx, s, orderID); err != nil {
			if errors.Is(err, errInvoiceUnpaid) {
				return upstream.OperationResult{
					Outcome:      upstream.OutcomePending,
					RemoteTaskID: orderID,
					SafeMessage:  "V10 订单待支付",
				}, nil
			}
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteTaskID: orderID,
				ErrorCode:    upstream.ErrUnavailable,
				SafeMessage:  "V10 订单付款结果待核对",
			}, nil
		}
		return finishProvisionOrder(ctx, s, orderID)
	}
	return finishProvisionFromOrder(ctx, s, orderID, ord)
}

func (a *Adapter) lookupRenew(ctx context.Context, ref upstream.OperationRef) (upstream.OperationResult, error) {
	task := strings.TrimSpace(ref.RemoteTaskID)
	if task == "" {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrInvalidEvidence,
			SafeMessage: "V10 缺少续费任务号，无法对查",
		}, nil
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: task,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 续费对查连接失败",
		}, nil
	}
	if hostID, ok := strings.CutPrefix(task, "host:"); ok {
		if !mofang.ValidID(hostID) {
			return upstream.OperationResult{
				Outcome:     upstream.OutcomeUnknown,
				ErrorCode:   upstream.ErrInvalidEvidence,
				SafeMessage: "V10 续费对查实例号无效",
			}, nil
		}
		hint, hasHint := a.getRenewHint(ref.AccountID, task)
		after, err := readHost(ctx, s, hostID)
		if err != nil {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteID:     hostID,
				RemoteTaskID: task,
				ErrorCode:    upstream.ErrUnavailable,
				SafeMessage:  "V10 续费主机查询失败",
			}, nil
		}
		if after.ExpiresAt == nil || (hasHint && !after.ExpiresAt.After(hint.prevExpiresAt)) {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomePending,
				RemoteID:     hostID,
				RemoteTaskID: task,
				SafeMessage:  "V10 续费后到期时间尚未推进",
			}, nil
		}
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeSucceeded,
			RemoteID:     hostID,
			RemoteTaskID: task,
			ExpiresAt:    after.ExpiresAt,
		}, nil
	}

	if !mofang.ValidID(task) {
		return upstream.OperationResult{
			Outcome:     upstream.OutcomeUnknown,
			ErrorCode:   upstream.ErrInvalidEvidence,
			SafeMessage: "V10 续费订单号无效",
		}, nil
	}
	orderID := task
	hint, hasHint := a.getRenewHint(ref.AccountID, orderID)

	ord, err := readOrder(ctx, s, orderID)
	if errors.Is(err, errOrderMismatch) {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrInvalidEvidence,
			SafeMessage:  "V10 续费订单信息不匹配",
		}, nil
	}
	if errors.Is(err, mofang.ErrMissing) && hasHint {
		if !hint.paid {
			if payErr := pay(ctx, s, orderID); payErr != nil {
				if errors.Is(payErr, errInvoiceUnpaid) {
					return upstream.OperationResult{
						Outcome:      upstream.OutcomePending,
						RemoteID:     hint.hostID,
						RemoteTaskID: orderID,
						SafeMessage:  "V10 续费订单待支付",
					}, nil
				}
				return upstream.OperationResult{
					Outcome:      upstream.OutcomeUnknown,
					RemoteID:     hint.hostID,
					RemoteTaskID: orderID,
					ErrorCode:    upstream.ErrUnavailable,
					SafeMessage:  "V10 续费付款结果待核对",
				}, nil
			}
			hint.paid = true
			a.putRenewHint(ref.AccountID, orderID, hint)
		}
		ord = orderInfo{ID: orderID, Status: "Paid", HostID: hint.hostID}
	} else if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteID:     hint.hostID,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 续费订单查询失败",
		}, nil
	} else if ord.Status != "" && ord.Status != "Paid" {
		if payErr := pay(ctx, s, orderID); payErr != nil {
			if errors.Is(payErr, errInvoiceUnpaid) {
				return upstream.OperationResult{
					Outcome:      upstream.OutcomePending,
					RemoteID:     hint.hostID,
					RemoteTaskID: orderID,
					SafeMessage:  "V10 续费订单待支付",
				}, nil
			}
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteID:     hint.hostID,
				RemoteTaskID: orderID,
				ErrorCode:    upstream.ErrUnavailable,
				SafeMessage:  "V10 续费付款结果待核对",
			}, nil
		}
		ord, err = readOrder(ctx, s, orderID)
		if errors.Is(err, errOrderMismatch) {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteTaskID: orderID,
				ErrorCode:    upstream.ErrInvalidEvidence,
				SafeMessage:  "V10 续费订单信息不匹配",
			}, nil
		}
		if err != nil {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomeUnknown,
				RemoteID:     hint.hostID,
				RemoteTaskID: orderID,
				ErrorCode:    upstream.ErrUnavailable,
				SafeMessage:  "V10 续费订单查询失败",
			}, nil
		}
		if ord.Status != "" && ord.Status != "Paid" {
			return upstream.OperationResult{
				Outcome:      upstream.OutcomePending,
				RemoteID:     hint.hostID,
				RemoteTaskID: orderID,
				SafeMessage:  "V10 续费订单付款尚未同步",
			}, nil
		}
	}

	hostID := ord.HostID
	if hostID != "" && hasHint && hostID != hint.hostID {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrInvalidEvidence,
			SafeMessage:  "V10 续费订单与主机不匹配",
		}, nil
	}
	if hostID == "" {
		hostID = hint.hostID
	}
	if !mofang.ValidID(hostID) {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 续费订单尚未关联主机",
		}, nil
	}

	after, err := readHost(ctx, s, hostID)
	if err != nil {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomeUnknown,
			RemoteID:     hostID,
			RemoteTaskID: orderID,
			ErrorCode:    upstream.ErrUnavailable,
			SafeMessage:  "V10 续费主机查询失败",
		}, nil
	}
	if after.ExpiresAt == nil || (hasHint && !after.ExpiresAt.After(hint.prevExpiresAt)) {
		return upstream.OperationResult{
			Outcome:      upstream.OutcomePending,
			RemoteID:     hostID,
			RemoteTaskID: orderID,
			SafeMessage:  "V10 续费后到期时间尚未推进",
		}, nil
	}
	return upstream.OperationResult{
		Outcome:      upstream.OutcomeSucceeded,
		RemoteID:     hostID,
		RemoteTaskID: orderID,
		ExpiresAt:    after.ExpiresAt,
	}, nil
}

type RefundInfo struct {
	AllowRefund bool
	AmountMinor int64
	RawStatus   string
}

// RefundInfo queries GET /console/v1/refund/host/{id}/refund as a read-only
// helper. Terminate remains unsupported and never triggers refunds or deletion.
func (a *Adapter) RefundInfo(ctx context.Context, ref upstream.InstanceRef) (RefundInfo, error) {
	if !mofang.ValidID(ref.RemoteID) {
		return RefundInfo{}, mofang.ErrResponse
	}
	s, err := a.Open(ctx, ref.AccountID)
	if err != nil {
		return RefundInfo{}, err
	}
	res, err := s.Get(ctx, "/refund/host/"+ref.RemoteID+"/refund", nil)
	if err != nil {
		return RefundInfo{}, err
	}
	d := res.Data()
	info := RefundInfo{
		AllowRefund: d.Flag("allow_refund"),
		RawStatus:   d.Str("status"),
	}
	if rawAmt := d.Str("refund_amount", "amount"); rawAmt != "" {
		if amt, err := parseCents(rawAmt); err == nil {
			info.AmountMinor = amt
		}
	}
	return info, nil
}
