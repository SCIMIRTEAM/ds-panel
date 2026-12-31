# HTTP API

网页界面使用 `/api/v1/` 下的同源 API。下文路径省略此前缀。请求和响应类型定义见 [internal/http](../internal/http/) 和 [web/src/portal](../web/src/portal/)。

## 通用约定

- 通过 `GET auth/session` 获取当前会话和 CSRF 令牌。
- 写请求需要同源的 `Origin` 请求头、会话 Cookie 和 `X-CSRF-Token`。如果响应返回了新的 CSRF 令牌，之后使用新令牌。
- 请求体为 JSON；上传附件使用 `multipart/form-data`。
- 金额是以最小货币单位表示的十进制字符串，例如 `"1200"`。时间戳使用带时区的 RFC 3339。
- 订单、支付和服务变更需要 `Idempotency-Key` 请求头，长度为 1–128 个字符，只能包含字母、数字和 `._:-`。重试时使用相同的键和请求体。同一键用于不同请求会返回 409。
- 分页列表使用 `offset`。
- 敏感管理操作需要通过 `POST auth/reauth` 重新验证身份。

## 安装

站点安装完成后，安装接口会关闭。

| 步骤 | 说明 |
| --- | --- |
| `GET install/status` | 设置匿名 Cookie 并返回 `claimCsrf`，或返回已有安装会话的 CSRF 令牌 |
| `POST install/claim` | 通过表单字段 `code` 提交安装码 |
| `POST install/checks` | 运行环境检查；请求体为空 |
| `POST install/database` | 校验数据库配置并返回 `databaseId` |
| `POST install/domain` | 检测域名 A/AAAA 解析并申请 ACME 证书，返回 HTTPS 站点地址 |
| `POST install/site` | 提交站点和管理员信息以供确认（站点名称可选，留空默认 `DS-Panel`） |
| `POST install/submit` | 使用 `requestId` 完成安装 |

## 账号

安装管理员、注册、修改和重置密码时，新密码至少 7 个 Unicode 字符，最多 256 个 UTF-8 字节，须含大写字母、小写字母和符号各至少一个。字母、数字和空白不算符号。无需数字或指定数量的不同字符。密码不能含控制字符或完整邮箱，两次输入须一致。登录不重新校验密码规则。

校验失败返回 HTTP 422。长度不足、缺大写、缺小写和缺符号分别返回 `password_too_short`、`password_upper`、`password_lower` 和 `password_symbol`。

会话闲置 30 分钟或创建满 12 小时后过期。修改用户的角色、密码、多因素认证或状态会使现有会话失效。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `auth/session`、`me` | 会话和 CSRF 令牌；当前用户 |
| POST | `auth/register`、`auth/login`、`auth/challenge` | 注册和登录。启用多因素认证时登录返回 202，通过 `auth/challenge` 完成登录 |
| POST | `auth/reauth`、`auth/recover`、`auth/logout`、`auth/theme` | 重新验证身份、使用恢复令牌重置密码、退出登录、设置 `system`/`light`/`dark` 模式 |
| POST | `me/profile`、`me/password` | 修改显示名称或密码 |
| GET | `me/sessions`、`me/activity` | 查看本人会话和安全活动 |
| POST | `me/sessions/revoke` | 撤销会话 |
| POST | `me/mfa/enroll`、`me/mfa/activate`、`me/mfa/regenerate`、`me/mfa/disable` | 管理多因素认证和恢复码 |
| GET | `admin/users` | 按 `id` 获取用户，或按 `q`、`role` 和 `status` 筛选 |
| POST | `admin/registration`、`admin/users/status`、`admin/users/roles`、`admin/users/revoke` | 配置注册、启用或停用用户、修改角色、撤销会话 |
| POST | `admin/users/recover`、`admin/users/reset-mfa` | 签发密码恢复令牌或重置多因素认证 |
| GET | `admin/audit` | 按 `target`、`action`、`outcome` 或 `request_id` 查询审计日志 |

只有所有者可以管理管理员和其他所有者。系统至少保留一位启用的所有者。

## 商品与订单

