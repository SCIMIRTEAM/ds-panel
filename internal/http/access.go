package httpapi

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"ds-panel/internal/domains"
)

// Access never derives the external origin from a request header.
type Access struct {
	origin  string
	host    string
	proxy   netip.Prefix
	autoTLS bool
}

func ParseAccess(origin, proxy string) (Access, error) {
	return ParseAccessWithMode(origin, proxy, false)
}

// ParseAccessWithMode parses access rules. When autoTLS is true, an https://
// canonical origin is also allowed without a trusted proxy because DS-Panel
// terminates TLS directly.
func ParseAccessWithMode(origin, proxy string, autoTLS bool) (Access, error) {
	invalid := errors.New("use an HTTP loopback origin or an HTTPS origin with a trusted proxy IP or CIDR")
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host {
		return Access{}, invalid
	}
	a := Access{origin: origin, host: u.Host, autoTLS: autoTLS}
	if proxy == "" {
		ip, _ := netip.ParseAddr(u.Hostname())
		isLoopback := ip.IsLoopback() || u.Hostname() == "localhost"
		if autoTLS && u.Scheme == "https" {
			return a, nil
		}
		if u.Scheme != "http" || !isLoopback {
			return Access{}, invalid
		}
	} else {
		if u.Scheme != "https" {
			return Access{}, invalid
		}
		if addr, err := netip.ParseAddr(proxy); err == nil {
			a.proxy = netip.PrefixFrom(addr, addr.BitLen())
		} else {
			a.proxy, err = netip.ParsePrefix(proxy)
			if err != nil || a.proxy.Bits() == 0 {
				return Access{}, invalid
			}
		}
	}
	return a, nil
}

