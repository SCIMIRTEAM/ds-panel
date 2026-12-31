# 上游与支付

DS-Panel 将支付结算与服务开通分开处理。核心负责写入账本和管理订单；适配器只与外部提供方通信。

上游适配器和支付提供方会编译进服务端。如果不想修改服务端，可以让提供方实现[通用 REST 协议](#通用-rest)。WASM 插件见[插件与主题](PLUGINS.md)。

## 上游适配器

| 适配器 | 用途 |
| --- | --- |
| `generic-rest` | 上游需实现 DS-Panel 标准接口，拉取商品需要 `GET /catalog` |
| `mofang-finance` | 魔方财务会员接口 |
| `mofang-v10` | 魔方 V10 业务系统会员接口 |
| `mock` | 在 `demo` 站点模拟开通；正式站点会拒绝使用 |

模拟适配器将状态保存在 PostgreSQL 中。在 `/admin/upstreams` 可以切换为 `immediate`、`delayed`、`quota_exceeded`、`disconnect` 或 `out_of_order`。

自定义适配器需要实现 [internal/upstream/contract.go](../internal/upstream/contract.go) 中的 `upstream.Adapter`：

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

在 [internal/http/services.go](../internal/http/services.go) 的 `upstreamRegistry` 中注册适配器。内置适配器可额外实现 [CatalogLister](../internal/upstream/catalog.go)。上游插件见[商品目录授权](PLUGINS.md#商品目录授权)。

## 魔方财务与魔方 V10

已有站点先应用数据库迁移至 `015`（包含适配器配置 `013`、操作检查点 `014` 与目录失败原因记录 `015`）。在「上游账号」授权站点根地址或带前缀的地址（如 `https://example.test/apimanage`），新增账号或编辑现有通用接口账号，选择对应的内置适配器并绑定端点。切换前请核对商品映射。已绑定实例的账号保留原适配器，请另建账号。保存前可点「测试连接」只读核对登录与目录概况（分组数、商品数），保存后重新拉取目录。

- **魔方财务**填写接口账号和接口密钥。所有请求（含登录、读写与重试）均附带 `Origin` 和 `Referer`。登录同时兼容站点根路径与路径前缀：端点已含前缀时直接使用；根路径登录返回 HTTP 404 或 HTML 页面时自动尝试 `/apimanage` 等常见前缀，后续请求沿用成功的地址。自动识别模式在根路径与前缀下的前端登录均返回 HTTP 404 或 HTML 后回退第一版接口（`ErrHTTPMissing` 同样触发回退），也可手动指定模式。分组 `products` 为 `null`、缺失或空数组视为空分组继续拉取；类型错误或单个分组失败会中止整次拉取并保留原缓存。
  - 余额支付默认使用 `POST /apply_credit`，仅在默认接口明确返回 HTTP 404/405 时回退到 `/invoice/pay`；第一版模式使用 `POST /v1/invoices/{id}/fund`（兼容状态 `1001` 与通用成功状态）。
  - 镜像选项自动解析 `id|分组^名称` 并在商品目录显示友好名称，重装时提取镜像编号，不与下单子配置项编号混淆。
- **魔方 V10**（魔方 V10 业务系统）填写会员账号和接口令牌。支付网关留空默认使用余额（`credit`），可按账号修改；上游要求二次验证时填写操作密码。
  - 续费返回订单号时支付该订单，否则查询主机确认 `due_time` 推进。
  - 停用能力为**申请停用**（并非立即删除）：先检查是否已有待处理申请，再提交停用申请并返回处理中状态，仅在上游确认主机终止后才将本站服务标记为已终止，不会在申请时删除本站服务或自动退款；若上游未安装停用插件（404），按不支持处理。
- 单次请求超时默认 15 秒，可设为 3 至 60 秒，受整次操作的剩余时间限制。JWT 缓存 100 分钟，同账号并发登录单飞合并，401 最多重登重试一次且不盲目重放写操作。响应状态兼容数字 `200`、字符串 `"200"` 与 `"success"`，HTML 或无法解析响应按结果不明处理。
- 凭据加密保存，留空沿用原值，修改需复核身份。开通、续费与停用申请在每个写请求发出前持久化检查点（仅保存步骤与数字编号，不记录密钥、JWT、密码、请求体或原始上游响应），网络中断或重启后从检查点恢复，防止重复下单、结算或付款。

| 适配器 | 目录、开通、续费、状态同步 | 电源、重装 | 暂停、恢复 | 删除 / 停用 | 操作对查 |
| --- | --- | --- | --- | --- | --- |
| 魔方财务 | 支持 | 支持，不含强制重启 | 不支持 | 不支持删除 | 不支持 |
| 魔方 V10 | 支持 | 取决于主机模块 | 不支持 | 申请停用（非立即删除） | 不支持 |

电源控制和重装通过可选适配器接口提供。开通和续费可能使用上游余额。遇到待确认订单，请先在上游核对订单、实例和到期时间，再做人工处置。缺少有效周期价格的商品不可新购。

## 批量导入商品

在「上游账号」点「拉取商品」，或在「商品管理」点「从上游导入」并选择账号。首次打开自动拉取，之后显示缓存和拉取时间。同一账号一次只能拉取或同步一次。

1. 按名称、分组或规格筛选，勾选商品或点「选择当前结果」。本地分组按名称匹配，可填写新名称。
2. 按百分比或固定金额加价，再逐项核对各周期售价。百分比加价四舍五入至最小货币单位。新商品的续费价初始等于新购价。
3. 复核身份后导入。默认保存为草稿，也可直接上架。已导入项默认跳过，勾选「更新价格/资料」后仅刷新上游资料和成本，保留本站名称、分组、价格和状态。

已导入且未归档的商品按账号同步间隔（5 至 1440 分钟）更新，也可点「立即同步」。库存为零、隐藏或从完整目录消失时停止新购，恢复后自动解除售罄。成本变化会提示管理员，追加本站价格后清除提示。每个账号保留最近十次同步记录。

目录须一次返回完整的 `{"items":[...]}`，最多 1000 件。内置魔方接口支持读取约 1MB 的目录响应（单次最多 4 MiB）。字段见 [CatalogItem](../sdk/v1/types.go)。`remoteSku` 在账号内唯一，`costs` 使用站点币种的最小单位整数字符串。通用接口按账号周期映射转换键名。必须提供 `stock`（无限为 -1）和 `available`（隐藏为假）。空数组表示没有商品，拉取失败或数据无效时保留原缓存和库存。拉取失败时界面显示简短中文原因（如「登录失败」「请求超时」「响应过大」「接口地址不对」「上游返回无法识别」「目录数据无效」）并持久化最近失败，刷新页面后仍可见；服务端同时记录不含密钥、令牌或响应正文的脱敏日志。

## 通用 REST

1. 打开 `/admin/upstreams`。
2. 授权并启用提供方的端点。
3. 创建绑定到该端点的 `generic-rest` 账号，并保存凭据。
4. 在「商品管理」批量导入，或手动创建商品、添加价格和映射后上架。

### 接口

以下路径相对于所授权端点的基础 URL。

| 方法 | 路径 | 操作 |
| --- | --- | --- |
| GET | `/catalog` | 可选，读取完整商品目录 |
| POST | `/instances` | 开通 |
| POST | `/instances/{id}/renewals` | 续费 |
| POST | `/instances/{id}/suspend` | 暂停 |
| POST | `/instances/{id}/resume` | 恢复 |
| POST | `/instances/{id}/termination` | 终止 |
| GET | `/instances/{id}` | 读取实例状态 |
| GET | `/operations/{key}` | 按幂等键查询操作 |

变更请求会发送 `Idempotency-Key` 和 `X-DS-Operation-Id`；预期版本大于零时还会发送 `X-DS-Expected-Version`。重试会复用原有的键和请求内容。提供方必须将使用相同键的重复请求视为同一次操作。

开通请求：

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

其他请求体定义见 [internal/upstream/rest/adapter.go](../internal/upstream/rest/adapter.go)。认证方式为 `Authorization: Bearer ...`，或通过自定义请求头传递凭据。

### 响应

操作响应和操作查询返回的 JSON 字段包括 `outcome`（`succeeded`、`pending`、`rejected` 或 `unknown`）、`remoteId`、`remoteTaskId`、`effectiveAt`、`expiresAt`、`revision` 和 `errorCode`。时间戳使用 RFC 3339。

| HTTP 状态 | 含义 |
| --- | --- |
| 200、201 | 读取返回结果。开通必须包含 `remoteId`；续费的 `expiresAt` 必须晚于原到期时间。否则结果为 `unknown`。 |
| 202 | 异步操作；必须包含 `remoteTaskId` |
| 429 | 请求受限；遵守 `Retry-After` |
| 400、401、402、403、422、501 | 已拒绝 |
| 超时或连接中断 | 未知；服务端会查询该操作 |

`GET /instances/{id}` 返回 `remoteId`、`status`、`suspendReason`、`expiresAt`、`revision` 和 `observedAt`。

### 映射配置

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

| 字段 | 说明 |
| --- | --- |
| `timeoutSeconds` | 2–15 秒，默认 8 |
| `authScheme` | `bearer`（默认）或 `header` |
| `authHeader` | `header` 认证使用的自定义请求头；默认 `X-API-Key` |
| `supportsResume`、`supportsLookup` | 提供方是否支持恢复服务和查询操作 |
| `regionMode`、`regionCode` | `mapped` 使用选项映射；`fixed` 将 `region` 设为 `regionCode` |
| `allowedOptionFields` | 允许的选项名称，最多 24 个 |
| `cycleMap` | 将 `month`、`quarter` 和 `year` 映射为提供方的值 |
| `statusMap` | 将提供方状态映射为 DS-Panel 状态 |

配置不会执行脚本或模板。默认值和校验规则见 [internal/upstream/rest/config.go](../internal/upstream/rest/config.go)。

### 网络限制

只能访问管理员授权的端点。正式环境要求 HTTPS，并阻止回环、私有、链路本地和云元数据地址。演示站点可以授权明确标记的回环端点。

代理会校验所有解析出的 IP 地址，并连接到其中一个通过校验的地址。代理不跟随重定向。默认限制为请求 64 KiB、响应 256 KiB，每个端点最多 8 个并发请求；见 [internal/platform/outbound.go](../internal/platform/outbound.go)。

## 结果不确定的操作

服务端在调用提供方之前会先保存操作记录。每个实例同时只能有一个未完成的变更操作。

结果未知时，服务端会调用 `LookupOperation`，等待间隔依次为 5 秒、30 秒、2 分钟和 10 分钟，并加入随机抖动。超过 30 分钟或不支持查询时，需要人工处理。

在 `/admin/services` 中，管理员可以重新查询、关联已核实的现有实例，或在确认操作未执行后使用原键重试、申请退款。这些操作都会记录审计日志。

## 支付

支付提供方需要实现 [internal/payments/contract.go](../internal/payments/contract.go) 中的 `payments.Provider`：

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

在 [internal/http/payments.go](../internal/http/payments.go) 的 `paymentEngine` 中，以插件 ID 为键注册支付提供方。内置的 `demo-checkout` 仅在演示站点可用。站点所有者在 `/admin/payments` 配置支付渠道；渠道密钥使用站点根密钥加密。

余额支付由核心账本处理，不能由支付提供方替代。

### 回调

支付提供方向以下地址发送 JSON：

```text
POST /api/v1/payments/callback/{channelId}
```

请求体最大 64 KiB。该接口不使用 CSRF 令牌，并拒绝浏览器会话 Cookie。收银页面不会将订单标记为已支付；只有经过验证的回调或向提供方查询的结果才能完成结算。

转发给支付提供方的请求头包括 `X-DS-Timestamp` 和 `X-DS-Signature`。每个支付提供方自行实现 `VerifyCallback`。演示提供方使用 HMAC-SHA256 对 `<timestamp>.<raw body>` 签名，并发送 `X-DS-Signature: v1=<hex digest>`；`X-DS-Timestamp` 是 Unix 时间戳，与当前时间的偏差不能超过 5 分钟。见 [internal/payments/demo.go](../internal/payments/demo.go)。

### 结算与退款

- 重复回调和重复的提供方交易不会重复入账或重复交付。使用相同事件 ID 但内容不同的回调会返回 409。
- 金额不符、逾期到达或重复支付的款项不会触发交付。收到的站点币种资金记入待核对账户。
- 财务人员可在 `/admin/payments` 查询待处理的支付和退款。
- 退款需要 `refund.review` 权限、近期重新验证身份以及 `Idempotency-Key`。退款进入终态后不再改变。

事务按以下顺序加锁：订单、支付记录、账户（排序后）、服务实例。
