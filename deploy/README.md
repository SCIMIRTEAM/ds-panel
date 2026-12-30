# 安装与配置

每个站点运行一个 DS-Panel 进程，需要独立的空数据库、数据目录和根密钥。安装前请确定站点的规范访问地址。

Docker Compose 和 Windows 原生部署均为实验性功能。

## Linux 原生部署

推荐使用 Linux 一键引导脚本 `scripts/install.sh`（支持原生与 Docker Compose）。支持 Ubuntu 20.04+、Debian 11+、RHEL / CentOS Stream / Rocky / Alma / Fedora、openSUSE Leap、Arch、Alpine（amd64 与 arm64），会自动安装系统依赖（含 PostgreSQL 15+ 或 Docker + Compose v2），非 root 用户通过 `sudo` 提权。

在线运行（任选 curl 或 wget）：

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
bash <(wget -qO- https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
```

在已克隆的仓库根目录也可直接执行 `bash scripts/install.sh`。

未归档的 Debian 版本遇到 APT 下载故障时，脚本会先用 IPv4 重试，再临时使用 Debian 官方源（优先 HTTPS）。回退过程仍校验签名，不改写系统源配置。

### 交互流程概要

不带参数且在终端中运行时，按中文引导依次选择：

1. 安装方式：原生（默认，推荐）或 Docker Compose。
2. 数据库（原生模式）：自动安装并初始化本机 PostgreSQL 15+（默认），或使用外部 PostgreSQL。选外部库时可提供管理员账号由脚本代建库和隔离角色（口令不回显），也可不提供、稍后在网页向导填写迁移与运行账号凭据。
3. 域名与 HTTPS：可选绑定域名并开启内置 ACME 自动 HTTPS（监听 80/443），默认保持 HTTP。
4. 应用监听端口（默认 8080）与开放范围（原生默认 `0.0.0.0`，Docker 默认 `127.0.0.1`），以及检测到 firewalld / ufw 时是否放行端口。
5. 核对配置摘要（不含口令）后确认安装。

原生安装优先下载 GitHub Release 并校验 SHA256。对官方源，若 OpenSSL 支持 Ed25519，脚本会先用内置公钥验证 `checksums.txt.sig`。签名下载失败或验签失败时立即中止，不自动回退。自定义仓库、镜像和不支持验签的系统沿用 SHA256 校验。

若无可用发行包、下载包失败或 SHA256 不匹配，默认可回退到源码构建（交互模式先确认，非交互模式自动回退）。脚本会自动下载并校验独立的 Go 和 Node.js 工具链。检测到已有安装时只提示退出或修复，不覆盖配置或重新初始化数据。

### 安装目录与服务管理（原生模式）

| 路径 | 内容 |
| --- | --- |
| `/opt/ds-panel` | root 所有的程序目录（0755）：`run.sh` 启动脚本（root 所有，0755）及许可证文件；不在此处直接放服务二进制 |
| `/opt/ds-panel/bin` | 程序二进制 `ds-panel`（目录属主 `ds-panel:ds-panel`，0755，供在线升级原子替换）；目录中不放 root 执行的脚本 |
| `/etc/ds-panel` | 环境配置 `ds-panel.env`（0640，`root:ds-panel`）、非敏感元数据 `install.meta`、根密钥 `keys/root.key` 与备份密钥 `keys/backup.key`（0400，`ds-panel`）、随包库凭据文件（权限 0600/0700，属主 `ds-panel`） |
| `/var/lib/ds-panel` | 站点数据目录（属主 `ds-panel:ds-panel`，权限 0700） |
| `/var/lib/ds-panel-backups` | 在线升级前的加密备份目录（`DS_UPGRADE_BACKUP_DIR`，属主 `ds-panel:ds-panel`，权限 0700） |
| `/etc/systemd/system/ds-panel.service` 或 `/etc/init.d/ds-panel` | systemd 单元或 OpenRC 脚本（指定 `--no-systemd` 时不创建） |

- 使用 systemd：`systemctl status ds-panel`、`systemctl restart ds-panel`、`journalctl -u ds-panel -f`。
- 使用 OpenRC：`rc-service ds-panel status|restart`，日志在 `/var/log/ds-panel/ds-panel.log`。
- 指定 `--no-systemd` 或未检测到运行中的 init 系统：执行 `/opt/ds-panel/run.sh` 前台启动。

原生安装开箱支持管理后台「系统升级」一键签名升级、重启与失败回滚：安装时已生成专用备份加密密钥并在 `ds-panel.env` 中配置 `DS_BACKUP_KEY_FILE` 与 `DS_UPGRADE_BACKUP_DIR`，systemd 单元在 `ProtectSystem=strict` 下仅额外放开数据目录、`/opt/ds-panel/bin` 和备份目录。服务仍以 `ds-panel` 用户运行；`run.sh`、systemd 单元、OpenRC 脚本与 `ds-panel.env` 均归 root 所有，服务用户无法替换或篡改 root 可能执行的文件。备份密钥 `keys/backup.key` 请另行离线保存，用于日后解密升级前备份。

已初始化但尚未提交向导的原生站点，重跑一键脚本选择 **3** 或运行 `sudo bash scripts/install.sh upgrade-wizard --yes`，即可[升级到最新正式 Release](../docs/ops/upgrade.md#原生部署尚未完成安装向导)。

重新运行 `install.sh` 时，选择退出（默认）不会修改任何文件或服务。选择「执行修复」或直接运行 `sudo bash scripts/install.sh repair --yes` 才会将旧位置 `/opt/ds-panel/ds-panel` 迁移到 `/opt/ds-panel/bin/ds-panel`、补齐备份密钥与目录配置并刷新启动脚本与服务单元（保留已有数据和自定义密钥配置），同时重启原本正在运行的服务。若外部数据库站点未在主机环境文件中配置独立迁移凭据（`DS_DB_USER` / `DS_DB_PASSWORD_FILE`），在线升级会跳过自动迁移并按提示给出 `migrate` 指引。Docker 部署保持容器镜像升级方式，不在容器内替换二进制。

数据库模式说明：

- 本机建库或外部库代建库（提供了 `--db-admin-user`）：使用「随包数据库」模式，脚本已生成迁移与运行账号口令文件，网页向导中选择**随包数据库**即可，无需手填口令。
- 外部库仅写地址（未提供管理员口令）：使用「外部数据库」模式，需在网页向导中选择**外部数据库**并填写迁移与运行账号凭据。非回环外部库要求 TLS `verify-full`。

### 主要参数

参数均支持 `DS_INSTALL_` 前缀环境变量（如 `DS_INSTALL_METHOD`、`DS_INSTALL_DB`、`DS_INSTALL_DB_URL`、`DS_INSTALL_PORT`、`DS_INSTALL_FROM_SOURCE`）。外部库管理员口令建议通过环境变量 `DS_INSTALL_DB_ADMIN_PASSWORD` 传入，避免留在命令行历史中。完整选项运行 `bash scripts/install.sh --help` 查看。

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-y`、`--yes` | 关闭 | 非交互模式，按参数与默认值执行 |
| `--method native\|docker` | `native` | 安装方式：原生或 Docker Compose |
| `--db local\|external` | `local` | 本机自动安装 PostgreSQL 15+，或使用外部数据库 |
| `--db-url URL` / `--db-host HOST` | 无 | 外部库连接 URL，或主机 IP / 域名 |
| `--db-port PORT` | `5432` | 外部库端口 |
| `--db-name NAME` / `--db-schema NAME` | `ds_panel` | 数据库名与 schema（小写字母、数字、下划线，不能以数字开头） |
| `--db-admin-user USER` | 无 | 外部库管理员账号，配合 `DS_INSTALL_DB_ADMIN_PASSWORD` 由脚本代建库与角色 |
| `--port PORT` | `8080` | 应用端口（`--tls auto` 时使用 80/443 监听项） |
| `--listen-addr ADDR` | `0.0.0.0`（Docker 为 `127.0.0.1`） | 应用监听地址 |
| `--domain DOMAIN` | 无 | 站点域名 |
| `--tls off\|auto` / `--tls-mode` | `off` | `auto` 开启内置 ACME 自动 HTTPS；`--acme-email EMAIL` 设置联系邮箱 |
| `--from-source` / `--source-dir DIR` | 关闭 | 强制源码构建（自动准备所需 Go/Node 工具链）；`--source-dir` 指定本地源码目录，省略时优先使用当前本地仓库或自动通过 git 克隆 / 源码 tarball 获取源码（一种失败自动换另一种） |
| `--version VER` | `latest` | 指定 Release 标签；显式指定后若该版本 Release 下载/校验失败则报错退出，不回退到其他版本或源码 |
| `--no-source-fallback` / `--source-fallback` | 开启回退 | 关闭或开启 Release 不可用时的源码构建自动回退；环境变量 `DS_INSTALL_NO_SOURCE_FALLBACK=true` 等效于 `--no-source-fallback` |
| `--cleanup-toolchain` / `--keep-toolchain` | 交互询问（默认清理）；`--yes` 时保留 | 源码构建后是否清理工具链目录（默认 `/opt/ds-panel/toolchain`）；`--cleanup-toolchain` 立即清理，`--keep-toolchain` 保留以便后续使用，卸载时保留的工具链也会被清理 |
| `--rebuild-frontend` | 关闭 | 强制重新构建前端；默认仅在源码缺少 `web/dist` 时自动安装 Node.js（含 npm）并执行 `npm ci && npm run build`，已有提交的前端产物时直接嵌入无需 Node |
| `--no-systemd` | 关闭 | 不注册系统服务，仅生成配置与 `run.sh` |
| `--start` / `--no-start` | 启动（`--no-systemd` 时不启动） | 安装后是否启动服务 |
| `--open-firewall` / `--no-firewall` | `--yes` 时不放行 | 是否自动放行 firewalld / ufw 端口 |

### 非交互安装示例

本机原生安装（自动安装本机 PostgreSQL 15+，Release 不可用时自动回退源码构建）：

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh) \
  --yes --method native --db local --port 8080