站点使用安装时选择的币种。商品按 `month`、`quarter` 或 `year` 计费。报价 15 分钟后过期；未支付订单 30 分钟后过期。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `products`、`admin/products` | 已上架商品；管理端返回全部商品和修订记录 |
| GET | `admin/catalog?accountId=…` | 读取目录缓存、版本、已导入映射、本地分组和同步记录 |
| POST | `admin/catalog/pull`、`admin/catalog/sync` | 提交 `accountId` 拉取完整目录，后者同时同步已导入商品 |
| POST | `admin/catalog/import` | 需近期复核，提交 `accountId`、`revision`、`status`（默认 `draft`，可选 `published`）和 `items`。每项含 `remoteSku`、可选 `group` 和各周期售价 `prices`（最小单位整数字符串）。更新已有资料时只传 `remoteSku` 和对应本地商品标识 `updateId` |
| POST | `admin/products` | 使用 `sku`、`name`、`purchaseLimit` 和 `optionsSchema` 创建；编辑时附带 `id` 和 `version` |
| POST | `admin/products/status` | 附带 `id` 和 `version`，将 `status` 设为 `published`、`offline` 或 `archived` |
| POST | `admin/prices` | 添加价格，参数为 `productId`、`cycle`、`amountMinor`、`renewMinor`、`currency` 和可选的 `validFrom` |
| POST | `admin/mappings` | 使用 `productId`、`accountId`、`remoteSku` 和 `optionMap` 将商品映射到上游 |
| POST | `quotes` | 使用 `productId`、`cycle` 和 `options` 获取报价（没有选项时传 `{}`） |
| POST | `orders` | 根据 `quoteId` 创建订单 |
| GET | `orders`、`admin/orders` | 查询订单列表或详情；支持 `id`、`status` 和 `offset` |
| POST | `orders/cancel`、`admin/orders/cancel` | 使用 `id` 和 `version` 取消订单 |
| POST | `orders/pay` | 检查订单是否可以进行外部支付 |

如果报价返回 `quote_expired` 或 `quote_changed`，请重新获取报价，用户确认后使用新的幂等键创建订单。

