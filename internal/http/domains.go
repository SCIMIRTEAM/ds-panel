package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/catalog"
	"ds-panel/internal/domains"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
)

const adminDomainsPrefix = "/api/v1/admin/domains"

func decodeOptionalEmpty(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength == 0 {
		return true
	}
	var empty struct{}
	return decode(w, r, &empty, 64)
}

func (a *auth) domains(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	path := r.URL.Path
	if path != adminDomainsPrefix && !strings.HasPrefix(path, adminDomainsPrefix+"/") {
		return false
	}
	ctx := r.Context()

	// Exact collection routes:
	//   GET  /api/v1/admin/domains
	//   POST /api/v1/admin/domains
	if path == adminDomainsPrefix {
		switch r.Method {
		case http.MethodGet:
			if r.URL.RawQuery != "" {
				reject(w, http.StatusBadRequest, "invalid_filter")
				return true
			}
			out, err := identity.Authorized(ctx, run.DB, token, "domain.list.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
				list, err := domains.ListDomains(ctx, tx)
				if err != nil {
					return nil, "", err
				}
				settings, err := domains.GetSettings(ctx, tx)
				if err != nil {
					return nil, "", err
				}
				return payload{
					"domains":  list,
					"settings": settings,
				}, "", nil
			})
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return true
			}
			if out.Status == http.StatusOK {
				out.Body["runtime"] = a.domainMgr.RuntimeInfo(ctx)
			}
			respond(w, out.Status, out.Body)
			return true

		case http.MethodPost:
			var in struct {
				Host       string `json:"host"`
				SetPrimary bool   `json:"setPrimary"`
			}
			if !decode(w, r, &in, 4096) {
				return true
			}
			out, err := identity.Audited(ctx, run.DB, token, "domain.create", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
				dom, err := domains.CreateDomainTx(ctx, tx, in.Host, in.SetPrimary)
				if err != nil {
					return nil, "", err
				}
				audit.Metadata["host"] = dom.Host
				audit.Metadata["isPrimary"] = dom.IsPrimary
				return payload{"domain": dom}, dom.ID, nil
			})
			if err != nil {
				reject(w, http.StatusServiceUnavailable, "unavailable")
				return true
			}
			if out.Status == http.StatusOK {
				_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
				respond(w, http.StatusCreated, out.Body)
				return true
			}
			respond(w, out.Status, out.Body)
			return true

		default:
			reject(w, http.StatusNotFound, "not_found")
			return true
		}
	}

	// Settings route:
	//   PUT /api/v1/admin/domains/settings
	if path == adminDomainsPrefix+"/settings" {
		if r.Method != http.MethodPut {
			reject(w, http.StatusNotFound, "not_found")
			return true
		}
		var in domains.SettingsInput
		if !decode(w, r, &in, 8192) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "domain.settings_update", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			in.ACMEEmail = strings.TrimSpace(in.ACMEEmail)
			if in.ACMEEmail != "" {
				email, err := identity.Email(in.ACMEEmail)
				if err != nil {
					return nil, "domain_settings", access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_email"}
				}
				in.ACMEEmail = email
			}
			settings, err := domains.UpdateSettingsTx(ctx, tx, in)
			if err != nil {
				return nil, "domain_settings", err
			}
			audit.Metadata["acmeStaging"] = settings.ACMEStaging
			audit.Metadata["forceHttps"] = settings.ForceHTTPS
			audit.Metadata["redirectToPrimary"] = settings.RedirectToPrimary
			audit.Metadata["hstsEnabled"] = settings.HSTSEnabled
			audit.Metadata["hstsMaxAge"] = settings.HSTSMaxAge
			return payload{"settings": settings}, "domain_settings", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
		}
		respond(w, out.Status, out.Body)
		return true
	}

	// Per-domain routes:
	//   DELETE /api/v1/admin/domains/{id}
	//   POST   /api/v1/admin/domains/{id}/primary
	//   POST   /api/v1/admin/domains/{id}/check-dns
	//   POST   /api/v1/admin/domains/{id}/issue-cert
	//   POST   /api/v1/admin/domains/{id}/upload-cert
	rest := strings.TrimPrefix(path, adminDomainsPrefix+"/")
	parts := strings.Split(rest, "/")
	if len(parts) == 1 && r.Method == http.MethodDelete {
		id := parts[0]
		if !catalog.ValidID(id) {
			reject(w, http.StatusBadRequest, "invalid_domain_id")
			return true
		}
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "domain.delete", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			host, err := domains.DeleteDomainTx(ctx, tx, id)
			if err != nil {
				return nil, id, err
			}
			audit.Metadata["host"] = host
			return payload{"ok": true}, id, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
		}
		respond(w, out.Status, out.Body)
		return true
	}

	if len(parts) != 2 || r.Method != http.MethodPost {
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
	id, action := parts[0], parts[1]
	if !catalog.ValidID(id) {
		reject(w, http.StatusBadRequest, "invalid_domain_id")
		return true
	}

	switch action {
	case "primary":
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "domain.set_primary", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			dom, err := domains.SetPrimaryTx(ctx, tx, id)
			if err != nil {
				return nil, id, err
			}
			audit.Metadata["host"] = dom.Host
			return payload{"domain": dom}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
		}
		respond(w, out.Status, out.Body)
		return true

	case "check-dns":
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		var host string
		check, err := identity.Authorized(ctx, run.DB, token, "domain.dns_check.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
			dom, err := domains.GetDomain(ctx, tx, id)
			if err != nil {
				return nil, id, err
			}
			host = dom.Host
			return payload{}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if check.Status != http.StatusOK {
			respond(w, check.Status, check.Body)
			return true
		}

		res := a.domainMgr.CheckDNS(ctx, host)

		out, err := identity.Audited(ctx, run.DB, token, "domain.dns_check", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			dom, err := domains.SaveDNSResultTx(ctx, tx, id, res)
			if err != nil {
				return nil, id, err
			}
			audit.Metadata["host"] = dom.Host
			audit.Metadata["dnsStatus"] = res.Status
			return payload{"domain": dom}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
		}
		respond(w, out.Status, out.Body)
		return true

	case "issue-cert":
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		// Phase 1: authorize and enforce strict issuance guard before ACME I/O.
		check, err := identity.Authorized(ctx, run.DB, token, "domain.cert_issue.read", "site.manage", func(tx *sql.Tx, _ access.Account) (payload, string, error) {
			dom, err := domains.GetDomain(ctx, tx, id)
			if err != nil {
				return nil, id, err
			}
			if dom.DNSStatus != "ok" {
				return nil, dom.ID, access.Problem{Status: http.StatusUnprocessableEntity, Code: "dns_not_verified"}
			}
			return payload{}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if check.Status != http.StatusOK {
			respond(w, check.Status, check.Body)
			return true
		}

		// Phase 2: perform ACME order and challenge outside DB transactions.
		dom, issueErr := a.domainMgr.IssueCert(ctx, run.DB, run.Vault, id)

		// Phase 3: write immutable audit log without any private key material.
		out, err := identity.Audited(ctx, run.DB, token, "domain.cert_issue", "site.manage", false, func(_ *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			if dom.Host != "" {
				audit.Metadata["host"] = dom.Host
			}
			if dom.CertStatus != "" {
				audit.Metadata["certStatus"] = dom.CertStatus
			}
			if issueErr != nil {
				var prob access.Problem
				if errors.As(issueErr, &prob) {
					return nil, id, prob
				}
				return nil, id, access.Problem{Status: http.StatusBadGateway, Code: "cert_issue_failed"}
			}
			return payload{"domain": dom}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusBadGateway && dom.ID != "" {
			respond(w, http.StatusBadGateway, payload{"error": "cert_issue_failed", "domain": dom})
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case "upload-cert":
		var in struct {
			CertPEM string `json:"certPem"`
			KeyPEM  string `json:"keyPem"`
		}
		if !decode(w, r, &in, 256<<10) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "domain.cert_upload", "site.manage", false, func(tx *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			dom, err := a.domainMgr.UploadCustomCertTx(ctx, tx, run.Vault, id, in.CertPEM, in.KeyPEM)
			if err != nil {
				return nil, id, err
			}
			audit.Metadata["host"] = dom.Host
			audit.Metadata["certSource"] = "custom"
			audit.Metadata["certIssuer"] = dom.CertIssuer
			return payload{"domain": dom}, dom.ID, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			_ = a.domainMgr.Refresh(ctx, run.DB, run.Vault)
		}
		respond(w, out.Status, out.Body)
		return true

	default:
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
}
