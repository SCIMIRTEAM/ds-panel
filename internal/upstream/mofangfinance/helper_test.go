package mofangfinance

import "ds-panel/internal/platform"

// newTestClient builds a client the way the adapter does: one authorized local
// endpoint, reached through the SSRF-hardened outbound proxy.
func newTestClient(cred Credentials) *Client {
	policy := platform.EndpointPolicy{ID: "test", BaseURL: cred.BaseURL, Status: "enabled", AllowLocal: true}
	return newClient(cred, policy, &platform.OutboundProxy{Environment: "demo"}, 0, nil)
}
