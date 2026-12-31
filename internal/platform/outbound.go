package platform

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultMaxRequestBytes  = 64 << 10  // 64 KiB
	DefaultMaxResponseBytes = 256 << 10 // 256 KiB
	MaxAllowedResponseBytes = 16 << 20  // 16 MiB absolute ceiling for per-request overrides
	DefaultOutboundTimeout  = 10 * time.Second
	MaxOutboundTimeout      = 20 * time.Second
	DefaultMaxConcurrency   = 8
)

var (
	ErrEndpointUnauthorized = errors.New("outbound endpoint not authorized")
	ErrEndpointDisabled     = errors.New("outbound endpoint disabled")
	ErrLocalForbidden       = errors.New("local or non-https outbound target forbidden outside demo mode")
	ErrSSRFBlocked          = errors.New("outbound destination IP blocked by SSRF policy")
	ErrRedirectBlocked      = errors.New("outbound HTTP redirects are forbidden")
	ErrRequestTooLarge      = errors.New("outbound request body exceeds size limit")
	ErrResponseTooLarge     = errors.New("outbound response body exceeds size limit")
	ErrInvalidOutboundPath  = errors.New("invalid outbound request path or method")
	ErrOutboundConcurrency  = errors.New("outbound concurrency limit reached")
)

var blockedPrefixes = mustPrefixes(
	"0.0.0.0/8",       // RFC 1122 "this network"
	"10.0.0.0/8",      // RFC 1918
	"100.64.0.0/10",   // RFC 6598 CGNAT / cloud internal metadata (e.g. 100.100.100.200)
	"127.0.0.0/8",     // Loopback
	"169.254.0.0/16",  // Link-local / cloud metadata (169.254.169.254)
	"172.16.0.0/12",   // RFC 1918
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // TEST-NET-1
	"192.168.0.0/16",  // RFC 1918
	"198.18.0.0/15",   // Benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"224.0.0.0/4",     // Multicast
	"240.0.0.0/4",     // Reserved / broadcast
	"::/128",          // Unspecified
	"::1/128",         // Loopback
	"64:ff9b::/96",    // NAT64 well-known prefix
	"64:ff9b:1::/48",  // NAT64 local-use
	"100::/64",        // Discard-only
	"2001:db8::/32",   // Documentation
	"fc00::/7",        // Unique local IPv6
	"fe80::/10",       // Link-local IPv6
	"ff00::/8",        // Multicast IPv6
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// IsBlockedIP returns true if addr is non-public, loopback, RFC1918 private,
// link-local/metadata, multicast, unspecified, or special-use. IPv4-mapped
// IPv6 addresses (e.g. ::ffff:169.254.169.254) are unmapped before checking.
func IsBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsUnspecified() || addr.IsLoopback() || addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() || addr.IsMulticast() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// EndpointPolicy describes a single administrator-authorized outbound endpoint.
type EndpointPolicy struct {
	ID         string
	BaseURL    string
	Status     string // "enabled" | "disabled"
	AllowLocal bool   // Only allowed in environment="demo" for controlled local loopback targets
}

// ValidateEndpointPolicy checks static URL/scheme/environment rules before saving
// or using an authorized endpoint.
func ValidateEndpointPolicy(ep EndpointPolicy, environment string) (*url.URL, error) {
	if strings.TrimSpace(ep.ID) == "" {
		return nil, ErrEndpointUnauthorized
	}
	if ep.Status != "enabled" {
		return nil, ErrEndpointDisabled
	}
	u, err := url.Parse(strings.TrimSpace(ep.BaseURL))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, ErrEndpointUnauthorized
	}
	if ep.AllowLocal {
		if environment != "demo" {
			return nil, ErrLocalForbidden
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, ErrLocalForbidden
		}
		host := strings.ToLower(u.Hostname())
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return nil, ErrSSRFBlocked
		}
		return u, nil
	}
	// Production or non-local target: HTTPS mandatory; reject IP literals targeting blocked ranges.
	if u.Scheme != "https" {
		return nil, ErrLocalForbidden
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, ErrSSRFBlocked
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsBlockedIP(ip) {
			return nil, ErrSSRFBlocked
		}
	}
	return u, nil
}

