# 站点基础信息设置

管理员（具备 `site.manage` 权限）可在后台「站点设置」（`/admin/settings`）配置站点品牌与展示信息。所有修改、上传与恢复默认操作均在同一数据库事务内写入不可变审计日志。

## 可配置项

- **基础品牌**：站点名称（默认 `DS-Panel`，安装向导留空同样保存为 `DS-Panel`）、副标题、站点简介。
- **品牌图片**：浅色 Logo（`logo-light`）、深色 Logo（`logo-dark`）、网站图标（`favicon`）。深色 Logo 未设置时回退到浅色 Logo，均未设置时使用内置默认图标。
- **页脚与联系**：页脚文字、备案号、客服邮箱、QQ群、电报账号、联系电话。
- **搜索元信息**：SEO 标题、描述、关键词。服务端输出 HTML 时会注入转义后的语言属性、标题、SEO 元信息与自定义 favicon。
- **本地化与币种符号**：默认语言（`zh-CN` 或 `zh-TW`）、展示时区（IANA 时区）、币种符号。结算币种代码（`currency`）来自安装配置，后台不可更改以免影响账本；币种符号留空时按结算币种回退默认符号。

## 图片存储与安全

- 仅允许实际内容为 PNG、JPEG、WebP 或 SVG 的文件，单个最大 2 MiB，不信任文件名扩展名或请求头 `Content-Type`。
- SVG 经严格白名单解析并重新序列化，拒绝脚本、事件属性、`foreignObject`、外部引用、危险 CSS、`DOCTYPE`/实体与 SMIL 动画。
- 图片以服务端生成的随机键原子写入 `<数据目录>/site-assets/`（权限 `0700`/`0600`），防止路径穿越与符号链接，替换或恢复默认仅在数据库提交成功后清理旧文件。
- 访问路径为 `GET /site-assets/{kind}?v=...`，响应携带准确的 `Content-Type`、`X-Content-Type-Options: nosniff` 和 `Content-Security-Policy: default-src 'none'; sandbox`。
- `<数据目录>/site-assets/` 与 `site_profile` 表均纳入 `ds-panel backup` / `restore` 范围。

## 邮件模板

内置轻量邮件渲染模块（`internal/mail`），提供欢迎（`welcome`）、找回密码（`password_reset`）和订单通知（`order_notice`）三类纯文本与转义 HTML 模板，自动应用动态站点名称、时区、币种符号、页脚与联系方式。考虑到邮件客户端对 SVG 支持较差，HTML 邮件仅在浅色 Logo 为位图时嵌入图片，图片不可见时依赖站点名称展示。

管理员可通过 `GET /api/v1/admin/site-settings/mail-preview?template=welcome` 预览渲染效果。

## 数据库迁移

已有站点升级时应用迁移 `015`（`db/migrations/015_site_settings.sql`），新建 `site_profile` 单例表并授予运行角色 `SELECT, UPDATE` 权限，同时保持 `site_settings` 对运行角色仅可读；已有站点的名称、时区和结算币种自动保留。