func (a Access) isTrustedProxyHTTPS(r *http.Request) bool {
	if !a.proxy.IsValid() {
		return false
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return a.proxy.Contains(peer.Unmap()) && len(r.Header.Values("X-Forwarded-Proto")) == 1 &&
		r.Header.Get("X-Forwarded-Proto") == "https"
}

func (a Access) isHTTPSRequest(r *http.Request) bool {
	return r.TLS != nil || a.isTrustedProxyHTTPS(r)
}

func (a Access) isSecureCookieRequest(r *http.Request) bool {
	if a.isHTTPSRequest(r) || strings.HasPrefix(a.origin, "https://") {
		return true
	}
	host, _, ok := parseHostHeader(r.Host)
	if !ok {
		return false
	}
	if host == "localhost" {
		return true
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.IsLoopback() {
		return true
	}
	return false
}

// Auto TLS starts with no certificate. A Secure cookie would be discarded
// when the wizard is opened via the server IP over HTTP.
func (a Access) secureInstallCookie(r *http.Request) bool {
	if a.autoTLS && !a.proxy.IsValid() && r.TLS == nil {
		host, _, ok := parseHostHeader(r.Host)
		if ip, err := netip.ParseAddr(host); ok && err == nil && ip.IsGlobalUnicast() {
			return false
		}
	}
	return a.isSecureCookieRequest(r)
}

func (a Access) allowed(r *http.Request) bool {
	return a.allowedWithDomains(r, nil)
}

func (a Access) allowedWithDomains(r *http.Request, domainMgr *domains.Manager) bool {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	peer, err := netip.ParseAddr(remoteHost)
	if err != nil {
		return false
	}
	if !allowedFetchSite(r) {
		isPublicSiteAsset := r.Method == http.MethodGet &&
			strings.HasPrefix(r.URL.Path, publicSiteAssetsPrefix) &&
			len(r.Header.Values("Origin")) == 0 &&
			(r.Header.Get("Sec-Fetch-Dest") == "" || r.Header.Get("Sec-Fetch-Dest") == "image")
		if !isPublicSiteAsset {
			// Only allow a top-level navigation from the IP wizard to the HTTPS login page.
			host, _, ok := parseHostHeader(r.Host)
			if !ok || r.Method != http.MethodGet || r.URL.Path != "/login" || r.TLS == nil ||
				r.Header.Get("Sec-Fetch-Mode") != "navigate" || r.Header.Get("Sec-Fetch-Dest") != "document" ||
				len(r.Header.Values("Origin")) != 0 || domainMgr == nil || host != domainMgr.Snapshot().PrimaryHost || host != r.TLS.ServerName {
				return false
			}
		}
	}

	autoTLS := a.autoTLS || (domainMgr != nil && domainMgr.TLSMode() == "auto")
	noForwarded := len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 &&
		len(r.Header.Values("X-Forwarded-Proto")) == 0

	// 1. Canonical origin host check (preserves exact existing behavior).
	if strings.EqualFold(r.Host, a.host) {
		if r.Method != http.MethodGet || len(r.Header.Values("Origin")) > 0 {
			if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != a.origin {
				return false
			}
		}
		if a.proxy.IsValid() {
			if a.proxy.Contains(peer.Unmap()) && len(r.Header.Values("X-Forwarded-Proto")) == 1 &&
				r.Header.Get("X-Forwarded-Proto") == "https" {
				return true
			}
		} else if autoTLS && r.TLS != nil && strings.HasPrefix(a.origin, "https://") {
			return true
		} else if peer.IsLoopback() && noForwarded {
			return true
		}
		return false
	}

	if domainMgr == nil {
		return false
	}

	reqHost, reqPort, ok := parseHostHeader(r.Host)
	if !ok {
		return false
	}
	isHTTPS := a.isHTTPSRequest(r)
	if !portAllowed(reqPort, isHTTPS, domainMgr) {
		return false
	}

	snap := domainMgr.Snapshot()

	// 2. Bound domain whitelist check.
	if dom, bound := snap.Domains[reqHost]; bound {
		peerAllowed := false
		if a.proxy.IsValid() {
			peerAllowed = a.isTrustedProxyHTTPS(r) || (autoTLS && noForwarded)
		} else if autoTLS {
			peerAllowed = true
		} else {
			peerAllowed = peer.IsLoopback() && noForwarded
		}
		if !peerAllowed {
			return false
		}
		if r.Method != http.MethodGet || len(r.Header.Values("Origin")) > 0 {
			if len(r.Header.Values("Origin")) != 1 {
				return false
			}
			if !originMatchesBound(r.Header.Get("Origin"), a.origin, dom.Host, reqPort, isHTTPS, autoTLS, snap.Settings.ForceHTTPS) {
				return false
			}
		}
		return true
	}

	return false
}

func allowedFetchSite(r *http.Request) bool {
	sites := r.Header.Values("Sec-Fetch-Site")
	return len(sites) == 0 || len(sites) == 1 && (sites[0] == "same-origin" || sites[0] == "none")
}

// Direct installation never changes the configured origin or trusts proxy headers.
// The caller must also restrict the route and check the live bootstrap state.
func (a Access) allowedDirectInstall(r *http.Request, mgr *domains.Manager) bool {
	if a.proxy.IsValid() || !allowedFetchSite(r) {
		return false
	}
	for name := range r.Header {
		if name == "Forwarded" || strings.HasPrefix(name, "X-Forwarded-") || name == "X-Real-Ip" {
			return false
		}
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	auto := a.autoTLS || mgr.TLSMode() == "auto"
	https := r.TLS != nil
	if !auto && (https || !strings.HasPrefix(a.origin, "http://")) {
		return false
	}
	host, port, ok := parseHostHeader(r.Host)
	if !ok {
		return false
	}
	ip, err := netip.ParseAddr(host)
	local := host == "localhost" || ip.IsLoopback()
	if local {
		if !auto || !peer.Addr().IsLoopback() {
			return false
		}
	} else if err != nil || !ip.IsGlobalUnicast() || ip.Zone() != "" {
		return false
	}
	// Reject non-canonical authorities (trailing dots, unbracketed IPv6, etc.).
	authority := strings.TrimSuffix(net.JoinHostPort(host, port), ":")
	if !strings.EqualFold(r.Host, authority) {
		return false
	}

	// In TLS-off mode the real listener is DS_LISTEN, not DS_HTTP_LISTEN.
	listen := a.host
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		listen = addr.String()
	} else if https {
		listen = mgr.HTTPSListen()
	} else if auto {
		listen = mgr.HTTPListen()
	}
	defaultPort := "80"
	if https {
		defaultPort = "443"
	}
	if !originPortMatches(port, listenPort(listen), defaultPort) {
		return false
	}
	origins := r.Header.Values("Origin")
	return len(origins) == 0 && r.Method == http.MethodGet ||
		len(origins) == 1 && originMatchesHost(origins[0], host, port, https)
}

// allowedMachine validates canonical host and loopback/trusted-proxy origin for
// machine-to-machine payment callbacks without requiring browser Origin headers.
func (a Access) allowedMachine(r *http.Request) bool {
	return a.allowedMachineWithDomains(r, nil)
}

func (a Access) allowedMachineWithDomains(r *http.Request, domainMgr *domains.Manager) bool {
	remoteHost, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	peer, err := netip.ParseAddr(remoteHost)
	if err != nil {
		return false
	}
	autoTLS := a.autoTLS || (domainMgr != nil && domainMgr.TLSMode() == "auto")
	noForwarded := len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 &&
		len(r.Header.Values("X-Forwarded-Proto")) == 0

	if strings.EqualFold(r.Host, a.host) {
		if a.proxy.IsValid() {
			return a.proxy.Contains(peer.Unmap()) && len(r.Header.Values("X-Forwarded-Proto")) == 1 &&
				r.Header.Get("X-Forwarded-Proto") == "https"
		}
		if autoTLS && r.TLS != nil && strings.HasPrefix(a.origin, "https://") {
			return true
		}
		return peer.IsLoopback() && noForwarded
	}

	if domainMgr == nil {
		return false
	}
	reqHost, reqPort, ok := parseHostHeader(r.Host)
	if !ok {
		return false
	}
	isHTTPS := a.isHTTPSRequest(r)
	if !portAllowed(reqPort, isHTTPS, domainMgr) {
		return false
	}
	if _, bound := domainMgr.Snapshot().Domains[reqHost]; !bound {
		return false
	}
	if a.proxy.IsValid() {
		return a.isTrustedProxyHTTPS(r) || (autoTLS && noForwarded)
	}
	if autoTLS {
		return true
	}
	return peer.IsLoopback() && noForwarded
}

func parseHostHeader(raw string) (host, port string, ok bool) {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n/\\") {
		return "", "", false
	}
	if strings.HasPrefix(raw, "[") {
		h, p, err := net.SplitHostPort(raw)
		if err != nil {
			if strings.HasSuffix(raw, "]") {
				inner := raw[1 : len(raw)-1]
				if _, ipErr := netip.ParseAddr(inner); ipErr == nil {
					return strings.ToLower(inner), "", true
				}
			}
			return "", "", false
		}
		if _, ipErr := netip.ParseAddr(h); ipErr != nil {
			return "", "", false
		}
		return strings.ToLower(h), p, true
	}
	if strings.Count(raw, ":") == 1 {
		h, p, err := net.SplitHostPort(raw)
		if err != nil || h == "" || p == "" {
			return "", "", false
		}
		return strings.ToLower(strings.TrimSuffix(h, ".")), p, true
	}
	if strings.Contains(raw, ":") {
		if _, ipErr := netip.ParseAddr(raw); ipErr == nil {
			return strings.ToLower(raw), "", true
		}
		return "", "", false
	}
	return strings.ToLower(strings.TrimSuffix(raw, ".")), "", true
}

func listenPort(addr string) string {
	if addr == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return ""
	}
	return port
}

