package payments

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/extensions"
	"ds-panel/internal/ledger"
	"github.com/lib/pq"
)

type CheckoutInput struct {
	OrderID   string `json:"orderId"`
	Version   int64  `json:"version"`
	ChannelID string `json:"channelId"`
}

type PaymentView struct {
	ID                  string          `json:"id"`
	OrderID             string          `json:"orderId"`
	OrderNo             string          `json:"orderNo"`
	OrderKind           string          `json:"orderKind"`
	OrderPayState       string          `json:"orderPayState"`
	UserID              string          `json:"userId,omitempty"`
	ChannelID           string          `json:"channelId"`
	ChannelName         string          `json:"channelName"`
	PluginID            string          `json:"pluginId"`
	AccountRef          string          `json:"accountRef,omitempty"`
	AttemptNo           int             `json:"attemptNo"`
	AttemptRef          string          `json:"attemptRef"`
	ProviderTxn         string          `json:"providerTxn,omitempty"`
	AmountMinor         string          `json:"amountMinor"`
	Currency            string          `json:"currency"`
	ExpectedAmountMinor string          `json:"expectedAmountMinor,omitempty"`
	ExpectedCurrency    string          `json:"expectedCurrency,omitempty"`
	State               string          `json:"state"`
	AnomalyReason       string          `json:"anomalyReason,omitempty"`
	AnomalyDetail       json.RawMessage `json:"anomalyDetail,omitempty"`
	CheckoutURL         string          `json:"checkoutUrl,omitempty"`
	RemoteRef           string          `json:"remoteRef,omitempty"`
	LastError           string          `json:"lastError,omitempty"`
	VerifiedAt          *time.Time      `json:"verifiedAt,omitempty"`
	ExpiresAt           *time.Time      `json:"expiresAt,omitempty"`
	CreatedAt           time.Time       `json:"createdAt"`
	RefundState         string          `json:"refundState,omitempty"`
	RefundNo            string          `json:"refundNo,omitempty"`
	Refundable          bool            `json:"refundable"`
}

type EventView struct {
	ID           string          `json:"id"`
	ChannelID    string          `json:"channelId"`
	ChannelName  string          `json:"channelName"`
	EventKey     string          `json:"eventKey"`
	EventKind    string          `json:"eventKind"`
	ProviderTxn  string          `json:"providerTxn,omitempty"`
	AttemptRef   string          `json:"attemptRef,omitempty"`
	OrderID      string          `json:"orderId,omitempty"`
	PaymentID    string          `json:"paymentId,omitempty"`
	RefundID     string          `json:"refundId,omitempty"`
	NoticeStatus string          `json:"noticeStatus"`
	AmountMinor  string          `json:"amountMinor,omitempty"`
	Currency     string          `json:"currency,omitempty"`
	Result       string          `json:"result"`
	Detail       json.RawMessage `json:"detail,omitempty"`
	ReceivedAt   time.Time       `json:"receivedAt"`
}

type RefundView struct {
	ID          string     `json:"id"`
	RefundNo    string     `json:"refundNo"`
	PaymentID   string     `json:"paymentId"`
	OrderID     string     `json:"orderId"`
	OrderNo     string     `json:"orderNo"`
	ChannelID   string     `json:"channelId"`
	ChannelName string     `json:"channelName"`
	ProviderTxn string     `json:"providerTxn,omitempty"`
	RequestKey  string     `json:"requestKey"`
	Actor       string     `json:"actor"`
	Reason      string     `json:"reason"`
	Note        string     `json:"note,omitempty"`
	AmountMinor string     `json:"amountMinor"`
	Currency    string     `json:"currency"`
	State       string     `json:"state"`
	RemoteRef   string     `json:"remoteRef,omitempty"`
	HeldMinor   string     `json:"heldMinor"`
	LastError   string     `json:"lastError,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	CompletedAt *time.Time `json:"completedAt,omitempty"`
	Replay      bool       `json:"replay,omitempty"`
}

type CallbackOutcome struct {
	EventKey  string `json:"eventKey"`
	Result    string `json:"result"`
	OrderID   string `json:"orderId,omitempty"`
	PaymentID string `json:"paymentId,omitempty"`
	RefundID  string `json:"refundId,omitempty"`
	Replay    bool   `json:"replay"`
}

type QueryPaymentOutcome struct {
	Observation PaymentObservation `json:"observation"`
	Result      string             `json:"result"`
	Payment     PaymentView        `json:"payment"`
}

type PaymentRefundInput struct {
	PaymentID string `json:"paymentId"`
	Reason    string `json:"reason"`
	Note      string `json:"note"`
}

type DemoSimulateInput struct {
	AttemptRef  string `json:"attemptRef"`
	RefundNo    string `json:"refundNo"`
	Scenario    string `json:"scenario"` // paid|failed|delayed_paid|duplicate|amount_mismatch|currency_mismatch|second_payment|refund_succeeded|refund_failed|refund_pending|refund_stale_pending|refund_stale_failed
	AmountMinor string `json:"amountMinor,omitempty"`
	Currency    string `json:"currency,omitempty"`
	EventKey    string `json:"eventKey,omitempty"`
}

// CreateTopUpOrder creates an unpaid wallet top-up order to be paid through an
// enabled external payment channel. Balance can never pay a top-up order.
func (e *Engine) CreateTopUpOrder(ctx context.Context, tx *sql.Tx, userID, amountStr, key string) (string, int64, bool, error) {
	amount, ok := ledger.Positive(amountStr)
	if !ok {
		return "", 0, false, access.Problem{Status: 422, Code: "invalid_amount"}
	}
	if !validKey.MatchString(key) {
		return "", 0, false, access.Problem{Status: 400, Code: "idempotency_required"}
	}
	digest := sha256.Sum256([]byte("topup/" + amountStr + "/" + e.Currency))
	var existingDigest []byte
	var existingID string
	var existingVer int64
	err := tx.QueryRowContext(ctx, `SELECT k.request_digest,o.id,o.version FROM idempotency_keys k
 JOIN orders o ON o.id=k.result_ref WHERE k.principal=$1 AND k.action='topup.create' AND k.key=$2`, userID, key).Scan(&existingDigest, &existingID, &existingVer)
	if err == nil {
		if !bytes.Equal(existingDigest, digest[:]) {
			return "", 0, false, access.Problem{Status: 409, Code: "idempotency_conflict"}
		}
		return existingID, existingVer, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, err
	}
	var frozen bool
	if err = tx.QueryRowContext(ctx, "SELECT frozen FROM ledger_control WHERE currency=$1 FOR SHARE", e.Currency).Scan(&frozen); err != nil {
		return "", 0, false, err
	}
	if frozen {
		return "", 0, false, access.Problem{Status: 409, Code: "ledger_frozen"}
	}
	var hasChannel bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM payment_channels WHERE status='enabled' AND secret_ref IS NOT NULL)`).Scan(&hasChannel); err != nil {
		return "", 0, false, err
	}
	if !hasChannel {
		return "", 0, false, access.Problem{Status: 409, Code: "payment_unconfigured"}
	}
	var orderID string
	var version int64
	err = tx.QueryRowContext(ctx, `INSERT INTO orders(user_id,kind,amount_minor,currency,delivery_state)
 VALUES($1,'topup',$2,$3,'not_required') RETURNING id,version`, userID, amount, e.Currency).Scan(&orderID, &version)
	if err != nil {
		return "", 0, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO order_items(order_id,snapshot)
 SELECT id,jsonb_build_object('name','余额充值','amountMinor',amount_minor::text,'currency',currency)
 FROM orders WHERE id=$1`, orderID); err != nil {
		return "", 0, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal,action,key,request_digest,result_ref)
 VALUES($1,'topup.create',$2,$3,$4)`, userID, key, digest[:], orderID); err != nil {
		return "", 0, false, err
	}
	return orderID, version, false, nil
}

