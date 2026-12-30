# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through the repository's **Security → Report a vulnerability** page. If private reporting is unavailable, contact the maintainers through the private contact listed on the repository home page.

Include the affected version or commit, steps to reproduce, impact and any known mitigation. Do not include real credentials or customer data. Wait for a fix before disclosing the issue publicly.

## Supported versions

Security fixes are provided for the latest release. DS-Panel is currently a pre-release (0.1.0 release candidate).

## Deployment hardening

- Expose the application only through an HTTPS [reverse proxy](deploy/README.md#reverse-proxy). Keep PostgreSQL bound to loopback or a private network.
- Store the root key outside the data directory and keep an offline copy separate from backups.
- Use separate migration and runtime database roles. Remove installation and migration credentials after use.
- Enable MFA for the first owner and store the recovery codes offline.
- Use separate databases, keys and data directories for demo and production sites.
- Install only plugins from trusted publishers and grant the minimum required permissions.
- Take regular [encrypted backups](docs/ops/backup-restore.md) and test restores in isolation.
