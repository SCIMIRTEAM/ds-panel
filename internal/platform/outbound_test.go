package platform

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsBlockedIPClassification(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "127.255.255.254",
		"10.0.0.1", "172.16.0.1", "192.168.1.10",
		"169.254.169.254", "169.254.0.1",
		"100.64.0.1", "100.100.100.200",
		"0.0.0.0", "224.0.0.1", "255.255.255.255",
		"::1", "::", "fe80::1", "fc00::1", "fd12::1", "ff02::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254", "::ffff:10.0.0.1",
		"64:ff9b::169.254.169.254", "2001:db8::1",
	}
	for _, s := range blocked {
		ip := netip.MustParseAddr(s)
		if !IsBlockedIP(ip) {
			t.Fatalf("expected IP %s to be blocked by SSRF policy", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"}
	for _, s := range allowed {
		ip := netip.MustParseAddr(s)
		if IsBlockedIP(ip) {
			t.Fatalf("expected public IP %s to be allowed", s)
		}
	}
}

func TestOutboundProxySSRFProductionBlocksLocalAndPrivate(t *testing.T) {
	prodProxy := &OutboundProxy{Environment: "production"}

	// Production rejects AllowLocal endpoints.
	_, err := prodProxy.Do(t.Context(), OutboundRequest{
		Endpoint: EndpointPolicy{ID: "local-1", BaseURL: "http://127.0.0.1:9999", Status: "enabled", AllowLocal: true},
		Method:   "GET", Path: "/instances/1",
	})
	if !errors.Is(err, ErrLocalForbidden) {
		t.Fatalf("expected ErrLocalForbidden in production, got %v", err)
	}

	// Production rejects HTTP (non-HTTPS) endpoints.
	_, err = prodProxy.Do(t.Context(), OutboundRequest{
		Endpoint: EndpointPolicy{ID: "plain-1", BaseURL: "http://api.example.invalid", Status: "enabled"},
		Method:   "GET", Path: "/instances/1",
	})
	if !errors.Is(err, ErrLocalForbidden) {
		t.Fatalf("expected ErrLocalForbidden for HTTP in production, got %v", err)
	}

	// Rejects disabled and unauthorized endpoints.
	_, err = prodProxy.Do(t.Context(), OutboundRequest{
		Endpoint: EndpointPolicy{ID: "ep-off", BaseURL: "https://api.example.invalid", Status: "disabled"},
		Method:   "GET", Path: "/instances/1",
	})
	if !errors.Is(err, ErrEndpointDisabled) {
		t.Fatalf("expected ErrEndpointDisabled, got %v", err)
	}
	_, err = prodProxy.Do(t.Context(), OutboundRequest{
		Endpoint: EndpointPolicy{ID: "", BaseURL: "https://api.example.invalid", Status: "enabled"},
		Method:   "GET", Path: "/instances/1",
	})
	if !errors.Is(err, ErrEndpointUnauthorized) {
		t.Fatalf("expected ErrEndpointUnauthorized, got %v", err)
	}

	// Rejects cloud metadata / RFC1918 literal hosts even over HTTPS.
	for _, u := range []string{"https://169.254.169.254", "https://10.0.0.5", "https://127.0.0.1", "https://[::1]", "https://localhost"} {
		_, err = prodProxy.Do(t.Context(), OutboundRequest{
			Endpoint: EndpointPolicy{ID: "bad-ip", BaseURL: u, Status: "enabled"},
			Method:   "GET", Path: "/latest/meta-data",
		})
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("expected ErrSSRFBlocked for %s, got %v", u, err)
		}
	}

	// DNS rebinding / private DNS resolution attack: public-looking domain resolving to metadata or RFC1918 IP!
	for _, malicious := range [][]netip.Addr{
		{netip.MustParseAddr("169.254.169.254")},
		{netip.MustParseAddr("10.0.0.8")},
		{netip.MustParseAddr("::ffff:127.0.0.1")},
		// Mixed DNS answer (one public + one private) MUST also be blocked!
		{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("192.168.1.5")},
	} {
		rebindProxy := &OutboundProxy{
			Environment: "production",
			LookupIP: func(context.Context, string) ([]netip.Addr, error) {
				return malicious, nil
			},
		}
		_, err := rebindProxy.Do(t.Context(), OutboundRequest{
			Endpoint: EndpointPolicy{ID: "ep-rebind", BaseURL: "https://rebind.example.invalid", Status: "enabled"},
			Method:   "GET", Path: "/instances/1",
		})
		if !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("DNS rebinding to %v was not blocked: %v", malicious, err)
		}
	}

	// Even in demo mode with AllowLocal=true, non-loopback targets (metadata / RFC1918) are STILL blocked!
	demoProxy := &OutboundProxy{
		Environment: "demo",
		LookupIP: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		},
	}
	_, err = demoProxy.Do(t.Context(), OutboundRequest{
		Endpoint: EndpointPolicy{ID: "demo-rebind", BaseURL: "http://localhost:8080", Status: "enabled", AllowLocal: true},
		Method:   "GET", Path: "/instances/1",
	})
	if !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("demo AllowLocal allowed metadata resolution: %v", err)
	}
}

