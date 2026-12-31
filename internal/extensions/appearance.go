package extensions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"ds-panel/internal/access"
	"github.com/lib/pq"
)

var ErrThemeAreaUnsupported = access.Problem{Status: 422, Code: "theme_area_unsupported"}

type ThemeBindInput struct {
	Area     string `json:"area"`
	PluginID string `json:"pluginId"`
	Version  string `json:"version,omitempty"`
}

// Views are data, never component names, expressions or module entry points.
type ManifestSlot struct {
	Slot   string `json:"slot"`
	View   string `json:"view"`
	Label  string `json:"label"`
	Value  string `json:"value,omitempty"`
	Href   string `json:"href,omitempty"`
	Action string `json:"action,omitempty"`
}

var unsafeText = regexp.MustCompile("(?i)[<>{}\\\\;@]|://|javascript:|data:|expression *\\(|url *\\(")

func safeText(v string, limit int) bool { return cleanLabel(v, limit) && !unsafeText.MatchString(v) }

func (s ManifestSlot) valid() bool {
	if !slices.Contains(AllowedSlots, s.Slot) || !safeText(s.Label, 64) {
		return false
	}
	switch s.View {
	case "badge":
		return s.Value == "" && s.Href == "" && s.Action == ""
	case "card", "metric":
		return s.Href == "" && s.Action == "" && safeText(s.Value, 160)
	case "link":
		if strings.HasPrefix(s.Slot, "home.") {
			return false
		}
		return s.Value == "" && s.Action == "" && slices.Contains([]string{"/home", "/shop", "/orders", "/services", "/tickets", "/wallet", "/account"}, s.Href)
	case "action":
		return s.Value == "" && s.Href == "" && slices.Contains([]string{"refresh", "scroll-top"}, s.Action)
	}
	return false
}

type SlotView struct {
	ManifestSlot
	PluginID string `json:"pluginId"`
}

func canViewSlot(slot string, a access.Account) bool {
	switch slot {
	case "home.access.footer":
		return true
	case "portal.dashboard.cards":
		return a.ID != ""
	case "portal.service.summary":
		return a.Has("service.use")
	case "admin.order.sidebar":
		return a.Has("order.summary")
	case "admin.plugin.settings":
		return a.Has("extensions.manage")
	}
	return false
}

func (h *Host) Slots(ctx context.Context, viewer access.Account, area string) ([]SlotView, error) {
	out := []SlotView{}
	if !ValidThemeArea(area) {
		return out, nil
	}
	if area != "home" && viewer.ID == "" {
		return out, nil
	}
	rows, err := h.DB.QueryContext(ctx, `SELECT p.plugin_id,v.manifest->'slots' FROM plugins p
 JOIN plugin_versions v ON v.plugin_id=p.plugin_id AND v.version=p.active_version
 JOIN plugin_grants g ON g.plugin_id=p.plugin_id AND g.version=p.active_version
 JOIN trusted_keys k ON k.key_id=v.key_id AND k.status='active'
 WHERE p.state='enabled' AND v.removed_at IS NULL AND v.signature_verified
 AND g.capability='ui.slot' AND g.scope='site' AND g.revoked_at IS NULL
 AND v.manifest->'capabilities' ? 'ui.slot'
 AND (p.kind<>'theme' OR EXISTS (SELECT FROM theme_bindings WHERE plugin_id=p.plugin_id AND audience=$1))
 ORDER BY p.plugin_id LIMIT 64`, area)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var slots []ManifestSlot
		if json.Unmarshal(raw, &slots) != nil {
			continue
		}
		for _, s := range slots {
			if s.valid() && strings.HasPrefix(s.Slot, area+".") && canViewSlot(s.Slot, viewer) && len(out) < 64 {
				out = append(out, SlotView{s, id})
			}
		}
	}
	return out, rows.Err()
}

func (h *Host) readTheme(path, digest string) (*Theme, error) {
	raw, err := ReadEntryFromDisk(h.DataDir, path, digest, "theme.json")
	if err != nil {
		return nil, ErrPackageRejected
	}
	t, err := ValidateTheme(raw)
	if err != nil {
		return nil, ErrPackageRejected
	}
	return t, nil
}

func (h *Host) PreviewTheme(ctx context.Context, tx *sql.Tx, id, version string) (*Theme, error) {
	var path, digest string
	var mRaw []byte
	err := tx.QueryRowContext(ctx, `SELECT v.storage_path,v.digest,v.manifest FROM plugin_versions v
 JOIN plugins p USING(plugin_id) JOIN trusted_keys k USING(key_id)
 WHERE p.plugin_id=$1 AND v.version=$2 AND p.kind='theme' AND v.removed_at IS NULL
 AND k.status='active' AND v.signature_verified`, id, version).Scan(&path, &digest, &mRaw)
	if err != nil {
		return nil, ErrMissing
	}
	t, err := h.readTheme(path, digest)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if json.Unmarshal(mRaw, &m) == nil && len(t.Areas) == 0 && len(m.Areas) > 0 {
		t.Areas = NormalizeAreas(m.Areas)
	}
	return t, nil
}

func (h *Host) ActiveTheme(ctx context.Context, area string) *Theme {
	if !ValidThemeArea(area) {
		return nil
	}
	var path, digest string
	var mRaw []byte
	err := h.DB.QueryRowContext(ctx, `SELECT v.storage_path,v.digest,v.manifest FROM theme_bindings b JOIN plugins p USING(plugin_id)
 JOIN plugin_versions v ON v.plugin_id=p.plugin_id AND v.version=p.active_version
 JOIN trusted_keys k ON k.key_id=v.key_id
 WHERE b.audience=$1 AND p.kind='theme' AND p.state='enabled' AND v.removed_at IS NULL
 AND k.status='active' AND v.signature_verified`, area).Scan(&path, &digest, &mRaw)
	if err != nil {
		return nil
	}
	t, err := h.readTheme(path, digest)
	if err != nil {
		return nil
	}
	var m Manifest
	if json.Unmarshal(mRaw, &m) == nil {
		if !slices.Contains(EffectiveThemeAreas(m, t), area) {
			return nil
		}
	}
	return t
}

