# 监测

## 健康检查

| 方式 | 命令或地址 | 含义 |
| --- | --- | --- |
| 命令 | `ds-panel health`（可加 `--listen`） | 请求本机监听端口的 `/healthz`，仅表示进程存活 |
| HTTP | `GET /healthz` | 公开的最小存活信息，不含站点数据 |
| 容器 | Compose 健康检查 | 应用容器使用 `ds-panel health`，数据库使用 `pg_isready` |
| 就绪 | `GET /readyz` | 已安装、数据库可用且未处于恢复隔离时返回 200，否则返回 503 |
| 指标 | `GET /metrics` | 需授权的 Prometheus 文本指标 |

`ds-panel health` 只说明进程在监听，不表示数据库可用、任务队列正常或支付与上游配置有效。安装未引导时根页面展示示例页，`/install` 不会接受安装码。

就绪检查失败时，`not_installed` 表示尚未安装，`database_unavailable` 提示检查数据库和安装状态，`restore_paused` 表示需要完成[恢复核对](backup-restore.md#核对与恢复运行)。

## 指标采集

采集端可使用服务进程环境变量 `METRICS_TOKEN` 配置的 Bearer 认证，或具有 `users.manage`、`owner.manage` 任一权限的登录会话。默认 Compose 文件未向应用传入该变量。限制采集网络范围，避免在日志中记录认证头。

建议先检查 `ds_panel_ready`、`ds_panel_db_up`、`ds_panel_restore_paused`，再跟踪 `ds_panel_outbox_backlog_count`、`ds_panel_payment_suspense_count` 和 `ds_panel_last_backup_age_seconds`。完整名称见[采集实现](../../internal/monitor/monitor.go)。

## 需要关注的指标

以下清单涵盖指标端点、管理后台与主机巡检。

| 指标 | 关注点 |
| --- | --- |
| 待交付订单年龄 | 付款后长时间未交付的订单 |
| 任务与发件箱积压 | 队列长度与最老任务年龄；进程停机时任务留在数据库中 |
| 未决上游操作 | `pending`、`unknown`、`manual`、`uncertain`、`checking` 状态数量 |
| 款项差异 | 挂账、异常款、金额或币种不符、取消后晚到款、同单第二笔款 |
| 回调失败 | 支付回调失败与重试情况、签名或时效校验失败 |
| 同步延迟 | 实例状态同步与续费到期时间的最近同步时间 |
| 插件熔断 | 插件超限执行、越权调用与熔断次数 |
| 备份年龄 | 最近一次成功备份距今时间 |
| 磁盘空间 | 数据卷剩余空间：低于 1 GiB 警告，低于 64 MiB 阻断 |
| 时钟 | 时间同步状态；Windows 不主动访问外部授时源，需要人工确认 |

管理后台 `/admin/overview`（需要 `overview.read` 权限）实时聚合待处理订单、账本与挂账差错、任务与发件箱积压、未决上游操作、待处理与未分派工单，以及有效与定时公告数量，并可一键跳转到对应运营队列。

## 巡检建议

- 每次部署后检查 `/healthz`、`/readyz` 和 `/admin/overview`。Compose 另查 `docker compose ps`。
- 每日：备份是否成功、备份年龄、队列积压与款项差异。
- 每周：未决上游操作与人工处置队列、插件熔断记录、磁盘增长趋势。
- 每次升级前后：账本抽查与健康检查，见 [upgrade.md](upgrade.md)。

## 日志

- 只记录关联号、结果码、耗时与脱敏引用；不记录请求原文、完整认证头、安装码或敏感 URL。
- 一次性 setup 容器关闭日志驱动；安装码只在交互终端显示一次。
- 反代与边缘组件同样不要记录请求体、Cookie 与令牌。
- 排查问题时不要把原始日志贴到公开渠道；先确认其中不含凭据与用户数据。
