package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/adminpath"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

const adminPathAPIEndpoint = "/api/v1/admin/admin-path"

var (
	indexAssetPattern    = regexp.MustCompile(`/assets/[A-Za-z0-9._-]+`)
	relativeAssetPattern = regexp.MustCompile(`\./([A-Za-z0-9._-]+\.(?:js|css|svg|woff2?))`)
)

// extractIndexAssets computes the transitive set of public/portal static assets
// referenced by index.html so that admin-only JS/CSS chunks are never exposed
// on /assets/ or during remote installation.
func extractIndexAssets(files fs.FS, index []byte) map[string]bool {
	allowed := map[string]bool{"/mode.js": true, "/mark.svg": true}
	if logos, err := fs.Glob(files, "assets/logo-*.svg"); err == nil {
		for _, name := range logos {
			allowed["/"+name] = true
		}
	}
	var queue []string
	enqueue := func(rel string) {
		webPath := "/" + rel
		if allowed[webPath] {
			return
		}
		if info, err := fs.Stat(files, rel); err != nil || info.IsDir() {
			return
		}
		allowed[webPath] = true
		if strings.HasSuffix(rel, ".js") || strings.HasSuffix(rel, ".css") {
			queue = append(queue, rel)
		}
	}
	for _, match := range indexAssetPattern.FindAll(index, -1) {
		enqueue(strings.TrimPrefix(string(match), "/"))
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		data, err := fs.ReadFile(files, cur)
		if err != nil {
			continue
		}
		for _, m := range relativeAssetPattern.FindAllSubmatch(data, -1) {
			enqueue("assets/" + string(m[1]))
		}
	}
	return allowed
}

func (a *auth) currentAdminPath(ctx context.Context, db *sql.DB) (string, error) {
	var val string
	err := db.QueryRowContext(ctx, "SELECT value FROM admin_path_setting").Scan(&val)
	if errors.Is(err, sql.ErrNoRows) || val == "" {
		return adminpath.Default, nil
	}
	if err != nil {
		return "", err
	}
	normalized, err := adminpath.Validate(val)
	if err != nil {
		return adminpath.Default, nil
	}
	return normalized, nil
}

