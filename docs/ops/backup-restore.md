# 备份与恢复

`backup` 创建加密归档，`restore` 将归档还原到独立环境。恢复成功后站点保持隔离，核账完成后再用 `restore --resume` 解除隔离。安装中断使用的是另一条命令 [recover](troubleshooting.md#安装中断)。

## 准备

- 在有兼容版本 `pg_dump` 和 `pg_restore` 的主机上运行。下例从仓库根目录使用[原生构建](../../deploy/README.md#linux-和-windows-原生版)的程序，路径与库名需按部署调整。
- **先停止应用写入，保持数据库运行。** 备份包含应用 schema、运行角色授权摘要、站点状态、私有附件及插件文件。数据库与文件须对应同一时间点。每日备份，升级前另做一次。
- 单独离线保管站点根密钥、历史解封材料和归档解密材料。站点根密钥不入包。将所有凭据文件和归档放在数据目录外，限制为操作者可读。不要记录文件内容。
- Compose 的应用镜像没有 PostgreSQL 客户端工具。可在 `deploy/` 下执行 `docker compose stop app`，使用能访问数据卷、凭据文件和数据库的独立维护环境。将下例的数据路径映射到实际卷，宿主机连接数据库默认使用 `127.0.0.1:55432`。备份成功后按需启动原服务。

## 创建加密备份

即使安装时使用了外部数据库模式，也需要明确指定源库、迁移角色和运行角色。下例使用独立的归档口令文件。也可将 `--passphrase-file` 换成 `--key-file` 指向专用的 32 字节备份密钥，两者互斥。

```sh
./bin/ds-panel backup \
  --data "$HOME/.ds-panel/data" --root-key-file "$HOME/.ds-panel/keys/root.key" \
  --out /backup/site.dsp --passphrase-file /private/archive.pass \
  --db-addr 127.0.0.1:5432 --db-name ds_panel --db-schema ds_panel \
  --db-user ds_migration --db-password-file /private/source-migration \
  --db-runtime-user ds_runtime
```

检查命令退出状态与加密标志，记录站点标识、迁移版本、账户和分录数量、未决任务与上游操作数。给每次备份分配独立文件名，定期执行恢复演练并[监测备份年龄](monitoring.md)。

## 在隔离环境恢复

准备独立空库和空数据目录。目标 schema 名称须与源站一致，迁移账号须能创建所需对象，运行账号遵循[最小权限要求](../../deploy/README.md#原生数据库与反代)。为目标准备两份独立的数据库凭据文件。非回环连接使用 `verify-full`，按需提供 `--db-tls-name` 和 `--db-ca-file`。

在隔离主机上将离线保存的站点根密钥安全放到 `--target-key-file` 指定的位置，以便解封已有业务凭据。该位置必须在目标数据目录外。若文件不存在，程序会生成新根密钥，需另行核实原有加密业务数据能否解封。

```sh
./bin/ds-panel restore --file /backup/site.dsp \
  --passphrase-file /private/archive.pass \
  --data /restore/data --target-key-file /restore/keys/root.key \
  --db-addr 127.0.0.1:5432 --db-name ds_restore \
  --db-user ds_migration --db-password-file /private/target-migration \
  --db-runtime-user ds_runtime --db-runtime-password-file /private/target-runtime
```

默认保留原站规范地址，可用 `--origin` 指定隔离站点地址。程序重建运行配置并校验迁移摘要、账本、文件和安装状态。保留 `restore-paused.json`，此时调度、出站任务和支付回调暂停，`/readyz` 返回 503。

## 核对与恢复运行

1. 对照备份摘要检查站点标识、账户余额、分录、附件、插件版本与未决操作。逐笔核对外部收款、退款和交付记录。
2. 演练副本保持网络隔离。正式切换前停用旧站入口和任务，防止两个站点同时交付。禁止用旧快照直接覆盖新交易。
3. 确认可以恢复后执行以下命令。复核通过才会移除隔离标记。

```sh
./bin/ds-panel restore --resume --data /restore/data --site-key-file /restore/keys/root.key
```

沿用目标数据目录、根密钥与规范地址启动服务，复查[就绪状态](monitoring.md#健康检查)，再开放入口。记录演练耗时与差异。若校验失败，保留现场排查，切勿手动删除标记、清空数据卷或重新初始化。
