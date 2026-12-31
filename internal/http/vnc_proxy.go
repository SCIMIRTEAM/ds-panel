package httpapi

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type consoleSession struct {
	ActorID   string
	ServiceID string
	URL       string
	Headers   map[string]string
	ExpiresAt time.Time
}

var consoleSessions = struct {
	sync.Mutex
	items map[string]consoleSession
}{items: map[string]consoleSession{}}

func issueConsoleTicket(actorID, serviceID, rawURL string, headers map[string]string) string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	token := hex.EncodeToString(buf)
	now := time.Now()
	consoleSessions.Lock()
	for k, item := range consoleSessions.items {
		if now.After(item.ExpiresAt) {
			delete(consoleSessions.items, k)
		}
	}
	consoleSessions.items[token] = consoleSession{
		ActorID: actorID, ServiceID: serviceID, URL: rawURL, Headers: headers, ExpiresAt: now.Add(2 * time.Minute),
	}
	consoleSessions.Unlock()
	time.AfterFunc(2*time.Minute+time.Second, func() {
		consoleSessions.Lock()
		if item, ok := consoleSessions.items[token]; ok && !time.Now().Before(item.ExpiresAt) {
			delete(consoleSessions.items, token)
		}
		consoleSessions.Unlock()
	})
	return token
}

func takeConsoleTicket(token, serviceID string) (consoleSession, bool) {
	consoleSessions.Lock()
	defer consoleSessions.Unlock()
	item, ok := consoleSessions.items[token]
	if !ok || item.ServiceID != serviceID || time.Now().After(item.ExpiresAt) {
		if ok {
			delete(consoleSessions.items, token)
		}
		return consoleSession{}, false
	}
	delete(consoleSessions.items, token)
	return item, true
}

func consoleOriginAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func proxyVNCWebsocket(w http.ResponseWriter, r *http.Request, serviceID string) {
	if !consoleOriginAllowed(r) {
		reject(w, 403, "forbidden")
		return
	}
	ticket := r.URL.Query().Get("ticket")
	sess, ok := takeConsoleTicket(ticket, serviceID)
	if !ok {
		reject(w, 403, "forbidden")
		return
	}
	u, err := url.Parse(sess.URL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.User != nil {
		reject(w, 502, "vnc_unavailable")
		return
	}
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	key := base64.StdEncoding.EncodeToString(keyBytes)

	upConn, upReader, err := dialUpstreamWebsocket(r, u, key, sess.Headers)
	if err != nil {
		reject(w, 502, "vnc_unavailable")
		return
	}
	defer upConn.Close()

	hj, ok := w.(http.Hijacker)
	if !ok {
		upConn.Close()
		reject(w, 500, "unavailable")
		return
	}
	clientConn, rw, err := hj.Hijack()
	if err != nil {
		return
	}
	defer clientConn.Close()

	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	accept := base64.StdEncoding.EncodeToString(sum[:])
	var b strings.Builder
	b.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ")
	b.WriteString(accept)
	b.WriteString("\r\n")
	if proto := r.Header.Get("Sec-WebSocket-Protocol"); proto != "" {
		b.WriteString("Sec-WebSocket-Protocol: ")
		b.WriteString(strings.Split(proto, ",")[0])
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	if _, err := rw.WriteString(b.String()); err != nil {
		_ = rw.Flush()
		return
	}
	if err := rw.Flush(); err != nil {
		return
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upConn, rw.Reader)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, upReader)
		done <- struct{}{}
	}()
	<-done
	_ = upConn.Close()
	_ = clientConn.Close()
	<-done
}

func dialUpstreamWebsocket(r *http.Request, u *url.URL, key string, extra map[string]string) (net.Conn, *bufio.Reader, error) {
	addr := u.Host
	if !strings.Contains(addr, ":") {
		if u.Scheme == "wss" {
			addr += ":443"
		} else {
			addr += ":80"
		}
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if u.Scheme == "wss" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.DialContext(r.Context(), "tcp", addr)
	}
	if err != nil {
		return nil, nil, err
	}
	httpURL := *u
	if u.Scheme == "wss" {
		httpURL.Scheme = "https"
	} else {
		httpURL.Scheme = "http"
	}
	hdr := http.Header{}
	for k, v := range extra {
		lk := strings.ToLower(k)
		if lk == "host" || strings.HasPrefix(lk, "sec-websocket") || lk == "connection" || lk == "upgrade" {
			continue
		}
		hdr.Set(k, v)
	}
	hdr.Set("Upgrade", "websocket")
	hdr.Set("Connection", "Upgrade")
	hdr.Set("Sec-WebSocket-Key", key)
	hdr.Set("Sec-WebSocket-Version", "13")
	proto := r.Header.Get("Sec-WebSocket-Protocol")
	if proto == "" {
		proto = "binary"
	}
	hdr.Set("Sec-WebSocket-Protocol", proto)
	req := &http.Request{Method: http.MethodGet, URL: &httpURL, Host: u.Host, Header: hdr}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		conn.Close()
		return nil, nil, fmt.Errorf("upstream websocket refused")
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, br, nil
}