// OutboundRequest describes a restricted outbound HTTP call bound to a single
// authorized endpoint policy. AuthHeaderValue is injected only into the wire
// request and is never logged or echoed in errors.
type OutboundRequest struct {
	Endpoint         EndpointPolicy
	Method           string
	Path             string // relative path starting with "/"
	Query            url.Values
	Headers          map[string]string
	AuthHeaderName   string
	AuthHeaderValue  string
	Body             []byte
	Timeout          time.Duration
	MaxResponseBytes int // Optional per-request body limit, capped by MaxAllowedResponseBytes.
}

type OutboundResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
	Duration   time.Duration
}

// OutboundProxy enforces SSRF-hardened outbound HTTP requests with DialContext
// IP verification (anti-DNS-rebinding), disabled redirects, strict payload/body
// bounds, timeouts and concurrency caps.
type OutboundProxy struct {
	Environment      string
	MaxRequestBytes  int
	MaxResponseBytes int
	DefaultTimeout   time.Duration
	MaxTimeout       time.Duration // Optional per-proxy override, capped at one minute.
	MaxConcurrency   int
	TLSConfig        *tls.Config

	// LookupIP allows injecting deterministic DNS resolution in tests.
	LookupIP func(ctx context.Context, host string) ([]netip.Addr, error)

	mu  sync.Mutex
	sem chan struct{}
}

func (p *OutboundProxy) timeoutLimit() time.Duration {
	if p.MaxTimeout <= 0 {
		return MaxOutboundTimeout
	}
	return min(p.MaxTimeout, time.Minute)
}

func (p *OutboundProxy) limits() (reqMax, respMax int, timeout time.Duration, conc int) {
	reqMax = p.MaxRequestBytes
	if reqMax <= 0 {
		reqMax = DefaultMaxRequestBytes
	}
	respMax = p.MaxResponseBytes
	if respMax <= 0 {
		respMax = DefaultMaxResponseBytes
	}
	timeout = p.DefaultTimeout
	if timeout <= 0 {
		timeout = DefaultOutboundTimeout
	}
	timeout = min(timeout, p.timeoutLimit())
	conc = p.MaxConcurrency
	if conc <= 0 {
		conc = DefaultMaxConcurrency
	}
	return
}

