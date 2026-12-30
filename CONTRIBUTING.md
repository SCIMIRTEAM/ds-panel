# Contributing

## Architecture

DS-Panel is a modular Go monolith. A single process serves the embedded Vue application and the API, and runs background workers. DS-Panel is designed for one site per deployment.

| Path | Contents |
| --- | --- |
| `cmd/ds-panel/` | Server and maintenance commands |
| `internal/http/` | HTTP API and request authorization |
| `internal/install/` | Installation wizard, configuration and migrations |
| `internal/identity/`, `internal/access/` | Accounts, sessions, MFA and permissions |
| `internal/catalog/`, `internal/orders/` | Products, quotes and orders |
| `internal/ledger/`, `internal/payments/` | Double-entry ledger, payments and refunds |
| `internal/services/`, `internal/upstream/` | Service lifecycle and upstream adapters |
| `internal/extensions/`, `sdk/v1/` | Plugin host, themes, marketplace and SDK types |
| `internal/platform/` | Transactional outbox and restricted outbound HTTP |
| `internal/support/`, `internal/content/` | Tickets, attachments and announcements |
| `internal/backup/`, `internal/monitor/` | Backup, restore, health checks and metrics |
| `db/migrations/` | Embedded PostgreSQL migrations |
| `web/` | Vue 3 and TypeScript frontend |
| `extensions/samples/` | Example plugins and themes |
| `deploy/`, `scripts/` | Docker Compose and installation scripts |

PostgreSQL stores business data, background jobs and the event outbox. Ledger entries, outbox events and related jobs are written in the same transaction; workers call external providers outside database transactions. Private attachments and the plugin files are stored on disk.

## Development setup

Use Go 1.27, Node.js 24 with npm, and PostgreSQL. Build the frontend before the Go server:

```sh
cd web
npm ci
npm run build
cd ..
go build -trimpath -o bin/ds-panel ./cmd/ds-panel
```

To run a complete site, follow [Native Linux](deploy/README.md#native-linux).

## Frontend

```sh
cd web
npm run dev
```

The Vite development server shows a component demo and does not serve the API. Use the Go server to test the installer, customer portal or admin pages.

| Path | Contents |
| --- | --- |
| `web/src/install/` | Installation wizard |
| `web/src/portal/` | Customer pages, login and account recovery |
| `web/src/admin/` | Administration pages |
| `web/src/ui/` | Shared components and formatting |
| `web/src/themes/`, `web/theme/` | Design tokens, light and dark modes, theme contract |
| `web/src/demo/` | Component demo |
| `web/tests/` | Playwright tests |

The built frontend in `web/dist/` is tracked in Git and embedded by [web/embed.go](web/embed.go). When changing the frontend, rebuild it and include the updated `web/dist/` files.

## Tests

Set `DS_TEST_PG_DSN` to a disposable loopback PostgreSQL cluster. The test user must be able to create databases and roles; tests create and drop isolated databases and roles. Database tests are skipped if this variable is unset. Do not commit connection credentials.

```sh
export DS_TEST_PG_DSN='postgres://<user>@127.0.0.1:5432/postgres?sslmode=disable'

gofmt -w .
go vet ./...
go test -race ./...
GOOS=windows GOARCH=amd64 go build ./...
```

Optional test variables:

- `DS_TEST_DB_ADDR`, `DS_TEST_DB_USER` and `DS_TEST_DB_PASSWORD_FILE`: additional database connection checks against the `postgres` database.
- `DS_TEST_PG_CA_FILE` and `DS_TEST_PG_TLS_NAME`: TLS checks with a private CA.

Backup and restore tests require `pg_dump` and `pg_restore`.

Browser tests:

```sh
cd web
npx playwright install --with-deps chromium
npm test
```

`npm test` rebuilds the frontend first. Playwright also starts a Vite server on port 4173 (`PLAYWRIGHT_PORT`) and runs the actual server for integration tests. Set `CHROMIUM_PATH` to use an existing Chromium binary.

Scripts and licenses:

```sh
for file in scripts/*.sh; do bash -n "$file"; done
shellcheck scripts/*.sh
./scripts/check-licenses.sh --check
```

Pass `--strict` to the license check to fail if a license cannot be found locally.

## Guidelines

- Use parameterized SQL and allowlists for dynamic filters and sorting. Do not put credentials in errors or logs.
- Reuse the frontend components and theme tokens. Support both light and dark modes, responsive layouts, keyboard navigation and reduced motion.
- Handle money as integer minor units; use decimal strings in frontend code.
- Do not load external fonts or CDN resources on initial page load.
- Add database changes as a new numbered migration. Do not edit migrations that have been released.
- Keep `scripts/install.ps1` compatible with Windows PowerShell 5.1.
- Keep `README.md` and `README.zh-CN.md` in sync. Use `example.invalid` for example domains.

## Pull requests

Use [Conventional Commits](https://www.conventionalcommits.org/), such as `feat(web): add order filters` or `fix(http): reject expired sessions`. Keep each commit focused.

Sign off commits with `git commit -s`. By contributing, you confirm that you have the right to submit the work under the [Apache License 2.0](LICENSE).

When adding a dependency, check its license and run `./scripts/check-licenses.sh` to update `THIRD_PARTY_LICENSES` and `NOTICE`. Do not add GPL, AGPL or SSPL dependencies. Discuss weak copyleft dependencies, such as LGPL or MPL-2.0, in an issue before adding them.
