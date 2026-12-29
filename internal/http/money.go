package httpapi

import (
	"database/sql"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/ledger"
	"ds-panel/internal/orders"
	"ds-panel/internal/payments"
	"ds-panel/internal/platform"
)

func offset(r *http.Request) (int, error) {
	if r.URL.RawQuery == "" {
		return 0, nil
	}
	v, err := url.ParseQuery(r.URL.RawQuery)
	n, e := strconv.Atoi(v.Get("offset"))
	if err != nil || e != nil || len(v) != 1 || len(v["offset"]) != 1 || n < 0 || n > 1000000 {
		return 0, access.Problem{Status: 400, Code: "invalid_filter"}
	}
	return n, nil
}
func (a *auth) money(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	var credit payments.Credit
	var purchase orders.Change
	var reversal payments.Refund
	var event, permission string
	var form any
	switch r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/") {
	case "GET me/wallet":
		event, permission = "wallet.read", "shop.use"
	case "POST me/wallet/topup":
		event, permission, form = "wallet.topup", "shop.use", &credit
	case "POST orders/balance":
		event, permission, form = "order.balance", "shop.use", &purchase
	case "POST admin/orders/refund":
		event, permission, form = "admin.refund", "refund.review", &reversal
	case "GET admin/ledger":
		event, permission = "admin.ledger.read", "ledger.reconcile"
	case "POST admin/ledger/reconcile":
		event, permission, form = "admin.reconcile", "ledger.reconcile", &struct{}{}
	case "GET admin/jobs":
		event, permission = "admin.jobs.read", "outbox.read"
	default:
		return false
	}
	if form != nil && !decode(w, r, form, 4096) {
		return true
	}
	if event == "order.balance" {
		if !a.runSyncHook(w, r, run, token, "payment.beforeStart", "shop.use", map[string]any{
			"orderId": purchase.ID, "version": purchase.Version, "channel": "balance",
		}) {
			return true
		}
	}
	key := ""
	if headers := r.Header.Values("Idempotency-Key"); len(headers) == 1 {
		key = headers[0]
	}
	ctx := r.Context()
	if event == "admin.refund" {
		var actorID, reqID string
		check, err := identity.Audited(ctx, run.DB, token, "admin.refund.check", "refund.review", true, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID = actor.ID, audit.RequestID
			return payload{}, reversal.ID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		eng := a.paymentEngine(run)
		result, rfView, rerr := eng.InitiateOrderRefund(ctx, actorID, reqID, reversal, key)
		if rerr != nil {
			writePaymentErr(w, rerr)
			return true
		}
		body := payload{"settlement": result}
		if rfView != nil {
			body["refund"] = rfView
		}
		respond(w, 200, body)
		return true
	}
	out, err := identity.Audited(ctx, run.DB, token, event, permission, false, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
		book := ledger.Store{Tx: tx, Currency: run.Settings.Currency}
		service := payments.Store{Store: book, Actor: actor.ID, RequestID: audit.RequestID, Demo: a.demoTopUp && run.Settings.Mode == "demo"}
		start, err := offset(r)
		if err != nil {
			return nil, "", err
		}
		var result payments.Result
		switch event {
		case "wallet.read":
			wallet, err := book.Wallet(ctx, actor.ID, start)
			return payload{"wallet": wallet}, "", err
		case "admin.ledger.read":
			overview, err := book.Overview(ctx)
			return payload{"overview": overview}, "", err
		case "admin.jobs.read":
			jobs, err := platform.Queue(ctx, tx, start)
			return payload{"jobs": jobs}, "", err
		case "admin.reconcile":
			report, err := book.Reconcile(ctx, actor.ID, audit.RequestID)
			audit.Metadata["discrepancy"] = string(report.Differences) != "[]"
			return payload{"report": report}, report.ID, err
		case "wallet.topup":
			result, err = service.TopUp(ctx, credit, key)
		case "order.balance":
			result, err = service.Pay(ctx, purchase, key)
		case "admin.refund":
			result, err = service.Reverse(ctx, reversal, key)
			if err == nil {
				audit.Metadata["reason"] = reversal.Reason
			}
		}
		audit.Metadata["replay"] = result.Replay
		return payload{"settlement": result}, result.OrderID, err
	})
	if err != nil {
		reject(w, 503, "unavailable")
	} else {
		respond(w, out.Status, out.Body)
	}
	return true
}
