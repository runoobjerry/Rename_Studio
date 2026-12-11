# 后端架构

[文档索引](../README.md) · [系统架构](../ARCHITECTURE.md) · [后端 Agent 指令](../../backend/AGENTS.md) · [前端架构](../frontend/ARCHITECTURE.md) · [测试与验收](TEST.md) · [API](../api/README.md)

章节：[代码地图](#代码地图) · [依赖与对象装配](#依赖与对象装配) · [Provider 组织](#provider-组织) · [预览与执行](#预览与执行) · [目录读取与缓存](#目录读取与缓存) · [持久化与部署](#持久化与部署) · [扩展入口](#扩展入口)

## 代码地图

| 入口 | 职责 |
| --- | --- |
| [`cmd/rename-studio/`](../../backend/cmd/rename-studio) | 进程入口、命令行参数、数据与日志目录判定、信号监听、Windows 系统托盘挂载与安全退出 |
| [`cmd/package-release/`](../../backend/cmd/package-release) | 跨平台单二进制编译、Windows 与 macOS 发布包打包及隔离冒烟检查 |
| [`internal/app/app.go`](../../backend/internal/app/app.go) | 单进程服务显式装配、配置加载、单实例探活复用、打开浏览器与优雅关闭收尾 |
| [`internal/tray/`](../../backend/internal/tray) | Windows 原生系统托盘与启动失败错误对话框 |
| [`internal/webui/`](../../backend/internal/webui) | 发布版内嵌 WebUI 及启动前入口与静态资源校验 |
| [`internal/httpapi/`](../../backend/internal/httpapi) | 根路径与 `/api` 双路由分发、请求 ID、实例标识头、CORS、JSON 严格编解码、错误映射、OAuth 回调页与静态资源托管 |
| [`internal/storage/manager.go`](../../backend/internal/storage/manager.go)、[`connections.go`](../../backend/internal/storage/connections.go)、[`auth.go`](../../backend/internal/storage/auth.go) | 连接配置、应用偏好、revision、驱动引用租约与认证实例生命周期、OAuth 会话与工厂重置协调 |
| [`internal/storage/execution.go`](../../backend/internal/storage/execution.go)、[`rename_scope.go`](../../backend/internal/storage/rename_scope.go)、[`files.go`](../../backend/internal/storage/files.go)、[`name.go`](../../backend/internal/storage/name.go) | 统一 `Driver`、`TokenSource` 与 `AuthService` 端口、文件与位置模型、Unicode 大小写折叠、连接与资源级重命名占用 |
| [`internal/storage/registry.go`](../../backend/internal/storage/registry.go)、[`internal/provider/builtin.go`](../../backend/internal/provider/builtin.go)、[`builtin.json`](../../backend/internal/provider/builtin.json) | Provider 定义与能力一致性校验、内置 Provider 显式注册与默认写入限流汇总 |
| [`internal/provider/cloud/`](../../backend/internal/provider/cloud) | 云盘共用 OAuth 2.0 PKCE 协议客户端与内存令牌缓存、HTTP/2 客户端、请求重试预算、连接级限流冷却、祖先解析与脱敏日志 |
| [`internal/provider/local/`](../../backend/internal/provider/local)、[`onedrive/`](../../backend/internal/provider/onedrive)、[`googledrive/`](../../backend/internal/provider/googledrive)、[`baidunetdisk/`](../../backend/internal/provider/baidunetdisk) | 本地文件系统、OneDrive 个人账号、Google Drive（My Drive）与百度网盘的驱动、名称校验与认证实现 |
| [`internal/folderpicker/`](../../backend/internal/folderpicker) | 本地原生目录选择服务（Windows、macOS 与 Linux 平台适配） |
| [`internal/directory/`](../../backend/internal/directory) | 目录四模式读取、TLRU 缓存、祖先反向索引、并发请求合并、代次围栏与写后缓存修补/失效 |
| [`internal/rules/`](../../backend/internal/rules) | 内置规则定义（[`builtin.json`](../../backend/internal/rules/builtin.json)）、强类型配置校验与按序名称变换 |
| [`internal/rename/`](../../backend/internal/rename)、[`internal/rename/scheduler/`](../../backend/internal/rename/scheduler) | 只读预览与快照存储、写前实时复核、多文件执行、单项直接执行、不确定写入核对与按 Provider 共享的写入调度器 |
| [`internal/fault/error.go`](../../backend/internal/fault/error.go)、[`internal/logging/`](../../backend/internal/logging) | 稳定业务错误码、结构化诊断、脱敏会话文件日志与日志保留清理 |
| [`internal/config/`](../../backend/internal/config)、[`internal/statefile/`](../../backend/internal/statefile) | 环境变量、`.env` 与 `config.toml` 读取，`schema_version: 3` 状态文件原子替换 |

## 依赖与对象装配

[`internal/app/app.go`](../../backend/internal/app/app.go) 在启动时显式构造并装配进程内共享的业务服务，不依赖全局单例。根路径与 `/api` 共用同一组服务实例，业务包之间通过调用方声明的窄接口协作。下图展示核心业务模块之间的主要调用关系，箭头从调用方指向被调用方。

```mermaid
flowchart LR
  Batch["ExecuteService"] -->|复用评估| Preview["PreviewService"]
  Preview -->|转换名称| Rules["rules.Registry"]
  Preview -->|读取目录| Directories["directory.Service"]
  Directories -->|获取驱动与版本| Manager["storage.Manager"]
  Directories -->|读取目录| Driver["storage.Driver"]
  Batch -->|按项改名| Driver
  Single["SingleRenameService"] -->|按 ID 改名| Driver
  Batch -->|写入调度| Scheduler["rename/scheduler"]
  Single -->|写入调度| Scheduler
```

批量执行先通过 `directory.Service` 读取实时目录，再复用 `PreviewService` 评估。批量执行与单项改名共用 `storage.Manager` 的连接版本校验和资源级占用（`storage.RenameScope`）、`rename/scheduler` 的写入调度器，以及 `directory.Service` 的写入前后缓存协调。

### 禁止依赖

- `internal/rules` 不依赖 `internal/storage`、`internal/provider`、`internal/directory` 或任何外部 I/O。
- `internal/provider/*` 不依赖 `internal/directory`、`internal/rename` 或 `internal/httpapi`；跨包共享模型与端口仅来自 `internal/storage`。
- `storage.AuthService`（含 `provider/cloud` 的 `OAuthService`）不反调 `storage.Manager`，不持有 `pendingAuth`、`commitMu` 或上层持久化回调。
- `internal/httpapi` 不承载核心业务状态机、规则计算或存储写入逻辑，仅做路由、编解码、校验、错误映射与服务委托。

各核心组件的同步与所有权边界如下：

| 所有者 | 同步边界与状态约束 |
| --- | --- |
| `storage.Manager` | 单向编排 OAuth 会话（`state` 与 PKCE `codeVerifier`）、Revision 与凭据代次围栏、跨连接账号去重、原子写入文件与外层 `ManagedTokenSource` 单飞刷新；加锁顺序固定为 `ManagedTokenSource.refreshMu` → `commitMu` → `mu` → `AuthService.mu`。磁盘写入、目录路径检查、OAuth 网络请求和驱动 `Close()` 在 `mu` 外执行，持久化成功后才发布内存状态与缓存失效。`AcquireDriver` 使用引用计数租约延迟关闭已被替换的驱动。 |
| `directory.Service` / `Cache` | 在途读取占位、等待者计数、写入标记、连接代次与缓存发布共享 `Cache.mu` 同一同步边界，所有驱动 I/O 在锁外执行。 |
| `rename` 与 `scheduler` | 快照与进度对外返回独立副本。`PreviewStore` 维护重置代次 `epoch`，阻断工厂重置前的并发预览发布。`scheduler.Scheduler` 管理在途执行计数、Provider 写入并发与间隔，以及停机期间的新任务准入与收尾等待。 |

## Provider 组织

下图展示 [`internal/provider/`](../../backend/internal/provider) 的目录归属。顶层包通过 [`builtin.json`](../../backend/internal/provider/builtin.json) 与 [`builtin.go`](../../backend/internal/provider/builtin.go) 集中注册内置 Provider 并汇总默认写入限流配置；统一接口定义位于 [`internal/storage/`](../../backend/internal/storage)。

```mermaid
flowchart TB
  Providers["internal/provider/"]
  Providers ---|"顶层装配"| Entry["builtin.go · builtin.json"]
  Providers ---|"cloud"| Cloud["OAuthService · Client · 重试预算与限流冷却 · 目录路由与辅助"]
  Providers ---|"local"| Local["definition.go · driver.go · 平台文件系统与无覆盖改名"]
  Providers ---|"第三方云盘"| CloudProvider["OneDrive · Google Drive · 百度网盘"]
```

### 本地 Provider

本地实现位于 [`local`](../../backend/internal/provider/local)：

- **路径与链接边界**：以相对路径标识项目，改名后 ID 随路径变化。访问路径逐分量检查，拒绝 `..`、盘符或 UNC 前缀、NUL 字符、符号链接及 Windows 目录联接（Junction），并区分 Windows 重解析标签以避免误伤 OneDrive 云占位文件；目录列表中保留受限链接的占位项（`is_directory: false`、`can_rename: false`）。
- **目录枚举与排序**：使用 Go 标准库枚举。列表先排目录，再按 Unicode 大小写折叠键排序。平台差异见 [Windows 实现](../../backend/internal/provider/local/fs_windows.go)与 [macOS/Linux 实现](../../backend/internal/provider/local/fs_unix.go)。
- **无覆盖改名**：各平台优先使用内核的无覆盖操作，并单独处理同一条目的大小写变更或 Unicode 规范化变更。写入成功后若无法核对元数据，返回未知结果。

### 云盘共享基础能力

云盘共用能力位于 [`cloud`](../../backend/internal/provider/cloud)：

- **OAuth 协议与令牌缓存**：`OAuthService` 封装 PKCE 授权 URL 拼装、授权码换取、账号身份拉取、令牌刷新与内存锁 `mu` 保护的令牌缓存，不持有 `pendingAuth`、`commitMu` 或上层回调；会话、去重、单飞刷新与原子持久化统一由 `storage.Manager` 编排，详见[依赖与对象装配](#依赖与对象装配)。
- **HTTP 传输边界**：业务与 OAuth 请求共用传输配置。TLS 握手优先协商 HTTP/2，否则使用 HTTP/1.1。客户端禁用自动重定向以防止凭据跨源转发，并限制响应体读取量。支持按 Provider 自定义鉴权注入与 HTTP 2xx 业务错误识别（如百度网盘 Query Token 与 JSON `errno`）。
- **重试、冷却与不确定写入**：[`Client`](../../backend/internal/provider/cloud/client.go) 按请求计重试预算，并根据 `Retry-After` 等信息维护连接级限流冷却。OAuth Token 交换、刷新与账号信息读取不自动重试。写入遇到传输错误、HTTP 408 或 5xx 时，原写入可能仍在进行，由执行服务按文件 ID 限次核对。见[操作结果](../api/executions/index.md#execution-outcomes)。

### 第三方云盘实现与接入

- **职责边界**：各 Provider 复用云盘共享能力，自行实现服务商协议、账号身份核验、完整分页校验、名称约束与元数据映射。代码入口见 [OneDrive](../../backend/internal/provider/onedrive)、[Google Drive](../../backend/internal/provider/googledrive) 与 [百度网盘](../../backend/internal/provider/baidunetdisk)。百度网盘目录采用 `root` / `path` 寻址，文件与目录身份沿用稳定的 `fs_id`。
- **读写调度**：单项与多文件重命名均逐文件调用远端改名接口。按多个 ID 读取元数据时使用有界并发。需要补齐父目录显示路径的云盘可在多文件写入前通过 `storage.RenameParentResolver` 解析父路径。
- **接入新 Provider**：实现 `storage.Driver`（云盘通过 `storage.TokenSource` 获取访问令牌，并实现 `storage.AuthService` 供 `storage.Manager` 编排），在对应包的 `definition.go` 中声明配置校验、能力、`RenameScope` 与工厂，再在 [`builtin.json`](../../backend/internal/provider/builtin.json) 与 [`builtin.go`](../../backend/internal/provider/builtin.go) 中显式注册；注册表在启动时校验 `BrowserAuth`、`AuthFactory` 与 `AcceptsClientSecret` 等元数据一致性。

## 预览与执行

批量执行从只读预览快照开始；单项直接执行接收文件 ID 和目标名。两条路径共用连接版本检查、资源级占用（`storage.RenameScope`）、写入调度器（`rename/scheduler`）和不确定写入核对机制。

### 预览

```mermaid
flowchart TB
  Request["收到预览请求"] --> Location{"已指定目录位置？"}
  Location -->|是| List["通过缓存目录读取同时取得源项与同目录项"]
  Location -->|否| Metadata["按 ID 读取源项元数据，再取同目录项"]
  List --> Names["解析规则链或采用指定目标名"]
  Metadata --> Names
  Names --> Validate["校验改名能力、目标名合法性与名称冲突"]
  Validate --> Revision{"连接 revision 与重置 epoch 仍一致？"}
  Revision -->|否| Reject["返回错误"]
  Revision -->|是| Snapshot["保存深拷贝快照，再释放指定的旧快照"]
```

规则引擎（[`internal/rules`](../../backend/internal/rules)）在预览阶段一次性编译已启用的规则链，按请求中的文件 ID 顺序应用规则。序列编号与自定义规则均按该顺序取值。字符属性与大小写映射跟随 Go 标准库的 Unicode 版本，规则配置与校验见[规则 API](../api/rules/index.md)。

目标名变更时，按驱动的名称归一规则检查重复目标与同目录占用。同批待改名项目也计入占用，因此名称互换会被判为冲突。未改名的项目允许保留已有重名。预览不修改文件，新快照保存成功后才释放请求指定的旧快照。有效期见[预览 API](../api/previews/index.md)。

### 批量执行

```mermaid
flowchart TB
  Request["调度器接纳执行并脱离请求取消"] --> Guard["校验 revision 并取得连接与资源级占用"]
  Guard --> Verify["按原 ID 顺序以 ModeVerify 实时复核目录"]
  Verify --> Match{"快照有效且复核结果逐项一致？"}
  Match -->|否| Reject["返回复核错误，尚未发出写入"]
  Match -->|是| Consume["消费快照（需要时解析父路径）"]
  Consume --> Changed{"有名称需要变更？"}
  Changed -->|否| Result["汇总逐项结果并结束进度"]
  Changed -->|是| Dispatch["在 WithWrite 期间按 Provider 调度器逐项并发写入"]
  Dispatch --> Uncertain{"出现未知写入？"}
  Uncertain -->|是| Confirm["暂停该执行的待发写入，按文件 ID 核对目标名"]
  Confirm --> StillUnknown{"核对后仍未知？"}
  StillUnknown -->|是| Stop["停止派发后续待写项，等待在途写入收尾"]
  StillUnknown -->|否| More{"还有待写项？"}
  Uncertain -->|否| More
  More -->|是| Dispatch
  More -->|否| Drain["收集全部已发出写入结果并协调目录缓存"]
  Stop --> Drain
  Drain --> Result
```

与单进程全局串行不同，Go 后端支持不同连接在无资源重叠时并发执行重命名：

- **资源级占用**：[`storage.RenameScope`](../../backend/internal/storage/rename_scope.go) 覆盖同一连接、相同或嵌套的本地根目录，以及云盘可识别的共享文件与父目录资源；OneDrive 无法确定归属时按 Provider 排他占用。写入开始前后会通知同 Provider 的其他重叠连接使相关缓存失效。
- **按 Provider 共享的写入调度**：[`rename/scheduler`](../../backend/internal/rename/scheduler/scheduler.go) 为每个 Provider 维护独立的 `max_concurrency` 与 `min_interval`（配置入口见[开发与发布](../DEVELOPMENT.md#go-后端)），在多个就绪连接间轮转派发；本地每次文件系统重命名、云盘每次 `PATCH` 尝试均在写入边界申请额度，并结合连接级限流冷却时间等待。
- **断连与停机收尾**：客户端断开连接后，已接纳的任务继续完成复核、写入、未知核对和缓存更新，随后释放占用。收到停机信号后，调度器拒绝新任务，宽限期结束后停止派发新写入，已发出的写入与核对按各自时限完成收尾。

停止派发后，执行结果区分已发出的写入和未尝试的项目。响应字段与状态见[执行预览](../api/executions/execute.md)和[操作结果](../api/executions/index.md#execution-outcomes)，进度见[获取执行进度](../api/executions/index.md#endpoint-get-rename-progress-preview-id)。

### 单项直接执行

```mermaid
flowchart TB
  Request["调度器接纳请求并脱离调用方取消"] --> Guard{"连接 revision、资源占用及改名能力检查通过？"}
  Guard -->|否| Reject["返回错误"]
  Guard -->|是| Write["进入写入保护，经调度器发送改名"]
  Write --> Uncertain{"写入结果未知？"}
  Uncertain -->|是| Confirm["按文件 ID 核对目标名"]
  Uncertain -->|否| Result["协调缓存并返回单项结果"]
  Confirm --> Result
```

名称与存储边界由请求校验与驱动按[单项契约](../api/executions/single.md)检查。单项执行不依赖批量预览，与批量执行共用连接占用、资源级占用与 Provider 写入调度器；核对后仍无法确认时保留 `unknown`。

## 目录读取与缓存

目录读取请求参数在 [`httpapi/directory_handlers.go`](../../backend/internal/httpapi/directory_handlers.go) 中映射为 `directory.Mode`；精确参数见[目录 API](../api/directories/list.md)。

| 内部模式 | 用途与读取 | 缓存关系 |
| --- | --- | --- |
| `cached` | 普通浏览，可复用目录列表、父目录提示及已知祖先 | 按 Provider 缓存开关、授权与连接 revision 使用缓存。同一连接、版本和规范位置的并发未命中请求共用一次读取，前提是读取开始后缓存代次未推进 |
| `refresh` | 手动刷新，或写入结果未知时由前端重读原目录；实时读取目录内容并核验祖先链 | 绕过旧读取结果和祖先缓存；读取成功后核对祖先与子目录变化，按范围协调并更新缓存 |
| `navigate` | 外部导航时实时读取目标目录内容，允许复用有效缓存祖先前缀 | 对应 `refresh: true, reuse_ancestors: true` |
| `verify` | 批量执行前仅取实时完整直接子项；云盘按目录 ID 读取，不取目标或祖先元数据 | 不读写目录缓存，不复用祖先，不与普通缓存读取合并 |

云盘驱动负责完整取回分页。`verify` 可能因目录为空、不存在或权限隐藏取得空列表；执行服务继续核对全部源 ID 与快照，源项缺失时拒绝执行。

[`directory.Cache`](../../backend/internal/directory/cache.go) 按连接、revision 与规范位置隔离条目，支持根 ID 到 `RootLocation` 的别名解析。[`tlru.go`](../../backend/internal/directory/tlru.go) 同步清理过期条目并执行 LRU 淘汰，条目移除时同步更新祖先反向索引。缓存有效期与容量见 [`config.go`](../../backend/internal/config/config.go) 和 [`config.toml`](../../backend/config.toml)。

- **代次围栏与在途取消**：缓存按连接维护单调递增的代次（generation）。开始写入、强制刷新、实时导航及连接变更触发的失效都会推进代次，只有代次未变的读取结果才可发布至缓存。并发等待者取消仅结束自身等待；最后一个等待者退出后，该读取标记为废弃并取消底层上下文，防止迟到响应回填或覆盖新缓存。
- **写后修补与失效**：改名期间 `WithWrite` 隐藏旧浏览缓存并保留旧列表作为修补依据；写入完成后按 [`directory/scope.go`](../../backend/internal/directory/scope.go) 仅用已确认的元数据修补受影响的父目录列表（保留原始截止时间与 `can_list_children`），发生目录重命名、未知结果、位置缺失或执行中断时按受影响子树、父级或整连接范围失效。修改此处时需同步核对前端 Query 缓存失效与未知结果核对流程。

## 持久化与部署

- **状态文件与 revision 语义**：[`statefile.Repository`](../../backend/internal/statefile/repository.go) 校验并原子保存 `schema_version: 3` 的 `settings.json`，保留连接顺序；文件包含未加密凭据，Unix 下以 `0600` 权限保存。连接配置或账号身份变化推进 `revision` 并使目录缓存和旧驱动失效，同账号令牌轮换保留 `revision`。
- **进程模型与运行模式**：预览快照、执行进度、连接占用、调度队列与目录缓存属于单个进程，重启后清空；部署边界为单实例。开发模式由 Vite 代理 `/api`，发布模式由单一二进制提供内嵌 WebUI、根路径 API 与 `/api`。构建方式见[开发与发布](../DEVELOPMENT.md)，发布模式的本地监听、OAuth 回调锁定及单实例复用见[运行边界与单实例](../LAUNCHER.md#运行边界与单实例)。

## 扩展入口

| 扩展 | 代码入口 | 关联契约与调用方 |
| --- | --- | --- |
| Rule | [`internal/rules/builtin.json`](../../backend/internal/rules/builtin.json)、[`builtin.go`](../../backend/internal/rules/builtin.go)、[`registry.go`](../../backend/internal/rules/registry.go) 及具体规则实现文件 | [规则 API](../api/rules/index.md)、[前端 RuleFields](../../frontend/src/features/rules/RuleFields.tsx)、[i18n 检查器](../../frontend/scripts/check-i18n.mjs) 及语言词条 |
| Provider | [`internal/storage/files.go`](../../backend/internal/storage/files.go)、[`registry.go`](../../backend/internal/storage/registry.go)、[`internal/provider/builtin.json`](../../backend/internal/provider/builtin.json)、[`builtin.go`](../../backend/internal/provider/builtin.go) 及对应 Provider 包 | [Provider API](../api/providers/index.md)、[`config.toml`](../../backend/config.toml)、前端字段/能力适配与 i18n 词条，必要时扩展浏览器导航适配器 |

Rule 接收有序名称切片与目录标志，不访问存储或自行排序，序列编号按输入顺序取值。Provider 负责位置、完整分页、名称约束、认证、错误映射、资源级占用与读写策略，核心服务通过 `storage.Driver`、`storage.TokenSource` 和 `storage.AuthService` 访问这些能力。Provider 定义通过 `AcceptsClientSecret` 声明是否接收 OAuth 客户端密钥，通过 `config_fields` 描述表单字段与提交目标。修改跨端字段或接口时，需同步更新 `httpapi`、[`frontend/src/types/index.ts`](../../frontend/src/types/index.ts)、[`frontend/src/api/client.ts`](../../frontend/src/api/client.ts) 与对应 API 文档。
