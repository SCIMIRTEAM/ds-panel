package httpapi

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// Access never derives the external origin from a request header.
type Access struct {
	origin string
	host   string
	proxy  netip.Prefix
}

func ParseAccess(origin, proxy string) (Access, error) {
	invalid := errors.New("use an HTTP loopback origin or an HTTPS origin with a trusted proxy IP or CIDR")
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host {
		return Access{}, invalid
	}
	a := Access{origin: origin, host: u.Host}
	if proxy == "" {
		ip, _ := netip.ParseAddr(u.Hostname())
		if u.Scheme != "http" || (!ip.IsLoopback() && u.Hostname() != "localhost") {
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

func (a Access) allowed(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !strings.EqualFold(r.Host, a.host) {
		return false
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if r.Method != http.MethodGet || len(r.Header.Values("Origin")) > 0 {
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != a.origin {
			return false
		}
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if a.proxy.IsValid() {
		return a.proxy.Contains(peer.Unmap()) && len(r.Header.Values("X-Forwarded-Proto")) == 1 &&
			r.Header.Get("X-Forwarded-Proto") == "https"
	}
	return peer.IsLoopback() && len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 && len(r.Header.Values("X-Forwarded-Proto")) == 0
}

// allowedMachine validates canonical host and loopback/trusted-proxy origin for
// machine-to-machine payment callbacks without requiring browser Origin headers.
func (a Access) allowedMachine(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !strings.EqualFold(r.Host, a.host) {
		return false
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	if a.proxy.IsValid() {
		return a.proxy.Contains(peer.Unmap()) && len(r.Header.Values("X-Forwarded-Proto")) == 1 &&
			r.Header.Get("X-Forwarded-Proto") == "https"
	}
	return peer.IsLoopback() && len(r.Header.Values("Forwarded")) == 0 &&
		len(r.Header.Values("X-Forwarded-For")) == 0 && len(r.Header.Values("X-Forwarded-Proto")) == 0
}
