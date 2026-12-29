// Package platform runs durable database jobs. Each subscriber has its own
// job and acknowledgement, independent of other subscribers' progress.
package platform

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

var ErrLease = errors.New("job lease lost")
var errSubscriber = errors.New("subscriber rejected event")

const maxAttempts = 5

type Worker struct{ DB *sql.DB }
type Lease struct {
	ID    string
	Token int64
}

func (w Worker) Claim(ctx context.Context) (Lease, error) {
	var l Lease
	err := w.DB.QueryRowContext(ctx, `WITH candidate AS (
 SELECT id FROM jobs WHERE (status='queued' AND run_at<=statement_timestamp())
 OR (status='running' AND lease_until<=statement_timestamp())
 ORDER BY run_at,id LIMIT 1 FOR UPDATE SKIP LOCKED
 ), claimed AS (
 UPDATE jobs j SET status='running',lease_until=clock_timestamp()+interval '30 seconds',
 lease_token=lease_token+1,attempts=attempts+1 FROM candidate c WHERE j.id=c.id
 RETURNING j.id,j.lease_token,j.event_id,j.subscriber,j.attempts
 ), started AS (
 UPDATE event_deliveries d SET state='running',attempts=c.attempts FROM claimed c
 WHERE d.event_id=c.event_id AND d.subscriber=c.subscriber)
 SELECT id,lease_token FROM claimed`).Scan(&l.ID, &l.Token)
	return l, err
}

const validLease = `id=$1 AND lease_token=$2 AND status='running' AND lease_until>clock_timestamp()`

func (w Worker) Renew(ctx context.Context, l Lease) error {
	r, err := w.DB.ExecContext(ctx, "UPDATE jobs SET lease_until=clock_timestamp()+interval '30 seconds' WHERE "+validLease, l.ID, l.Token)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return ErrLease
	}
	return err
}

// End the lease, apply the local effect and acknowledge as one short
// transaction. Long preparation must renew before expiration, outside it.
func (w Worker) Finish(ctx context.Context, l Lease, failed bool) error {
	tx, err := w.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var subscriber, event string
	var attempts int
	err = tx.QueryRowContext(ctx, "SELECT event_id,subscriber,attempts FROM jobs WHERE "+validLease+" FOR UPDATE", l.ID, l.Token).Scan(&event, &subscriber, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrLease
	}
	if err != nil {
		return err
	}
	status, reason := "done", ""
	if failed || attempts > maxAttempts {
		status, reason = "queued", "subscriber_failed"
		if attempts >= maxAttempts {
			status = "review"
			_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id,metadata)
    VALUES('outbox.review',$1,'failure',gen_random_uuid(),jsonb_build_object('attempts',$2::int))`, l.ID, attempts)
			if err != nil {
				return err
			}
		}
	} else {
		if err = effect(ctx, tx, event, subscriber); err != nil {
			return err
		}
	}
	r, err := tx.ExecContext(ctx, `UPDATE jobs SET status=$3,last_error=$4,lease_until=NULL,
 run_at=CASE WHEN $3='queued' THEN clock_timestamp()+interval '1 second'*(1<<least(attempts,6)) ELSE run_at END WHERE `+validLease, l.ID, l.Token, status, reason)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLease
	}
	_, err = tx.ExecContext(ctx, `UPDATE event_deliveries SET state=$3,confirmed_at=CASE WHEN $3='done' THEN clock_timestamp() ELSE NULL END
 WHERE event_id=$1 AND subscriber=$2`, event, subscriber, status)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func effect(ctx context.Context, tx *sql.Tx, event, subscriber string) error {
	var stmt string
	switch subscriber {
	case "timeline":
		stmt = `INSERT INTO order_timeline(event_id,order_id,action,occurred_at)
 SELECT event_id,aggregate_id,type,created_at FROM outbox_events WHERE event_id=$1 ON CONFLICT(event_id) DO NOTHING`
	case "settlement":
		// The event is a notification, never a command to move funds again.
		var valid bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM outbox_events e JOIN payments p ON p.order_id=e.aggregate_id
 LEFT JOIN refunds r ON r.payment_id=p.id WHERE e.event_id=$1 AND e.txn_id=CASE WHEN e.type='order.refunded' THEN r.txn_id ELSE p.txn_id END
 AND e.payload->>'amountMinor'=p.amount_minor::text AND e.payload->>'currency'=p.currency)`, event).Scan(&valid)
		if err != nil {
			return err
		}
		if !valid {
			return errSubscriber
		}
		stmt = `INSERT INTO settlement_receipts(event_id,txn_id) SELECT event_id,txn_id FROM outbox_events WHERE event_id=$1 ON CONFLICT(event_id) DO NOTHING`
	default:
		return errSubscriber
	}
	_, err := tx.ExecContext(ctx, stmt, event)
	return err
}

func (w Worker) Drain(ctx context.Context) error {
	for range 32 {
		l, err := w.Claim(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = w.Finish(ctx, l, false); err != nil && !errors.Is(err, ErrLease) {
			if err = w.Finish(ctx, l, true); err != nil && !errors.Is(err, ErrLease) {
				return err
			}
		}
	}
	return nil
}

type Job struct {
	ID         string     `json:"id"`
	Event      string     `json:"eventId"`
	Type       string     `json:"type"`
	Subscriber string     `json:"subscriber"`
	State      string     `json:"state"`
	Status     string     `json:"status"`
	Attempts   int        `json:"attempts"`
	Run        time.Time  `json:"runAt"`
	Lease      *time.Time `json:"leaseUntil,omitempty"`
	Reason     string     `json:"lastError,omitempty"`
}

func Queue(ctx context.Context, tx *sql.Tx, offset int) ([]Job, error) {
	rows, err := tx.QueryContext(ctx, `SELECT j.id,j.event_id,e.type,j.subscriber,d.state,j.status,j.attempts,j.run_at,j.lease_until,j.last_error
 FROM jobs j JOIN event_deliveries d USING(event_id,subscriber) JOIN outbox_events e USING(event_id)
 ORDER BY (j.status='review') DESC,(j.status='done'),e.created_at DESC,j.id LIMIT 50 OFFSET $1`, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		if err = rows.Scan(&j.ID, &j.Event, &j.Type, &j.Subscriber, &j.State, &j.Status, &j.Attempts, &j.Run, &j.Lease, &j.Reason); err != nil {
			return nil, err
		}
		j.Run = j.Run.UTC()
		if j.Lease != nil {
			*j.Lease = j.Lease.UTC()
		}
		out = append(out, j)
	}
	return out, rows.Err()
}
