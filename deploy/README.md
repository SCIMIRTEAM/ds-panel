# DS-Panel 部署与接口手册

**v0.1.0-rc1** · [Linux Compose](#linux-compose) · [原生构建](#linux-和-windows-原生版) · [数据库授权](#原生数据库与反代) · [升级](../docs/ops/upgrade.md) · [备份与恢复](../docs/ops/backup-restore.md) · [监测](../docs/ops/monitoring.md)

Linux 原生构建与 PostgreSQL 测试已通过。Compose 实际启动、Windows 真机运行及两个安装脚本的全流程均为实验性。

每个站点需要独立的空数据库、数据卷和根密钥。先确定规范访问地址，再进行安装。演示与正式环境相互独立，环境在安装后固定。正常启动不会重新初始化或自动运行迁移。

## 已有站点升级

新站点在同一安装事务中顺序执行 001、002、003、004、005、006、007、008、009、010。已有站点需要停服备份，在原服务身份下用新版程序执行一次 `ds-panel migrate`。升级从原加密配置读取目标库、证书和运行账号，另行提供 `DS_DB_USER` 与 `DS_DB_PASSWORD_FILE` 指向原 schema 所有者及其私有凭据文件。原有数据路径、根密钥及双标记必须匹配。请勿重跑初始化。升级完成后卸载迁移凭据，再以运行账号启动。

随包 Compose 在 `deploy/` 中执行以下命令。保留原项目名、端口、卷及规范地址。请先确认数据库进程健康。

```sh
docker compose stop app
docker compose build app
docker compose -f docker-compose.yml -f install.yml run --rm --no-deps app migrate
docker compose up -d app
```

升级程序取得本机排他锁与库内咨询锁，检查版本和摘要，在单一事务中迁移。重复执行已完成的迁移不会新建用户。普通服务检测到旧版本时只进入维护状态。失败后核对版本、权限与备份，禁止通过删除安装标记重试。回退需同时还原同一时间点的数据库、状态文件和对应程序版本。

## Linux Compose

在 `deploy/` 下使用 Docker Compose v2。默认端口为应用 8080、PostgreSQL 55432，均仅绑定主机回环。应用使用 Linux 主机网络保留真实来源，避免把网桥地址误判为回环。安装前确认两个端口空闲，按需将 `.env.example` 复制为 `.env` 调整端口。

也可从仓库根目录运行 `bash scripts/install.sh` 自动执行首次启动步骤。用 `bash scripts/install.sh --help` 查看参数。脚本完成后直接进入向导，无需重复执行下方初始化命令。

首次在空白环境执行以下命令。

```sh
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
docker compose ps
```

第二条命令需要交互终端。一次性 setup 容器无网络且关闭日志驱动，生成数据库随机凭据并将安装码显示一次。请勿重定向或记录终端输出。访问 [本机向导](http://127.0.0.1:8080/install)，15 分钟内提交安装码。远程主机可使用本地端口转发并保持浏览器访问地址和端口一致。

打开向导后，完成环境检查，选择随包数据库，设置站点、环境和首位管理员。确认页只列出公开配置。确认成功后会进入登录页。请随即执行以下命令移除首次安装挂载。

```sh
docker compose up -d --force-recreate db app
```

此后日常启动使用 `docker compose up -d db app`。应用只挂载数据卷 `data` 和只读根密钥卷 `keys`。数据库管理员凭据位于 `db-admin`，不会交给应用。安装覆盖文件 `install.yml` 仅在首次启动时挂载 `db-auth`，由 `init-db.sql` 在新建的 PostgreSQL 17 数据卷 `pgdata` 中创建两个独立账号。保留各卷并单独保护离线凭据，勿用删除卷修复故障。已有数据卷不会执行初始化脚本。

安装码过期可执行 `docker compose run --rm --no-deps setup reissue-code`。如安装中断，需要数据库连接，请在运行中的应用容器执行 `docker compose exec app ds-panel recover`。

## Linux 和 Windows 原生版

从仓库根目录构建。使用 Node.js 24、npm、Go 1.27，顺序如下。

```sh
cd web
npm ci
npm run build
cd ..
go build -trimpath -o bin/ds-panel ./cmd/ds-panel
```

Windows 构建命令为 `go build -trimpath -o ds-panel.exe ./cmd/ds-panel`。管理员可用 `.\scripts\install.ps1 -Source .\ds-panel.exe -ServiceMode Task` 注册计划任务。配置机器级数据库变量后，按脚本提示手动初始化并启动，见[快速开始](../README.zh-CN.md#快速开始)。

Linux 示例使用本机 PostgreSQL。请先按[数据库授权说明](#原生数据库与反代)准备空库与账号，再从仓库根目录用同一服务账号执行以下命令，在向导中选择外部数据库。

```sh
export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve
```

默认命令为 `serve`，未设置环境变量时相对工作目录使用 `data` 与 `secrets/root.key`。后文的原生命令 `ds-panel` 在上述 Linux 示例中写作 `./bin/ds-panel`，并沿用导出的路径。使用绝对路径可避免服务管理器工作目录变化。Windows 下请用专用账户，密钥和引导文件使用该账户独享的 ACL。Linux 密钥文件权限为 0600，可降至 0400。不要把密钥放进数据卷或静态目录。

- `init` 仅接受新建或空的数据根和未占用的密钥路径。初始化中断后先核对已有文件，不能直接覆盖。
- `reissue-code` 使用与初始化相同的路径参数。安装码过期、会话失效或进程重启后如已用码，重新签发并刷新向导。安装码和安装会话各自有效 15 分钟。
- `health` 检查本机监听端口的 `/healthz`，只表示进程存活。未引导时根页面展示组件演示，`/install` 不会接受安装码。
- `state/` 必须可写才能持久化作废安装码。整个数据卷只读时先恢复挂载权限并重试。已领取后，向导可报告目录只读和同卷替换失败。剩余空间低于 64 MiB 阻断，低于 1 GiB 警告。Windows 不主动访问外部授时源，请人工确认系统时间同步。

## 原生数据库与反代

在服务主机配置数据库目标，随包模式使用 `DS_DB_*`，外部模式使用 `DS_EXTERNAL_DB_*`。浏览器不能自行指定授权范围。未配置目标时会阻断安装。完成后可以卸载数据库凭据文件并移除这些变量，普通服务从加密文件读取运行连接。

数据库须为 PostgreSQL 15 以上版本（含 15）、UTF-8 编码，并允许至少两个并发连接。使用两个独立登录角色，用户名与专用 schema 使用小写字母、数字及下划线，且不以数字开头。迁移角色需拥有空 schema 及其创建与使用权限，或拥有数据库的 CREATE 权限以新建 schema。运行角色不得拥有对象、管理权限、其他角色成员身份、数据库 CREATE 或 TEMP 权限，也不得在任何 schema 中创建对象。请检查 PUBLIC 的隐式授权。下面给出已创建专用库及两个独立角色后的授权示例，请由数据库管理员连接目标库执行。

```sql
REVOKE CREATE, TEMPORARY ON DATABASE ds_panel FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ds_panel AUTHORIZATION ds_migration;
```

运行账号的表级权限由安装事务授予。迁移凭据不写入站点配置。外部模式须在浏览器内输入两组凭据，非回环连接必须选择 verify-full，可上传 PEM 格式的 CA 证书（最大 64 KiB），不接受私钥或服务端文件路径。

| 环境变量 | 用途 |
| --- | --- |
| `DS_DB_ADDR` | 唯一授权的 IP 和端口，例如 `127.0.0.1:5432`。不接受主机名、连接串或多目标 |
| `DS_DB_NAME`、`DS_DB_USER` | 已存在的数据库及安装时的迁移账号 |
| `DS_DB_PASSWORD_FILE` | 独立私有文件的路径，内容为一行凭据。Linux 使用 0400 或 0600，Windows 使用仅服务账户可读的 ACL |
| `DS_DB_SCHEMA` | 专用 schema，默认为 `ds_panel` |
| `DS_DB_RUNTIME_USER`、`DS_DB_RUNTIME_PASSWORD_FILE` | 运行账号及独立私有凭据文件路径，权限同上 |
| `DS_EXTERNAL_DB_ADDR`、`DS_EXTERNAL_DB_NAME` | 本机授权的外部库固定 IP 和端口、库名。必须同时配置 |
| `DS_EXTERNAL_DB_HOST` | 外部库向导填写的主机及证书名称，省略时填写授权 IP。实际连接始终固定到授权 IP |
| `DS_DB_TLS_NAME`、`DS_DB_CA_FILE` | 证书名称和可选的 PEM CA 文件。非回环目标始终使用 verify-full，默认校验固定 IP 并使用系统证书库。证书名称不参与选址 |
| `DS_LISTEN`、`DS_ORIGIN`、`DS_TRUSTED_PROXY` | 等价于 `--listen`、`--origin`、`--trusted-proxy` |

默认只允许从回环直连 `http://127.0.0.1:8080`。在同机反代上终止 TLS 时，设置 `DS_ORIGIN=https://panel.example.invalid` 和 `DS_TRUSTED_PROXY=127.0.0.1`，替换为实际站点及反代来源。来源也可为受控的窄 CIDR。代理须覆盖 Host 为规范外部主机名并覆盖 X-Forwarded-Proto 为 https，保留浏览器 Origin。限制后端端口仅反代可达，禁止记录请求体、Cookie 和令牌。只有来自可信地址且满足上述条件的请求可访问向导。

安装 API 使用同源的 `/api/v1/install/` 前缀。`GET status` 在待领取阶段下发匿名 Cookie 和 `claimCsrf`，在有效安装会话下恢复 CSRF 令牌。`POST claim` 携带该匿名 Cookie、`X-CSRF-Token` 和唯一表单字段 `code`，`POST checks` 要求空请求体、会话 Cookie 和 `X-CSRF-Token`。写请求均核对 Origin。检测不回显凭据或原始数据库错误。

## 安装、恢复和登录

- 安装会话提交 `POST database` 校验配置并领取临时数据库引用。接着 `POST site` 提交站点和首管信息，返回非敏感摘要及确认标识。最后 `POST submit` 只携带 `requestId`。这三步使用 JSON、安装 Cookie 和 `X-CSRF-Token`。刷新页面需要从检测继续，进程重启需本机重新签发。并发确认或重复提交返回 409。
- 站点根密钥单独保管。将 `state/runtime.enc`、`state/install.lock` 和数据库做一致性备份，另外离线备份根密钥。保留 `state/bootstrap.guard` 文件作为本机排他锁。请勿手工编辑或移除安装证据。
- 出现 DS-I301 时核对密钥、文件权限、规范地址、数据库连通性和双标记。若有 `state/install.pending` 或提示 DS-I302，在本机以原服务身份和相同路径执行 `ds-panel recover`。程序会验证密钥与批次，并在数据库咨询锁内核实状态。DS-I303 表示事务未提交，旧会话已作废，可执行 `ds-panel reissue-code` 重试。DS-I304 表示已提交并完成文件发布。若无可靠待完成文件或标记不匹配，停止安装并从同批备份恢复。DS-I305 表示安装目标含有来源不明的数据，将持续阻断当前引导。请在本机检查并换用已授权的独立空库，随后重新签发安装码。没有公开恢复接口。
- 安装成功后 `/install` 和安装 API 关闭。访问 `/login` 后由 `GET /api/v1/auth/session` 获取会话信息和 CSRF 令牌。`POST /api/v1/auth/login` 接收 JSON，登录后更换会话标识。`POST /api/v1/auth/logout` 为空请求体，撤销服务端会话。`POST /api/v1/auth/theme` 仅接受登录账号本人的 system、light 或 dark 偏好。三者都校验 Origin 与 CSRF。会话空闲 30 分钟或达到 12 小时即过期。首次登录可通过安全中心绑定验证器。

## 账号与权限

公开注册默认关闭。所有者或管理员在 `/admin` 复核身份后方可开启。访客通过 `/register` 注册，默认获得普通用户角色。个人中心 `/account` 支持显示名称、修改密码、管理会话、验证器和查看本人安全活动。规范邮箱用作登录标识。

- 所有用户写操作使用 JSON POST，需同源、Cookie 和 `X-CSRF-Token`。登录、挑战、复核与凭据轮换后，使用响应中的新 CSRF 值。旧账号会话在角色、密码、MFA 或状态变化后失效。后台修改角色会要求目标用户重新登录。
- 注册、登录、密码恢复、改密、身份复核和动态码按操作与账号每分钟最多 8 次，同一连接来源合计每分钟最多 24 次。采用单进程内存限速，重启重置。反代后的请求共享直接代理的来源额度，不信任任意转发 IP。
- 身份复核有效 5 分钟，已绑定 MFA 时还需当前动态码或未使用的恢复码。每个动态码时间步只接受一次。绑定后离线保存 10 组一次性恢复码。重新生成后旧码失效。
- 无邮件渠道时，仅能由另一名有权限的管理人员核实身份后在用户详情中签发恢复令牌，选择固定原因并通过安全渠道单独交付。令牌 15 分钟内可使用一次，重新签发会替换旧令牌。在 `/recover` 完成密码重设后仍需验证原 MFA。遗失验证器且没有可用恢复码时，单独执行受审计的 MFA 重置。请妥善保管所有者凭据及离线恢复码，避免唯一所有者失去登录能力。
- 管理员可管理普通及业务角色账号。仅所有者可管理管理员或其他所有者，系统保留至少一位启用的所有者。用户管理与站点审计页面仅向具有对应权限的账号开放。财务和所有者可以复核身份并指定对象和原因后验证调账权限，调账校验本身不会更改余额。

### 同源接口

下表省略 `/api/v1/` 前缀。用户搜索、审计查询每页 50 项，使用 `offset` 翻页。请关闭请求体和认证头日志，浏览器一次性展示的凭据不得放入 URL 或持久化存储。

| 方法 | 路径 | 用途 |
|---|---|---|
| GET | `auth/session`、`me` | 登录状态与 CSRF、本人资料 |
| POST | `auth/register`、`auth/login`、`auth/challenge` | 注册和登录。启用 MFA 时登录返回 202，二步挑战 5 分钟有效 |
| POST | `auth/reauth`、`auth/recover`、`auth/logout`、`auth/theme` | 复核、使用人工恢复令牌、登出及外观设置 |
| POST | `me/profile`、`me/password` | 修改显示名称和密码 |
| GET | `me/sessions`、`me/activity` | 本人活跃会话和安全摘要 |
| POST | `me/sessions/revoke` | 按会话 ID 撤销或撤销全部其他会话 |
| POST | `me/mfa/enroll`、`me/mfa/activate`、`me/mfa/regenerate`、`me/mfa/disable` | 绑定准备、验证激活、更新恢复码、解绑 |
| GET | `admin/users` | 按 id 查看详情，或按 q、role、status 筛选，sort、direction 排序 |
| POST | `admin/registration`、`admin/users/status`、`admin/users/roles`、`admin/users/revoke` | 注册设置、启停账号、角色、撤销所有会话 |
| POST | `admin/users/recover`、`admin/users/reset-mfa` | 人工恢复和多因素重置 |
| POST | `admin/ledger/adjust-check` | 调账权限校验，原因限 duplicate 或 reconciliation |
| GET | `admin/audit` | 只读查询，支持 target、action、outcome、request_id |

## 商品、报价与未付订单

拥有商品管理权限的运营、管理员或所有者可以在 `/admin/products` 新建商品。先创建启用的通用上游账号，保存商品草稿，再追加价格与映射。至少一个周期已有生效价格，且最新映射指向启用的账号时，才可上架。这里的账号仅标记资源归属，没有网络地址和凭据，也不进行外部调用。

- 站点沿用安装时确定的结算币种。价格按最小单位输入，JPY 和 KRW 展示整数，其余支持的币种展示两位小数。每个周期取生效时间已到且修订号最大的价格。未来生效的低版本不会覆盖后来追加的高版本。
- 每个选项必须从白名单中选一个值，同周期所有配置同价。映射只转换选项字段名，省略的字段沿用原名。修改在售商品的选项会自动下架，须核对映射并重新上架。归档不可逆。下架与归档均保留历史修订、订单和明细。
- 用户在 `/shop` 选配并核对报价，报价有效 15 分钟。价格或映射修订变化、商品版本变化、报价过期均要求重新获取报价并确认。每单新购一份。限购按用户和商品计算，0 表示不限，取消或到期的未付订单释放名额。
- `/orders` 只展示本人的订单。未付订单自创建起 30 分钟有效，到期状态按数据库时钟在读取及写入校验时判定。外部付款预检在正式站无启用渠道时返回 `payment_unconfigured`。余额支付使用独立的站内结算接口。外部收款见[支付契约](#支付契约可信回调与异常款处置)。不提供手工标记已付的操作。
- `/admin/orders` 向客服提供脱敏摘要，隐藏用户编号与配置。运营、财务、管理员及所有者可按用户编号查询完整订单。只有管理员和所有者可以代用户取消未付订单。

### 交易接口

以下路径均在 `/api/v1/` 下，沿用登录会话、同源与 CSRF 校验。写请求使用 JSON。金额字段 `amountMinor`、`renewMinor` 必须是十进制整数字符串。时间使用带时区的 RFC 3339 字符串。

| 方法 | 路径 | 参数与行为 |
|---|---|---|
| GET | `products`、`admin/products` | 商城仅返回已上架商品和生效价格。管理端另含全部修订及占位账号 |
| POST | `admin/products` | `sku`、`name`、`purchaseLimit`、`optionsSchema`（选项名到允许值数组的对象）。编辑需带 `id` 和 `version` |
| POST | `admin/products/status` | `id`、`version`、`status`，状态取 published、offline、archived |
| POST | `admin/prices` | `productId`、`cycle`（month、quarter、year）、两种金额和 `currency`，可选 `validFrom` |
| POST | `admin/upstreams` | `name` 和 `status`（enabled、disabled）。编辑需带 `id` 和 `version` |
| POST | `admin/mappings` | `productId`、`accountId`、`remoteSku`、`optionMap` |
| POST | `quotes` | `productId`、`cycle`、`options`，无选项时传空对象 |
| POST | `orders` | 只接受 `quoteId`。必须提供单一 `Idempotency-Key` 请求头，限 1 至 128 个英文字母、数字或 `._:-` |
| GET | `orders`、`admin/orders` | 可传 `id`、`status`、`offset`，每页 30 条。后台可按 `orderNo` 和有权查看的 `user` 编号筛选 |
| POST | `orders/cancel`、`admin/orders/cancel`、`orders/pay` | 提交 `id` 和列表中的 `version`。付款条件检查只对订单本人开放 |

下单响应丢失时，保留原报价 ID 和同一幂等键重试，返回原订单的当前状态。相同账号用同一键提交不同报价会收到 HTTP 409 和 `idempotency_conflict`。收到 `quote_expired` 或 `quote_changed` 时，向用户展示新报价，确认后使用新键。已生成订单的报价不能换键再下单。

## 余额与账本

升级至 004 会保留已有商品和订单，按站点币种创建渠道清算、销售待结算及所有用户的零余额账户。新用户在注册事务中自动开户。升级前先排空写入，备份同一时间点的数据库、配置及密钥。升级后核对账本再开放交易。已有交易时禁止用过期备份覆盖线上资金记录。

### 演示充值与支付

演示充值默认关闭。仅在安装时选定 `demo` 的独立站点，设置服务环境变量 `DS_DEMO_TOPUP=true` 后重启服务。Compose 可修改 `.env` 并执行 `docker compose up -d app`。正式站即使误设此开关也拒绝演示充值。关闭开关不会删除历史记录或改变已记账余额。

用户在 `/wallet` 查看可用余额、冻结额和本人流水。演示充值按币种主单位输入，页面会确认实际入账金额。充值单由演示渠道结算，不能用余额给自己充值。在 `/orders` 选择未付新购单，核对可用余额后确认支付。付款成功后可在服务实例和操作时间线中跟踪交付进度。

### 资金管理与对账

财务和所有者可在订单管理页选择整单冲正，核对用户、订单号与金额，选择原因并完成近期身份验证。冲正会生成反向分录及退款记录，原交易保持不变。已支付且未交付的新购单退回原钱包。充值单冲正需有足额可用余额，余额不足时拒绝冲正并保留原交易，需人工核实。没有任意增减余额的接口。

在 `/admin/ledger` 执行对账。按当前币种核对每笔分录、账户快照、订单、成功支付与冲正关联。每次运行保存核对时间、操作者、请求编号及差异明细，管理页展示最近十次。若发现差异，暂停该币种的充值、付款和冲正。按对象和请求编号核查来源，修复后再次执行对账，全部一致才会解除暂停。禁止直接改余额、删除或覆盖历史分录来消除差异。

### 发件箱与任务

`serve` 在安装状态有效时自动消费任务，不需要单独的任务进程。每次记账同事务创建发件箱事件和两个独立订阅任务，分别追加订单时间线、核对并记录结算凭据。每个任务使用 30 秒租约，支持续租。进程中断后其他工作者可领取未执行或租约过期的任务。重新投递不会重复记账。失败重试间隔依次为 2、4、8、16 秒，第五次失败进入待处理队列并记录 `outbox.review` 审计。财务和所有者在账本页切换到「任务队列」查看事件和任务编号、尝试次数、投递状态与租约期限。待处理项需按事件核对，不能通过重复发起支付解决。

### 接口约定

以下路径使用 `/api/v1/` 前缀。所有写请求使用同源 JSON POST、登录会话和 `X-CSRF-Token`。充值、支付、冲正必须附带 `Idempotency-Key`，规则同下单。重试使用原请求体和原键，返回同一订单及当前状态，载荷不同返回 HTTP 409。服务端按订单快照结算。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `me/wallet` | 本人账户与流水，支持 `offset`，每页 30 条 |
| POST | `me/wallet/topup` | 仅限开启演示充值的演示站，`amountMinor` 为最小单位正整数字符串 |
| POST | `orders/balance` | 提交本人订单 `id` 与 `version` |
| POST | `admin/orders/refund` | 提交订单 `id`、`version`、`reason`，原因可选 duplicate、undelivered、reconciliation、customer_request |
| GET | `admin/ledger` | 资金汇总、冻结状态与最近对账结果 |
| POST | `admin/ledger/reconcile` | 请求体为空对象，生成并保存新报告 |
| GET | `admin/jobs` | 订阅与任务状态，支持 `offset`，每页 50 条，待处理优先 |

## 上游最小闭环与服务生命周期

升级至 005 会保留已有用户、商品、订单与账本记录，新增服务实例（`services`）、不可变上游操作（`service_operations`）、操作时间线（`service_operation_events`）、人工处置审计（`manual_interventions`）、合并状态同步队列（`service_sync_queue`）以及演示环境专用的 Mock 持久化表。运行角色遵循最小权限：禁止删除实例、操作、时间线和人工处置记录，数据库触发器同时保护已终止实例不被复活、已分配远端标识不被篡改、正式站无法写入或启用 Mock 适配器。

### 适配器与演示环境边界

- 所有上游变更共用持久化后的 `operationId`、`idempotencyKey`（`request_key`）、`serviceId` 与 `expectedVersion`，首次请求前落库，同一实例同一时刻至多存在一个未决变更，重试严格复用原操作键与冻结载荷，绝不按新价格或新映射重构旧请求。
- 内置 `Mock` 适配器无任何网络调用，仅用于安装时选定 `demo` 的演示或测试站点，持久化保存操作键、虚拟时钟、远端实例号与操作历史，进程重启后对查结果不丢失。支持在 `/admin/upstreams` 切换演练模式：`immediate`（立即成功）、`delayed`（延迟完成）、`quota_exceeded`（额度不足）、`disconnect`（已受理但断连）、`out_of_order`（乱序同步），并可控制恢复能力、对查能力、未识别状态与虚拟时钟推进。
- **正式站严禁启用 Mock / 演示适配器**：非演示站点的服务端接口（返回 HTTP 403 `mock_forbidden`）、适配器注册表及 PostgreSQL 触发器均会拒绝配置或启用 `mock` 适配器。

### 开通、续费、暂停、恢复、终止与同步

- **开通与续费**：当映射指向有效非占位上游适配器的订单完成余额支付后，发件箱向 `delivery` 订阅者投递事件，在短事务内幂等创建本地待开通实例与操作记录，再由后台工作池在数据库事务外调用适配器。续费订单冻结原到期时间，必须由远端确认新到期时间严格晚于原到期时间才判定成功；商品下架不影响存量实例续费。
- **暂停与恢复**：核对业务原因码。因风控（`risk_control`）暂停的实例不会因续费自动解封，普通用户无法自助恢复，管理员也必须选择 `risk_cleared` 核验放行；因欠费（`overdue`）暂停的实例在续费生效且上游支持恢复时自动排队恢复。上游不支持恢复时明确返回 `resume_not_supported`，不自动新开实例。
- **终止**：区分用户终止申请（`service.use`）与运营执行终止（`service.terminate`）两项权限，均要求近期身份复核（reauth）与输入精确实例编号二次确认，并绑定独立终止意图号。进入 `terminating` 后立即阻止新续费及未付续费单支付。仅远端明确确认后本地封存为 `terminated`；单次查无记录不等于已删除；终止结果不明时不自动重发。
- **状态同步**：后台按账号配置周期（默认 15 分钟）分批调度活跃、暂停与待核对实例，手动刷新合并至同一队列并按账号限流。单调性与版本保护拒绝旧修订或早于最近变更/观测时间的快照，旧状态绝不复活已终止实例；未知远端状态展示「待核对」并保留上次可信状态，不自动终止或退款。

### 断连对查与人工处置

- 请求可能已送达（如断连或租约过期接管）时，后台先调用 `LookupOperation` 对查，按 `5s / 30s / 2m / 10m` 加随机抖动退避并遵守 `RetryAfter`，超过 30 分钟或上游不支持对查则转入 `manual` 人工处置。
- 管理后台 `/admin/services` 的「人工处置」视图展示关联订单、操作键、上游账号、远端引用、最后状态、错误码、重试/对查次数与完整时间线，仅提供四个受审计动作：**重新查询**、**核实后关联已有远端资源**（需经 `SyncStatus` 证实存在且校验账号与远端 ID 唯一性）、**确认未执行后按原键重试**、**确认未执行后触发整单退款**（需 `refund.review` 与身份复核，且与重试互斥）。系统不提供直接编辑支付结果或远端成功状态的入口。

### 上游与实例接口

以下路径均位于 `/api/v1/` 下，沿用同源、登录会话与 `X-CSRF-Token` 校验；变更接口需单一 `Idempotency-Key`，高风险动作要求近期身份复核。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `services`、`admin/services` | 本人实例或后台全量实例列表与详情（按 `id` 含操作时间线） |
| POST | `services/renew` | 为本人实例创建续费订单（冻结原到期时间，终止中阻止） |
| POST | `services/suspend`、`services/resume` | 本人自主暂停与非风控恢复 |
| POST | `services/terminate-request` | 本人提交终止申请（需身份复核与实例编号二次确认） |
| POST | `services/sync`、`admin/services/sync` | 手动刷新，合并到共享同步队列 |
| GET | `admin/upstreams` | 上游账号列表、能力摘要及演示环境 Mock 状态 |
| POST | `admin/upstreams/mock` | 仅演示站可用：调整 Mock 行为模式、能力开关或推进虚拟时钟 |
| GET | `admin/operations` | 上游操作队列与人工处置清单（支持 `id`、`service`、`state`、`manual`、`offset`） |
| POST | `admin/services/suspend`、`admin/services/resume` | 管理员按业务原因码暂停与恢复实例 |
| POST | `admin/services/terminate` | 运营/所有者执行上游终止（需 `service.terminate`、身份复核与二次确认） |
| POST | `admin/operations/lookup`、`admin/operations/link` | 人工重新查询、核实后关联已有远端资源（含唯一性与存在性校验） |
| POST | `admin/operations/retry`、`admin/operations/refund` | 确认未执行后按原键重试，或由财务/所有者触发整单退款 |

## 插件宿主、信任根与 WebAssembly 沙箱

升级至 006 会保留已有用户、商品、订单、账本、实例与操作数据，新增信任根（`trusted_keys`）、受控 HTTPS 端点（`authorized_endpoints`）、插件与版本表（`plugins`、`plugin_versions`）、按版本能力授权（`plugin_grants`）、追加式设置修订历史（`plugin_settings`）、按插件隔离的私有 KV（`plugin_kv`、`plugin_kv_backups`）、有序异步事件队列（`plugin_events`、`plugin_event_deliveries`）及调用观测表（`plugin_invocations`）。运行角色继续遵循最小权限，禁止篡改历史设置修订、事件原文与调用审计记录。

### 信任根与离线包核验

- 离线导入仅接受 `.zip` 插件包及对应的 Ed25519 外部签名信封（覆盖 `packageDigest`、`id`、`version`、`keyId`、`publisher`、`size`、`revoked`）。解包前严格拒绝绝对路径、目录穿越（`..`）、符号链接、重复路径及超限文件数或体积。
- `manifest.json` 严格校验 UTF-8 无重复键、反域名插件 ID、SemVer 版本、`api` 与 `core` 兼容范围、能力声明、钩子/事件/插槽声明及依赖图（检测缺失、冲突与循环依赖并计算安装顺序）。
- **正式站（`production`）强制签名与信任根边界**：不内置任何测试公钥，服务端与数据库约束同时拒绝未签名插件包和 `isTestKey=true` 测试密钥；仅演示环境（`demo`）允许管理员复核身份后临时登记标记为 `TEST-ONLY` 的演示公钥用于本地演练。

### WebAssembly 沙箱与最小授权

- 内置纯 Go `wazero` 运行时（无 CGO，Linux 与 Windows 原生跨平台构建一致），不挂载通用 WASI，插件无权直接读取文件系统、环境变量、数据库或任意原始套接字。
- 每次调用独立实例化，默认执行线性内存上限 32 MiB、单次响应上限 256 KiB、单插件并发上限 2、超时强制中断（可可靠中止死循环模块）、单次宿主调用上限 32、私有 KV 配额限制与连续失败熔断。
- 有效权限按「清单请求 ∩ 管理员按版本授予 ∩ 当前调用场景允许」取交集，拒绝优先；越权请求会被拦截并记录在调用观测与插件最近失败摘要中。

### 设置 Schema、加密凭据与生命周期

- 支持 JSON Schema 2020-12 受限子集（根对象、`additionalProperties: false`、`required`、`enum`、长度与整数范围、`default`、`if/then/else`、`dependentRequired`、本地 `$ref`、`x-ui` 与 `x-secret`，禁用远程 `$ref`）。服务端为权威校验，后台 `/admin/plugins` 按同一结构动态渲染。
- 标记 `x-secret` 的凭据使用站点根密钥经 AES-256-GCM 独立封存至 `secrets` 表，接口仅返回是否已配置与轮换时间，绝不回传明文；保存携带修订号检测并发覆盖（HTTP 409 返回差异，敏感项仅标「已变更」），支持恢复上一修订与只读测试。
- **生命周期、升级回退与卸载保护**：离线导入后仅隔离暂存，不执行任何插件代码；完成授权与配置并通过 `validateSettings`、`healthCheck`、`onEnable` 后才进入 `enabled`。普通停用经 `draining` 排空在途调用并执行 `onDisable`、撤销授权；紧急隔离立即阻断调用。升级先备份私有 KV 与设置，在副本验证 `migrateSettings`、权限增量审批与健康检查后原子切换活动版本，任一步失败自动回退保留旧版及原数据。存在关联活跃实例、未决上游操作或被其他插件依赖时禁止普通停用与卸载；卸载默认保留配置历史，仅显式勾选清除数据时清理私有 KV 与无引用凭据。

### 同步钩子与有序异步事件

- 同步钩子（`order.beforeCreate`、`payment.beforeStart`、`service.beforeTerminate`、`catalog.decorate`、`service.decorate`）按 `priority` 升序加 `pluginId` 执行，单插件预算 100ms、总预算 300ms、严格只读且禁止联网。校验型钩子拒绝或超时阻断新操作；展示型钩子失败自动降级，不影响核心浏览与下单。
- 异步事件使用固定信封（`eventId`、`type`、`schemaVersion`、`occurredAt`、`aggregateId`、`sequence`、`traceId`、`data`），按 `(plugin_id, aggregate_id)` 严格保序投递，退避间隔依次为 `10s / 1m / 5m / 30m / 2h`，耗尽后隔离（`isolated`）并记审计，不阻塞核心订单与交付。管理员在 `/admin/plugins` 的「事件队列」可按原 `eventId` 人工重放。

### 插件宿主接口

以下路径位于 `/api/v1/` 下，均需管理员或所有者会话（含 `plugin.manage` 权限）、同源与 `X-CSRF-Token`；变更与高危动作要求近期身份复核。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `admin/plugins` | 插件列表、详情（`id`）、信任根、授权端点与最近调用观测 |
| POST | `admin/plugins/keys`、`admin/plugins/keys/revoke` | 登记与撤销 Ed25519 信任根公钥（正式站拒绝 `isTestKey`） |
| POST | `admin/plugins/endpoints` | 登记或启停插件可用的受控 HTTPS 端点 |
| POST | `admin/plugins/import` | 离线校验 `.zip` 插件包、清单、依赖与 Ed25519 签名并暂存 |
| POST | `admin/plugins/grants` | 按版本授予或收紧插件能力 |
| POST | `admin/plugins/settings`、`admin/plugins/settings/restore`、`admin/plugins/settings/test` | 校验并加密保存设置（含修订冲突检查）、恢复历史修订、只读健康测试 |
| POST | `admin/plugins/enable`、`admin/plugins/disable`、`admin/plugins/isolate` | 校验启用、排空在途调用停用、紧急隔离阻断 |
| POST | `admin/plugins/upgrade`、`admin/plugins/uninstall` | 备份并验证升级（失败自动回退）、卸载保护与可选数据清理 |
| GET | `admin/plugins/events` | 异步事件投递与隔离队列（支持 `pluginId`、`state`、`offset`） |
| POST | `admin/plugins/events/replay` | 保留原 `eventId` 人工重放隔离或排队事件 |

## 支付契约、可信回调与异常款处置

升级至 007 会保留已有账本、订单、实例与插件数据，新增站点异常款/待核对账户（`accounts.owner_type='suspense'`），完善支付渠道表（`payment_channels`）、支付尝试表（`payments`，`attempt_ref` 与非空 `(channel_id, provider_txn)` 唯一，入账后严格不可改不可删）、渠道回调去重事件表（`payment_events`，按 `(channel_id, event_key)` 唯一去重）、退款状态表（`refunds`，`refund_no` 与 `request_key` 唯一，终态不可逆转保护）以及仅限演示环境的持久化演练表。运行角色延续最小权限原则，禁止删除任何资金、支付、事件与退款记录。

### 支付契约与演示渠道边界

- 支付渠道统一实现 `CreateCheckout`、`VerifyCallback`、`QueryPayment`、`Refund` 与 `QueryRefund` 五项契约；余额支付固定走核心账本路径，不开放给插件替换，且禁止使用站内余额为自己充值。
- 内置 `demo-checkout` 演示收银渠道仅限安装时选定 `demo` 的站点注册与启用，签名密钥经站点根密钥（AES-256-GCM Vault）加密存储，接口绝不回传明文密钥，日志不打印请求原文或认证头。**正式站（`production`）在服务端接口（HTTP 403 `demo_payment_forbidden`）、渠道注册表与 PostgreSQL 触发器三层同时阻断演示支付渠道。**
- 浏览器收银跳转页面（`/checkout/demo/{attemptRef}`）仅展示进度，绝不直接将订单标记为已支付；实际入账严格依赖服务端验签回调或主动查询结果。

### 机器回调端点、去重与异常款分流

- 精确机器回调端点 `POST /api/v1/payments/callback/{channelId}` 仅对该路径免除浏览器 CSRF，明确拒绝浏览器会话 Cookie（返回 HTTP 403 `session_not_allowed`），仅凭原始请求体 HMAC-SHA256 签名（`X-DS-Signature`）与 5 分钟时间戳窗口（`X-DS-Timestamp`）认证，校验商户引用、金额与币种并完成持久化后再返回 HTTP 200。
- 严格遵循锁序「订单 → 支付记录 → 排序后的账户 → 实例」，所有金额使用 64 位整数最小货币单位，杜绝浮点运算：
  - **重复回调**：同 `event_key` 同载荷摘要幂等返回原结果；同 `event_key` 不同载荷摘要返回 HTTP 409 `event_payload_conflict` 并记审计；不同 `event_key` 同 `provider_txn` 幂等忽略，绝不二次入账或二次交付。
  - **金额或币种不符**：绝不结算订单或触发交付，记为 `mismatch` 可追踪记录（同币种实收资金入 `suspense` 账户），支持原路退款与审计回查。
  - **取消/过期后晚到款**：绝不复活订单或触发交付，单独记入 `suspense` 异常款账户，支持核实后原路退款。
  - **同单第二笔真实来款**：首笔有效收款占用 `orders.settled_payment_id`，第二笔不同 `provider_txn` 实收资金单独记入 `suspense` 账户，禁止二次交付并支持原路退款。
  - **主动查询**：财务与所有者可在 `/admin/payments` 对待确认或超时支付发起 `QueryPayment`、对处理中退款发起 `QueryRefund`，核对渠道账号、金额与币种后安全入账；系统不提供手工将未知支付改成已支付的入口。

### 退款、余额锁定与乱序保护

- 退款发起须具备 `refund.review` 权限（仅财务与所有者；客服、运营与普通用户均被拒绝）、近期身份复核（reauth）、原因记录与 `Idempotency-Key`。渠道配置与签名密钥管理仅限 `channels.manage`（站点所有者）。
- 发起退款时锁定原支付核对可退额，且与上游未决/重试操作互斥；未确认（`pending`/`failed`/`expired`）支付与超额退款一律拒绝。外部充值退款先在 `accounts.held_minor` 锁定用户可退余额，可用余额不足时转入可追踪的 `manual` 人工核实状态；退款失败则释放锁定余额并恢复订单原已付事实与失败原因。
- 退款进入 `succeeded` 或 `failed` 终态后，数据库触发器与核心状态机同时阻断乱序或重复回调（如已退款后再收到 `pending`/`failed`/`succeeded` 均记为 `refund_ignored_stale`），确保不重复写反向分录、不退回处理中。

### 支付与查账接口

以下路径除机器回调外均位于 `/api/v1/` 下，沿用同源、登录会话与 `X-CSRF-Token` 校验；写操作支持 `Idempotency-Key`，财务与渠道高危操作须近期身份复核。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `payments/channels` | 用户端查询已启用的可用外部支付渠道 |
| POST | `me/wallet/topup-order` | 创建外部渠道充值未付订单（禁止用余额支付） |
| POST | `orders/checkout` | 经 `payment.beforeStart` 钩子校验后创建外部支付尝试 |
| GET | `orders/payments`、`payments/checkout` | 查询本人订单支付/退款时间线及收银尝试进度 |
| POST | `payments/callback/{channelId}` | 机器回调端点（免 CSRF、禁会话 Cookie、校验 HMAC 签名与时间戳窗） |
| POST | `payments/demo/simulate` | 仅演示站可用：服务端签名演练正常、延迟、重复、不符、第二笔款与乱序退款回调 |
| GET | `admin/payments` | 财务/所有者查询渠道、支付尝试、异常款队列、回调事件与退款记录 |
| POST | `admin/payments/channels` | 仅所有者（`channels.manage`）：新增/启停渠道与加密轮换签名密钥（正式站禁演示渠道） |
| POST | `admin/payments/query`、`admin/payments/refunds/query` | 财务/所有者主动查询支付与退款远端状态并安全落账 |
| POST | `admin/payments/refund`、`admin/payments/refunds/resolve` | 财务/所有者发起原路退款（含异常款退款）及处置余额不足人工退款单 |

## 通用 REST 上游、受限出站代理与人工结案

升级至 008 会保留已有用户、商品、订单、账本、实例、插件与支付数据，在 `authorized_endpoints` 增加受控本地测试标识 `allow_local` 及环境隔离数据库触发器（`guard_authorized_endpoint`），扩展 `upstream_accounts` 支持 `generic-rest` 上游适配器（关联已授权出站端点、站点 Vault 加密凭据引用与轮换时间、字段/周期/状态白名单映射），并在 `manual_interventions` 与 `service_operation_events` 中支持受审计的人工结案记录。运行角色继续遵循最小权限原则。

### 受限网络出站代理与 SSRF 防护

- 所有通用 REST 上游请求均经宿主受限出站代理发出，仅允许访问管理员显式授权并启用的 `authorized_endpoints`；请求路径校验禁止路径穿越、凭证嵌入及跨源逃逸。
- **环境边界隔离**：正式环境（`production`）在服务端校验与 PostgreSQL 触发器两层强制要求 HTTPS，并拒绝 `allow_local=true`、回环、私网或内网目标；仅演示/测试环境（`demo`）允许管理员复核身份后登记标记 `allow_local=true` 的受控本地回环目标（`127.0.0.1` / `::1` / `localhost`）用于契约测试与本地演示，且演示环境的受控本地目标严格限定为回环地址，同样禁止访问 RFC1918 内网及云元数据服务。
- **连接阶段真实 IP 校验与防 DNS Rebinding**：代理在 `DialContext` 阶段解析目标主机并校验全部返回 IP，阻断未授权的回环、RFC1918 私网、CGNAT（`100.64.0.0/10`）、链路本地、云元数据（`169.254.169.254` / `fd00:ec2::254` 等）、未指定、组播、保留地址及 IPv4 映射 IPv6 地址，随后直接拨号已校验的固定 IP，防止 DNS 重绑定。
- **重定向与资源硬限**：完全禁用 HTTP 自动重定向（防止 30x 跳转到内网/元数据地址），强制限制单次请求体大小（默认 256 KiB）、响应体大小（默认 512 KiB）、超时时间（默认 10 秒）与单账号并发上限（默认 4）。错误输出与日志严格脱敏，绝不记录认证头、令牌或敏感凭据。

### 通用 REST 适配器与严格白名单映射

- `generic-rest` 适配器实现与 `Mock` 相同的 `upstream.Adapter` 核心契约，遵循统一 REST 约定：`POST /instances`、`POST /instances/{id}/renewals`、`POST /instances/{id}/suspend`、`POST /instances/{id}/resume`、`POST /instances/{id}/termination`、`GET /instances/{id}`、`GET /operations/{key}`，携带稳定 `X-Operation-Id`、`Idempotency-Key` 与 `X-Expected-Version` 请求头，重试严格复用原操作键与冻结载荷。
- 上游认证凭据（支持 `bearer` 或受控自定义认证头 `header`）使用站点根密钥经 AES-256-GCM Vault 加密落盘至 `secrets` 表；管理接口与前端页面仅展示打码状态及轮换时间，轮换凭据须先完成近期身份复核，绝不回传或打印明文。
- 仅支持声明式的选项字段名、计费周期单位及远端状态枚举白名单映射，绝不提供任意脚本、表达式或模板执行能力。
- **证据完整性与故障归一化**：同步 HTTP 200/201 必须具备完整证据（例如开通缺少 `remoteId` 或续费缺少有效 `expiresAt` 不得标为成功，须返回 `unknown` / `invalid_evidence`）；HTTP 202 异步受理保存 `remoteTaskId` 进入 `pending`；HTTP 429 限流解析 `Retry-After` 返回 `rate_limited`；网络超时与连接中断返回 `unknown` 而非直接判 `rejected`；无效 JSON 或未识别远端状态保持安全待核对；上游声明不支持对查或返回 HTTP 501 `not_supported` 时直接转入 `manual` 人工处置。

### 受审计的人工结案与相关接口

- 针对转入 `manual` / `uncertain` / `checking` 的操作，具备 `service.manage` 权限且完成近期身份复核的管理员可在 `/admin/services` 的人工处置抽屉中执行受审计结案（`POST /api/v1/admin/operations/close`）：
  - `verified_succeeded`（核验远端实况后结案）：必须具备已关联远端 ID，服务端会实时调用 `SyncStatus` 校验远端实例实况（例如开通/恢复/暂停/终止对应真实态、续费到期时间晚于原到期时间）后才推进状态，杜绝无证据伪造远端成功。
  - `confirmed_unexecuted`（核实未执行后结案）：确认未产生远端实例或未执行后关闭未决状态，解锁后续按原键重试或由财务/所有者按标准路径发起整单退款，绝不绕过核心账本。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `admin/upstreams` | 上游账号列表、已授权出站端点列表、能力摘要与打码凭据状态 |
| POST | `admin/upstreams/endpoints` | 管理员（`extensions.manage` + 身份复核）登记或启停已授权出站端点（正式站阻断本地/HTTP 端点） |
| POST | `admin/upstreams` | 新增或编辑上游账号（支持 `generic-rest`、端点绑定、Vault 凭据轮换与严格白名单配置） |
| POST | `admin/operations/close` | 管理员（`service.manage` + 身份复核）执行受审计人工结案（`verified_succeeded` / `confirmed_unexecuted`） |

## 工单、私有附件、公告受众与管理概览

升级至 009 会保留已有用户、商品、订单、账本、实例、插件与支付数据，新增工单表（`tickets`）、不可变工单消息表（`ticket_messages`）、私有附件元数据表（`attachments`）与公告表（`announcements`，约束 `expire_at > publish_at` 及受众/定时窗口索引），并新增权限 `ticket.use`、`ticket.manage`、`content.manage` 与 `overview.read`。运行角色继续遵循最小权限原则，禁止删除工单、消息、附件与公告记录。

### 工单与客服队列边界

- 用户可在 `/tickets` 或直接从本人实例（`/services`）与本人订单（`/orders`）发起工单。服务端与 PostgreSQL 触发器双重校验目标实例和订单归属，禁止关联他人资源。
- 客服、管理员与所有者在 `/admin/tickets` 按白名单条件（状态、处理人、分类、优先级、关键词及安全排序字段）筛选队列，支持分派处理人、公开回复、添加 `internal` 内部备注、关闭与重开，所有变更均写入 `audit_logs`。
- **内部备注彻底隔离**：`visibility='internal'` 的备注及其附件绝不会进入用户侧 API、页面或对外通知；普通用户无法查看或下载内部备注附件。

### 私有附件目录与安全下载

- 附件正文保存在数据根目录下的独立私有目录 `<data>/attachments/`（Linux 自动设置目录 `0700`、文件 `0600`，Windows 由服务账号私有 ACL 保护），以 64 位随机十六进制 `storage_key` 寻址，不以用户文件名落盘，且**绝不通过 Web 静态资源路径暴露**。日常备份需将 `<data>/attachments/` 与数据库保持一致备份。
- 上传校验单文件上限 5 MiB、单条消息最多 5 个、单工单最多 20 个，仅接受通过真实字节内容嗅探的白名单类型（`image/png`、`image/jpeg`、`image/webp`、`application/pdf`、安全纯文本 `text/plain`），严格拒绝 HTML、SVG、XML、脚本及可执行文件。
- 下载统一经受鉴权的 `GET /api/v1/tickets/attachments/{id}` 接口，每次下载均重新核验工单归属与消息可见性（跨用户及普通用户访问内部备注附件均返回 HTTP 403），固定下发 `Content-Disposition: attachment`、`X-Content-Type-Options: nosniff`、`Content-Security-Policy: default-src 'none'; sandbox` 与 `Cache-Control: no-store`。

### 公告受众、定时发布与管理概览

- 运营、管理员与所有者可在 `/admin/announcements` 管理草稿、立即发布、定时发布（`publish_at`）、自动到期（`expire_at > publish_at`）、置顶与立即撤回，全部写入审计日志。后台调度器定期同步定时上线（触发 `announcement.published`）与到期状态，同时读取接口按实时时间窗口精确生效。
- `GET /api/v1/announcements` 按受众隔离：未登录访客（如 `/login` 公开公告区）仅可见 `audience='public'` 有效公告，已登录用户（`/home`）可见 `public` 与 `authenticated` 有效公告，置顶优先。工单、内部备注与公告正文一律按纯文本存储与安全渲染，严禁未清洗 HTML 或脚本执行。
- `/admin/overview`（`GET /api/v1/admin/overview`，需 `overview.read`）实时聚合展示待处理订单、账本与挂账差错、任务与发件箱积压、未决上游操作、待处理/未分派工单及有效/定时公告数，支持一键跳转对应运营队列筛选；所有后台列表筛选与排序字段均采用后端严格白名单与参数化 SQL。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET / POST | `tickets` | 本人工单列表/详情（仅公开消息与附件）及创建工单（严格校验本人实例/订单归属） |
| POST | `tickets/reply`、`tickets/state` | 本人公开回复与关闭工单（禁止写入内部备注或跨用户操作） |
| POST | `tickets/attachments`、`admin/tickets/attachments` | `multipart/form-data` 上传附件（需同源、会话与 CSRF，继承消息可见性） |
| GET | `tickets/attachments/{id}` | 受鉴权下载附件（重检归属与可见性，强制 `attachment` + `nosniff` + 沙箱 CSP） |
| GET | `admin/tickets` | 客服工单队列（状态/处理人/分类/优先级/关键词/白名单排序）及工单完整详情（含内部备注） |
| POST | `admin/tickets/reply`、`admin/tickets/assign`、`admin/tickets/state` | 公开回复或内部备注、分派处理人、关闭或重开工单 |
| GET | `announcements` | 有效公告列表（未登录仅 `public`，已登录含 `authenticated`，置顶优先） |
| GET / POST | `admin/announcements` | 公告白名单筛选列表、创建或编辑草稿/发布/定时公告（`content.manage`） |
| POST | `admin/announcements/publish`、`admin/announcements/withdraw` | 立即发布/排期与立即撤回下线（均记审计） |
| GET | `admin/overview` | 管理后台实时聚合概览指标（需 `overview.read`，普通用户拒绝访问） |

## 本地验证

先构建前端。设置 `DS_TEST_PG_DSN` 指向仅用于测试的回环 PostgreSQL 集群，使用可创建数据库及角色的测试管理员。测试按随机名称创建和移除独立数据库及角色。请通过环境注入连接配置，勿将其写进仓库。未设置时跳过真实数据库用例。可同时提供 `DS_TEST_DB_ADDR`、`DS_TEST_DB_USER`、`DS_TEST_DB_PASSWORD_FILE` 运行只读探针。若集群启用 TLS，可另设 `DS_TEST_PG_CA_FILE` 和 `DS_TEST_PG_TLS_NAME` 验证私有 CA 与证书名称。

```sh
go vet ./...
go test -race ./...
GOOS=windows GOARCH=amd64 go build ./...
cd web
npx playwright install chromium
npm test
```

## 主题、界面插槽和签名市场

迁移 `010_themes_market.sql` 增加两条主题绑定、市场开关和本地目录记录，保留 `users.theme_mode` 的原有偏好。新站和升级站默认关闭市场，使用内置主题。源码部署需先在 `web/` 执行 `npm ci` 和 `npm run build`，再编译 Go 程序，确保嵌入当前页面。

### 制作与启用主题

1. 复制 [完整的主题样例](../extensions/samples/theme.json)。ZIP 根目录只放 `manifest.json` 和 `theme.json`。清单沿用插件 API v1，设 `kind` 为 `theme`、`entry` 为 `theme.json`。主题不能注册钩子、事件或设置，也不能申请除 `ui.slot` 以外的能力。用已登记的发布者私钥签署 ZIP，外部信封沿用本地插件导入格式。
2. `light` 和 `dark` 使用[共享契约](../web/theme/contract.json)中全部令牌名，省去 CSS 的双连字符。可用 3、4、6、8 位十六进制、数值或百分比 RGB(A)、角度和百分比 HSL(A)。宿主将颜色转换为 8 位 sRGB 通道，忽略透明度检查禁色。保护主品牌、画布和危险色。按指定底面合成后，正文对比度至少 4.5，焦点和关键图形至少 3。拒绝任意 CSS、远端资源和缺失令牌。
3. 可选的 `layout` 仅接受整数像素。卡片圆角 `radius-card` 为 18–30，控件圆角 `radius-control` 为 12–22，间距 `space-md` 为 8–16，`space-lg` 为 12–20。可选的 `mark` 只包含 `path`、`fill`、`stroke`。路径采用 24 × 24 坐标系，绝对指令 M、L、H、V、Q、C、Z 与参数之间用空格分隔。禁止直接提交 SVG 文件或 XML。
4. 在「插件宿主 → 已安装 → 详情与生命周期」打开安全预览。预览在弹层样例内切换浅深模式，退出或按 Esc 即关闭。明确选择用户端、管理后台或两者后启用。同一范围仅绑定一个插件，升级跟随活动版本。停用、隔离、卸载或加载失败时使用内置外观。安装与维护页面始终使用内置外观。
5. 游客外观模式保存在本机。登录后以当前账户的 `system`、`light` 或 `dark` 为准。系统模式随设备切换。切换模式不会更改站点主题。

### 声明式界面插槽

清单在 `capabilities` 中申请 `ui.slot` 并声明最多 12 条 `slots`。只有启用且获得该版本站点授权的插件才能显示，管理后台还检查当前账号权限。下例为服务摘要中的站内链接。

```json
{"slot":"portal.service.summary","view":"link","label":"查看工单","href":"/tickets"}
```

位置限 `portal.dashboard.cards`、`portal.service.summary`、`admin.order.sidebar` 和 `admin.plugin.settings`。每条都需要纯文本 `label`。徽章 `badge` 无附加字段，卡片 `card` 和指标 `metric` 使用纯文本 `value`。链接 `link` 的 `href` 限 `/home`、`/shop`、`/orders`、`/services`、`/tickets`、`/wallet` 和 `/account`。动作 `action` 只能声明 `action` 为 `scroll-top` 或 `refresh`。宿主不向插槽发送账号或业务数据。

### 签名目录与分步升级

- 管理员先在「信任根与端点」登记目录公钥和各发布者公钥。在「市场」选择本地签名 JSON 或受限代理拉取，指定目录密钥。远端仅从所选授权端点的基路径 GET `/catalog.json` 和 `/packages/<小写 SHA-256>.zip`，不转发用户凭据。站点不会定时联网。手动刷新失败保留上次成功核验的目录。
- 目录是 UTF-8 JSON 对象，字段为 `keyId`、`entries` 和 `signature`，最大 1 MiB、256 个版本。每条记录包含 `id`、`version`、`packageDigest`、`size`、`keyId`、`publisher`、`signature`、RFC 3339 格式的 `publishedAt`、布尔值 `revoked`、`name`、`kind`、`license`、`api`、`core`、`capabilities`、`changelog`、`dataDestination` 和 `disableImpact`。即使未撤销或无权限也要显式填写 `false` 和 `[]`。
- 条目签名由发布者对 `extensions.SigningPayload` 生成的消息做 Ed25519 签名。目录签名由管理员指定的目录密钥签署 `extensions.CatalogSigningPayload`，覆盖目录密钥编号及按原顺序编码的全部条目。公钥和签名均使用标准 Base64。签发示例见 [market.go](../extensions/samples/market.go)。演示站可在仓库根目录运行 `go run ./extensions/samples/cmd/mkbundle`，取同次输出的 `themeKey`、`catalog`、`themeV1` 和 `themeV2`。主题示例公钥编号为 `tide`，发布者取输出的 `publisher`，登记时勾选测试密钥。每次执行都会生成新的主题密钥。
- 本地目录选择 JSON 文件，远端目录手动刷新。详情中的核验与下载仅把包保存在当前浏览器内存。确认安装时再次检查目录、包摘要、签名、清单、依赖及权限。需要另行授权和启用。已启用插件可在「待处理更新」审核权限差异并显式切换。已知撤销版本在市场关闭、断网或从目录移除后仍禁止安装、启用及升级，已安装版本显示警告。撤销告警不会强制中断已有业务，管理员可按影响选择排空停用或紧急隔离。
