// Package adminpath validates and normalizes the configurable admin console path prefix.
package adminpath

import (
	"errors"
	"regexp"
	"strings"
)

const Default = "/admin"

var (
	ErrInvalid  = errors.New("bad_admin_path")
	ErrReserved = errors.New("admin_path_reserved")
)

var pattern = regexp.MustCompile(`^/[A-Za-z0-9_-]{2,32}$`)

var reserved = map[string]bool{
	"/api":         true,
	"/install":     true,
	"/login":       true,
	"/register":    true,
	"/recover":     true,
	"/home":        true,
	"/account":     true,
	"/shop":        true,
	"/orders":      true,
	"/services":    true,
	"/tickets":     true,
	"/wallet":      true,
	"/assets":      true,
	"/healthz":     true,
	"/readyz":      true,
	"/metrics":     true,
	"/checkout":    true,
	"/mark.svg":    true,
	"/mode.js":     true,
	"/.well-known": true,
}

// Validate checks that raw is a valid single-segment admin prefix and does not
// collide with reserved system or portal paths. It returns the normalized path
// or ErrInvalid / ErrReserved.
func Validate(raw string) (string, error) {
	if reserved[strings.ToLower(raw)] {
		return "", ErrReserved
	}
	if !pattern.MatchString(raw) {
		return "", ErrInvalid
	}
	return raw, nil
}

// ValidateCode returns the normalized path and a fixed API error code ("" if valid).
func ValidateCode(raw string) (string, string) {
	path, err := Validate(raw)
	if err != nil {
		return "", err.Error()
	}
	return path, ""
}
