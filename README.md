# DS-Panel

中文 | [English](README.en.md)

[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-344563)](LICENSE) [![Go 1.27](https://img.shields.io/badge/Go-1.27-007D9C?logo=go&logoColor=white)](go.mod) [![Vue 3](https://img.shields.io/badge/Vue-3-237A58?logo=vuedotjs&logoColor=white)](web/package.json) [![PostgreSQL 15+](https://img.shields.io/badge/PostgreSQL-15%2B-4169E1?logo=postgresql&logoColor=white)](deploy/README.md#数据库) [![CI](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/SCIMIRTEAM/ds-panel/actions/workflows/ci.yml) [![Release](https://img.shields.io/github/v/tag/SCIMIRTEAM/ds-panel?label=release)](https://github.com/SCIMIRTEAM/ds-panel/tags) [![Stars](https://img.shields.io/github/stars/SCIMIRTEAM/ds-panel)](https://github.com/SCIMIRTEAM/ds-panel/stargazers)

DS-Panel 是一个自托管的云服务器销售与管理面板，包含用户端、管理后台、计费、服务开通和客户支持。

服务端使用 Go，内嵌 Vue 3 前端，数据库使用 PostgreSQL。当前正式版为 [v0.1.0](CHANGELOG.md#010---2026-12-30)。

- 商品、报价、订单和复式记账的余额账本
- 服务开通、续费、暂停和终止
- 支持私有附件的工单，以及定时公告
- 角色、多因素认证和审计日志
- 签名 WASM 插件、主题和插件市场
- 域名绑定与自动 HTTPS（ACME 自动签发、自有证书上传与主域名跳转）
- 后台在线升级（Ed25519 签名与 SHA256 校验、加密备份、健康检查失败自动回滚）

![管理后台概览](docs/screenshots/admin-overview.png)

## 快速开始

### 一键安装脚本（Linux）

在 Linux 服务器上执行（非 root 用户会自动通过 sudo 提权）：

```sh
# 使用 curl
bash <(curl -fsSL https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)

# 或使用 wget
bash <(wget -qO- https://raw.githubusercontent.com/SCIMIRTEAM/ds-panel/main/scripts/install.sh)
```

脚本提供中文交互引导，可选择原生（systemd/OpenRC）或 Docker Compose、本机自动安装或外部 PostgreSQL，并自动安装依赖。支持 Ubuntu 20.04+、Debian 11+、RHEL / CentOS Stream / Rocky / Alma / Fedora、openSUSE Leap、Arch、Alpine（amd64 / arm64）。

原生安装优先下载 GitHub Release 并校验 SHA256。若 OpenSSL 支持 Ed25519，脚本还会验证官方清单签名，验签失败立即中止。没有可用的发行包时，脚本可自动准备 Go 和 Node.js 并从源码构建（可用 `--no-source-fallback` 关闭回退）。

先把域名的 A/AAAA 记录指向本机公网 IP，放行 TCP 80/443。非交互安装须传 `--domain panel.example.com`，可选 `--admin-path /xyz-manage` 预设后台路径（默认 `/admin`）。部署后以 root 运行 `ds-panel reissue-code`，在可信网络打开 `http://<公网IP>/install`。向导验证解析并签发证书、设置独立的管理后台路径，完成后显示后台访问地址（`https://域名<后台路径>`）。HTTP 明文传输，请优先使用 [SSH 隧道](deploy/README.md#安装向导)。

管理后台与前台用户中心分离，仅通过配置的后台路径访问（未配置的路径与旧路径均返回 404）。安装后可在后台「后台路径」页面复核身份修改，遗忘时可在主机执行 `ds-panel admin-path` 查看或 `ds-panel admin-path reset` 重置为 `/admin`。

### 从源码手动构建（备选）

需要 Go 1.27、Node.js 24、npm 和 PostgreSQL 15+。先按[数据库说明](deploy/README.md#数据库)创建空数据库。

```sh
git clone https://github.com/SCIMIRTEAM/ds-panel.git
cd ds-panel

(cd web && npm ci && npm run build)
go build -trimpath -o bin/ds-panel ./cmd/ds-panel

export DS_EXTERNAL_DB_ADDR=127.0.0.1:5432
export DS_EXTERNAL_DB_NAME=ds_panel
export DS_DATA_DIR="$HOME/.ds-panel/data"
export DS_KEY_FILE="$HOME/.ds-panel/keys/root.key"
./bin/ds-panel init
./bin/ds-panel serve --tls-mode auto
```

授予程序绑定 80/443 端口的权限后，打开 [http://127.0.0.1/install](http://127.0.0.1/install)，输入 `init` 输出的一次性安装码。Docker Compose 和 Windows 的安装方式见[安装与配置](deploy/README.md)，这两种方式均为实验性功能。

## 架构

```text
浏览器 → DS-Panel（Go）
           ├── 内嵌 Vue 3 前端、HTTP API、后台任务 → PostgreSQL
           ├── 上游适配器 → Mock、通用 REST
           ├── 支付提供方 → 收银、回调、退款
           └── 插件宿主 → wazero（WASM）
```

支付与服务开通相互独立。服务端在同一事务中记录资金交易和后续任务，再由后台任务将任务交给上游提供方执行。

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



## 文档

| 文档 | 内容 |
| --- | --- |
| [安装与配置](deploy/README.md) | Linux、Docker Compose、Windows、数据库和反向代理 |
| [运维](docs/ops/README.md) | 命令、监控和故障排查 |
| [升级](docs/ops/upgrade.md) | 在线升级、数据库迁移和回退 |
| [备份与恢复](docs/ops/backup-restore.md) | 加密备份和隔离恢复 |
| [插件与主题](docs/PLUGINS.md) | 插件 API、钩子、主题和市场 |
| [上游与支付](docs/INTEGRATIONS.md) | 适配器接口和 REST 协议 |
| [HTTP API](docs/API.md) | 网页界面使用的 API |
| [参与贡献](CONTRIBUTING.md) | 开发环境、前端和测试 |
| [安全](SECURITY.md) | 报告漏洞 |

## 路线图

- 使 Docker Compose 和 Windows 部署脱离实验状态。

## 许可证

[Apache License 2.0](LICENSE) · [NOTICE](NOTICE) · [第三方许可证](THIRD_PARTY_LICENSES)

独立分发的插件和主题自行声明许可证。

## Star 趋势

<a href="https://www.star-history.com/?repos=SCIMIRTEAM%2Fds-panel&amp;type=date">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date&amp;theme=dark" />
    <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date" />
    <img alt="DS-Panel Star 趋势图" src="https://api.star-history.com/chart?repos=SCIMIRTEAM/ds-panel&amp;type=date" />
  </picture>
</a>

仓库公开后，此图才会显示数据。