func TestOutboundProxyRedirectBodyLimitsConcurrencyAndRedaction(t *testing.T) {
	secretToken := "super-secret-bearer-token-9999"
	var sawAuth atomic.Bool
	var inFlight atomic.Int32
	var maxSeen atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data/", http.StatusFound)
		case "/huge":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("A"), 4096))
		case "/slow":
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(250 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/ok":
			if r.Header.Get("Authorization") == "Bearer "+secretToken {
				sawAuth.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Set-Cookie", "sensitive=1")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"running"}`))
		}
	}))
	defer srv.Close()

	ep := EndpointPolicy{ID: "local-test", BaseURL: srv.URL, Status: "enabled", AllowLocal: true}
	proxy := &OutboundProxy{
		Environment:      "demo",
		MaxRequestBytes:  128,
		MaxResponseBytes: 1024,
		DefaultTimeout:   2 * time.Second,
		MaxConcurrency:   2,
	}

	// 1. Valid request injects auth header and strips sensitive response headers.
	resp, err := proxy.Do(t.Context(), OutboundRequest{
		Endpoint:        ep,
		Method:          "GET",
		Path:            "/ok",
		AuthHeaderName:  "Authorization",
		AuthHeaderValue: "Bearer " + secretToken,
	})
	if err != nil {
		t.Fatalf("valid local demo request failed: %v", err)
	}
	if resp.StatusCode != 200 || !sawAuth.Load() {
		t.Fatalf("expected 200 with auth header injected: code=%d sawAuth=%v", resp.StatusCode, sawAuth.Load())
	}
	if resp.Headers.Get("Set-Cookie") != "" {
		t.Fatal("sensitive Set-Cookie response header was not filtered")
	}

	// 2. Redirect escape MUST be blocked and NEVER leak secret in error!
	_, err = proxy.Do(t.Context(), OutboundRequest{
		Endpoint:        ep,
		Method:          "GET",
		Path:            "/redirect",
		AuthHeaderName:  "Authorization",
		AuthHeaderValue: "Bearer " + secretToken,
	})
	if !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("redirect escape not blocked: %v", err)
	}
	if strings.Contains(err.Error(), secretToken) || strings.Contains(err.Error(), "169.254") {
		t.Fatalf("error leaked secret or redirect target: %v", err)
	}

	// 3. Oversized request body blocked before sending.
	_, err = proxy.Do(t.Context(), OutboundRequest{
		Endpoint: ep, Method: "POST", Path: "/ok", Body: bytes.Repeat([]byte("x"), 256),
	})
	if !errors.Is(err, ErrRequestTooLarge) {
		t.Fatalf("expected ErrRequestTooLarge, got %v", err)
	}

	// 4. Oversized response body blocked.
	_, err = proxy.Do(t.Context(), OutboundRequest{
		Endpoint: ep, Method: "GET", Path: "/huge",
	})
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("expected ErrResponseTooLarge, got %v", err)
	}

	// 5. Path traversal / query injection blocked.
	for _, badPath := range []string{"/../admin", "/ok?x=1", "http://evil.invalid/x", "/ok\r\nX-Inject: 1"} {
		_, err = proxy.Do(t.Context(), OutboundRequest{Endpoint: ep, Method: "GET", Path: badPath})
		if !errors.Is(err, ErrInvalidOutboundPath) {
			t.Fatalf("bad path %q was not rejected: %v", badPath, err)
		}
	}

	// 6. Timeout enforcement.
	_, err = proxy.Do(t.Context(), OutboundRequest{
		Endpoint: ep, Method: "GET", Path: "/slow", Timeout: 50 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	// Wait for the cancelled server handler from step 6 to finish before measuring step 7 concurrency.
	for inFlight.Load() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	maxSeen.Store(0)

	// 7. Concurrency limit cap (MaxConcurrency=2 with 4 simultaneous requests).
	var wg sync.WaitGroup
	var rejected atomic.Int32
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := proxy.Do(t.Context(), OutboundRequest{Endpoint: ep, Method: "GET", Path: "/slow", Timeout: time.Second})
			if errors.Is(e, ErrOutboundConcurrency) {
				rejected.Add(1)
			}
		}()
	}
	wg.Wait()
	if maxSeen.Load() > 2 || rejected.Load() == 0 {
		t.Fatalf("concurrency cap failed: maxSeen=%d rejected=%d", maxSeen.Load(), rejected.Load())
	}
}
