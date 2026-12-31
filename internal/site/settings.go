// Package site manages public site branding, metadata, localization settings,
// safe asset storage, and HTML metadata injection.
package site

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/access"
	"ds-panel/internal/identity"
)

const (
	DefaultName     = "DS-Panel"
	DefaultLanguage = "zh-CN"
	DefaultTimezone = "Asia/Shanghai"
	DefaultCurrency = "CNY"

	KindLogoLight = "logo-light"
	KindLogoDark  = "logo-dark"
	KindFavicon   = "favicon"
)

// Settings is the public and admin JSON representation of site settings.
// All string fields are always serialized (empty strings as "").
type Settings struct {
	Name            string `json:"name"`
	Subtitle        string `json:"subtitle"`
	Description     string `json:"description"`
	LogoLight       string `json:"logoLight"`
	LogoDark        string `json:"logoDark"`
	Favicon         string `json:"favicon"`
	Footer          string `json:"footer"`
	ICP             string `json:"icp"`
	ContactEmail    string `json:"contactEmail"`
	ContactQQ       string `json:"contactQQ"`
	ContactTelegram string `json:"contactTelegram"`
	ContactPhone    string `json:"contactPhone"`
	SEOTitle        string `json:"seoTitle"`
	SEODescription  string `json:"seoDescription"`
	SEOKeywords     string `json:"seoKeywords"`
	Language        string `json:"language"`
	Timezone        string `json:"timezone"`
	Currency        string `json:"currency"`
	CurrencySymbol  string `json:"currencySymbol"`
	Revision        int64  `json:"revision"`
}

// UpdateInput is the JSON payload accepted by PUT /api/v1/admin/site-settings.
// Asset fields and currency are accepted as read-only echoes from Settings
// (so strict JSON decoding does not reject them) but are never written.
type UpdateInput struct {
	Name            string `json:"name"`
	Subtitle        string `json:"subtitle"`
	Description     string `json:"description"`
	LogoLight       string `json:"logoLight"`
	LogoDark        string `json:"logoDark"`
	Favicon         string `json:"favicon"`
	Footer          string `json:"footer"`
	ICP             string `json:"icp"`
	ContactEmail    string `json:"contactEmail"`
	ContactQQ       string `json:"contactQQ"`
	ContactTelegram string `json:"contactTelegram"`
	ContactPhone    string `json:"contactPhone"`
	SEOTitle        string `json:"seoTitle"`
	SEODescription  string `json:"seoDescription"`
	SEOKeywords     string `json:"seoKeywords"`
	Language        string `json:"language"`
	Timezone        string `json:"timezone"`
	Currency        string `json:"currency"`
	CurrencySymbol  string `json:"currencySymbol"`
	Revision        *int64 `json:"revision"`
}

// AssetMeta describes a stored site asset record in site_profile.
type AssetMeta struct {
	Kind    string
	Key     string
	MIME    string
	Digest  string
	Version string
}

// Profile combines public Settings with internal asset metadata (such as MIME)
// needed by server-side consumers like the mail renderer.
type Profile struct {
	Settings      Settings
	LogoLightMeta AssetMeta
	LogoDarkMeta  AssetMeta
	FaviconMeta   AssetMeta
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Defaults returns the default Settings used before installation or as fallback.
func Defaults() Settings {
	return Settings{
		Name:           DefaultName,
		Language:       DefaultLanguage,
		Timezone:       DefaultTimezone,
		Currency:       DefaultCurrency,
		CurrencySymbol: DefaultCurrencySymbol(DefaultCurrency),
		Revision:       1,
	}
}

// DefaultCurrencySymbol maps a settlement currency code to its default display symbol.
func DefaultCurrencySymbol(currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "", "CNY", "JPY":
		return "¥"
	case "USD":
		return "$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "HKD":
		return "HK$"
	case "TWD":
		return "NT$"
	case "SGD":
		return "S$"
	case "KRW":
		return "₩"
	default:
		return strings.ToUpper(strings.TrimSpace(currency))
	}
}

// ValidAssetKind reports whether kind is one of the allowed site asset slots.
func ValidAssetKind(kind string) bool {
	switch kind {
	case KindLogoLight, KindLogoDark, KindFavicon:
		return true
	default:
		return false
	}
}

