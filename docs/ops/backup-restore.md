# 备份与恢复

备份包含应用 schema、运行账号授权信息、站点状态、私有附件和插件文件。归档中不包含站点根密钥。

## 准备

- 停止应用以停止写入，保持 PostgreSQL 运行。
- 使用与数据库服务端兼容的 `pg_dump` 和 `pg_restore`。
- 将归档和凭据文件放在数据目录之外，只允许操作人员访问。
- 单独离线保存站点根密钥，以及归档的解密密钥或口令。

Docker 镜像不包含 PostgreSQL 客户端工具。使用 Compose 时，在 `deploy/` 中运行 `docker compose stop app`，然后从能访问这些数据卷的维护环境执行备份。主机上的默认数据库地址是 `127.0.0.1:55432`。

## 创建备份

```sh
./bin/ds-panel backup \
  --data "$HOME/.ds-panel/data" --root-key-file "$HOME/.ds-panel/keys/root.key" \
  --out /backup/site.dsp --passphrase-file /private/archive.pass \
  --db-addr 127.0.0.1:5432 --db-name ds_panel --db-schema ds_panel \
  --db-user ds_migration --db-password-file /private/source-migration \
  --db-runtime-user ds_runtime
```

必须明确指定数据库，使用外部数据库安装的站点也一样。命令会输出归档摘要。

加密选项：

- `--passphrase-file`（`DS_BACKUP_PASSPHRASE_FILE`）：保存归档口令的文件。
- `--key-file`（`DS_BACKUP_KEY_FILE`）：专用的 32 字节备份密钥。在 `backup` 和 `restore` 中，`--key-file` 指备份密钥，而不是站点根密钥。
- `--allow-unencrypted`：写入或读取未加密归档。

口令文件和备份密钥二选一。Linux 一键脚本原生安装会自动生成升级前备份专用的 32 字节密钥 `/etc/ds-panel/keys/backup.key`（`DS_BACKUP_KEY_FILE`）并将在线升级备份写入 `/var/lib/ds-panel-backups`；该密钥与站点根密钥不同，恢复备份时需同时提供，请离线妥善保存。

## 恢复到隔离环境

在隔离主机上准备独立的空数据库和空数据目录。按[数据库](../../deploy/README.md#数据库)创建迁移账号和受限的运行账号。目标 schema 默认与备份中的一致。

将原站点根密钥复制到目标数据目录之外的路径。如果目标密钥文件不存在，恢复程序会生成新密钥，新密钥无法解密已保存的凭据。

```sh
./bin/ds-panel restore --file /backup/site.dsp \
  --passphrase-file /private/archive.pass \
  --data /restore/data --target-key-file /restore/keys/root.key \
  --db-addr 127.0.0.1:5432 --db-name ds_restore \
  --db-user ds_migration --db-password-file /private/target-migration \
  --db-runtime-user ds_runtime --db-runtime-password-file /private/target-runtime
```

除非设置 `--origin`，否则会保留原站点地址。非回环数据库需要使用 TLS；备份和恢复都支持 `--db-tls-name`、`--db-ca-file` 和 `--db-sslmode`（`disable` 或 `verify-full`）。

恢复时会检查迁移记录、账本、文件和安装状态。恢复后的站点保持暂停：后台任务、出站任务和支付回调均被禁用，`/readyz` 返回 503。

## 恢复站点运行

1. 对照备份摘要，检查账户、余额、账本分录、附件、插件版本和待处理操作。
2. 与外部提供方核对支付、退款和服务开通记录。
3. 切换流量前停止旧站点。

```sh
./bin/ds-panel restore --resume --data /restore/data --site-key-file /restore/keys/root.key

./bin/ds-panel serve --data /restore/data --key-file /restore/keys/root.key
```

重新开放站点前检查 `/readyz`。不要直接覆盖已有新交易的线上站点，先核对这些交易。

首次安装中断时，请使用 `ds-panel recover`，参见[故障排查](README.md#故障排查)。
