# 升级

启动服务不会自动执行数据库迁移。如果数据库结构比服务端要求的版本旧，服务会进入维护模式，直到执行 `ds-panel migrate`。

检查当前版本与目标版本之间的[迁移文件](../../db/migrations/)，并确认已安装插件声明的 `core` 版本范围兼容目标版本。升级应用不会升级 PostgreSQL。

## 原生部署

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