func (a *auth) serveAdminAsset(w http.ResponseWriter, r *http.Request, adminPath string) bool {
	prefix := adminPath + "/assets/"
	if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, prefix) {
		return false
	}
	file := strings.TrimPrefix(r.URL.Path, prefix)
	if file == "" || strings.Contains(file, "/") || strings.Contains(file, "\\") || strings.Contains(file, "..") {
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
	rel := "assets/" + file
	info, err := fs.Stat(a.assetsFS, rel)
	if err != nil || info.IsDir() {
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
	http.ServeFileFS(w, r, a.assetsFS, rel)
	return true
}

var adminSubpathPermissions = map[string]string{
	"/overview":      "overview.read",
	"/orders":        "order.summary",
	"/ledger":        "ledger.reconcile",
	"/payments":      "refund.review",
	"/announcements": "content.manage",
	"/products":      "catalog.manage",
	"/upstreams":     "catalog.manage",
	"/plugins":       "extensions.manage",
	"/domains":       "site.manage",
	"/settings":      "site.manage",
	"/upgrade":       "site.manage",
	"/admin-path":    "site.manage",
}

func isAdminSubpath(sub string) bool {
	switch sub {
	case "", "/login", "/services", "/tickets":
		return true
	default:
		_, ok := adminSubpathPermissions[sub]
		return ok
	}
}

func firstAdminSubpath(account access.Account) (string, bool) {
	candidates := []struct {
		sub   string
		allow func(access.Account) bool
	}{
		{"/overview", func(a access.Account) bool { return a.Has("overview.read") }},
		{"", func(a access.Account) bool { return a.Has("users.read") }},
		{"/orders", func(a access.Account) bool { return a.Has("order.summary") }},
		{"/tickets", func(a access.Account) bool { return a.Has("ticket.reply") || a.Has("ticket.manage") }},
		{"/services", func(a access.Account) bool { return a.Has("delivery.read") || a.Has("refund.review") }},
		{"/products", func(a access.Account) bool { return a.Has("catalog.manage") }},
		{"/ledger", func(a access.Account) bool { return a.Has("ledger.reconcile") }},
		{"/payments", func(a access.Account) bool { return a.Has("refund.review") }},
		{"/announcements", func(a access.Account) bool { return a.Has("content.manage") }},
		{"/plugins", func(a access.Account) bool { return a.Has("extensions.manage") }},
		{"/domains", func(a access.Account) bool { return a.Has("site.manage") }},
	}
	for _, c := range candidates {
		if c.allow(account) {
			return c.sub, true
		}
	}
	return "", false
}

func (a *auth) renderAdminHTML(w http.ResponseWriter, adminPath, theme string) {
	html := bytes.Replace(a.adminIndex, []byte(`data-admin-path="/admin"`), []byte(`data-admin-path="`+adminPath+`"`), 1)
	html = bytes.ReplaceAll(html, []byte(`"/assets/`), []byte(`"`+adminPath+`/assets/`))
	if theme == "light" || theme == "dark" || theme == "system" {
		html = bytes.Replace(html, []byte("<html "), []byte(`<html data-account-mode="`+theme+`" `), 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(html)
}

func (a *auth) serveAdminPage(w http.ResponseWriter, r *http.Request, run *install.Runtime, token, adminPath, sub string) {
	ctx := r.Context()
	account, err := identity.Session(ctx, run.DB, token)
	if err != nil {
		reject(w, http.StatusServiceUnavailable, "unavailable")
		return
	}
	if account.ID == "" {
		a.renderAdminHTML(w, adminPath, "")
		return
	}
	if sub == "/login" {
		if dest, ok := firstAdminSubpath(account); ok {
			http.Redirect(w, r, adminPath+dest, http.StatusSeeOther)
			return
		}
		reject(w, http.StatusForbidden, "forbidden")
		return
	}
	switch sub {
	case "":
		if !account.Has("users.read") {
			if dest, ok := firstAdminSubpath(account); ok {
				http.Redirect(w, r, adminPath+dest, http.StatusSeeOther)
				return
			}
			_, err := identity.Run(ctx, run.DB, run.Vault, token, "admin.users.read", identity.Input{}, nil)
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return
			}
			reject(w, http.StatusForbidden, "forbidden")
			return
		}
	case "/services":
		if !account.Has("delivery.read") && !account.Has("refund.review") {
			reject(w, http.StatusForbidden, "forbidden")
			return
		}
	case "/tickets":
		if !account.Has("ticket.reply") && !account.Has("ticket.manage") {
			reject(w, http.StatusForbidden, "forbidden")
			return
		}
	default:
		if perm := adminSubpathPermissions[sub]; perm != "" && !account.Has(perm) {
			reject(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	a.renderAdminHTML(w, adminPath, account.Theme)
}

func (a *auth) adminPathAPI(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	if r.URL.Path != adminPathAPIEndpoint {
		return false
	}
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		if r.URL.RawQuery != "" {
			reject(w, http.StatusBadRequest, "invalid_filter")
			return true
		}
		out, err := identity.Authorized(ctx, run.DB, token, "admin.admin_path.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
			var current string
			err := tx.QueryRowContext(ctx, "SELECT value FROM admin_path_setting").Scan(&current)
			if errors.Is(err, sql.ErrNoRows) || current == "" {
				current = adminpath.Default
			} else if err != nil {
				return nil, "admin_path", err
			}
			return payload{"adminPath": current, "defaultPath": adminpath.Default}, "admin_path", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case http.MethodPut:
		var in struct {
			AdminPath string `json:"adminPath"`
		}
		if !decode(w, r, &in, 256) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "admin.admin_path.update", "site.manage", true, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			normalized, code := adminpath.ValidateCode(in.AdminPath)
			if code != "" {
				return nil, "admin_path", access.Problem{Status: http.StatusUnprocessableEntity, Code: code}
			}
			var prev string
			if err := tx.QueryRowContext(ctx, "SELECT value FROM admin_path_setting FOR UPDATE").Scan(&prev); err != nil {
				return nil, "admin_path", err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE admin_path_setting SET value=$1,revision=revision+1", normalized); err != nil {
				return nil, "admin_path", err
			}
			audit.Metadata["previous"] = prev
			audit.Metadata["path"] = normalized
			return payload{"adminPath": normalized}, "admin_path", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	default:
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
}
