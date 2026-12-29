// Package ledger posts and reads the site's single-currency subledger.
package ledger

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strconv"
	"time"

	"ds-panel/internal/access"
)

type Store struct {
	Tx       *sql.Tx
	Currency string
}

func Positive(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

type Posting struct {
	ID, Key, Kind, User, RequestID, Original string
	Amount                                   int64
}

// Post is called after locking the order and its payment. The control row
// allows concurrent postings but gives reconciliation a consistent cut.
func (s Store) Post(ctx context.Context, p Posting) error {
	var frozen bool
	if err := s.Tx.QueryRowContext(ctx, "SELECT frozen FROM ledger_control WHERE currency=$1 FOR SHARE", s.Currency).Scan(&frozen); err != nil {
		return err
	}
	if frozen {
		return access.Problem{Status: 409, Code: "ledger_frozen"}
	}
	if p.Amount < 0 {
		return errors.New("negative settlement")
	}
	system := "sales"
	delta := -p.Amount
	switch p.Kind {
	case "topup":
		system = "clearing"
		delta = p.Amount
	case "purchase", "renew":
	case "reversal":
		var prev string
		if err := s.Tx.QueryRowContext(ctx, "SELECT kind FROM ledger_transactions WHERE id=$1 AND currency=$2", p.Original, s.Currency).Scan(&prev); err != nil {
			return err
		}
		if prev == "topup" {
			system = "clearing"
		} else {
			delta = p.Amount
		}
	default:
		return errors.New("unsupported posting")
	}
	rows, err := s.Tx.QueryContext(ctx, `SELECT id,owner_type,balance_minor,held_minor FROM accounts
 WHERE currency=$1 AND (owner_type=$2 OR (owner_type='user' AND owner_id=$3)) ORDER BY id FOR UPDATE`, s.Currency, system, p.User)
	if err != nil {
		return err
	}
	defer rows.Close()
	var wallet, contra string
	for rows.Next() {
		var id, kind string
		var balance, held int64
		if err = rows.Scan(&id, &kind, &balance, &held); err != nil {
			return err
		}
		d := delta
		if kind == "user" {
			wallet = id
			if delta < 0 && balance-held < -delta {
				return access.Problem{Status: 409, Code: "insufficient_balance"}
			}
		} else {
			contra = id
			d = -delta
		}
		if d > 0 && balance > math.MaxInt64-d || d < 0 && balance < math.MinInt64-d {
			return access.Problem{Status: 409, Code: "balance_limit"}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if wallet == "" || contra == "" {
		return errors.New("missing posting account")
	}
	if _, err = s.Tx.ExecContext(ctx, `INSERT INTO ledger_transactions(id,business_key,kind,currency,reversal_of,request_id)
 VALUES($1,$2,$3,$4,nullif($5,'')::uuid,$6)`, p.ID, p.Key, p.Kind, s.Currency, p.Original, p.RequestID); err != nil {
		return err
	}
	// Only the database's AFTER INSERT trigger updates the balance snapshot.
	_, err = s.Tx.ExecContext(ctx, `INSERT INTO ledger_entries(txn_id,account_id,currency,delta_minor)
 VALUES($1,$2,$3,$4),($1,$5,$3,$6)`, p.ID, wallet, s.Currency, delta, contra, -delta)
	return err
}

type Entry struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	OrderNo string    `json:"orderNo"`
	Delta   int64     `json:"deltaMinor,string"`
	Posted  time.Time `json:"postedAt"`
}
type Wallet struct {
	Currency  string  `json:"currency"`
	Balance   int64   `json:"balanceMinor,string"`
	Held      int64   `json:"heldMinor,string"`
	Available int64   `json:"availableMinor,string"`
	Frozen    bool    `json:"frozen"`
	Entries   []Entry `json:"entries"`
}

func (s Store) Wallet(ctx context.Context, user string, offset int) (Wallet, error) {
	w := Wallet{Currency: s.Currency, Entries: []Entry{}}
	// A single statement keeps the history and snapshot on one MVCC snapshot,
	// including when a different actor is refunding this user.
	rows, err := s.Tx.QueryContext(ctx, `SELECT a.balance_minor,a.held_minor,c.frozen,h.id,h.kind,h.order_no,h.delta_minor,h.posted_at
 FROM accounts a JOIN ledger_control c USING(currency)
 LEFT JOIN LATERAL (
 SELECT t.id,t.kind,o.order_no,e.delta_minor,t.posted_at FROM ledger_entries e
 JOIN ledger_transactions t ON t.id=e.txn_id JOIN payments p ON p.txn_id=coalesce(t.reversal_of,t.id)
 JOIN orders o ON o.id=p.order_id AND o.user_id=a.owner_id
 WHERE e.account_id=a.id ORDER BY t.posted_at DESC,t.id LIMIT 30 OFFSET $3
 ) h ON true WHERE a.owner_type='user' AND a.owner_id=$1 AND a.currency=$2 ORDER BY h.posted_at DESC,h.id`, user, s.Currency, offset)
	if err != nil {
		return w, err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		found = true
		var e Entry
		var id, kind, no sql.NullString
		var delta sql.NullInt64
		var at sql.NullTime
		if err = rows.Scan(&w.Balance, &w.Held, &w.Frozen, &id, &kind, &no, &delta, &at); err != nil {
			return w, err
		}
		if id.Valid {
			e.ID, e.Kind, e.OrderNo, e.Delta, e.Posted = id.String, kind.String, no.String, delta.Int64, at.Time.UTC()
			w.Entries = append(w.Entries, e)
		}
	}
	if err = rows.Err(); err != nil {
		return w, err
	}
	if !found {
		return w, errors.New("missing wallet")
	}
	w.Available = w.Balance - w.Held
	return w, nil
}
