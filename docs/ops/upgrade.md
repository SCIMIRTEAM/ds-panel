# 升级流程

升级应用不会隐式跨数据库主版本。当前版本为 v0.1.0-rc1。升级前核对目标程序的系统、架构、数据库主版本、插件 API 和迁移范围。

## 升级前检查

1. 检查目标版本的[迁移文件](../../db/migrations/)，确认迁移范围、插件兼容性要求与已测试数据库主版本。
2. 确认插件清单中的插件都声明了兼容的新核心版本范围；不兼容的插件先升级或停用。
3. 确认备份可用：按 [backup-restore.md](backup-restore.md) 做一次一致性备份，并把根密钥与历史解封材料单独离线保管。
4. 确认磁盘空间与数据库连接正常；剩余空间低于 1 GiB 会警告，低于 64 MiB 会阻断。

## 升级步骤（Docker Compose）

在 `deploy/` 目录执行，保留原项目名、端口、卷与规范地址：

```sh
docker compose stop app
# 保持数据库运行，完成一致性备份后再继续
docker compose build app
docker compose -f docker-compose.yml -f install.yml run --rm --no-deps app migrate
docker compose up -d app
```

- 第一条命令停止应用以排空写操作；数据库可以保持运行。
- 迁移在一次性容器中执行，需要提供 `DS_DB_USER` 与 `DS_DB_PASSWORD_FILE`，指向原 schema 所有者及其私有凭据文件。`install.yml` 提供了这组挂载。
- 升级程序会取得本机排他锁与库内咨询锁，检查版本与摘要，并在单一事务中迁移。
- 迁移完成后请卸载迁移凭据，再以运行账号启动日常服务。

## 升级步骤（原生 Linux 与 Windows）

1. 停止服务（systemd 或 Windows 服务/计划任务），排空写操作。
2. 备份数据库、数据目录与根密钥（分开保管）。
3. 替换程序文件（Windows 使用 `scripts/install.ps1` 重新放置 `ds-panel.exe`，脚本不会改动站点数据）。
4. 在**原服务身份**、**相同路径**下执行一次迁移：

   ```sh
   DS_DB_USER=ds_migration DS_DB_PASSWORD_FILE=/private/source-migration \
     ./bin/ds-panel migrate --data "$HOME/.ds-panel/data" --key-file "$HOME/.ds-panel/keys/root.key"
   ```

   上例适用于 Linux 原生构建，请替换为实际路径。Windows 在当前 PowerShell 会话设置 `DS_DB_USER` 和 `DS_DB_PASSWORD_FILE`，使用原程序路径执行 `migrate`，显式传入原来的 `--data` 和 `--key-file`。

5. 移除迁移凭据，启动服务并验证。

## 验证

- `ds-panel health` 返回成功，`/healthz` 与 `/readyz` 均返回 200。
- 登录后查看 `/admin/overview`：待处理订单、账本与挂账差错、任务与发件箱积压、未决上游操作。
- 抽查账本：每笔分录合计为零，升级期间没有新增异常款或重复记账。
- 确认插件处于预期版本，主题回退到内置外观时仍可登录。
- 确认安装路由仍然关闭（`/install` 不可用）。

## 幂等与失败处理

- 重复执行已完成的迁移不会新建用户，也不会重复写入初始数据。
- 普通服务检测到旧版本结构时只进入维护状态，不会自动迁移。
- 迁移失败后请核对版本、权限与备份。**禁止通过删除安装标记、清空数据卷或重新初始化来重试。**
- 出现 `DS-I301`、`DS-I302` 等诊断编号时按 [troubleshooting.md](troubleshooting.md) 处理；`state/install.pending` 存在时在原服务身份下执行 `ds-panel recover`。

## 回退

- 只有在旧程序兼容新结构时，才可以只回退程序文件。
- 否则按完整恢复流程处理：还原同一时间点的数据库、状态文件与对应程序版本。
- **不得用旧快照直接覆盖升级后已接收的真实交易。** 若升级后已经产生新的收款或交付记录，必须与外部记录对账后再决定处理方式。
