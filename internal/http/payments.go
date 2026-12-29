package httpapi

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/payments"
)

const paymentCallbackPrefix = "/api/v1/payments/callback/"

func isPaymentCallbackPath(path string) (string, bool) {
	if !strings.HasPrefix(path, paymentCallbackPrefix) {
		return "", false
	}
	id := strings.TrimPrefix(path, paymentCallbackPrefix)
	if id == "" || strings.Contains(id, "/") || !catalog.ValidID(id) {
		return "", false
	}
	return id, true
}

func (a *auth) paymentEngine(run *install.Runtime) *payments.Engine {
	providers := map[string]payments.Provider{}
	if run.Settings.Mode == "demo" {
		providers[payments.DemoPluginID] = &payments.DemoProvider{
			DB:          run.DB,
			Environment: run.Settings.Mode,
		}
	}
	return &payments.Engine{
		DB:          run.DB,
		Vault:       run.Vault,
		SiteID:      run.SiteID,
		Currency:    run.Settings.Currency,
		Environment: run.Settings.Mode,
		Registry: payments.Registry{
			Environment: run.Settings.Mode,
			Providers:   providers,
		},
	}
}

func writePaymentErr(w http.ResponseWriter, err error) {
	var prob access.Problem
	if errors.As(err, &prob) {
		reject(w, prob.Status, prob.Code)
		return
	}
	reject(w, 503, "unavailable")
}

// paymentCallback handles the exact machine-to-machine payment callback
// endpoint. Browser CSRF is exempted and browser session cookies are rejected
// before reaching this handler; raw body HMAC + timestamp verification is the
// sole authentication mechanism.
func (a *auth) paymentCallback(w http.ResponseWriter, r *http.Request, run *install.Runtime, channelID string) {
	if ct := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); ct != "application/json" {
		reject(w, 415, "unsupported_media_type")
		return
	}
	rawBody, err := io.ReadAll(io.LimitReader(r.Body, payments.MaxCallbackBodyBytes+1))
	if err != nil {
		reject(w, 400, "callback_invalid")
		return
	}
	if len(rawBody) == 0 || len(rawBody) > payments.MaxCallbackBodyBytes {
		reject(w, 400, "callback_invalid")
		return
	}
	headers := map[string]string{
		payments.HeaderSignature: r.Header.Get("X-DS-Signature"),
		payments.HeaderTimestamp: r.Header.Get("X-DS-Timestamp"),
	}
	var reqID string
	_ = run.DB.QueryRowContext(r.Context(), "SELECT gen_random_uuid()::text").Scan(&reqID)

	eng := a.paymentEngine(run)
	outcome, err := eng.ProcessCallback(r.Context(), channelID, rawBody, headers, reqID)
	if err != nil {
		writePaymentErr(w, err)
		return
	}
	respond(w, 200, payload{"received": true, "outcome": outcome})
}

