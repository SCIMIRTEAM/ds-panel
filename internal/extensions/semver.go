package extensions

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	HostAPIVersion  = "1.0.0"
	HostCoreVersion = "1.0.0"
)

var (
	ErrInvalidSemver     = errors.New("invalid semver")
	ErrIncompatibleRange = errors.New("incompatible version range")
	ErrMissingDependency = errors.New("missing dependency")
	ErrDependencyCycle   = errors.New("circular plugin dependency")

	semverPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
)

type Semver struct {
	Major, Minor, Patch int
	Prerelease          string
}

func numericIdentifier(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

func ParseSemver(s string) (Semver, error) {
	m := semverPattern.FindStringSubmatch(s)
	if m == nil {
		return Semver{}, ErrInvalidSemver
	}
	for _, part := range strings.Split(m[4], ".") {
		if len(part) > 1 && part[0] == '0' && numericIdentifier(part) {
			return Semver{}, ErrInvalidSemver
		}
	}
	maj, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	pat, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return Semver{}, ErrInvalidSemver
	}
	return Semver{Major: maj, Minor: min, Patch: pat, Prerelease: m[4]}, nil
}

func CompareSemver(a, b Semver) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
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
	// Compare dot-separated identifiers numerically without overflowing on long digits.
	return slices.CompareFunc(strings.Split(a.Prerelease, "."), strings.Split(b.Prerelease, "."), func(x, y string) int {
		nx, ny := numericIdentifier(x), numericIdentifier(y)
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

// SatisfiesRange evaluates npm/Semver range expressions supporting ^, ~, >=,
// <=, >, <, =, exact versions, space-separated AND clauses and || OR clauses.
func SatisfiesRange(v Semver, expr string) (bool, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return false, ErrInvalidSemver
	}
	orGroups := strings.Split(expr, "||")
	matchedAny := false
	for _, group := range orGroups {
		tokens := strings.Fields(strings.TrimSpace(group))
		if len(tokens) == 0 {
			return false, ErrInvalidSemver
		}
		groupOK := true
		for _, tok := range tokens {
			ok, err := matchComparator(v, tok)
			if err != nil {
				return false, err
			}
			if !ok {
				groupOK = false
			}
		}
		if groupOK {
			matchedAny = true
		}
	}
	return matchedAny, nil
}

func ValidateRange(expr string) error {
	_, err := SatisfiesRange(Semver{Major: 1}, expr)
	return err
}

func matchComparator(v Semver, tok string) (bool, error) {
	switch {
	case strings.HasPrefix(tok, ">="):
		base, err := ParseSemver(tok[2:])
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) >= 0, nil
	case strings.HasPrefix(tok, "<="):
		base, err := ParseSemver(tok[2:])
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) <= 0, nil
	case strings.HasPrefix(tok, ">"):
		base, err := ParseSemver(tok[1:])
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) > 0, nil
	case strings.HasPrefix(tok, "<"):
		base, err := ParseSemver(tok[1:])
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) < 0, nil
	case strings.HasPrefix(tok, "^"):
		base, err := ParseSemver(tok[1:])
		if err != nil {
			return false, err
		}
		if CompareSemver(v, base) < 0 {
			return false, nil
		}
		var upper Semver
		switch {
		case base.Major > 0:
			upper = Semver{Major: base.Major + 1}
		case base.Minor > 0:
			upper = Semver{Minor: base.Minor + 1}
		default:
			upper = Semver{Patch: base.Patch + 1}
		}
		return CompareSemver(v, upper) < 0, nil
	case strings.HasPrefix(tok, "~"):
		base, err := ParseSemver(tok[1:])
		if err != nil {
			return false, err
		}
		if CompareSemver(v, base) < 0 {
			return false, nil
		}
		upper := Semver{Major: base.Major, Minor: base.Minor + 1}
		return CompareSemver(v, upper) < 0, nil
	case strings.HasPrefix(tok, "="):
		base, err := ParseSemver(tok[1:])
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) == 0, nil
	default:
		base, err := ParseSemver(tok)
		if err != nil {
			return false, err
		}
		return CompareSemver(v, base) == 0, nil
	}
}

// ResolveInstallOrder checks compatibility of all declared dependencies,
// rejects missing versions, version conflicts and cycles, and returns a
// deterministic topological installation order ending with target.ID.
func ResolveInstallOrder(target Manifest, known map[string]Manifest) ([]string, error) {
	all := make(map[string]Manifest, len(known)+1)
	for id, m := range known {
		all[id] = m
	}
	all[target.ID] = target

	state := map[string]int{} // 0=unvisited, 1=visiting, 2=visited
	order := []string{}

	var visit func(id string) error
	visit = func(id string) error {
		switch state[id] {
		case 1:
			return fmt.Errorf("%w: %s", ErrDependencyCycle, id)
		case 2:
			return nil
		}
		m, ok := all[id]
		if !ok {
			return fmt.Errorf("%w: %s", ErrMissingDependency, id)
		}
		state[id] = 1
		depIDs := make([]string, 0, len(m.Dependencies))
		for depID := range m.Dependencies {
			depIDs = append(depIDs, depID)
		}
		slices.Sort(depIDs)
		for _, depID := range depIDs {
			reqRange := m.Dependencies[depID]
			depManifest, exists := all[depID]
			if !exists {
				return fmt.Errorf("%w: %s (%s)", ErrMissingDependency, depID, reqRange)
			}
			depVer, err := ParseSemver(depManifest.Version)
			if err != nil {
				return fmt.Errorf("%w: %s", ErrInvalidSemver, depID)
			}
			ok, err := SatisfiesRange(depVer, reqRange)
			if err != nil || !ok {
				return fmt.Errorf("%w: %s requires %s, found %s", ErrIncompatibleRange, depID, reqRange, depManifest.Version)
			}
			if err := visit(depID); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}

	if err := visit(target.ID); err != nil {
		return nil, err
	}
	return order, nil
}