```

外部数据库（由脚本代建库，管理员口令经环境变量传入）：

```sh
export DS_INSTALL_DB_ADMIN_PASSWORD='你的管理员口令'
curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh \
  | bash -s -- --yes --method native --db external \
      --db-host 10.0.0.20 --db-port 5432 --db-name ds_panel \
      --db-admin-user postgres
unset DS_INSTALL_DB_ADMIN_PASSWORD
```

不自动建库的外部数据库（向导中再填迁移/运行凭据）：加 `--db external --db-host 10.0.0.20`，去掉 `--db-admin-user` 即可。

Docker Compose 安装：

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh) \
  --yes --method docker --port 8080
```

### 安装码获取方式

一次性安装码有效期 15 分钟，只在终端直接输出，不写入脚本日志或配置文件。

- **交互终端安装**：标准输出为终端且数据目录为空时，脚本会自动执行初始化（原生执行 `ds-panel init`，Docker 执行 `setup init`）并当场打印安装码。
- **非终端环境安装**（如 CI、后台重定向）后手动获取，或在交互终端重签安装码：
  - 原生模式首次初始化（数据目录为空且未生成根密钥时）：
    ```sh
    sudo -u ds-panel bash -c 'set -a; . /etc/ds-panel/ds-panel.env; set +a; /opt/ds-panel/bin/ds-panel init'
    ```
  - 原生模式已初始化、尚未完成向导时，用 `ds-panel reissue-code` 重签（旧码和安装会话立即失效）：
    ```sh
    sudo -u ds-panel bash -c 'set -a; . /etc/ds-panel/ds-panel.env; set +a; /opt/ds-panel/bin/ds-panel reissue-code'
    ```
  - Docker 模式在部署目录（在线下载默认 `/opt/ds-panel/src/deploy`，见脚本输出的部署目录）的**交互终端**中运行 `sudo docker compose run --rm --no-deps setup init`（首次）或 `sudo docker compose run --rm --no-deps setup reissue-code`（重签）。`init` 拒绝重复初始化已有数据。

