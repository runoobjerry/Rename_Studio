# 浏览器扩展架构

[文档索引](../README.md) · [扩展 README](README.md) · [扩展开发](DEVELOPMENT.md) · [系统架构](../ARCHITECTURE.md) · [前端架构](../frontend/ARCHITECTURE.md)

章节：[架构边界](#架构边界) · [模块与依赖](#模块与依赖) · [网站适配与身份](#网站适配与身份) · [导航流程](#导航流程) · [消息与生命周期](#消息与生命周期) · [安全与业务约束](#安全与业务约束) · [修改与扩展](#修改与扩展)

Rename Studio Browser 是本体的外部导航入口：扩展在用户点击时从云盘网页提取有界的账号与目录目标，经浏览器消息交给工作台；工作台匹配已有连接后，通过既有目录 API 完成授权检查、实时读取与显示。安装使用见 [扩展 README](README.md)，开发环境与验证见[扩展开发](DEVELOPMENT.md)；具体载荷字段、解析规则与超时参数以双方代码和测试为准。

## 架构边界

```mermaid
flowchart LR
  Website[云盘网页] --> Extract[MAIN 网站提取器]
  Button[ISOLATED 悬浮按钮] --> Worker[Service Worker / transport]
  Worker -->|按需注入| Extract
  Extract -->|账号与目录目标| Worker
  Worker -->|Chrome 消息| Content[本体内容脚本]
  Content <-->|同源 window.postMessage| Bridge[前端消息桥]
  Bridge --> Navigation[导航入口与本体适配器]
  Navigation --> Workspace[工作区目录协调]
  Workspace -->|现有目录 API| Backend[后端目录服务与 Provider]
```

扩展基于 Manifest V3、原生 JavaScript 与 Chrome i18n，运行环境分工如下：

- **MAIN 页面环境**：按需执行网站提取器并仅返回目标数据，不决定本体连接或执行本体业务。
- **ISOLATED 内容脚本**：云盘侧负责悬浮按钮与结果提示，本体侧负责 Chrome 消息与页面消息转发；不读取网页全局变量。
- **Service Worker**：核对来源、发现本体标签页、调用注册提取器、投递目标并关联回执；不解释连接权限或重命名状态。
- **前端导航与工作区**：导航适配器执行身份匹配与范围校验，工作区统一负责实时查询、取消、缓存与位置记忆。
- **后端 Provider**：使用本体已有授权读取云盘，维持目录类型、归属与权限约束；网页提取结果不作为权限证明。

## 模块与依赖

| 代码入口 | 职责与边界 |
| --- | --- |
| [manifest.json](../../extensions/browser/manifest.json) | 声明网站范围、最小权限与脚本入口；运行时仍须精确核对 origin |
| [website-content.js](../../extensions/browser/src/website-content.js)、[floating-button.js](../../extensions/browser/src/floating-button.js) | 挂载按钮、发起请求并展示回执；不承载网站身份解析 |
| [扩展 adapters](../../extensions/browser/src/adapters/index.js) | 显式注册网站 origin、请求类型、提取函数与载荷校验；网站差异留在各自适配器 |
| [service-worker.js](../../extensions/browser/src/service-worker.js)、[transport.js](../../extensions/browser/src/transport.js) | 来源检查、标签页发现、MAIN 注入、投递、超时与标签页激活；通过注册表分发 |
| [workspace-content.js](../../extensions/browser/src/workspace-content.js) | 桥接 Chrome 消息与页面消息，关联文档实例并校验回复；不匹配账号 |
| [扩展 protocol.js](../../extensions/browser/src/protocol.js) | 定义消息命名空间、请求分发与回复边界；具体字段校验委托网站适配器 |
| [前端 protocol.ts](../../frontend/src/integrations/browser/protocol.ts)、[browserBridge.ts](../../frontend/src/integrations/browser/browserBridge.ts) | 校验页面消息与请求，处理就绪探测与单次通信；不直接访问目录 API |
| [navigation.ts](../../frontend/src/integrations/browser/navigation.ts)、[前端 adapters](../../frontend/src/integrations/browser/adapters/index.ts) | 进程内导航入口、Provider 能力筛选、唯一账号匹配与目标范围校验 |
| [useBrowserNavigation](../../frontend/src/integrations/browser/useBrowserNavigation.ts) | 接入工作台，检查任务占用与未知写入保护并生成业务回执 |
| [useWorkspaceStorage](../../frontend/src/workspace/hooks/useWorkspaceStorage.ts) | 实时打开目标、核对连接 revision 与账号、接入目录缓存及处理取消；不含网站提取逻辑 |

### 禁止依赖

- 扩展与本体不互相导入源码，仅通过消息协议协作；两侧校验实现独立，变更协议时同步维护。
- 共用入口（`service-worker.js`、`transport.js`、`browserBridge.ts`、`useWorkspaceStorage`）不硬编码特定网站的身份解析或 URL 规则，只依赖注册表与适配器契约。
- 扩展端不持有本体凭据、不调用重命名接口、不另建导航 HTTP 端点，也不持久化账号、目录或原始响应。
- 网页提取结果不作为权限证明；连接授权、目录范围与写入保护始终由本体与后端 Provider 裁决。

## 网站适配与身份

| 网站 | 扩展提取边界 | 本体匹配与核验边界 | 适配器入口 |
| --- | --- | --- | --- |
| OneDrive 个人版 | 仅在「我的文件」范围内按需提取 CID 与真实目录 ID，拒绝未验证范围 | 按 `onedrive_personal` 能力筛选连接，以 CID 唯一匹配 `account_id` 并核对目录与 drive 归属 | [扩展](../../extensions/browser/src/adapters/onedrive.js) / [本体](../../frontend/src/integrations/browser/adapters/onedrive.ts) |
| Google Drive | 从 My Drive 页面 URL 与可见账号入口提取位置与邮箱，拒绝受限链接 | 按 `google_drive_my_drive` 能力筛选连接，以邮箱唯一匹配后再按稳定 `account_id` 与 revision 保护会话，归属由后端核验 | [扩展](../../extensions/browser/src/adapters/google-drive.js) / [本体](../../frontend/src/integrations/browser/adapters/googleDrive.ts) |

- **身份不变量**：OneDrive 禁止用邮箱、姓名或目录名替代 CID 匹配，也不得从 CID 构造 `storage_id` 或 `drive_id`。Google Drive 目录类型、权限与 My Drive 归属最终由 [Google Drive Provider](../../backend/internal/provider/googledrive/driver.go) 核验。
- **提取实现边界**：具体页面结构解析与格式校验以 [OneDrive 提取器](../../extensions/browser/src/adapters/onedrive-page.js)、[Google Drive 提取器](../../extensions/browser/src/adapters/google-drive-page.js) 及测试为准；依赖第三方网页结构，网站升级时按需适配。

## 导航流程

1. **来源校验与目标页发现**：点击按钮后生成 `request_id`；Service Worker 校验扩展身份、顶层 frame、已注册 origin 与文档身份并拒绝同页重复请求，随后先发现唯一就绪的本体标签页（无就绪页或多就绪页时不提取、不新建标签页）。
2. **按需提取与业务接收**：在来源文档的 MAIN 环境执行已注册提取器并校验结果归属，随后经本体内容脚本投递至前端。导航入口检查任务占用、待核对写入与唯一连接匹配，工作区锁定本次操作后回复 `accepted`，Service Worker 据此激活本体标签页。
3. **实时读取与范围校验**：外部目标优先于历史恢复位置；离开旧目录时释放预览并清理选择，保留规则与未知写入保护。工作区通过[目录 API](../api/directories/list.md)发送 `refresh: true, reuse_ancestors: true` 实时读取目录，核对 `storage_id`、revision、规范位置与适配器范围，通过后接入目录缓存、保存最后成功位置并回复 `opened`。
4. **取消与失败保护**：手动切换、连接版本或账号变化、重置及卸载会取消旧操作，迟到响应不得污染新上下文。目录读取失败时保留真实错误与已有成功位置记忆，不静默回根目录；外部导航不改写连接的默认目录。缓存与位置记忆职责见[前端架构](../frontend/ARCHITECTURE.md#依赖与状态归属)。

## 消息与生命周期

消息命名空间为 `rename-studio.browser.v1`，协议版本独立于本体和扩展的软件版本。精确请求类型、载荷结构与校验规则以[前端类型](../../frontend/src/integrations/browser/types.ts)、两侧 `protocol` 与适配器代码为准；双方边界均拒绝额外字段、非法值及不兼容的版本或类型。

Chrome 消息用于网站、Service Worker 与本体内容脚本之间，内容脚本与应用之间使用同源 `window.postMessage`；回复通过 `request_id` 关联原请求，通过 `instance_id` 关联内容脚本文档实例（非认证凭据）。

| 结果 | 含义 |
| --- | --- |
| `accepted` | 本体已接收业务请求并保留操作，可激活其标签页；随后实时读取并校验目标目录 |
| `opened` | 目标目录经实时读取、范围校验并完成显示，携带本体 `storage_id`；仅此状态表示跳转成功 |
| `rejected` | 明确拒绝或业务失败，携带结构化 `code`；不依据提示文案推断状态 |
| `result_timeout` | 投递后失联或超时，结果待核对；需以本体当前目录为准 |

- **无持久队列与自动重放**：通信采用单次最终响应与独立接收事件，仅在内存中跟踪当前请求并在完成、超时或来源关闭后清理；桥接超时只清理通信状态，业务取消由工作区管理。具体时限以 `transport.js`、`workspace-content.js` 和 `browserBridge.ts` 为准。
- **错误语义保留**：提取错误、传输错误与本体导航错误各自保留语义；不排队重复请求，目录 API 错误码直接保留，不统一改写或降级猜测。

## 安全与业务约束

- **精确 origin 校验**：发布版仅连接 `http://localhost:8000`，开发版仅连接 `http://localhost:5173`；因 Chrome match pattern 不限制端口，Service Worker、内容脚本与前端消息桥必须精确核对 origin，不扫描端口。
- **最小权限边界**：仅申请 `scripting` 与 manifest 显式列出的 host 范围，不申请 `all_urls`、`cookies`、`debugger`、`webRequest`、`activeTab` 或 `tabs`。
- **同源消息隔离**：前端消息桥校验 source、origin、方向、命名空间、版本与请求关联，只接受有界导航意图；账号、授权、范围与业务保护统一由本体校验。
- **无敏感数据透出**：仅点击时提取目标，网页凭据仅用于 OneDrive 同源只读查询；消息不携带 Token、Cookie、原始页面上下文、任意 API URL、文件列表、规则或脚本。
- **不越权触发业务**：外部导航不新增连接、不自动授权、不选择文件、不发起预览或写入，不绕过任务占用、连接 revision、账号身份或未知写入保护。

## 修改与扩展

- **新增网站**：同步新增扩展网站适配器、manifest 来源权限、本体请求类型与导航适配器，并在后端 Provider 中声明对应导航能力；共用 Service Worker、消息桥与工作区继续仅依赖注册表与目标契约。
- **回归边界**：修改提取器时核对来源、账号、范围与页面变化；修改消息协议时同步两侧校验、类型与测试；修改本体接入时保持实时读取、显示完成、取消、重试与未知写入保护。验证入口见[扩展开发](DEVELOPMENT.md#验证)，HTTP 契约见 [API 文档](../api/README.md)。
