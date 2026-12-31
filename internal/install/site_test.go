package install

import (
	"crypto/rand"
	"testing"
)

func TestSettings(t *testing.T) {
	origin := "http://127.0.0.1:8080"
	valid := Settings{Name: "站点", Origin: origin, Timezone: "Asia/Shanghai", Currency: "CNY", Mode: "demo"}
	if err := valid.validate(origin); err != nil {
		t.Fatal(err)
	}
	withDomain := valid
	withDomain.Domain = "panel.example.com"
	withDomain.AdminPath = "/xyz-manage"
	if err := withDomain.validate(origin); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Settings){
		func(s *Settings) { s.Mode = "other" }, func(s *Settings) { s.Timezone = "../" }, func(s *Settings) { s.Currency = "123" },
		func(s *Settings) { s.Name = "" }, func(s *Settings) { s.Origin += "?a" },
		func(s *Settings) { s.Domain = "https://bad.example.com" },
		func(s *Settings) { s.Domain = "127.0.0.1" },
		func(s *Settings) { s.Domain = "*.example.com" },
		func(s *Settings) { s.AdminPath = "admin" },
		func(s *Settings) { s.AdminPath = "/a" },
		func(s *Settings) { s.AdminPath = "/login" },
		func(s *Settings) { s.AdminPath = "/api" },
		func(s *Settings) { s.AdminPath = "/a/b" },
	} {
		s := valid
		change(&s)
		if s.validate(origin) == nil {
			t.Fatal("accepted invalid settings")
		}
	}
	in := SiteInput{Settings: withDomain, Password: "Aaaaaa!", Email: "test@example.invalid"}
	if _, _, err := in.prepare(t.Context(), origin); err != ErrInput("password_mismatch") {
		t.Fatal("confirmation not checked")
	}
	badDomain := SiteInput{Settings: valid, Password: rand.Text() + "!1Aa", Email: "test@example.invalid"}
	badDomain.Confirm = badDomain.Password
	if _, _, err := badDomain.prepare(t.Context(), origin); err != ErrInput("bad_domain") {
		t.Fatal("accepted missing domain")
	}
	badDomain.Domain = "localhost"
	if _, _, err := badDomain.prepare(t.Context(), origin); err != ErrInput("bad_domain") {
		t.Fatalf("expected bad_domain, got %v", err)
	}
	for _, blankName := range []string{"", "   \t  "} {
		pw := rand.Text() + "!1Aa"
		blank := SiteInput{
			Settings: Settings{Name: blankName, Origin: origin, Timezone: "Asia/Shanghai", Currency: "CNY", Mode: "demo", Domain: "panel.example.com"},
			Email:    "test@example.invalid", Password: pw, Confirm: pw,
		}
		got, _, err := blank.prepare(t.Context(), origin)
		if err != nil {
			t.Fatalf("blank site name %q rejected: %v", blankName, err)
		}
		if got.Name != DefaultSiteName {
			t.Fatalf("expected default site name %q, got %q", DefaultSiteName, got.Name)
		}
	}
}
