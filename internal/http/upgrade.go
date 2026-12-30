package httpapi

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"ds-panel/internal/access"
	"ds-panel/internal/identity"
	"ds-panel/internal/install"
	"ds-panel/internal/platform"
	"ds-panel/internal/upgrade"
)

const adminUpgradePrefix = "/api/v1/admin/upgrade"

func mapUpgradeProblem(err error) access.Problem {
	switch {
	case errors.Is(err, upgrade.ErrUpgradeInProgress):
		return access.Problem{Status: http.StatusConflict, Code: "upgrade_in_progress"}
	case errors.Is(err, upgrade.ErrCheckDisabled):
		return access.Problem{Status: http.StatusConflict, Code: "upgrade_check_disabled"}
	case errors.Is(err, upgrade.ErrRateLimited):
		return access.Problem{Status: http.StatusTooManyRequests, Code: "upgrade_rate_limited"}
	case errors.Is(err, upgrade.ErrSourceUnavailable):
		return access.Problem{Status: http.StatusBadGateway, Code: "upgrade_source_unavailable"}
	case errors.Is(err, upgrade.ErrReleaseNotFound):
		return access.Problem{Status: http.StatusNotFound, Code: "release_not_found"}
	case errors.Is(err, upgrade.ErrAssetNotFound):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "asset_not_found"}
	case errors.Is(err, upgrade.ErrInvalidVersion):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_version"}
	case errors.Is(err, upgrade.ErrAlreadyInstalled):
		return access.Problem{Status: http.StatusConflict, Code: "already_installed"}
	case errors.Is(err, upgrade.ErrDowngradeNotAllowed):
		return access.Problem{Status: http.StatusConflict, Code: "downgrade_not_allowed"}
	case errors.Is(err, upgrade.ErrNoTrustedPublicKey):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "no_trusted_public_key"}
	case errors.Is(err, upgrade.ErrInvalidPublicKey):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_public_key"}
	case errors.Is(err, upgrade.ErrSignatureInvalid):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "upgrade_signature_invalid"}
	case errors.Is(err, upgrade.ErrChecksumMismatch):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "upgrade_checksum_mismatch"}
	case errors.Is(err, upgrade.ErrBackupKeyRequired):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "backup_key_required"}
	case errors.Is(err, upgrade.ErrDockerDeployment):
		return access.Problem{Status: http.StatusConflict, Code: "docker_deployment"}
	case errors.Is(err, upgrade.ErrBinaryDirReadOnly):
		return access.Problem{Status: http.StatusConflict, Code: "binary_dir_readonly"}
	case errors.Is(err, upgrade.ErrRestorePaused):
		return access.Problem{Status: http.StatusConflict, Code: "restore_paused"}
	case errors.Is(err, upgrade.ErrNoRollbackTarget):
		return access.Problem{Status: http.StatusConflict, Code: "no_rollback_target"}
	case errors.Is(err, upgrade.ErrSchemaRollback):
		return access.Problem{Status: http.StatusConflict, Code: "schema_incompatible_rollback"}
	case errors.Is(err, upgrade.ErrInvalidSettings):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_upgrade_settings"}
	case errors.Is(err, platform.ErrSSRFBlocked):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "endpoint_ssrf_blocked"}
	case errors.Is(err, platform.ErrLocalForbidden):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "local_endpoint_forbidden"}
	case errors.Is(err, platform.ErrEndpointUnauthorized):
		return access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_upgrade_settings"}
	default:
		return access.Problem{Status: http.StatusInternalServerError, Code: "upgrade_failed"}
	}
}

