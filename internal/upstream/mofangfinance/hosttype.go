package mofangfinance

import (
	"context"
	"strings"
)

type hostTypeKey struct{}

// WithHostType tags a request with the instance's upstream host type so an
// adapter can pick the right operation channel. dcimcloud (魔方云) and dedicated
// DCIM share the substring "dcim" but not the same API.
func WithHostType(ctx context.Context, hostType string) context.Context {
	return context.WithValue(ctx, hostTypeKey{}, strings.ToLower(strings.TrimSpace(hostType)))
}

// HostTypeOf reads the host type set by WithHostType.
func HostTypeOf(ctx context.Context) string {
	s, _ := ctx.Value(hostTypeKey{}).(string)
	return s
}

// IsDcimCloud reports ZJMF 魔方云 hosts. Their power, reinstall, VNC and rescue
// calls go through the cloud provision channel, not the dedicated /dcim API.
func IsDcimCloud(hostType string) bool {
	return strings.Contains(strings.ToLower(hostType), "dcimcloud")
}

// IsDedicatedDCIM reports a dedicated-server host. dcimcloud is excluded.
func IsDedicatedDCIM(hostType string) bool {
	t := strings.ToLower(hostType)
	return strings.Contains(t, "dcim") && !strings.Contains(t, "dcimcloud")
}
