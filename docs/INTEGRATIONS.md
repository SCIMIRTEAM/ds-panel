# Upstream providers and payments

DS-Panel separates payment settlement from service provisioning. The core writes ledger entries and manages orders; adapters only communicate with external providers.

Upstream adapters and payment providers are compiled into the server. To connect a provider without changing the server, implement the [generic REST protocol](#generic-rest). WASM plugins are described in [Plugins and themes](PLUGINS.md).

## Upstream adapters

| Adapter | Use |
| --- | --- |
| `generic-rest` | Provisions services through the generic REST protocol |
| `mock` | Simulates provisioning on `demo` sites; production sites reject it |

The mock adapter stores its state in PostgreSQL. At `/admin/upstreams`, you can switch it between `immediate`, `delayed`, `quota_exceeded`, `disconnect` and `out_of_order`.

A custom adapter implements `upstream.Adapter` in [internal/upstream/contract.go](../internal/upstream/contract.go):

```go
type Adapter interface {
    Version() string
    Capabilities(ctx context.Context, account AccountRef) (CapabilitySet, error)
    Provision(ctx context.Context, req ProvisionRequest) (OperationResult, error)
    Renew(ctx context.Context, req RenewRequest) (OperationResult, error)
    Suspend(ctx context.Context, req SuspendRequest) (OperationResult, error)
    Resume(ctx context.Context, req ResumeRequest) (OperationResult, error)
    Terminate(ctx context.Context, req TerminateRequest) (OperationResult, error)
    SyncStatus(ctx context.Context, ref InstanceRef) (ServiceSnapshot, error)
    LookupOperation(ctx context.Context, ref OperationRef) (OperationResult, error)
}
```

Register adapters in `upstreamRegistry` in [internal/http/services.go](../internal/http/services.go). The database currently restricts upstream accounts to `placeholder`, `mock` and `generic-rest` ([008_generic_rest.sql](../db/migrations/008_generic_rest.sql)); a new adapter type needs a migration and support for account configuration in [internal/catalog](../internal/catalog/catalog.go).

## Generic REST

1. Open `/admin/upstreams`.
2. Authorize and enable the provider's endpoint.
3. Create a `generic-rest` account bound to that endpoint, and store its credentials.
4. Create a product at `/admin/products`, add prices, map the product to the account and publish it.

### Endpoints

Paths are relative to the authorized endpoint's base URL.

| Method | Path | Operation |
| --- | --- | --- |
| POST | `/instances` | Provision |
| POST | `/instances/{id}/renewals` | Renew |
| POST | `/instances/{id}/suspend` | Suspend |
| POST | `/instances/{id}/resume` | Resume |
| POST | `/instances/{id}/termination` | Terminate |
| GET | `/instances/{id}` | Read instance status |
| GET | `/operations/{key}` | Look up an operation by its idempotency key |

Mutations send `Idempotency-Key`, `X-DS-Operation-Id` and, when greater than zero, `X-DS-Expected-Version`. Retries reuse the original key and payload. The provider must treat repeated requests with the same key as the same operation.

Provisioning request:

```json
{
  "operationId": "op-1001",
  "idempotencyKey": "key-1001",
  "serviceId": "svc-1001",
  "expectedVersion": 1,
  "remoteSku": "small",
  "cycle": "month",
  "options": {},
  "customerRef": "customer-1001"
}
```

Other request bodies are defined in [internal/upstream/rest/adapter.go](../internal/upstream/rest/adapter.go). Authentication uses either `Authorization: Bearer ...` or a custom header containing the credential.

### Responses

Operation responses and lookups return JSON fields including `outcome` (`succeeded`, `pending`, `rejected` or `unknown`), `remoteId`, `remoteTaskId`, `effectiveAt`, `expiresAt`, `revision` and `errorCode`. Timestamps use RFC 3339.

| HTTP status | Interpretation |
| --- | --- |
| 200, 201 | Reads the returned result. Provisioning requires `remoteId`; renewal requires `expiresAt` later than the previous expiry. Otherwise the result is `unknown`. |
| 202 | Asynchronous operation; requires `remoteTaskId` |
| 429 | Rate limited; respects `Retry-After` |
| 400, 401, 402, 403, 422, 501 | Rejected |
| Timeout or connection loss | Unknown; the server looks up the operation |

Status responses from `GET /instances/{id}` contain `remoteId`, `status`, `suspendReason`, `expiresAt`, `revision` and `observedAt`.

### Mapping configuration

```json
{
  "timeoutSeconds": 8,
  "authScheme": "bearer",
  "supportsResume": true,
  "supportsLookup": true,
  "regionMode": "mapped",
  "allowedOptionFields": ["region"],
  "cycleMap": {"month": "month", "quarter": "quarter", "year": "year"},
  "statusMap": {"active": "active", "suspended": "suspended", "terminated": "terminated"}
}
```

| Field | Description |
| --- | --- |
| `timeoutSeconds` | 2–15 seconds, default 8 |
| `authScheme` | `bearer` (default) or `header` |
| `authHeader` | Custom header for `header` authentication; default `X-API-Key` |
| `supportsResume`, `supportsLookup` | Whether the provider supports resuming and operation lookup |
| `regionMode`, `regionCode` | `mapped` uses option mapping; `fixed` sets `region` to `regionCode` |
| `allowedOptionFields` | Allowed option names, up to 24 |
| `cycleMap` | Maps `month`, `quarter` and `year` to provider values |
| `statusMap` | Maps provider statuses to DS-Panel statuses |

No scripts or templates are executed. See [internal/upstream/rest/config.go](../internal/upstream/rest/config.go) for defaults and validation.

### Network restrictions

Only administrator-authorized endpoints can be reached. Production requires HTTPS and blocks loopback, private, link-local and cloud metadata addresses. Demo sites may authorize explicitly marked loopback endpoints.

The proxy validates all resolved IP addresses and connects to a validated address. It does not follow redirects. Default limits are 64 KiB per request, 256 KiB per response and 8 concurrent requests per endpoint; see [internal/platform/outbound.go](../internal/platform/outbound.go).

## Uncertain operations

The server persists each operation before calling the provider. Only one mutation can be pending for an instance.

If the result is unknown, the server calls `LookupOperation` with backoff of 5 seconds, 30 seconds, 2 minutes and 10 minutes, plus jitter. After 30 minutes, or if lookup is unsupported, the operation requires manual action.

At `/admin/services`, an administrator can query again, link a verified existing instance, or confirm that the operation did not run and then retry with the original key or request a refund. These actions are audited.

## Payments

Payment providers implement `payments.Provider` in [internal/payments/contract.go](../internal/payments/contract.go):

```go
type Provider interface {
    PluginID() string
    CreateCheckout(ctx context.Context, in PaymentIntent) (CheckoutResult, error)
    VerifyCallback(ctx context.Context, in CallbackEnvelope) (VerifiedNotice, error)
    QueryPayment(ctx context.Context, ref PaymentRef) (PaymentObservation, error)
    Refund(ctx context.Context, in RefundIntent) (RefundResult, error)
    QueryRefund(ctx context.Context, ref RefundRef) (RefundObservation, error)
}
```

Register a provider in `paymentEngine` in [internal/http/payments.go](../internal/http/payments.go), keyed by its plugin ID. The built-in `demo-checkout` provider is available only on demo sites. The site owner configures channels at `/admin/payments`; channel secrets are encrypted with the site root key.

Balance payments are handled by the core ledger and cannot be replaced by a provider.

### Callbacks

Providers send JSON to:

```text
POST /api/v1/payments/callback/{channelId}
```

The body limit is 64 KiB. This endpoint does not use CSRF tokens and rejects browser session cookies. The checkout page never marks an order as paid; settlement requires a verified callback or a provider query.

The forwarded headers include `X-DS-Timestamp` and `X-DS-Signature`. Each provider implements its own `VerifyCallback`. The demo provider signs `<timestamp>.<raw body>` with HMAC-SHA256 and sends `X-DS-Signature: v1=<hex digest>`; `X-DS-Timestamp` is a Unix timestamp that must be within 5 minutes. See [internal/payments/demo.go](../internal/payments/demo.go).

### Settlement and refunds

- Duplicate callbacks and duplicate provider transactions do not credit or deliver an order twice. Reusing an event ID with a different payload returns 409.
- Mismatched, late and additional payments do not deliver the order. Received funds in the site currency go to a suspense account.
- Finance users can query pending payments and refunds at `/admin/payments`.
- Refunds require the `refund.review` permission, recent reauthentication and an `Idempotency-Key`. Terminal refund states do not change.

Transactions lock resources in this order: order, payment, accounts (sorted), service instance.