## 钱包与支付

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `me/wallet` | 本人余额和账本记录 |
| POST | `me/wallet/topup` | 使用 `amountMinor` 演示充值；需要在演示站点设置 `DS_DEMO_TOPUP=true` |
| POST | `me/wallet/topup-order` | 创建用于外部支付的充值订单 |
| POST | `orders/balance` | 使用 `id` 和 `version` 以余额支付订单 |
| GET | `payments/channels` | 可用的外部支付渠道 |
| POST | `orders/checkout` | 发起外部支付 |
| GET | `orders/payments`、`payments/checkout` | 支付和退款记录；收银状态 |
| POST | `payments/callback/{channelId}` | 支付提供方回调；见[支付](INTEGRATIONS.md#支付) |
| POST | `payments/demo/simulate` | 在演示站点模拟回调 |
| POST | `admin/orders/refund` | 使用 `id`、`version` 和 `reason` 冲正余额支付（`duplicate`、`undelivered`、`reconciliation`、`customer_request`） |
| GET | `admin/payments` | 支付渠道、支付记录、待核对款项和退款 |
| POST | `admin/payments/channels` | 配置渠道和轮换密钥；仅所有者可用 |
| POST | `admin/payments/query`、`admin/payments/refunds/query` | 向支付提供方查询 |
| POST | `admin/payments/refund`、`admin/payments/refunds/resolve` | 退款或处理人工退款 |
| GET | `admin/ledger` | 账本汇总和最近一次对账结果 |
| POST | `admin/ledger/reconcile` | 以 `{}` 为请求体执行对账 |
| POST | `admin/ledger/adjust-check` | 检查调账权限；不会修改余额 |
| GET | `admin/jobs` | 后台任务，每页 50 条 |

## 上游与服务

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `admin/upstreams` | 上游账号、能力和端点 |
| POST | `admin/upstreams` | 创建或编辑上游账号 |
| POST | `admin/upstreams/test` | 只读测试连接：用当前表单值登录并返回 `{ok, groups, products}` 或 `{ok:false, message}` |
| POST | `admin/upstreams/endpoints` | 添加、启用或停用授权端点 |
| POST | `admin/upstreams/mock` | 修改演示站点的模拟行为 |
| GET | `services`、`admin/services` | 查询服务列表，或通过 `id` 读取单个服务 |
| POST | `services/renew` | 创建续费订单 |
| POST | `services/suspend`、`services/resume` | 暂停或恢复本人服务 |
| POST | `services/terminate-request` | 申请终止 |
| POST | `services/sync`、`admin/services/sync` | 将状态刷新加入队列 |
| POST | `admin/services/suspend`、`admin/services/resume`、`admin/services/terminate` | 管理员服务操作 |
| GET | `admin/operations` | 上游操作；筛选参数 `id`、`service`、`state`、`manual` 和 `offset` |
| POST | `admin/operations/lookup`、`admin/operations/link`、`admin/operations/retry`、`admin/operations/refund`、`admin/operations/close` | 处理结果不确定的操作 |

`POST admin/upstreams` 支持 `pluginId` 为 `mofang-finance` 或 `mofang-v10`。提交 `name`、`status`、`endpointId`、`username`、`apiSecret` 和可选的 `timeoutSeconds`（3 至 60）。魔方财务支持 `apiMode`（默认 `auto`，可选 `legacy`、`v1`）；魔方 V10 支持 `gateway`（留空默认余额 `credit`，支持字母、数字、下划线和短横线，编辑时省略保留原值）和 `operatePassword`。编辑时带上 `id` 和 `version`，凭据留空保留原值。读取时 `mofang` 只包含非敏感配置和凭据是否已配置，能力集中 `terminationRequest` 表示支持申请停用。`POST admin/services/terminate` 对魔方 V10 提交上游停用申请（非立即删除），对魔方财务返回不支持。目录接口缺失时拉取返回 422 和 `catalog_unsupported`。

`POST admin/upstreams/test` 支持 `mofang-finance`、`mofang-v10` 和 `generic-rest`。提交表单中的 `pluginId`、`endpointId`、`username`、`apiSecret` 及对应配置（`apiMode`、`timeoutSeconds` 或 `rest`），编辑已有账号可带 `id` 并在 `apiSecret` 留空时读取已保存密钥。填入新密钥或操作密码时要求近期身份复核（与 `POST admin/upstreams` 一致）。测试只发起登录和目录读取，不修改本地账号数据，也不下单。成功返回 `{"ok":true,"groups":N,"products":M}`；失败返回 HTTP 200 与 `{"ok":false,"message":"登录失败",...}` 等具体原因。

拉取失败返回 HTTP 502 `{"error":"catalog_failed","message":"…","category":"…","stage":"…"}`，`message` 为简短中文原因。失败原因同时写入 `upstream_catalogs` 的最近错误字段，刷新后可通过 `GET admin/catalog` 的 `lastError` 和 `GET admin/upstreams` 的 `lastCatalogError` 读取，下一次完整拉取成功后清除；定时/手动同步失败记录中的 `error` 字段同样包含该原因。服务端日志只记录账号 ID、阶段、错误类别与 HTTP 状态，不记录密钥、JWT、密码或响应正文。

## 插件与市场

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `admin/plugins` | 插件、可信密钥和端点；使用 `id` 查看详情 |
| POST | `admin/plugins/keys`、`admin/plugins/keys/revoke` | 添加或撤销可信发布者密钥 |
| POST | `admin/plugins/endpoints` | 管理插件端点 |
| POST | `admin/plugins/import` | 校验并暂存已签名的包 |
| POST | `admin/plugins/grants` | 设置插件版本的权限 |
| POST | `admin/plugins/settings`、`admin/plugins/settings/restore`、`admin/plugins/test` | 保存、恢复或测试设置 |
| POST | `admin/plugins/enable`、`admin/plugins/disable`、`admin/plugins/isolate`、`admin/plugins/upgrade`、`admin/plugins/uninstall` | 更改插件状态 |
| POST | `admin/plugins/preview` | 预览主题 |
| GET | `admin/plugins/events` | 事件投递记录；筛选参数 `plugin`、`state` 和 `offset` |
| POST | `admin/plugins/events/replay` | 重新投递事件 |
| GET | `admin/plugins/market` | 市场配置和目录条目 |
| POST | `admin/plugins/market/config`、`admin/plugins/market/refresh`、`admin/plugins/market/review`、`admin/plugins/market/install` | 配置、刷新、审核并从市场安装 |
| GET | `home/appearance`、`appearance`、`admin/appearance` | 首页、用户中心与管理后台外观 |
| GET | `admin/themes` | 查询三区域主题绑定与已安装主题 |
| POST | `admin/themes/bind` | 按区域（`home`/`portal`/`admin`）绑定主题或传空 `pluginId` 恢复内置默认 |

## 工单与公告

附件每个最大 5 MiB，每条消息最多 5 个，每个工单最多 20 个。允许 PNG、JPEG、WebP、PDF 和纯文本。文件保存在 `<data>/attachments/`，每次下载都会检查访问权限。工单内部备注及其附件对客户不可见。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET、POST | `tickets` | 查询或创建本人工单 |
| POST | `tickets/reply`、`tickets/state` | 回复或关闭本人工单 |
| POST | `tickets/attachments`、`admin/tickets/attachments` | 上传附件 |
| GET | `tickets/attachments/{id}` | 下载附件 |
| GET | `admin/tickets` | 客服队列和工单详情 |
| POST | `admin/tickets/reply`、`admin/tickets/assign`、`admin/tickets/state` | 公开回复或添加内部备注、分配、关闭或重新打开 |
| GET | `announcements` | 有效公告：访客可见 `public`，登录用户还可看到 `authenticated` |
| GET、POST | `admin/announcements` | 查询、创建或编辑公告 |
| POST | `admin/announcements/publish`、`admin/announcements/withdraw` | 立即发布或定时发布；撤回 |
| GET | `admin/overview` | 管理概览 |

## 系统升级

仅具有 `site.manage` 权限的账号（管理员、站点所有者）可用；所有非 GET 请求需携带 CSRF 令牌。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `admin/upgrade` | 当前构建信息、部署方式与限制、更新设置、缓存的更新检查、当前任务状态与升级历史 |
| GET | `admin/upgrade/status` | 升级/回滚任务实时步骤、日志与历史记录（轮询接口） |
| POST | `admin/upgrade/check` | 强制检查更新（受更新源开关、缓存与限流约束） |
| PUT | `admin/upgrade/settings` | 保存更新源 URL、渠道（`stable` / `prerelease`）、检查开关与额外可信公钥 |
| POST | `admin/upgrade/apply` | 启动在线升级（`version`、`allowDowngrade`），返回 202 与初始任务状态 |
| POST | `admin/upgrade/rollback` | 启动回滚至上一版本二进制备份（`force` 可选），返回 202 与初始任务状态 |

## 站点设置

公开接口仅返回允许公开的品牌与展示字段；管理接口需要 `site.manage` 权限，写操作需携带同源 `Origin`、会话 Cookie 与 `X-CSRF-Token`，并记录审计日志。详细说明见 [SITE.md](SITE.md)。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `site` | 公开读取站点基础设置（安装前返回默认值） |
| GET | `admin/site-settings` | 管理员读取当前站点设置（含乐观锁 `revision`） |
| PUT | `admin/site-settings` | 更新可写设置字段；结算币种 `currency` 不可改，传入不一致的 `revision` 返回 409 |
| POST | `admin/site-settings/assets/{kind}` | `multipart/form-data`（字段 `file`）上传 `logo-light`、`logo-dark` 或 `favicon`（最大 2 MiB，仅 PNG/JPEG/WebP/清洗后的 SVG），返回更新后的设置 |
| DELETE | `admin/site-settings/assets/{kind}` | 恢复指定图片为默认并清理旧文件，返回更新后的设置 |
| GET | `admin/site-settings/mail-preview?template=…` | 预览邮件模板（`welcome`、`password_reset`、`order_notice`），返回 `subject`、`text`、`html` |

品牌图片静态读取路径位于站点根路径 `GET /site-assets/{kind}?v=…`（无 `/api/v1/` 前缀），附带版本参数防止旧图缓存，并设置 `X-Content-Type-Options: nosniff` 与沙箱 CSP。