func (a *auth) upgrade(w http.ResponseWriter, r *http.Request, run *install.Runtime, token string) bool {
	path := r.URL.Path
	if path != adminUpgradePrefix && !strings.HasPrefix(path, adminUpgradePrefix+"/") {
		return false
	}
	ctx := r.Context()
	mgr := a.upgradeMgr

	switch {
	case path == adminUpgradePrefix && r.Method == http.MethodGet:
		if r.URL.RawQuery != "" {
			reject(w, http.StatusBadRequest, "invalid_filter")
			return true
		}
		checkRes := upgrade.CheckResult{Releases: []upgrade.ReleaseInfo{}}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.overview.read", "site.manage", false, func(_ *sql.Tx, _ access.Account, _ identity.Audit) (payload, string, error) {
			checkRes, _ = mgr.Check(ctx, false)
			return payload{
				"current":  mgr.CurrentBuildInfo(),
				"runtime":  mgr.RuntimeInfo(),
				"settings": mgr.LoadSettings(),
				"check":    checkRes,
				"status":   mgr.LoadStatus(),
				"history":  mgr.LoadHistory(),
			}, "upgrade", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case path == adminUpgradePrefix+"/status" && r.Method == http.MethodGet:
		if r.URL.RawQuery != "" {
			reject(w, http.StatusBadRequest, "invalid_filter")
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.status.read", "site.manage", false, func(_ *sql.Tx, _ access.Account, _ identity.Audit) (payload, string, error) {
			return payload{
				"current": mgr.CurrentBuildInfo(),
				"runtime": mgr.RuntimeInfo(),
				"status":  mgr.LoadStatus(),
				"history": mgr.LoadHistory(),
			}, "upgrade", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case path == adminUpgradePrefix+"/check" && r.Method == http.MethodPost:
		if !decodeOptionalEmpty(w, r) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.check", "site.manage", false, func(_ *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			res, checkErr := mgr.Check(ctx, true)
			audit.Metadata["hasUpdate"] = res.HasUpdate
			if res.Latest != nil {
				audit.Metadata["latest"] = res.Latest.Tag
			}
			if checkErr != nil {
				return nil, "upgrade", mapUpgradeProblem(checkErr)
			}
			return payload{"check": res}, "upgrade", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case path == adminUpgradePrefix+"/settings" && r.Method == http.MethodPut:
		var in upgrade.Settings
		if !decode(w, r, &in, 16<<10) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.settings_update", "site.manage", false, func(_ *sql.Tx, _ access.Account, audit identity.Audit) (payload, string, error) {
			saved, saveErr := mgr.SaveSettings(in)
			if saveErr != nil {
				return nil, "upgrade_settings", mapUpgradeProblem(saveErr)
			}
			audit.Metadata["enabled"] = saved.Enabled
			audit.Metadata["channel"] = saved.Channel
			audit.Metadata["extraKeyCount"] = len(saved.ExtraPublicKeys)
			return payload{
				"settings": saved,
				"runtime":  mgr.RuntimeInfo(),
			}, "upgrade_settings", nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case path == adminUpgradePrefix+"/apply" && r.Method == http.MethodPost:
		var in struct {
			Version        string `json:"version"`
			AllowDowngrade bool   `json:"allowDowngrade"`
		}
		if !decode(w, r, &in, 4096) {
			return true
		}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.start", "site.manage", false, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			audit.Metadata["allowDowngrade"] = in.AllowDowngrade
			status, startErr := mgr.StartAsync(ctx, upgrade.ApplyRequest{
				TargetVersion:  in.Version,
				AllowDowngrade: in.AllowDowngrade,
				ActorID:        actor.ID,
				ActorEmail:     actor.Email,
			})
			if status != nil {
				audit.Metadata["jobId"] = status.ID
				audit.Metadata["fromVersion"] = status.FromVersion
				audit.Metadata["toVersion"] = status.ToVersion
			}
			if startErr != nil {
				return nil, "upgrade", mapUpgradeProblem(startErr)
			}
			return payload{"status": status}, status.ToVersion, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			respond(w, http.StatusAccepted, out.Body)
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	case path == adminUpgradePrefix+"/rollback" && r.Method == http.MethodPost:
		var in struct {
			Force bool `json:"force"`
		}
		if r.ContentLength != 0 {
			if !decode(w, r, &in, 1024) {
				return true
			}
		}
		out, err := identity.Audited(ctx, run.DB, token, "upgrade.rollback_start", "site.manage", false, func(_ *sql.Tx, actor access.Account, audit identity.Audit) (payload, string, error) {
			status, startErr := mgr.StartRollbackAsync(ctx, upgrade.RollbackRequest{
				Force:      in.Force,
				ActorID:    actor.ID,
				ActorEmail: actor.Email,
			})
			if status != nil {
				audit.Metadata["jobId"] = status.ID
				audit.Metadata["fromVersion"] = status.FromVersion
				audit.Metadata["toVersion"] = status.ToVersion
			}
			if startErr != nil {
				return nil, "upgrade", mapUpgradeProblem(startErr)
			}
			return payload{"status": status}, status.ToVersion, nil
		})
		if err != nil {
			reject(w, http.StatusServiceUnavailable, "unavailable")
			return true
		}
		if out.Status == http.StatusOK {
			respond(w, http.StatusAccepted, out.Body)
			return true
		}
		respond(w, out.Status, out.Body)
		return true

	default:
		reject(w, http.StatusNotFound, "not_found")
		return true
	}
}
