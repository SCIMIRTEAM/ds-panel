# 升级

启动服务不会自动执行数据库迁移。如果数据库结构比服务端要求的版本旧，服务会进入维护模式，直到执行 `ds-panel migrate`。

检查当前版本与目标版本之间的[迁移文件](../../db/migrations/)，并确认已安装插件声明的 `core` 版本范围兼容目标版本。升级应用不会升级 PostgreSQL。

## 原生部署尚未完成安装向导

旧版已执行 `init` 但尚未提交安装时，后台不可用，`ds-panel upgrade` 缺少加密备份所需的运行配置，`migrate` 也会拒绝执行。此时 `/readyz` 返回 `not_installed` 属正常现象。

Linux 一键脚本原生安装已执行 `init`、尚未提交向导时，重新运行一键脚本，输入 **3** 升级到最新正式 Release。直接回车退出，选 **2** 只执行修复。非交互升级请以 root 或具备免密 sudo 权限的用户运行：

```sh
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh) upgrade-wizard --yes
```

升级前请将域名解析到本机公网 IP，腾出并放行 TCP 80/443。升级不需要 `--domain`。

脚本用 OpenSSL 校验官方签名和 SHA256。v0.1.1 未完成向导的直连安装升级到 v0.1.2 后，原 8080/TLS=off 切换为 80/443 和自动 HTTPS，保留数据库配置、数据与密钥。运行中的 systemd/OpenRC 服务会重启，启动或健康检查失败会恢复原程序和监听配置。已停止的服务保持停止，手工启动的进程请先停服。

v0.1.2 默认直连配置（自动 HTTPS、80/443）升级到 v0.1.3 时保留配置、数据和密钥。脚本始终选择最新正式版，升级前请确认目标版本。

升级或重启后请刷新手机上的安装页。未使用的安装码从签发起 15 分钟内仍有效，重启不会延长有效期。已验证的安装码不能复用，服务重启会结束安装会话。仅当码已过期、遗失或会话失效时，才需以 root 在本机执行 `ds-panel reissue-code` 并重新验证。重签会立即撤销旧码和旧会话。

