package mofang

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"ds-panel/internal/upstream"
)

// Checkpoint contains only normalized numeric references and progress.
// Never serialize a wire payload, a session or an upstream error here.
type Checkpoint struct {
	Step      string `json:"step,omitempty"`
	Positions []int  `json:"positions,omitempty"`
	Order     string `json:"order,omitempty"`
	Paid      bool   `json:"paid,omitempty"`
	Previous  int64  `json:"previous,omitempty"`
	Host      string `json:"host,omitempty"`
	Expires   int64  `json:"expires,omitempty"`
}

type Flow struct {
	Checkpoint
	save func(context.Context, Checkpoint) error
}

type flowKey struct{}

func WithCheckpoint(ctx context.Context, cp Checkpoint, save func(context.Context, Checkpoint) error) context.Context {
	return context.WithValue(ctx, flowKey{}, &Flow{cp, save})
}

type localOperation struct {
	sync.Mutex
	cp Checkpoint
}

// Workers always supply durable storage. Direct adapter callers can also
// serialize calls with the same key for the lifetime of their client.
func (c *Client) Begin(ctx context.Context, account, action string, header upstream.OperationHeader) (context.Context, *Flow, func()) {
	if f, ok := ctx.Value(flowKey{}).(*Flow); ok {
		return ctx, f, func() {}
	}
	key := header.IdempotencyKey
	if key == "" {
		key = header.OperationID
	}
	op := &localOperation{}
	if key != "" {
		v, _ := c.operations.LoadOrStore([3]string{account, action, key}, op)
		op = v.(*localOperation)
	}
	op.Lock()
	ctx = WithCheckpoint(ctx, op.cp, func(_ context.Context, cp Checkpoint) error { op.cp = cp; return nil })
	return ctx, ctx.Value(flowKey{}).(*Flow), op.Unlock
}

func (f *Flow) saveState(ctx context.Context, next Checkpoint) bool {
	if f.save == nil || f.save(ctx, next) != nil {
		return false
	}
	f.Checkpoint = next
	return true
}

func (f *Flow) Mark(ctx context.Context, step string) bool {
	next := f.Checkpoint
	next.Step = step
	return f.saveState(ctx, next)
}

func (f *Flow) RecordPositions(ctx context.Context, step string, pos []int) bool {
	if len(pos) == 0 {
		return false
	}
	next := f.Checkpoint
	next.Step = step
	next.Positions = append([]int(nil), pos...)
	return f.saveState(ctx, next)
}

func (f *Flow) MarkConfirmed(ctx context.Context, host string, ts int64) bool {
	if !ValidID(host) || ts <= 0 {
		return false
	}
	next := f.Checkpoint
	next.Step = "confirmed"
	next.Host = host
	next.Expires = ts
	return f.saveState(ctx, next)
}

// Reset clears a checkpoint only after an explicit first-step rejection with no
// prior side effects. Never call it after any earlier step succeeded.
func (f *Flow) Reset(ctx context.Context) bool {
	return f.saveState(ctx, Checkpoint{})
}

func (f *Flow) FirstStepFailure(ctx context.Context, err error) (upstream.OperationResult, error) {
	if errors.Is(err, errRejected) || (errors.Is(err, errAuth) && !errors.Is(err, errBusinessAuth)) {
		if !f.Reset(ctx) {
			return Unconfirmed("")
		}
		return Failure(err)
	}
	return Unconfirmed("")
}

func (f *Flow) ResetRejected(ctx context.Context, code upstream.ErrorCode) (upstream.OperationResult, error) {
	if !f.Reset(ctx) {
		return Unconfirmed("")
	}
	return Rejected(code)
}

func (f *Flow) OpenFailure(err error) (upstream.OperationResult, error) {
	if f.Step != "" {
		return Unconfirmed(f.Order)
	}
	return Failure(err)
}

func (f *Flow) RecordOrder(ctx context.Context, step, id string, paid bool) bool {
	if step == "renewed" && (id == "" || id == "0") {
		id = ""
		paid = true
	} else if !ValidID(id) {
		return false
	}
	next := f.Checkpoint
	next.Step, next.Order, next.Paid = step, id, paid
	return f.saveState(ctx, next)
}