func (a *auth) payments(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	route := r.Method + " " + strings.TrimPrefix(r.URL.Path, "/api/v1/")
	switch route {
	case "GET payments/channels",
		"GET orders/payments",
		"GET payments/checkout",
		"POST me/wallet/topup-order",
		"POST orders/checkout",
		"POST payments/demo/simulate",
		"GET admin/payments",
		"POST admin/payments/channels",
		"POST admin/payments/query",
		"POST admin/payments/refund",
		"POST admin/payments/refunds/query",
		"POST admin/payments/refunds/resolve":
	default:
		return false
	}

	ctx := r.Context()
	eng := a.paymentEngine(run)

	key := ""
	if headers := r.Header.Values("Idempotency-Key"); len(headers) == 1 {
		key = headers[0]
	}

	switch route {
	case "GET payments/channels":
		out, err := identity.Authorized(ctx, run.DB, token, "payment.channels.public", "shop.use", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
			list, err := eng.ListPublicChannels(ctx, tx)
			return payload{"channels": list}, "", err
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "GET orders/payments":
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 1 || len(q["id"]) != 1 || !catalog.ValidID(q.Get("id")) {
			reject(w, 400, "invalid_filter")
			return true
		}
		orderID := q.Get("id")
		out, err := identity.Authorized(ctx, run.DB, token, "order.payments.read", "shop.use", func(tx *sql.Tx, actor access.Account) (payload, string, error) {
			isAdmin := actor.Has("refund.review") || actor.Has("orders.read")
			pays, rfs, err := eng.ListOrderPayments(ctx, tx, orderID, actor.ID, isAdmin)
			return payload{"payments": pays, "refunds": rfs}, orderID, err
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "GET payments/checkout":
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(q) != 1 || len(q["attempt"]) != 1 || len(q.Get("attempt")) == 0 || len(q.Get("attempt")) > 128 {
			reject(w, 400, "invalid_filter")
			return true
		}
		attemptRef := q.Get("attempt")
		out, err := identity.Authorized(ctx, run.DB, token, "payment.checkout.read", "shop.use", func(tx *sql.Tx, actor access.Account) (payload, string, error) {
			pv, err := eng.GetCheckoutView(ctx, tx, actor.ID, attemptRef, actor.Has("refund.review"))
			return payload{"payment": pv}, pv.ID, err
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "POST me/wallet/topup-order":
		var in payments.Credit
		if !decode(w, r, &in, 4096) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "wallet.topup_order", "shop.use", false, func(tx *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			id, ver, replay, err := eng.CreateTopUpOrder(ctx, tx, actor.ID, in.Amount, key)
			if err != nil {
				return nil, "", err
			}
			audit.Metadata["replay"] = replay
			return payload{"order": payload{"id": id, "version": ver, "replay": replay}}, id, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "POST orders/checkout":
		var in payments.CheckoutInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		if !a.runSyncHook(w, r, run, token, "payment.beforeStart", "shop.use", map[string]any{
			"orderId": in.OrderID, "version": in.Version, "channelId": in.ChannelID,
		}) {
			return true
		}
		var actorID string
		check, err := identity.Audited(ctx, run.DB, token, "order.checkout", "shop.use", false, func(_ *sql.Tx, actor access.Account, _ identity.Audit) (payload, string, error) {
			actorID = actor.ID
			return payload{}, in.OrderID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		pv, err := eng.StartCheckout(ctx, actorID, in, key)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, payload{"payment": pv})
		return true

	case "POST payments/demo/simulate":
		var in payments.DemoSimulateInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		if run.Settings.Mode != "demo" {
			reject(w, 403, "demo_payment_forbidden")
			return true
		}
		var actorID, reqID string
		var isAdmin bool
		check, err := identity.Audited(ctx, run.DB, token, "payment.demo.simulate", "shop.use", false, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID, isAdmin = actor.ID, audit.RequestID, actor.Has("refund.review")
			return payload{}, in.AttemptRef, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		res, err := eng.DemoSimulate(ctx, actorID, reqID, in, isAdmin)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, res)
		return true

	case "GET admin/payments":
		q, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil {
			reject(w, 400, "invalid_filter")
			return true
		}
		var state, orderNo, channelID, evResult, refundState string
		var anomalies bool
		var start int
		for k, vs := range q {
			if len(vs) != 1 || len(vs[0]) > 128 || strings.ContainsRune(vs[0], 0) {
				reject(w, 400, "invalid_filter")
				return true
			}
			switch k {
			case "state":
				state = vs[0]
			case "anomalies":
				anomalies = vs[0] == "true" || vs[0] == "1"
			case "orderNo":
				orderNo = vs[0]
			case "channelId":
				channelID = vs[0]
			case "result":
				evResult = vs[0]
			case "refundState":
				refundState = vs[0]
			case "offset":
				n, e := strconv.Atoi(vs[0])
				if e != nil || n < 0 || n > 1000000 {
					reject(w, 400, "invalid_filter")
					return true
				}
				start = n
			default:
				reject(w, 400, "invalid_filter")
				return true
			}
		}
		out, err := identity.Authorized(ctx, run.DB, token, "admin.payments.read", "refund.review", func(tx *sql.Tx, actor access.Account) (payload, string, error) {
			channels, err := eng.ListChannels(ctx, tx)
			if err != nil {
				return nil, "", err
			}
			pays, err := eng.ListPayments(ctx, tx, state, anomalies, orderNo, start)
			if err != nil {
				return nil, "", err
			}
			events, err := eng.ListEvents(ctx, tx, channelID, evResult, start)
			if err != nil {
				return nil, "", err
			}
			rfs, err := eng.ListRefunds(ctx, tx, refundState, start)
			if err != nil {
				return nil, "", err
			}
			return payload{
				"channels":          channels,
				"payments":          pays,
				"events":            events,
				"refunds":           rfs,
				"canManageChannels": actor.Has("channels.manage"),
			}, "", nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "POST admin/payments/channels":
		var in payments.ChannelInput
		if !decode(w, r, &in, 8192) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "admin.payment.channel.save", "channels.manage", true, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			ch, err := eng.SaveChannel(ctx, tx, in)
			if err != nil {
				return nil, "", err
			}
			audit.Metadata["pluginId"] = ch.PluginID
			audit.Metadata["status"] = ch.Status
			return payload{"channel": ch}, ch.ID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
		} else {
			respond(w, out.Status, out.Body)
		}
		return true

	case "POST admin/payments/query":
		var in struct {
			PaymentID string `json:"paymentId"`
		}
		if !decode(w, r, &in, 4096) {
			return true
		}
		var actorID, reqID string
		check, err := identity.Audited(ctx, run.DB, token, "admin.payment.query", "refund.review", false, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID = actor.ID, audit.RequestID
			return payload{}, in.PaymentID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		res, err := eng.QueryPayment(ctx, actorID, in.PaymentID, reqID)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, payload{"query": res})
		return true

	case "POST admin/payments/refund":
		var in payments.PaymentRefundInput
		if !decode(w, r, &in, 4096) {
			return true
		}
		var actorID, reqID string
		check, err := identity.Audited(ctx, run.DB, token, "admin.payment.refund", "refund.review", true, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID = actor.ID, audit.RequestID
			return payload{}, in.PaymentID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		rv, err := eng.InitiatePaymentRefund(ctx, actorID, reqID, in, key, 0)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, payload{"refund": rv})
		return true

	case "POST admin/payments/refunds/query":
		var in struct {
			RefundID string `json:"refundId"`
		}
		if !decode(w, r, &in, 4096) {
			return true
		}
		var actorID, reqID string
		check, err := identity.Audited(ctx, run.DB, token, "admin.refund.query", "refund.review", false, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID = actor.ID, audit.RequestID
			return payload{}, in.RefundID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		rv, obs, err := eng.QueryRefund(ctx, actorID, in.RefundID, reqID)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, payload{"refund": rv, "observation": obs})
		return true

	case "POST admin/payments/refunds/resolve":
		var in struct {
			RefundID string `json:"refundId"`
			Action   string `json:"action"`
			Note     string `json:"note"`
		}
		if !decode(w, r, &in, 4096) {
			return true
		}
		var actorID, reqID string
		check, err := identity.Audited(ctx, run.DB, token, "admin.refund.resolve", "refund.review", true, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			actorID, reqID = actor.ID, audit.RequestID
			return payload{}, in.RefundID, nil
		})
		if err != nil {
			reject(w, 503, "unavailable")
			return true
		}
		if check.Status != 200 {
			respond(w, check.Status, check.Body)
			return true
		}
		rv, err := eng.ResolveManualRefund(ctx, actorID, reqID, in.RefundID, in.Action, in.Note)
		if err != nil {
			writePaymentErr(w, err)
			return true
		}
		respond(w, 200, payload{"refund": rv})
		return true
	}
	return false
}
