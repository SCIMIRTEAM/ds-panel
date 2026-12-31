package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	pluginIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}(\.[a-z][a-z0-9-]{0,31}){1,6}$`)
	handlerPattern  = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9._-]{0,63}$`)
	spdxPattern     = regexp.MustCompile(`^[A-Za-z0-9.+-]{1,48}(?: (?:AND|OR) [A-Za-z0-9.+-]{1,48})*$`)

	AllowedKinds = []string{"upstream", "payment", "theme", "extension"}

	AllowedCapabilities = []string{
		"upstream.lifecycle", "upstream.catalog", "http.request", "credential.attach",
		"settings.read", "kv.own", "events.subscribe", "ui.slot",
		"payment.checkout", "payment.verify", "payment.refund",
	}

	AllowedHooks = []string{
		"order.beforeCreate", "payment.beforeStart", "service.beforeTerminate",
		"catalog.decorate", "service.decorate",
	}

	AllowedEvents = []string{
		"user.created", "user.disabled", "ticket.opened", "ticket.replied", "ticket.closed", "announcement.published",
		"order.created", "order.cancelled", "order.paid", "payment.failed", "refund.succeeded", "balance.changed",
		"service.provisioned", "service.renewed", "service.suspended", "service.resumed", "service.terminated",
		"service.statusChanged", "operation.uncertain",
	}

	AllowedSlots = []string{
		"portal.dashboard.cards", "portal.service.summary",
		"admin.order.sidebar", "admin.plugin.settings",
		"home.access.footer",
	}
)

type ManifestSettings struct {
	Path    string `json:"path"`
	Version int    `json:"version"`
}

type ManifestHook struct {
	Name     string `json:"name"`
	Handler  string `json:"handler"`
	Priority int    `json:"priority"`
}

type ManifestEvent struct {
	Type    string `json:"type"`
	Handler string `json:"handler"`
}

type Manifest struct {
	ManifestVersion int               `json:"manifestVersion"`
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Version         string            `json:"version"`
	API             string            `json:"api"`
	Core            string            `json:"core"`
	Kind            string            `json:"kind"`
	Entry           string            `json:"entry"`
	Areas           []string          `json:"areas,omitempty"`
	Publisher       string            `json:"publisher"`
	License         string            `json:"license"`
	Settings        *ManifestSettings `json:"settings,omitempty"`
	Capabilities    []string          `json:"capabilities"`
	Hooks           []ManifestHook    `json:"hooks"`
	Events          []ManifestEvent   `json:"events"`
	Slots           []ManifestSlot    `json:"slots"`
	Dependencies    map[string]string `json:"dependencies"`
}

// CheckStrictJSON validates UTF-8 encoding, rejects duplicate keys at every
// nesting depth and forbids trailing garbage.
func CheckStrictJSON(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("invalid UTF-8 JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := walkJSONValue(dec, 0); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func walkJSONValue(dec *json.Decoder, depth int) error {
	if depth > 32 {
		return errors.New("JSON nesting depth exceeded")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := map[string]struct{}{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("non-string JSON object key")
			}
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON key: %s", key)
			}
			seen[key] = struct{}{}
			if err := walkJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') {
			return errors.New("unterminated JSON object")
		}
	case '[':
		for dec.More() {
			if err := walkJSONValue(dec, depth+1); err != nil {
				return err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim(']') {
			return errors.New("unterminated JSON array")
		}
	}
	return nil
}

func cleanLabel(s string, max int) bool {
	return s != "" && strings.TrimSpace(s) == s && utf8.RuneCountInString(s) <= max && strings.IndexFunc(s, unicode.IsControl) == -1
}

func safeRelPath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") || strings.HasPrefix(p, "/") {
		return "", errors.New("unsafe package path")
	}
	if len(p) >= 2 && p[1] == ':' {
		return "", errors.New("drive-qualified path forbidden")
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("path traversal or non-canonical path")
		}
	}
	cleaned := path.Clean(p)
	if cleaned != p || strings.HasPrefix(cleaned, "../") || cleaned == ".." {
		return "", errors.New("non-canonical path")
	}
	return cleaned, nil
}

