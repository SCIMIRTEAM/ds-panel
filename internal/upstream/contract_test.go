package upstream

import (
	"errors"
	"testing"
	"time"
)

func TestRegistryBlocksMockInProduction(t *testing.T) {
	r := NewRegistry()
	if _, err := r.Resolve("mock", "production"); !errors.Is(err, ErrForbiddenMock) {
		t.Fatalf("expected ErrForbiddenMock in production, got %v", err)
	}
	if _, err := r.Resolve("mock", ""); !errors.Is(err, ErrForbiddenMock) {
		t.Fatalf("expected ErrForbiddenMock for empty environment, got %v", err)
	}
	if _, err := r.Resolve("placeholder", "demo"); !errors.Is(err, ErrNoAdapter) {
		t.Fatalf("expected ErrNoAdapter for placeholder, got %v", err)
	}
}

func TestNormalizeResultEvidenceRules(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	later := now.Add(30 * 24 * time.Hour)

	// Transport errors are never translated into confirmed rejections.
	res := NormalizeResult("provision", OperationResult{}, errors.New("connection reset"), nil)
	if res.Outcome != OutcomeUnknown || res.ErrorCode != ErrUnavailable {
		t.Fatalf("transport error misclassified: %+v", res)
	}

	// Provision success requires both remoteId and expiresAt.
	res = NormalizeResult("provision", OperationResult{Outcome: OutcomeSucceeded, RemoteID: "vm-1"}, nil, nil)
	if res.Outcome != OutcomeUnknown || res.ErrorCode != ErrInvalidEvidence {
		t.Fatalf("provision without expiresAt accepted: %+v", res)
	}
	res = NormalizeResult("provision", OperationResult{Outcome: OutcomeSucceeded, RemoteID: "vm-1", ExpiresAt: &later}, nil, nil)
	if res.Outcome != OutcomeSucceeded || res.EvidenceDigest == "" {
		t.Fatalf("valid provision rejected: %+v", res)
	}

	// Renew success requires new expiry strictly after previous expiry.
	res = NormalizeResult("renew", OperationResult{Outcome: OutcomeSucceeded, ExpiresAt: &now}, nil, &now)
	if res.Outcome != OutcomeUnknown || res.ErrorCode != ErrInvalidEvidence {
		t.Fatalf("renew without extended expiry accepted: %+v", res)
	}
	res = NormalizeResult("renew", OperationResult{Outcome: OutcomeSucceeded, ExpiresAt: &later}, nil, &now)
	if res.Outcome != OutcomeSucceeded {
		t.Fatalf("valid renew rejected: %+v", res)
	}

	// Terminate never treats not_found as confirmed termination.
	res = NormalizeResult("terminate", OperationResult{Outcome: OutcomeSucceeded, EffectiveAt: &now, ErrorCode: ErrNotFound}, nil, nil)
	if res.Outcome != OutcomeUnknown {
		t.Fatalf("not_found treated as terminated: %+v", res)
	}
	res = NormalizeResult("terminate", OperationResult{Outcome: OutcomeSucceeded, EffectiveAt: &now}, nil, nil)
	if res.Outcome != OutcomeSucceeded {
		t.Fatalf("confirmed terminate rejected: %+v", res)
	}

	// Rejected without error classification downgrades to unknown.
	res = NormalizeResult("suspend", OperationResult{Outcome: OutcomeRejected}, nil, nil)
	if res.Outcome != OutcomeUnknown {
		t.Fatalf("unclassified rejection accepted: %+v", res)
	}
}
