// Package migrations provides the immutable SQL applied by the installer.
package migrations

import _ "embed"

//go:embed 001_install.sql
var Initial string

//go:embed 002_identity.sql
var Identity string

//go:embed 003_catalog.sql
var Catalog string

//go:embed 004_ledger.sql
var Ledger string

//go:embed 005_upstream.sql
var Upstream string

//go:embed 006_plugins.sql
var Plugins string

//go:embed 007_payments.sql
var Payments string

//go:embed 008_generic_rest.sql
var GenericRest string

//go:embed 009_support_content.sql
var SupportContent string

//go:embed 010_themes_market.sql
var ThemesMarket string

//go:embed 011_domains.sql
var Domains string

//go:embed 012_catalog_import.sql
var CatalogImport string

//go:embed 013_mofang.sql
var Mofang string

//go:embed 014_operation_checkpoint.sql
var OperationCheckpoint string

//go:embed 015_catalog_diagnostics.sql
var CatalogDiagnostics string

//go:embed 016_instance_display.sql
var InstanceDisplay string

//go:embed 017_site_settings.sql
var SiteSettings string

//go:embed 018_theme_areas.sql
var ThemeAreas string

//go:embed 019_admin_path.sql
var AdminPath string
