package domains

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Resolver abstracts DNS A/AAAA resolution for deterministic tests.
type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// PublicIPProvider abstracts server public IP detection for deterministic tests.
type PublicIPProvider interface {
	PublicIPs(ctx context.Context) ([]string, error)
}

// DNSResult reports the outcome of verifying a domain's A/AAAA records.
type DNSResult struct {
	Status      string   `json:"status"` // "ok", "mismatch", "error"
	ResolvedIPs []string `json:"resolvedIps"`
	PublicIPs   []string `json:"publicIps"`
	Error       string   `json:"error"`
}

// ParsePublicIPs parses a comma-separated list of IPv4/IPv6 addresses.
func ParsePublicIPs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		addr, err := netip.ParseAddr(part)
		if err != nil {
			continue
		}
		norm := addr.Unmap().String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out
}

// DefaultPublicIPProvider detects the server's public IPs using configured IPs,
// short-timeout HTTP probes, or local non-loopback interface fallback, with caching.
type DefaultPublicIPProvider struct {
	Configured            []string
	HTTPClient            *http.Client
	Endpoints             []string
	CacheTTL              time.Duration
	DisableExternalLookup bool

	mu       sync.Mutex
	cached   []string
	cachedAt time.Time
	hasCache bool
}

var defaultPublicIPEndpoints = []string{
	"https://api64.ipify.org",
	"https://icanhazip.com",
}

func (p *DefaultPublicIPProvider) PublicIPs(ctx context.Context) ([]string, error) {
	if len(p.Configured) > 0 {
		out := make([]string, len(p.Configured))
		copy(out, p.Configured)
		return out, nil
	}

	ttl := p.CacheTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}

	p.mu.Lock()
	if p.hasCache && time.Since(p.cachedAt) < ttl {
		out := make([]string, len(p.cached))
		copy(out, p.cached)
		p.mu.Unlock()
		return out, nil
	}
	p.mu.Unlock()

	seen := make(map[string]struct{})
	var ips []string
	addIP := func(addr netip.Addr) {
		addr = addr.Unmap()
		if !addr.IsValid() || addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
			return
		}
		s := addr.String()
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			ips = append(ips, s)
		}
	}

	// 1. Check local non-loopback interface addresses first.
	localPublic := false
	var localFallback []netip.Addr
	if ifAddrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range ifAddrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
				continue
			}
			if addr.IsGlobalUnicast() && !addr.IsPrivate() {
				addIP(addr)
				localPublic = true
			} else {
				localFallback = append(localFallback, addr)
			}
		}
	}

	// 2. If no directly attached public IP, try external IP probe with short timeout.
	if !localPublic && !p.DisableExternalLookup {
		endpoints := p.Endpoints
		if len(endpoints) == 0 {
			endpoints = defaultPublicIPEndpoints
		}
		client := p.HTTPClient
		if client == nil {
			client = &http.Client{
				Timeout: 2 * time.Second,
				Transport: &http.Transport{
					DialContext: (&net.Dialer{Timeout: 1200 * time.Millisecond}).DialContext,
				},
			}
		}
		for _, ep := range endpoints {
			qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			req, err := http.NewRequestWithContext(qctx, http.MethodGet, ep, nil)
			if err != nil {
				cancel()
				continue
			}
			req.Header.Set("User-Agent", "ds-panel")
			resp, err := client.Do(req)
			if err != nil {
				cancel()
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 128))
			resp.Body.Close()
			cancel()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				continue
			}
			if addr, err := netip.ParseAddr(strings.TrimSpace(string(body))); err == nil {
				addIP(addr)
				break
			}
		}
	}

	// 3. Fallback to non-loopback local interface IPs if nothing public was detected.
	if len(ips) == 0 {
		for _, addr := range localFallback {
			addIP(addr)
		}
	}

	sort.Strings(ips)
	if ips == nil {
		ips = []string{}
	}

	p.mu.Lock()
	p.cached = make([]string, len(ips))
	copy(p.cached, ips)
	p.cachedAt = time.Now()
	p.hasCache = true
	p.mu.Unlock()

	return ips, nil
}

// CheckDNS resolves A/AAAA records for host and compares them to detected public IPs.
func CheckDNS(ctx context.Context, host string, resolver Resolver, pub PublicIPProvider) DNSResult {
	asciiHost, _, err := NormalizeHost(host)
	if err != nil {
		return DNSResult{
			Status:      "error",
			ResolvedIPs: []string{},
			PublicIPs:   []string{},
			Error:       "invalid domain name",
		}
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}

	var publicIPs []string
	if pub != nil {
		if ips, err := pub.PublicIPs(ctx); err == nil {
			publicIPs = normalizeIPStrings(ips)
		}
	}
	if publicIPs == nil {
		publicIPs = []string{}
	}

	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := resolver.LookupIPAddr(lctx, asciiHost)
	if err != nil {
		return DNSResult{
			Status:      "error",
			ResolvedIPs: []string{},
			PublicIPs:   publicIPs,
			Error:       truncateError(err.Error(), 240),
		}
	}

	seen := make(map[string]struct{}, len(addrs))
	resolved := make([]string, 0, len(addrs))
	for _, a := range addrs {
		addr, ok := netip.AddrFromSlice(a.IP)
		if !ok {
			continue
		}
		norm := addr.Unmap().String()
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			resolved = append(resolved, norm)
		}
	}
	sort.Strings(resolved)

	if len(resolved) == 0 {
		return DNSResult{
			Status:      "error",
			ResolvedIPs: []string{},
			PublicIPs:   publicIPs,
			Error:       "no A/AAAA DNS records found",
		}
	}
	if len(publicIPs) == 0 {
		return DNSResult{
			Status:      "mismatch",
			ResolvedIPs: resolved,
			PublicIPs:   []string{},
			Error:       "server public IP could not be determined",
		}
	}

	for _, ip := range resolved {
		if slices.Contains(publicIPs, ip) {
			return DNSResult{
				Status:      "ok",
				ResolvedIPs: resolved,
				PublicIPs:   publicIPs,
				Error:       "",
			}
		}
	}

	return DNSResult{
		Status:      "mismatch",
		ResolvedIPs: resolved,
		PublicIPs:   publicIPs,
		Error:       fmt.Sprintf("resolved IPs (%s) do not match server public IPs (%s)", strings.Join(resolved, ", "), strings.Join(publicIPs, ", ")),
	}
}

func normalizeIPStrings(raw []string) []string {
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		addr, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil {
			continue
		}
		norm := addr.Unmap().String()
		if _, ok := seen[norm]; !ok {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	sort.Strings(out)
	return out
}

func truncateError(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
