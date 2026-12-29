<div align="center">

# DS-Panel

自托管的云服务销售面板，集商品销售、实例交付与客户支持于一体。

[English](README.md) · [简体中文](README.zh-CN.md)

[![CI](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-007D9C?logo=go&logoColor=white)](go.mod)
[![Vue 3](https://img.shields.io/badge/Vue-3-237A58?logo=vuedotjs&logoColor=white)](web/package.json)
[![PostgreSQL 15+](https://img.shields.io/badge/PostgreSQL-15%2B-4169E1?logo=postgresql&logoColor=white)](deploy/README.md#原生数据库与反代)
[![Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-344563)](LICENSE)

![管理后台概览](docs/screenshots/admin-overview.png)

[功能](#功能) · [界面预览](#界面预览) · [快速开始](#快速开始) · [架构](#架构) · [插件开发](#插件开发) · [文档](#文档) · [路线图](#路线图)

</div>

> **v0.1.0-rc1 · 发布候选版**
>
> Linux 原生构建和 PostgreSQL 测试已通过。Compose 容器启动、Windows 真机运行和一键安装脚本全流程仍待实测。

## 功能

| 模块 | 能力 |
| --- | --- |
| 商品与订单 | 按周期定价，下单前确认报价快照，后续调价不影响已有订单。 |
| 余额与账单 | 以整数最小货币单位记账，核对复式账本，排查晚到款和重复收款。 |
| 服务实例 | 支持开通、续费、暂停、恢复和终止。上游结果不明时可先核对再重试。 |
| 客户支持 | 在共享队列处理工单，区分私有附件与内部备注，按受众定时发布公告。 |
| 站点管理 | 管理角色、会话、多因素认证和审计记录，预览主题，启用插件前审核权限。 |

## 界面预览

### 亮色

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-home.png" width="100%" alt="用户端首页"><br>用户端首页</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-catalog.png" width="100%" alt="浏览产品目录"><br>浏览产品目录</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-order.png" width="100%" alt="下单前确认报价"><br>下单前确认报价</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-wallet.png" width="100%" alt="查看余额与账单"><br>查看余额与账单</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-tickets.png" width="100%" alt="跟进用户工单"><br>跟进用户工单</td>
<td width="50%" align="center"><img src="docs/screenshots/portal-announcements.png" width="100%" alt="阅读站点公告"><br>阅读站点公告</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/admin-tickets.png" width="100%" alt="处理后台工单队列"><br>处理后台工单队列</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-plugins.png" width="100%" alt="浏览插件市场"><br>浏览插件市场</td>
</tr>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/install-wizard.png" width="100%" alt="环境检测"><br>环境检测</td>
<td width="50%" align="center"><img src="docs/screenshots/login.png" width="100%" alt="登录站点"><br>登录站点</td>
</tr>
</table>

### 手机端

<table>
<tr>
<td width="33%" align="center"><img src="docs/screenshots/mobile-home.png" width="100%" alt="手机端用户首页"><br>手机端用户首页</td>
<td width="33%" align="center"><img src="docs/screenshots/mobile-catalog.png" width="100%" alt="手机端产品目录"><br>手机端产品目录</td>
<td width="33%" align="center"><img src="docs/screenshots/mobile-admin.png" width="100%" alt="手机端管理后台"><br>手机端管理后台</td>
</tr>
</table>

### 暗色

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/portal-home-dark.png" width="100%" alt="用户端首页"><br>用户端首页</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-overview-dark.png" width="100%" alt="管理后台概览"><br>管理后台概览</td>
</tr>
</table>

### 主题设置

<table>
<tr>
<td width="50%" align="center"><img src="docs/screenshots/admin-themes.png" width="100%" alt="设置站点主题"><br>亮色 · 设置站点主题</td>
<td width="50%" align="center"><img src="docs/screenshots/admin-themes-dark.png" width="100%" alt="主题设置"><br>暗色 · 主题设置</td>
</tr>
</table>

## 快速开始

克隆仓库后，为新站点**任选一种**安装方式。除特别说明外，命令均从仓库根目录执行。

```sh
git clone https://github.com/SCIMIRTEAM/ds-panel.git
cd ds-panel
```

### Linux 原生构建

准备 Go 1.27、Node.js 24、npm 和 PostgreSQL 15+（CI 使用 17）。先按[数据库授权说明](deploy/README.md#原生数据库与反代)准备 UTF-8 空库、迁移账号和运行账号。示例授权本机数据库，向导中选择外部数据库。

```sh
(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel

export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve
```

保持服务运行。后续启动沿用相同路径与服务账号，安装完成后只执行 `serve`。

### Linux · 手动 Docker Compose（实验性）

需要 Docker Engine 和 Compose v2。确保本机回环端口 8080（应用）和 55432（PostgreSQL 17）空闲。

```sh
cd deploy
docker compose build app
docker compose run --rm --no-deps setup init
docker compose -f docker-compose.yml -f install.yml up -d db app
docker compose ps
```

### Linux · Compose 安装脚本（实验性）

环境要求同上。脚本检查端口、构建镜像、初始化卷并启动两个服务。

```sh
bash scripts/install.sh
```

### Windows · PowerShell 安装脚本（实验性）

使用管理员权限的 Windows PowerShell 5.1，构建工具和数据库要求同原生 Linux。示例使用计划任务模式，启动前请在任务可读取的系统环境变量中配置[数据库目标](deploy/README.md#原生数据库与反代)。

```powershell
Push-Location web
npm ci
npm run build
Pop-Location
go build -trimpath -o ds-panel.exe ./cmd/ds-panel
.\scripts\install.ps1 -Source .\ds-panel.exe -ServiceMode Task
& 'C:\Program Files\DS-Panel\ds-panel.exe' init --data 'C:\ProgramData\DS-Panel\data' --key-file 'C:\ProgramData\DS-Panel\keys\root.key'
Start-ScheduledTask -TaskName 'DS-Panel'
```

### 在浏览器中完成安装

1. 打开[本机向导](http://127.0.0.1:8080/install)，在 15 分钟内输入一次性安装码。请勿记录终端输出。过期后可[重新签发](docs/ops/troubleshooting.md#安装码过期或丢失)。远程部署使用 SSH 隧道或[可信 HTTPS 反代](deploy/README.md#原生数据库与反代)。
2. 完成环境检测。Compose 选择随包数据库，原生示例选择已授权的外部库，然后配置站点和首位管理员。
3. 要体验 Mock 上游和演示收银，请选择 **demo**。安装后环境固定，正式交易需分别验证支付渠道与上游交付配置。
4. 安装成功后，**两种 Compose 方式**都需在 `deploy/` 目录执行以下命令，移除首次安装挂载。

```sh
docker compose up -d --force-recreate db app
```

## 架构

Go 模块化单体在同一进程运行内嵌 Vue 3 应用、同源 API 和后台任务。PostgreSQL 保存订单、账本、任务租约和事件发件箱，私有附件存放在本地磁盘。

```text
Browser ── HTTP(S) ── DS-Panel (Go)
                      ├── Vue 3 + API + workers ── PostgreSQL
                      ├── Upstream interface ───── Mock / Generic REST
                      ├── Payment interface ────── Checkout / Query / Refund
                      └── Plugin host ──────────── wazero (WASM)
```

[支付插件契约](internal/payments/contract.go)涵盖收银、回调验证、查询和退款。[上游接口](internal/upstream/contract.go)提供 Mock 和通用 REST 两种适配器。核心分别记录支付与交付状态。宿主校验 Ed25519 签名，通过 wazero 运行仅获授权能力的 WASM 插件。主题使用声明式资源。

## 插件开发

从 [v1 SDK](sdk/v1/types.go)、[示例包](extensions/samples/)和[主题样例](extensions/samples/theme.json)入手。授权前请阅读[插件宿主与沙箱](deploy/README.md#插件宿主信任根与-webassembly-沙箱)。[示例打包工具](extensions/samples/cmd/mkbundle/)仅供本地测试。

## 文档

- [部署与接口说明](deploy/README.md) · [前端开发](web/README.md)
- [运维索引](docs/ops/README.md) · [升级](docs/ops/upgrade.md) · [备份与恢复](docs/ops/backup-restore.md)
- [监测](docs/ops/monitoring.md) · [故障排查](docs/ops/troubleshooting.md) · [设计与规划](docs/PLAN.md)

## 路线图

- **rc1 已实现** · 浏览器安装、下单、记账、实例管理、工单、签名扩展、迁移和隔离恢复。
- **正式发布前** · 验证 Compose 和 Windows 全新安装，实测两套安装脚本全流程，并按[验收计划](docs/PLAN.md#11-分阶段开发计划与验收)完成升级与恢复演练。

## 参与贡献

本地测试、提交规范与 DCO 签署方式见[贡献指南](CONTRIBUTING.md)。

## 安全

请按[安全策略](SECURITY.md)私下报告漏洞，移除凭据与用户数据。

## 许可证

[Apache License 2.0](LICENSE) · [NOTICE](NOTICE) · [第三方许可](THIRD_PARTY_LICENSES)
