# 备份与恢复

## 入口

备份与恢复的命令入口是：

```sh
ds-panel backup  --data <数据目录> --key-file <密钥文件>
ds-panel restore --data <数据目录> --key-file <密钥文件>
```

这两个子命令由独立的备份恢复交付实现，参数与输出格式以 `ds-panel backup --help`、`ds-panel restore --help` 的实际输出为准。若当前构建尚未包含它们，请先执行 `ds-panel` 查看可用子命令，并使用下文的**手工等价流程**；两者的备份范围与恢复要求完全一致。

## 备份范围

| 内容 | 是否必须 | 说明 |
| --- | --- | --- |
| 数据库 | 必须 | 完整一致快照，含业务数据、任务租约与事件发件箱 |
| `state/` | 必须 | 含加密运行配置 `runtime.enc`、`install.lock`、`bootstrap.guard` |
| `attachments/` | 必须 | 工单私有附件正文，数据库只存元数据 |
| `plugins/` | 必须 | 插件清单与精确版本 |
| 站点配置与审计 | 必须 | 随数据库与 `state/` 一并保存 |
| 根密钥与历史解封材料 | 必须，**单独离线保管** | 不与数据库或数据目录放在同一份归档里 |

要求：

- 数据库、`state/` 与附件必须是**同一时间点**的一致性备份；升级前另做一次一致性备份。
- 备份需要加密保存，并定期验证可读性。
- 备份年龄是需要监测的指标之一，见 [monitoring.md](monitoring.md)。

## 手工等价流程（Compose 示例）

以下命令不会打印任何凭据；请把输出写入受保护的离线位置，并尽快加密。

```sh
# 1) 数据库（应用 schema 为 ds_panel，数据库名同为 ds_panel）
docker compose exec -T db pg_dump -U ds_panel -d ds_panel > db.sql

# 2) 数据目录（不含根密钥卷）
docker run --rm --entrypoint /bin/sh \
  -v ds-panel_data:/data:ro -v "$PWD":/backup ds-panel:local \
  -c 'tar -C /data -czf /backup/data.tar.gz .'

# 3) 根密钥单独导出到离线介质，不要与上面两份归档放在一起
docker run --rm --entrypoint /bin/sh \
  -v ds-panel_keys:/keys:ro -v "$PWD":/backup ds-panel:local \
  -c 'tar -C /keys -czf /backup/root-key.tar.gz .'
```

## 恢复与隔离演练

1. 准备**隔离环境**：独立主机或独立 Compose 项目，使用独立的数据库、卷与域名，不复用生产配置。
2. 恢复前禁用出站请求、支付回调与后台调度，避免恢复过程中产生真实外部操作。
3. 还原数据库、`state/`、`attachments/` 与插件；根密钥单独还原到数据目录之外。
4. 核对站点标识、账本（每笔分录合计为零）、附件与未决任务，并与外部记录（支付渠道、上游）对账。
5. 确认无误后**逐项放开**：先调度与内部任务，再出站，最后回调与对外入口。
6. 记录演练结果与耗时，据此调整备份频率与恢复步骤。

## 禁止事项

- 禁止恢复副本与原站同时对外交付或同时接收回调。
- 禁止用旧快照覆盖升级后已经接收的真实交易。
- 禁止用删除安装标记、删除数据卷或重新初始化的方式“修复”恢复失败。
- 恢复后不要重新签发安装码：已安装站点没有公开的重置安装接口，恢复只能通过本机权限与可核实的原站点资料完成。