在可信网络打开 `http://<公网IP>/install`。验证安装码和数据库后必须填写域名，解析通过并签发证书后才能完成安装。提交中断请先[恢复](README.md#安装中断)。

## 原生部署（已完成向导）

1. 停止服务。
2. [创建备份](backup-restore.md)。
3. 构建或安装新版本程序。Windows 上使用新程序和原有路径重新运行 `scripts/install.ps1`。
4. 以原服务用户运行迁移，数据库使用原 schema 的所有者账号：

```sh
DS_DB_USER=ds_migration DS_DB_PASSWORD_FILE=/private/source-migration \
  ./bin/ds-panel migrate --data "$HOME/.ds-panel/data" --key-file "$HOME/.ds-panel/keys/root.key"
```

在 PowerShell 中，为当前会话设置 `DS_DB_USER` 和 `DS_DB_PASSWORD_FILE`，并传入相同的绝对路径。

5. 移除迁移凭据，启动服务。

## Docker Compose

在 `deploy/` 中执行，保持原有的项目名、端口、数据卷和站点地址：

```sh
docker compose stop app
# Create a backup while the database is still running.
docker compose build app
docker compose -f docker-compose.yml -f install.yml run --rm --no-deps app migrate
docker compose up -d app
```

`install.yml` 只向一次性迁移容器提供迁移凭据。最后一条命令使用运行账号启动应用。

## 升级后检查

确认 `/healthz` 和 `/readyz` 返回 200，然后登录并查看 `/admin/overview` 和 `/admin/ledger`。

迁移会获取本机锁和数据库咨询锁，并在单个事务中执行。所有迁移完成后，再次运行 `migrate` 不会做任何更改。

## 失败与回退

迁移失败时，检查数据库权限、磁盘空间和[诊断编号](README.md#诊断编号)。不要删除安装标记，也不要重新运行 `init`。

只有旧版本程序支持当前数据库结构时，才能仅回退程序。否则，恢复升级前的备份，并使用对应的旧版本程序。恢复前先核对升级后产生的交易。

## 在线升级

### 后台操作

管理员与站点所有者可在 `/admin/upgrade`（导航「系统」分组 →「系统升级」，后端校验 `site.manage`）查看当前版本、提交、构建时间、部署方式、最新版本、各版本更新内容（服务端与前端均解析为受限节点渲染，不执行原始 HTML 或 `javascript:` 链接）、发布时间与升级历史。

- **检查更新**：从更新源拉取版本列表并写入缓存（默认缓存 10 分钟，手动检查有最小间隔与限流退避；支持 `ETag` 条件请求）。关闭「启用在线更新检查」后不再发起出站请求，适用于离线/内网环境。
- **更新源**：默认 `https://api.github.com/repos/SCIMIRTEAM/ds-panel/releases`，可在更新设置中改为遵循 GitHub Releases API JSON 格式的自建 HTTPS 地址。更新源请求与安装包下载均走出站加固客户端（公网 IP 校验、IP 固定防 DNS 重绑定、禁止环境代理、逐跳校验重定向、大小与超时限制）。生产环境禁止 HTTP 与内网/回环地址；仅测试环境显式设置 `DS_UPGRADE_ALLOW_LOCAL_TEST=true` 时放行 `127.0.0.1` / `localhost` 回环 HTTP mock 源。
- **渠道**：稳定版（过滤 `prerelease` 标记或带预发布后缀的版本）或预发布版。
- **一键升级 / 回滚**：实时轮询步骤（下载→校验→备份→停止任务→替换→迁移→重启→健康检查）与日志。仅允许升级到更高版本；降级必须在确认弹窗勾选确认（或 API 传 `allowDowngrade: true`）。同一时间仅允许一个升级/回滚任务（跨进程文件锁 `upgrade/upgrade.lock`）。关键动作与结果均写入 `audit_logs`。

### 命令行（SSH）

```sh
./ds-panel version
./ds-panel upgrade --check --data /path/to/data --key-file /path/to/root.key
./ds-panel upgrade [--version v0.2.0] [--allow-downgrade] [--yes] --data /path/to/data --key-file /path/to/root.key
./ds-panel rollback --yes --data /path/to/data --key-file /path/to/root.key
```

非交互终端必须传 `--yes`；未传 `--version` 时升级到当前渠道最新版本。CLI 与后台共用 `internal/upgrade` 逻辑。

### 签名校验与密钥配置

发布产物命名：`ds-panel_<version>_linux_<amd64|arm64>.tar.gz`（内含 `ds-panel`、`LICENSE`、`NOTICE`、`THIRD_PARTY_LICENSES`）与 `ds-panel_<version>_windows_amd64.zip`。同时发布：

- `checksums.txt`：`sha256sum` 格式（`<64位hex>  <文件名>`）。
- `checksums.txt.sig`：对 `checksums.txt` 原始字节做 Ed25519 签名后的 Base64 文本。

升级前依次校验：受信公钥非空 → Ed25519 签名 → 安装包 SHA256 → 解压仅取根目录可执行文件（拒绝符号链接）→ 新二进制 `version` 自检，任一失败即中止且不替换现有程序。

受信公钥来源（可并存）：

1. 源码、Docker 和官方发布包默认只内置正式 Ed25519 公钥 `RG9H+UCyJD2IPcw2pQbwG6mOY0UJFxdPJt9gwNbVSC4=`。Docker 构建参数 `DS_RELEASE_PUBKEY` 为空时保留该公钥。测试可显式注入独立的 TEST-ONLY 公钥。
2. 环境变量 `DS_UPGRADE_PUBLIC_KEYS`（逗号或换行分隔的 Base64 公钥）。
3. 后台「更新设置」中的额外可信公钥（自建更新源使用）。

私钥格式与生成：GitHub Actions secret 名称为 **`DS_PANEL_RELEASE_SIGNING_KEY`**，内容为 Base64 编码的 32 字节 Ed25519 种子或 64 字节私钥（推荐 32 字节种子）。生成与公钥导出：

```sh
# 生成新密钥对（私钥只显示一次，请离线妥善保存）
go run scripts/release-sign.go -genkey
# 已有私钥导出公钥（也可用于核对内置公钥）
DS_PANEL_RELEASE_SIGNING_KEY='<base64私钥>' go run scripts/release-sign.go -pubkey
# 也可使用 openssl 导出 32 字节种子：
openssl genpkey -algorithm ED25519 | openssl pkcs8 -topk8 -inform PEM -outform DER -nocrypt | tail -c 32 | base64 -w0
```

推送 `v*` 标签时，`release.yml` 在构建前核对签名密钥派生的公钥与源码内置公钥。密钥缺失或公钥不一致即终止。构建保留内置公钥，签名后用该公钥验签。可运行 `go run scripts/release-sign.go -builtin-pubkey` 查看内置公钥。

发布说明取自 `CHANGELOG.md` 对应版本，缺失时回退到最近提交列表。工作流创建 GitHub Release 草稿，带预发布后缀的版本自动标记为预发布版，由维护者审核后手动发布。轮换密钥时需用旧密钥签发过渡版本或安排手动升级。

### 部署方式限制与迁移说明

- **Docker**：容器根文件系统只读且版本由镜像决定，后台检测到 `/.dockerenv`（或 `DS_DEPLOY_MODE=docker`）时禁止容器内替换二进制，并显示 `docker compose stop app`、`docker compose pull`（或 `build`）、迁移与 `up -d` 指引。升级 Docker 站点请先备份再按上文「Docker Compose」流程操作。
- **一键脚本原生部署（systemd / OpenRC / `run.sh`）**：`scripts/install.sh` 已将二进制安装在服务用户可写的独立子目录 `/opt/ds-panel/bin/ds-panel`，并自动生成 32 字节备份密钥 `/etc/ds-panel/keys/backup.key`（0400），在 `ds-panel.env` 中写入 `DS_BACKUP_KEY_FILE`、`DS_UPGRADE_BACKUP_DIR=/var/lib/ds-panel-backups` 与 `DS_SYSTEMD_SERVICE`。systemd 单元在 `ProtectSystem=strict` 下仅将 `ReadWritePaths` 放开到数据目录、`/opt/ds-panel/bin` 与备份目录。`run.sh`（`/opt/ds-panel/run.sh`）、`/opt/ds-panel` 根目录、环境文件（0640，`root:ds-panel`）与 OpenRC 脚本均归 root 所有且服务用户不可写，避免 root 执行服务用户可替换的脚本或环境内容。OpenRC 与 `run.sh` 启动的服务不依赖 `systemctl`，正常升级与回滚通过 `SIGUSR2` 原地 `exec` 新二进制保持 PID 不变。旧脚本安装的原生站点执行 `install.sh repair` 可补齐上述配置并重启原本正在运行的服务，不会覆盖自定义备份密钥或口令配置；仅重跑 `install.sh` 并选择退出（默认）时不会修改任何文件或服务。
- **程序目录不可写**：禁止在线替换并给出 SSH 手动升级指引。
- **systemd / 普通进程**：服务启动时记录运行元数据到数据目录 `upgrade/server.json`（0600，含 PID、二进制路径、启动参数、用于兜底拉起的非敏感显式启动参数 `launchArgs` 与工作目录、`/readyz` 地址、随机 BootID；`launchArgs` 含数据目录与根密钥文件的绝对路径、监听地址、origin、TLS 模式与监听等，不记录任何口令或密钥内容）。升级由复制到数据目录的独立辅助进程（`ds-panel upgrade --apply --job-file ...`）执行，替换通过同目录临时文件 + `rename` 原子完成，旧二进制保留为 `<二进制路径>.prev`。重启通过向服务进程发送 `SIGUSR2` 触发优雅关闭监听器后原地 `exec` 新二进制（保持 PID 不变，兼容 systemd 监督），失败时再按 `Restart=` 等待、`systemctl restart` 或直接拉起兜底（兜底拉起使用 `launchArgs` 显式传入 `--data` / `--key-file` / `--listen` / `--origin` / TLS 参数，因此服务仅通过环境变量配置时也能在自动回滚、手动回滚后正确恢复）。
- **数据库迁移凭据**：`ds-panel migrate` 要求独立的 `DS_DB_USER` / `DS_DB_PASSWORD_FILE` 且迁移账号不能等于运行账号。配置了独立迁移凭据时，辅助进程用新二进制执行 `migrate`（凭据仅通过环境变量/文件路径传递，不写入日志、状态文件或前端响应）；未配置时跳过迁移。若新版本需要更高 schema，重启后服务按现有机制进入维护模式，`/readyz` 返回 `migration_required`，升级结果标记为「待执行迁移」并给出在主机执行 `ds-panel migrate` 的命令；完成迁移后服务自动恢复正常。

### 回滚与备份恢复

- 升级前必须存在备份密钥（`DS_BACKUP_KEY_FILE` / `BACKUP_KEY_FILE` 或 `DS_BACKUP_PASSPHRASE_FILE` / `BACKUP_PASSPHRASE_FILE`），否则拒绝升级，绝不明文备份。默认调用 `backup.Create` 在数据目录之外的目录（默认 `<数据目录父目录>/backups/`，可用 `DS_UPGRADE_BACKUP_DIR` 覆盖；一键原生安装已显式设为 `/var/lib/ds-panel-backups`）生成加密备份。使用一键脚本自动生成的密钥时，请离线保存 `/etc/ds-panel/keys/backup.key`，以便日后恢复时解密。
- 重启后 `/readyz` 在超时内未就绪时，自动将 `<二进制路径>.prev` 原子恢复并再次重启校验：
  - 若数据库未发生结构升级且旧版本恢复 `/readyz` 正常，任务标记为「已自动回滚」。
  - 若已执行迁移使 schema 版本高于旧版本要求，或旧版本仍未就绪，界面与日志给出从升级前加密备份恢复的完整指引（不自动覆盖线上数据库，避免丢失升级后产生的交易）。
- 手动回滚（后台按钮或 `ds-panel rollback`）会先校验 `.prev` 二进制 SHA256，并检查当前 schema 是否高于升级前 schema（高于则拒绝仅回退二进制；仅在已确认旧版本兼容当前数据库结构时才使用 `ds-panel rollback --force`）。手动回滚后的恢复隔离与核对步骤参见[备份与恢复](backup-restore.md)。

### 其他环境变量

| 变量 | 说明 |
| --- | --- |
| `DS_UPGRADE_SOURCE_URL` | 默认更新源 URL（未保存过设置时生效） |
| `DS_UPGRADE_CHANNEL` | `stable` 或 `prerelease` |
| `DS_UPGRADE_ENABLED` | `false` / `0` 时默认关闭检查 |
| `DS_UPGRADE_PUBLIC_KEYS` | 额外受信 Ed25519 公钥（Base64，逗号/换行分隔） |
| `DS_DEPLOY_MODE` | 强制指定部署方式：`docker`、`systemd` 或 `standalone` |
| `DS_SYSTEMD_SERVICE` | systemd 单元名（进程异常退出后兜底 `systemctl restart` 使用） |
| `DS_UPGRADE_BACKUP_DIR` | 升级前加密备份输出目录（必须在数据目录之外） |
| `DS_UPGRADE_ALLOW_LOCAL_TEST` | 仅测试用：设为 `true` 时允许 `127.0.0.1` / `localhost` 的 HTTP mock 更新源，生产严禁开启 |
