package upgrade

import (
	"cmp"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrInvalidVersion      = errors.New("invalid_version")
	ErrAlreadyInstalled    = errors.New("already_installed")
	ErrDowngradeNotAllowed = errors.New("downgrade_not_allowed")

	semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
)

type Semver struct {
	Major, Minor, Patch int
	Prerelease          string
	Raw                 string
}

func numericIdent(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// StripV removes a single leading 'v' or 'V' prefix from a version tag.
func StripV(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1 && (s[0] == 'v' || s[0] == 'V') {
		return s[1:]
	}
	return s
}

// NormalizeTag returns a canonical "vX.Y.Z..." tag for display when valid.
func NormalizeTag(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if _, err := ParseVersion(s); err == nil {
		return "v" + StripV(s)
	}
	return s
}

// ParseVersion parses a SemVer 2.0.0 version string with optional leading 'v'.
func ParseVersion(raw string) (Semver, error) {
	if raw == "" || raw != strings.TrimSpace(raw) {
		return Semver{}, ErrInvalidVersion
	}
	trimmed := StripV(raw)
	m := semverPattern.FindStringSubmatch(trimmed)
	if m == nil {
		return Semver{}, ErrInvalidVersion
	}
	if m[4] != "" {
		for _, part := range strings.Split(m[4], ".") {
			if len(part) > 1 && part[0] == '0' && numericIdent(part) {
				return Semver{}, ErrInvalidVersion
			}
		}
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return Semver{}, ErrInvalidVersion
	}
	return Semver{
		Major:      maj,
		Minor:      min,
		Patch:      pat,
		Prerelease: m[4],
		Raw:        strings.TrimSpace(raw),
	}, nil
}

func (v Semver) IsPrerelease() bool {
	return v.Prerelease != ""
}

// CompareSemver compares two parsed versions according to SemVer 2.0.0 precedence.
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		return cmp.Compare(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return cmp.Compare(a.Minor, b.Minor)
	}
	if a.Patch != b.Patch {
		return cmp.Compare(a.Patch, b.Patch)
	}
	if a.Prerelease == b.Prerelease {
		return 0
	}
	if a.Prerelease == "" {
		return 1
	}
	if b.Prerelease == "" {
		return -1
	}
	return slices.CompareFunc(strings.Split(a.Prerelease, "."), strings.Split(b.Prerelease, "."), func(x, y string) int {
		nx, ny := numericIdent(x), numericIdent(y)
		if nx != ny {
			if nx {
				return -1
			}
			return 1
		}
		if nx && len(x) != len(y) {
			return cmp.Compare(len(x), len(y))
		}
		return strings.Compare(x, y)
	})
}

// CompareVersions parses and compares two version strings (optional leading 'v').
func CompareVersions(a, b string) (int, error) {
	va, err := ParseVersion(a)
	if err != nil {
		return 0, err
	}
	vb, err := ParseVersion(b)
	if err != nil {
		return 0, err
	}
	return CompareSemver(va, vb), nil
}

// CheckUpgradeOrder validates target version ordering against current.
// Only strictly newer versions are allowed unless allowDowngrade is true.
// A non-semver "dev" current build may upgrade to any valid release version.
func CheckUpgradeOrder(current, target string, allowDowngrade bool) (isDowngrade bool, err error) {
	tv, err := ParseVersion(target)
	if err != nil {
		return false, ErrInvalidVersion
	}
	cv, curErr := ParseVersion(current)
	if curErr != nil {
		// Unreleased/dev build upgrading to a signed release version.
		return false, nil
	}
	order := CompareSemver(tv, cv)
	switch {
	case order > 0:
		return false, nil
	case order == 0:
		return false, ErrAlreadyInstalled
	default:
		if !allowDowngrade {
			return true, ErrDowngradeNotAllowed
		}
		return true, nil
	}
}
