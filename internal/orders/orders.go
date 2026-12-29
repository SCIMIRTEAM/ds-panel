package orders

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
)

type Order struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	No       string            `json:"orderNo"`
	User     string            `json:"userId,omitempty"`
	Amount   int64             `json:"amountMinor,string"`
	Currency string            `json:"currency"`
	State    string            `json:"payState"`
	Delivery string            `json:"deliveryState"`
	Version  int64             `json:"version"`
	Created  time.Time         `json:"createdAt"`
	Expires  time.Time         `json:"expiresAt"`
	Name     string            `json:"name"`
	Snapshot *catalog.Snapshot `json:"snapshot,omitempty"`
}
type Change struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}

const state = `CASE WHEN o.pay_state='unpaid' AND o.expires_at<=statement_timestamp() THEN 'expired' ELSE o.pay_state END`
const readOrder = `SELECT o.id,o.kind,o.order_no,o.user_id,o.amount_minor,o.currency,` + state + `,
 o.delivery_state,o.version,o.created_at,o.expires_at,i.snapshot FROM orders o JOIN order_items i ON i.order_id=o.id`

func scan(row interface{ Scan(...any) error }, summary bool) (Order, error) {
	var o Order
	var raw []byte
	err := row.Scan(&o.ID, &o.Kind, &o.No, &o.User, &o.Amount, &o.Currency, &o.State, &o.Delivery, &o.Version, &o.Created, &o.Expires, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return o, missing
	}
	if err != nil {
		return o, err
	}
	o.Created, o.Expires = o.Created.UTC(), o.Expires.UTC()
	if err = json.Unmarshal(raw, &o.Snapshot); err != nil {
		return o, err
	}
	o.Name = o.Snapshot.Name
	if o.Kind == "topup" {
		o.Snapshot = nil
	}
	if summary {
		o.User = ""
		o.Snapshot = nil
	}
	return o, nil
}
func (s Store) owned(ctx context.Context, id string) (Order, error) {
	return scan(s.Tx.QueryRowContext(ctx, readOrder+" WHERE o.id=$1 AND o.user_id=$2", id, s.User), false)
}
func (s Store) List(ctx context.Context, q url.Values, admin, summary bool) ([]Order, error) {
	for k, vs := range q {
		if len(vs) != 1 || len(vs[0]) > 64 || strings.ContainsRune(vs[0], 0) {
			return nil, invalid
		}
		switch k {
		case "id", "offset", "status", "delivery", "sort", "direction":
		case "orderNo", "user", "providerTxn", "service":
			if !admin || (summary && (k == "user" || k == "providerTxn" || k == "service")) {
				return nil, invalid
			}
		default:
			return nil, invalid
		}
	}
	offset, err := strconv.Atoi("0" + q.Get("offset"))
	id, user, status, delivery := q.Get("id"), q.Get("user"), q.Get("status"), q.Get("delivery")
	serviceID, providerTxn := q.Get("service"), strings.TrimSpace(q.Get("providerTxn"))
	sortKey, dirKey := q.Get("sort"), q.Get("direction")
	if err != nil || offset < 0 || offset > 1000000 ||
		id != "" && !catalog.ValidID(id) ||
		user != "" && !catalog.ValidID(user) ||
		serviceID != "" && !catalog.ValidID(serviceID) ||
		!slices.Contains([]string{"", "unpaid", "cancelled", "expired", "paid", "refund_pending", "refunded"}, status) ||
		!slices.Contains([]string{"", "not_required", "waiting", "processing", "succeeded", "failed", "uncertain"}, delivery) ||
		!slices.Contains([]string{"", "created_at", "amount_minor"}, sortKey) ||
		!slices.Contains([]string{"", "asc", "desc"}, dirKey) {
		return nil, invalid
	}
	if !admin {
		user = s.User
	}
	dir := "DESC"
	if dirKey == "asc" {
		dir = "ASC"
	}
	orderBy := "o.created_at " + dir + ", o.id " + dir
	if sortKey == "amount_minor" {
		orderBy = "o.amount_minor " + dir + ", o.created_at DESC, o.id DESC"
	}
	rows, err := s.Tx.QueryContext(ctx, readOrder+` WHERE ($1='' OR o.id=nullif($1,'')::uuid) AND ($2='' OR o.user_id=nullif($2,'')::uuid)
 AND ($3='' OR o.order_no=$3) AND ($4='' OR `+state+`=$4) AND ($5='' OR o.delivery_state=$5)
 AND ($6='' OR EXISTS(SELECT 1 FROM payments p WHERE p.order_id=o.id AND p.provider_txn=$6))
 AND ($7='' OR i.target_service_id=nullif($7,'')::uuid OR EXISTS(SELECT 1 FROM services sv WHERE sv.origin_item_id=i.order_id AND sv.id=nullif($7,'')::uuid))
 ORDER BY `+orderBy+` LIMIT 30 OFFSET $8`, id, user, q.Get("orderNo"), status, delivery, providerTxn, serviceID, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Order{}
	for rows.Next() {
		o, err := scan(rows, summary)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if id != "" && len(out) == 0 {
		return nil, missing
	}
	return out, nil
}
func (s Store) lock(ctx context.Context, in Change, admin bool) (string, error) {
	if !catalog.ValidID(in.ID) || in.Version < 1 {
		return "", invalid
	}
	var id string
	var version int64
	var unpaid bool
	err := s.Tx.QueryRowContext(ctx, `SELECT id,version,pay_state='unpaid' AND expires_at>clock_timestamp() FROM orders
 WHERE id=$1 AND ($2 OR user_id=$3) FOR UPDATE`, in.ID, admin, s.User).Scan(&id, &version, &unpaid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", missing
	}
	if err == nil && (!unpaid || in.Version != version) {
		return id, conflict
	}
	return id, err
}
func (s Store) Cancel(ctx context.Context, in Change, admin bool) (string, error) {
	id, err := s.lock(ctx, in, admin)
	if err != nil {
		return id, err
	}
	err = s.Tx.QueryRowContext(ctx, `UPDATE orders SET pay_state='cancelled',delivery_state='not_required',version=version+1
 WHERE id=$1 AND version=$2 AND pay_state='unpaid' AND expires_at>clock_timestamp() RETURNING id`, id, in.Version).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return id, conflict
	}
	return id, err
}

// CheckPayment is the external-channel preflight. Balance payment has a separate endpoint.
func (s Store) CheckPayment(ctx context.Context, in Change, production bool) (string, error) {
	id, err := s.lock(ctx, in, false)
	if err != nil {
		return id, err
	}
	if production {
		var enabled bool
		if err = s.Tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM payment_channels WHERE status='enabled')").Scan(&enabled); err != nil {
			return id, err
		}
		if !enabled {
			return id, access.Problem{Status: 409, Code: "payment_unconfigured"}
		}
	}
	var mapped bool
	err = s.Tx.QueryRowContext(ctx, `SELECT a.status='enabled' FROM order_items i JOIN product_mappings m ON m.id=i.mapping_id
 JOIN upstream_accounts a ON a.id=m.account_id WHERE i.order_id=$1`, id).Scan(&mapped)
	if err != nil {
		return id, err
	}
	if !mapped {
		return id, catalog.Unavailable
	}
	return id, access.Problem{Status: 409, Code: "payment_unavailable"}
}
