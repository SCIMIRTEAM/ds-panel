# DS-Panel 前端

Vue 3、TypeScript 和 Vite 构建安装向导、用户端与管理后台。Go 通过 [embed.go](embed.go) 内嵌 `dist/`。更新页面后需重新构建前端和后端。

## 本地组件演示

使用 Node.js 24 和 npm，在 `web/` 中运行以下命令。

```sh
npm ci
npm run dev
```

在概览的「演示设置」切换缺失值或大于 99 的角标。「组件预览」包含控件、可重试的页面状态和当前主题色板。分段控件支持方向键，弹层支持 Tab、Shift+Tab 和 Esc。终止演示需要再次输入页面显示的实例名称。

只有外观偏好写入浏览器本地存储。请勿在演示中填写真实凭据。概览样例中的表单、重试和终止确认均不发送请求。

## 连接真实服务

安装向导位于 [src/install/](src/install/)。本机运行请参阅[原生和 Compose 启动说明](../deploy/README.md)。向导通过内嵌服务的 `/install` 访问，独立 Vite 服务不提供安装 API。

登录后可访问首页 `/home`、服务 `/services`、工单 `/tickets`、钱包 `/wallet`、商城 `/shop`、我的订单 `/orders` 和个人中心 `/account`。后台概览 `/admin/overview`、插件 `/admin/plugins`、客服队列 `/admin/tickets`、账本与对账 `/admin/ledger`、商品管理 `/admin/products` 与订单查询 `/admin/orders` 根据账号权限开放。前端使用 `src/portal/commerce.ts` 直接对最小单位十进制字符串分组与插入小数点，避免大额精度损失。

## 验收

```sh
npm run build
npx playwright install chromium
npm test
```

构建会先运行 `vue-tsc`。`npm test` 会重新构建前端。Playwright 在临时 Vite 服务上测试视觉基线，并使用 Go 1.27 编译实际服务，在临时数据目录和动态回环端口上验证向导。安装用例关闭追踪文件，结束后清理临时目录。请按[本地验证说明](../deploy/README.md#本地验证)设置测试数据库环境变量，以启用真实数据库的安装、账号、商城、钱包与服务重启恢复测试。测试使用 Chromium 内核浏览器。可用 `CHROMIUM_PATH` 指定可执行文件。已有可用浏览器时可省略安装步骤。

- `src/themes/` 包含基础与语义令牌、模式切换、颜色归一化和禁色检查。首屏模式由 `index.html` 同步加载的 `public/mode.js` 解析。弱文字用于有效信息时提升对比度，底栏文字与图标分别取色。
## 目录

- [src/portal/](src/portal/) 与 [src/admin/](src/admin/) 包含用户界面和管理功能。
- [src/themes/](src/themes/) 管理外观偏好，主题结构见[共享契约](theme/contract.json)。
- `src/ui/` 包含可复用组件、弹簧与可见性控制、金额格式化。字标、图标和点阵图形均在项目内绘制。
- `src/demo/` 和 `src/App.vue` 组织演示数据、交互场景和五项导航。
- `tests/` 检查令牌、对比度、源文件和渲染颜色、键盘、焦点、动效，以及 360、390、768、1440 像素宽度下双主题和 100% / 200% 根字号重排。
