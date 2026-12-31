# 站点基础信息设置

管理员（具备 `site.manage` 权限）可在后台「站点设置」（`/admin/settings`）配置品牌与展示信息。保存、上传与恢复默认均在同一数据库事务内记录不可变审计日志。

## 可配置项

- **基本信息**：站点名称（默认 `DS-Panel`，安装向导留空同样保存为 `DS-Panel`）、副标题、站点简介、页脚文字、备案号。
- **品牌图片**：浅色标志（`logo-light`）、深色标志（`logo-dark`）、网站图标（`favicon`）。深色标志未设置时沿用浅色标志，均未设置时使用默认图形。
- **联系方式**：客服邮箱、QQ群、Telegram、联系电话，填写后展示于首页与登录页页脚。
- **搜索信息**：搜索标题、搜索描述、搜索关键词。服务端返回 HTML 时自动注入转义后的语言、标题、SEO 元信息与网站图标。
- **语言、时区与币种**：默认语言（`zh-CN`/`zh-TW`）、展示时区与币种符号。结算币种由安装时确定，不可修改；站点结算币种金额使用配置的币种符号展示，其他币种保留原币种代码。

## 图片存储与安全

- 按文件实际内容校验，仅接受 PNG、JPG、WebP、SVG，单张最大 2 MiB；SVG 经白名单解析与重写，拒绝脚本、事件属性、外链、危险样式与动画。
- 图片以随机键原子写入 `<数据目录>/site-assets/`（`0700`/`0600`），通过 `GET /site-assets/{kind}?v=...` 输出并附带 `X-Content-Type-Options: nosniff` 与沙箱 CSP。
- `<数据目录>/site-assets/` 与 `site_profile` 均纳入 `ds-panel backup` / `restore`。

## 邮件模板

内置欢迎（`welcome`）、找回密码（`password_reset`）和订单通知（`order_notice`）三类纯文本与转义 HTML 模板（`internal/mail`），自动套用站点名称、时区、币种符号、页脚与联系方式。HTML 邮件仅在浅色标志为位图时嵌入图片。管理员可通过 `GET /api/v1/admin/site-settings/mail-preview?template=welcome` 预览。

## 数据库迁移

已有站点升级应用迁移 `015`（`db/migrations/015_site_settings.sql`），创建 `site_profile` 单例表并仅授予运行角色该表的 `SELECT, UPDATE` 权限，自动保留原有站点名称、时区与结算币种。
