// Package payments settles only internal balance purchases and explicitly
// enabled demo credits. No browser input can select the settlement amount
// for a purchase or a reversal.
package payments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"regexp"
	"strconv"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/extensions"
	"ds-panel/internal/ledger"
	"ds-panel/internal/orders"
)

type Store struct {
	ledger.Store
	Actor, RequestID string
	Demo             bool
}
type Result struct {
	OrderID string `json:"orderId"`
	State   string `json:"payState"`
	Replay  bool   `json:"replay"`
}
type Credit struct {
	Amount string `json:"amountMinor"`
}
type Refund struct {
	orders.Change
	Reason string `json:"reason"`
}

var (
	validKey = regexp.MustCompile("^[a-zA-Z0-9._:-]{1,128}$")
	conflict = access.Problem{Status: 409, Code: "order_conflict"}
	invalid  = access.Problem{Status: 422, Code: "invalid_order"}
	missing  = access.Problem{Status: 404, Code: "not_found"}
)

type attempt struct {
	action, key string
	digest      [32]byte
}

// The outer authorization transaction serializes the principal. The order
// lock and unique settlement references also cover different acting staff.
func (s Store) begin(ctx context.Context, action, key, body string) (attempt, Result, error) {
	a := attempt{action, key, sha256.Sum256([]byte(body))}
	var res Result
	if !validKey.MatchString(key) {
		return a, res, access.Problem{Status: 400, Code: "idempotency_required"}
	}
	var digest []byte
	err := s.Tx.QueryRowContext(ctx, `SELECT k.request_digest,o.id,o.pay_state FROM idempotency_keys k
 JOIN orders o ON o.id=k.result_ref WHERE principal=$1 AND action=$2 AND key=$3`, s.Actor, action, key).Scan(&digest, &res.OrderID, &res.State)
	if errors.Is(err, sql.ErrNoRows) {
		return a, res, nil
	}
	if err != nil {
		return a, res, err
	}
	if !bytes.Equal(digest, a.digest[:]) {
		return a, Result{}, access.Problem{Status: 409, Code: "idempotency_conflict"}
	}
	res.Replay = true
	return a, res, nil
}

type order struct {
	id, user, kind, payment, original string
	amount                            int64
	version                           int64
	deliver                           bool
}

