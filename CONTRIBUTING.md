# 参与贡献

## 架构

DS-Panel 是一个模块化的 Go 单体应用。单个进程同时提供内嵌的 Vue 前端和 API，并运行后台任务。每次部署对应一个站点。

| 路径 | 内容 |
| --- | --- |
| `cmd/ds-panel/` | 服务端和维护命令 |
| `internal/http/` | HTTP API 和请求鉴权 |
| `internal/install/` | 安装向导、配置和迁移 |
| `internal/identity/`、`internal/access/` | 账号、会话、多因素认证和权限 |
| `internal/catalog/`、`internal/orders/` | 商品、报价和订单 |
| `internal/ledger/`、`internal/payments/` | 复式账本、支付和退款 |
| `internal/services/`、`internal/upstream/` | 服务生命周期和上游适配器 |
| `internal/extensions/`、`sdk/v1/` | 插件宿主、主题、插件市场和 SDK 类型 |
| `internal/platform/` | 事务发件箱和受限的出站 HTTP |
| `internal/support/`、`internal/content/` | 工单、附件和公告 |
| `internal/backup/`、`internal/monitor/` | 备份、恢复、健康检查和指标 |
| `db/migrations/` | 内嵌的 PostgreSQL 迁移文件 |
| `web/` | Vue 3 和 TypeScript 前端 |
| `extensions/samples/` | 插件和主题示例 |
| `deploy/`、`scripts/` | Docker Compose 和安装脚本 |

PostgreSQL 保存业务数据、后台任务和事件发件箱。账本分录、发件箱事件和相关任务在同一事务中写入；后台任务在数据库事务之外调用外部提供方。私有附件和插件文件保存在磁盘上。

## 开发环境

需要 Go 1.27、Node.js 24（含 npm）和 PostgreSQL。先构建前端，再构建 Go 服务端：

```sh
cd web
npm ci
npm run build
cd ..
go build -trimpath -o bin/ds-panel ./cmd/ds-panel
```

运行完整站点请参阅 [Linux 原生部署](deploy/README.md#linux-原生部署)。

## 前端

```sh
cd web
npm run dev
```

Vite 开发服务器只显示组件演示，不提供 API。测试安装向导、用户端或管理后台时，请使用 Go 服务端。

| 路径 | 内容 |
| --- | --- |
| `web/src/install/` | 安装向导 |
| `web/src/portal/` | 用户页面、登录和账号恢复 |
| `web/src/admin/` | 管理页面 |
| `web/src/ui/` | 通用组件和格式化 |
| `web/src/themes/`、`web/theme/` | 设计令牌、亮色和暗色模式、主题约定 |
| `web/src/demo/` | 组件演示 |
| `web/tests/` | Playwright 测试 |

`web/dist/` 中的前端构建产物纳入 Git 管理，并由 [web/embed.go](web/embed.go) 内嵌。修改前端后，请重新构建并提交更新后的 `web/dist/` 文件。

## 测试

将 `DS_TEST_PG_DSN` 设为可丢弃的回环 PostgreSQL 集群。测试用户需要有创建数据库和角色的权限；测试会创建并删除独立的数据库和角色。未设置此变量时会跳过数据库测试。不要提交数据库连接凭据。

```sh
export DS_TEST_PG_DSN='postgres://<user>@127.0.0.1:5432/postgres?sslmode=disable'

gofmt -w .
go vet ./...
go test -race ./...
GOOS=windows GOARCH=amd64 go build ./...
```

可选测试变量：

- `DS_TEST_DB_ADDR`、`DS_TEST_DB_USER` 和 `DS_TEST_DB_PASSWORD_FILE`：对 `postgres` 数据库执行额外的连接检查。
- `DS_TEST_PG_CA_FILE` 和 `DS_TEST_PG_TLS_NAME`：使用私有 CA 检查 TLS。

备份与恢复测试需要 `pg_dump` 和 `pg_restore`。

浏览器测试：

```sh
cd web
npx playwright install --with-deps chromium
npm test
```

`npm test` 会先重新构建前端。Playwright 会在 4173 端口（`PLAYWRIGHT_PORT`）启动 Vite，并为集成测试运行实际服务端。设置 `CHROMIUM_PATH` 可使用已有的 Chromium。

脚本和许可证：

```sh
for file in scripts/*.sh; do bash -n "$file"; done
shellcheck scripts/*.sh
./scripts/check-licenses.sh --check
```

许可证检查加上 `--strict` 后，如果本地找不到某个许可证，检查会失败。

## 开发规范

- 使用参数化 SQL，动态筛选和排序字段使用白名单。不要在错误信息或日志中写入凭据。
- 复用前端组件和主题令牌。同时支持亮色和暗色模式、响应式布局、键盘操作和减少动效。
- 金额使用整数最小货币单位；前端代码中使用十进制字符串。
- 首屏不要加载外部字体或 CDN 资源。
- 数据库变更写成新的编号迁移文件。不要修改已发布的迁移文件。
- `scripts/install.ps1` 需兼容 Windows PowerShell 5.1。
- 保持 `README.md` 和 `README.en.md` 内容一致。示例域名使用 `example.invalid`。

## 提交更改

使用 [Conventional Commits](https://www.conventionalcommits.org/)，例如 `feat(web): add order filters` 或 `fix(http): reject expired sessions`。每次提交只做一件事。

使用 `git commit -s` 签署提交。提交贡献即表示你确认有权以 [Apache License 2.0](LICENSE) 发布该内容。

添加依赖时，检查其许可证，并运行 `./scripts/check-licenses.sh` 更新 `THIRD_PARTY_LICENSES` 和 `NOTICE`。不要添加 GPL、AGPL 或 SSPL 依赖。添加 LGPL、MPL-2.0 等弱 copyleft 依赖前，请先通过议题讨论。