// StartCheckout persists a pending payment attempt inside a short transaction
// and calls provider.CreateCheckout outside the database transaction.
func (e *Engine) StartCheckout(ctx context.Context, userID string, in CheckoutInput, key string) (PaymentView, error) {
	if !catalog.ValidID(in.OrderID) || !catalog.ValidID(in.ChannelID) || in.Version < 1 {
		return PaymentView{}, invalid
	}
	if !validKey.MatchString(key) {
		return PaymentView{}, access.Problem{Status: 400, Code: "idempotency_required"}
	}

	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return PaymentView{}, err
	}
	defer tx.Rollback()

	// Lock order first per PLAN.md 5.2 lock order.
	var orderNo, kind string
	var amount int64
	var ready bool
	var expiresAt time.Time
	err = tx.QueryRowContext(ctx, `SELECT order_no,kind,amount_minor,expires_at,
 version=$3 AND currency=$4 AND pay_state='unpaid' AND expires_at>clock_timestamp()
 FROM orders WHERE id=$1 AND user_id=$2 FOR UPDATE`, in.OrderID, userID, in.Version, e.Currency).Scan(
		&orderNo, &kind, &amount, &expiresAt, &ready,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PaymentView{}, missing
	}
	if err != nil {
		return PaymentView{}, err
	}
	if !ready {
		return PaymentView{}, conflict
	}
	if amount <= 0 {
		return PaymentView{}, access.Problem{Status: 422, Code: "invalid_amount"}
	}

	// Verify ledger not frozen.
	var frozen bool
	if err = tx.QueryRowContext(ctx, "SELECT frozen FROM ledger_control WHERE currency=$1 FOR SHARE", e.Currency).Scan(&frozen); err != nil {
		return PaymentView{}, err
	}
	if frozen {
		return PaymentView{}, access.Problem{Status: 409, Code: "ledger_frozen"}
	}

	// For purchase/renew verify upstream enabled and service not terminating.
	if kind == "purchase" || kind == "renew" {
		var enabled bool
		var upPlugin string
		var targetService sql.NullString
		if err = tx.QueryRowContext(ctx, `SELECT a.status='enabled',a.plugin_id,i.target_service_id
 FROM order_items i JOIN product_mappings m ON m.id=i.mapping_id
 JOIN upstream_accounts a ON a.id=m.account_id WHERE i.order_id=$1 FOR SHARE OF a`, in.OrderID).Scan(&enabled, &upPlugin, &targetService); err != nil {
			return PaymentView{}, err
		}
		if !enabled {
			return PaymentView{}, catalog.Unavailable
		}
		if upPlugin == "mock" && e.Environment != "demo" {
			return PaymentView{}, access.Problem{Status: 403, Code: "mock_forbidden"}
		}
		if kind == "renew" && targetService.Valid {
			var status string
			var remoteID sql.NullString
			var activeTerm bool
			if err = tx.QueryRowContext(ctx, `SELECT status,remote_id,
 EXISTS(SELECT FROM service_operations WHERE service_id=s.id AND action='terminate' AND state IN ('queued','running','pending','checking','uncertain','manual'))
 FROM services s WHERE id=$1 AND user_id=$2 FOR UPDATE`, targetService.String, userID).Scan(&status, &remoteID, &activeTerm); err != nil {
				return PaymentView{}, err
			}
			if status == "terminating" || status == "terminated" || !remoteID.Valid || activeTerm {
				return PaymentView{}, access.Problem{Status: 409, Code: "service_terminating"}
			}
		}
	}

	// Validate enabled channel + provider + secret.
	var ch channelRecord
	var cfgRaw []byte
	err = tx.QueryRowContext(ctx, `SELECT id,plugin_id,account_ref,name,status,secret_ref,config,version
 FROM payment_channels WHERE id=$1 FOR SHARE`, in.ChannelID).Scan(
		&ch.id, &ch.pluginID, &ch.accountRef, &ch.name, &ch.status, &ch.secretRef, &cfgRaw, &ch.version,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return PaymentView{}, missing
	}
	if err != nil {
		return PaymentView{}, err
	}
	if isDemoPlugin(ch.pluginID) && e.Environment != "demo" {
		return PaymentView{}, ErrDemoForbidden
	}
	if ch.status != "enabled" {
		return PaymentView{}, ErrChannelDisabled
	}
	if !ch.secretRef.Valid {
		return PaymentView{}, ErrChannelSecretMissing
	}
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return PaymentView{}, err
	}
	ch.config = map[string]any{}
	_ = json.Unmarshal(cfgRaw, &ch.config)

	// Reuse existing pending checkout attempt on idempotent key replay.
	reqDigest := sha256.Sum256([]byte("checkout/" + in.OrderID + "/" + strconv.FormatInt(in.Version, 10) + "/" + in.ChannelID))
	var prevDigest []byte
	var prevOrder string
	err = tx.QueryRowContext(ctx, `SELECT request_digest,result_ref FROM idempotency_keys
 WHERE principal=$1 AND action='payment.checkout' AND key=$2`, userID, key).Scan(&prevDigest, &prevOrder)
	if err == nil {
		if !bytes.Equal(prevDigest, reqDigest[:]) {
			return PaymentView{}, access.Problem{Status: 409, Code: "idempotency_conflict"}
		}
		// Return the latest attempt for this order+channel.
		var payID string
		if err = tx.QueryRowContext(ctx, `SELECT id FROM payments WHERE order_id=$1 AND payment_channel_id=$2 ORDER BY attempt_no DESC LIMIT 1`, in.OrderID, in.ChannelID).Scan(&payID); err == nil {
			view, verr := e.getPaymentView(ctx, tx, payID, false)
			if verr == nil {
				return view, nil
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return PaymentView{}, err
	}

	var payID, attemptRef string
	err = tx.QueryRowContext(ctx, `INSERT INTO payments(order_id,kind,channel_id,payment_channel_id,account_ref,attempt_no,amount_minor,currency,state,expires_at)
 VALUES($1,$2,$3,$4,$5,(SELECT coalesce(max(attempt_no),0)+1 FROM payments WHERE order_id=$1),$6,$7,'pending',$8)
 RETURNING id,attempt_ref`,
		in.OrderID, kind, ch.id, ch.id, ch.accountRef, amount, e.Currency, expiresAt).Scan(&payID, &attemptRef)
	if err != nil {
		return PaymentView{}, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal,action,key,request_digest,result_ref)
 VALUES($1,'payment.checkout',$2,$3,$4) ON CONFLICT DO NOTHING`, userID, key, reqDigest[:], in.OrderID); err != nil {
		return PaymentView{}, err
	}
	if err = tx.Commit(); err != nil {
		return PaymentView{}, err
	}

	// Invoke provider outside DB transaction.
	_, secret, err := e.loadChannelWithSecret(ctx, ch.id)
	if err != nil {
		return PaymentView{}, err
	}
	defer clear(secret)

	res, callErr := provider.CreateCheckout(ctx, PaymentIntent{
		ChannelID:   ch.id,
		AccountRef:  ch.accountRef,
		OrderID:     in.OrderID,
		OrderNo:     orderNo,
		AttemptRef:  attemptRef,
		AmountMinor: amount,
		Currency:    e.Currency,
		ExpiresAt:   expiresAt.UTC(),
		Config:      ch.config,
		Secret:      secret,
	})

	utx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return PaymentView{}, err
	}
	defer utx.Rollback()
	if callErr != nil {
		_, _ = utx.ExecContext(ctx, `UPDATE payments SET state='failed',last_error=$2,updated_at=clock_timestamp() WHERE id=$1 AND state='pending'`,
			payID, truncateMsg(callErr.Error()))
		_, _ = extensions.EmitEvent(ctx, utx, "payment.failed", in.OrderID, in.Version, "", map[string]any{
			"orderId": in.OrderID, "paymentId": payID, "reason": "checkout_failed",
		})
		_ = utx.Commit()
		return PaymentView{}, access.Problem{Status: 502, Code: "checkout_failed"}
	}
	exp := res.ExpiresAt.UTC()
	if exp.IsZero() {
		exp = expiresAt.UTC()
	}
	if _, err = utx.ExecContext(ctx, `UPDATE payments SET checkout_url=$2,remote_ref=$3,expires_at=$4,updated_at=clock_timestamp()
 WHERE id=$1 AND state='pending'`, payID, res.CheckoutURL, res.RemoteRef, exp); err != nil {
		return PaymentView{}, err
	}
	view, err := e.getPaymentView(ctx, utx, payID, false)
	if err != nil {
		return PaymentView{}, err
	}
	return view, utx.Commit()
}

// ProcessCallback verifies a raw machine callback request, deduplicates by
// (channel_id, event_key) + payload_digest, and routes payment or refund
// notices through the core settlement and anomaly state machines.
func (e *Engine) ProcessCallback(ctx context.Context, channelID string, rawBody []byte, headers map[string]string, requestID string) (CallbackOutcome, error) {
	if !catalog.ValidID(channelID) {
		return CallbackOutcome{}, missing
	}
	ch, secret, err := e.loadChannelWithSecret(ctx, channelID)
	if err != nil {
		return CallbackOutcome{}, err
	}
	defer clear(secret)
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return CallbackOutcome{}, err
	}

	notice, verifyErr := provider.VerifyCallback(ctx, CallbackEnvelope{
		ChannelID:  ch.id,
		AccountRef: ch.accountRef,
		RawBody:    rawBody,
		Headers:    headers,
		Now:        time.Now().UTC(),
		MaxSkew:    DefaultCallbackSkew,
		Secret:     secret,
	})
	if verifyErr != nil {
		e.auditCallbackFailure(ctx, ch.id, requestID, "payment.callback_rejected", map[string]any{"reason": safeErrorCode(verifyErr)})
		return CallbackOutcome{}, verifyErr
	}

	digest := sha256.Sum256(rawBody)
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return CallbackOutcome{}, err
	}
	defer tx.Rollback()

	// Serialize concurrent deliveries of the exact same (channel_id, event_key).
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", "ds-panel/pay-ev/"+ch.id+"/"+notice.EventKey); err != nil {
		return CallbackOutcome{}, err
	}

	// Check event deduplication first.
	var prevDigest []byte
	var prevResult string
	var prevOrder, prevPay, prevRefund sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT payload_digest,result,order_id,payment_id,refund_id
 FROM payment_events WHERE channel_id=$1 AND event_key=$2`, ch.id, notice.EventKey).Scan(
		&prevDigest, &prevResult, &prevOrder, &prevPay, &prevRefund,
	)
	if err == nil {
		if !bytes.Equal(prevDigest, digest[:]) {
			tx.Rollback()
			e.auditCallbackFailure(ctx, ch.id, requestID, "payment.callback_conflict", map[string]any{"eventKey": notice.EventKey})
			return CallbackOutcome{}, ErrCallbackConflict
		}
		return CallbackOutcome{
			EventKey:  notice.EventKey,
			Result:    prevResult,
			OrderID:   prevOrder.String,
			PaymentID: prevPay.String,
			RefundID:  prevRefund.String,
			Replay:    true,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return CallbackOutcome{}, err
	}

	// Verify channel accountRef matches configured merchant account.
	if notice.AccountRef != ch.accountRef {
		if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest[:], "", "", "", "rejected_account", map[string]any{
			"expectedAccount": ch.accountRef, "actualAccount": notice.AccountRef,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		if err = insertAudit(ctx, tx, nil, "payment.callback_account_mismatch", ch.id, "failure", requestID, map[string]any{
			"eventKey": notice.EventKey,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		if err = tx.Commit(); err != nil {
			return CallbackOutcome{}, err
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "rejected_account"}, access.Problem{Status: 422, Code: "account_mismatch"}
	}

	var outcome CallbackOutcome
	switch notice.EventKind {
	case "payment":
		outcome, err = e.applyPaymentNotice(ctx, tx, ch, notice, digest[:], requestID, true)
	case "refund":
		outcome, err = e.applyRefundNotice(ctx, tx, ch, notice, digest[:], requestID, true)
	default:
		return CallbackOutcome{}, ErrCallbackPayload
	}
	if err != nil {
		return CallbackOutcome{}, err
	}
	if err = tx.Commit(); err != nil {
		return CallbackOutcome{}, err
	}
	return outcome, nil
}

// applyPaymentNotice settles or records anomalies for a verified payment notice
// inside an active transaction, enforcing PLAN.md lock order:
// orders -> payments -> accounts (sorted) -> services.
func (e *Engine) applyPaymentNotice(ctx context.Context, tx *sql.Tx, ch channelRecord, notice VerifiedNotice, digest []byte, requestID string, recordEvent bool) (CallbackOutcome, error) {
	// Locate target order via attempt_ref or provider_txn (read-only lookup before locking order!).
	var orderID, matchedPayID string
	if notice.AttemptRef != "" {
		err := tx.QueryRowContext(ctx, `SELECT id,order_id FROM payments WHERE attempt_ref=$1 AND payment_channel_id=$2`,
			notice.AttemptRef, ch.id).Scan(&matchedPayID, &orderID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CallbackOutcome{}, err
		}
	}
	if orderID == "" && notice.ProviderTxn != "" {
		err := tx.QueryRowContext(ctx, `SELECT id,order_id FROM payments WHERE channel_id=$1 AND provider_txn=$2`,
			ch.id, notice.ProviderTxn).Scan(&matchedPayID, &orderID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CallbackOutcome{}, err
		}
	}
	if orderID == "" {
		if recordEvent {
			if err := insertPaymentEvent(ctx, tx, ch.id, notice, digest, "", "", "", "rejected_not_found", map[string]any{}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "rejected_not_found"}, nil
	}

	// Lock 1: Lock the order row first!
	var ord struct {
		id, userID, kind, currency, payState, deliveryState string
		amount                                              int64
		version                                             int64
		expiresAt, now                                      time.Time
		settledPaymentID                                    sql.NullString
	}
	err := tx.QueryRowContext(ctx, `SELECT id,user_id,kind,amount_minor,currency,pay_state,delivery_state,settled_payment_id,version,expires_at,clock_timestamp()
 FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(
		&ord.id, &ord.userID, &ord.kind, &ord.amount, &ord.currency, &ord.payState, &ord.deliveryState, &ord.settledPaymentID, &ord.version, &ord.expiresAt, &ord.now,
	)
	if err != nil {
		return CallbackOutcome{}, err
	}

	// Lock 2: Check deduplication by (channel_id, provider_txn) under lock!
	if notice.ProviderTxn != "" {
		var dupPayID, dupState string
		err = tx.QueryRowContext(ctx, `SELECT id,state FROM payments WHERE channel_id=$1 AND provider_txn=$2 FOR UPDATE`,
			ch.id, notice.ProviderTxn).Scan(&dupPayID, &dupState)
		if err == nil && (dupState == "succeeded" || dupState == "suspense" || dupState == "mismatch") {
			if recordEvent {
				if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, ord.id, dupPayID, "", "ignored_duplicate", map[string]any{
					"reason": "provider_txn_already_processed",
				}); err != nil {
					return CallbackOutcome{}, err
				}
			}
			return CallbackOutcome{EventKey: notice.EventKey, Result: "ignored_duplicate", OrderID: ord.id, PaymentID: dupPayID, Replay: true}, nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return CallbackOutcome{}, err
		}
	}

	// Lock matched attempt if present.
	var matchedState string
	var matchedProvTxn sql.NullString
	var matchedTxnID sql.NullString
	if matchedPayID != "" {
		err = tx.QueryRowContext(ctx, `SELECT state,provider_txn,txn_id FROM payments WHERE id=$1 FOR UPDATE`, matchedPayID).Scan(&matchedState, &matchedProvTxn, &matchedTxnID)
		if err != nil {
			return CallbackOutcome{}, err
		}
	}

	// Non-paid statuses.
	if notice.Status == "pending" {
		return CallbackOutcome{EventKey: notice.EventKey, Result: "ignored_duplicate", OrderID: ord.id, PaymentID: matchedPayID}, nil
	}
	if notice.Status == "failed" || notice.Status == "expired" {
		if matchedPayID != "" && matchedState == "pending" {
			if _, err = tx.ExecContext(ctx, `UPDATE payments SET state=$2,provider_txn=coalesce(provider_txn,nullif($3,'')),last_error=$4,updated_at=clock_timestamp()
 WHERE id=$1 AND state='pending'`, matchedPayID, notice.Status, notice.ProviderTxn, truncateMsg(notice.FailureCode)); err != nil {
				return CallbackOutcome{}, err
			}
			_, _ = extensions.EmitEvent(ctx, tx, "payment.failed", ord.id, ord.version, requestID, map[string]any{
				"orderId": ord.id, "paymentId": matchedPayID, "status": notice.Status, "code": notice.FailureCode,
			})
		}
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, ord.id, matchedPayID, "", "failed", map[string]any{
				"failureCode": notice.FailureCode,
			}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "failed", OrderID: ord.id, PaymentID: matchedPayID}, nil
	}

	// Helper to persist payment row for anomaly or settlement without clobbering
	// an already-posted or different-provider_txn payment row.
	canReuseMatched := matchedPayID != "" && matchedTxnID.Valid == false && (!matchedProvTxn.Valid || matchedProvTxn.String == notice.ProviderTxn) && matchedState != "succeeded" && matchedState != "suspense" && matchedState != "mismatch"

	persistPayment := func(state, anomalyReason string, detail map[string]any, txnID sql.NullString) (string, error) {
		detRaw, _ := json.Marshal(detail)
		if canReuseMatched {
			_, err := tx.ExecContext(ctx, `UPDATE payments
 SET provider_txn=$2,amount_minor=$3,currency=$4,state=$5,verified_at=clock_timestamp(),txn_id=$6,
 expected_amount_minor=$7,expected_currency=$8,anomaly_reason=$9,anomaly_detail=$10::jsonb,updated_at=clock_timestamp()
 WHERE id=$1`,
				matchedPayID, notice.ProviderTxn, notice.AmountMinor, notice.Currency, state, txnID,
				ord.amount, ord.currency, anomalyReason, string(detRaw))
			return matchedPayID, err
		}
		var newID string
		err := tx.QueryRowContext(ctx, `INSERT INTO payments(order_id,kind,channel_id,payment_channel_id,account_ref,attempt_no,provider_txn,amount_minor,currency,state,verified_at,txn_id,expected_amount_minor,expected_currency,anomaly_reason,anomaly_detail)
 VALUES($1,$2,$3,$4,$5,(SELECT coalesce(max(attempt_no),0)+1 FROM payments WHERE order_id=$1),$6,$7,$8,$9,clock_timestamp(),$10,$11,$12,$13,$14::jsonb)
 RETURNING id`,
			ord.id, ord.kind, ch.id, ch.id, ch.accountRef, notice.ProviderTxn, notice.AmountMinor, notice.Currency,
			state, txnID, ord.amount, ord.currency, anomalyReason, string(detRaw)).Scan(&newID)
		return newID, err
	}

	// Case (b): Currency or amount mismatch -> NEVER settle order! Record traceable mismatch (+ suspense ledger if same site currency).
	if notice.Currency != ord.currency || notice.AmountMinor != ord.amount {
		reason := "amount_mismatch"
		if notice.Currency != ord.currency {
			reason = "currency_mismatch"
		}
		detail := map[string]any{
			"expectedAmountMinor": strconv.FormatInt(ord.amount, 10),
			"actualAmountMinor":   strconv.FormatInt(notice.AmountMinor, 10),
			"expectedCurrency":    ord.currency,
			"actualCurrency":      notice.Currency,
			"eventKey":            notice.EventKey,
		}
		var txnID sql.NullString
		var payID string
		if notice.Currency == e.Currency && notice.AmountMinor > 0 {
			var tid string
			if err = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&tid); err != nil {
				return CallbackOutcome{}, err
			}
			txnID = sql.NullString{String: tid, Valid: true}
			payID, err = persistPayment("mismatch", reason, detail, txnID)
			if err != nil {
				return CallbackOutcome{}, err
			}
			book := ledger.Store{Tx: tx, Currency: e.Currency}
			if err = book.Post(ctx, ledger.Posting{
				ID: tid, Key: "suspense/" + payID, Kind: "suspense", Amount: notice.AmountMinor, RequestID: requestID,
			}); err != nil {
				return CallbackOutcome{}, err
			}
		} else {
			payID, err = persistPayment("mismatch", reason, detail, sql.NullString{})
			if err != nil {
				return CallbackOutcome{}, err
			}
		}
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, ord.id, payID, "", "mismatch", detail); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if err = insertAudit(ctx, tx, nil, "payment.mismatch", ord.id, "failure", requestID, map[string]any{
			"paymentId": payID, "reason": reason, "providerTxn": notice.ProviderTxn,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		_, _ = extensions.EmitEvent(ctx, tx, "payment.failed", ord.id, ord.version, requestID, map[string]any{
			"orderId": ord.id, "paymentId": payID, "reason": reason,
		})
		return CallbackOutcome{EventKey: notice.EventKey, Result: "mismatch", OrderID: ord.id, PaymentID: payID}, nil
	}

	// Case (d): Second real payment on an already-settled order -> divert to suspense!
	// Case (c): Late payment on a cancelled or expired order -> divert to suspense, never revive!
	suspenseReason := ""
	switch {
	case ord.settledPaymentID.Valid || ord.payState == "paid" || ord.payState == "refund_pending" || ord.payState == "refunded":
		suspenseReason = "duplicate_payment"
	case ord.payState == "cancelled":
		suspenseReason = "late_cancelled"
	case ord.payState == "expired" || !ord.expiresAt.After(ord.now):
		suspenseReason = "late_expired"
		if ord.payState == "unpaid" {
			if _, err = tx.ExecContext(ctx, `UPDATE orders SET pay_state='expired',delivery_state='not_required',version=version+1 WHERE id=$1 AND pay_state='unpaid'`, ord.id); err != nil {
				return CallbackOutcome{}, err
			}
		}
	}

	// Also check if renew target service is already terminating/terminated; if so, divert to suspense!
	var deliver bool
	var targetService sql.NullString
	if suspenseReason == "" && (ord.kind == "purchase" || ord.kind == "renew") {
		var upPlugin string
		if err = tx.QueryRowContext(ctx, `SELECT a.plugin_id,i.target_service_id
 FROM order_items i JOIN product_mappings m ON m.id=i.mapping_id
 JOIN upstream_accounts a ON a.id=m.account_id WHERE i.order_id=$1`, ord.id).Scan(&upPlugin, &targetService); err != nil {
			return CallbackOutcome{}, err
		}
		deliver = upPlugin != "placeholder"
		if ord.kind == "renew" && targetService.Valid {
			var status string
			var remoteID sql.NullString
			var activeTerm bool
			if err = tx.QueryRowContext(ctx, `SELECT status,remote_id,
 EXISTS(SELECT FROM service_operations WHERE service_id=s.id AND action='terminate' AND state IN ('queued','running','pending','checking','uncertain','manual'))
 FROM services s WHERE id=$1`, targetService.String).Scan(&status, &remoteID, &activeTerm); err != nil {
				return CallbackOutcome{}, err
			}
			if status == "terminating" || status == "terminated" || !remoteID.Valid || activeTerm {
				suspenseReason = "late_cancelled"
			}
		}
	}

	if suspenseReason != "" {
		detail := map[string]any{
			"orderPayState":    ord.payState,
			"settledPaymentId": ord.settledPaymentID.String,
			"eventKey":         notice.EventKey,
		}
		var tid string
		if err = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&tid); err != nil {
			return CallbackOutcome{}, err
		}
		payID, err := persistPayment("suspense", suspenseReason, detail, sql.NullString{String: tid, Valid: true})
		if err != nil {
			return CallbackOutcome{}, err
		}
		book := ledger.Store{Tx: tx, Currency: e.Currency}
		if err = book.Post(ctx, ledger.Posting{
			ID: tid, Key: "suspense/" + payID, Kind: "suspense", Amount: notice.AmountMinor, RequestID: requestID,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, ord.id, payID, "", "suspense", detail); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if err = insertAudit(ctx, tx, nil, "payment.suspense", ord.id, "failure", requestID, map[string]any{
			"paymentId": payID, "reason": suspenseReason, "providerTxn": notice.ProviderTxn,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "suspense", OrderID: ord.id, PaymentID: payID}, nil
	}

	// Normal settlement! Exact lock order: order (locked) -> payment -> accounts (sorted) -> service (for renew).
	var tid string
	if err = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&tid); err != nil {
		return CallbackOutcome{}, err
	}
	payID, err := persistPayment("succeeded", "", map[string]any{}, sql.NullString{String: tid, Valid: true})
	if err != nil {
		return CallbackOutcome{}, err
	}
	ledgerKind := "topup"
	outboxEvent := "wallet.credited"
	pluginEvent := "balance.changed"
	switch ord.kind {
	case "purchase":
		ledgerKind, outboxEvent, pluginEvent = "external_purchase", "order.paid", "order.paid"
	case "renew":
		ledgerKind, outboxEvent, pluginEvent = "external_renew", "order.paid", "order.paid"
	}
	book := ledger.Store{Tx: tx, Currency: e.Currency}
	if err = book.Post(ctx, ledger.Posting{
		ID: tid, Key: "payment/" + ord.id, Kind: ledgerKind, User: ord.userID, Amount: ord.amount, RequestID: requestID,
	}); err != nil {
		return CallbackOutcome{}, err
	}
	if ord.kind == "renew" && targetService.Valid {
		// Re-lock service after accounts per canonical lock order.
		var st string
		if err = tx.QueryRowContext(ctx, "SELECT status FROM services WHERE id=$1 FOR UPDATE", targetService.String).Scan(&st); err != nil {
			return CallbackOutcome{}, err
		}
		if st == "terminating" || st == "terminated" {
			return CallbackOutcome{}, access.Problem{Status: 409, Code: "service_terminating"}
		}
	}
	var nextVer int64
	if err = tx.QueryRowContext(ctx, `UPDATE orders SET settled_payment_id=$2,pay_state='paid',version=version+1
 WHERE id=$1 AND pay_state='unpaid' AND settled_payment_id IS NULL RETURNING version`, ord.id, payID).Scan(&nextVer); err != nil {
		return CallbackOutcome{}, err
	}
	subscribers := "ARRAY['timeline','settlement']"
	if outboxEvent == "order.paid" && deliver {
		subscribers = "ARRAY['timeline','settlement','delivery']"
	}
	if _, err = tx.ExecContext(ctx, `WITH emitted AS (
 INSERT INTO outbox_events(type,aggregate_id,sequence,txn_id,payload)
 VALUES($1,$2,$3,$4,jsonb_build_object('amountMinor',$5::text,'currency',$6::text,'channelId',$7::text)) RETURNING event_id
 ), fanout AS (
 INSERT INTO event_deliveries(event_id,subscriber) SELECT event_id,k FROM emitted CROSS JOIN unnest(`+subscribers+`) k
 RETURNING event_id,subscriber)
 INSERT INTO jobs(kind,dedupe_key,event_id,subscriber)
 SELECT 'outbox',event_id::text||'/'||subscriber,event_id,subscriber FROM fanout`,
		outboxEvent, ord.id, nextVer, tid, strconv.FormatInt(ord.amount, 10), e.Currency, ch.id); err != nil {
		return CallbackOutcome{}, err
	}
	if _, err = extensions.EmitEvent(ctx, tx, pluginEvent, ord.id, nextVer, requestID, map[string]any{
		"orderId": ord.id, "kind": ord.kind, "amountMinor": strconv.FormatInt(ord.amount, 10), "currency": e.Currency, "channelId": ch.id,
	}); err != nil {
		return CallbackOutcome{}, err
	}
	if recordEvent {
		if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, ord.id, payID, "", "settled", map[string]any{
			"txnId": tid,
		}); err != nil {
			return CallbackOutcome{}, err
		}
	}
	if err = insertAudit(ctx, tx, nil, "payment.settled", ord.id, "success", requestID, map[string]any{
		"paymentId": payID, "channelId": ch.id, "providerTxn": notice.ProviderTxn,
	}); err != nil {
		return CallbackOutcome{}, err
	}
	return CallbackOutcome{EventKey: notice.EventKey, Result: "settled", OrderID: ord.id, PaymentID: payID}, nil
}

// QueryPayment actively polls the payment channel for a pending/uncertain
// payment attempt and runs any verified paid/failed/expired observation through
// the exact same core settlement and anomaly state machine as callbacks.
func (e *Engine) QueryPayment(ctx context.Context, actor, paymentID, requestID string) (QueryPaymentOutcome, error) {
	if !catalog.ValidID(paymentID) {
		return QueryPaymentOutcome{}, invalid
	}
	rtx, err := e.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return QueryPaymentOutcome{}, err
	}
	var chID sql.NullString
	var attemptRef, remoteRef string
	var provTxn sql.NullString
	err = rtx.QueryRowContext(ctx, `SELECT payment_channel_id,attempt_ref,remote_ref,provider_txn FROM payments WHERE id=$1`, paymentID).Scan(
		&chID, &attemptRef, &remoteRef, &provTxn,
	)
	rtx.Rollback()
	if errors.Is(err, sql.ErrNoRows) {
		return QueryPaymentOutcome{}, missing
	}
	if err != nil {
		return QueryPaymentOutcome{}, err
	}
	if !chID.Valid {
		return QueryPaymentOutcome{}, access.Problem{Status: 409, Code: "internal_channel_no_query"}
	}
	ch, secret, err := e.loadChannelWithSecret(ctx, chID.String)
	if err != nil {
		return QueryPaymentOutcome{}, err
	}
	defer clear(secret)
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return QueryPaymentOutcome{}, err
	}

	obs, err := provider.QueryPayment(ctx, PaymentRef{
		ChannelID:   ch.id,
		AccountRef:  ch.accountRef,
		AttemptRef:  attemptRef,
		ProviderTxn: provTxn.String,
		RemoteRef:   remoteRef,
		Config:      ch.config,
		Secret:      secret,
	})
	if err != nil {
		return QueryPaymentOutcome{}, access.Problem{Status: 502, Code: "query_failed"}
	}
	if obs.AccountRef != "" && obs.AccountRef != ch.accountRef {
		return QueryPaymentOutcome{}, access.Problem{Status: 422, Code: "account_mismatch"}
	}

	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return QueryPaymentOutcome{}, err
	}
	defer tx.Rollback()

	result := obs.Status
	if obs.Status == "paid" || obs.Status == "failed" || obs.Status == "expired" {
		notice := VerifiedNotice{
			EventKind:   "payment",
			EventKey:    "query:" + requestID,
			AccountRef:  ch.accountRef,
			AttemptRef:  obs.AttemptRef,
			ProviderTxn: obs.ProviderTxn,
			AmountMinor: obs.AmountMinor,
			Currency:    obs.Currency,
			Status:      obs.Status,
			OccurredAt:  obs.ObservedAt,
			FailureCode: obs.FailureCode,
		}
		if notice.AttemptRef == "" {
			notice.AttemptRef = attemptRef
		}
		rawObs, _ := json.Marshal(obs)
		digest := sha256.Sum256(rawObs)
		out, err := e.applyPaymentNotice(ctx, tx, ch, notice, digest[:], requestID, true)
		if err != nil {
			return QueryPaymentOutcome{}, err
		}
		result = out.Result
	}
	if err = insertAudit(ctx, tx, &actor, "payment.query", paymentID, "success", requestID, map[string]any{
		"observedStatus": obs.Status, "result": result,
	}); err != nil {
		return QueryPaymentOutcome{}, err
	}
	view, err := e.getPaymentView(ctx, tx, paymentID, true)
	if err != nil {
		return QueryPaymentOutcome{}, err
	}
	if err = tx.Commit(); err != nil {
		return QueryPaymentOutcome{}, err
	}
	return QueryPaymentOutcome{Observation: obs, Result: result, Payment: view}, nil
}

// InitiateOrderRefund handles refunds requested by orderId + version from
// POST /api/v1/admin/orders/refund. Internal channels (balance/demo) keep the
// Stage 06 synchronous ledger reversal; external channels use the Stage 09
// provider refund state machine.
func (e *Engine) InitiateOrderRefund(ctx context.Context, actor, requestID string, in Refund, key string) (Result, *RefundView, error) {
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return Result{}, nil, invalid
	}
	if !validKey.MatchString(key) {
		return Result{}, nil, access.Problem{Status: 400, Code: "idempotency_required"}
	}
	// Check whether this order was settled via an internal or external channel.
	var payID sql.NullString
	var chID string
	var orderPayState string
	err := e.DB.QueryRowContext(ctx, `SELECT o.pay_state,o.settled_payment_id,coalesce(p.channel_id,'')
 FROM orders o LEFT JOIN payments p ON p.id=o.settled_payment_id WHERE o.id=$1`, in.ID).Scan(&orderPayState, &payID, &chID)
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, nil, missing
	}
	if err != nil {
		return Result{}, nil, err
	}

	// Check if key already corresponds to an external refund replay even if order is now refund_pending/refunded.
	var existingRefundID string
	if e.DB.QueryRowContext(ctx, `SELECT r.id FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE r.request_key=$1 AND p.payment_channel_id IS NOT NULL`, key).Scan(&existingRefundID) == nil {
		rv, err := e.InitiatePaymentRefund(ctx, actor, requestID, PaymentRefundInput{PaymentID: payID.String, Reason: in.Reason}, key, in.Version)
		if err != nil {
			return Result{}, nil, err
		}
		st := "refund_pending"
		if rv.State == "succeeded" {
			st = "refunded"
		}
		return Result{OrderID: in.ID, State: st, Replay: rv.Replay}, &rv, nil
	}

	if !payID.Valid || chID == "balance" || chID == "demo" {
		tx, err := e.DB.BeginTx(ctx, nil)
		if err != nil {
			return Result{}, nil, err
		}
		defer tx.Rollback()
		st := Store{
			Store:     ledger.Store{Tx: tx, Currency: e.Currency},
			Actor:     actor,
			RequestID: requestID,
		}
		res, err := st.Reverse(ctx, in, key)
		if err != nil {
			return Result{}, nil, err
		}
		if err = tx.Commit(); err != nil {
			return Result{}, nil, err
		}
		return res, nil, nil
	}

	rv, err := e.InitiatePaymentRefund(ctx, actor, requestID, PaymentRefundInput{PaymentID: payID.String, Reason: in.Reason}, key, in.Version)
	if err != nil {
		return Result{}, nil, err
	}
	state := "refund_pending"
	if rv.State == "succeeded" {
		state = "refunded"
	} else if rv.State == "failed" {
		state = "paid"
	}
	return Result{OrderID: in.ID, State: state, Replay: rv.Replay}, &rv, nil
}

// InitiatePaymentRefund initiates an original-route refund for any confirmed
// external payment (settled order payment, suspense late/duplicate payment, or
// amount/currency mismatch). Locks order -> payment -> accounts, checks
// refundable balance, holds user balance for top-up refunds (escalating to
// manual if insufficient), calls provider.Refund outside DB tx, and finalizes.
func (e *Engine) InitiatePaymentRefund(ctx context.Context, actor, requestID string, in PaymentRefundInput, key string, expectedOrderVersion int64) (RefundView, error) {
	if !catalog.ValidID(in.PaymentID) {
		return RefundView{}, invalid
	}
	if !slices.Contains([]string{"duplicate", "undelivered", "reconciliation", "customer_request", "late_payment", "amount_mismatch"}, in.Reason) {
		return RefundView{}, access.Problem{Status: 422, Code: "reason_required"}
	}
	if !validKey.MatchString(key) {
		return RefundView{}, access.Problem{Status: 400, Code: "idempotency_required"}
	}
	note := strings.TrimSpace(in.Note)
	if len(note) > 256 || strings.ContainsRune(note, 0) {
		return RefundView{}, invalid
	}

	// Phase 1: serialize and reserve refund inside short DB tx.
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return RefundView{}, err
	}
	defer tx.Rollback()

	// Idempotent replay on request_key.
	var prevID, prevPay, prevReason string
	err = tx.QueryRowContext(ctx, `SELECT id,payment_id,reason FROM refunds WHERE request_key=$1`, key).Scan(&prevID, &prevPay, &prevReason)
	if err == nil {
		if prevPay != in.PaymentID || prevReason != in.Reason {
			return RefundView{}, access.Problem{Status: 409, Code: "idempotency_conflict"}
		}
		rv, err := e.getRefundView(ctx, tx, prevID)
		if err != nil {
			return RefundView{}, err
		}
		rv.Replay = true
		return rv, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RefundView{}, err
	}

	// Look up order_id first, then lock order -> payment per PLAN.md 5.2!
	var orderID string
	if err = tx.QueryRowContext(ctx, "SELECT order_id FROM payments WHERE id=$1", in.PaymentID).Scan(&orderID); errors.Is(err, sql.ErrNoRows) {
		return RefundView{}, missing
	} else if err != nil {
		return RefundView{}, err
	}

	var ord struct {
		userID, kind, payState, deliveryState string
		version                               int64
		settledPaymentID                      sql.NullString
	}
	if err = tx.QueryRowContext(ctx, `SELECT user_id,kind,pay_state,delivery_state,settled_payment_id,version
 FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(
		&ord.userID, &ord.kind, &ord.payState, &ord.deliveryState, &ord.settledPaymentID, &ord.version,
	); err != nil {
		return RefundView{}, err
	}

	var pay struct {
		channelID   string
		extChID     sql.NullString
		providerTxn sql.NullString
		amountMinor int64
		currency    string
		state       string
		txnID       sql.NullString
	}
	if err = tx.QueryRowContext(ctx, `SELECT channel_id,payment_channel_id,provider_txn,amount_minor,currency,state,txn_id
 FROM payments WHERE id=$1 FOR UPDATE`, in.PaymentID).Scan(
		&pay.channelID, &pay.extChID, &pay.providerTxn, &pay.amountMinor, &pay.currency, &pay.state, &pay.txnID,
	); err != nil {
		return RefundView{}, err
	}

	// Unconfirmed (pending/failed/expired) payments can NEVER be refunded!
	if pay.state != "succeeded" && pay.state != "suspense" && pay.state != "mismatch" {
		return RefundView{}, ErrRefundNotAllowed
	}
	if !pay.extChID.Valid || !pay.providerTxn.Valid {
		return RefundView{}, ErrRefundNotAllowed
	}
	isSettledOrderPayment := ord.settledPaymentID.Valid && ord.settledPaymentID.String == in.PaymentID
	if isSettledOrderPayment {
		if expectedOrderVersion > 0 && ord.version != expectedOrderVersion {
			return RefundView{}, conflict
		}
		if ord.payState != "paid" || !slices.Contains([]string{"waiting", "not_required", "failed"}, ord.deliveryState) {
			return RefundView{}, conflict
		}
		var blockedOp bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM service_operations WHERE order_item_id=$1
 AND state IN ('queued','running','pending','checking','uncertain','succeeded'))`, orderID).Scan(&blockedOp); err != nil {
			return RefundView{}, err
		}
		if blockedOp {
			return RefundView{}, conflict
		}
	}

	// Lock original payment & verify refundable amount (prevents over-refund / concurrent double refund!).
	var committedOrPending int64
	var pendingCount int
	if err = tx.QueryRowContext(ctx, `SELECT coalesce(sum(amount_minor),0),count(*) FILTER (WHERE state IN ('pending','manual'))
 FROM refunds WHERE payment_id=$1 AND state IN ('pending','succeeded','manual')`, in.PaymentID).Scan(&committedOrPending, &pendingCount); err != nil {
		return RefundView{}, err
	}
	if pendingCount > 0 {
		return RefundView{}, ErrRefundInProgress
	}
	if committedOrPending+pay.amountMinor > pay.amountMinor {
		return RefundView{}, ErrRefundExceedsLimit
	}

	// For top-up settled order refunds: lock user's available balance first!
	// If available balance is insufficient, persist a traceable `manual` refund record!
	var heldMinor int64
	if isSettledOrderPayment && ord.kind == "topup" {
		book := ledger.Store{Tx: tx, Currency: e.Currency}
		if herr := book.Hold(ctx, ord.userID, pay.amountMinor); herr != nil {
			var prob access.Problem
			if errors.As(herr, &prob) && prob.Code == "insufficient_balance" {
				var refundID string
				if err = tx.QueryRowContext(ctx, `INSERT INTO refunds(payment_id,request_key,actor,reason,note,amount_minor,currency,state,held_minor,last_error)
 VALUES($1,$2,$3,$4,$5,$6,$7,'manual',0,'insufficient_balance_manual_review') RETURNING id`,
					in.PaymentID, key, actor, in.Reason, note, pay.amountMinor, pay.currency).Scan(&refundID); err != nil {
					return RefundView{}, err
				}
				if _, err = tx.ExecContext(ctx, `UPDATE orders SET pay_state='refund_pending',version=version+1 WHERE id=$1 AND pay_state='paid'`, orderID); err != nil {
					return RefundView{}, err
				}
				if err = insertAudit(ctx, tx, &actor, "refund.manual_required", refundID, "failure", requestID, map[string]any{
					"paymentId": in.PaymentID, "orderId": orderID, "reason": "insufficient_balance",
				}); err != nil {
					return RefundView{}, err
				}
				rv, err := e.getRefundView(ctx, tx, refundID)
				if err != nil {
					return RefundView{}, err
				}
				return rv, tx.Commit()
			}
			return RefundView{}, herr
		}
		heldMinor = pay.amountMinor
	}

	var refundID, refundNo string
	err = tx.QueryRowContext(ctx, `INSERT INTO refunds(payment_id,request_key,actor,reason,note,amount_minor,currency,state,held_minor)
 VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8) RETURNING id,refund_no`,
		in.PaymentID, key, actor, in.Reason, note, pay.amountMinor, pay.currency, heldMinor).Scan(&refundID, &refundNo)
	if err != nil {
		var p *pq.Error
		if errors.As(err, &p) && p.Code == "23505" {
			return RefundView{}, ErrRefundInProgress
		}
		return RefundView{}, err
	}
	if isSettledOrderPayment {
		if _, err = tx.ExecContext(ctx, `UPDATE orders SET pay_state='refund_pending',version=version+1 WHERE id=$1 AND pay_state='paid'`, orderID); err != nil {
			return RefundView{}, err
		}
	}
	if err = insertAudit(ctx, tx, &actor, "refund.initiated", refundID, "success", requestID, map[string]any{
		"paymentId": in.PaymentID, "orderId": orderID, "reason": in.Reason,
	}); err != nil {
		return RefundView{}, err
	}
	if err = tx.Commit(); err != nil {
		return RefundView{}, err
	}

	// Phase 2: Call provider.Refund outside DB tx!
	ch, secret, err := e.loadChannelWithSecret(ctx, pay.extChID.String)
	if err != nil {
		return RefundView{}, err
	}
	defer clear(secret)
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return RefundView{}, err
	}

	res, callErr := provider.Refund(ctx, RefundIntent{
		ChannelID:   ch.id,
		AccountRef:  ch.accountRef,
		RefundNo:    refundNo,
		RequestKey:  key,
		ProviderTxn: pay.providerTxn.String,
		AmountMinor: pay.amountMinor,
		Currency:    pay.currency,
		Reason:      in.Reason,
		Config:      ch.config,
		Secret:      secret,
	})

	// Phase 3: Apply synchronous refund result inside DB tx.
	ftx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return RefundView{}, err
	}
	defer ftx.Rollback()
	if callErr != nil {
		// Transport error / unknown outcome -> leave pending for QueryRefund/callback!
		_, _ = ftx.ExecContext(ctx, `UPDATE refunds SET last_error=$2,updated_at=clock_timestamp() WHERE id=$1 AND state='pending'`,
			refundID, truncateMsg(callErr.Error()))
		rv, verr := e.getRefundView(ctx, ftx, refundID)
		if verr != nil {
			return RefundView{}, verr
		}
		return rv, ftx.Commit()
	}
	notice := VerifiedNotice{
		EventKind:   "refund",
		AccountRef:  ch.accountRef,
		RefundNo:    refundNo,
		RemoteRef:   res.RemoteRef,
		ProviderTxn: pay.providerTxn.String,
		AmountMinor: res.AmountMinor,
		Currency:    res.Currency,
		Status:      res.Status,
		OccurredAt:  res.ObservedAt,
		FailureCode: res.FailureCode,
	}
	if _, err = e.applyRefundNotice(ctx, ftx, ch, notice, nil, requestID, false); err != nil {
		return RefundView{}, err
	}
	rv, err := e.getRefundView(ctx, ftx, refundID)
	if err != nil {
		return RefundView{}, err
	}
	return rv, ftx.Commit()
}

// applyRefundNotice applies a verified refund status update (from sync Refund,
// signed refund callback, or QueryRefund) with strict terminal-state protection
// against out-of-order or duplicate updates.
func (e *Engine) applyRefundNotice(ctx context.Context, tx *sql.Tx, ch channelRecord, notice VerifiedNotice, digest []byte, requestID string, recordEvent bool) (CallbackOutcome, error) {
	var refundID, paymentID, orderID string
	err := tx.QueryRowContext(ctx, `SELECT r.id,r.payment_id,p.order_id
 FROM refunds r JOIN payments p ON p.id=r.payment_id
 WHERE p.payment_channel_id=$1 AND (($2<>'' AND r.refund_no=$2) OR ($3<>'' AND r.remote_ref=$3))`,
		ch.id, notice.RefundNo, notice.RemoteRef).Scan(&refundID, &paymentID, &orderID)
	if errors.Is(err, sql.ErrNoRows) {
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, "", "", "", "rejected_not_found", map[string]any{}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "rejected_not_found"}, nil
	}
	if err != nil {
		return CallbackOutcome{}, err
	}

	// Lock order -> payment -> refund per canonical lock hierarchy.
	var ordUser, ordKind, ordPayState string
	var ordVersion int64
	var settledPayID sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT user_id,kind,pay_state,settled_payment_id,version FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(
		&ordUser, &ordKind, &ordPayState, &settledPayID, &ordVersion,
	); err != nil {
		return CallbackOutcome{}, err
	}
	var payTxnID sql.NullString
	var payState string
	if err = tx.QueryRowContext(ctx, `SELECT txn_id,state FROM payments WHERE id=$1 FOR UPDATE`, paymentID).Scan(&payTxnID, &payState); err != nil {
		return CallbackOutcome{}, err
	}
	var curState, curCurrency string
	var curAmt, heldMinor int64
	var curTxnID sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT state,amount_minor,currency,held_minor,txn_id FROM refunds WHERE id=$1 FOR UPDATE`, refundID).Scan(
		&curState, &curAmt, &curCurrency, &heldMinor, &curTxnID,
	); err != nil {
		return CallbackOutcome{}, err
	}

	isSettledOrderPayment := settledPayID.Valid && settledPayID.String == paymentID

	// Out-of-order & duplicate protection: terminal refund states (succeeded / failed)
	// NEVER transition back to pending or flip to the opposite terminal state!
	if curState == "succeeded" || curState == "failed" {
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, orderID, paymentID, refundID, "refund_ignored_stale", map[string]any{
				"currentState": curState, "incomingStatus": notice.Status,
			}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if err = insertAudit(ctx, tx, nil, "refund.stale_ignored", refundID, "success", requestID, map[string]any{
			"currentState": curState, "incomingStatus": notice.Status,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "refund_ignored_stale", OrderID: orderID, PaymentID: paymentID, RefundID: refundID, Replay: true}, nil
	}

	if notice.Status == "pending" || notice.Status == "unknown" || notice.Status == "" {
		if notice.RemoteRef != "" {
			if _, err = tx.ExecContext(ctx, `UPDATE refunds SET remote_ref=coalesce(nullif($2,''),remote_ref),updated_at=clock_timestamp() WHERE id=$1`,
				refundID, notice.RemoteRef); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, orderID, paymentID, refundID, "refund_pending", map[string]any{}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "refund_pending", OrderID: orderID, PaymentID: paymentID, RefundID: refundID}, nil
	}

	if notice.Status == "failed" {
		if heldMinor > 0 {
			book := ledger.Store{Tx: tx, Currency: e.Currency}
			if err = book.Release(ctx, ordUser, heldMinor); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE refunds SET state='failed',held_minor=0,remote_ref=coalesce(nullif($2,''),remote_ref),
 last_error=$3,completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`,
			refundID, notice.RemoteRef, truncateMsg(notice.FailureCode)); err != nil {
			return CallbackOutcome{}, err
		}
		if isSettledOrderPayment && ordPayState == "refund_pending" {
			if _, err = tx.ExecContext(ctx, `UPDATE orders SET pay_state='paid',version=version+1 WHERE id=$1 AND pay_state='refund_pending'`, orderID); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, orderID, paymentID, refundID, "refund_failed", map[string]any{
				"failureCode": notice.FailureCode,
			}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if err = insertAudit(ctx, tx, nil, "refund.failed", refundID, "failure", requestID, map[string]any{
			"paymentId": paymentID, "failureCode": notice.FailureCode,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "refund_failed", OrderID: orderID, PaymentID: paymentID, RefundID: refundID}, nil
	}

	// notice.Status == "succeeded"
	if notice.AmountMinor != curAmt || notice.Currency != curCurrency {
		if recordEvent {
			if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, orderID, paymentID, refundID, "rejected_conflict", map[string]any{
				"expectedAmount": strconv.FormatInt(curAmt, 10), "actualAmount": strconv.FormatInt(notice.AmountMinor, 10),
			}); err != nil {
				return CallbackOutcome{}, err
			}
		}
		return CallbackOutcome{EventKey: notice.EventKey, Result: "rejected_conflict", OrderID: orderID, PaymentID: paymentID, RefundID: refundID}, access.Problem{Status: 409, Code: "refund_amount_mismatch"}
	}

	var revTxnID sql.NullString
	if payTxnID.Valid {
		var tid string
		if err = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&tid); err != nil {
			return CallbackOutcome{}, err
		}
		book := ledger.Store{Tx: tx, Currency: e.Currency}
		if err = book.Post(ctx, ledger.Posting{
			ID: tid, Key: "refund/" + refundID, Kind: "reversal", User: ordUser,
			Amount: curAmt, Original: payTxnID.String, ReleaseHeld: heldMinor, RequestID: requestID,
		}); err != nil {
			return CallbackOutcome{}, err
		}
		revTxnID = sql.NullString{String: tid, Valid: true}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE refunds SET state='succeeded',txn_id=$2,held_minor=0,
 remote_ref=coalesce(nullif($3,''),remote_ref),last_error='',completed_at=clock_timestamp(),updated_at=clock_timestamp()
 WHERE id=$1`, refundID, revTxnID, notice.RemoteRef); err != nil {
		return CallbackOutcome{}, err
	}

	if isSettledOrderPayment {
		if ordKind == "purchase" {
			if _, err = tx.ExecContext(ctx, `UPDATE services SET status='terminated',last_trusted_status='terminated',version=version+1,updated_at=clock_timestamp()
 WHERE origin_item_id=$1 AND remote_id IS NULL AND status<>'terminated'`, orderID); err != nil {
				return CallbackOutcome{}, err
			}
		}
		if _, err = tx.ExecContext(ctx, `UPDATE service_operations SET state='refunded',completed_at=coalesce(completed_at,clock_timestamp()),updated_at=clock_timestamp()
 WHERE order_item_id=$1 AND state IN ('rejected','manual')`, orderID); err != nil {
			return CallbackOutcome{}, err
		}
		var nextVer int64
		if err = tx.QueryRowContext(ctx, `UPDATE orders SET pay_state='refunded',delivery_state='not_required',version=version+1
 WHERE id=$1 AND pay_state IN ('paid','refund_pending') RETURNING version`, orderID).Scan(&nextVer); err != nil {
			return CallbackOutcome{}, err
		}
		if revTxnID.Valid {
			if _, err = tx.ExecContext(ctx, `WITH emitted AS (
 INSERT INTO outbox_events(type,aggregate_id,sequence,txn_id,payload)
 VALUES('order.refunded',$1,$2,$3,jsonb_build_object('amountMinor',$4::text,'currency',$5::text,'refundId',$6::text)) RETURNING event_id
 ), fanout AS (
 INSERT INTO event_deliveries(event_id,subscriber) SELECT event_id,k FROM emitted CROSS JOIN unnest(ARRAY['timeline','settlement']) k
 RETURNING event_id,subscriber)
 INSERT INTO jobs(kind,dedupe_key,event_id,subscriber)
 SELECT 'outbox',event_id::text||'/'||subscriber,event_id,subscriber FROM fanout`,
				orderID, nextVer, revTxnID.String, strconv.FormatInt(curAmt, 10), e.Currency, refundID); err != nil {
				return CallbackOutcome{}, err
			}
		}
		_, _ = extensions.EmitEvent(ctx, tx, "refund.succeeded", orderID, nextVer, requestID, map[string]any{
			"orderId": orderID, "paymentId": paymentID, "refundId": refundID, "amountMinor": strconv.FormatInt(curAmt, 10), "currency": curCurrency,
		})
		if ordKind == "topup" {
			_, _ = extensions.EmitEvent(ctx, tx, "balance.changed", orderID, nextVer+1, requestID, map[string]any{
				"orderId": orderID, "kind": "reversal", "amountMinor": strconv.FormatInt(curAmt, 10), "currency": curCurrency,
			})
		}
	} else {
		_, _ = extensions.EmitEvent(ctx, tx, "refund.succeeded", paymentID, 1, requestID, map[string]any{
			"orderId": orderID, "paymentId": paymentID, "refundId": refundID, "amountMinor": strconv.FormatInt(curAmt, 10), "currency": curCurrency, "suspense": true,
		})
	}
	if recordEvent {
		if err = insertPaymentEvent(ctx, tx, ch.id, notice, digest, orderID, paymentID, refundID, "refund_succeeded", map[string]any{
			"txnId": revTxnID.String,
		}); err != nil {
			return CallbackOutcome{}, err
		}
	}
	if err = insertAudit(ctx, tx, nil, "refund.succeeded", refundID, "success", requestID, map[string]any{
		"paymentId": paymentID, "orderId": orderID, "txnId": revTxnID.String,
	}); err != nil {
		return CallbackOutcome{}, err
	}
	return CallbackOutcome{EventKey: notice.EventKey, Result: "refund_succeeded", OrderID: orderID, PaymentID: paymentID, RefundID: refundID}, nil
}

// QueryRefund actively queries the provider for a pending refund and applies
// any terminal outcome through applyRefundNotice.
func (e *Engine) QueryRefund(ctx context.Context, actor, refundID, requestID string) (RefundView, RefundObservation, error) {
	if !catalog.ValidID(refundID) {
		return RefundView{}, RefundObservation{}, invalid
	}
	rtx, err := e.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	var chID sql.NullString
	var refundNo, remoteRef string
	var provTxn sql.NullString
	err = rtx.QueryRowContext(ctx, `SELECT p.payment_channel_id,r.refund_no,r.remote_ref,p.provider_txn
 FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE r.id=$1`, refundID).Scan(&chID, &refundNo, &remoteRef, &provTxn)
	rtx.Rollback()
	if errors.Is(err, sql.ErrNoRows) {
		return RefundView{}, RefundObservation{}, missing
	}
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	if !chID.Valid {
		return RefundView{}, RefundObservation{}, access.Problem{Status: 409, Code: "internal_channel_no_query"}
	}
	ch, secret, err := e.loadChannelWithSecret(ctx, chID.String)
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	defer clear(secret)
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}

	obs, err := provider.QueryRefund(ctx, RefundRef{
		ChannelID:   ch.id,
		AccountRef:  ch.accountRef,
		RefundNo:    refundNo,
		ProviderTxn: provTxn.String,
		RemoteRef:   remoteRef,
		Config:      ch.config,
		Secret:      secret,
	})
	if err != nil {
		return RefundView{}, RefundObservation{}, access.Problem{Status: 502, Code: "query_failed"}
	}

	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	defer tx.Rollback()
	if obs.Status == "succeeded" || obs.Status == "failed" || obs.Status == "pending" {
		rawObs, _ := json.Marshal(obs)
		digest := sha256.Sum256(rawObs)
		notice := VerifiedNotice{
			EventKind:   "refund",
			EventKey:    "query-refund:" + requestID,
			AccountRef:  ch.accountRef,
			RefundNo:    refundNo,
			RemoteRef:   obs.RemoteRef,
			ProviderTxn: obs.ProviderTxn,
			AmountMinor: obs.AmountMinor,
			Currency:    obs.Currency,
			Status:      obs.Status,
			OccurredAt:  obs.ObservedAt,
			FailureCode: obs.FailureCode,
		}
		if _, err = e.applyRefundNotice(ctx, tx, ch, notice, digest[:], requestID, true); err != nil {
			return RefundView{}, RefundObservation{}, err
		}
	}
	if err = insertAudit(ctx, tx, &actor, "refund.query", refundID, "success", requestID, map[string]any{
		"observedStatus": obs.Status,
	}); err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	rv, err := e.getRefundView(ctx, tx, refundID)
	if err != nil {
		return RefundView{}, RefundObservation{}, err
	}
	return rv, obs, tx.Commit()
}

// ResolveManualRefund lets finance retry (re-checking available balance) or
// cancel a top-up refund that was escalated to manual review due to
// insufficient user balance.
func (e *Engine) ResolveManualRefund(ctx context.Context, actor, requestID, refundID, action, note string) (RefundView, error) {
	if !catalog.ValidID(refundID) || (action != "retry" && action != "cancel") || len(note) > 256 || strings.ContainsRune(note, 0) {
		return RefundView{}, invalid
	}
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return RefundView{}, err
	}
	defer tx.Rollback()

	var paymentID, orderID string
	err = tx.QueryRowContext(ctx, `SELECT r.payment_id,p.order_id FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE r.id=$1`, refundID).Scan(&paymentID, &orderID)
	if errors.Is(err, sql.ErrNoRows) {
		return RefundView{}, missing
	}
	if err != nil {
		return RefundView{}, err
	}
	var ordUser, ordKind, ordPayState string
	var settledPayID sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT user_id,kind,pay_state,settled_payment_id FROM orders WHERE id=$1 FOR UPDATE`, orderID).Scan(
		&ordUser, &ordKind, &ordPayState, &settledPayID,
	); err != nil {
		return RefundView{}, err
	}
	var extChID, provTxn sql.NullString
	if err = tx.QueryRowContext(ctx, `SELECT payment_channel_id,provider_txn FROM payments WHERE id=$1 FOR UPDATE`, paymentID).Scan(&extChID, &provTxn); err != nil {
		return RefundView{}, err
	}
	var state, refundNo, reqKey, reason, cur string
	var amt int64
	if err = tx.QueryRowContext(ctx, `SELECT state,refund_no,request_key,reason,amount_minor,currency FROM refunds WHERE id=$1 FOR UPDATE`, refundID).Scan(
		&state, &refundNo, &reqKey, &reason, &amt, &cur,
	); err != nil {
		return RefundView{}, err
	}
	if state != "manual" {
		return RefundView{}, conflict
	}
	isSettled := settledPayID.Valid && settledPayID.String == paymentID

	if action == "cancel" {
		if _, err = tx.ExecContext(ctx, `UPDATE refunds SET state='failed',last_error='manual_cancelled',note=CASE WHEN $2<>'' THEN $2 ELSE note END,
 completed_at=clock_timestamp(),updated_at=clock_timestamp() WHERE id=$1`, refundID, strings.TrimSpace(note)); err != nil {
			return RefundView{}, err
		}
		if isSettled && ordPayState == "refund_pending" {
			if _, err = tx.ExecContext(ctx, `UPDATE orders SET pay_state='paid',version=version+1 WHERE id=$1 AND pay_state='refund_pending'`, orderID); err != nil {
				return RefundView{}, err
			}
		}
		if err = insertAudit(ctx, tx, &actor, "refund.manual_cancelled", refundID, "success", requestID, map[string]any{"note": strings.TrimSpace(note)}); err != nil {
			return RefundView{}, err
		}
		rv, err := e.getRefundView(ctx, tx, refundID)
		if err != nil {
			return RefundView{}, err
		}
		return rv, tx.Commit()
	}

	// action == "retry": re-attempt holding user balance, then transition to pending and call provider.
	var held int64
	if isSettled && ordKind == "topup" {
		book := ledger.Store{Tx: tx, Currency: e.Currency}
		if err = book.Hold(ctx, ordUser, amt); err != nil {
			return RefundView{}, err
		}
		held = amt
	}
	if _, err = tx.ExecContext(ctx, `UPDATE refunds SET state='pending',held_minor=$2,last_error='',note=CASE WHEN $3<>'' THEN $3 ELSE note END,updated_at=clock_timestamp() WHERE id=$1`,
		refundID, held, strings.TrimSpace(note)); err != nil {
		return RefundView{}, err
	}
	if err = insertAudit(ctx, tx, &actor, "refund.manual_retried", refundID, "success", requestID, map[string]any{"note": strings.TrimSpace(note)}); err != nil {
		return RefundView{}, err
	}
	if err = tx.Commit(); err != nil {
		return RefundView{}, err
	}

	if !extChID.Valid || !provTxn.Valid {
		return RefundView{}, ErrRefundNotAllowed
	}
	ch, secret, err := e.loadChannelWithSecret(ctx, extChID.String)
	if err != nil {
		return RefundView{}, err
	}
	defer clear(secret)
	provider, err := e.Registry.Get(ch.pluginID)
	if err != nil {
		return RefundView{}, err
	}
	res, callErr := provider.Refund(ctx, RefundIntent{
		ChannelID: ch.id, AccountRef: ch.accountRef, RefundNo: refundNo, RequestKey: reqKey,
		ProviderTxn: provTxn.String, AmountMinor: amt, Currency: cur, Reason: reason, Config: ch.config, Secret: secret,
	})
	ftx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return RefundView{}, err
	}
	defer ftx.Rollback()
	if callErr != nil {
		_, _ = ftx.ExecContext(ctx, `UPDATE refunds SET last_error=$2,updated_at=clock_timestamp() WHERE id=$1 AND state='pending'`, refundID, truncateMsg(callErr.Error()))
		rv, verr := e.getRefundView(ctx, ftx, refundID)
		if verr != nil {
			return RefundView{}, verr
		}
		return rv, ftx.Commit()
	}
	notice := VerifiedNotice{
		EventKind: "refund", AccountRef: ch.accountRef, RefundNo: refundNo, RemoteRef: res.RemoteRef,
		ProviderTxn: provTxn.String, AmountMinor: res.AmountMinor, Currency: res.Currency,
		Status: res.Status, OccurredAt: res.ObservedAt, FailureCode: res.FailureCode,
	}
	if _, err = e.applyRefundNotice(ctx, ftx, ch, notice, nil, requestID, false); err != nil {
		return RefundView{}, err
	}
	rv, err := e.getRefundView(ctx, ftx, refundID)
	if err != nil {
		return RefundView{}, err
	}
	return rv, ftx.Commit()
}

// DemoSimulate drives demo-checkout simulations server-side using the Vault
// encrypted channel secret so secrets never leave the server, strictly gated
// to environment="demo".
func (e *Engine) DemoSimulate(ctx context.Context, actor, requestID string, in DemoSimulateInput, isAdmin bool) (map[string]any, error) {
	if e.Environment != "demo" {
		return nil, ErrDemoForbidden
	}
	dp, ok := e.Registry.Providers[DemoPluginID].(*DemoProvider)
	if !ok || dp == nil {
		return nil, ErrDemoForbidden
	}

	// Refund scenarios (admin-only).
	if strings.HasPrefix(in.Scenario, "refund_") {
		if !isAdmin || in.RefundNo == "" {
			return nil, access.Problem{Status: 403, Code: "forbidden"}
		}
		var chID string
		if err := e.DB.QueryRowContext(ctx, `SELECT p.payment_channel_id FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE r.refund_no=$1`, in.RefundNo).Scan(&chID); err != nil {
			return nil, missing
		}
		ch, secret, err := e.loadChannelWithSecret(ctx, chID)
		if err != nil {
			return nil, err
		}
		defer clear(secret)

		target := "succeeded"
		switch in.Scenario {
		case "refund_succeeded":
			target = "succeeded"
		case "refund_failed":
			target = "failed"
		case "refund_pending", "refund_stale_pending":
			target = "pending"
		case "refund_stale_failed":
			target = "failed"
		default:
			return nil, invalid
		}
		remoteRef, provTxn, amt, cur, err := dp.SetDemoRefundState(ctx, ch.id, in.RefundNo, target)
		if err != nil {
			return nil, err
		}
		if in.Scenario == "refund_pending" {
			return map[string]any{"status": "pending", "refundNo": in.RefundNo, "remoteRef": remoteRef}, nil
		}
		evKey := in.EventKey
		if evKey == "" {
			evKey = "demo-rf-" + randomHex(8)
		}
		raw, headers, err := BuildDemoCallbackBytes(secret, time.Now().UTC(), demoCallbackPayload{
			EventKind:   "refund",
			EventKey:    evKey,
			AccountRef:  ch.accountRef,
			RefundNo:    in.RefundNo,
			RemoteRef:   remoteRef,
			ProviderTxn: provTxn,
			AmountMinor: strconv.FormatInt(amt, 10),
			Currency:    cur,
			Status:      target,
			OccurredAt:  time.Now().UTC().Format(time.RFC3339),
			FailureCode: func() string {
				if target == "failed" {
					return "demo_refund_rejected"
				}
				return ""
			}(),
		})
		if err != nil {
			return nil, err
		}
		out, err := e.ProcessCallback(ctx, ch.id, raw, headers, requestID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"outcome": out}, nil
	}

	// Payment scenarios.
	if in.AttemptRef == "" {
		return nil, invalid
	}
	var chID, orderUser string
	var orderAmt int64
	var orderCur string
	err := e.DB.QueryRowContext(ctx, `SELECT p.payment_channel_id,o.user_id,o.amount_minor,o.currency
 FROM payments p JOIN orders o ON o.id=p.order_id WHERE p.attempt_ref=$1`, in.AttemptRef).Scan(&chID, &orderUser, &orderAmt, &orderCur)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, missing
	}
	if err != nil {
		return nil, err
	}
	if !isAdmin && orderUser != actor {
		return nil, missing
	}
	ch, secret, err := e.loadChannelWithSecret(ctx, chID)
	if err != nil {
		return nil, err
	}
	defer clear(secret)

	switch in.Scenario {
	case "delayed_paid":
		provTxn, amt, cur, err := dp.SetDemoSessionState(ctx, ch.id, in.AttemptRef, "paid")
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"simulated": "delayed_paid", "providerTxn": provTxn,
			"amountMinor": strconv.FormatInt(amt, 10), "currency": cur,
		}, nil

	case "paid", "failed", "duplicate", "amount_mismatch", "currency_mismatch", "second_payment":
		remoteStatus := "paid"
		if in.Scenario == "failed" {
			remoteStatus = "failed"
		}
		provTxn, amt, cur, err := dp.SetDemoSessionState(ctx, ch.id, in.AttemptRef, remoteStatus)
		if err != nil {
			return nil, err
		}
		evKey := in.EventKey
		if evKey == "" {
			// For duplicate scenario, send a distinct event_key with the exact
			// same provider_txn so both event_key and provider_txn dedup paths
			// remain cleanly verifiable.
			evKey = "demo-ev-" + randomHex(8)
		}
		sendAmt := amt
		sendCur := cur
		sendProvTxn := provTxn
		if in.Scenario == "amount_mismatch" {
			if parsed, ok := ledger.Positive(in.AmountMinor); ok && parsed != amt {
				sendAmt = parsed
			} else if amt > 1 {
				sendAmt = amt - 1
			} else {
				sendAmt = amt + 1
			}
			sendProvTxn = "DTXN-MIS-" + randomHex(8)
		} else if in.Scenario == "currency_mismatch" {
			sendCur = "USD"
			if orderCur == "USD" {
				sendCur = "EUR"
			}
			if currencyCodePattern.MatchString(in.Currency) && in.Currency != orderCur {
				sendCur = in.Currency
			}
			sendProvTxn = "DTXN-CUR-" + randomHex(8)
		} else if in.Scenario == "second_payment" {
			sendProvTxn = "DTXN-DUP-" + randomHex(8)
		}
		raw, headers, err := BuildDemoCallbackBytes(secret, time.Now().UTC(), demoCallbackPayload{
			EventKind:   "payment",
			EventKey:    evKey,
			AccountRef:  ch.accountRef,
			AttemptRef:  in.AttemptRef,
			ProviderTxn: sendProvTxn,
			AmountMinor: strconv.FormatInt(sendAmt, 10),
			Currency:    sendCur,
			Status:      remoteStatus,
			OccurredAt:  time.Now().UTC().Format(time.RFC3339),
			FailureCode: func() string {
				if remoteStatus == "failed" {
					return "demo_payment_failed"
				}
				return ""
			}(),
		})
		if err != nil {
			return nil, err
		}
		out, err := e.ProcessCallback(ctx, ch.id, raw, headers, requestID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"outcome": out}, nil
	default:
		return nil, invalid
	}
}

func (e *Engine) GetCheckoutView(ctx context.Context, tx *sql.Tx, userID, attemptRef string, isAdmin bool) (PaymentView, error) {
	if attemptRef == "" || len(attemptRef) > 128 {
		return PaymentView{}, invalid
	}
	var payID, ownerID string
	err := tx.QueryRowContext(ctx, `SELECT p.id,o.user_id FROM payments p JOIN orders o ON o.id=p.order_id WHERE p.attempt_ref=$1`, attemptRef).Scan(&payID, &ownerID)
	if errors.Is(err, sql.ErrNoRows) {
		return PaymentView{}, missing
	}
	if err != nil {
		return PaymentView{}, err
	}
	if !isAdmin && ownerID != userID {
		return PaymentView{}, missing
	}
	return e.getPaymentView(ctx, tx, payID, isAdmin)
}

func (e *Engine) ListOrderPayments(ctx context.Context, tx *sql.Tx, orderID, userID string, admin bool) ([]PaymentView, []RefundView, error) {
	if !catalog.ValidID(orderID) {
		return nil, nil, invalid
	}
	if !admin {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM orders WHERE id=$1 AND user_id=$2)", orderID, userID).Scan(&exists); err != nil {
			return nil, nil, err
		}
		if !exists {
			return nil, nil, missing
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM payments WHERE order_id=$1 ORDER BY created_at DESC,attempt_no DESC`, orderID)
	if err != nil {
		return nil, nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	pays := []PaymentView{}
	for _, id := range ids {
		pv, err := e.getPaymentView(ctx, tx, id, admin)
		if err != nil {
			return nil, nil, err
		}
		pays = append(pays, pv)
	}

	rRows, err := tx.QueryContext(ctx, `SELECT r.id FROM refunds r JOIN payments p ON p.id=r.payment_id WHERE p.order_id=$1 ORDER BY r.created_at DESC`, orderID)
	if err != nil {
		return nil, nil, err
	}
	var rids []string
	for rRows.Next() {
		var id string
		if err = rRows.Scan(&id); err != nil {
			rRows.Close()
			return nil, nil, err
		}
		rids = append(rids, id)
	}
	rRows.Close()
	rfs := []RefundView{}
	for _, id := range rids {
		rv, err := e.getRefundView(ctx, tx, id)
		if err != nil {
			return nil, nil, err
		}
		rfs = append(rfs, rv)
	}
	return pays, rfs, nil
}

func (e *Engine) ListPayments(ctx context.Context, tx *sql.Tx, state string, anomaliesOnly bool, orderNo string, offset int) ([]PaymentView, error) {
	if offset < 0 || offset > 1000000 || !slices.Contains([]string{"", "pending", "succeeded", "failed", "expired", "suspense", "mismatch"}, state) {
		return nil, invalid
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id FROM payments p JOIN orders o ON o.id=p.order_id
 WHERE ($1='' OR p.state=$1)
   AND (NOT $2 OR p.state IN ('suspense','mismatch'))
   AND ($3='' OR o.order_no=$3)
 ORDER BY (p.state IN ('suspense','mismatch')) DESC,p.created_at DESC,p.id LIMIT 50 OFFSET $4`,
		state, anomaliesOnly, strings.TrimSpace(orderNo), offset)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []PaymentView{}
	for _, id := range ids {
		pv, err := e.getPaymentView(ctx, tx, id, true)
		if err != nil {
			return nil, err
		}
		out = append(out, pv)
	}
	return out, nil
}

func (e *Engine) ListEvents(ctx context.Context, tx *sql.Tx, channelID, resultFilter string, offset int) ([]EventView, error) {
	if offset < 0 || offset > 1000000 || (channelID != "" && !catalog.ValidID(channelID)) {
		return nil, invalid
	}
	rows, err := tx.QueryContext(ctx, `SELECT ev.id,ev.channel_id,c.name,ev.event_key,ev.event_kind,
 coalesce(ev.provider_txn,''),ev.attempt_ref,coalesce(ev.order_id::text,''),coalesce(ev.payment_id::text,''),coalesce(ev.refund_id::text,''),
 ev.notice_status,ev.amount_minor,ev.currency,ev.result,ev.detail,ev.received_at
 FROM payment_events ev JOIN payment_channels c ON c.id=ev.channel_id
 WHERE ($1='' OR ev.channel_id=nullif($1,'')::uuid) AND ($2='' OR ev.result=$2)
 ORDER BY ev.received_at DESC,ev.id LIMIT 50 OFFSET $3`, channelID, resultFilter, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventView{}
	for rows.Next() {
		var v EventView
		var amt sql.NullInt64
		var det []byte
		if err = rows.Scan(&v.ID, &v.ChannelID, &v.ChannelName, &v.EventKey, &v.EventKind,
			&v.ProviderTxn, &v.AttemptRef, &v.OrderID, &v.PaymentID, &v.RefundID,
			&v.NoticeStatus, &amt, &v.Currency, &v.Result, &det, &v.ReceivedAt); err != nil {
			return nil, err
		}
		if amt.Valid {
			v.AmountMinor = strconv.FormatInt(amt.Int64, 10)
		}
		v.Detail = det
		v.ReceivedAt = v.ReceivedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

func (e *Engine) ListRefunds(ctx context.Context, tx *sql.Tx, state string, offset int) ([]RefundView, error) {
	if offset < 0 || offset > 1000000 || !slices.Contains([]string{"", "pending", "succeeded", "failed", "manual"}, state) {
		return nil, invalid
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM refunds WHERE ($1='' OR state=$1)
 ORDER BY (state IN ('pending','manual')) DESC,created_at DESC,id LIMIT 50 OFFSET $2`, state, offset)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []RefundView{}
	for _, id := range ids {
		rv, err := e.getRefundView(ctx, tx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, rv)
	}
	return out, nil
}

func (e *Engine) getPaymentView(ctx context.Context, tx *sql.Tx, payID string, admin bool) (PaymentView, error) {
	var v PaymentView
	var amt int64
	var expAmt sql.NullInt64
	var provTxn sql.NullString
	var verAt, expAt sql.NullTime
	var det []byte
	var chName, pluginID sql.NullString
	var rfState, rfNo sql.NullString
	var hasActiveRefund bool
	var isExt bool
	err := tx.QueryRowContext(ctx, `SELECT p.id,p.order_id,o.order_no,o.kind,
 CASE WHEN o.pay_state='unpaid' AND o.expires_at<=statement_timestamp() THEN 'expired' ELSE o.pay_state END,
 o.user_id,p.channel_id,c.name,c.plugin_id,p.account_ref,p.attempt_no,p.attempt_ref,
 p.provider_txn,p.amount_minor,p.currency,p.expected_amount_minor,p.expected_currency,
 p.state,p.anomaly_reason,p.anomaly_detail,p.checkout_url,p.remote_ref,p.last_error,
 p.verified_at,p.expires_at,p.created_at,p.payment_channel_id IS NOT NULL,
 (SELECT r.state FROM refunds r WHERE r.payment_id=p.id ORDER BY r.created_at DESC LIMIT 1),
 (SELECT r.refund_no FROM refunds r WHERE r.payment_id=p.id ORDER BY r.created_at DESC LIMIT 1),
 EXISTS(SELECT 1 FROM refunds r WHERE r.payment_id=p.id AND r.state IN ('pending','succeeded','manual'))
 FROM payments p JOIN orders o ON o.id=p.order_id
 LEFT JOIN payment_channels c ON c.id=p.payment_channel_id
 WHERE p.id=$1`, payID).Scan(
		&v.ID, &v.OrderID, &v.OrderNo, &v.OrderKind, &v.OrderPayState,
		&v.UserID, &v.ChannelID, &chName, &pluginID, &v.AccountRef, &v.AttemptNo, &v.AttemptRef,
		&provTxn, &amt, &v.Currency, &expAmt, &v.ExpectedCurrency,
		&v.State, &v.AnomalyReason, &det, &v.CheckoutURL, &v.RemoteRef, &v.LastError,
		&verAt, &expAt, &v.CreatedAt, &isExt, &rfState, &rfNo, &hasActiveRefund,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return v, missing
	}
	if err != nil {
		return v, err
	}
	v.AmountMinor = strconv.FormatInt(amt, 10)
	if expAmt.Valid {
		v.ExpectedAmountMinor = strconv.FormatInt(expAmt.Int64, 10)
	}
	v.ProviderTxn = provTxn.String
	if chName.Valid && chName.String != "" {
		v.ChannelName = chName.String
	} else if v.ChannelID == "balance" {
		v.ChannelName = "余额支付"
	} else if v.ChannelID == "demo" {
		v.ChannelName = "演示充值"
	} else {
		v.ChannelName = v.ChannelID
	}
	v.PluginID = pluginID.String
	v.AnomalyDetail = det
	if verAt.Valid {
		t := verAt.Time.UTC()
		v.VerifiedAt = &t
	}
	if expAt.Valid {
		t := expAt.Time.UTC()
		v.ExpiresAt = &t
	}
	v.CreatedAt = v.CreatedAt.UTC()
	v.RefundState = rfState.String
	v.RefundNo = rfNo.String
	v.Refundable = isExt && provTxn.Valid && (v.State == "succeeded" || v.State == "suspense" || v.State == "mismatch") && !hasActiveRefund
	if !admin {
		v.UserID = ""
		v.AccountRef = ""
	}
	return v, nil
}

func (e *Engine) getRefundView(ctx context.Context, tx *sql.Tx, refundID string) (RefundView, error) {
	var v RefundView
	var amt, held int64
	var chName, provTxn sql.NullString
	var comp sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT r.id,r.refund_no,r.payment_id,p.order_id,o.order_no,p.channel_id,
 c.name,p.provider_txn,r.request_key,r.actor,r.reason,r.note,r.amount_minor,r.currency,
 r.state,r.remote_ref,r.held_minor,r.last_error,r.created_at,r.completed_at
 FROM refunds r JOIN payments p ON p.id=r.payment_id JOIN orders o ON o.id=p.order_id
 LEFT JOIN payment_channels c ON c.id=p.payment_channel_id WHERE r.id=$1`, refundID).Scan(
		&v.ID, &v.RefundNo, &v.PaymentID, &v.OrderID, &v.OrderNo, &v.ChannelID,
		&chName, &provTxn, &v.RequestKey, &v.Actor, &v.Reason, &v.Note, &amt, &v.Currency,
		&v.State, &v.RemoteRef, &held, &v.LastError, &v.CreatedAt, &comp,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return v, missing
	}
	if err != nil {
		return v, err
	}
	if chName.Valid && chName.String != "" {
		v.ChannelName = chName.String
	} else if v.ChannelID == "balance" {
		v.ChannelName = "余额支付"
	} else if v.ChannelID == "demo" {
		v.ChannelName = "演示充值"
	} else {
		v.ChannelName = v.ChannelID
	}
	v.ProviderTxn = provTxn.String
	v.AmountMinor = strconv.FormatInt(amt, 10)
	v.HeldMinor = strconv.FormatInt(held, 10)
	v.CreatedAt = v.CreatedAt.UTC()
	if comp.Valid {
		t := comp.Time.UTC()
		v.CompletedAt = &t
	}
	return v, nil
}

func insertPaymentEvent(ctx context.Context, tx *sql.Tx, channelID string, n VerifiedNotice, digest []byte, orderID, paymentID, refundID, result string, detail map[string]any) error {
	if len(digest) != 32 {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d|%s", n.EventKind, n.EventKey, n.Status, n.AmountMinor, n.Currency)))
		digest = sum[:]
	}
	if detail == nil {
		detail = map[string]any{}
	}
	detRaw, _ := json.Marshal(detail)
	_, err := tx.ExecContext(ctx, `INSERT INTO payment_events(
 channel_id,event_key,event_kind,payload_digest,provider_txn,attempt_ref,order_id,payment_id,refund_id,notice_status,amount_minor,currency,result,detail)
 VALUES($1,$2,$3,$4,nullif($5,''),$6,nullif($7,'')::uuid,nullif($8,'')::uuid,nullif($9,'')::uuid,$10,$11,$12,$13,$14::jsonb)`,
		channelID, n.EventKey, n.EventKind, digest, n.ProviderTxn, n.AttemptRef, orderID, paymentID, refundID, n.Status, n.AmountMinor, n.Currency, result, string(detRaw))
	return err
}

func insertAudit(ctx context.Context, tx *sql.Tx, actor *string, action, target, outcome, requestID string, meta map[string]any) error {
	if requestID == "" || !catalog.ValidID(requestID) {
		_ = tx.QueryRowContext(ctx, "SELECT gen_random_uuid()::text").Scan(&requestID)
	}
	if meta == nil {
		meta = map[string]any{}
	}
	raw, _ := json.Marshal(meta)
	var actorVal any
	if actor != nil && *actor != "" {
		actorVal = *actor
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_logs(actor,action,target,outcome,request_id,metadata)
 VALUES($1,$2,$3,$4,$5,$6::jsonb)`, actorVal, action, target, outcome, requestID, string(raw))
	return err
}

func (e *Engine) auditCallbackFailure(ctx context.Context, channelID, requestID, action string, meta map[string]any) {
	tx, err := e.DB.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	if insertAudit(ctx, tx, nil, action, channelID, "failure", requestID, meta) == nil {
		_ = tx.Commit()
	}
}

func safeErrorCode(err error) string {
	var p access.Problem
	if errors.As(err, &p) {
		return p.Code
	}
	return "verification_failed"
}

func truncateMsg(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 240 {
		return s[:240]
	}
	return s
}
