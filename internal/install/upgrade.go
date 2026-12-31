package install

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"ds-panel/db/migrations"
	"github.com/lib/pq"
)

var ErrUpgrade = errors.New("DS-I401: check migration credentials, installation markers and migration history")

func applyIdentity(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Identity,
		"REVOKE ALL ON mfa_enrollments,mfa_recovery_codes,login_challenges,password_recoveries,registration_setting FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT,UPDATE,DELETE ON mfa_enrollments,password_recoveries TO " + role,
		"GRANT SELECT,INSERT,DELETE ON login_challenges,mfa_recovery_codes,user_roles TO " + role,
		"GRANT SELECT ON audit_logs TO " + role,
		"GRANT SELECT,UPDATE ON registration_setting TO " + role,
		"GRANT INSERT(email_norm,password_hash),UPDATE(password_hash,auth_version,display_name,mfa_secret,mfa_step,status) ON users TO " + role,
		"GRANT UPDATE(reauthenticated_at) ON sessions TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(2,$1)", digest([]byte(migrations.Identity)))
	return err
}

func applyCatalog(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Catalog,
		"REVOKE ALL ON products,product_prices,upstream_accounts,product_mappings,quotes,orders,order_items,idempotency_keys,payment_channels FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT ON products,product_prices,upstream_accounts,product_mappings,quotes,orders,order_items,idempotency_keys TO " + role,
		"GRANT UPDATE(sku,name,status,options_schema,purchase_limit,version) ON products TO " + role,
		"GRANT UPDATE(name,status,version) ON upstream_accounts TO " + role,
		"GRANT UPDATE(pay_state,delivery_state,version) ON orders TO " + role,
		"GRANT SELECT(status) ON payment_channels TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(3,$1)", digest([]byte(migrations.Catalog)))
	return err
}

func applyLedger(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Ledger,
		"REVOKE ALL ON accounts,ledger_control,ledger_transactions,ledger_entries,payments,refunds,outbox_events,event_deliveries,jobs,order_timeline,settlement_receipts,reconciliation_runs FROM PUBLIC, " + role,
		"GRANT SELECT ON accounts,ledger_control TO " + role,
		"GRANT SELECT,INSERT ON ledger_transactions,ledger_entries,payments,refunds,outbox_events,event_deliveries,jobs,order_timeline,settlement_receipts,reconciliation_runs TO " + role,
		"GRANT UPDATE(frozen) ON ledger_control TO " + role,
		"GRANT UPDATE(held_minor) ON accounts TO " + role,
		"GRANT UPDATE(state) ON payments TO " + role,
		"GRANT UPDATE(settled_payment_id) ON orders TO " + role,
		"GRANT UPDATE(status,run_at,lease_until,lease_token,attempts,last_error) ON jobs TO " + role,
		"GRANT UPDATE(state,attempts,confirmed_at) ON event_deliveries TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(4,$1)", digest([]byte(migrations.Ledger)))
	return err
}

func applyUpstream(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Upstream,
		"REVOKE ALL ON services,service_operations,service_operation_events,manual_interventions,service_sync_queue,mock_accounts,mock_instances,mock_operations FROM PUBLIC, " + role,
		"GRANT UPDATE(plugin_id,config,sync_minutes,updated_at) ON upstream_accounts TO " + role,
		"GRANT SELECT,INSERT ON services,service_operations,service_operation_events,manual_interventions TO " + role,
		"GRANT UPDATE(remote_id,status,last_trusted_status,raw_remote_status,suspend_reason,expires_at,remote_revision,observed_at,last_change_at,last_sync_at,next_sync_at,termination_intent_id,termination_reason,termination_requested_at,termination_requested_by,version,updated_at) ON services TO " + role,
		"GRANT UPDATE(remote_task_id,state,result_outcome,error_code,safe_message,result_digest,attempts,lookup_attempts,first_sent_at,next_check_at,lease_until,lease_token,completed_at,updated_at) ON service_operations TO " + role,
		"GRANT SELECT,INSERT,UPDATE,DELETE ON service_sync_queue TO " + role,
		"GRANT SELECT,INSERT,UPDATE ON mock_accounts,mock_instances,mock_operations TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(5,$1)", digest([]byte(migrations.Upstream)))
	return err
}

