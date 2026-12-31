package extensions

import (
	"bytes"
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

type ThemeHighlight struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Icon        string `json:"icon,omitempty"`
}

type ThemeQuickLink struct {
	Label string `json:"label"`
	Href  string `json:"href"`
	Icon  string `json:"icon,omitempty"`
}

type HomePageTheme struct {
	Variant           string           `json:"variant,omitempty"`
	Headline          string           `json:"headline,omitempty"`
	Subtitle          string           `json:"subtitle,omitempty"`
	FormTitle         string           `json:"formTitle,omitempty"`
	Notice            string           `json:"notice,omitempty"`
	ShowGlobe         *bool            `json:"showGlobe,omitempty"`
	ShowStatus        *bool            `json:"showStatus,omitempty"`
	ShowAnnouncements *bool            `json:"showAnnouncements,omitempty"`
	Sections          []string         `json:"sections,omitempty"`
	Highlights        []ThemeHighlight `json:"highlights,omitempty"`
}

type PortalPageTheme struct {
	DashboardVariant  string           `json:"dashboardVariant,omitempty"`
	NavStyle          string           `json:"navStyle,omitempty"`
	WelcomeTitle      string           `json:"welcomeTitle,omitempty"`
	WelcomeSubtitle   string           `json:"welcomeSubtitle,omitempty"`
	Notice            string           `json:"notice,omitempty"`
	ShowGlobe         *bool            `json:"showGlobe,omitempty"`
	ShowStatus        *bool            `json:"showStatus,omitempty"`
	ShowAnnouncements *bool            `json:"showAnnouncements,omitempty"`
	ShowSecurity      *bool            `json:"showSecurity,omitempty"`
	Sections          []string         `json:"sections,omitempty"`
	QuickLinks        []ThemeQuickLink `json:"quickLinks,omitempty"`
}

type AdminPageTheme struct {
	ShellVariant    string   `json:"shellVariant,omitempty"`
	OverviewVariant string   `json:"overviewVariant,omitempty"`
	HeaderBadge     string   `json:"headerBadge,omitempty"`
	BannerTitle     string   `json:"bannerTitle,omitempty"`
	BannerSubtitle  string   `json:"bannerSubtitle,omitempty"`
	Notice          string   `json:"notice,omitempty"`
	ShowHero        *bool    `json:"showHero,omitempty"`
	ShowBadges      *bool    `json:"showBadges,omitempty"`
	Sections        []string `json:"sections,omitempty"`
}

type ThemePages struct {
	Home   *HomePageTheme   `json:"home,omitempty"`
	Portal *PortalPageTheme `json:"portal,omitempty"`
	Admin  *AdminPageTheme  `json:"admin,omitempty"`
}

type Theme struct {
	Areas  []string          `json:"areas,omitempty"`
	Light  map[string]string `json:"light"`
	Dark   map[string]string `json:"dark"`
	Layout map[string]int    `json:"layout,omitempty"`
	Mark   map[string]string `json:"mark,omitempty"`
	Pages  *ThemePages       `json:"pages,omitempty"`
}

var rules struct {
	Areas          []string
	Tokens, Opaque []string
	Fixed          map[string]map[string]string
	Layout         map[string][2]int
	Contrast       []struct {
		Ink, Base, Layer string
		Min              float64
	}
	Pages struct {
		Icons       []string
		PortalHrefs []string
		Home        struct {
			Variants      []string
			Sections      []string
			MaxHighlights int
		}
		Portal struct {
			DashboardVariants []string
			NavStyles         []string
			Sections          []string
			MaxQuickLinks     int
		}
		Admin struct {
			ShellVariants    []string
			OverviewVariants []string
			Sections         []string
		}
	}
}

func init() {
	if err := json.Unmarshal(theme.Contract, &rules); err != nil {
		panic(err)
	}
}

func ValidThemeArea(area string) bool {
	return slices.Contains(rules.Areas, area)
}

func ValidThemeAreas(areas []string) bool {
	if len(areas) == 0 || len(areas) > len(rules.Areas) {
		return false
	}
	seen := map[string]struct{}{}
	for _, a := range areas {
		if !ValidThemeArea(a) {
			return false
		}
		if _, dup := seen[a]; dup {
			return false
		}
		seen[a] = struct{}{}
	}
	return true
}

func NormalizeAreas(areas []string) []string {
	if len(areas) == 0 {
		return slices.Clone(rules.Areas)
	}
	out := make([]string, 0, len(areas))
	for _, a := range rules.Areas {
		if slices.Contains(areas, a) {
			out = append(out, a)
		}
	}
	return out
}

func SameAreaSet(a, b []string) bool {
	return slices.Equal(NormalizeAreas(a), NormalizeAreas(b))
}

