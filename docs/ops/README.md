# 运维文档索引

本目录面向部署并维护 DS-Panel 的站长与运维人员。DS-Panel 首版面向单站点、单应用部署，不承诺多机高可用。

## 文档

| 文档 | 内容 |
| --- | --- |
| [upgrade.md](upgrade.md) | 升级流程、迁移入口、回退规则与失败处理 |
| [backup-restore.md](backup-restore.md) | 备份与恢复入口、备份范围、隔离恢复演练 |
| [monitoring.md](monitoring.md) | 健康检查、需关注的指标与巡检建议 |
| [troubleshooting.md](troubleshooting.md) | 常见故障与处理步骤 |

部署方式、数据库授权与接口说明见 [deploy/README.md](../../deploy/README.md)，安全要求见 [SECURITY.md](../../SECURITY.md)。

## 约定

- **数据根布局**：数据根下分为 `state/`、`attachments/`、`plugins/`、`staging/`。插件按标识和版本只读加载，暂存目录不对 Web 开放。
- **根密钥**：根密钥位于数据目录之外，由独立挂载或系统凭据设施提供，不存入应用发布目录。Linux 使用 0600（可降至 0400），Windows 使用仅服务账户可读的 ACL。
- **双标记**：`state/install.lock` 与数据库 `installation` 唯一行必须匹配。两者都不可手工编辑或删除。
- **凭据**：数据库管理员凭据、迁移与运行账号口令文件都属于离线保管对象，不会出现在日志、页面或 API 中。
- **日志**：只记录关联号、结果码、耗时与脱敏引用，不记录请求原文、完整认证头、安装码或敏感 URL。

## 命令速查

| 命令 | 用途 |
| --- | --- |
| `ds-panel serve` | 运行服务（默认命令） |
| `ds-panel init` | 全新数据目录的初始化并签发一次性安装码（仅交互终端） |
| `ds-panel reissue-code` | 安装码过期后在本机重新签发 |
| `ds-panel recover` | 安装中断后的本机恢复 |
| `ds-panel migrate` | 升级时的迁移入口 |
| `ds-panel health` | 检查本机监听端口的 `/healthz`，仅表示进程存活 |
| `ds-panel backup` / `ds-panel restore` | 备份与恢复入口，见 [backup-restore.md](backup-restore.md) |

常用路径参数：`--data`（数据根，默认 `data` 或 `DS_DATA_DIR`）、`--key-file`（根密钥文件，默认 `secrets/root.key` 或 `DS_KEY_FILE`）、`--listen`、`--origin`、`--trusted-proxy`。服务管理器中的路径请使用绝对路径。

## 日常巡检

```sh
# Compose 部署
docker compose ps
docker compose exec app ds-panel health

# 原生部署
ds-panel health --listen 127.0.0.1:8080
```

随后在管理后台查看 `/admin/overview`，确认待处理订单、账本与挂账差错、任务与发件箱积压、未决上游操作与工单队列是否处于预期范围。