func (p *OutboundProxy) acquire(ctx context.Context, limit int) (func(), error) {
	p.mu.Lock()
	if p.sem == nil {
		p.sem = make(chan struct{}, limit)
	}
	sem := p.sem
	p.mu.Unlock()

	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
		// Wait briefly up to ctx deadline if full, or return concurrency error.
		timer := time.NewTimer(150 * time.Millisecond)
		defer timer.Stop()
		select {
		case sem <- struct{}{}:
			return func() { <-sem }, nil
		case <-timer.C:
			return nil, ErrOutboundConcurrency
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (p *OutboundProxy) resolveHost(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	if p.LookupIP != nil {
		return p.LookupIP(ctx, host)
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, item := range ips {
		if addr, ok := netip.AddrFromSlice(item.IP); ok {
			out = append(out, addr.Unmap())
		}
	}
	return out, nil
}

func validateRelativePath(path string) error {
	if path == "" || !strings.HasPrefix(path, "/") || len(path) > 512 {
		return ErrInvalidOutboundPath
	}
	if strings.Contains(path, "..") || strings.Contains(path, "//") || strings.Contains(path, "\\") ||
		strings.Contains(path, "@") || strings.ContainsAny(path, "\r\n\t\x00#?") {
		return ErrInvalidOutboundPath
	}
	return nil
}

func validMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// Do executes a single restricted HTTP request against an authorized endpoint.
func (p *OutboundProxy) Do(ctx context.Context, req OutboundRequest) (OutboundResponse, error) {
	reqMax, respMax, defTimeout, concLimit := p.limits()
	if req.MaxResponseBytes > respMax {
		respMax = min(req.MaxResponseBytes, MaxAllowedResponseBytes)
	}
	if !validMethod(req.Method) || validateRelativePath(req.Path) != nil {
		return OutboundResponse{}, ErrInvalidOutboundPath
	}
	if len(req.Body) > reqMax {
		return OutboundResponse{}, ErrRequestTooLarge
	}

	base, err := ValidateEndpointPolicy(req.Endpoint, p.Environment)
	if err != nil {
		return OutboundResponse{}, err
	}

	release, err := p.acquire(ctx, concLimit)
	if err != nil {
		return OutboundResponse{}, err
	}
	defer release()

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defTimeout
	}
	timeout = min(timeout, p.timeoutLimit())
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Safely combine normalized base path and validated relative path.
	joinedPath := strings.TrimRight(base.Path, "/") + req.Path
	targetURL := &url.URL{
		Scheme:   base.Scheme,
		Host:     base.Host,
		Path:     joinedPath,
		RawQuery: req.Query.Encode(),
	}

	if len(targetURL.RawQuery) > 2048 {
		return OutboundResponse{}, ErrInvalidOutboundPath
	}
	allowLoopback := req.Endpoint.AllowLocal && p.Environment == "demo"
	expectedHost := strings.ToLower(base.Hostname())
	expectedPort := base.Port()
	if expectedPort == "" {
		if base.Scheme == "https" {
			expectedPort = "443"
		} else {
			expectedPort = "80"
		}
	}

	connTimeout := min(timeout, 10*time.Second)
	dialer := &net.Dialer{Timeout: connTimeout, KeepAlive: 0}
	dialContext := func(dctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrSSRFBlocked
		}
		if !strings.EqualFold(host, expectedHost) || port != expectedPort {
			return nil, ErrSSRFBlocked
		}
		addrs, err := p.resolveHost(dctx, host)
		if err != nil || len(addrs) == 0 {
			return nil, ErrSSRFBlocked
		}
		// Reject the entire lookup if ANY resolved address violates policy
		// (prevents mixed-record DNS rebinding / fallback attacks).
		validAddrs := make([]netip.Addr, 0, len(addrs))
		for _, a := range addrs {
			a = a.Unmap()
			if allowLoopback {
				if !a.IsLoopback() {
					return nil, ErrSSRFBlocked
				}
			} else {
				if IsBlockedIP(a) {
					return nil, ErrSSRFBlocked
				}
			}
			validAddrs = append(validAddrs, a)
		}
		var lastErr error
		for _, a := range validAddrs {
			// Dial the validated IP literal directly so DNS is never re-resolved.
			conn, err := dialer.DialContext(dctx, network, net.JoinHostPort(a.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = ErrSSRFBlocked
		}
		return nil, lastErr
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: base.Hostname(),
	}
	if p.TLSConfig != nil {
		tlsCfg = p.TLSConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = base.Hostname()
		}
	}

	tr := &http.Transport{
		DialContext:           dialContext,
		TLSClientConfig:       tlsCfg,
		DisableKeepAlives:     true,
		MaxIdleConns:          0,
		TLSHandshakeTimeout:   connTimeout,
		ResponseHeaderTimeout: timeout,
		Proxy:                 nil, // Never allow environment HTTP_PROXY to bypass SSRF policy.
	}
	defer tr.CloseIdleConnections()

	client := &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return ErrRedirectBlocked
		},
	}

	var bodyReader io.Reader
	if len(req.Body) > 0 {
		bodyReader = bytes.NewReader(req.Body)
	}
	httpReq, err := http.NewRequestWithContext(callCtx, req.Method, targetURL.String(), bodyReader)
	if err != nil {
		return OutboundResponse{}, ErrInvalidOutboundPath
	}
	httpReq.Header.Set("Accept", "application/json")
	if len(req.Body) > 0 {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	for k, v := range req.Headers {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || lk == "host" || lk == "authorization" || lk == "cookie" || lk == "x-api-key" {
			continue
		}
		if strings.ContainsAny(k+v, "\r\n\x00") {
			return OutboundResponse{}, ErrInvalidOutboundPath
		}
		httpReq.Header.Set(k, v)
	}
	// Host injects authentication credential at the very last step.
	if req.AuthHeaderName != "" && req.AuthHeaderValue != "" {
		if strings.ContainsAny(req.AuthHeaderName+req.AuthHeaderValue, "\r\n\x00") {
			return OutboundResponse{}, ErrInvalidOutboundPath
		}
		httpReq.Header.Set(req.AuthHeaderName, req.AuthHeaderValue)
	}

	start := time.Now()
	resp, err := client.Do(httpReq)
	dur := time.Since(start)
	if err != nil {
		return OutboundResponse{Duration: dur}, sanitizeOutboundErr(err)
	}
	defer resp.Body.Close()

	// Reject redirect responses explicitly; 304 carries no Location and is a valid cache revalidation result.
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
		return OutboundResponse{StatusCode: resp.StatusCode, Duration: dur}, ErrRedirectBlocked
	}

	limited, err := io.ReadAll(io.LimitReader(resp.Body, int64(respMax)+1))
	if err != nil {
		return OutboundResponse{StatusCode: resp.StatusCode, Duration: dur}, sanitizeOutboundErr(err)
	}
	if len(limited) > respMax {
		return OutboundResponse{StatusCode: resp.StatusCode, Duration: dur}, ErrResponseTooLarge
	}

	// Copy only non-sensitive response headers.
	safeHeaders := http.Header{}
	for _, h := range []string{"Content-Type", "Retry-After", "X-Request-Id", "ETag", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
		if vals := resp.Header.Values(h); len(vals) > 0 {
			safeHeaders[h] = append([]string(nil), vals...)
		}
	}
	return OutboundResponse{
		StatusCode: resp.StatusCode,
		Headers:    safeHeaders,
		Body:       limited,
		Duration:   dur,
	}, nil
}

