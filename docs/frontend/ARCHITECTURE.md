# 前端架构

[文档索引](../README.md) · [系统架构](../ARCHITECTURE.md) · [前端 Agent 指令](../../frontend/AGENTS.md) · [UI 设计](UI_DESIGN.md) · [测试与验收](TEST.md) · [API](../api/README.md)

章节：[代码地图](#代码地图) · [依赖与状态归属](#依赖与状态归属) · [核心流程](#核心流程) · [扩展位置](#扩展位置)

## 代码地图

[应用入口与布局](#应用入口与布局) · [主题与共享组件](#主题与共享组件) · [连接与文件浏览](#连接与文件浏览) · [规则与重命名](#规则与重命名) · [设置与授权](#设置与授权) · [接口、国际化与浏览器集成](#接口国际化与浏览器集成)

界面修改遵循 [UI 设计规范](UI_DESIGN.md)。测试入口与验收方法见[前端测试与验收](TEST.md)。

### 应用入口与布局

| 入口 | 职责 |
| --- | --- |
| [main.tsx](../../frontend/src/main.tsx)、[App.tsx](../../frontend/src/App.tsx) | 应用入口与 QueryClient 初始化 |
| [WorkspaceApp](../../frontend/src/WorkspaceApp.tsx) | 语言、主题、通知与 [WorkspaceStoreProvider](../../frontend/src/stores/workspace/WorkspaceStoreProvider.tsx) 装配，工作区与设置页切换、面板布局与侧栏 Drawer |
| [styles.css](../../frontend/src/styles.css) | 面板与列布局、滚动和响应式断点 |

### 主题与共享组件

| 入口 | 职责 |
| --- | --- |
| [theme.ts](../../frontend/src/theme.ts) | 全局配色、字体、菜单尺寸与控件默认样式 |
| [共享组件目录](../../frontend/src/components)、[useVirtualTable](../../frontend/src/hooks/useVirtualTable.ts) | 跨功能共享控件、全局通知与表格虚拟化 |

### 连接与文件浏览

| 入口 | 职责 |
| --- | --- |
| [createWorkspaceStore](../../frontend/src/stores/workspace/createWorkspaceStore.ts)、[useWorkspaceQueries](../../frontend/src/stores/workspace/useWorkspaceQueries.ts)、[workspaceSession](../../frontend/src/workspace/workspaceSession.ts) | 客户端状态机工厂（navigation/task/preview/singleRename 4 Slice + 跨模块 `commands`）、Query ↔ Store 单向桥接与标签会话记忆 |
| [StorageSidebar](../../frontend/src/workspace/components/StorageSidebar.tsx)、[StorageLocationPanel](../../frontend/src/workspace/components/StorageLocationPanel.tsx)、[工作区容器组件](../../frontend/src/workspace/components) | 连接侧栏、目录工具栏与按 Slice 精细订阅的面板容器 |
| [FileBrowser](../../frontend/src/features/files/FileBrowser.tsx)、[LocationBreadcrumbs](../../frontend/src/features/files/LocationBreadcrumbs.tsx)、[fileSort](../../frontend/src/features/files/fileSort.ts) | 文件表格、目录导航及完整文件集合的排序、筛选和选择 |

### 规则与重命名

| 入口 | 职责 |
| --- | --- |
| [RuleEditor](../../frontend/src/features/rules/RuleEditor.tsx)、[RuleFields](../../frontend/src/features/rules/RuleFields.tsx)、[RuleParameterCard](../../frontend/src/features/rules/RuleParameterCard.tsx) | 规则链排序、规则字段编辑和简洁模式参数草稿 |
| [createWorkspaceStore](../../frontend/src/stores/workspace/createWorkspaceStore.ts)、[selectors](../../frontend/src/stores/workspace/selectors.ts) | 有序有效选择、批量预览生命周期（`previewEpoch` 与快照释放）、批量与单项执行命令及未知结果门控 |
| [renameRecord](../../frontend/src/features/rename/renameRecord.ts)、[taskSlice](../../frontend/src/stores/workspace/taskSlice.ts) | 提交与最近逐项记录、确认元数据、选择、规则和独立待核对信息 |
| [PreviewPanel](../../frontend/src/features/rename/PreviewPanel.tsx)、[SingleRenameDialog](../../frontend/src/features/rename/SingleRenameDialog.tsx) | 预览与结果表格、单项改名输入 |
| [RenameActions](../../frontend/src/features/rename/RenameActions.tsx)、[RenameActionsWithProgress](../../frontend/src/features/rename/RenameActionsWithProgress.tsx) | 批量执行操作、确认与局部进度订阅 |

### 设置与授权

| 入口 | 职责 |
| --- | --- |
| [SettingsPage](../../frontend/src/features/settings/SettingsPage.tsx)、[StorageSettingsPanel](../../frontend/src/features/settings/StorageSettingsPanel.tsx) | 外观、语言、规则编辑偏好、多连接配置与授权交互 |
| [useAppSettings](../../frontend/src/features/settings/useAppSettings.ts)、[useThemePreference](../../frontend/src/features/settings/useThemePreference.ts)、[WorkspaceSettingsContainer](../../frontend/src/workspace/components/WorkspaceSettingsContainer.tsx) | 串行保存偏好、主题订阅及恢复出厂后的协调清理（由 Store `commands.factoryReset` 执行） |

### 接口、国际化与浏览器集成

| 入口 | 职责 |
| --- | --- |
| [`api/client.ts`](../../frontend/src/api/client.ts)、[跨端类型](../../frontend/src/types/index.ts) | HTTP 客户端、连接级请求、跨端类型与结构化错误 |
| [i18n](../../frontend/src/i18n)、[locales](../../frontend/src/locales) | 语言发现、加载与偏好，错误展示与本地化资源 |
| [浏览器集成](../../frontend/src/integrations/browser) | 消息桥、Provider 适配器与外部导航接入。边界和流程见[扩展架构](../browser-extensions/ARCHITECTURE.md) |

## 依赖与状态归属

```mermaid
flowchart TD
  App[WorkspaceApp] --> Provider[WorkspaceStoreProvider]
  Provider --> QueryBridge[useWorkspaceQueries]
  Provider --> Containers[工作区容器组件]
  Containers --> Views[受控展示组件]
  Containers --> Store[Zustand Store Factory / Slices & Commands]
  QueryBridge --> Query[TanStack Query / API]
  QueryBridge --> Store
  Store --> Query
```

`WorkspaceStoreProvider` 创建隔离的 Store 实例（4 个领域 Slice + 顶层 `commands`），并通过 `useWorkspaceQueries` 将服务端事实单向同步至 Store；容器组件按精细 selector 订阅状态，受控展示组件仅通过 props 和回调交互，不承载跨模块状态机。

### 禁止依赖

- Slice 之间不网状互调；跨领域联动统一收口到顶层 `commands`，`useWorkspaceQueries` 仅单向派发服务端事实，不将目录项或连接列表副本写入 Zustand。
- 受控展示组件不直接调用 [`api/client.ts`](../../frontend/src/api/client.ts) 或持有跨模块业务状态机。
- 业务状态、选择映射与执行结果判定不依赖显示名、显示路径、提示文案或 DOM，必须依据稳定文件 ID、连接 revision 与结构化字段。
- 展示筛选与局部弹窗草稿不反向修改 TanStack Query 目录缓存，也不改变批量预览或执行范围。

| 数据 | 所属位置 | 约束 |
| --- | --- | --- |
| 连接、Provider 能力、授权、目录、偏好 | TanStack Query | 独占服务端数据缓存；Query key 隔离连接、revision 与位置，绝不在 Store 中复制列表副本 |
| 导航位置、排序、外部导航状态、选择、规则、预览版本、执行记录、待核对信息、单项编辑会话 | Zustand Store（Factory + Context） | 按 `navigation`/`task`/`preview`/`singleRename` 4 个 Slice 分治；预览响应核对在途请求对象，`previewEpoch` 标记预览是否失效，卸载时 `dispose()` 回收副作用 |
| 工作区/设置视图与抽屉开关 | `WorkspaceApp` 页面内存 | 仅承载纯布局与视图切换状态 |
| 文件与预览筛选、局部弹窗草稿 | 对应组件/功能 Hook | 展示筛选不能改变批量执行范围 |
| 最近成功目录 | sessionStorage | revision、账号匹配后才恢复；不保存选择、预览、凭据或结果 |

## 核心流程

### 连接与目录

- **能力驱动**：先获取 Provider 元数据，再依据 `browser_auth`、`local_picker`、`locations` 等能力处理授权与目录，不通过服务名推断能力。有效标签会话位置优先于账号默认云目录，恢复就绪前暂停目录查询；旧连接或旧账号的迟到响应不得覆盖当前位置。
- **刷新与导航保护**：普通导航可携带已知父位置；手动刷新与未知结果核对请求 `refresh: true`；外部导航请求 `refresh: true, reuse_ancestors: true`。完整刷新发现结构变化时清理同连接版本的其他目录查询及在途请求。目录读取期间禁止目录导航与重复刷新（仍允许切换连接）；写入在途时另有导航与自动读取保护。参数语义见[目录 API](../api/directories/list.md)。

### 选择、预览与执行

- **排序与筛选边界**：工作区在 `WorkspaceContent` 中统一对完整目录排序，主面板和规则面板共享有效选择与预览上下文，再由各表筛选和虚拟化；选择先后不决定提交顺序，预览与执行从排序后的完整目录取得可改名选中项。文件筛选与预览筛选仅影响展示、不触发目录请求，保留隐藏项的选择且不改变预览或执行范围。
- **批量预览与执行**：连接、账号、revision、目录、选择、规则、排序或选中项名称变化后，旧预览立即失效且不可执行；替换、切换与迟到响应按生命周期释放快照。批量执行经确认后提交 `preview_id`，结果依据服务端逐项状态，进度局部订阅且不触发重复执行。
- **单项改名**：使用独立请求与 `operation_id`，打开或取消不清除批量预览，提交时使其失效。成功仅合并确认元数据，兼容本地文件 ID 变化；文件移走或明确不存在时移除旧项，归属不明时重新读取，不直接当作未知写入。服务端流程与跨端约束见[后端预览与执行](../backend/ARCHITECTURE.md#预览与执行)、[业务与安全不变量](../ARCHITECTURE.md#业务与安全不变量)和[单项契约](../api/executions/single.md)。

### 修改记录与未知结果

- **记录隔离**：`pendingRenameRecord` 是单项与批量写入占用的唯一依据。更新目录缓存后，工作区统一结算选择、修改记录与待核对状态。服务端明确在写入前拒绝时保留上一条记录，收到逐项结果或无法确认写入时记录本次结果。迟到结果归属发起操作的连接与目录，不污染当前展示。
- **待核对门控**：出现未知结果、缺失结果或单项成功但缺少确认元数据时建立待核对保护，阻止新的预览与写入。切换工作区保留该保护；待核对期间禁止更换原连接的根目录或编辑原连接。只有原连接、原 revision 和原目录的强制读取成功后才解除保护。若其他页面已变更连接版本，当前页面继续阻止写入。用户需先在原本地目录或云盘核对真实文件，再重新加载页面。重新加载会清除页面内存中的记录，不能确认写入结果。核对后保留最近记录，旧预览仍不可执行，不按名称补造文件身份或结果。

### 设置与语言

偏好由后端持久化，`useAppSettings` 在同一 `QueryClient` 内串行保存修改字段，失败不阻断后续请求，成功才更新缓存。主题 `system` 与语言 `auto` 保留偏好语义，不将解析结果写回；语言加载不重挂载工作台，不改变选择、规则或执行记录。

### 连接设置与授权

- **元数据渲染与本地选择**：[StorageSettingsPanel](../../frontend/src/features/settings/StorageSettingsPanel.tsx) 按 Provider `config_fields`、字段 `target` 和能力渲染配置与操作；元数据或授权读取失败不等同于未授权。本地选择器运行在后端机器。
- **OAuth 校验**：OAuth 完成由回调或授权状态查询确认，必须校验 origin、source、消息结构及连接身份；弹窗关闭后继续查询授权状态，等待期间可取消。
- **凭据与删除边界**：密钥仅通过允许的顶层请求字段提交，响应仅表示是否已保存且不回显明文；默认 Local 禁止删除，删除配置或授权不删除真实文件。交互细节以组件代码和测试为准，通用交互要求见 [UI 规范](UI_DESIGN.md#交互设计规范)。

### 文案与错误

- **国际化边界**：固定 UI、通知、Tooltip 和 ARIA 使用 `react-i18next`，默认与回退语言为 `en-US` 并同步维护 `zh-CN`；模块常量保存键与参数，展示时翻译。文件名、路径、连接名、账号与规则输入值保持用户数据，不用 JSON Schema 的 `title` / `description` 替代 UI 词条。键检查与翻译规则见 [check-i18n.mjs](../../frontend/scripts/check-i18n.mjs) 与[AI 辅助翻译贡献指南](../TRANSLATING_AGENTS.md)。
- **错误展示边界**：错误经 [API client](../../frontend/src/api/client.ts) → [errorPresentation](../../frontend/src/i18n/errorPresentation.ts) → [messages](../../frontend/src/i18n/messages.ts) 映射至词典。展示层仅依据应用错误码、结构化原因与结果确定性选择提示，不触发重试或改变执行状态；后端原始 `message` 仅作诊断用途，不直接展示，插值仅接受允许的展示字段。契约见[共享错误](../api/common/errors.md)。

## 扩展位置

- **新规则**：后端注册与[规则 API](../api/rules/index.md)同步；前端在 `RuleFields` 显式适配，不从 JSON Schema 自动生成完整表单。
- **新 Provider**：通用 UI 直接消费元数据与能力；新增字段类型或外部导航适配器时再扩展对应边界，见 [Provider 定义](../api/providers/index.md)。
- **共享 UI**：优先复用主题与共享组件，局部变化留在对应功能目录，遵循 [UI 设计规范](UI_DESIGN.md)。
