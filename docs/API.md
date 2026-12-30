# HTTP API

The web interface uses a same-origin API under `/api/v1/`. Paths below omit this prefix. Request and response types are defined in [internal/http](../internal/http/) and [web/src/portal](../web/src/portal/).

## Conventions

- Get the current session and CSRF token from `GET auth/session`.
- Write requests require a same-origin `Origin` header, the session cookie and `X-CSRF-Token`. Use the new CSRF token if a response returns one.
- Request bodies are JSON, except attachment uploads, which use `multipart/form-data`.
- Money is a decimal string in minor currency units, for example `"1200"`. Timestamps use RFC 3339 with a time zone.
- Orders, payments and service changes require an `Idempotency-Key` header: 1–128 characters from letters, digits and `._:-`. Retry with the same key and the same body. Reusing a key with a different request returns 409.
- Paginated lists use `offset`.
- Sensitive administrative actions require recent reauthentication through `POST auth/reauth`.

## Installation

Installation endpoints close after the site is installed.

| Step | Description |
| --- | --- |
| `GET install/status` | Sets an anonymous cookie and returns `claimCsrf`, or the CSRF token of an existing installation session |
| `POST install/claim` | Submits the installation code in the form field `code` |
| `POST install/checks` | Runs environment checks; send an empty body |
| `POST install/database` | Validates the database configuration and returns `databaseId` |
| `POST install/site` | Submits site and administrator details for review |
| `POST install/submit` | Completes installation with `requestId` |

## Accounts

Sessions expire after 30 minutes of inactivity or 12 hours in total. Changing a user's role, password, MFA or status invalidates existing sessions.

| Method | Path | Description |
| --- | --- | --- |
| GET | `auth/session`, `me` | Session and CSRF token; current user |
| POST | `auth/register`, `auth/login`, `auth/challenge` | Register and sign in. Login returns 202 if MFA is enabled; complete it with `auth/challenge` |
| POST | `auth/reauth`, `auth/recover`, `auth/logout`, `auth/theme` | Reauthenticate, reset a password with a recovery token, sign out, set `system`/`light`/`dark` mode |
| POST | `me/profile`, `me/password` | Change display name or password |
| GET | `me/sessions`, `me/activity` | List own sessions and security activity |
| POST | `me/sessions/revoke` | Revoke a session |
| POST | `me/mfa/enroll`, `me/mfa/activate`, `me/mfa/regenerate`, `me/mfa/disable` | Manage MFA and recovery codes |
| GET | `admin/users` | Get a user by `id`, or filter by `q`, `role` and `status` |
| POST | `admin/registration`, `admin/users/status`, `admin/users/roles`, `admin/users/revoke` | Configure registration, enable or disable users, change roles, revoke sessions |
| POST | `admin/users/recover`, `admin/users/reset-mfa` | Issue a password recovery token or reset MFA |
| GET | `admin/audit` | Query audit logs by `target`, `action`, `outcome` or `request_id` |

Only owners can manage administrators and other owners. At least one active owner must remain.

## Catalog and orders

A site uses the currency selected during installation. Products are billed by `month`, `quarter` or `year`. Quotes expire after 15 minutes; unpaid orders expire after 30 minutes.

| Method | Path | Description |
| --- | --- | --- |
| GET | `products`, `admin/products` | Published products; all products and revisions for administrators |
| POST | `admin/products` | Create with `sku`, `name`, `purchaseLimit` and `optionsSchema`; include `id` and `version` to edit |
| POST | `admin/products/status` | Set `status` to `published`, `offline` or `archived`, with `id` and `version` |
| POST | `admin/prices` | Add a price with `productId`, `cycle`, `amountMinor`, `renewMinor`, `currency` and optional `validFrom` |
| POST | `admin/mappings` | Map a product to an upstream with `productId`, `accountId`, `remoteSku` and `optionMap` |
| POST | `quotes` | Request a quote with `productId`, `cycle` and `options` (use `{}` if none) |
| POST | `orders` | Create an order from `quoteId` |
| GET | `orders`, `admin/orders` | List or read orders; supports `id`, `status` and `offset` |
| POST | `orders/cancel`, `admin/orders/cancel` | Cancel with `id` and `version` |
| POST | `orders/pay` | Check whether an order can be paid externally |

If a quote returns `quote_expired` or `quote_changed`, request a new quote and create the order with a new idempotency key after the user confirms.

## Wallet and payments