func portAllowed(reqPort string, isHTTPS bool, domainMgr *domains.Manager) bool {
	if reqPort == "" {
		return true
	}
	if !isHTTPS && reqPort == "80" {
		return true
	}
	if isHTTPS && reqPort == "443" {
		return true
	}
	if domainMgr != nil {
		if !isHTTPS && reqPort == listenPort(domainMgr.HTTPListen()) {
			return true
		}
		if isHTTPS && reqPort == listenPort(domainMgr.HTTPSListen()) {
			return true
		}
	}
	return false
}

func originMatchesBound(reqOrigin, canonicalOrigin, boundHost, reqPort string, isHTTPS, autoTLS, forceHTTPS bool) bool {
	if reqOrigin == canonicalOrigin {
		return true
	}
	u, err := url.Parse(reqOrigin)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || reqOrigin != u.Scheme+"://"+u.Host {
		return false
	}
	originHost := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if originHost != boundHost {
		return false
	}
	switch u.Scheme {
	case "https":
		return originPortMatches(u.Port(), reqPort, "443")
	case "http":
		if isHTTPS || (autoTLS && forceHTTPS) {
			return false
		}
		return originPortMatches(u.Port(), reqPort, "80")
	default:
		return false
	}
}

func originMatchesHost(reqOrigin, reqHost, reqPort string, isHTTPS bool) bool {
	u, err := url.Parse(reqOrigin)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || reqOrigin != u.Scheme+"://"+u.Host {
		return false
	}
	if !strings.EqualFold(u.Hostname(), reqHost) {
		return false
	}
	if isHTTPS {
		return u.Scheme == "https" && originPortMatches(u.Port(), reqPort, "443")
	}
	return u.Scheme == "http" && originPortMatches(u.Port(), reqPort, "80")
}

func originPortMatches(originPort, reqPort, defaultPort string) bool {
	normOrigin := originPort
	if normOrigin == defaultPort {
		normOrigin = ""
	}
	normReq := reqPort
	if normReq == defaultPort {
		normReq = ""
	}
	return normOrigin == normReq
}
