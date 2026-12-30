# 安装与配置

每个站点运行一个 DS-Panel 进程，需要独立的空数据库、数据目录和根密钥。安装前请确定站点的规范访问地址。

Docker Compose 和 Windows 原生部署均为实验性功能。

## Linux 原生部署

需要 Go 1.27、Node.js 24（含 npm）和 PostgreSQL 15 及以上版本。先按[数据库](#数据库)准备数据库，然后在仓库根目录构建：

```sh
(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel
```

使用同一个服务用户初始化和启动：

```sh
export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve
```

`init` 要求数据目录不存在或为空，且密钥路径未被占用。它会输出一次性安装码。之后只需运行 `serve`。在安装向导中选择外部数据库。

根密钥必须放在数据目录和静态文件目录之外。Linux 上密钥文件权限设为 0600 或 0400；Windows 上通过 ACL 限制为仅服务账户和管理员可访问。数据目录必须可写。剩余空间低于 1 GiB 会发出警告，低于 64 MiB 会阻止安装。

## Docker Compose

需要 Linux、Docker Engine 和 Compose v2。应用使用主机网络，默认只监听回环地址。

在交互终端中，从仓库根目录运行：

```sh
bash scripts/install.sh
```

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `--app-port PORT` | `8080` | 应用端口 |
| `--pg-port PORT` | `55432` | PostgreSQL 在主机上的端口 |
| `--deploy-dir DIR` | 本地 `deploy/` | 使用已有的部署目录 |
| `--work-dir DIR` | `./ds-panel` | 下载源码的存放目录 |
| `--skip-build` | 关闭 | 复用已有的 `ds-panel:local` 镜像；不存在则失败 |
| `-h`、`--help` | | 显示帮助 |

脚本会复用已有的 `ds-panel:local` 镜像，并拒绝重新初始化已有站点。脚本不会安装系统软件包。如需自定义端口，请先将 `deploy/.env.example` 复制为 `deploy/.env`，设置 `DS_LISTEN` 和 `DS_PG_PORT` 后再运行脚本，这样后续 Compose 命令会使用相同端口。

没有本地代码时，脚本可通过 `DS_PANEL_REPO` 和 `DS_PANEL_REF`（默认 `main`）下载源码，或从 `DS_PANEL_ARCHIVE_URL` 下载 tar.gz，并可选用 `DS_PANEL_ARCHIVE_SHA256` 校验。

### 手动使用 Compose 安装

除了运行脚本，也可以在 `deploy/` 中执行：

```sh
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
```

初始化容器不连接网络，也不保存日志。不要重定向它的输出。在安装向导中选择随包数据库。

### 安装完成后

在 `deploy/` 中不带安装覆盖文件重新创建服务，以移除安装凭据：

```sh
docker compose up -d --force-recreate db app
```

之后使用 `docker compose up -d db app` 启动站点。

| 数据卷 | 内容 |
| --- | --- |
| `data` | 站点状态、附件和插件文件 |
| `keys` | 站点根密钥，以只读方式挂载 |
| `pgdata` | PostgreSQL 17 数据 |
| `db-auth` | 迁移账号和运行账号的数据库凭据 |
| `db-admin` | PostgreSQL 管理员凭据；不会挂载到应用容器 |

`init-db.sql` 只在首次创建 `pgdata` 时创建数据库角色。

## Windows 原生部署

需要 Windows PowerShell 5.1 或更高版本。构建前端、编译服务端后，在管理员 PowerShell 中运行安装脚本：

```powershell
Push-Location web
npm ci
npm run build
Pop-Location
go build -trimpath -o ds-panel.exe ./cmd/ds-panel

[Environment]::SetEnvironmentVariable("DS_EXTERNAL_DB_ADDR", "127.0.0.1:5432", "Machine")
[Environment]::SetEnvironmentVariable("DS_EXTERNAL_DB_NAME", "ds_panel", "Machine")

.\scripts\install.ps1 -Source .\ds-panel.exe -ServiceMode Task
& 'C:\Program Files\DS-Panel\ds-panel.exe' init --data 'C:\ProgramData\DS-Panel\data' --key-file 'C:\ProgramData\DS-Panel\keys\root.key'
Start-ScheduledTask -TaskName 'DS-Panel'
```

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-Source` | | 已构建的 `ds-panel.exe` 路径 |
| `-DownloadUrl`、`-Sha256` | | 下载二进制文件，替代 `-Source` |
| `-InstallDir` | `C:\Program Files\DS-Panel` | 程序安装目录 |
| `-DataDir` | `C:\ProgramData\DS-Panel\data` | 数据目录 |
| `-KeyDir`、`-KeyFile` | `C:\ProgramData\DS-Panel\keys\root.key` | 根密钥位置 |
| `-ServiceMode` | `Service` | `Service`（服务）或 `Task`（计划任务） |
| `-ServiceName` | `DS-Panel` | 服务或计划任务名称 |
| `-ServiceAccount` | `NT AUTHORITY\LocalService` | 也可设为 `NT AUTHORITY\NetworkService` 或 `NT AUTHORITY\LocalSystem` |
| `-Listen` | `127.0.0.1:8080` | 监听地址 |
| `-Origin`、`-TrustedProxy` | | 规范访问地址和可信反向代理 |
| `-SkipService` | 关闭 | 只安装文件，不注册服务 |
| `-Start` | 关闭 | 安装后启动 |

脚本不会创建数据库，也不会覆盖已有站点数据。请确保系统时间已同步。

## 安装向导

打开 [http://127.0.0.1:8080/install](http://127.0.0.1:8080/install)，输入安装码。安装码和安装会话的有效期均为 15 分钟。

1. 运行环境检查。
2. 配置数据库。
3. 设置站点名称、币种和环境，创建首位管理员。
4. 确认后，在 `/login` 登录。

选择 `demo` 可使用模拟上游和演示支付；正式站点选择 `production`。安装后无法更改环境。正式站点需要[通用 REST 上游](../docs/INTEGRATIONS.md#通用-rest)或自定义适配器。

安装成功后，`/install` 和安装 API 会关闭。公开注册默认关闭。

远程主机可通过 SSH 转发应用端口，并在浏览器中使用相同端口：

```sh
ssh -N -L 8080:127.0.0.1:8080 user@server.example.invalid
```

## 数据库

创建一个空的 UTF-8 PostgreSQL 数据库，以及两个独立的登录角色：迁移账号和运行账号。角色名和 schema 名只能使用小写字母、数字和下划线，且不能以数字开头。数据库至少要允许两个并发连接。

迁移账号必须拥有空 schema，或能创建该 schema。运行账号不能拥有数据库对象、管理权限或其他角色成员身份，也不能有 `CREATE` 或 `TEMP` 权限。运行账号所需的表权限由安装过程授予。

以数据库管理员身份连接目标数据库，执行：

```sql
REVOKE CREATE, TEMPORARY ON DATABASE ds_panel FROM PUBLIC;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA ds_panel AUTHORIZATION ds_migration;
```

DS-Panel 只会连接服务端环境变量所授权的数据库。

| 环境变量 | 说明 |
| --- | --- |
| `DS_EXTERNAL_DB_ADDR`、`DS_EXTERNAL_DB_NAME` | 外部数据库的 IP 和端口、数据库名。两项都要设置。管理员在向导中输入两组账号凭据。 |
| `DS_EXTERNAL_DB_HOST` | 向导中填写的外部数据库主机名或证书名称。实际连接仍使用固定 IP。 |
| `DS_DB_ADDR` | 随包数据库的 IP 和端口，例如 `127.0.0.1:5432`。不接受主机名或连接字符串。 |
| `DS_DB_NAME` | 随包数据库名 |
| `DS_DB_USER`、`DS_DB_PASSWORD_FILE` | 迁移账号，以及保存其单行密码的私有文件。`migrate` 也会使用这两项。 |
| `DS_DB_SCHEMA` | schema 名称，默认 `ds_panel` |
| `DS_DB_RUNTIME_USER`、`DS_DB_RUNTIME_PASSWORD_FILE` | 运行账号及其私有密码文件 |
| `DS_DB_TLS_NAME`、`DS_DB_CA_FILE` | 证书名称和可选的 PEM CA 文件 |

非回环连接必须使用 TLS 的 `verify-full` 模式。在外部数据库向导中，可以上传不超过 64 KiB 的 PEM CA 证书。

安装完成后，应用从加密的站点状态中读取运行连接。请从运行服务中移除安装时使用的数据库环境变量和凭据文件。

## 服务配置

| 环境变量 | 参数 | 默认值 |
| --- | --- | --- |
| `DS_DATA_DIR` | `--data` | `data` |
| `DS_KEY_FILE` | `--key-file` | `secrets/root.key` |
| `DS_LISTEN` | `--listen` | `127.0.0.1:8080` |
| `DS_ORIGIN` | `--origin` | 根据监听地址生成的 HTTP 地址 |
| `DS_TRUSTED_PROXY` | `--trusted-proxy` | 无 |
| `DS_DEMO_TOPUP` | | 默认关闭；设为 `true` 可允许 `demo` 站点充值 |
| `METRICS_TOKEN` | | 无；访问 `/metrics` 的 Bearer 令牌 |

通过服务管理器运行时请使用绝对路径。Compose 从 `deploy/.env` 读取配置，参见 [`.env.example`](.env.example)。默认 Compose 文件不会向应用传递 `METRICS_TOKEN`。

### 反向代理

在反向代理上终止 TLS，并设置：

```sh
export DS_ORIGIN=https://panel.example.invalid
export DS_TRUSTED_PROXY=127.0.0.1
```

`DS_TRUSTED_PROXY` 接受 IP 或范围较小的 CIDR。代理必须将 `Host` 设为公网主机名，将 `X-Forwarded-Proto` 设为 `https`，并保留浏览器发送的 `Origin` 请求头。不要让互联网直接访问应用和数据库端口。不要记录请求体、Cookie 或令牌。
