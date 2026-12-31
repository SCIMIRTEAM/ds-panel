# 前端主题开发指南

DS-Panel 前端主题以签名 ZIP 插件包分发，按三个区域独立管理：

| 区域标识 | 中文名称 | 适用页面 |
| --- | --- | --- |
| `home` | 首页 | 未登录时的 `/login`、`/register`、`/recover` 等访客页 |
| `portal` | 用户中心 | 登录后 `/home`、`/shop`、`/orders`、`/services`、`/tickets`、`/wallet`、`/account` 等页面 |
| `admin` | 管理后台 | 后台运营总览及各项系统管理页面 |

未绑定自定义主题的区域自动使用内置默认主题（浅色主蓝 `#336AB5`、背景 `#F4F6F8`、白卡片；深色背景 `#0E1116`、卡片 `#161B23`/`#1F2632`、主蓝 `#4C8CE0`；药丸按钮）。

## 主题包目录结构

ZIP 根目录只允许包含两个文件：

```text
my-theme.zip
├── manifest.json
└── theme.json
```

`manifest.json` 中将 `kind` 设为 `theme`、`entry` 设为 `theme.json`，不能声明 `hooks`、`events` 或 `settings`，能力仅允许声明 `ui.slot`：

```json
{
  "manifestVersion": 1,
  "id": "org.example.aurora-home",
  "name": "极光首页",
  "version": "1.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "theme",
  "entry": "theme.json",
  "areas": ["home"],
  "publisher": "Example Publisher",
  "license": "Apache-2.0",
  "capabilities": ["ui.slot"],
  "hooks": [],
  "events": [],
  "slots": [
    { "slot": "home.access.footer", "view": "card", "label": "服务承诺", "value": "全天候在线工单支持" }
  ],
  "dependencies": {}
}
```

## 适用区域声明（`areas`）

- 可在 `manifest.json` 或 `theme.json` 中声明可选字段 `areas`，取值为 `["home", "portal", "admin"]` 的非空无重复子集。
- 若两者同时声明，集合必须一致。
- 省略 `areas` 时视为三区通用（兼容旧主题包）。
- 将不支持某区域的主题应用到该区域会被拒绝（返回 `422 theme_area_unsupported`）。

## 样式变量与图形标识

完整约束见 [web/theme/contract.json](../web/theme/contract.json)。

- `light`、`dark`（必填）：包含全部颜色令牌（不含 `--` 前缀），支持十六进制、RGB(A) 或 HSL(A)。固定令牌、不透明令牌与最低对比度由服务端与浏览器双重校验，禁止使用 `#FF514B` 的任意等价表示。
- `layout`（可选）：整数像素值：
  - `radius-card`：18–30
  - `radius-control`：12–22
  - `space-md`：8–16
  - `space-lg`：12–20
- `mark`（可选）：`path`、`fill`、`stroke`，24 × 24 坐标系，仅支持绝对指令 `M/L/H/V/Q/C/Z`。

## 声明式页面覆盖（`pages`）

`theme.json` 可选包含 `pages` 对象，按区域声明有限的版式、文案、区块顺序与显隐开关。`pages` 中的区域键须在主题适用区域内。所有文本字段仅接受纯文本，拒绝 HTML 标签、CSS 表达式、脚本协议和未知字段。

### 首页（`pages.home`）

| 字段 | 类型 / 允许值 | 说明 |
| --- | --- | --- |
| `variant` | `split`、`split-reverse`、`centered`、`stacked` | 版式变体（左右分栏、右图左表、居中卡片、顶部横幅堆叠） |
| `headline` | 纯文本（≤ 48 字） | 品牌展示主标题 |
| `subtitle` | 纯文本（≤ 96 字） | 副标题说明 |
| `formTitle` | 纯文本（≤ 32 字） | 登录表单标题 |
| `notice` | 纯文本（≤ 120 字） | 顶部提示条 |
| `showGlobe` / `showStatus` / `showAnnouncements` | 布尔值 | 显示或隐藏点阵地球、状态条、公开公告 |
| `sections` | `access`、`notice`、`highlights`、`announcements` 的有序子集 | 区块排列顺序，必须包含 `access` |
| `highlights` | 最多 3 项 `{ title(≤32), description(≤80), icon? }` | 亮点说明卡片 |