func applyPlugins(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Plugins,
		"REVOKE ALL ON trusted_keys,authorized_endpoints,plugins,plugin_versions,plugin_grants,plugin_settings,plugin_kv,plugin_kv_backups,plugin_events,plugin_event_deliveries,plugin_invocations FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT ON trusted_keys,plugin_versions,plugin_grants,plugin_settings,plugin_kv_backups,plugin_events,plugin_invocations TO " + role,
		"GRANT UPDATE(status,revoked_at,revoked_by,note) ON trusted_keys TO " + role,
		"GRANT SELECT,INSERT,UPDATE ON authorized_endpoints,plugins,plugin_event_deliveries TO " + role,
		"GRANT UPDATE(removed_at) ON plugin_versions TO " + role,
		"GRANT UPDATE(revoked_at,revoked_by) ON plugin_grants TO " + role,
		"GRANT SELECT,INSERT,UPDATE,DELETE ON plugin_kv,secrets TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(6,$1)", digest([]byte(migrations.Plugins)))
	return err
}

func applyPayments(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Payments,
		"REVOKE ALL ON payment_events,demo_payment_sessions,demo_payment_refunds FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT ON payment_channels,payment_events TO " + role,
		"GRANT UPDATE(name,status,secret_ref,secret_rotated_at,config,version,updated_at) ON payment_channels TO " + role,
		"GRANT UPDATE(provider_txn,amount_minor,currency,state,verified_at,txn_id,account_ref,checkout_url,remote_ref,expires_at,expected_amount_minor,expected_currency,anomaly_reason,anomaly_detail,last_error,updated_at) ON payments TO " + role,
		"GRANT UPDATE(state,txn_id,remote_ref,held_minor,last_error,note,completed_at,updated_at) ON refunds TO " + role,
		"GRANT SELECT,INSERT,UPDATE ON demo_payment_sessions,demo_payment_refunds TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(7,$1)", digest([]byte(migrations.Payments)))
	return err
}

func applyGenericRest(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.GenericRest,
		"GRANT UPDATE(endpoint_id,secret_ref,secret_rotated_at) ON upstream_accounts TO " + role,
		"GRANT UPDATE(allow_local,updated_at) ON authorized_endpoints TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(8,$1)", digest([]byte(migrations.GenericRest)))
	return err
}

func applySupportContent(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.SupportContent,
		"REVOKE ALL ON tickets,ticket_messages,attachments,announcements FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT ON tickets,ticket_messages,attachments,announcements TO " + role,
		"GRANT UPDATE(assignee_id,category,priority,subject,state,closed_at,closed_by,last_message_at,last_public_message_at,version,updated_at) ON tickets TO " + role,
		"GRANT UPDATE(title,body,audience,state,pinned,publish_at,expire_at,withdrawn_at,updated_by,version,updated_at) ON announcements TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(9,$1)", digest([]byte(migrations.SupportContent)))
	return err
}

func applyThemesMarket(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.ThemesMarket,
		"REVOKE ALL ON theme_bindings,market_settings,market_entries FROM PUBLIC, " + role,
		"GRANT SELECT ON theme_bindings,market_settings,market_entries TO " + role,
		"GRANT UPDATE(plugin_id) ON theme_bindings TO " + role,
		"GRANT UPDATE(mode,endpoint_id,catalog_key) ON market_settings TO " + role,
		"GRANT INSERT,UPDATE(key_id,revoked,entry,source,listed) ON market_entries TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(10,$1)", digest([]byte(migrations.ThemesMarket)))
	return err
}

