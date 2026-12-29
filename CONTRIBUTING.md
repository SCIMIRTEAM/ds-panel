# 贡献指南

感谢参与 DS-Panel。本文件说明开发环境、本地验证命令、提交规范、代码风格与来源声明。

## 开发环境

| 组件 | 版本 | 说明 |
| --- | --- | --- |
| Go | 1.27 | 服务端、插件宿主与测试 |
| Node.js / npm | 24 | 前端构建与 Playwright |
| PostgreSQL | 17 | 集成测试使用的一次性集群（15 及以上可用） |
| Docker 与 Compose v2 | 可选 | 验证 Compose 部署与安装脚本 |
| Windows PowerShell | 5.1 | 编写与检查 `scripts/install.ps1` |
| shellcheck | 任意近期版本 | 检查 `scripts/*.sh` |

仓库结构与模块依赖方向见 `docs/PLAN.md` 第 2 节。

## 本地验证

前端构建产物会被服务端内嵌，修改 `web/` 后需要重新构建：

```sh
cd web
npm ci
npm run build
cd ..
```

后端与跨平台编译：

```sh
go vet ./...
go test -race ./...
GOOS=windows GOARCH=amd64 go build ./...
```

前端端到端测试（会重新构建并启动真实服务）：

```sh
cd web
npx playwright install --with-deps chromium
npm test
```

真实数据库用例需要通过环境注入连接配置，不要写进仓库。未设置 `DS_TEST_PG_DSN` 时相关用例会跳过：

```sh
export DS_TEST_PG_DSN='postgres://<测试管理员>@127.0.0.1:5432/postgres?sslmode=disable'
```

脚本与许可证：

```sh
for file in scripts/*.sh; do bash -n "$file"; done
shellcheck scripts/*.sh
./scripts/check-licenses.sh --check
```

`scripts/install.ps1` 必须能在 Windows PowerShell 5.1 下运行：不要使用 `&&`、`||`、三元运算符、`??`、`?.` 等 PowerShell 7 语法，语句用分号或换行分隔。

## 提交规范

使用 [Conventional Commits](https://www.conventionalcommits.org/) 提交信息，格式为 `<类型>(<作用域>): <描述>`：

| 类型 | 用途 |
| --- | --- |
| `feat` | 新功能 |
| `fix` | 缺陷修复 |
| `docs` | 文档 |
| `test` | 测试 |
| `refactor` | 不改变行为的重构 |
| `build` | 构建与依赖 |
| `ci` | 工作流与流水线 |
| `chore` | 其它维护性改动 |

作用域示例：`scripts`、`deploy`、`web`、`http`、`db`、`ops`。一次提交只做一件事；提交前用 `git add` 精确指定文件，不要使用 `git add -A`，也不要把 `web/dist` 的构建产物改动提交进仓库。

## 代码风格

- **Go**：通过 `gofmt` 与 `go vet`；错误信息不包含凭据；数据库访问使用参数化查询，动态排序与筛选字段使用允许列表。
- **前端**：Vue 3 单文件组件 + TypeScript；复用 `web/src/ui/` 与 `web/src/themes/` 的语义令牌和组件；首屏不请求外部字体或 CDN；金额使用最小单位字符串处理。
- **安全与日志**：日志只记录关联号、结果码、耗时与脱敏引用，不记录请求原文、认证头、安装码或敏感 URL；写操作校验同源、会话与 CSRF。
- **界面**：深浅色主题、键盘操作、文字放大与减少动效都要覆盖；不要只改一个主题。
- **文档**：项目名一律写 DS-Panel；示例域名使用 `example.invalid`；不要写入真实密钥、口令、令牌或私有项目信息。

## 来源声明与 DCO

- 提交贡献即表示你有权以 Apache License 2.0 提交该内容，并同意按项目许可发布。
- 请在提交时附加 DCO 签名：`git commit -s`，即在提交信息末尾加入 `Signed-off-by: 姓名 <邮箱>`。
- 引入第三方代码或资源时，必须注明来源与许可证，并同步更新 `THIRD_PARTY_LICENSES` 与 `NOTICE`（运行 `./scripts/check-licenses.sh` 重新生成）。
- 不要引入 GPL、AGPL、SSPL 等与 Apache-2.0 不兼容的依赖；弱互惠许可证（如 LGPL、MPL-2.0）需要先在议题中说明用途并获得确认。
- 独立插件与主题在各自包内声明许可与维护者，不默认纳入主项目许可。
