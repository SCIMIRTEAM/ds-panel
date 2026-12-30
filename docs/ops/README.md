# 运维

- [升级](upgrade.md)
- [备份与恢复](backup-restore.md)
- [安装与配置](../../deploy/README.md)

## 命令

| 命令 | 说明 |
| --- | --- |
| `ds-panel version` | 输出当前版本、提交与构建时间 |
| `ds-panel serve` | 启动服务和后台任务（默认命令） |
| `ds-panel upgrade` | 检查更新（`--check`）或执行在线升级（`--yes`、`--version`、`--allow-downgrade`） |
| `ds-panel rollback` | 回滚到上一版本程序备份（`--yes`、`--force`） |
| `ds-panel init` | 初始化新的数据目录，输出一次性安装码 |
| `ds-panel reissue-code` | 在安装完成前重新签发安装码 |
| `ds-panel recover` | 恢复中断的首次安装 |
| `ds-panel migrate` | 执行尚未应用的数据库迁移 |
| `ds-panel health` | 检查本机 `/healthz` |
| `ds-panel backup` | 创建加密备份 |
| `ds-panel restore` | 将备份恢复到隔离环境 |

以服务用户运行维护命令，并使用与服务相同的数据和密钥路径。参数见[服务配置](../../deploy/README.md#服务配置)。

日常检查包括服务就绪状态、备份时间、任务队列和款项差异。请定期备份，并在每次升级前备份。

## 监控

| 接口 | 说明 |
| --- | --- |
| `GET /healthz` | 仅检查进程是否存活 |
| `GET /readyz` | 站点已安装、数据库可用且未处于恢复后的暂停状态时返回 200，否则返回 503 |
| `GET /metrics` | Prometheus 指标 |

```sh
./bin/ds-panel health --listen 127.0.0.1:8080
curl -s http://127.0.0.1:8080/readyz

# Compose, from deploy/
docker compose ps
docker compose exec app ds-panel health
```

`/readyz` 返回 503 时会给出以下原因之一：

| 原因 | 处理方式 |
| --- | --- |
| `not_installed` | 完成安装向导 |
| `database_unavailable` | 检查数据库和安装状态 |
| `migration_required` | 数据库结构版本低于当前程序要求，执行 `ds-panel migrate` |
| `restore_paused` | 完成[恢复后的步骤](backup-restore.md#恢复站点运行) |

采集 `/metrics` 时使用 `Authorization: Bearer <token>`，令牌为服务端的 `METRICS_TOKEN`；也可以使用具有 `users.manage` 或 `owner.manage` 权限的登录会话。默认 Compose 文件不传递 `METRICS_TOKEN`，需要时将其添加到 `app` 服务的环境变量中。

主要指标：

| 指标 | 含义 |
| --- | --- |
| `ds_panel_ready`、`ds_panel_db_up`、`ds_panel_restore_paused` | 服务和数据库状态 |
| `ds_panel_outbox_backlog_count` | 排队或运行中的后台任务 |
| `ds_panel_upstream_pending_operations_count` | 待完成的上游操作 |
| `ds_panel_payment_suspense_count` | 待核对的款项 |
| `ds_panel_ledger_frozen` | 账本因对账差异而冻结 |
| `ds_panel_last_backup_age_seconds` | 距最近一次记录的备份的秒数 |

完整列表见 [internal/monitor/monitor.go](../../internal/monitor/monitor.go)。管理后台 `/admin/overview` 还会显示待处理订单、未决上游操作和工单。

不要记录请求体、认证请求头、安装码或敏感 URL，反向代理也一样。

## 故障排查

修改已有站点前先备份。不要通过删除安装标记、数据卷或根密钥来修复错误。

### 安装码过期或丢失

安装码和安装会话在 15 分钟后过期。重新签发安装码并刷新向导：

```sh
# Native
./bin/ds-panel reissue-code --data "$HOME/.ds-panel/data" --key-file "$HOME/.ds-panel/keys/root.key"

# Compose, from deploy/
docker compose run --rm --no-deps setup reissue-code
```

执行 `init` 之前，根页面显示组件演示，`/install` 不接受安装码。安装完成后，安装程序会永久关闭。

### 安装中断

`recover` 需要连接数据库。使用与原安装相同的用户和路径。

```sh
./bin/ds-panel recover

# Compose, from deploy/
docker compose exec app ds-panel recover
```

### 无法连接数据库

- 检查数据库地址是否为 IP 和端口，以及数据库名、角色和 schema 是否与授权目标一致。
- 检查 PostgreSQL 版本（15+）、UTF-8 编码和连接数限制。
- 检查隐式授予 `PUBLIC` 的权限。运行账号不能有 `CREATE` 或 `TEMP` 权限。
- 非回环数据库需检查 TLS 证书和 CA。
- 使用 Compose 时，检查 `docker compose ps` 和 `DS_PG_PORT`。首次安装需要 `install.yml` 覆盖文件。

安装错误不会显示数据库错误详情，请查看 PostgreSQL 日志。

### 数据目录只读或磁盘已满

恢复数据目录（包括 `state/`）的写权限。在 Compose 中，应用根文件系统只读，`data` 必须可写，`keys` 为只读。剩余空间低于 64 MiB 时请释放磁盘空间。

### 端口被占用

使用 `ss -ltn` 查看监听端口。如需更换端口，在 `deploy/.env` 中设置 `DS_LISTEN` 和 `DS_PG_PORT`；原生部署可修改 `--listen`。如果 DS-Panel 已经安装，请启动已有站点，不要重新安装。

### 镜像构建失败

检查 Docker Engine、Compose v2、磁盘空间和软件包仓库的连接情况。`deploy/Dockerfile` 以仓库根目录为构建上下文。如需复用已有镜像，运行 `bash scripts/install.sh --skip-build`。

### Windows 错误 1053

停止并禁用现有服务，然后使用计划任务模式，以相同的数据路径注册同一个程序：

```powershell
.\scripts\install.ps1 -ServiceMode Task -Source .\ds-panel.exe
```

同时检查数据目录和密钥目录的 ACL，以及机器级数据库环境变量。

### 诊断编号

| 编号 | 处理方式 |
| --- | --- |
| `DS-I301` | 检查根密钥、文件权限、规范站点地址、数据库连接和安装标记 |
| `DS-I302` | 存在未完成的安装；运行 `ds-panel recover` |
| `DS-I303` | 安装事务已回滚；运行 `ds-panel reissue-code` |
| `DS-I304` | 安装已完成；无需重新安装 |
| `DS-I305` | 目标数据库含有来源不明的数据；授权另一个空数据库并重新签发安装码 |

如果安装标记不匹配，请[恢复一致的备份](backup-restore.md)。