func ParseManifest(raw []byte) (Manifest, error) {
	if err := CheckStrictJSON(raw); err != nil {
		return Manifest{}, fmt.Errorf("invalid manifest JSON: %w", err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Manifest{}, errors.New("manifest root must be a JSON object")
	}
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("manifest decode failed: %w", err)
	}
	if m.ManifestVersion != 1 {
		return Manifest{}, fmt.Errorf("unsupported manifestVersion: %d", m.ManifestVersion)
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return Manifest{}, errors.New("invalid plugin id: must be lowercase reverse-domain")
	}
	if !cleanLabel(m.Name, 96) {
		return Manifest{}, errors.New("invalid plugin name")
	}
	if _, err := ParseSemver(m.Version); err != nil {
		return Manifest{}, fmt.Errorf("invalid plugin version: %w", err)
	}
	hostAPI, _ := ParseSemver(HostAPIVersion)
	hostCore, _ := ParseSemver(HostCoreVersion)
	if ok, err := SatisfiesRange(hostAPI, m.API); err != nil || !ok {
		return Manifest{}, fmt.Errorf("%w: api %q incompatible with host %s", ErrIncompatibleRange, m.API, HostAPIVersion)
	}
	if ok, err := SatisfiesRange(hostCore, m.Core); err != nil || !ok {
		return Manifest{}, fmt.Errorf("%w: core %q incompatible with host %s", ErrIncompatibleRange, m.Core, HostCoreVersion)
	}
	if !slices.Contains(AllowedKinds, m.Kind) {
		return Manifest{}, fmt.Errorf("unsupported plugin kind: %s", m.Kind)
	}
	entry, err := safeRelPath(m.Entry)
	if err != nil {
		return Manifest{}, fmt.Errorf("invalid entry path: %w", err)
	}
	if m.Areas != nil {
		if m.Kind != "theme" {
			return Manifest{}, errors.New("areas is only allowed for theme plugins")
		}
		if !ValidThemeAreas(m.Areas) {
			return Manifest{}, errors.New("invalid theme areas")
		}
		m.Areas = NormalizeAreas(m.Areas)
	}
	if m.Kind == "theme" {
		if entry != "theme.json" {
			return Manifest{}, errors.New("theme entry must be theme.json")
		}
	} else if !strings.HasSuffix(entry, ".wasm") {
		return Manifest{}, errors.New("executable plugin entry must be a .wasm module")
	}
	if !cleanLabel(m.Publisher, 96) {
		return Manifest{}, errors.New("invalid publisher")
	}
	if !spdxPattern.MatchString(m.License) {
		return Manifest{}, errors.New("invalid SPDX license identifier")
	}
	if m.Settings != nil {
		if m.Settings.Version < 1 {
			return Manifest{}, errors.New("settings.version must be >= 1")
		}
		if _, err := safeRelPath(m.Settings.Path); err != nil {
			return Manifest{}, fmt.Errorf("invalid settings.path: %w", err)
		}
	}
	if m.Capabilities == nil {
		m.Capabilities = []string{}
	}
	seenCaps := map[string]struct{}{}
	for _, capName := range m.Capabilities {
		if !slices.Contains(AllowedCapabilities, capName) {
			return Manifest{}, fmt.Errorf("unknown capability: %s", capName)
		}
		if _, dup := seenCaps[capName]; dup {
			return Manifest{}, fmt.Errorf("duplicate capability: %s", capName)
		}
		seenCaps[capName] = struct{}{}
	}
	if m.Hooks == nil {
		m.Hooks = []ManifestHook{}
	}
	seenHooks := map[string]struct{}{}
	for _, h := range m.Hooks {
		if !slices.Contains(AllowedHooks, h.Name) {
			return Manifest{}, fmt.Errorf("unsupported hook: %s", h.Name)
		}
		if !handlerPattern.MatchString(h.Handler) {
			return Manifest{}, fmt.Errorf("invalid hook handler: %s", h.Handler)
		}
		if _, dup := seenHooks[h.Name]; dup {
			return Manifest{}, fmt.Errorf("duplicate hook registration: %s", h.Name)
		}
		seenHooks[h.Name] = struct{}{}
	}
	if m.Events == nil {
		m.Events = []ManifestEvent{}
	}
	if len(m.Events) > 0 && !slices.Contains(m.Capabilities, "events.subscribe") {
		return Manifest{}, errors.New("events declared without events.subscribe capability")
	}
	seenEvents := map[string]struct{}{}
	for _, ev := range m.Events {
		if !slices.Contains(AllowedEvents, ev.Type) {
			return Manifest{}, fmt.Errorf("unsupported event type: %s", ev.Type)
		}
		if !handlerPattern.MatchString(ev.Handler) {
			return Manifest{}, fmt.Errorf("invalid event handler: %s", ev.Handler)
		}
		if _, dup := seenEvents[ev.Type]; dup {
			return Manifest{}, fmt.Errorf("duplicate event subscription: %s", ev.Type)
		}
		seenEvents[ev.Type] = struct{}{}
	}
	if m.Slots == nil {
		m.Slots = []ManifestSlot{}
	}
	if len(m.Slots) > 0 && !slices.Contains(m.Capabilities, "ui.slot") {
		return Manifest{}, errors.New("slots declared without ui.slot capability")
	}
	if len(m.Slots) > 12 {
		return Manifest{}, errors.New("too many slots")
	}
	if m.Areas != nil {
		if m.Kind != "theme" {
			return Manifest{}, errors.New("areas is only allowed for theme plugins")
		}
		if !ValidThemeAreas(m.Areas) {
			return Manifest{}, errors.New("invalid theme areas")
		}
		m.Areas = NormalizeAreas(m.Areas)
	}
	if m.Kind == "theme" {
		if len(m.Events)+len(m.Hooks) > 0 || m.Settings != nil || !safeText(m.Name, 96) || !safeText(m.Publisher, 96) {
			return Manifest{}, errors.New("theme must be declarative")
		}
		for _, c := range m.Capabilities {
			if c != "ui.slot" {
				return Manifest{}, errors.New("unsupported theme capability")
			}
		}
	}
	for _, sl := range m.Slots {
		if !sl.valid() {
			return Manifest{}, fmt.Errorf("invalid slot declaration: %s", sl.Slot)
		}
	}
	if m.Dependencies == nil {
		m.Dependencies = map[string]string{}
	}
	for depID, depRange := range m.Dependencies {
		if depID == m.ID {
			return Manifest{}, fmt.Errorf("%w: plugin depends on itself", ErrDependencyCycle)
		}
		if !pluginIDPattern.MatchString(depID) {
			return Manifest{}, fmt.Errorf("invalid dependency id: %s", depID)
		}
		if err := ValidateRange(depRange); err != nil {
			return Manifest{}, fmt.Errorf("invalid dependency version range for %s: %w", depID, err)
		}
	}
	return m, nil
}