func EffectiveThemeAreas(m Manifest, t *Theme) []string {
	if t != nil && len(t.Areas) > 0 {
		return NormalizeAreas(t.Areas)
	}
	if len(m.Areas) > 0 {
		return NormalizeAreas(m.Areas)
	}
	return slices.Clone(rules.Areas)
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

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if isJSONNull(raw) {
		return nil, errTheme
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, errTheme
	}
	return m, nil
}

func decodeSafeText(raw json.RawMessage, limit int) (string, error) {
	if isJSONNull(raw) {
		return "", errTheme
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !safeText(s, limit) {
		return "", errTheme
	}
	return s, nil
}

func decodeEnum(raw json.RawMessage, allowed []string) (string, error) {
	if isJSONNull(raw) {
		return "", errTheme
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || !slices.Contains(allowed, s) {
		return "", errTheme
	}
	return s, nil
}

func decodeStrictBool(raw json.RawMessage) (*bool, error) {
	if isJSONNull(raw) {
		return nil, errTheme
	}
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return nil, errTheme
	}
	return &b, nil
}

func decodeUniqueEnums(raw json.RawMessage, allowed []string, required string) ([]string, error) {
	if isJSONNull(raw) {
		return nil, errTheme
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 || len(list) > len(allowed) {
		return nil, errTheme
	}
	seen := map[string]struct{}{}
	hasReq := required == ""
	for _, item := range list {
		if !slices.Contains(allowed, item) {
			return nil, errTheme
		}
		if _, dup := seen[item]; dup {
			return nil, errTheme
		}
		seen[item] = struct{}{}
		if item == required {
			hasReq = true
		}
	}
	if !hasReq {
		return nil, errTheme
	}
	return list, nil
}

func validateHomePage(raw json.RawMessage) (*HomePageTheme, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, errTheme
	}
	h := &HomePageTheme{}
	for k, v := range fields {
		switch k {
		case "variant":
			h.Variant, err = decodeEnum(v, rules.Pages.Home.Variants)
		case "headline":
			h.Headline, err = decodeSafeText(v, 48)
		case "subtitle":
			h.Subtitle, err = decodeSafeText(v, 96)
		case "formTitle":
			h.FormTitle, err = decodeSafeText(v, 32)
		case "notice":
			h.Notice, err = decodeSafeText(v, 120)
		case "showGlobe":
			h.ShowGlobe, err = decodeStrictBool(v)
		case "showStatus":
			h.ShowStatus, err = decodeStrictBool(v)
		case "showAnnouncements":
			h.ShowAnnouncements, err = decodeStrictBool(v)
		case "sections":
			h.Sections, err = decodeUniqueEnums(v, rules.Pages.Home.Sections, "access")
		case "highlights":
			if isJSONNull(v) {
				return nil, errTheme
			}
			var rawItems []json.RawMessage
			if json.Unmarshal(v, &rawItems) != nil || len(rawItems) == 0 || len(rawItems) > rules.Pages.Home.MaxHighlights {
				return nil, errTheme
			}
			h.Highlights = make([]ThemeHighlight, 0, len(rawItems))
			for _, itemRaw := range rawItems {
				obj, oerr := decodeObject(itemRaw)
				if oerr != nil {
					return nil, errTheme
				}
				var item ThemeHighlight
				for ik, iv := range obj {
					switch ik {
					case "title":
						item.Title, oerr = decodeSafeText(iv, 32)
					case "description":
						item.Description, oerr = decodeSafeText(iv, 80)
					case "icon":
						item.Icon, oerr = decodeEnum(iv, rules.Pages.Icons)
					default:
						return nil, errTheme
					}
					if oerr != nil {
						return nil, errTheme
					}
				}
				if item.Title == "" || item.Description == "" {
					return nil, errTheme
				}
				h.Highlights = append(h.Highlights, item)
			}
		default:
			return nil, errTheme
		}
		if err != nil {
			return nil, errTheme
		}
	}
	return h, nil
}

func validatePortalPage(raw json.RawMessage) (*PortalPageTheme, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, errTheme
	}
	p := &PortalPageTheme{}
	for k, v := range fields {
		switch k {
		case "dashboardVariant":
			p.DashboardVariant, err = decodeEnum(v, rules.Pages.Portal.DashboardVariants)
		case "navStyle":
			p.NavStyle, err = decodeEnum(v, rules.Pages.Portal.NavStyles)
		case "welcomeTitle":
			p.WelcomeTitle, err = decodeSafeText(v, 48)
		case "welcomeSubtitle":
			p.WelcomeSubtitle, err = decodeSafeText(v, 96)
		case "notice":
			p.Notice, err = decodeSafeText(v, 120)
		case "showGlobe":
			p.ShowGlobe, err = decodeStrictBool(v)
		case "showStatus":
			p.ShowStatus, err = decodeStrictBool(v)
		case "showAnnouncements":
			p.ShowAnnouncements, err = decodeStrictBool(v)
		case "showSecurity":
			p.ShowSecurity, err = decodeStrictBool(v)
		case "sections":
			p.Sections, err = decodeUniqueEnums(v, rules.Pages.Portal.Sections, "")
		case "quickLinks":
			if isJSONNull(v) {
				return nil, errTheme
			}
			var rawItems []json.RawMessage
			if json.Unmarshal(v, &rawItems) != nil || len(rawItems) == 0 || len(rawItems) > rules.Pages.Portal.MaxQuickLinks {
				return nil, errTheme
			}
			p.QuickLinks = make([]ThemeQuickLink, 0, len(rawItems))
			for _, itemRaw := range rawItems {
				obj, oerr := decodeObject(itemRaw)
				if oerr != nil {
					return nil, errTheme
				}
				var item ThemeQuickLink
				for ik, iv := range obj {
					switch ik {
					case "label":
						item.Label, oerr = decodeSafeText(iv, 24)
					case "href":
						item.Href, oerr = decodeEnum(iv, rules.Pages.PortalHrefs)
					case "icon":
						item.Icon, oerr = decodeEnum(iv, rules.Pages.Icons)
					default:
						return nil, errTheme
					}
					if oerr != nil {
						return nil, errTheme
					}
				}
				if item.Label == "" || item.Href == "" {
					return nil, errTheme
				}
				p.QuickLinks = append(p.QuickLinks, item)
			}
		default:
			return nil, errTheme
		}
		if err != nil {
			return nil, errTheme
		}
	}
	return p, nil
}

