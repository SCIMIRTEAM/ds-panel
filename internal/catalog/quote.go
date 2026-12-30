package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"ds-panel/internal/access"
)

type Selection struct {
	ProductID string            `json:"productId"`
	Cycle     string            `json:"cycle"`
	Options   map[string]string `json:"options"`
}
type Snapshot struct {
	Price
	ProductID         string            `json:"productId"`
	Name              string            `json:"name"`
	SKU               string            `json:"sku"`
	Options           map[string]string `json:"options"`
	Version           int64             `json:"productVersion"`
	MappingRevision   int               `json:"mappingRevision"`
	ExpiresAt         time.Time         `json:"expiresAt"`
	ServiceID         string            `json:"serviceId,omitempty"`
	ServiceNo         string            `json:"serviceNo,omitempty"`
	PreviousExpiresAt *time.Time        `json:"previousExpiresAt,omitempty"`
	TargetPeriodEnd   *time.Time        `json:"targetPeriodEnd,omitempty"`
}
type Quote struct {
	ID       string   `json:"id"`
	Snapshot Snapshot `json:"snapshot"`
}
type Offer struct {
	Snapshot
	PriceID, MappingID string
	Limit              int
}

// Resolve takes a shared lock before reading either history. Writers take
// the exclusive product lock even when they only append a revision.
func (s Store) Resolve(ctx context.Context, in Selection) (Offer, error) {
	var o Offer
	p, err := s.lock(ctx, in.ProductID, false)
	if err != nil {
		return o, err
	}
	if !cycle(in.Cycle) || !p.Options.allows(in.Options) {
		return o, access.Problem{Status: 422, Code: "invalid_options"}
	}
	if p.Source != nil && p.Source.Costs[in.Cycle] == "" {
		return o, Unavailable
	}
	o.ProductID, o.Name, o.SKU, o.Options, o.Version, o.Limit = p.ID, p.Name, p.SKU, in.Options, p.Version, p.Limit
	o.MappingID, o.MappingRevision, err = s.mapping(ctx, p)
	if err != nil {
		return o, err
	}
	err = s.Tx.QueryRowContext(ctx, `SELECT id,cycle,amount_minor,renew_minor,currency,revision,valid_from,statement_timestamp()+interval '15 minutes'
 FROM product_prices WHERE product_id=$1 AND currency=$2 AND cycle=$3 AND valid_from<=statement_timestamp()
 ORDER BY revision DESC LIMIT 1`, p.ID, s.Currency, in.Cycle).Scan(&o.PriceID, &o.Cycle, &o.Amount, &o.Renew, &o.Currency, &o.Revision, &o.ValidFrom, &o.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return o, Unavailable
	}
	o.ValidFrom, o.ExpiresAt = o.ValidFrom.UTC(), o.ExpiresAt.UTC()
	return o, err
}

func (s Store) Quote(ctx context.Context, user string, in Selection) (Quote, error) {
	o, err := s.Resolve(ctx, in)
	if err != nil {
		return Quote{}, err
	}
	raw, err := json.Marshal(o.Snapshot)
	if err != nil {
		return Quote{}, err
	}
	q := Quote{Snapshot: o.Snapshot}
	err = s.Tx.QueryRowContext(ctx, `INSERT INTO quotes(user_id,product_id,price_id,mapping_id,snapshot,expires_at,currency,amount_minor,renew_minor)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`, user, o.ProductID, o.PriceID, o.MappingID, string(raw), o.ExpiresAt, o.Currency, o.Amount, o.Renew).Scan(&q.ID)
	return q, err
}