func (h *Host) ThemeBindings(ctx context.Context, tx *sql.Tx) (map[string]string, error) {
	out := map[string]string{"home": "", "portal": "", "admin": ""}
	rows, err := tx.QueryContext(ctx, `SELECT audience,coalesce(plugin_id,'') FROM theme_bindings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var audience, pluginID string
		if err := rows.Scan(&audience, &pluginID); err != nil {
			return nil, err
		}
		if ValidThemeArea(audience) {
			out[audience] = pluginID
		}
	}
	return out, rows.Err()
}

func resolveTargetAreas(area string, areas []string, supported []string) ([]string, error) {
	var target []string
	if len(areas) > 0 {
		if !ValidThemeAreas(areas) {
			return nil, ErrInvalidInput
		}
		target = NormalizeAreas(areas)
	} else {
		switch area {
		case "":
			target = slices.Clone(supported)
		case "all":
			target = slices.Clone(rules.Areas)
		case "both":
			target = []string{"portal", "admin"}
		case "home", "portal", "admin":
			target = []string{area}
		default:
			return nil, ErrInvalidInput
		}
	}
	for _, a := range target {
		if !slices.Contains(supported, a) {
			return nil, ErrThemeAreaUnsupported
		}
	}
	return target, nil
}

func bindTheme(ctx context.Context, tx *sql.Tx, id string, areas []string) error {
	if !ValidThemeAreas(areas) {
		return ErrInvalidInput
	}
	_, err := tx.ExecContext(ctx, `UPDATE theme_bindings
 SET plugin_id=CASE
   WHEN audience=ANY($2::text[]) THEN $1
   WHEN plugin_id=$1 THEN NULL
   ELSE plugin_id
 END
 WHERE plugin_id=$1 OR audience=ANY($2::text[])`, id, pq.Array(areas))
	return err
}

func (h *Host) BindThemeArea(ctx context.Context, tx *sql.Tx, actor string, in ThemeBindInput) (map[string]string, error) {
	if !ValidThemeArea(in.Area) {
		return nil, ErrInvalidInput
	}
	in.PluginID = strings.TrimSpace(in.PluginID)
	in.Version = strings.TrimSpace(in.Version)
	if in.PluginID == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE theme_bindings SET plugin_id=NULL WHERE audience=$1`, in.Area); err != nil {
			return nil, err
		}
		return h.ThemeBindings(ctx, tx)
	}
	if !pluginIDPattern.MatchString(in.PluginID) {
		return nil, ErrInvalidInput
	}
	var kind, curState, curActive string
	err := tx.QueryRowContext(ctx, `SELECT kind,state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1 FOR UPDATE`, in.PluginID).Scan(&kind, &curState, &curActive)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrMissing
	}
	if err != nil {
		return nil, err
	}
	if kind != "theme" {
		return nil, ErrInvalidInput
	}
	if curState == "uninstalled" || curState == "draining" || curState == "isolated" {
		return nil, ErrConflict
	}
	version := in.Version
	if version == "" {
		if curActive != "" {
			version = curActive
		} else {
			_ = tx.QueryRowContext(ctx, `SELECT version FROM plugin_versions WHERE plugin_id=$1 AND removed_at IS NULL ORDER BY installed_at DESC LIMIT 1`, in.PluginID).Scan(&version)
		}
	}
	if version == "" {
		return nil, ErrMissing
	}
	if curState == "enabled" && curActive != "" && curActive != version {
		return nil, ErrConflict
	}
	mod, err := h.loadModuleForCall(ctx, tx, in.PluginID, version)
	if err != nil {
		return nil, err
	}
	if err = checkRelease(ctx, tx, mod.manifest, mod.keyID, true); err != nil {
		return nil, err
	}
	supported := EffectiveThemeAreas(mod.manifest, mod.theme)
	if !slices.Contains(supported, in.Area) {
		return nil, ErrThemeAreaUnsupported
	}
	for depID, depRange := range mod.manifest.Dependencies {
		var depState, depVer string
		err = tx.QueryRowContext(ctx, `SELECT state,coalesce(active_version,'') FROM plugins WHERE plugin_id=$1`, depID).Scan(&depState, &depVer)
		if err != nil || depState != "enabled" {
			return nil, ErrDependencyRejected
		}
		sv, err := ParseSemver(depVer)
		if err != nil {
			return nil, ErrDependencyRejected
		}
		if ok, err := SatisfiesRange(sv, depRange); err != nil || !ok {
			return nil, ErrDependencyRejected
		}
	}
	if curState != "enabled" {
		if _, err = tx.ExecContext(ctx, `UPDATE plugins SET state='enabled',active_version=$2,name=$3,license=$4,
 consecutive_failures=0,circuit_open_until=NULL,last_error='',version=version+1,updated_at=clock_timestamp()
 WHERE plugin_id=$1`, in.PluginID, version, mod.manifest.Name, mod.manifest.License); err != nil {
			return nil, err
		}
		if h.Sandbox != nil {
			h.Sandbox.ResetCircuit(in.PluginID)
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE theme_bindings SET plugin_id=$1 WHERE audience=$2`, in.PluginID, in.Area); err != nil {
		return nil, err
	}
	_ = actor
	return h.ThemeBindings(ctx, tx)
}