// AssetURL builds the server-generated public URL for a configured asset.
func AssetURL(kind, version string) string {
	if !ValidAssetKind(kind) || version == "" {
		return ""
	}
	return "/site-assets/" + kind + "?v=" + version
}

func newAssetVersion() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

const selectProfileSQL = `SELECT
 p.name, p.subtitle, p.description,
 p.logo_light_key, p.logo_light_mime, p.logo_light_digest, p.logo_light_version,
 p.logo_dark_key, p.logo_dark_mime, p.logo_dark_digest, p.logo_dark_version,
 p.favicon_key, p.favicon_mime, p.favicon_digest, p.favicon_version,
 p.footer, p.icp,
 p.contact_email, p.contact_qq, p.contact_telegram, p.contact_phone,
 p.seo_title, p.seo_description, p.seo_keywords,
 p.language, p.timezone, p.currency_symbol, p.revision,
 coalesce((SELECT value FROM site_settings WHERE key='currency'), 'CNY')
 FROM site_profile p WHERE p.singleton`

func scanProfile(row *sql.Row) (Profile, error) {
	var prof Profile
	var s Settings
	var rawSymbol string
	prof.LogoLightMeta.Kind = KindLogoLight
	prof.LogoDarkMeta.Kind = KindLogoDark
	prof.FaviconMeta.Kind = KindFavicon
	err := row.Scan(
		&s.Name, &s.Subtitle, &s.Description,
		&prof.LogoLightMeta.Key, &prof.LogoLightMeta.MIME, &prof.LogoLightMeta.Digest, &prof.LogoLightMeta.Version,
		&prof.LogoDarkMeta.Key, &prof.LogoDarkMeta.MIME, &prof.LogoDarkMeta.Digest, &prof.LogoDarkMeta.Version,
		&prof.FaviconMeta.Key, &prof.FaviconMeta.MIME, &prof.FaviconMeta.Digest, &prof.FaviconMeta.Version,
		&s.Footer, &s.ICP,
		&s.ContactEmail, &s.ContactQQ, &s.ContactTelegram, &s.ContactPhone,
		&s.SEOTitle, &s.SEODescription, &s.SEOKeywords,
		&s.Language, &s.Timezone, &rawSymbol, &s.Revision,
		&s.Currency,
	)
	if err != nil {
		return Profile{}, err
	}
	if strings.TrimSpace(s.Name) == "" {
		s.Name = DefaultName
	}
	if s.Language != "zh-CN" && s.Language != "zh-TW" {
		s.Language = DefaultLanguage
	}
	if strings.TrimSpace(s.Timezone) == "" {
		s.Timezone = DefaultTimezone
	}
	if strings.TrimSpace(s.Currency) == "" {
		s.Currency = DefaultCurrency
	}
	if strings.TrimSpace(rawSymbol) == "" {
		s.CurrencySymbol = DefaultCurrencySymbol(s.Currency)
	} else {
		s.CurrencySymbol = rawSymbol
	}
	if prof.LogoLightMeta.Key != "" && prof.LogoLightMeta.Version != "" {
		s.LogoLight = AssetURL(KindLogoLight, prof.LogoLightMeta.Version)
	}
	if prof.LogoDarkMeta.Key != "" && prof.LogoDarkMeta.Version != "" {
		s.LogoDark = AssetURL(KindLogoDark, prof.LogoDarkMeta.Version)
	}
	if prof.FaviconMeta.Key != "" && prof.FaviconMeta.Version != "" {
		s.Favicon = AssetURL(KindFavicon, prof.FaviconMeta.Version)
	}
	prof.Settings = s
	return prof, nil
}

// Get loads the current public Settings from the database.
func Get(ctx context.Context, q queryer) (Settings, error) {
	prof, err := GetProfile(ctx, q)
	if err != nil {
		return Settings{}, err
	}
	return prof.Settings, nil
}

// GetProfile loads Settings together with internal asset metadata.
func GetProfile(ctx context.Context, q queryer) (Profile, error) {
	return scanProfile(q.QueryRowContext(ctx, selectProfileSQL))
}

