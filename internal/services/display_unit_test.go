package services

import (
	"context"
	"testing"

	"ds-panel/internal/upstream"
)

type baseOnlyAdapter struct{}

func (baseOnlyAdapter) Version() string { return "test/base" }
func (baseOnlyAdapter) Capabilities(context.Context, upstream.AccountRef) (upstream.CapabilitySet, error) {
	return upstream.CapabilitySet{}, nil
}
func (baseOnlyAdapter) Provision(context.Context, upstream.ProvisionRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) Renew(context.Context, upstream.RenewRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) Suspend(context.Context, upstream.SuspendRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) Resume(context.Context, upstream.ResumeRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) Terminate(context.Context, upstream.TerminateRequest) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) SyncStatus(context.Context, upstream.InstanceRef) (upstream.ServiceSnapshot, error) {
	return upstream.ServiceSnapshot{}, upstream.ErrUnsupported
}
func (baseOnlyAdapter) LookupOperation(context.Context, upstream.OperationRef) (upstream.OperationResult, error) {
	return upstream.OperationResult{}, upstream.ErrUnsupported
}

func TestOptionalCapabilityDetection(t *testing.T) {
	caps := InstanceCapabilities(baseOnlyAdapter{}, nil)
	for k, on := range caps {
		if on {
			t.Fatalf("base-only adapter unexpectedly advertises %s", k)
		}
	}
	if actions := InstanceActions(caps, nil, false); len(actions) != 0 {
		t.Fatalf("expected no actions, got %v", actions)
	}
	caps = map[string]bool{"power": true, "reinstall": true, "password": true, "vnc": true}
	actions := InstanceActions(caps, []string{"on", "vnc", "crack_pass"}, true)
	if len(actions) != 3 || actions[0] != "on" || actions[1] != "vnc" || actions[2] != "crack_pass" {
		t.Fatalf("module action filter failed: %v", actions)
	}
	if !ValidInstancePassword("GoodPass#1") || ValidInstancePassword("short") || ValidInstancePassword("has space #1") {
		t.Fatal("password validation mismatch")
	}
}