### 用户中心（`pages.portal`）

| 字段 | 类型 / 允许值 | 说明 |
| --- | --- | --- |
| `dashboardVariant` | `bento`、`banner`、`compact` | 概览网格变体（默认网格、通栏横幅、紧凑三列） |
| `navStyle` | `sidebar`、`sidebar-right`、`compact-sidebar` | 桌面侧栏样式（左侧、右侧、紧凑侧栏） |
| `welcomeTitle` / `welcomeSubtitle` / `notice` | 纯文本（≤ 48 / 96 / 120 字） | 欢迎标题、副标题与提示条 |
| `showGlobe` / `showStatus` / `showAnnouncements` / `showSecurity` | 布尔值 | 控制概览各区块显隐 |
| `sections` | `hero`、`status`、`slots`、`announcements`、`security` 的有序子集 | 概览区块顺序 |
| `quickLinks` | 最多 4 项 `{ label(≤24), href, icon? }` | 快捷入口；`href` 仅限用户中心站内白名单路径 |

### 管理后台（`pages.admin`）

| 字段 | 类型 / 允许值 | 说明 |
| --- | --- | --- |
| `shellVariant` | `default`、`tinted`、`compact` | 后台工作区外壳变体（标准、色带区分、紧凑） |
| `overviewVariant` | `grid`、`two-col`、`list` | 运营总览指标排列（三列、双列、单列清单） |
| `headerBadge` | 纯文本（≤ 20 字） | 顶部工作区标识徽章 |
| `bannerTitle` / `bannerSubtitle` / `notice` | 纯文本（≤ 48 / 96 / 120 字） | 运营横幅标题、副标题与巡检提示条 |
| `showHero` / `showBadges` | 布尔值 | 控制运营横幅与状态徽章显隐 |
| `sections` | `orders`、`ledger`、`jobs`、`operations`、`tickets`、`announcements` 的有序子集 | 运营指标卡顺序 |

允许的 `icon` 白名单与站内 `href` 白名单见 [web/theme/contract.json](../web/theme/contract.json)。

### 界面插槽（`manifest.json` 的 `slots`）

除 `portal.dashboard.cards`、`portal.service.summary`、`admin.order.sidebar`、`admin.plugin.settings` 外，首页支持 `home.access.footer`（仅允许 `badge`、`card`、`metric`、`action`，不允许跳转用户中心私密链接）。插槽需要声明并授予 `ui.slot` 权限。

## 安全模型

- 不允许自定义 CSS、脚本、远程资源、SVG 文件或任意 HTML。
- 仅接受 `manifest.json` 与 `theme.json`（不超过 32 KiB），严格拒绝重复 JSON 键、未知字段与 `null` 值。
- 主题停用、隔离、密钥撤销或校验失败时，对应区域自动恢复内置默认外观。

## 打包与签名

打包和 Ed25519 签名流程与插件完全一致，见 [PLUGINS.md](PLUGINS.md#签名与安装)。

使用示例工具可生成包含三区域示例主题（`homeTheme`、`portalTheme`、`adminTheme`）及通用示例主题的测试包：

```sh
go run ./extensions/samples/cmd/mkbundle > /tmp/ds-panel-samples.json
```

示例包实现参考 [extensions/samples/themes.go](../extensions/samples/themes.go) 与 [extensions/samples/theme.json](../extensions/samples/theme.json)。

## 后台安装与切换

1. 进入管理后台「插件宿主」，先在「信任根与端点」登记发布者 Ed25519 公钥。
2. 点击「离线导入」上传签名主题 ZIP 与签名信封，或通过「市场」审核安装。
3. 切换到「主题管理」标签页，分别在「首页主题」「用户中心主题」「管理后台主题」下拉框选择主题并点击「应用」，或点击「预览」「恢复默认」。
4. 若主题声明了 `ui.slot` 插槽，可在「已安装」中打开对应主题的「能力授权」批准权限。
