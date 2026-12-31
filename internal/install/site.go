package install

import (
	"context"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/adminpath"
	"ds-panel/internal/domains"
	"ds-panel/internal/identity"
)

const DefaultSiteName = "DS-Panel"

// Only these public settings are eligible for the confirmation response.
type Settings struct {
	Name      string `json:"name"`
	Origin    string `json:"origin"`
	Timezone  string `json:"timezone"`
	Currency  string `json:"currency"`
	Mode      string `json:"mode"`
	Domain    string `json:"domain,omitempty"`
	AdminPath string `json:"adminPath,omitempty"`
}
type SiteInput struct {
	Settings
	Email    string `json:"email"`
	Password string `json:"password"`
	Confirm  string `json:"confirm"`
}
type owner struct {
	email, hash string
}

// ErrInput values are fixed codes, never driver errors or submitted values.
type ErrInput string

func (e ErrInput) Error() string { return string(e) }

func (s Settings) validate(origin string) error {
	if s.Name == "" || utf8.RuneCountInString(s.Name) > 80 || strings.IndexFunc(s.Name, unicode.IsControl) != -1 {
		return ErrInput("bad_name")
	}
	if s.Origin != origin || s.Origin == "" {
		return ErrInput("bad_origin")
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil || s.Timezone == "" || s.Timezone == "Local" {
		return ErrInput("bad_timezone")
	}
	switch s.Currency {
	case "CNY", "USD", "EUR", "HKD", "JPY", "KRW", "SGD", "GBP", "TWD":
	default:
		return ErrInput("bad_currency")
	}
	if s.Mode != "demo" && s.Mode != "production" {
		return ErrInput("bad_mode")
	}
	// Existing sealed installations may predate domain binding.
	if s.Domain != "" {
		if _, _, err := domains.NormalizeHost(s.Domain); err != nil {
			return ErrInput("bad_domain")
		}
	}
	if s.AdminPath != "" {
		if _, err := adminpath.Validate(s.AdminPath); err != nil {
			return ErrInput(err.Error())
		}
	}
	return nil
}
func (s SiteInput) prepare(ctx context.Context, origin string) (Settings, owner, error) {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		s.Name = DefaultSiteName
	}
	_, display, err := domains.NormalizeHost(s.Domain)
	if err != nil {
		return Settings{}, owner{}, ErrInput("bad_domain")
	}
	s.Domain = display
	if s.AdminPath == "" {
		s.AdminPath = adminpath.Default
	} else {
		normalized, err := adminpath.Validate(s.AdminPath)
		if err != nil {
			return Settings{}, owner{}, ErrInput(err.Error())
		}
		s.AdminPath = normalized
	}
	if err := s.Settings.validate(origin); err != nil {
		return Settings{}, owner{}, err
	}
	email, err := identity.Email(s.Email)
	if err != nil {
		return Settings{}, owner{}, ErrInput("bad_email")
	}
	if code := identity.ValidateNewPassword(s.Password, s.Confirm, email); code != "" {
		return Settings{}, owner{}, ErrInput(code)
	}
	hash, err := identity.Hash(ctx, s.Password)
	if err != nil {
		return Settings{}, owner{}, errors.New("password processing unavailable")
	}
	return s.Settings, owner{email, hash}, nil
}
