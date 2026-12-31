package httpapi

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ds-panel/internal/access"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/mail"
	"ds-panel/internal/site"
)

const (
	adminPagePrefix        = "/admin"
	publicSitePath         = "/api/v1/site"
	publicSiteAssetsPrefix = "/site-assets/"
	adminSiteSettingsPath  = "/api/v1/admin/site-settings"
)

func adminPagePath(suffix string) string {
	return adminPagePrefix + "/" + strings.TrimPrefix(suffix, "/")
}

var (
	adminSiteSettingsPage = adminPagePath("settings")
	assetVersionPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func writeSiteProblem(w http.ResponseWriter, err error) {
	var prob access.Problem
	if errors.As(err, &prob) {
		reject(w, prob.Status, prob.Code)
		return
	}
	reject(w, http.StatusServiceUnavailable, "unavailable")
}

func parseAssetVersionQuery(rawQuery string) (string, bool) {
	if rawQuery == "" {
		return "", true
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", false
	}
	for k, list := range values {
		if k != "v" || len(list) != 1 || !assetVersionPattern.MatchString(list[0]) {
			return "", false
		}
	}
	return values.Get("v"), true
}

func parseMailPreviewTemplate(rawQuery string) (string, int, string) {
	if rawQuery == "" {
		return mail.TemplateWelcome, 0, ""
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", http.StatusBadRequest, "invalid_filter"
	}
	for k, list := range values {
		if k != "template" || len(list) != 1 || len(list[0]) > 64 || strings.ContainsRune(list[0], 0) {
			return "", http.StatusBadRequest, "invalid_filter"
		}
	}
	canon, ok := mail.NormalizeTemplate(values.Get("template"))
	if !ok {
		return "", http.StatusUnprocessableEntity, "invalid_template"
	}
	return canon, 0, ""
}

func (a *auth) requestOriginForMail(r *http.Request, fallback string) string {
	if r.Host != "" {
		scheme := "http"
		if a.access.isHTTPSRequest(r) {
			scheme = "https"
		}
		return scheme + "://" + r.Host
	}
	return fallback
}

func (a *auth) serveSiteAsset(w http.ResponseWriter, r *http.Request, run *install.Runtime) {
	kind := strings.TrimPrefix(r.URL.Path, publicSiteAssetsPrefix)
	if !site.ValidAssetKind(kind) {
		reject(w, http.StatusNotFound, "not_found")
		return
	}
	reqVersion, ok := parseAssetVersionQuery(r.URL.RawQuery)
	if !ok {
		reject(w, http.StatusBadRequest, "invalid_filter")
		return
	}
	meta, err := site.GetAsset(r.Context(), run.DB, kind)
	if err != nil {
		writeSiteProblem(w, err)
		return
	}
	data, err := site.NewAssetStore(run.DataDir).Read(meta.Key, meta.Digest)
	if err != nil {
		reject(w, http.StatusNotFound, "not_found")
		return
	}
	w.Header().Set("Content-Type", meta.MIME)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	if reqVersion != "" && reqVersion == meta.Version {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (a *auth) siteSettings(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	path := r.URL.Path
	ctx := r.Context()

	// Public endpoint: GET /api/v1/site
	if path == publicSitePath {
		if r.Method != http.MethodGet {
			reject(w, http.StatusNotFound, "not_found")
			return true
		}
		if r.URL.RawQuery != "" {
			reject(w, http.StatusBadRequest, "invalid_filter")
			return true
		}
		settings, err := site.Get(ctx, run.DB)
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, http.StatusOK, settings)
		return true
	}

	if path != adminSiteSettingsPath && !strings.HasPrefix(path, adminSiteSettingsPath+"/") {
		return false
	}

	// Admin settings collection:
	//   GET /api/v1/admin/site-settings
	//   PUT /api/v1/admin/site-settings
	if path == adminSiteSettingsPath {
		switch r.Method {
		case http.MethodGet:
			if r.URL.RawQuery != "" {
				reject(w, http.StatusBadRequest, "invalid_filter")
				return true
			}
			var settings site.Settings
			out, err := identity.Authorized(ctx, run.DB, token, "site.settings.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
				s, err := site.Get(ctx, tx)
				if err != nil {
					return nil, "site_settings", err
				}
				settings = s
				return payload{}, "site_settings", nil
			})
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return true
			}
			if out.Status == http.StatusOK {
				respond(w, http.StatusOK, settings)
				return true
			}
			respond(w, out.Status, out.Body)
			return true

		case http.MethodPut:
			var in site.UpdateInput
			if !decode(w, r, &in, 32<<10) {
				return true
			}
			var saved site.Settings
			out, err := identity.Audited(ctx, run.DB, token, "site.settings_update", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
				updated, changed, err := site.UpdateTx(ctx, tx, in)
				if err != nil {
					return nil, "site_settings", err
				}
				saved = updated
				audit.Metadata["revision"] = updated.Revision
				audit.Metadata["language"] = updated.Language
				audit.Metadata["timezone"] = updated.Timezone
				audit.Metadata["changedFields"] = changed
				return payload{}, "site_settings", nil
			})
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return true
			}
			if out.Status == http.StatusOK {
				respond(w, http.StatusOK, saved)
				return true
			}
			respond(w, out.Status, out.Body)
			return true

		default:
			reject(w, http.StatusNotFound, "not_found")
			return true
		}
	}

	// Mail template preview:
	//   GET /api/v1/admin/site-settings/mail-preview?template=welcome
	if path == adminSiteSettingsPath+"/mail-preview" {
		if r.Method != http.MethodGet {
			reject(w, http.StatusNotFound, "not_found")
			return true
		}
		tplName, errStatus, errCode := parseMailPreviewTemplate(r.URL.RawQuery)
		if errStatus != 0 {
			reject(w, errStatus, errCode)
			return true
		}
		var msg mail.Message
		out, err := identity.Authorized(ctx, run.DB, token, "site.mail_preview.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
			prof, err := site.GetProfile(ctx, tx)
			if err != nil {
				return nil, "site_settings", err
			}
			mctx := mail.SiteContext{
				Settings:  prof.Settings,
				Origin:    a.requestOriginForMail(r, run.Settings.Origin),
				LogoIsSVG: prof.LogoLightMeta.MIME == "image/svg+xml",
			}
			rendered, err := mail.Render(tplName, mctx, mail.PreviewData(tplName, mctx, time.Now().UTC()))
			if err != nil {
				return nil, "site_settings", access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_template"}
			}
			msg = rendered
			return payload{}, "site_settings", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			respond(w, http.StatusOK, msg)
			return true
		}
		respond(w, out.Status, out.Body)
		return true
	}

	// Asset routes:
	//   POST   /api/v1/admin/site-settings/assets/{kind}
	//   DELETE /api/v1/admin/site-settings/assets/{kind}
	const assetsPrefix = adminSiteSettingsPath + "/assets/"
	if !strings.HasPrefix(path, assetsPrefix) {
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
	kind := strings.TrimPrefix(path, assetsPrefix)
	if kind == "" || strings.Contains(kind, "/") {
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
	if !site.ValidAssetKind(kind) {
		reject(w, http.StatusBadRequest, "invalid_asset_kind")
		return true
	}

	switch r.Method {
	case http.MethodPost:
		// Check session and permission before parsing potentially large multipart uploads.
		account, err := identity.Session(ctx, run.DB, token)
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if account.ID == "" {
			reject(w, http.StatusUnauthorized, "session_required")
			return true
		}
		if !account.Has("site.manage") {
			out, err := identity.Audited(ctx, run.DB, token, "site.asset_upload", "site.manage", false, func(_ *sql.Tx, _ access.Account, _ identity.Audit) (payload, string, error) {
				return nil, "site_settings", access.Problem{Status: http.StatusForbidden, Code: "forbidden"}
			})
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return true
			}
			respond(w, out.Status, out.Body)
			return true
		}

		r.Body = http.MaxBytesReader(w, r.Body, site.MaxAssetBytes+64*1024)
		if err := r.ParseMultipartForm(site.MaxAssetBytes + 32*1024); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				reject(w, http.StatusRequestEntityTooLarge, "asset_too_large")
				return true
			}
			reject(w, http.StatusBadRequest, "invalid_asset")
			return true
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		file, header, err := r.FormFile("file")
		if err != nil || header == nil {
			reject(w, http.StatusBadRequest, "invalid_asset")
			return true
		}
		defer file.Close()
		raw, err := io.ReadAll(io.LimitReader(file, site.MaxAssetBytes+1))
		if err != nil {
			reject(w, http.StatusBadRequest, "invalid_asset")
			return true
		}
		if len(raw) > site.MaxAssetBytes {
			reject(w, http.StatusRequestEntityTooLarge, "asset_too_large")
			return true
		}
		validated, err := site.ValidateAndSanitizeAsset(raw)
		if err != nil {
			writeSiteProblem(w, err)
			return true
		}

		store := site.NewAssetStore(run.DataDir)
		var saved site.Settings
		var newKey, oldKey string
		out, err := identity.Audited(ctx, run.DB, token, "site.asset_upload", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			key, saveErr := store.Save(validated.Data)
			if saveErr != nil {
				return nil, "site_settings", saveErr
			}
			newKey = key
			updated, prevKey, dbErr := site.SetAssetTx(ctx, tx, kind, key, validated.MIME, validated.Digest)
			if dbErr != nil {
				return nil, "site_settings", dbErr
			}
			saved = updated
			oldKey = prevKey
			audit.Metadata["kind"] = kind
			audit.Metadata["mime"] = validated.MIME
			audit.Metadata["size"] = len(validated.Data)
			audit.Metadata["revision"] = updated.Revision
			return payload{}, "site_settings", nil
		})
		if err != nil {
			if newKey != "" {
				store.DeleteBestEffort(newKey)
			}
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status != http.StatusOK {
			if newKey != "" {
				store.DeleteBestEffort(newKey)
			}
			respond(w, out.Status, out.Body)
			return true
		}
		if oldKey != "" && oldKey != newKey {
			store.DeleteBestEffort(oldKey)
		}
		respond(w, http.StatusOK, saved)
		return true

	case http.MethodDelete:
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		store := site.NewAssetStore(run.DataDir)
		var saved site.Settings
		var oldKey string
		out, err := identity.Audited(ctx, run.DB, token, "site.asset_delete", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			updated, prevKey, dbErr := site.ClearAssetTx(ctx, tx, kind)
			if dbErr != nil {
				return nil, "site_settings", dbErr
			}
			saved = updated
			oldKey = prevKey
			audit.Metadata["kind"] = kind
			audit.Metadata["removed"] = prevKey != ""
			audit.Metadata["revision"] = updated.Revision
			return payload{}, "site_settings", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status != http.StatusOK {
			respond(w, out.Status, out.Body)
			return true
		}
		if oldKey != "" {
			store.DeleteBestEffort(oldKey)
		}
		respond(w, http.StatusOK, saved)
		return true

	default:
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
}
