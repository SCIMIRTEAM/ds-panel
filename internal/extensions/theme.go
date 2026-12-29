package extensions

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"ds-panel/web/theme"
)

type Theme struct {
	Light  map[string]string `json:"light"`
	Dark   map[string]string `json:"dark"`
	Layout map[string]int    `json:"layout,omitempty"`
	Mark   map[string]string `json:"mark,omitempty"`
}

var rules struct {
	Tokens, Opaque []string
	Fixed          map[string]map[string]string
	Layout         map[string][2]int
	Contrast       []struct {
		Ink, Base, Layer string
		Min              float64
	}
}

func init() {
	if err := json.Unmarshal(theme.Contract, &rules); err != nil {
		panic(err)
	}
}

type paint [4]float64

var (
	component = regexp.MustCompile(`^-?(?:[0-9]+(?:\.[0-9]+)?|\.[0-9]+)%?$`)
	function  = regexp.MustCompile(`^(rgba?|hsla?)\(([0-9.,% /deg-]+)\)$`)
	markPath  = regexp.MustCompile(`^M[0-9MLHVQCZ., -]{2,511}$`)
	errTheme  = errors.New("invalid theme")
)

// Accept a bounded subset of literal sRGB paints. Never pass CSS expressions,
// aliases or arbitrary SVG markup through to the browser.
func parsePaint(s string) (paint, error) {
	var p paint
	if len(s) > 128 {
		return p, errTheme
	}
	s = strings.ToLower(strings.Trim(s, " \t\n\r\f"))
	if strings.HasPrefix(s, "#") {
		h := s[1:]
		if len(h) == 3 || len(h) == 4 {
			h = ""
			for _, c := range s[1:] {
				h += string(c) + string(c)
			}
		}
		if len(h) == 6 {
			h += "ff"
		}
		b, e := hex.DecodeString(h)
		if e != nil || len(b) != 4 {
			return p, errTheme
		}
		for i := range p {
			p[i] = float64(b[i]) / 255
		}
	} else {
		s = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ", "\f", " ").Replace(s)
		m := function.FindStringSubmatch(s)
		if m == nil {
			return p, errTheme
		}
		var parts []string
		if strings.Contains(m[2], ",") {
			parts = strings.Split(m[2], ",")
		} else {
			fields := strings.Split(m[2], "/")
			parts = strings.Fields(fields[0])
			if len(parts) != 3 || len(fields) > 2 {
				return p, errTheme
			}
			if len(fields) == 2 {
				parts = append(parts, fields[1])
			}
		}
		if len(parts) < 3 || len(parts) > 4 {
			return p, errTheme
		}
		hsl := m[1][0] == 'h'
		p[3] = 1
		for i, field := range parts {
			field = strings.TrimSpace(field)
			if hsl && i == 0 {
				field = strings.TrimSuffix(field, "deg")
			}
			if !component.MatchString(field) {
				return p, errTheme
			}
			pct := strings.HasSuffix(field, "%")
			n, err := strconv.ParseFloat(strings.TrimSuffix(field, "%"), 64)
			if err != nil {
				return p, errTheme
			}
			if hsl && i == 0 {
				if pct || math.Abs(n) > 3600 {
					return p, errTheme
				}
				p[i] = math.Mod(math.Mod(n, 360)+360, 360) / 60
				continue
			}
			if pct {
				n /= 100
			} else if i < 3 {
				if hsl {
					return p, errTheme
				}
				n /= 255
			}
			if n < 0 || n > 1 {
				return p, errTheme
			}
			p[i] = n
		}
		if hsl {
			hue, sat, l := p[0], p[1], p[2]
			a := sat * math.Min(l, 1-l)
			for i, offset := range []float64{0, 8, 4} {
				k := math.Mod(offset+2*hue, 12)
				p[i] = l - a*math.Max(-1, math.Min(1, math.Min(k-3, 9-k)))
			}
		}
		for i := range p {
			p[i] = math.Round(p[i]*255) / 255
		}
	}
	if p[0] == 1 && p[1] == 81.0/255 && p[2] == 75.0/255 {
		return p, errTheme
	}
	return p, nil
}