type Payment func(context.Context, *Session, string) (Object, error)

// Sending is a one-way boundary. On re-entry, only host/order reads are
// allowed until the outcome is established, even after an interrupted save.
func (f *Flow) Pay(ctx context.Context, s *Session, pay Payment) bool {
	switch f.Step {
	case "paying", "paid", "renewing":
		return true
	case "settled", "renewed":
		if !f.Paid {
			if !ValidID(f.Order) || !f.Mark(ctx, "paying") {
				return false
			}
			res, err := pay(ctx, s, f.Order)
			if err != nil || res.Flag("need_security_verify") || res.Data().Flag("need_security_verify") {
				return false
			}
			for _, d := range []Object{res, res.Data()} {
				for _, key := range []string{"code", "status", "order_status", "invoice_status", "pay_status"} {
					if strings.EqualFold(d.Str(key), "Unpaid") {
						return false
					}
				}
			}
		}
		next := f.Checkpoint
		next.Step = "paid"
		next.Paid = true
		return f.saveState(ctx, next)
	}
	return false
}

func (f *Flow) Confirm(ctx context.Context, snap upstream.ServiceSnapshot) (upstream.OperationResult, error) {
	if f.Step == "confirmed" {
		due := time.Unix(f.Expires, 0).UTC()
		return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: f.Host, ExpiresAt: &due}, nil
	}
	res, err := Confirm(snap, time.Unix(f.Previous, 0), f.Order)
	if res.Outcome == upstream.OutcomeSucceeded {
		if !f.MarkConfirmed(ctx, snap.RemoteID, res.ExpiresAt.Unix()) {
			return Unconfirmed(f.Order)
		}
	}
	return res, err
}

type Details func(context.Context, *Session, string) (upstream.ServiceSnapshot, error)
type PrepareRenew func(context.Context, *Session) (string, Object, error)

func (c *Client) RenewHost(ctx context.Context, r upstream.RenewRequest, details Details, prepare PrepareRenew, pay Payment) (upstream.OperationResult, error) {
	id := r.Instance.RemoteID
	if !ValidID(id) || !upstream.ValidCycle(r.CycleUnit) || r.CycleCount < 0 || r.CycleCount > 1 {
		return Rejected(upstream.ErrInvalidRequest)
	}
	ctx, f, done := c.Begin(ctx, r.Instance.AccountID, "renew", r.OperationHeader)
	defer done()
	if f.Step == "confirmed" {
		return f.Confirm(ctx, upstream.ServiceSnapshot{})
	}
	s, err := c.Open(ctx, r.Instance.AccountID)
	if err != nil {
		return f.OpenFailure(err)
	}
	if f.Step == "" {
		path, body, err := prepare(ctx, s)
		if err == upstream.ErrUnsupported {
			return Rejected(upstream.ErrNotSupported)
		}
		if err != nil {
			return Failure(err)
		}
		if path == "" {
			return Rejected(upstream.ErrInvalidRequest)
		}
		prev := r.PreviousExpiresAt
		if prev.IsZero() {
			snap, err := details(ctx, s, id)
			if err != nil || snap.ExpiresAt == nil {
				return Unconfirmed("")
			}
			prev = *snap.ExpiresAt
		}
		next := f.Checkpoint
		next.Step = "renewing"
		next.Previous = prev.Unix()
		if !f.saveState(ctx, next) {
			return Unconfirmed("")
		}
		order, err := s.Post(ctx, path, body)
		if err != nil {
			return f.FirstStepFailure(ctx, err)
		}
		d := order.Data()
		if order.Flag("need_security_verify") || d.Flag("need_security_verify") {
			return f.ResetRejected(ctx, upstream.ErrUnauthorized)
		}
		orderID := d.Str("order_id")
		if c.Plugin == Finance {
			orderID = d.Str("invoice_id", "invoiceid")
		}
		if !f.RecordOrder(ctx, "renewed", orderID, Paid(d)) {
			return Unconfirmed("")
		}
	}
	if f.Previous <= 0 || !f.Pay(ctx, s, pay) {
		return Unconfirmed(f.Order)
	}
	snap, _ := details(ctx, s, id)
	snap.RemoteID = id
	return f.Confirm(ctx, snap)
}
