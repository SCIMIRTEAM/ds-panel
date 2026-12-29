package extensions

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"ds-panel/internal/access"
)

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
	if viewer.ID == "" {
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
	err := tx.QueryRowContext(ctx, `SELECT v.storage_path,v.digest FROM plugin_versions v
 JOIN plugins p USING(plugin_id) JOIN trusted_keys k USING(key_id)
 WHERE p.plugin_id=$1 AND v.version=$2 AND p.kind='theme' AND v.removed_at IS NULL
 AND k.status='active' AND v.signature_verified`, id, version).Scan(&path, &digest)
	if err != nil {
		return nil, ErrMissing
	}
	return h.readTheme(path, digest)
}

func (h *Host) ActiveTheme(ctx context.Context, area string) *Theme {
	var path, digest string
	err := h.DB.QueryRowContext(ctx, `SELECT v.storage_path,v.digest FROM theme_bindings b JOIN plugins p USING(plugin_id)
 JOIN plugin_versions v ON v.plugin_id=p.plugin_id AND v.version=p.active_version
 JOIN trusted_keys k ON k.key_id=v.key_id
 WHERE b.audience=$1 AND p.kind='theme' AND p.state='enabled' AND v.removed_at IS NULL
 AND k.status='active' AND v.signature_verified`, area).Scan(&path, &digest)
	if err != nil {
		return nil
	}
	t, _ := h.readTheme(path, digest)
	return t
}

func bindTheme(ctx context.Context, tx *sql.Tx, id, area string) error {
	if area == "" {
		area = "both"
	}
	if area != "both" && area != "portal" && area != "admin" {
		return ErrInvalidInput
	}
	_, err := tx.ExecContext(ctx, `UPDATE theme_bindings SET plugin_id=CASE
 WHEN $2='both' OR audience=$2 THEN $1 ELSE NULL END
 WHERE plugin_id=$1 OR $2='both' OR audience=$2`, id, area)
	return err
}