| Method | Path | Description |
| --- | --- | --- |
| GET | `me/wallet` | Own balance and ledger entries |
| POST | `me/wallet/topup` | Demo top-up with `amountMinor`; requires `DS_DEMO_TOPUP=true` on a demo site |
| POST | `me/wallet/topup-order` | Create a top-up order for an external payment |
| POST | `orders/balance` | Pay an order from balance with `id` and `version` |
| GET | `payments/channels` | Available external payment channels |
| POST | `orders/checkout` | Start external checkout |
| GET | `orders/payments`, `payments/checkout` | Payment and refund history; checkout status |
| POST | `payments/callback/{channelId}` | Provider callback; see [Payments](INTEGRATIONS.md#payments) |
| POST | `payments/demo/simulate` | Simulate a callback on a demo site |
| POST | `admin/orders/refund` | Reverse a balance payment with `id`, `version` and `reason` (`duplicate`, `undelivered`, `reconciliation`, `customer_request`) |
| GET | `admin/payments` | Channels, payments, suspense payments and refunds |
| POST | `admin/payments/channels` | Configure channels and rotate secrets; owner only |
| POST | `admin/payments/query`, `admin/payments/refunds/query` | Query the provider |
| POST | `admin/payments/refund`, `admin/payments/refunds/resolve` | Refund or resolve a manual refund |
| GET | `admin/ledger` | Ledger summary and latest reconciliation |
| POST | `admin/ledger/reconcile` | Run reconciliation with body `{}` |
| POST | `admin/ledger/adjust-check` | Check adjustment permission; does not change balances |
| GET | `admin/jobs` | Background jobs, 50 per page |

## Upstreams and services

| Method | Path | Description |
| --- | --- | --- |
| GET | `admin/upstreams` | Upstream accounts, capabilities and endpoints |
| POST | `admin/upstreams` | Create or edit an upstream account |
| POST | `admin/upstreams/endpoints` | Add, enable or disable an authorized endpoint |
| POST | `admin/upstreams/mock` | Change mock behavior on a demo site |
| GET | `services`, `admin/services` | List services, or read one with `id` |
| POST | `services/renew` | Create a renewal order |
| POST | `services/suspend`, `services/resume` | Suspend or resume own service |
| POST | `services/terminate-request` | Request termination |
| POST | `services/sync`, `admin/services/sync` | Queue a status refresh |
| POST | `admin/services/suspend`, `admin/services/resume`, `admin/services/terminate` | Administrative service actions |
| GET | `admin/operations` | Upstream operations; filters `id`, `service`, `state`, `manual` and `offset` |
| POST | `admin/operations/lookup`, `admin/operations/link`, `admin/operations/retry`, `admin/operations/refund`, `admin/operations/close` | Resolve uncertain operations |

## Plugins and marketplace

| Method | Path | Description |
| --- | --- | --- |
| GET | `admin/plugins` | Plugins, trusted keys and endpoints; use `id` for details |
| POST | `admin/plugins/keys`, `admin/plugins/keys/revoke` | Add or revoke a trusted publisher key |
| POST | `admin/plugins/endpoints` | Manage plugin endpoints |
| POST | `admin/plugins/import` | Verify and stage a signed package |
| POST | `admin/plugins/grants` | Set permissions for a plugin version |
| POST | `admin/plugins/settings`, `admin/plugins/settings/restore`, `admin/plugins/test` | Save, restore or test settings |
| POST | `admin/plugins/enable`, `admin/plugins/disable`, `admin/plugins/isolate`, `admin/plugins/upgrade`, `admin/plugins/uninstall` | Change plugin state |
| POST | `admin/plugins/preview` | Preview a theme |
| GET | `admin/plugins/events` | Event deliveries; filters `plugin`, `state` and `offset` |
| POST | `admin/plugins/events/replay` | Replay an event |
| GET | `admin/plugins/market` | Marketplace configuration and entries |
| POST | `admin/plugins/market/config`, `admin/plugins/market/refresh`, `admin/plugins/market/review`, `admin/plugins/market/install` | Configure, refresh, review and install from the marketplace |
| GET | `appearance`, `admin/appearance` | Site appearance |

## Support and announcements

Attachments are limited to 5 MiB each, 5 per message and 20 per ticket. Allowed types are PNG, JPEG, WebP, PDF and plain text. Files are stored in `<data>/attachments/` and are served only after an access check. Internal ticket notes and their attachments are hidden from customers.

| Method | Path | Description |
| --- | --- | --- |
| GET, POST | `tickets` | List, read or create own tickets |
| POST | `tickets/reply`, `tickets/state` | Reply to or close own ticket |
| POST | `tickets/attachments`, `admin/tickets/attachments` | Upload an attachment |
| GET | `tickets/attachments/{id}` | Download an attachment |
| GET | `admin/tickets` | Support queue and ticket details |
| POST | `admin/tickets/reply`, `admin/tickets/assign`, `admin/tickets/state` | Reply publicly or add an internal note, assign, close or reopen |
| GET | `announcements` | Active announcements: `public` for visitors, plus `authenticated` for signed-in users |
| GET, POST | `admin/announcements` | List, create or edit announcements |
| POST | `admin/announcements/publish`, `admin/announcements/withdraw` | Publish now or on schedule; withdraw |
| GET | `admin/overview` | Administrative overview |
