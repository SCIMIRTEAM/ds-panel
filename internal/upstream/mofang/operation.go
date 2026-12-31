package mofang

import (
	"errors"
	"strings"
	"time"

	"ds-panel/internal/upstream"
)

func Rejected(code upstream.ErrorCode) (upstream.OperationResult, error) {
	return upstream.OperationResult{Outcome: upstream.OutcomeRejected, ErrorCode: code}, nil
}

// A failed read or payment after settlement is never proof of rejection.
func Unconfirmed(task string) (upstream.OperationResult, error) {
	if ValidID(task) {
		return upstream.OperationResult{Outcome: upstream.OutcomePending, RemoteTaskID: task}, nil
	}
	return upstream.OperationResult{Outcome: upstream.OutcomeUnknown, ErrorCode: upstream.ErrUnavailable}, nil
}
func Failure(err error) (upstream.OperationResult, error) {
	switch {
	case errors.Is(err, errRejected):
		return Rejected(upstream.ErrInvalidRequest)
	case errors.Is(err, errAuth):
		return Rejected(upstream.ErrUnauthorized)
	default:
		return Unconfirmed("")
	}
}
func Control(id string, err error) (upstream.OperationResult, error) {
	if errors.Is(err, ErrMissing) {
		return upstream.OperationResult{}, upstream.ErrUnsupported
	}
	if err != nil {
		return Failure(err)
	}
	now := time.Now().UTC()
	return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: id, EffectiveAt: &now}, nil
}
func Paid(d Object) bool {
	if d.Flag("paid", "is_paid", "auto_paid", "is_pay") {
		return true
	}
	for _, k := range []string{"status", "pay_status", "invoice_status", "order_status", "code"} {
		if strings.EqualFold(d.Str(k), "paid") {
			return true
		}
	}
	return false
}
func Snapshot(id, raw string, due int64) (upstream.ServiceSnapshot, error) {
	snap := upstream.ServiceSnapshot{RemoteID: id, Found: true, ObservedAt: time.Now().UTC(), RawStatus: raw}
	switch strings.ToLower(raw) {
	case "active":
		snap.Status = upstream.StatusActive
	case "pending":
		snap.Status = upstream.StatusProvisioning
	case "suspended":
		snap.Status = upstream.StatusSuspended
	case "terminated", "cancelled", "fraud", "deleted", "failed":
		snap.Status = upstream.StatusTerminated
	case "":
		return upstream.ServiceSnapshot{}, ErrResponse
	default:
		snap.Status = upstream.StatusUnknown
		snap.RawStatus = "unknown"
	}
	if due > 0 {
		t := time.Unix(due, 0).UTC()
		snap.ExpiresAt = &t
	}
	return snap, nil
}
func Confirm(snap upstream.ServiceSnapshot, prev time.Time, task string) (upstream.OperationResult, error) {
	if snap.Status == upstream.StatusActive && snap.ExpiresAt != nil && snap.ExpiresAt.After(prev) {
		return upstream.OperationResult{Outcome: upstream.OutcomeSucceeded, RemoteID: snap.RemoteID, ExpiresAt: snap.ExpiresAt}, nil
	}
	res, _ := Unconfirmed(task)
	res.RemoteID = snap.RemoteID
	return res, nil
}
func ReinstallBody(req upstream.ReinstallRequest) Object {
	b := Object{"os_id": req.OSID, "os_group": req.OSGroup}
	if req.Password != "" {
		b["password"] = req.Password
	}
	return b
}
