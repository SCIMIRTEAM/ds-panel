package acmetest

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"

	"ds-panel/internal/domains"
)

const Host = "panel.example.test"
const IP = "203.0.113.10"

type Resolver struct{}

func (Resolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if host != Host {
		return nil, errors.New("no test record")
	}
	return []net.IPAddr{{IP: net.ParseIP(IP)}}, nil
}

func InstallManager(cfg domains.Config, ca *Server) *domains.Manager {
	cfg.Resolver = Resolver{}
	cfg.PublicIPs = []string{IP}
	cfg.ACMEDirectory = ca.DirectoryURL()
	mgr := domains.NewManager(cfg)
	ca.ValidateHTTP01 = func(host, token, want string) error {
		w := httptest.NewRecorder()
		mgr.HTTPChallengeHandler(w, httptest.NewRequest("GET", "http://"+host+domains.ACMEChallengePrefix+token, nil))
		if w.Code != 200 || w.Body.String() != want {
			return errors.New("HTTP-01 validation failed")
		}
		return nil
	}
	return mgr
}

func NewInstallManager(t interface {
	Fatal(...any)
	Cleanup(func())
}) *domains.Manager {
	ca, err := NewServer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ca.Close)
	return InstallManager(domains.Config{TLSMode: "auto"}, ca)
}
