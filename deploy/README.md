# 第 02 阶段 · 启动与环境检测

仅本机操作者可签发安装码。正常启动不会创建任何引导文件。向导验证成功后只做环境检测，不提交安装，不迁移数据，不创建管理员，也不写入安装完成标记。

## Linux Compose

在 `deploy/` 下使用 Docker Compose v2。默认端口为应用 8080、PostgreSQL 55432，均仅绑定主机回环。应用使用 Linux 主机网络保留真实来源，避免把网桥地址误判为回环。安装前确认两个端口空闲，按需将 `.env.example` 复制为 `.env` 调整端口。

首次在空白环境执行以下命令。

```sh
docker compose build app
docker compose run --rm --no-deps setup init
docker compose up -d db app
docker compose ps
```

第二条命令需要交互终端。一次性 setup 容器无网络且关闭日志驱动，生成数据库随机凭据并将安装码显示一次。请勿重定向或记录终端输出。访问 [本机向导](http://127.0.0.1:8080/install)，15 分钟内提交安装码。远程主机可使用本地端口转发并保持浏览器访问地址和端口一致。

日常启动只需 `docker compose up -d db app`。数据库正在启动或不可用时，向导仍可给出阻断原因。修复后选择「重新检测」。如需新码，执行 `docker compose run --rm --no-deps setup reissue-code`。重签立即撤销旧码及旧安装会话。

卷 `data` 存储引导状态，`keys` 独立存储根密钥，`db-auth` 存储数据库凭据，`pgdata` 存储 PostgreSQL 17 数据。应用只读挂载两个凭据卷。保留四个卷，勿用删除卷来修复故障。随包数据库初始化账户只用于此阶段的连接核验，应用强制使用只读会话。

## Linux 和 Windows 原生版

从仓库根目录构建。使用 Node.js 24、npm、Go 1.27，顺序如下。

```sh
cd web
npm ci
npm run build
cd ..
go build -trimpath -o ds-panel ./cmd/ds-panel
```

Windows 使用 `go build -trimpath -o ds-panel.exe ./cmd/ds-panel`。将二进制放入发行目录，在独立、仅服务账户可访问的工作目录中用同一账户执行命令。以下示例假定二进制已加入 PATH。

```sh
ds-panel init --data data --key-file secrets/root.key
ds-panel serve --data data --key-file secrets/root.key
```

默认命令为 `serve`，默认路径如上，也可设置 `DS_DATA_DIR` 和 `DS_KEY_FILE`。使用绝对路径可避免服务管理器工作目录变化。Windows 下请用专用账户，密钥和引导文件使用该账户独享的 ACL。Linux 密钥文件权限为 0600，可降至 0400。不要把密钥放进数据卷或静态目录。

- `init` 仅接受新建或空的数据根和未占用的密钥路径。初始化中断后先核对已有文件，不能直接覆盖。
- `reissue-code` 使用与初始化相同的路径参数。安装码过期、会话失效或进程重启后如已用码，重新签发并刷新向导。安装码和安装会话各自有效 15 分钟。
- `health` 检查本机监听端口的 `/healthz`，只表示进程存活。未引导时根页面展示第 01 阶段样例，`/install` 不会接受安装码。
- `state/` 必须可写才能持久化作废安装码。整个数据卷只读时先恢复挂载权限并重试。已领取后，向导可报告目录只读和同卷替换失败。剩余空间低于 64 MiB 阻断，低于 1 GiB 警告。Windows 不主动访问外部授时源，请人工确认系统时间同步。

## 原生数据库与反代

本机设置下列环境变量并重启服务。浏览器没有修改检测目标的接口。未配置数据库时显示阻断，仍可检查其余项目。

| 环境变量 | 用途 |
| --- | --- |
| `DS_DB_ADDR` | 唯一授权的 IP 和端口，例如 `127.0.0.1:5432`。不接受主机名、连接串或多目标 |
| `DS_DB_NAME`、`DS_DB_USER` | 已存在的数据库和仅供只读连接检测的账户 |
| `DS_DB_PASSWORD_FILE` | 独立私有文件的路径，内容为一行凭据。Linux 使用 0400 或 0600，Windows 使用仅服务账户可读的 ACL |
| `DS_DB_TLS_NAME`、`DS_DB_CA_FILE` | 证书名称和可选的 PEM CA 文件。非回环目标始终使用 verify-full，默认校验固定 IP 并使用系统证书库。证书名称不参与选址 |
| `DS_LISTEN`、`DS_ORIGIN`、`DS_TRUSTED_PROXY` | 等价于 `--listen`、`--origin`、`--trusted-proxy` |

默认只允许从回环直连 `http://127.0.0.1:8080`。在同机反代上终止 TLS 时，设置 `DS_ORIGIN=https://panel.example.invalid` 和 `DS_TRUSTED_PROXY=127.0.0.1`，替换为实际站点及反代来源。来源也可为受控的窄 CIDR。代理须覆盖 Host 为规范外部主机名并覆盖 X-Forwarded-Proto 为 https，保留浏览器 Origin。限制后端端口仅反代可达，禁止记录请求体、Cookie 和令牌。只有来自可信地址且满足上述条件的请求可访问向导。

安装 API 使用同源的 `/api/v1/install/` 前缀。`GET status` 查询阶段并在有效会话下恢复 CSRF 令牌，`POST claim` 只接收表单字段 `code`，`POST checks` 要求空请求体、会话 Cookie 和 `X-CSRF-Token`。写请求均核对 Origin。检测不回显凭据或原始数据库错误。
