# 插件与主题

插件是经过签名的 ZIP 包，内含 WASM 模块或声明式主题。WASM 插件运行在 [wazero](https://wazero.io/) 中，可以处理钩子和事件、保存私有数据并添加界面插槽。

当前服务端使用编译进程序的上游适配器和支付提供方，见[上游与支付](INTEGRATIONS.md)。

## 清单

ZIP 根目录必须包含 `manifest.json`：

```json
{
  "manifestVersion": 1,
  "id": "org.example.audit",
  "name": "Order audit",
  "version": "1.0.0",
  "api": "^1.0.0",
  "core": ">=1.0.0 <2.0.0",
  "kind": "extension",
  "entry": "module.wasm",
  "publisher": "Example Publisher",
  "license": "Apache-2.0",
  "settings": {"path": "settings.schema.json", "version": 1},
  "capabilities": ["settings.read", "kv.own", "events.subscribe"],
  "hooks": [
    {"name": "order.beforeCreate", "handler": "beforeOrder", "priority": 10}
  ],
  "events": [
    {"type": "order.paid", "handler": "onOrderPaid"}
  ],
  "slots": [],
  "dependencies": {}
}
```

| 字段 | 说明 |
| --- | --- |
| `id` | 小写的反向域名标识 |
| `version`、`api`、`core` | 插件的语义版本，以及兼容的 API 和核心版本范围 |
| `kind` | `extension`、`theme`、`upstream` 或 `payment` |
| `entry` | `.wasm` 文件；主题使用 `theme.json` |
| `publisher`、`license` | 与可信密钥对应的发布者，以及 SPDX 许可证 |
| `settings` | 可选的设置结构文件路径及其版本（大于等于 1 的整数） |
| `capabilities` | 请求的权限 |
| `hooks`、`events` | 钩子和事件到处理函数的映射 |
| `slots` | 界面元素，最多 12 个 |
| `dependencies` | 插件 ID 到版本范围的映射 |

未知字段和重复的 JSON 键会被拒绝。包的限制为：压缩后 10 MiB、解压后 20 MiB、最多 128 个文件。绝对路径、路径穿越和符号链接都会被拒绝。

订阅事件需要 `events.subscribe` 权限；界面插槽需要 `ui.slot`。允许的全部权限、钩子和事件见 [internal/extensions/manifest.go](../internal/extensions/manifest.go)。

## 商品目录授权

类型为 `upstream` 的插件可声明 `upstream.catalog`。管理员需为当前版本授予站点权限并启用插件，再在「上游账号」中选择它。未授权的插件无法拉取目录。

宿主调用 `listCatalog`，调用信封中的载荷为 [CatalogRequest](../sdk/v1/types.go)，只含账号标识。返回 `CatalogResult`，周期使用 `month`、`quarter`、`year`。目录须遵守[完整快照约定](INTEGRATIONS.md#批量导入商品)。调用限时 5 秒，可按授权读取非敏感设置，沿用沙箱的响应上限。示例见 [wasmgen.go](../extensions/samples/wasmgen.go)。目录权限不提供实例交付能力。

## 签名与安装

在 `/admin/plugins` 注册发布者公钥。只有管理员可以添加可信密钥。正式站点会拒绝未签名的包和标记为测试用的密钥。

对以下 UTF-8 内容创建 Ed25519 签名，各行用换行符连接，末尾不加换行：

```text
ds-panel-plugin-v1
<id>
<version>
<publisher>
<keyId>
<lowercase hex SHA-256 of the ZIP>
<ZIP size in bytes>
```

通过 `/admin/plugins` 导入包，或发送 `POST /api/v1/admin/plugins/import`，请求包含 `packageBase64` 和 `envelope`。`envelope` 包含 `id`、`version`、`packageDigest`、`size`、`keyId`、`publisher`、`signature` 和 `revoked`。公钥和签名使用标准 Base64。见 [internal/extensions/package.go](../internal/extensions/package.go) 中的 `extensions.SignPackage`。

### 生成示例包

```sh
go run ./extensions/samples/cmd/mkbundle > /tmp/ds-panel-samples.json
```

输出包含仅供演示站点测试的已签名插件和主题。测试主题时，注册 `themeKey`，密钥 ID 填 `tide`，发布者填同一次输出中的 `publisher`，并标记为测试密钥。然后使用该输出中的 `themeV1`、`themeV2` 或 `catalog`。

## WASM ABI

每次调用都会创建新的模块实例。模块需要导出以下符号：

```text
memory
alloc(size: i32) -> i32
invoke(op_ptr: i32, op_len: i32, req_ptr: i32, req_len: i32) -> i64
```

宿主将操作名和 JSON 格式的 `CallEnvelope`（见 [sdk/v1/types.go](../sdk/v1/types.go)）写入 `alloc` 返回的内存。模块返回 UTF-8 JSON，并以 i64 打包：高 32 位是指针，低 32 位是长度。

模块只能导入以下宿主函数：

```text
env.host_call(op_ptr: i32, op_len: i32, req_ptr: i32, req_len: i32, resp_ptr: i32, resp_cap: i32) -> i32
```

参数均为 32 位整数。返回非负数表示写入的响应字节数。

| 宿主操作 | 权限 | 请求 |
| --- | --- | --- |
| `settings.read` | `settings.read` | 以 JSON 返回非机密设置 |
| `kv.get` | `kv.own` | `{"key":"name"}` |
| `kv.put` | `kv.own` | `{"key":"name","value":"text"}` |
| `kv.delete` | `kv.own` | `{"key":"name"}` |

沙箱不提供 WASI、文件系统访问或直接的网络访问。WASM 的 `http.request` 宿主操作目前会被拒绝。

宿主返回的负数：

| 代码 | 含义 |
| --- | --- |
| -1 | 拒绝访问 |
| -2 | 超过宿主调用次数限制 |
| -3 | 请求无效 |
| -4 | 超过存储配额 |
| -5 | 响应缓冲区太小 |
| -6 | 同步钩子中禁止此操作 |

每次调用的默认限制：内存 32 MiB、响应 256 KiB、宿主调用 32 次、超时 20 秒（部分操作更短）。每个插件最多同时执行 2 次调用，最多保存 128 个键，总计 1 MiB。连续失败 5 次后，熔断器会阻止调用 60 秒，验证和健康检查除外。

实际权限是以下三者的交集：清单请求的权限、管理员为该版本授予的权限、当前操作允许的权限。

## 生命周期

导入包时只会在校验后保存，不会执行代码。启用时依次运行 `validateSettings`、`healthCheck` 和 `onEnable`。停用时会等待正在运行的调用结束，然后调用 `onDisable`。隔离插件会立即阻止其执行。

升级会保存设置和私有存储，传入 `fromVersion`、`toVersion` 和 `values` 运行 `migrateSettings`，新增权限需要审批。升级失败会恢复到之前的版本。

生命周期处理函数返回 `{"ok":true}`；`migrateSettings` 还可以返回更新后的 `values`。超时设置见 [internal/extensions/host.go](../internal/extensions/host.go)。

如果仍有活动服务、未完成的上游操作或其他插件依赖某个插件，则不能正常停用或卸载它。卸载默认保留配置历史，只有明确选择清理时才会删除私有数据。

## 设置

设置文件使用 JSON Schema 2020-12 的子集。根节点必须是对象，并设置 `"additionalProperties": false`。支持 `required`、`enum`、`const`、长度和数值限制、默认值、`if`/`then`/`else`、`dependentRequired` 和本地 `$ref`，不允许远程引用。

- `x-ui` 控制管理表单中字段的显示方式。
- `x-secret: true` 使用 AES-256-GCM 加密该值。机密值不会返回给浏览器，也不会通过 `settings.read` 返回。

```json
{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "prefix": {"type": "string", "default": "order"},
    "token": {"type": "string", "x-secret": true}
  }
}
```

支持的结构见 [internal/extensions/schema.go](../internal/extensions/schema.go)。

## 钩子与事件

同步钩子按 `priority` 升序执行，优先级相同时按插件 ID 执行。每个插件限时 100 毫秒，整条调用链限时 300 毫秒。钩子不能写入存储或访问网络。

| 钩子 | 响应 | 失败时 |
| --- | --- | --- |
| `order.beforeCreate`、`payment.beforeStart`、`service.beforeTerminate` | `{"allow":true}` | 阻止操作 |
| `catalog.decorate`、`service.decorate` | `{"tags":[{"label":"New"}]}` | 忽略装饰并继续 |

异步事件使用 SDK 中定义的 `EventEnvelope`。事件按插件和聚合对象保持顺序。投递失败后会在 10 秒、1 分钟、5 分钟、30 分钟和 2 小时后重试，之后转为隔离状态。管理员可在 `/admin/plugins` 使用原 `eventId` 重新投递。处理函数应按 `eventId` 去重。

## 界面插槽

在清单中声明插槽。例如：

```json
{"slot":"portal.service.summary","view":"link","label":"View tickets","href":"/tickets"}
```

可用位置：`portal.dashboard.cards`、`portal.service.summary`、`admin.order.sidebar` 和 `admin.plugin.settings`。

每个插槽都必须有纯文本 `label`。

| 视图 | 附加字段 |
| --- | --- |
| `badge` | 无 |
| `card`、`metric` | `value`：纯文本 |
| `link` | `href`：`/home`、`/shop`、`/orders`、`/services`、`/tickets`、`/wallet`、`/account` 之一 |
| `action` | `action`：`scroll-top` 或 `refresh` |

插槽不会收到账号或业务数据。

## 主题

前端主题按首页、用户中心、管理后台三个区域独立管理并支持声明式页面覆盖，完整规范见[前端主题开发指南](THEMES.md)。

复制 [extensions/samples/theme.json](../extensions/samples/theme.json)，打包时 ZIP 根目录只放 `manifest.json` 和 `theme.json`。将 `kind` 设为 `theme`，`entry` 设为 `theme.json`。主题不能声明钩子、事件或设置，只能请求 `ui.slot`。

- `light` 和 `dark` 必须定义 [web/theme/contract.json](../web/theme/contract.json) 中的全部颜色令牌，名称不带 CSS 的 `--` 前缀。颜色可使用十六进制、RGB(A) 或 HSL(A)。
- 该约定固定了主品牌色、背景色和危险色，并定义了最低对比度。
- 可选的 `layout` 使用整数像素：`radius-card` 18–30、`radius-control` 12–22、`space-md` 8–16、`space-lg` 12–20。
- 可选的 `mark` 包含 `path`、`fill` 和 `stroke`。路径使用 24 × 24 坐标系，以及以空格分隔的绝对指令 `M`、`L`、`H`、`V`、`Q`、`C` 和 `Z`。

不允许自定义 CSS、远程资源或 SVG 文件。

在 `/admin/plugins` 预览主题后，可为用户端、管理后台或两者启用。主题停用或加载失败时会恢复内置外观。用户可以独立于站点主题选择 `system`、`light` 或 `dark` 模式。

## 插件市场

插件市场默认关闭。管理员可以启用本地签名目录或远程目录。远程目录从授权端点手动获取：

- `/catalog.json`
- `/packages/<lowercase SHA-256>.zip`

目录是包含 `keyId`、`entries` 和 `signature` 的 JSON 对象，最大 1 MiB，最多 256 条记录。

每条记录包含包签名信封的字段，以及 `publishedAt`（RFC 3339）、`name`、`kind`、`license`、`api`、`core`、`capabilities`、`changelog`、`dataDestination` 和 `disableImpact`。未撤销时也要明确填写 `revoked: false`，没有权限时填写 `[]`。

- 发布者使用 `extensions.SigningPayload` 为每个包签名。
- 目录密钥对 `extensions.CatalogSigningPayload` 签名，内容依次为 `ds-panel-market-v1`、换行、目录的 `keyId`、换行，以及按原顺序进行 JSON 编码的全部记录。

使用 [extensions/samples/market.go](../extensions/samples/market.go) 和 [internal/extensions/market.go](../internal/extensions/market.go) 中的类型，可生成一致的待签名内容。需要同时注册目录密钥和发布者密钥。

从市场安装时会再次校验并暂存包，管理员仍需授予权限并启用。已撤销的版本不能安装、启用或用于升级。
