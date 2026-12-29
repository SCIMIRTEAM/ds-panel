# 故障排查

处理原则：先备份与取证，再改动；不要删除安装标记、数据卷或根密钥来“修复”故障；不要把日志或凭据贴到公开渠道。

命令路径见[运维约定](README.md#命令速查)。`/healthz` 正常但 `/readyz` 返回 503 时，先核对[就绪原因](monitoring.md#健康检查)。

## 数据库连不上

- 现象：安装向导在数据库检测处阻断，或服务进入维护状态。
- 检查：`DS_DB_ADDR` 是否为唯一授权的 IP 与端口（不接受主机名、连接串或多目标）；库名、账号、schema 是否与授权一致；数据库版本是否为 PostgreSQL 15 及以上、编码是否为 UTF-8；是否允许至少两个并发连接。
- Compose：确认数据库容器健康（`docker compose ps`），端口是否与 `DS_PG_PORT` 一致；首次安装需要 `install.yml` 挂载的 `db-auth` 凭据。
- 外部库模式核对 `DS_EXTERNAL_DB_ADDR` 和 `DS_EXTERNAL_DB_NAME`。非回环连接必须使用 verify-full，私有 CA 需提供对应证书。
- 权限：运行账号不得拥有对象、管理权限、`CREATE` 或 `TEMP` 权限；检查 `PUBLIC` 的隐式授权。
- 注意：检测不会回显凭据或原始数据库错误；请在数据库侧查看日志。

## 数据目录只读

- 现象：向导报告目录只读或同卷原子替换失败；`state/` 不可写时无法持久化作废安装码。
- 处理：恢复挂载权限或 ACL 后重试。Linux 确认属主与权限（密钥文件 0600 或 0400），Windows 确认服务账户对数据目录与密钥目录的 ACL。
- Compose：应用容器以只读根文件系统运行，数据卷 `data` 必须可写，密钥卷 `keys` 为只读挂载。
- 剩余空间低于 64 MiB 会阻断，低于 1 GiB 会警告。

## 安装码过期或丢失

- 安装码与安装会话各自 15 分钟有效，只在本机交互终端显示一次。
- 重新签发：Compose 执行 `docker compose run --rm --no-deps setup reissue-code`；原生执行 `ds-panel reissue-code --data <数据目录> --key-file <密钥文件>`。
- 重新签发后刷新向导页面；旧会话与旧码失效。
- 已完成安装的站点没有公开的重置接口，`/install` 与安装 API 均已关闭。

## 端口被占用

- 现象：服务无法绑定监听地址，或 `scripts/install.sh` 报告端口被占用。
- 处理：`ss -ltn`（或 `netstat -ltn`）确认占用进程；停止占用进程，或用 `--app-port` / `--pg-port`（Compose 也可在 `deploy/.env` 设置 `DS_LISTEN`、`DS_PG_PORT`）改用其它端口。
- 已有 DS-Panel 安装时不要重新初始化，改用 `docker compose up -d db app`。

## 升级失败

- 现象：`ds-panel migrate` 报错，或服务启动后进入维护状态。
- 处理：核对发行包版本与迁移范围、数据库权限、磁盘空间与备份；查看诊断编号（见下）。
- 禁止通过删除安装标记、清空数据卷或重新初始化重试。
- 回退与恢复规则见 [upgrade.md](upgrade.md) 与 [backup-restore.md](backup-restore.md)。

## 诊断编号

| 编号 | 含义与处理 |
| --- | --- |
| `DS-I301` | 核对密钥、文件权限、规范地址、数据库连通性与双标记 |
| `DS-I301` | 核对根密钥、文件权限、规范地址、数据库连通性和双标记 |
| `DS-I302` | 存在 `state/install.pending`：在原服务身份与相同路径下执行 `ds-panel recover` |
| `DS-I303` | 事务未提交、旧会话已作废：执行 `ds-panel reissue-code` 重试 |
| `DS-I304` | 已提交并完成文件发布：无需重装 |
| `DS-I305` | 安装目标含来源不明数据：检查并换用已授权的独立空库后重新签发安装码 |

若没有可靠的待完成文件或标记不匹配，请停止安装并从同批备份恢复。

## Windows 服务无法启动（错误 1053）

- 现象：服务启动后报告“服务没有及时响应启动或控制请求”。
- 处理：先停止并禁用旧服务以免重复启动，再从仓库根目录用管理员 PowerShell 执行 `.\scripts\install.ps1 -ServiceMode Task -Source .\ds-panel.exe`，沿用原数据路径。
- 同时确认：服务账户对数据目录与密钥目录有权限；`--data` 与 `--key-file` 使用绝对路径；数据库环境变量已在机器级设置。

## 安装中断

- Compose：在运行中的应用容器执行 `docker compose exec app ds-panel recover`。
- 原生：在原服务身份与相同路径下执行 `ds-panel recover`。
- 恢复程序会验证密钥与批次，并在数据库咨询锁内核实状态；不会再次创建管理员。

## 镜像构建失败

- 检查 Docker 与 Compose v2 版本、前端依赖安装（`npm ci`）与磁盘空间。
- 构建上下文为仓库根目录，`deploy/Dockerfile` 会构建前端并编译后端；`scripts/install.sh --skip-build` 可复用已有 `ds-panel:local` 镜像。
