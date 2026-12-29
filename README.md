# DS-Panel

DS-Panel 是一套面向独立开发者的自托管销售面板：用一个 Go 模块化单体同时承载同源 Web、业务 API 和后台任务，前端为内嵌的预构建 Vue 应用，首版只支持 PostgreSQL。

Linux 默认通过 Docker Compose 一起启动应用和数据库；Windows Server 或不使用容器的 Linux 运行同一程序的原生二进制。两条路径都在浏览器里完成初始化向导。

> 首版面向单站点，不承诺多机高可用。安装完成即可登录并管理站点；正式收款与交付必须分别配置通过验证的支付渠道和上游账号。

## 特性

- **浏览器安装向导**：环境检测、数据库配置、站点与首位管理员创建，安装完成后自动关闭安装路由。
- **重复安装防护**：数据目录锁文件与数据库唯一安装记录双标记；删除标记、重放请求、并发提交都不能覆盖现有站点。
- **用户与权限**：注册开关、会话管理、角色权限 + 对象归属 + 当前状态三重判定、多因素认证与恢复码、审计日志。
- **商品与报价**：周期定价、映射修订、报价快照；改价不影响旧订单。
- **订单、账本与余额**：双向账本、整单冲正、对账与发件箱；余额与支付全部以最小单位整数记账。
- **支付契约**：演示收银、可信回调、主动查询、异常款与退款；不提供把未知支付手工改成已支付的入口。
- **上游交付**：Mock 适配器与通用 REST 适配器共用同一套契约测试；受限出站代理、SSRF 防护与受审计的人工结案。
- **工单、私有附件与公告**：客服队列、内部备注隔离、按受众与时间窗口生效的公告。
- **插件宿主**：嵌入式 WebAssembly 运行时、签名校验、能力授权、钩子与事件；主题为声明式资源。
- **运维基线**：健康检查、升级迁移入口、备份恢复入口、依赖许可证清单与密钥扫描。

## 界面占位

截图尚未随仓库提供。请在 `docs/images/` 下按 `docs/images/README.md` 的命名补充安装向导、用户端、管理后台与深浅色主题截图，提交时一并更新本节。

## 快速开始

### Linux（Docker Compose，推荐）

需要：Linux 主机、Docker Engine、Docker Compose v2、两个空闲的回环端口（默认 8080 与 55432）。脚本不会安装系统软件、不会开放防火墙，也不会打印任何密钥。

```sh
git clone <仓库地址> ds-panel
cd ds-panel
scripts/install.sh
```

脚本会检查先决条件与端口、构建镜像、在一次性容器里生成随机数据库凭据并签发安装码、启动数据库与应用，最后打印后续步骤。可用 `scripts/install.sh --help` 查看端口、目录与发行包相关选项。

已有安装时脚本会拒绝重新初始化，只提示日常启动与恢复命令。

### Windows（原生二进制）

需要：Windows Server 或 Windows 10/11、已构建的 `ds-panel.exe`、可连接的 PostgreSQL 17（15 及以上可用）、管理员权限的 Windows PowerShell 5.1。

```powershell
powershell -ExecutionPolicy Bypass -File .\scripts\install.ps1 -Source <ds-panel.exe 路径>
```

脚本会创建安装目录、数据目录与密钥目录，把数据目录和密钥目录的 ACL 收紧为仅 SYSTEM、管理员与服务账户可访问，然后用绝对路径注册 Windows 服务（`-ServiceMode Task` 可改用开机计划任务）。它不会安装数据库、不会写入口令，也不会覆盖已有站点数据。

未提供 `-Source` 或 `-DownloadUrl` 时，脚本会提示本地构建命令或发行包地址，不会写死任何下载地址。

### 原生 Linux（不使用容器）

```sh
cd web && npm ci && npm run build && cd ..
go build -trimpath -o ds-panel ./cmd/ds-panel
ds-panel init --data data --key-file secrets/root.key
ds-panel serve --data data --key-file secrets/root.key
```

## 浏览器安装向导

1. 打开 `http://127.0.0.1:8080/install`。远程主机请用 `ssh -N -L 8080:127.0.0.1:8080 <账号>@<服务器地址>` 转发，并保持浏览器访问地址和端口一致。
2. 提交一次性安装码。安装码只在本机交互终端显示一次，15 分钟内有效；过期后在本机重新签发：
   - Compose：`docker compose run --rm --no-deps setup reissue-code`
   - 原生：`ds-panel reissue-code --data <数据目录> --key-file <密钥文件>`
3. 完成环境检测，选择随包数据库或已授权的外部库，填写站点信息与首位管理员账号。
4. 提交安装后向导关闭，跳转到正式登录页。Compose 部署请随后执行 `docker compose up -d --force-recreate db app` 移除首次安装挂载。

安装码、安装会话与数据库口令都不会写入 URL、容器日志或分析系统。请勿重定向或记录初始化输出。

## 升级

先备份，再迁移，最后验证：

1. 按 [docs/ops/backup-restore.md](docs/ops/backup-restore.md) 做一致性备份，并把根密钥单独离线保管；
2. 用新版程序在原服务身份与相同路径下执行一次 `ds-panel migrate`；
3. 核对账本与健康检查，再恢复对外服务。

完整流程、回退规则与失败处理见 [docs/ops/upgrade.md](docs/ops/upgrade.md)。不要通过删除安装标记或数据卷来“修复”升级失败。

## 插件与主题开发

- 插件 SDK：`sdk/v1/`（类型与契约）。
- 示例与打包工具：`extensions/samples/`（`builder.go`、`wasmgen.go`、`cmd/mkbundle/`）。
- 插件 API、清单、生命周期与能力沙箱：[docs/PLAN.md](docs/PLAN.md) 第 6 节。
- 主题继承、令牌与回退规则：[docs/PLAN.md](docs/PLAN.md) 第 8 节。
- 独立插件在市场中单独声明许可、维护者与支持范围；第三方资源不默认纳入主项目许可。

## 文档索引

| 文档 | 内容 |
| --- | --- |
| [docs/PLAN.md](docs/PLAN.md) | 技术方案：技术栈、安装流程、数据模型、插件 API、主题、安全运维与分阶段验收 |
| [deploy/README.md](deploy/README.md) | Compose 与原生部署、接口说明、数据库授权与本地验证 |
| [docs/ops/README.md](docs/ops/README.md) | 运维文档索引 |
| [docs/ops/upgrade.md](docs/ops/upgrade.md) | 升级流程与回退 |
| [docs/ops/backup-restore.md](docs/ops/backup-restore.md) | 备份与恢复入口、演练要求 |
| [docs/ops/monitoring.md](docs/ops/monitoring.md) | 健康检查与需关注的指标 |
| [docs/ops/troubleshooting.md](docs/ops/troubleshooting.md) | 常见故障与处理 |
| [CONTRIBUTING.md](CONTRIBUTING.md) | 开发环境、本地验证、提交规范与来源声明 |
| [SECURITY.md](SECURITY.md) | 漏洞报告方式、支持版本与部署安全建议 |
| [NOTICE](NOTICE)、[THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES) | 第三方组件与许可证清单 |

## 许可证

DS-Panel 以 [Apache License 2.0](LICENSE) 发布。第三方依赖的许可证见 [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES)，署名与通知见 [NOTICE](NOTICE)。产品名称、字标与品牌素材另行管理，源码许可不包含任何第三方项目的商标使用权。