const (
	DefaultMaxDownloadBytes = 256 << 20 // 256 MiB
	DefaultDownloadTimeout  = 2 * time.Minute
	MaxDownloadTimeout      = 10 * time.Minute
	MaxDownloadRedirects    = 5
)

// DownloadRequest describes a bounded, SSRF-hardened streaming HTTP GET download.
// Download supports optional per-hop SSRF-validated redirects, while applying identical
// IP blocking, anti-DNS-rebinding IP pinning, TLS 1.2+, and no-proxy rules.
type DownloadRequest struct {
	URL            string
	Headers        map[string]string
	AllowLocal     bool // Only honored when Environment == "demo" (strictly loopback only)
	AllowRedirects bool
	MaxRedirects   int
	MaxBytes       int64
	Timeout        time.Duration
}

type DownloadResult struct {
	StatusCode int
	Headers    http.Header
	Written    int64
	Duration   time.Duration
}

// ValidateDownloadURL validates a full download URL against SSRF and scheme rules.
func ValidateDownloadURL(rawURL string, allowLocal bool, environment string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, ErrEndpointUnauthorized
	}
	if strings.ContainsAny(rawURL, "\r\n\x00") {
		return nil, ErrInvalidOutboundPath
	}
	if allowLocal {
		if environment != "demo" {
			return nil, ErrLocalForbidden
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, ErrLocalForbidden
		}
		host := strings.ToLower(u.Hostname())
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return nil, ErrSSRFBlocked
		}
		return u, nil
	}
	if u.Scheme != "https" {
		return nil, ErrLocalForbidden
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, ErrSSRFBlocked
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if IsBlockedIP(ip) {
			return nil, ErrSSRFBlocked
		}
	}
	return u, nil
}