func validateSingleLine(raw string, maxRunes int, code string) (string, error) {
	s := strings.TrimSpace(raw)
	if utf8.RuneCountInString(s) > maxRunes || strings.IndexFunc(s, unicode.IsControl) != -1 {
		return "", access.Problem{Status: http.StatusUnprocessableEntity, Code: code}
	}
	return s, nil
}

func validateMultiline(raw string, maxRunes int, code string) (string, error) {
	s := strings.ReplaceAll(raw, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		return "", access.Problem{Status: http.StatusUnprocessableEntity, Code: code}
	}
	for _, r := range s {
		if r != '\n' && unicode.IsControl(r) {
			return "", access.Problem{Status: http.StatusUnprocessableEntity, Code: code}
		}
	}
	return s, nil
}

func validateCompactMeta(raw string, maxRunes int, code string) (string, error) {
	s := strings.ReplaceAll(raw, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes || strings.IndexFunc(s, unicode.IsControl) != -1 {
		return "", access.Problem{Status: http.StatusUnprocessableEntity, Code: code}
	}
	return s, nil
}

type cleanUpdate struct {
	Name            string
	Subtitle        string
	Description     string
	Footer          string
	ICP             string
	ContactEmail    string
	ContactQQ       string
	ContactTelegram string
	ContactPhone    string
	SEOTitle        string
	SEODescription  string
	SEOKeywords     string
	Language        string
	Timezone        string
	CurrencySymbol  string
}

// ValidateUpdate validates and normalizes writable site settings fields.
func ValidateUpdate(in UpdateInput) (cleanUpdate, error) {
	var out cleanUpdate
	var err error

	if out.Name, err = validateSingleLine(in.Name, 80, "bad_name"); err != nil {
		return cleanUpdate{}, err
	}
	if out.Name == "" {
		out.Name = DefaultName
	}
	if out.Subtitle, err = validateSingleLine(in.Subtitle, 160, "bad_subtitle"); err != nil {
		return cleanUpdate{}, err
	}
	if out.Description, err = validateMultiline(in.Description, 500, "bad_description"); err != nil {
		return cleanUpdate{}, err
	}
	if out.Footer, err = validateMultiline(in.Footer, 500, "bad_footer"); err != nil {
		return cleanUpdate{}, err
	}
	if out.ICP, err = validateSingleLine(in.ICP, 120, "bad_icp"); err != nil {
		return cleanUpdate{}, err
	}
	email := strings.TrimSpace(in.ContactEmail)
	if email != "" {
		norm, err := identity.Email(email)
		if err != nil {
			return cleanUpdate{}, access.Problem{Status: http.StatusUnprocessableEntity, Code: "bad_contact_email"}
		}
		out.ContactEmail = norm
	}
	if out.ContactQQ, err = validateSingleLine(in.ContactQQ, 64, "bad_contact_qq"); err != nil {
		return cleanUpdate{}, err
	}
	if out.ContactTelegram, err = validateSingleLine(in.ContactTelegram, 120, "bad_contact_telegram"); err != nil {
		return cleanUpdate{}, err
	}
	lowerTG := strings.ToLower(out.ContactTelegram)
	if strings.HasPrefix(lowerTG, "javascript:") || strings.HasPrefix(lowerTG, "vbscript:") || strings.HasPrefix(lowerTG, "data:") {
		return cleanUpdate{}, access.Problem{Status: http.StatusUnprocessableEntity, Code: "bad_contact_telegram"}
	}
	if out.ContactPhone, err = validateSingleLine(in.ContactPhone, 64, "bad_contact_phone"); err != nil {
		return cleanUpdate{}, err
	}
	if out.SEOTitle, err = validateSingleLine(in.SEOTitle, 120, "bad_seo_title"); err != nil {
		return cleanUpdate{}, err
	}
	if out.SEODescription, err = validateCompactMeta(in.SEODescription, 300, "bad_seo_description"); err != nil {
		return cleanUpdate{}, err
	}
	if out.SEOKeywords, err = validateCompactMeta(in.SEOKeywords, 300, "bad_seo_keywords"); err != nil {
		return cleanUpdate{}, err
	}

	lang := strings.TrimSpace(in.Language)
	if lang == "" {
		lang = DefaultLanguage
	}
	if lang != "zh-CN" && lang != "zh-TW" {
		return cleanUpdate{}, access.Problem{Status: http.StatusUnprocessableEntity, Code: "bad_language"}
	}
	out.Language = lang

	tz := strings.TrimSpace(in.Timezone)
	if tz == "" || tz == "Local" || len(tz) > 64 || strings.IndexFunc(tz, unicode.IsControl) != -1 {
		return cleanUpdate{}, access.Problem{Status: http.StatusUnprocessableEntity, Code: "bad_timezone"}
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return cleanUpdate{}, access.Problem{Status: http.StatusUnprocessableEntity, Code: "bad_timezone"}
	}
	out.Timezone = tz

	if out.CurrencySymbol, err = validateSingleLine(in.CurrencySymbol, 16, "bad_currency_symbol"); err != nil {
		return cleanUpdate{}, err
	}
	return out, nil
}

// UpdateTx validates and atomically updates writable site settings inside tx.
// When in.Revision is non-nil and mismatches the current row, it returns 409 conflict.
func UpdateTx(ctx context.Context, tx *sql.Tx, in UpdateInput) (Settings, []string, error) {
	clean, err := ValidateUpdate(in)
	if err != nil {
		return Settings{}, nil, err
	}

	cur, err := scanProfile(tx.QueryRowContext(ctx, selectProfileSQL+" FOR UPDATE"))
	if err != nil {
		return Settings{}, nil, err
	}
	if in.Revision != nil && *in.Revision != cur.Settings.Revision {
		return Settings{}, nil, access.Problem{Status: http.StatusConflict, Code: "conflict"}
	}

	// If the caller explicitly submitted the default symbol (or empty), normalize storage cleanly.
	storeSymbol := clean.CurrencySymbol
	changed := diffFields(cur.Settings, clean)

	_, err = tx.ExecContext(ctx, `UPDATE site_profile SET
 name=$1, subtitle=$2, description=$3,
 footer=$4, icp=$5,
 contact_email=$6, contact_qq=$7, contact_telegram=$8, contact_phone=$9,
 seo_title=$10, seo_description=$11, seo_keywords=$12,
 language=$13, timezone=$14, currency_symbol=$15,
 revision=revision+1, updated_at=now()
 WHERE singleton`,
		clean.Name, clean.Subtitle, clean.Description,
		clean.Footer, clean.ICP,
		clean.ContactEmail, clean.ContactQQ, clean.ContactTelegram, clean.ContactPhone,
		clean.SEOTitle, clean.SEODescription, clean.SEOKeywords,
		clean.Language, clean.Timezone, storeSymbol,
	)
	if err != nil {
		return Settings{}, nil, err
	}
	updated, err := Get(ctx, tx)
	if err != nil {
		return Settings{}, nil, err
	}
	return updated, changed, nil
}

func diffFields(cur Settings, next cleanUpdate) []string {
	var changed []string
	check := func(field, a, b string) {
		if a != b {
			changed = append(changed, field)
		}
	}
	check("name", cur.Name, next.Name)
	check("subtitle", cur.Subtitle, next.Subtitle)
	check("description", cur.Description, next.Description)
	check("footer", cur.Footer, next.Footer)
	check("icp", cur.ICP, next.ICP)
	check("contactEmail", cur.ContactEmail, next.ContactEmail)
	check("contactQQ", cur.ContactQQ, next.ContactQQ)
	check("contactTelegram", cur.ContactTelegram, next.ContactTelegram)
	check("contactPhone", cur.ContactPhone, next.ContactPhone)
	check("seoTitle", cur.SEOTitle, next.SEOTitle)
	check("seoDescription", cur.SEODescription, next.SEODescription)
	check("seoKeywords", cur.SEOKeywords, next.SEOKeywords)
	check("language", cur.Language, next.Language)
	check("timezone", cur.Timezone, next.Timezone)
	effectiveNextSymbol := next.CurrencySymbol
	if effectiveNextSymbol == "" {
		effectiveNextSymbol = DefaultCurrencySymbol(cur.Currency)
	}
	check("currencySymbol", cur.CurrencySymbol, effectiveNextSymbol)
	return changed
}

func assetColumns(kind string) (keyCol, mimeCol, digestCol, verCol string, ok bool) {
	switch kind {
	case KindLogoLight:
		return "logo_light_key", "logo_light_mime", "logo_light_digest", "logo_light_version", true
	case KindLogoDark:
		return "logo_dark_key", "logo_dark_mime", "logo_dark_digest", "logo_dark_version", true
	case KindFavicon:
		return "favicon_key", "favicon_mime", "favicon_digest", "favicon_version", true
	default:
		return "", "", "", "", false
	}
}

// GetAsset returns the stored metadata for a single asset slot.
func GetAsset(ctx context.Context, q queryer, kind string) (AssetMeta, error) {
	keyCol, mimeCol, digestCol, verCol, ok := assetColumns(kind)
	if !ok {
		return AssetMeta{}, access.Problem{Status: http.StatusNotFound, Code: "not_found"}
	}
	meta := AssetMeta{Kind: kind}
	err := q.QueryRowContext(ctx, "SELECT "+keyCol+","+mimeCol+","+digestCol+","+verCol+" FROM site_profile WHERE singleton").
		Scan(&meta.Key, &meta.MIME, &meta.Digest, &meta.Version)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AssetMeta{}, access.Problem{Status: http.StatusNotFound, Code: "not_found"}
		}
		return AssetMeta{}, err
	}
	if meta.Key == "" || meta.MIME == "" || meta.Version == "" {
		return AssetMeta{}, access.Problem{Status: http.StatusNotFound, Code: "not_found"}
	}
	return meta, nil
}