func (s Store) TopUp(ctx context.Context, in Credit, key string) (Result, error) {
	if !s.Demo {
		return Result{}, access.Problem{Status: 403, Code: "demo_disabled"}
	}
	amount, ok := ledger.Positive(in.Amount)
	if !ok {
		return Result{}, access.Problem{Status: 422, Code: "invalid_amount"}
	}
	a, res, err := s.begin(ctx, "demo.topup", key, in.Amount)
	if err != nil || res.Replay {
		return res, err
	}
	o := order{user: s.Actor, kind: "topup", amount: amount, version: 1}
	err = s.Tx.QueryRowContext(ctx, `INSERT INTO orders(user_id,kind,amount_minor,currency,delivery_state)
 SELECT $1,'topup',$2,$3,'not_required' FROM installation WHERE singleton AND environment='demo' RETURNING id`, s.Actor, amount, s.Currency).Scan(&o.id)
	if errors.Is(err, sql.ErrNoRows) {
		return res, access.Problem{Status: 403, Code: "demo_disabled"}
	}
	if err != nil {
		return res, err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO order_items(order_id,snapshot) SELECT id,
 jsonb_build_object('name','演示充值','amountMinor',amount_minor::text,'currency',currency) FROM orders WHERE id=$1`, o.id)
	if err != nil {
		return res, err
	}
	return s.settle(ctx, a, o, "demo", "wallet.credited", "")
}
func (s Store) Pay(ctx context.Context, in orders.Change, key string) (Result, error) {
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return Result{}, invalid
	}
	a, res, err := s.begin(ctx, "balance.pay", key, in.ID+"/"+strconv.FormatInt(in.Version, 10))
	if err != nil || res.Replay {
		return res, err
	}
	o := order{id: in.ID, user: s.Actor, version: in.Version}
	var ready bool
	err = s.Tx.QueryRowContext(ctx, `SELECT kind,amount_minor,kind IN ('purchase','renew') AND version=$3 AND currency=$4 AND pay_state='unpaid'
 AND expires_at>clock_timestamp() FROM orders WHERE id=$1 AND user_id=$2 FOR UPDATE`, in.ID, s.Actor, in.Version, s.Currency).Scan(&o.kind, &o.amount, &ready)
	if errors.Is(err, sql.ErrNoRows) {
		return res, missing
	}
	if err != nil {
		return res, err
	}
	if !ready {
		return res, conflict
	}
	var enabled bool
	var pluginID string
	var targetService sql.NullString
	if err = s.Tx.QueryRowContext(ctx, `SELECT a.status='enabled',a.plugin_id,i.target_service_id FROM order_items i JOIN product_mappings m ON m.id=i.mapping_id
 JOIN upstream_accounts a ON a.id=m.account_id WHERE i.order_id=$1 FOR SHARE OF a`, o.id).Scan(&enabled, &pluginID, &targetService); err != nil {
		return res, err
	}
	if !enabled {
		return res, catalog.Unavailable
	}
	o.deliver = pluginID != "placeholder"
	if o.deliver && pluginID == "mock" {
		var demo bool
		if err = s.Tx.QueryRowContext(ctx, "SELECT environment='demo' FROM installation WHERE singleton").Scan(&demo); err != nil {
			return res, err
		}
		if !demo {
			return res, access.Problem{Status: 403, Code: "mock_forbidden"}
		}
	}
	return s.settle(ctx, a, o, "balance", "order.paid", targetService.String)
}
func (s Store) settle(ctx context.Context, a attempt, o order, channel, event, targetService string) (Result, error) {
	var txn string
	// Inserting the unique payment owns its row before acquiring account locks.
	err := s.Tx.QueryRowContext(ctx, `INSERT INTO payments(order_id,kind,channel_id,attempt_no,provider_txn,amount_minor,currency,state,verified_at,txn_id)
 VALUES($1,$2,$3,(SELECT coalesce(max(attempt_no),0)+1 FROM payments WHERE order_id=$1),gen_random_uuid()::text,$4,$5,'succeeded',clock_timestamp(),gen_random_uuid())
 RETURNING id,txn_id`, o.id, o.kind, channel, o.amount, s.Currency).Scan(&o.payment, &txn)
	if err != nil {
		return Result{}, err
	}
	if err = s.Post(ctx, ledger.Posting{ID: txn, Key: "payment/" + o.id, Kind: o.kind, User: o.user, Amount: o.amount, RequestID: s.RequestID}); err != nil {
		return Result{}, err
	}
	// Lock service after order -> payment -> accounts to prevent renewing a terminating/terminated service.
	if o.kind == "renew" && targetService != "" {
		var status string
		var remoteID sql.NullString
		var activeTerminate bool
		err = s.Tx.QueryRowContext(ctx, `SELECT status,remote_id,
 EXISTS(SELECT FROM service_operations WHERE service_id=s.id AND action='terminate' AND state IN ('queued','running','pending','checking','uncertain','manual'))
 FROM services s WHERE id=$1 AND user_id=$2 FOR UPDATE`, targetService, o.user).Scan(&status, &remoteID, &activeTerminate)
		if errors.Is(err, sql.ErrNoRows) {
			return Result{}, missing
		}
		if err != nil {
			return Result{}, err
		}
		if status == "terminating" || status == "terminated" || !remoteID.Valid || activeTerminate {
			return Result{}, access.Problem{Status: 409, Code: "service_terminating"}
		}
	}
	err = s.Tx.QueryRowContext(ctx, `UPDATE orders SET settled_payment_id=$2,pay_state='paid',version=version+1
 WHERE id=$1 AND pay_state='unpaid' AND version=$3 AND expires_at>clock_timestamp() RETURNING version`, o.id, o.payment, o.version).Scan(&o.version)
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, conflict
	}
	if err != nil {
		return Result{}, err
	}
	return s.complete(ctx, a, o, txn, event, "paid")
}

func (s Store) Reverse(ctx context.Context, in Refund, key string) (Result, error) {
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return Result{}, invalid
	}
	switch in.Reason {
	case "duplicate", "undelivered", "reconciliation", "customer_request":
	default:
		return Result{}, access.Problem{Status: 422, Code: "reason_required"}
	}
	a, res, err := s.begin(ctx, "payment.reverse", key, in.ID+"/"+strconv.FormatInt(in.Version, 10)+"/"+in.Reason)
	if err != nil || res.Replay {
		return res, err
	}
	o := order{id: in.ID, version: in.Version}
	var ready bool
	err = s.Tx.QueryRowContext(ctx, `SELECT user_id,kind,amount_minor,coalesce(settled_payment_id::text,''),
 pay_state='paid' AND delivery_state IN ('waiting','not_required','failed') AND currency=$2 AND version=$3
 FROM orders WHERE id=$1 FOR UPDATE`, o.id, s.Currency, o.version).Scan(&o.user, &o.kind, &o.amount, &o.payment, &ready)
	if errors.Is(err, sql.ErrNoRows) {
		return res, missing
	}
	if err != nil {
		return res, err
	}
	if !ready {
		return res, conflict
	}
	var blockedOp bool
	if err = s.Tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM service_operations WHERE order_item_id=$1
 AND state IN ('queued','running','pending','checking','uncertain','succeeded'))`, o.id).Scan(&blockedOp); err != nil {
		return res, err
	}
	if blockedOp {
		return res, conflict
	}
	var txn string
	err = s.Tx.QueryRowContext(ctx, `SELECT txn_id,gen_random_uuid() FROM payments WHERE id=$1 AND order_id=$2 AND amount_minor=$3
 AND currency=$4 AND state='succeeded' FOR UPDATE`, o.payment, o.id, o.amount, s.Currency).Scan(&o.original, &txn)
	if err != nil {
		return res, err
	}
	if err = s.Post(ctx, ledger.Posting{ID: txn, Key: "refund/" + o.id, Kind: "reversal", User: o.user, Amount: o.amount, Original: o.original, RequestID: s.RequestID}); err != nil {
		return res, err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO refunds(payment_id,request_key,actor,reason,amount_minor,currency,state,txn_id,completed_at) VALUES($1,$2,$3,$4,$5,$6,'succeeded',$7,clock_timestamp())`, o.payment, key, s.Actor, in.Reason, o.amount, s.Currency, txn)
	if err != nil {
		return res, err
	}
	if o.kind == "purchase" {
		if _, err = s.Tx.ExecContext(ctx, `UPDATE services SET status='terminated',last_trusted_status='terminated',version=version+1,updated_at=clock_timestamp()
 WHERE origin_item_id=$1 AND remote_id IS NULL AND status<>'terminated'`, o.id); err != nil {
			return res, err
		}
	}
	if _, err = s.Tx.ExecContext(ctx, `UPDATE service_operations SET state='refunded',completed_at=coalesce(completed_at,clock_timestamp()),updated_at=clock_timestamp()
 WHERE order_item_id=$1 AND state IN ('rejected','manual')`, o.id); err != nil {
		return res, err
	}
	err = s.Tx.QueryRowContext(ctx, `UPDATE orders SET pay_state='refunded',delivery_state='not_required',version=version+1 WHERE id=$1 AND version=$2 AND pay_state='paid' RETURNING version`, o.id, o.version).Scan(&o.version)
	if err != nil {
		return res, err
	}
	return s.complete(ctx, a, o, txn, "order.refunded", "refunded")
}

func (s Store) complete(ctx context.Context, a attempt, o order, txn, event, state string) (Result, error) {
	_, err := s.Tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal,action,key,request_digest,result_ref) VALUES($1,$2,$3,$4,$5)`, s.Actor, a.action, a.key, a.digest[:], o.id)
	if err != nil {
		return Result{}, err
	}
	subscribers := "ARRAY['timeline','settlement']"
	if event == "order.paid" && o.deliver {
		subscribers = "ARRAY['timeline','settlement','delivery']"
	}
	_, err = s.Tx.ExecContext(ctx, `WITH emitted AS (
 INSERT INTO outbox_events(type,aggregate_id,sequence,txn_id,payload)
 VALUES($1,$2,$3,$4,jsonb_build_object('amountMinor',$5::text,'currency',$6::text)) RETURNING event_id
 ), fanout AS (
 INSERT INTO event_deliveries(event_id,subscriber) SELECT event_id,k FROM emitted CROSS JOIN unnest(`+subscribers+`) k
 RETURNING event_id,subscriber)
 INSERT INTO jobs(kind,dedupe_key,event_id,subscriber)
 SELECT 'outbox',event_id::text||'/'||subscriber,event_id,subscriber FROM fanout`, event, o.id, o.version, txn, strconv.FormatInt(o.amount, 10), s.Currency)
	if err != nil {
		return Result{}, err
	}
	pluginEvent := ""
	switch event {
	case "order.paid":
		pluginEvent = "order.paid"
	case "order.refunded":
		pluginEvent = "refund.succeeded"
	case "wallet.credited":
		pluginEvent = "balance.changed"
	}
	if pluginEvent != "" {
		if _, err = extensions.EmitEvent(ctx, s.Tx, pluginEvent, o.id, o.version, s.RequestID, map[string]any{
			"orderId": o.id, "kind": o.kind, "amountMinor": strconv.FormatInt(o.amount, 10), "currency": s.Currency,
		}); err != nil {
			return Result{}, err
		}
	}
	return Result{OrderID: o.id, State: state}, nil
}