func validateAdminPage(raw json.RawMessage) (*AdminPageTheme, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, errTheme
	}
	a := &AdminPageTheme{}
	for k, v := range fields {
		switch k {
		case "shellVariant":
			a.ShellVariant, err = decodeEnum(v, rules.Pages.Admin.ShellVariants)
		case "overviewVariant":
			a.OverviewVariant, err = decodeEnum(v, rules.Pages.Admin.OverviewVariants)
		case "headerBadge":
			a.HeaderBadge, err = decodeSafeText(v, 20)
		case "bannerTitle":
			a.BannerTitle, err = decodeSafeText(v, 48)
		case "bannerSubtitle":
			a.BannerSubtitle, err = decodeSafeText(v, 96)
		case "notice":
			a.Notice, err = decodeSafeText(v, 120)
		case "showHero":
			a.ShowHero, err = decodeStrictBool(v)
		case "showBadges":
			a.ShowBadges, err = decodeStrictBool(v)
		case "sections":
			a.Sections, err = decodeUniqueEnums(v, rules.Pages.Admin.Sections, "")
		default:
			return nil, errTheme
		}
		if err != nil {
			return nil, errTheme
		}
	}
	return a, nil
}

func validateThemePages(raw json.RawMessage, allowedAreas []string) (*ThemePages, error) {
	fields, err := decodeObject(raw)
	if err != nil {
		return nil, errTheme
	}
	pages := &ThemePages{}
	for area, v := range fields {
		if !slices.Contains(allowedAreas, area) {
			return nil, errTheme
		}
		switch area {
		case "home":
			pages.Home, err = validateHomePage(v)
		case "portal":
			pages.Portal, err = validatePortalPage(v)
		case "admin":
			pages.Admin, err = validateAdminPage(v)
		default:
			return nil, errTheme
		}
		if err != nil {
			return nil, errTheme
		}
	}
	return pages, nil
}

func ValidateTheme(raw []byte) (*Theme, error) {
	if len(raw) > 32768 || CheckStrictJSON(raw) != nil {
		return nil, errTheme
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, errTheme
	}
	var t Theme
	var rawPages json.RawMessage
	var hasPages bool
	for key, v := range fields {
		switch key {
		case "areas":
			if isJSONNull(v) {
				return nil, errTheme
			}
			var areas []string
			if json.Unmarshal(v, &areas) != nil || !ValidThemeAreas(areas) {
				return nil, errTheme
			}
			t.Areas = NormalizeAreas(areas)
		case "light", "dark":
			if isJSONNull(v) {
				return nil, errTheme
			}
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
			if isJSONNull(v) {
				return nil, errTheme
			}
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
			if isJSONNull(v) {
				return nil, errTheme
			}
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
		case "pages":
			rawPages = v
			hasPages = true
		default:
			return nil, errTheme
		}
	}
	if t.Light == nil || t.Dark == nil {
		return nil, errTheme
	}
	if hasPages {
		allowedAreas := NormalizeAreas(t.Areas)
		pages, err := validateThemePages(rawPages, allowedAreas)
		if err != nil {
			return nil, err
		}
		t.Pages = pages
	}
	return &t, nil
}
