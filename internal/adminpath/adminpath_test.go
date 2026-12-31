package adminpath

import (
	"errors"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	valid := []string{
		"/admin",
		"/Admin",
		"/ab",
		"/xyz-manage",
		"/ops_panel_2026",
		"/" + strings.Repeat("a", 32),
		"/_manage",
		"/-manage",
	}
	for _, tc := range valid {
		got, err := Validate(tc)
		if err != nil || got != tc {
			t.Errorf("Validate(%q) = (%q, %v), want (%q, nil)", tc, got, err, tc)
		}
	}

	invalid := []string{
		"",
		"/",
		"admin",
		"/a",
		"/" + strings.Repeat("a", 33),
		"/admin/",
		"/a/b",
		"//admin",
		"/admin?x=1",
		"/admin#top",
		"/admin.html",
		"/管理",
		"/my admin",
		" /admin",
		"/admin ",
	}
	for _, tc := range invalid {
		if _, err := Validate(tc); !errors.Is(err, ErrInvalid) {
			t.Errorf("Validate(%q) error = %v, want ErrInvalid", tc, err)
		}
	}

	reservedCases := []string{
		"/api", "/API", "/install", "/login", "/Login", "/register", "/recover",
		"/home", "/account", "/shop", "/orders", "/services", "/tickets",
		"/wallet", "/assets", "/healthz", "/readyz", "/metrics", "/checkout",
		"/mark.svg", "/mode.js", "/.well-known",
	}
	for _, tc := range reservedCases {
		if _, err := Validate(tc); !errors.Is(err, ErrReserved) {
			t.Errorf("Validate(%q) error = %v, want ErrReserved", tc, err)
		}
	}
}