func (p *OutboundProxy) pinnedTransport(target *url.URL, allowLoopback bool, headerTimeout time.Duration) *http.Transport {
	expectedHost := strings.ToLower(target.Hostname())
	expectedPort := target.Port()
	if expectedPort == "" {
		if target.Scheme == "https" {
			expectedPort = "443"
		} else {
			expectedPort = "80"
		}
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 0}
	dialContext := func(dctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrSSRFBlocked
		}
		if !strings.EqualFold(host, expectedHost) || port != expectedPort {
			return nil, ErrSSRFBlocked
		}
		addrs, err := p.resolveHost(dctx, host)
		if err != nil || len(addrs) == 0 {
			return nil, ErrSSRFBlocked
		}
		validAddrs := make([]netip.Addr, 0, len(addrs))
		for _, a := range addrs {
			a = a.Unmap()
			if allowLoopback {
				if !a.IsLoopback() {
					return nil, ErrSSRFBlocked
				}
			} else {
				if IsBlockedIP(a) {
					return nil, ErrSSRFBlocked
				}
			}
			validAddrs = append(validAddrs, a)
		}
		var lastErr error
		for _, a := range validAddrs {
			conn, err := dialer.DialContext(dctx, network, net.JoinHostPort(a.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = ErrSSRFBlocked
		}
		return nil, lastErr
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: target.Hostname(),
	}
	if p.TLSConfig != nil {
		tlsCfg = p.TLSConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = target.Hostname()
		}
	}

	return &http.Transport{
		DialContext:           dialContext,
		TLSClientConfig:       tlsCfg,
		DisableKeepAlives:     true,
		MaxIdleConns:          0,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: headerTimeout,
		Proxy:                 nil,
	}
}