func applyDomains(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.Domains,
		"REVOKE ALL ON site_domains,site_domain_settings,domain_certificates,acme_accounts FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT,UPDATE,DELETE ON site_domains,domain_certificates,acme_accounts TO " + role,
		"GRANT SELECT,UPDATE ON site_domain_settings TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(11,$1)", digest([]byte(migrations.Domains)))
	return err
}

func applyCatalogImport(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.CatalogImport,
		"REVOKE ALL ON product_groups,upstream_catalogs,catalog_sync_log FROM PUBLIC, " + role,
		"GRANT SELECT,INSERT ON product_groups TO " + role,
		"GRANT SELECT,INSERT,UPDATE ON upstream_catalogs TO " + role,
		"GRANT SELECT,INSERT,DELETE ON catalog_sync_log TO " + role,
		"GRANT UPDATE(group_name,source_account,source_sku,source_data,sold_out,cost_changed) ON products TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(12,$1)", digest([]byte(migrations.CatalogImport)))
	return err
}

func applyMofang(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, migrations.Mofang); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(13,$1)", digest([]byte(migrations.Mofang)))
	return err
}

func applyOperationCheckpoint(ctx context.Context, tx *sql.Tx, user string) error {
	if _, err := tx.ExecContext(ctx, migrations.OperationCheckpoint); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "GRANT UPDATE(checkpoint) ON service_operations TO "+pq.QuoteIdentifier(user)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(14,$1)", digest([]byte(migrations.OperationCheckpoint)))
	return err
}

func applyCatalogDiagnostics(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, migrations.CatalogDiagnostics); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(15,$1)", digest([]byte(migrations.CatalogDiagnostics)))
	return err
}

func applyInstanceDisplay(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.InstanceDisplay,
		"GRANT UPDATE(ip,ips,remote_detail,power_status,power_task,power_des,power_updated_at,last_sync_error,last_sync_result) ON services TO " + role,
		"GRANT UPDATE(last_sync_at,next_sync_at,last_sync_status,last_sync_error) ON upstream_accounts TO " + role,
		"GRANT SELECT,INSERT,UPDATE ON worker_checkpoints TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(16,$1)", digest([]byte(migrations.InstanceDisplay)))
	return err
}

func applyThemeAreas(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.ThemeAreas,
		"GRANT SELECT,UPDATE(plugin_id) ON theme_bindings TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(18,$1)", digest([]byte(migrations.ThemeAreas)))
	return err
}

const latestSchema = 19