拿到安装码后按[安装向导](#安装向导)完成网页配置；原生「随包数据库」无需手填数据库口令。

### 修复与卸载

`repair` 和 `uninstall` 都会根据 `/etc/ds-panel/install.meta` 与现有配置操作：

```sh
# 修复：重写 run.sh 与服务文件、修正属主与权限、补齐在线升级配置并重启服务（不覆盖数据与已有密钥）
sudo bash scripts/install.sh repair --yes

# 卸载但保留数据、配置、根密钥与数据库（交互模式会询问；--yes 默认保留数据）
sudo bash scripts/install.sh uninstall --yes

# 彻底卸载：删除程序、配置、数据、日志与 ds-panel 系统账号，并删除脚本创建的本机库和角色
#（不会卸载 PostgreSQL 软件包；Docker 模式会停止容器，--purge 时连同数据卷删除）
sudo bash scripts/install.sh uninstall --yes --purge
```

卸载（无论是否 `--purge`）都会一并删除 `/opt/ds-panel/toolchain` 下保留的源码构建工具链，不会卸载系统包管理器已安装的基础依赖。源码构建工具链只下载并校验后放入独立目录（不覆盖系统已有 Go/Node）：Go 取自 `go.dev` 官方二进制包（按源码 `go.mod` 版本要求选择），Node.js 在 glibc 发行版上取自官方 Node 24 二进制包，在 Alpine/musl 上优先使用 `apk` 的 `nodejs`、`npm` 软件包（版本不满足前端构建要求时回退到带 SHA256 校验的 musl 构建包）；构建缓存与下载临时文件在脚本退出或中断时自动清理。

若原生安装时使用了 `--no-systemd`，修复时也请加上 `--no-systemd`。完成向导的原生站点升级版本优先使用管理后台在线升级，或备份后替换二进制并按[升级](../docs/ops/upgrade.md)执行迁移；不要重跑安装覆盖数据。`uninstall` 默认保留升级前加密备份目录，`--purge` 会一并删除默认备份目录 `/var/lib/ds-panel-backups`。

### 手动源码构建（备选）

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

Compose 部署为实验性功能，使用主机网络。可直接用一键脚本安装（自动安装 Docker Engine 与 Compose v2、生成 `.env`、构建镜像并启动），也可按下方[手动方式](#手动使用-compose-安装)操作。

在仓库根目录或在线运行：

```sh
# 交互引导选择 Docker Compose
bash scripts/install.sh

# 非交互指定 Docker 模式
sudo bash scripts/install.sh --yes --method docker --port 8080
```

脚本行为说明：

- 自动安装依赖：缺失时通过系统包管理器或 `get.docker.com` 安装 Docker Engine 与 Compose v2，并启动 Docker 服务。
- `deploy/.env` 由脚本按所选参数写入（权限 0600）；未找到本地 `deploy/` 时会下载源码包到 `/opt/ds-panel/src`（可用 `--work-dir` 修改），使用其中的 `deploy/` 目录，也可通过 `--deploy-dir` 指定已有目录。
- 默认复用已存在的 `ds-panel:local` 镜像；不存在时执行 `docker compose build app` 构建，`--skip-build` 表示只复用已有镜像（不存在则报错）。Docker 模式本身就是从源码构建镜像，无需加 `--from-source`。
- 端口冲突（应用端口、`--pg-port` 默认 55432）会在写入前报错。检测到已存在的 Docker 卷 `ds-panel_data` 时拒绝重复初始化，防止覆盖站点数据。
- Docker 模式特有的监听与数据库参数：应用监听地址默认 `127.0.0.1`（对外开放加 `--listen-addr 0.0.0.0`），主机数据库端口用 `--pg-port`（默认 `55432`）调整；`--domain`、`--tls auto`、`--acme-email` 与原生模式相同。

Docker 模式安装后的安装码获取（重签）、安装完成后移除安装覆盖文件（`docker compose up -d --force-recreate db app`）及数据卷说明，见下方各节。卸载时无需再指定 `--method docker`：以 Docker 模式安装后执行 `sudo bash scripts/install.sh uninstall`（保留数据卷）或加 `--yes --purge`（删除数据卷），脚本会依据 `install.meta` 清理对应 Compose 项目。

### 手动使用 Compose 安装

除了运行脚本，也可以在 `deploy/` 中执行：

```sh
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
```

初始化容器必须在交互终端中运行（`setup` 要求输出为终端）。它不连接网络，也不保存日志，不要重定向它的输出。安装码过期时可将 `init` 换成 `reissue-code`。在安装向导中选择随包数据库。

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
| `-TlsMode` | `off` | `off` 或 `auto`（自动 HTTPS） |
| `-AcmeEmail` | 无 | ACME 账号邮箱 |
| `-HttpListen`、`-HttpsListen` | `:80`、`:443` | 自动 HTTPS 的 HTTP 与 HTTPS 监听地址 |
| `-SkipService` | 关闭 | 只安装文件，不注册服务 |
| `-Start` | 关闭 | 安装后启动 |

脚本不会创建数据库，也不会覆盖已有站点数据。请确保系统时间已同步。

## 安装向导

Linux 默认原生部署完成初始化后，直接打开 `http://<公网IP>:8080/install`。仅监听回环时使用 [本机向导](http://127.0.0.1:8080/install) 或下方 SSH 转发。已配置域名和 HTTPS 时使用 `https://<域名>/install`。[安装码](#安装码获取方式)和安装会话各有效 15 分钟。

HTTP 会明文传输安装码和管理员密码。请在可信网络操作，或使用 HTTPS、SSH 转发保护连接。保留向导预填的规范站点地址，安装后建议绑定域名并开启 HTTPS。

1. 运行环境检查。
2. 配置数据库。
3. 设置站点名称、币种和环境，创建首位管理员。
4. 确认安装。通过公网 IP 直连时，完成页会提示改用 HTTPS 或 SSH 转发登录。

选择 `demo` 可使用模拟上游和演示支付；正式站点选择 `production`。安装后无法更改环境。正式站点需要[通用 REST 上游](../docs/INTEGRATIONS.md#通用-rest)或自定义适配器。

默认部署只为向导、必要静态资源和安装 API 临时允许远程 HTTP。安装成功后该例外立即失效，`/install` 和安装 API 关闭。公开注册默认关闭。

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

## 绑定域名与 HTTPS

DS-Panel 支持两种 HTTPS 运行方式，安装时可用 `scripts/install.sh --tls-mode auto` 或 `scripts/install.ps1 -TlsMode auto` 开启，也可事后在配置中修改：

- **自动 HTTPS 模式（`DS_TLS_MODE=auto`）**：应用直接监听 `DS_HTTP_LISTEN`（默认 `:80`）与 `DS_HTTPS_LISTEN`（默认 `:443`），内置 ACME 自动签发与续期，支持 HTTP-01 和 TLS-ALPN-01 挑战。域名需已解析到本机，且公网能访问对应端口；建议将 `DS_ORIGIN` 设为 `https://主域名`。Compose 使用主机网络，监听地址会直接绑定在宿主机上。
- **反向代理 / 仅 HTTP 模式（默认 `DS_TLS_MODE=off`）**：应用只监听 `DS_LISTEN`（一键脚本原生安装默认 `0.0.0.0:8080` 且 `DS_ORIGIN=http://127.0.0.1:8080`，手动运行默认 `127.0.0.1:8080`）。由 Nginx、Caddy 等反向代理终止 TLS 时按上文设置 `DS_ORIGIN` 和 `DS_TRUSTED_PROXY`；仅内网使用时可通过回环或 SSH 隧道访问 HTTP。

常用配置项（Compose 写在 `deploy/.env`，原生部署设为服务环境变量）：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `DS_TLS_MODE` | `off` | `off`：反向代理 / 仅 HTTP；`auto`：内置 ACME 自动 HTTPS |
| `DS_HTTP_LISTEN` | `:80` | auto 模式 HTTP 监听地址，用于 HTTP-01 验证与跳转 HTTPS |
| `DS_HTTPS_LISTEN` | `:443` | auto 模式 HTTPS 监听地址，用于 TLS-ALPN-01 与 HTTPS 服务 |
| `DS_ACME_EMAIL` | 无 | ACME 账号联系邮箱，自动签发前建议设置 |
| `DS_ACME_STAGING` | `false` | 设为 `true` 使用 ACME 测试环境（证书不受浏览器信任，用于调试避免触发速率限制） |
| `DS_PUBLIC_IP` | 无 | 服务器公网 IP，用于域名解析核对提示；不设置时由解析检查目标推断 |

**后台「域名与证书」操作**：进入管理后台的「域名与证书」页面，按顺序操作：

1. **添加域名**：填写要绑定的域名（可多个）。
2. **解析检查**：确认域名 A / AAAA 记录已指向服务器公网 IP（或 `DS_PUBLIC_IP`）。
3. **签发或上传证书**：解析生效且端口可达时使用 ACME 自动签发；也可上传自有证书与私钥（PEM 格式）。
4. **站点策略**：指定**主域名**，按需开启**强制 HTTPS** 跳转和 **HSTS**。

**端口权限提示**：

- **Linux**：1024 以下端口（含 80/443）需要特权。Docker Compose 默认 `cap_drop: [ALL]` 且容器以非 root（uid 999）运行；在 auto 模式绑定 80/443 时，需在 `app` 服务中补充 `cap_add: [NET_BIND_SERVICE]`（并确保该能力对非 root 进程生效），或将监听改为 `:8080` / `:8443` 等高端口再配合反向代理/端口转发。原生进程可用 `setcap 'cap_net_bind_service=+ep' ./bin/ds-panel` 授予能力。
- **Windows**：绑定 80/443 端口需要管理员（Administrator）权限（并检查 Windows 端口排除范围或 IIS 等占用）。服务以 `LocalService` 运行且权限不足时，请改用非特权端口（如 `:8080` / `:8443`）并置于反向代理之后。