// Download streams an HTTP GET response into dst while enforcing SSRF IP pinning,
// redirect re-validation, size caps, timeouts and concurrency caps.
func (p *OutboundProxy) Download(ctx context.Context, req DownloadRequest, dst io.Writer) (DownloadResult, error) {
	if dst == nil {
		return DownloadResult{}, ErrInvalidOutboundPath
	}
	_, _, _, concLimit := p.limits()
	release, err := p.acquire(ctx, concLimit)
	if err != nil {
		return DownloadResult{}, err
	}
	defer release()

	maxBytes := req.MaxBytes
	if maxBytes <= 0 || maxBytes > DefaultMaxDownloadBytes {
		maxBytes = DefaultMaxDownloadBytes
	}
	timeout := req.Timeout
	if timeout <= 0 {
		timeout = DefaultDownloadTimeout
	}
	if timeout > MaxDownloadTimeout {
		timeout = MaxDownloadTimeout
	}
	maxRedirects := req.MaxRedirects
	if !req.AllowRedirects {
		maxRedirects = 0
	} else if maxRedirects <= 0 || maxRedirects > MaxDownloadRedirects {
		maxRedirects = MaxDownloadRedirects
	}

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	allowLoopback := req.AllowLocal && p.Environment == "demo"
	curURL, err := ValidateDownloadURL(req.URL, req.AllowLocal, p.Environment)
	if err != nil {
		return DownloadResult{}, err
	}

	start := time.Now()
	for hop := 0; hop <= maxRedirects; hop++ {
		tr := p.pinnedTransport(curURL, allowLoopback, min(timeout, 30*time.Second))
		client := &http.Client{
			Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		httpReq, err := http.NewRequestWithContext(callCtx, http.MethodGet, curURL.String(), nil)
		if err != nil {
			tr.CloseIdleConnections()
			return DownloadResult{}, ErrInvalidOutboundPath
		}
		for k, v := range req.Headers {
			lk := strings.ToLower(strings.TrimSpace(k))
			if lk == "" || lk == "host" || lk == "authorization" || lk == "cookie" || lk == "x-api-key" {
				continue
			}
			if strings.ContainsAny(k+v, "\r\n\x00") {
				tr.CloseIdleConnections()
				return DownloadResult{}, ErrInvalidOutboundPath
			}
			httpReq.Header.Set(k, v)
		}

		resp, err := client.Do(httpReq)
		if err != nil {
			tr.CloseIdleConnections()
			return DownloadResult{Duration: time.Since(start)}, sanitizeOutboundErr(err)
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			loc := resp.Header.Get("Location")
			resp.Body.Close()
			tr.CloseIdleConnections()
			if !req.AllowRedirects || hop == maxRedirects || loc == "" {
				return DownloadResult{StatusCode: resp.StatusCode, Duration: time.Since(start)}, ErrRedirectBlocked
			}
			nextRef, parseErr := url.Parse(loc)
			if parseErr != nil {
				return DownloadResult{StatusCode: resp.StatusCode, Duration: time.Since(start)}, ErrRedirectBlocked
			}
			resolved := curURL.ResolveReference(nextRef)
			validated, valErr := ValidateDownloadURL(resolved.String(), req.AllowLocal, p.Environment)
			if valErr != nil {
				return DownloadResult{StatusCode: resp.StatusCode, Duration: time.Since(start)}, valErr
			}
			curURL = validated
			continue
		}

		safeHeaders := http.Header{}
		for _, h := range []string{"Content-Type", "Content-Length", "Retry-After", "X-Request-Id", "ETag", "X-RateLimit-Remaining", "X-RateLimit-Reset"} {
			if vals := resp.Header.Values(h); len(vals) > 0 {
				safeHeaders[h] = append([]string(nil), vals...)
			}
		}

		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			tr.CloseIdleConnections()
			return DownloadResult{
				StatusCode: resp.StatusCode,
				Headers:    safeHeaders,
				Duration:   time.Since(start),
			}, nil
		}

		n, copyErr := io.Copy(dst, io.LimitReader(resp.Body, maxBytes+1))
		resp.Body.Close()
		tr.CloseIdleConnections()
		if copyErr != nil {
			return DownloadResult{StatusCode: resp.StatusCode, Headers: safeHeaders, Written: n, Duration: time.Since(start)}, sanitizeOutboundErr(copyErr)
		}
		if n > maxBytes {
			return DownloadResult{StatusCode: resp.StatusCode, Headers: safeHeaders, Written: n, Duration: time.Since(start)}, ErrResponseTooLarge
		}
		return DownloadResult{
			StatusCode: resp.StatusCode,
			Headers:    safeHeaders,
			Written:    n,
			Duration:   time.Since(start),
		}, nil
	}
	return DownloadResult{Duration: time.Since(start)}, ErrRedirectBlocked
}

// sanitizeOutboundErr ensures raw URLs, credentials, or internal IPs never leak
// into error strings or audit logs.
func sanitizeOutboundErr(err error) error {
	var netErr net.Error
	switch {
	case errors.Is(err, ErrRedirectBlocked):
		return ErrRedirectBlocked
	case errors.Is(err, ErrSSRFBlocked):
		return ErrSSRFBlocked
	case errors.Is(err, ErrLocalForbidden):
		return ErrLocalForbidden
	case errors.Is(err, ErrEndpointUnauthorized):
		return ErrEndpointUnauthorized
	case errors.Is(err, ErrEndpointDisabled):
		return ErrEndpointDisabled
	case errors.Is(err, ErrResponseTooLarge):
		return ErrResponseTooLarge
	case errors.Is(err, ErrRequestTooLarge):
		return ErrRequestTooLarge
	case errors.Is(err, ErrOutboundConcurrency):
		return ErrOutboundConcurrency
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return fmt.Errorf("outbound request timed out: %w", context.DeadlineExceeded)
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("outbound request canceled: %w", context.Canceled)
	default:
		return errors.New("outbound transport error")
	}
}
