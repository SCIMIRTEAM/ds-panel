// Package orders owns the unpaid purchase state machine. All methods run
// inside an authorized transaction that already holds the buyer's user lock.
package orders

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
)

type Store struct {
	catalog.Store
	User string
}
type Purchase struct {
	QuoteID string `json:"quoteId"`
}

var (
	keyPattern = regexp.MustCompile("^[a-zA-Z0-9._:-]{1,128}$")
	missing    = access.Problem{Status: 404, Code: "not_found"}
	changed    = access.Problem{Status: 409, Code: "quote_changed"}
	expired    = access.Problem{Status: 409, Code: "quote_expired"}
	invalid    = access.Problem{Status: 422, Code: "invalid_order"}
	conflict   = access.Problem{Status: 409, Code: "order_conflict"}
)

func (s Store) Create(ctx context.Context, in Purchase, key string) (Order, error) {
	if !keyPattern.MatchString(key) {
		return Order{}, access.Problem{Status: 400, Code: "idempotency_required"}
	}
	if !catalog.ValidID(in.QuoteID) {
		return Order{}, invalid
	}
	// The only accepted field is a canonical UUID. Resolve retries before
	// checking price, expiry or limits, even after cancellation or archival.
	digest := sha256.Sum256([]byte("purchase/v1/" + in.QuoteID))
	var existing []byte
	var id string
	err := s.Tx.QueryRowContext(ctx, `SELECT request_digest,result_ref FROM idempotency_keys WHERE principal=$1 AND action='purchase' AND key=$2`, s.User, key).Scan(&existing, &id)
	if err == nil {
		if !bytes.Equal(existing, digest[:]) {
			return Order{}, access.Problem{Status: 409, Code: "idempotency_conflict"}
		}
		return s.owned(ctx, id)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Order{}, err
	}
	offer, err := s.confirm(ctx, in.QuoteID)
	if err != nil {
		return Order{}, err
	}
	if offer.Limit > 0 {
		var count int
		err = s.Tx.QueryRowContext(ctx, `SELECT count(*) FROM orders o JOIN order_items i ON i.order_id=o.id WHERE o.user_id=$1 AND i.product_id=$2
  AND o.pay_state NOT IN ('cancelled','expired') AND (o.pay_state<>'unpaid' OR o.expires_at>clock_timestamp())`, s.User, offer.ProductID).Scan(&count)
		if err != nil {
			return Order{}, err
		}
		if count >= offer.Limit {
			return Order{}, access.Problem{Status: 409, Code: "purchase_limit"}
		}
	}
	// A scheduled price can become effective without any concurrent writer.
	// Check it and the deadline at the insertion statement's timestamp.
	err = s.Tx.QueryRowContext(ctx, `INSERT INTO orders(user_id,quote_id,amount_minor,currency)
 SELECT user_id,id,$2,$3 FROM quotes q WHERE id=$1 AND expires_at>statement_timestamp()
 AND price_id=(SELECT id FROM product_prices WHERE product_id=q.product_id AND currency=$3 AND cycle=$4
 AND valid_from<=statement_timestamp() ORDER BY revision DESC LIMIT 1)
 ON CONFLICT(quote_id) DO NOTHING RETURNING id`, in.QuoteID, offer.Amount, offer.Currency, offer.Cycle).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, changed
	}
	if err != nil {
		return Order{}, err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO order_items(order_id,product_id,snapshot,mapping_id)
 SELECT $1,product_id,snapshot,mapping_id FROM quotes WHERE id=$2`, id, in.QuoteID)
	if err != nil {
		return Order{}, err
	}
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO idempotency_keys(principal,action,key,request_digest,result_ref) VALUES($1,'purchase',$2,$3,$4)`, s.User, key, digest[:], id)
	if err != nil {
		return Order{}, err
	}
	return s.owned(ctx, id)
}
func (s Store) confirm(ctx context.Context, id string) (catalog.Offer, error) {
	var zero catalog.Offer
	var product, price, mapping string
	var raw []byte
	var until time.Time
	var stale, used bool
	err := s.Tx.QueryRowContext(ctx, `SELECT product_id,price_id,mapping_id,snapshot,expires_at,expires_at<=clock_timestamp(),
 EXISTS(SELECT FROM orders WHERE quote_id=q.id) FROM quotes q WHERE id=$1 AND user_id=$2`, id, s.User).Scan(&product, &price, &mapping, &raw, &until, &stale, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return zero, missing
	}
	if err != nil {
		return zero, err
	}
	if used {
		return zero, access.Problem{Status: 409, Code: "quote_used"}
	}
	if stale {
		return zero, expired
	}
	var frozen catalog.Snapshot
	if json.Unmarshal(raw, &frozen) != nil {
		return zero, changed
	}
	current, err := s.Resolve(ctx, catalog.Selection{ProductID: product, Cycle: frozen.Cycle, Options: frozen.Options})
	var p access.Problem
	if errors.As(err, &p) {
		return zero, changed
	}
	if err != nil {
		return zero, err
	}
	current.ExpiresAt = until.UTC()
	if price != current.PriceID || mapping != current.MappingID || !reflect.DeepEqual(current.Snapshot, frozen) {
		return zero, changed
	}
	return current, nil
}
