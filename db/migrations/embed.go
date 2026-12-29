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
