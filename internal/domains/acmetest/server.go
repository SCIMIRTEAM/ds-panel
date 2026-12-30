// Package acmetest provides a local in-process RFC 8555 mock ACME CA server
// for deterministic HTTP-01 and TLS-ALPN-01 issuance and renewal tests.
package acmetest

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/acme"
)

var oidACMEIdentifier = asn1.ObjectIdentifier{1, 3, 6, 1, 5, 5, 7, 1, 31}

// Server is a local RFC 8555 mock ACME directory and CA.
type Server struct {
	HTTPServer *httptest.Server
	CACert     *x509.Certificate
	CAKey      *ecdsa.PrivateKey

	ChallengeTypes    []string
	CertLifetime      time.Duration
	ValidateHTTP01    func(host, token, expectedKeyAuth string) error
	ValidateTLSALPN01 func(host string, expectedDigest [32]byte) error
	FailFinalize      bool

	HTTP01Count    atomic.Int32
	TLSALPN01Count atomic.Int32
	IssuedCount    atomic.Int32

	mu       sync.Mutex
	seq      int64
	accounts map[string]*mockAccount
	orders   map[string]*mockOrder
	authzs   map[string]*mockAuthz
	chals    map[string]*mockChal
	certs    map[string][]byte
}

type mockAccount struct {
	ID         string
	Thumbprint string
	Contact    []string
}

type mockOrder struct {
	ID          string
	AccountID   string
	Status      string
	Identifiers []acme.AuthzID
	AuthzIDs    []string
	CertID      string
}

type mockAuthz struct {
	ID         string
	OrderID    string
	AccountID  string
	Identifier acme.AuthzID
	Status     string
	ChalIDs    []string
}

type mockChal struct {
	ID      string
	AuthzID string
	Type    string
	Token   string
	Status  string
}

// NewServer starts a local mock ACME server with a fresh test CA keypair.
func NewServer() (*Server, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "DS-Panel Test ACME CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}

	s := &Server{
		CACert:         caCert,
		CAKey:          caKey,
		ChallengeTypes: []string{"http-01", "tls-alpn-01"},
		CertLifetime:   90 * 24 * time.Hour,
		accounts:       make(map[string]*mockAccount),
		orders:         make(map[string]*mockOrder),
		authzs:         make(map[string]*mockAuthz),
		chals:          make(map[string]*mockChal),
		certs:          make(map[string][]byte),
	}
	s.HTTPServer = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	return s, nil
}

func (s *Server) Close() {
	if s.HTTPServer != nil {
		s.HTTPServer.Close()
	}
}

func (s *Server) DirectoryURL() string {
	return s.HTTPServer.URL + "/directory"
}

func (s *Server) Client() *http.Client {
	return s.HTTPServer.Client()
}

// VerifyALPNChallengeCert checks that cert is a valid RFC 8737 TLS-ALPN-01
// challenge certificate for host and expectedDigest.
func VerifyALPNChallengeCert(cert *tls.Certificate, host string, expectedDigest [32]byte) error {
	if cert == nil || len(cert.Certificate) == 0 {
		return errors.New("missing challenge certificate")
	}
	parsed, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		return err
	}
	if err := parsed.VerifyHostname(host); err != nil {
		return fmt.Errorf("challenge cert hostname mismatch: %w", err)
	}
	for _, ext := range parsed.Extensions {
		if ext.Id.Equal(oidACMEIdentifier) {
			if !ext.Critical {
				return errors.New("acmeIdentifier extension must be critical")
			}
			var got []byte
			rest, err := asn1.Unmarshal(ext.Value, &got)
			if err != nil || len(rest) != 0 {
				return errors.New("invalid acmeIdentifier ASN.1 value")
			}
			if !bytes.Equal(got, expectedDigest[:]) {
				return errors.New("acmeIdentifier digest mismatch")
			}
			return nil
		}
	}
	return errors.New("missing acmeIdentifier extension")
}