// SetAssetTx updates one asset slot inside tx and returns the updated Settings
// along with the previously active storage key (for post-commit cleanup).
func SetAssetTx(ctx context.Context, tx *sql.Tx, kind, storageKey, mimeType, digestHex string) (Settings, string, error) {
	keyCol, mimeCol, digestCol, verCol, ok := assetColumns(kind)
	if !ok {
		return Settings{}, "", access.Problem{Status: http.StatusBadRequest, Code: "invalid_asset_kind"}
	}
	var oldKey string
	if err := tx.QueryRowContext(ctx, "SELECT "+keyCol+" FROM site_profile WHERE singleton FOR UPDATE").Scan(&oldKey); err != nil {
		return Settings{}, "", err
	}
	version, err := newAssetVersion()
	if err != nil {
		return Settings{}, "", err
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE site_profile SET "+keyCol+"=$1, "+mimeCol+"=$2, "+digestCol+"=$3, "+verCol+"=$4, revision=revision+1, updated_at=now() WHERE singleton",
		storageKey, mimeType, digestHex, version,
	)
	if err != nil {
		return Settings{}, "", err
	}
	updated, err := Get(ctx, tx)
	if err != nil {
		return Settings{}, "", err
	}
	return updated, oldKey, nil
}

// ClearAssetTx resets one asset slot to default inside tx and returns the updated
// Settings along with the previously active storage key (for post-commit cleanup).
func ClearAssetTx(ctx context.Context, tx *sql.Tx, kind string) (Settings, string, error) {
	keyCol, mimeCol, digestCol, verCol, ok := assetColumns(kind)
	if !ok {
		return Settings{}, "", access.Problem{Status: http.StatusBadRequest, Code: "invalid_asset_kind"}
	}
	var oldKey string
	if err := tx.QueryRowContext(ctx, "SELECT "+keyCol+" FROM site_profile WHERE singleton FOR UPDATE").Scan(&oldKey); err != nil {
		return Settings{}, "", err
	}
	_, err := tx.ExecContext(ctx,
		"UPDATE site_profile SET "+keyCol+"='', "+mimeCol+"='', "+digestCol+"='', "+verCol+"='', revision=revision+1, updated_at=now() WHERE singleton",
	)
	if err != nil {
		return Settings{}, "", err
	}
	updated, err := Get(ctx, tx)
	if err != nil {
		return Settings{}, "", err
	}
	return updated, oldKey, nil
}