func (p paint) hex() string {
	var channels [4]byte
	for i, v := range p {
		channels[i] = byte(math.Round(v * 255))
	}
	return "#" + hex.EncodeToString(channels[:])
}

func (p paint) over(b paint) paint {
	for i := range 3 {
		p[i] = p[i]*p[3] + b[i]*(1-p[3])
	}
	p[3] = 1
	return p
}

func (p paint) luminance() float64 {
	for i := range 3 {
		if p[i] <= 0.04045 {
			p[i] /= 12.92
		} else {
			p[i] = math.Pow((p[i]+0.055)/1.055, 2.4)
		}
	}
	return .2126*p[0] + .7152*p[1] + .0722*p[2]
}

func validatePalette(mode string, palette map[string]string) error {
	if len(palette) != len(rules.Tokens) {
		return errTheme
	}
	colors := map[string]paint{}
	for _, key := range rules.Tokens {
		v, err := parsePaint(palette[key])
		if err != nil || slices.Contains(rules.Opaque, key) && v[3] != 1 {
			return fmt.Errorf("%w: %s", errTheme, key)
		}
		colors[key] = v
		palette[key] = v.hex()
	}
	for k, want := range rules.Fixed[mode] {
		if palette[k] != want {
			return fmt.Errorf("%w: protected %s", errTheme, k)
		}
	}
	for _, test := range rules.Contrast {
		bg := colors[test.Layer].over(colors[test.Base])
		a, b := colors[test.Ink].over(bg).luminance(), bg.luminance()
		if (max(a, b)+.05)/(min(a, b)+.05) < test.Min {
			return fmt.Errorf("%w: contrast %s on %s", errTheme, test.Ink, test.Base)
		}
	}
	return nil
}

// A single 24 × 24 path with absolute commands only. No URL, XML, style,
// transform or browser-specific parser input is accepted.
func validMark(d string) bool {
	if !markPath.MatchString(d) {
		return false
	}
	fields := strings.Fields(strings.ReplaceAll(d, ",", " "))
	arity := map[string]int{"M": 2, "L": 2, "Q": 4, "C": 6, "H": 1, "V": 1, "Z": 0}
	for len(fields) > 0 {
		count, ok := arity[fields[0]]
		if !ok || len(fields) <= count {
			return false
		}
		for _, s := range fields[1 : 1+count] {
			n, err := strconv.ParseFloat(s, 64)
			if err != nil || n < 0 || n > 24 || !component.MatchString(s) {
				return false
			}
		}
		fields = fields[count+1:]
	}
	return true
}

func ValidateTheme(raw []byte) (*Theme, error) {
	if len(raw) > 32768 || CheckStrictJSON(raw) != nil {
		return nil, errTheme
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil, errTheme
	}
	var t Theme
	for key, v := range fields {
		switch key {
		case "light", "dark":
			var palette map[string]string
			if json.Unmarshal(v, &palette) != nil {
				return nil, errTheme
			}
			if err := validatePalette(key, palette); err != nil {
				return nil, err
			}
			if key == "light" {
				t.Light = palette
			} else {
				t.Dark = palette
			}
		case "layout":
			var layout map[string]float64
			if json.Unmarshal(v, &layout) != nil || layout == nil {
				return nil, errTheme
			}
			t.Layout = map[string]int{}
			for name, n := range layout {
				limits, ok := rules.Layout[name]
				if !ok || math.Trunc(n) != n || int(n) < limits[0] || int(n) > limits[1] {
					return nil, errTheme
				}
				t.Layout[name] = int(n)
			}
		case "mark":
			if json.Unmarshal(v, &t.Mark) != nil || len(t.Mark) != 3 || !validMark(t.Mark["path"]) {
				return nil, errTheme
			}
			for _, attr := range []string{"fill", "stroke"} {
				p, err := parsePaint(t.Mark[attr])
				if err != nil {
					return nil, errTheme
				}
				t.Mark[attr] = p.hex()
			}
		default:
			return nil, errTheme
		}
	}
	if t.Light == nil || t.Dark == nil {
		return nil, errTheme
	}
	return &t, nil
}