func (s *Server) nextID(prefix string) string {
	s.mu.Lock()
	s.seq++
	id := fmt.Sprintf("%s-%d", prefix, s.seq)
	s.mu.Unlock()
	return id
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Replay-Nonce", s.nextID("nonce"))

	path := r.URL.Path
	switch {
	case path == "/directory":
		s.writeJSON(w, http.StatusOK, map[string]any{
			"newNonce":   s.HTTPServer.URL + "/new-nonce",
			"newAccount": s.HTTPServer.URL + "/new-account",
			"newOrder":   s.HTTPServer.URL + "/new-order",
			"revokeCert": s.HTTPServer.URL + "/revoke-cert",
			"keyChange":  s.HTTPServer.URL + "/key-change",
		})
	case path == "/new-nonce":
		w.WriteHeader(http.StatusOK)
	case path == "/new-account":
		s.handleNewAccount(w, r)
	case strings.HasPrefix(path, "/acct/"):
		s.handleAccount(w, r, strings.TrimPrefix(path, "/acct/"))
	case path == "/new-order":
		s.handleNewOrder(w, r)
	case strings.HasPrefix(path, "/order/") && strings.HasSuffix(path, "/finalize"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/order/"), "/finalize")
		s.handleFinalize(w, r, id)
	case strings.HasPrefix(path, "/order/"):
		s.handleGetOrder(w, r, strings.TrimPrefix(path, "/order/"))
	case strings.HasPrefix(path, "/authz/"):
		s.handleGetAuthz(w, r, strings.TrimPrefix(path, "/authz/"))
	case strings.HasPrefix(path, "/chal/"):
		s.handleAcceptChal(w, r, strings.TrimPrefix(path, "/chal/"))
	case strings.HasPrefix(path, "/cert/"):
		s.handleGetCert(w, r, strings.TrimPrefix(path, "/cert/"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

type jwsEnvelope struct {
	Protected string `json:"protected"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type jwsProtected struct {
	Alg string          `json:"alg"`
	KID string          `json:"kid"`
	JWK json.RawMessage `json:"jwk"`
	URL string          `json:"url"`
}

func decodeJWS(r *http.Request) (jwsProtected, []byte, error) {
	var env jwsEnvelope
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		return jwsProtected{}, nil, err
	}
	protBytes, err := base64.RawURLEncoding.DecodeString(env.Protected)
	if err != nil {
		return jwsProtected{}, nil, err
	}
	var prot jwsProtected
	if err := json.Unmarshal(protBytes, &prot); err != nil {
		return jwsProtected{}, nil, err
	}
	var payload []byte
	if env.Payload != "" {
		payload, err = base64.RawURLEncoding.DecodeString(env.Payload)
		if err != nil {
			return jwsProtected{}, nil, err
		}
	}
	return prot, payload, nil
}

func jwkThumbprint(raw json.RawMessage) (string, error) {
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return "", err
	}
	kty, _ := fields["kty"].(string)
	var canonical string
	switch kty {
	case "EC":
		canonical = fmt.Sprintf(`{"crv":%q,"kty":"EC","x":%q,"y":%q}`, fields["crv"], fields["x"], fields["y"])
	case "RSA":
		canonical = fmt.Sprintf(`{"e":%q,"kty":"RSA","n":%q}`, fields["e"], fields["n"])
	default:
		return "", fmt.Errorf("unsupported JWK kty %q", kty)
	}
	sum := sha256.Sum256([]byte(canonical))
	return base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

func (s *Server) accountIDFromKID(kid string) string {
	idx := strings.LastIndex(kid, "/acct/")
	if idx < 0 {
		return ""
	}
	return kid[idx+len("/acct/"):]
}

func (s *Server) handleNewAccount(w http.ResponseWriter, r *http.Request) {
	prot, payload, err := decodeJWS(r)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	thumb, err := jwkThumbprint(prot.JWK)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	var req struct {
		Contact []string `json:"contact"`
	}
	_ = json.Unmarshal(payload, &req)

	s.mu.Lock()
	for _, existing := range s.accounts {
		if existing.Thumbprint == thumb {
			id := existing.ID
			s.mu.Unlock()
			w.Header().Set("Location", s.HTTPServer.URL+"/acct/"+id)
			s.writeJSON(w, http.StatusOK, map[string]any{
				"status":  "valid",
				"contact": existing.Contact,
			})
			return
		}
	}
	s.seq++
	id := fmt.Sprintf("a-%d", s.seq)
	acct := &mockAccount{ID: id, Thumbprint: thumb, Contact: req.Contact}
	s.accounts[id] = acct
	s.mu.Unlock()

	w.Header().Set("Location", s.HTTPServer.URL+"/acct/"+id)
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"status":  "valid",
		"contact": acct.Contact,
	})
}

func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request, id string) {
	_, payload, err := decodeJWS(r)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	s.mu.Lock()
	acct := s.accounts[id]
	if acct == nil {
		s.mu.Unlock()
		s.writeProblem(w, http.StatusNotFound, "accountDoesNotExist", "account not found")
		return
	}
	if len(payload) > 0 {
		var req struct {
			Contact []string `json:"contact"`
		}
		if json.Unmarshal(payload, &req) == nil && len(req.Contact) > 0 {
			acct.Contact = req.Contact
		}
	}
	contact := acct.Contact
	s.mu.Unlock()

	w.Header().Set("Location", s.HTTPServer.URL+"/acct/"+id)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"status":  "valid",
		"contact": contact,
	})
}

func (s *Server) handleNewOrder(w http.ResponseWriter, r *http.Request) {
	prot, payload, err := decodeJWS(r)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	acctID := s.accountIDFromKID(prot.KID)
	var req struct {
		Identifiers []acme.AuthzID `json:"identifiers"`
	}
	if err := json.Unmarshal(payload, &req); err != nil || len(req.Identifiers) == 0 {
		s.writeProblem(w, http.StatusBadRequest, "malformed", "missing identifiers")
		return
	}

	s.mu.Lock()
	if s.accounts[acctID] == nil {
		s.mu.Unlock()
		s.writeProblem(w, http.StatusUnauthorized, "accountDoesNotExist", "unknown account")
		return
	}
	s.seq++
	orderID := fmt.Sprintf("ord-%d", s.seq)
	order := &mockOrder{
		ID:          orderID,
		AccountID:   acctID,
		Status:      "pending",
		Identifiers: req.Identifiers,
	}
	for _, ident := range req.Identifiers {
		s.seq++
		authzID := fmt.Sprintf("authz-%d", s.seq)
		authz := &mockAuthz{
			ID:         authzID,
			OrderID:    orderID,
			AccountID:  acctID,
			Identifier: ident,
			Status:     "pending",
		}
		types := s.ChallengeTypes
		if len(types) == 0 {
			types = []string{"http-01", "tls-alpn-01"}
		}
		for _, typ := range types {
			s.seq++
			chalID := fmt.Sprintf("chal-%d", s.seq)
			var tokBytes [24]byte
			_, _ = rand.Read(tokBytes[:])
			chal := &mockChal{
				ID:      chalID,
				AuthzID: authzID,
				Type:    typ,
				Token:   base64.RawURLEncoding.EncodeToString(tokBytes[:]),
				Status:  "pending",
			}
			s.chals[chalID] = chal
			authz.ChalIDs = append(authz.ChalIDs, chalID)
		}
		s.authzs[authzID] = authz
		order.AuthzIDs = append(order.AuthzIDs, authzID)
	}
	s.orders[orderID] = order
	resp := s.orderPayloadLocked(order)
	s.mu.Unlock()

	w.Header().Set("Location", s.HTTPServer.URL+"/order/"+orderID)
	s.writeJSON(w, http.StatusCreated, resp)
}

func (s *Server) orderPayloadLocked(o *mockOrder) map[string]any {
	authzURLs := make([]string, len(o.AuthzIDs))
	for i, id := range o.AuthzIDs {
		authzURLs[i] = s.HTTPServer.URL + "/authz/" + id
	}
	out := map[string]any{
		"status":         o.Status,
		"identifiers":    o.Identifiers,
		"authorizations": authzURLs,
		"finalize":       s.HTTPServer.URL + "/order/" + o.ID + "/finalize",
	}
	if o.CertID != "" {
		out["certificate"] = s.HTTPServer.URL + "/cert/" + o.CertID
	}
	return out
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request, id string) {
	if _, _, err := decodeJWS(r); err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	s.mu.Lock()
	o := s.orders[id]
	if o == nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	resp := s.orderPayloadLocked(o)
	s.mu.Unlock()
	w.Header().Set("Location", s.HTTPServer.URL+"/order/"+id)
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetAuthz(w http.ResponseWriter, r *http.Request, id string) {
	if _, _, err := decodeJWS(r); err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	s.mu.Lock()
	a := s.authzs[id]
	if a == nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	chals := make([]map[string]any, 0, len(a.ChalIDs))
	for _, cid := range a.ChalIDs {
		c := s.chals[cid]
		chals = append(chals, map[string]any{
			"type":   c.Type,
			"url":    s.HTTPServer.URL + "/chal/" + c.ID,
			"token":  c.Token,
			"status": c.Status,
		})
	}
	resp := map[string]any{
		"status":     a.Status,
		"identifier": a.Identifier,
		"challenges": chals,
	}
	s.mu.Unlock()
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleAcceptChal(w http.ResponseWriter, r *http.Request, id string) {
	if _, _, err := decodeJWS(r); err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	s.mu.Lock()
	c := s.chals[id]
	if c == nil {
		s.mu.Unlock()
		w.WriteHeader(http.StatusNotFound)
		return
	}
	a := s.authzs[c.AuthzID]
	acct := s.accounts[a.AccountID]
	o := s.orders[a.OrderID]
	host := a.Identifier.Value
	keyAuth := c.Token + "." + acct.Thumbprint
	chalType := c.Type
	chalToken := c.Token
	s.mu.Unlock()

	var valErr error
	switch chalType {
	case "http-01":
		if s.ValidateHTTP01 == nil {
			valErr = errors.New("no HTTP-01 validator configured")
		} else {
			valErr = s.ValidateHTTP01(host, chalToken, keyAuth)
			if valErr == nil {
				s.HTTP01Count.Add(1)
			}
		}
	case "tls-alpn-01":
		if s.ValidateTLSALPN01 == nil {
			valErr = errors.New("no TLS-ALPN-01 validator configured")
		} else {
			digest := sha256.Sum256([]byte(keyAuth))
			valErr = s.ValidateTLSALPN01(host, digest)
			if valErr == nil {
				s.TLSALPN01Count.Add(1)
			}
		}
	default:
		valErr = fmt.Errorf("unsupported challenge %s", chalType)
	}

	s.mu.Lock()
	if valErr != nil {
		c.Status = "invalid"
		a.Status = "invalid"
		o.Status = "invalid"
	} else {
		c.Status = "valid"
		a.Status = "valid"
		allValid := true
		for _, aid := range o.AuthzIDs {
			if s.authzs[aid].Status != "valid" {
				allValid = false
				break
			}
		}
		if allValid {
			o.Status = "ready"
		}
	}
	resp := map[string]any{
		"type":   c.Type,
		"url":    s.HTTPServer.URL + "/chal/" + c.ID,
		"token":  c.Token,
		"status": c.Status,
	}
	s.mu.Unlock()

	w.Header().Set("Link", fmt.Sprintf("<%s/authz/%s>;rel=\"up\"", s.HTTPServer.URL, a.ID))
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleFinalize(w http.ResponseWriter, r *http.Request, id string) {
	_, payload, err := decodeJWS(r)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	if s.FailFinalize {
		s.writeProblem(w, http.StatusInternalServerError, "serverInternal", "simulated CA finalization error")
		return
	}
	var req struct {
		CSR string `json:"csr"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	csrDER, err := base64.RawURLEncoding.DecodeString(req.CSR)
	if err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil || csr.CheckSignature() != nil {
		s.writeProblem(w, http.StatusBadRequest, "badCSR", "invalid CSR")
		return
	}

	s.mu.Lock()
	o := s.orders[id]
	if o == nil || o.Status != "ready" {
		s.mu.Unlock()
		s.writeProblem(w, http.StatusForbidden, "orderNotReady", "order not ready")
		return
	}
	s.seq++
	serial := big.NewInt(100 + s.seq)
	lifetime := s.CertLifetime
	if lifetime <= 0 {
		lifetime = 90 * 24 * time.Hour
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      csr.Subject,
		DNSNames:     csr.DNSNames,
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(lifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, tmpl, s.CACert, csr.PublicKey, s.CAKey)
	if err != nil {
		s.mu.Unlock()
		s.writeProblem(w, http.StatusInternalServerError, "serverInternal", err.Error())
		return
	}
	var chain bytes.Buffer
	_ = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	_ = pem.Encode(&chain, &pem.Block{Type: "CERTIFICATE", Bytes: s.CACert.Raw})

	certID := fmt.Sprintf("cert-%d", s.seq)
	s.certs[certID] = chain.Bytes()
	o.CertID = certID
	o.Status = "valid"
	resp := s.orderPayloadLocked(o)
	s.mu.Unlock()

	s.IssuedCount.Add(1)
	w.Header().Set("Location", s.HTTPServer.URL+"/order/"+id)
	s.writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleGetCert(w http.ResponseWriter, r *http.Request, id string) {
	if _, _, err := decodeJWS(r); err != nil {
		s.writeProblem(w, http.StatusBadRequest, "malformed", err.Error())
		return
	}
	s.mu.Lock()
	chain := s.certs[id]
	s.mu.Unlock()
	if len(chain) == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(chain)
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) writeProblem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "urn:ietf:params:acme:error:" + typ,
		"detail": detail,
	})
}

// SelfSignedCert generates a self-signed leaf certificate and PEM private key
// for testing custom certificate uploads.
func SelfSignedCert(hosts []string, notBefore, notAfter time.Time, issuerCN string) (certPEM, keyPEM string, key crypto.Signer, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: issuerCN},
		DNSNames:     hosts,
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return "", "", nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return "", "", nil, err
	}
	certBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return string(certBytes), string(keyBytes), priv, nil
}