func applyAdminPath(ctx context.Context, tx *sql.Tx, user string) error {
	role := pq.QuoteIdentifier(user)
	for _, stmt := range []string{
		migrations.AdminPath,
		"REVOKE ALL ON admin_path_setting FROM PUBLIC, " + role,
		"GRANT SELECT,UPDATE ON admin_path_setting TO " + role,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations(version,checksum) VALUES(19,$1)", digest([]byte(migrations.AdminPath)))
	return err
}

func schemaVersion(ctx context.Context, q queryer) int {
	var count int
	var checksums pq.StringArray
	err := q.QueryRowContext(ctx, "SELECT count(*),array_agg(checksum ORDER BY version) FROM schema_migrations HAVING min(version)=1 AND max(version)=count(*)").Scan(&count, &checksums)
	if err != nil || count > latestSchema || len(checksums) != count {
		return 0
	}
	sources := [latestSchema]string{migrations.Initial, migrations.Identity, migrations.Catalog, migrations.Ledger, migrations.Upstream, migrations.Plugins, migrations.Payments, migrations.GenericRest, migrations.SupportContent, migrations.ThemesMarket, migrations.Domains, migrations.CatalogImport, migrations.Mofang, migrations.OperationCheckpoint, migrations.CatalogDiagnostics, migrations.InstanceDisplay, migrations.SiteSettings, migrations.ThemeAreas, migrations.AdminPath}
	for i, sum := range checksums {
		if sum != digest([]byte(sources[i])) {
			return 0
		}
	}
	return count
}

// Upgrade only uses the sealed, verified runtime target. The operator supplies
// the separate schema owner credentials locally for this invocation.
func (s Store) Upgrade(ctx context.Context, user, file string) error {
	return s.guarded(func() error {
		if exists(s.state(pendingFile)) || exists(s.state("bootstrap.json")) || !identifier.MatchString(user) {
			return ErrUpgrade
		}
		c, _, err := s.readConfig(configFile)
		if err != nil || user == c.Connection.User {
			return ErrUpgrade
		}
		expected, _ := json.Marshal(c.Marker)
		actual, err := readPrivate(s.state(markerFile))
		if err != nil || !bytes.Equal(expected, actual) {
			return ErrUpgrade
		}
		secret, err := readPrivate(file)
		if err != nil {
			return ErrUpgrade
		}
		defer clear(secret)
		owner := c.Connection
		owner.User, owner.Password = user, strings.TrimRight(string(secret), "\r\n")
		if owner.Password == "" {
			return ErrUpgrade
		}
		m, err := owner.open()
		if err != nil {
			return ErrUpgrade
		}
		defer m.close()
		run, err := c.Connection.open()
		if err != nil {
			return ErrUpgrade
		}
		defer run.close()
		tx, err := m.BeginTx(ctx, nil)
		if err != nil {
			return ErrUpgrade
		}
		defer tx.Rollback()
		if lockDatabase(ctx, tx, owner.Schema) != nil || !c.matches(ctx, run) {
			return ErrUpgrade
		}
		if _, err = tx.ExecContext(ctx, "SET LOCAL search_path TO "+pq.QuoteIdentifier(owner.Schema)+",pg_catalog"); err != nil {
			return ErrUpgrade
		}
		var ok bool
		if tx.QueryRowContext(ctx, `SELECT site_id=$1 AND install_id=$2 AND db_identity=$3 AND installed_at=$4
   FROM installation WHERE singleton FOR UPDATE`, c.Marker.SiteID, c.Marker.InstallID, c.Marker.DBIdentity, c.Marker.InstalledAt).Scan(&ok) != nil || !ok {
			return ErrUpgrade
		}
		switch schemaVersion(ctx, tx) {
		case latestSchema:
			return nil
		case 1:
			if applyIdentity(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 2:
			if applyCatalog(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 3:
			if applyLedger(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 4:
			if applyUpstream(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 5:
			if applyPlugins(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 6:
			if applyPayments(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 7:
			if applyGenericRest(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 8:
			if applySupportContent(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 9:
			if applyThemesMarket(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 10:
			if applyDomains(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 11:
			if applyCatalogImport(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 12:
			if applyMofang(ctx, tx) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 13:
			if applyOperationCheckpoint(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			fallthrough
		case 14:
			if applyCatalogDiagnostics(ctx, tx) != nil {
				return ErrUpgrade
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id) VALUES('site.upgrade','015','success',gen_random_uuid())`); err != nil {
				return ErrUpgrade
			}
			fallthrough
		case 15:
			if applyInstanceDisplay(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id) VALUES('site.upgrade','016','success',gen_random_uuid())`); err != nil {
				return ErrUpgrade
			}
			fallthrough
		case 16:
			if applySiteSettings(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id) VALUES('site.upgrade','017','success',gen_random_uuid())`); err != nil {
				return ErrUpgrade
			}
			fallthrough
		case 17:
			if applyThemeAreas(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id) VALUES('site.upgrade','018','success',gen_random_uuid())`); err != nil {
				return ErrUpgrade
			}
			fallthrough
		case 18:
			if applyAdminPath(ctx, tx, c.Connection.User) != nil {
				return ErrUpgrade
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO audit_logs(action,target,outcome,request_id) VALUES('site.upgrade','019','success',gen_random_uuid())`); err != nil {
				return ErrUpgrade
			}
		default:
			return ErrUpgrade
		}
		if tx.Commit() != nil {
			return ErrUpgrade
		}
		return nil
	})
}
