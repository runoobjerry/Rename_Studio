# 系统架构

[文档索引](README.md) · [前端架构](frontend/ARCHITECTURE.md) · [扩展架构](browser-extensions/ARCHITECTURE.md) · [Go 后端架构](migration/ARCHITECTURE.md)

[React 工作台](../frontend/src/WorkspaceApp.tsx)管理文件浏览、规则编辑和重命名交互，经[前端客户端](../frontend/src/api/client.ts)调用后端。浏览器扩展通过[浏览器消息](browser-extensions/ARCHITECTURE.md#消息与生命周期)请求工作台导航。Go 后端当前提供[健康检查](api/health/index.md)、[Provider 定义](api/providers/index.md)、[规则定义](api/rules/list.md)、[存储连接](api/storages/index.md)、[应用设置](api/settings/index.md)、[本地目录选择](api/folder-pickers/index.md)、[目录读取](api/directories/index.md)、[授权](api/authorization/index.md)、[重命名预览](api/previews/index.md)、[重命名执行](api/executions/index.md)与[单二进制发布启动](LAUNCHER.md)，已支持本地文件、OneDrive 个人账号与 Google Drive（My Drive），阶段记录见[迁移进度](migration/PROGRESS/index.md)。

## 后端基础设施

[进程入口](../backend/cmd/rename-studio/main.go)解析命令行参数（`--debug`、`--no-log`、`--no-browser`、`--data-dir`、`--version`），区分开发模式与独立 WebUI 发布模式，并监听系统信号（`Ctrl+C` / `SIGTERM`）安全退出。[WebUI 嵌入包](../backend/internal/webui/)在 `-tags release` 构建时通过 `//go:embed` 内嵌预构建的 `frontend/dist`，并在启动前校验 `index.html` 及其引用的脚本与样式表完整。[应用装配](../backend/internal/app/app.go)读取配置（独立模式使用 `LoadStandalone` 锁定 `http://localhost:8000` 来源与 OAuth 回调地址），注册 Provider，初始化 `directory.Cache` 与 `rename.PreviewStore` 并注入 `storage.Manager`（含缓存失效与工厂重置清理回调），随后装配目录服务、重命名服务与目录选择服务，在 `127.0.0.1:8000` 接收请求。根路径和 `/api` 共用同一组服务实例。若端口已由同目录实例占用，启动器通过 `.runtime/session.json` 与 `X-Rename-Studio-Instance` 探活复用已有进程并唤起浏览器；冷启动就绪后自动打开 `http://localhost:8000`。收到关闭信号后，服务停止接收新执行，给在途 HTTP 请求和已接受执行留出 10 秒。到期后停止派发后续写入，已发出的写入继续完成确认与缓存收尾。执行释放租约后关闭驱动。

[HTTP 层](../backend/internal/httpapi/)负责请求 ID、实例标识头、CORS、JSON 编解码、状态映射及可选的 WebUI 静态资源托管（为 `/` 与 `/index.html` 设置 `Cache-Control: no-cache`，并将未匹配的 `/api/*` 路径隔离返回 JSON 404）。[业务错误](../backend/internal/fault/error.go)区分公开诊断与内部原因。意外错误返回 HTTP 500，响应携带可关联日志的请求 ID。请求日志只记录已注册的路由模板（静态资源记为 `static`）、受限的方法名、状态和耗时。Debug 模式附加请求 ID，发生 panic 时记录应用函数及行号。

[内置 Provider 元数据](../backend/internal/provider/builtin.json)同时供 Go 注册表和前端翻译检查使用。[内置装配](../backend/internal/provider/builtin.go)通过内置清单映射显式注册各 Provider，集中汇总各自声明的默认写入限流（`DefaultWriteLimits`）供配置层加载，并通过可选参数注入 `STORAGE_REDIRECT_URI` 与脱敏日志器；[注册表](../backend/internal/storage/registry.go)在注册时校验 `BrowserAuth`、`AuthFactory` 与 `AcceptsClientSecret` 等能力一致性。[本地 Provider 定义](../backend/internal/provider/local/definition.go)、[OneDrive Provider 定义](../backend/internal/provider/onedrive/definition.go)与[Google Drive Provider 定义](../backend/internal/provider/googledrive/definition.go)分别负责各自配置校验、默认写入限流、认证服务与驱动构造。

## 存储管理与持久化

[状态文件仓储](../backend/internal/statefile/repository.go)读写 `schema_version: 3` 的 `settings.json`，严格校验字段、偏好和凭据类型并保留连接顺序。写入通过同目录临时文件、`Sync`、`0600` 权限与平台原子替换完成，失败时清理临时文件且保留既有状态。

[存储管理器](../backend/internal/storage/manager.go)拥有连接配置、凭据、`revision`、应用偏好、OAuth 会话、驱动实例和重命名资源占用。持久化提交由 `commitMu` 串行化，内存态由 `mu` 保护，磁盘 I/O 与配置路径检查在 `mu` 外执行，持久化成功后才发布新状态。`AcquireExecutionContext` 原子核对连接版本并排他占用连接，与配置变更和重置同步。`AcquireDriver` 通过引用计数租约延迟关闭已淘汰驱动。统一驱动接口与文件元数据、名称校验及 Unicode 大小写折叠定义在[`internal/storage`](../backend/internal/storage/files.go)。参见[存储连接契约](api/storages/index.md)和[应用设置契约](api/settings/index.md)。

## 本地 Provider 与目录选择

[本地 Provider](../backend/internal/provider/local/driver.go)实现统一 `storage.Driver` 接口，负责目录读取、单条与批量元数据读取、目标名称校验和单次文件系统改名。

- **访问边界与链接策略**。项目定位为轻量、单机本地、用户自身权限运行，路径检查按非对抗性的本地访问设计。配置根目录下的路径逐分量检查，拒绝 `..`、盘符或 UNC 前缀、NUL 字符、符号链接及 Windows 目录联接（Junction）。Windows 检查重解析标签以区分符号链接、Junction 与 OneDrive 云占位文件。目录列表保留受限链接的占位项（`is_directory: false`、`can_rename: false`），禁止直接读取、进入或改名。
- **本地目录枚举**。Windows 通过 Go 标准库的 `File.Readdir` 获取目录项及元数据，仅对重解析点查询标签。macOS 和 Linux 通过 `File.Readdirnames` 枚举，再以已打开目录的文件描述符为基准查询子项元数据，全程不跟随子项符号链接。列表先排目录，再按 Unicode 大小写折叠键排序。
- **无覆盖改名与大小写修改**。改名前校验目标名与冲突状态，区分同目录独立硬链接和同条目仅大小写（以及 macOS APFS/HFS+ 规范化）修改。Windows 使用 `MoveFileExW(..., 0)`（不带 `MOVEFILE_REPLACE_EXISTING`）；macOS 常规改名使用 `renamex_np(..., RENAME_EXCL)`，已核验的同条目仅大小写改名使用 `rename`；Linux 使用 `renameat2(..., RENAME_NOREPLACE)`。写入成功但写后元数据核对失败时返回 `RENAME_OUTCOME_UNKNOWN`。
- **原生目录选择**。[目录选择服务](../backend/internal/folderpicker/service.go)为 `POST /local/folder-picker`（草稿选择）和 `POST /storages/{storage_id}/local/pick`（绑定连接更新）打开系统目录选择框。底层通过 `github.com/ncruces/zenity` 调用 Windows 原生接口、macOS `osascript` 或 Linux `zenity`、`matedialog`、`qarma`，并统一映射取消、不可用和调用失败。Windows 在启动时设置进程 DPI 感知，弹窗时锁定调用方的 OS 线程，在同一线程配置 DPI 感知、初始化 STA COM 并同步打开对话框。临时隐藏宿主窗口用于定位活动显示器，线程钩子在对话框首次显示时临时置顶并尝试激活对话框。返回结果前移除钩子并销毁宿主窗口。绑定连接在打开弹窗前检查占用状态，确认选择后由存储管理器在提交时检查占用和预期 `revision`。参见[本地目录选择契约](api/folder-pickers/index.md)。

## 云盘请求基础能力与云端 Provider

[云盘共享请求包](../backend/internal/provider/cloud/)为云端 Provider 提供统一的网络传输与策略基础，避免与具体云盘实现产生循环依赖：

- **HTTP 客户端与安全边界**。OneDrive 和 Google Drive 的业务请求与 OAuth 请求共用传输配置。HTTPS 在 TLS 握手时协商 HTTP/2，未协商 HTTP/2 时使用 HTTP/1.1。客户端通过 `http.ErrUseLastResponse` 禁用自动重定向，防止凭据跨源转发，并限制响应体读取上限以控制内存占用。OAuth Token 交换、刷新与账号信息读取单次执行不自动重试。`TokenSet` 区分响应省略 `scope` 与返回具体权限串。读操作在预算内按指数退避重试。写操作遇到传输错误（含读取响应体失败）、HTTP 408 或 5xx 时返回 `RENAME_OUTCOME_UNKNOWN`，由上层按资源 ID 核对结果。[共享传输配置](../backend/internal/provider/cloud/oauth.go) · [业务请求处理](../backend/internal/provider/cloud/client.go)
- **共用 OAuth 状态机与云盘辅助**。[cloud/auth_service.go](../backend/internal/provider/cloud/auth_service.go) 提供 `OAuthService`，通过内部强类型状态编解码统一实现单槽 PKCE `state` 管理、`refreshMu` → `commitMu` → `mu` 锁分层、代次围栏、先落盘后发布内存状态以及并发单飞刷新，并按配置支持可选 `client_secret` 隔离与必选 `scope` 校验。[cloud/helpers.go](../backend/internal/provider/cloud/helpers.go) 与 [cloud/driver.go](../backend/internal/provider/cloud/driver.go) 集中提供 `ClientIDConfig` 解析校验（`ValidateClientIDConfig`）、严格单 JSON 对象解码（`DecodeJSONObject`）、祖先路径摘要（`SummarizeAncestry`）、有界并发批处理（`MapBounded`）及云盘目录四模式路由骨架（`DispatchDirectoryRead` / `KnownRoot`）。`onedrive` 与 `googledrive` 均通过嵌入 `*cloud.OAuthService` 与 `*cloud.Client` 复用上述基础能力，各自按 `driver.go`、`types.go`、`name_validation.go` 分层保留端点、账号信息解析、上游 DTO 映射与远端协议实现，并共用 `storage.SortFileItems` 排序。
- **重试预算、限流冷却、编码与脱敏日志**。[云盘客户端](../backend/internal/provider/cloud/client.go)为每个请求单独计数，允许 1 次初次尝试和最多 3 次重试。[请求策略](../backend/internal/provider/cloud/policy.go)提供连接级冷却、`Retry-After`（数值秒与 HTTP 日期）解析和 RFC 3986 路径段编码。请求与限流日志仅记录方法、读写标记、尝试序号、状态码、错误码与耗时，不记录令牌、请求头、查询串或上游原始报错文本。

[OneDrive Provider](../backend/internal/provider/onedrive/)与[授权 HTTP 处理层](../backend/internal/httpapi/auth_handlers.go)实现个人 Microsoft 账号的 OAuth 2.0 PKCE 授权与 Microsoft Graph v1.0 目录和重命名协议：

- **Microsoft OAuth 与令牌刷新**。[onedrive/auth.go](../backend/internal/provider/onedrive/auth.go) 使用 `consumers` 租户与 S256 PKCE，强制显示账号选择器（`prompt=select_account`），通过 Graph `/v1.0/me` 的响应结构校验稳定用户 ID。授权服务串行处理会话代次检查、凭据保存和内存状态发布。网络读取在提交锁外执行，`access_token` 只保存在内存中。并发请求共用一次刷新，同账号轮换 `refresh_token` 时保留连接 `revision`。刷新遭明确拒绝时清除失效会话，临时限流或网络异常时保留既有授权。
- [OneDrive 驱动](../backend/internal/provider/onedrive/driver.go)逐文件调用 Graph `PATCH`，直接元数据读取并发为 3。目录读取校验 `@odata.nextLink` 的同源路径、循环和重复 ID，支持实时复核、父提示、缓存目标与实时祖先解析。名称规则见 [OneDrive 验收](DEVELOPMENT.md#onedrive-provider-与-oauth-验收)。

[Google Drive Provider](../backend/internal/provider/googledrive/)复用 `internal/provider/cloud/` 与 `internal/httpapi/auth_handlers.go`，实现 Google OAuth 2.0 PKCE 机密客户端授权和 Google Drive v3（My Drive）文件操作。

- **Google OAuth、密钥隔离与权限校验**。[googledrive/auth.go](../backend/internal/provider/googledrive/auth.go) 要求同时配置 `client_id` 与隔离保存的 `client_secret`，授权请求附加 `access_type=offline` 与 `prompt=consent select_account`，通过 Drive `/about` 校验稳定 `user.permissionId`。初次授权强制校验返回 `scope` 包含 `https://www.googleapis.com/auth/drive.metadata`，令牌刷新在响应省略 `scope` 时沿用已有权限、在返回降权或明确 400/401/403 拒绝时吊销会话并保留 `client_secret`。串行代次检查确保旧刷新失败无法覆盖或断开新登录。
- [Google Drive 驱动](../backend/internal/provider/googledrive/driver.go)逐 ID 读取元数据，每次多 ID 读取最多并发 3 个 GET，并复用同一次读取中已加载的祖先目录。单项和多文件重命名都逐文件调用 `PATCH /drive/v3/files/{id}`。多文件写入利用复核确认的父目录 ID 和已解析的父目录路径构建返回元数据。目录读取继续校验 My Drive 归属、分页完整性和父级关系。参见 [Google Drive 验收](DEVELOPMENT.md#google-drive-provider-与-oauth-验收)。

## 目录服务与缓存

[目录服务与缓存](../backend/internal/directory/)协调目录读取、缓存淘汰、祖先复用、并发合并及写后缓存修补，通过 `POST /storages/{storage_id}/files/list` 对外提供目录列表，并向 `storage.Manager` 实现 `CacheInvalidator` 失效端口。参见[目录读取契约](api/directories/list.md)和[目录服务与缓存验收](DEVELOPMENT.md#目录服务与缓存验收)。

- **TLRU 缓存与祖先索引**。[目录缓存](../backend/internal/directory/cache.go)按 `(storage_id, revision, canonical_location)` 隔离条目，支持根 ID 到 `RootLocation` 的别名解析；非空与空目录分别应用 `cache.toml` 中的 `ttl` 与 `empty_ttl`，并受借用父提示或祖先截止时间约束。[内部 TLRU 存储](../backend/internal/directory/tlru.go)基于标准库最小过期堆与双向链表实现，在写入和查询时先清理已过期条目再按 LRU 淘汰，并通过同步移除回调即时清理祖先反向索引，不引入后台清理协程。
- **四种读取模式与并发控制**。[目录服务](../backend/internal/directory/service.go)支持 `cached`、`refresh`、`navigate` 和 `verify` 四种模式。在途读取占位、等待者计数、写入标记、连接代数（generation）与发布检查共享 `Cache.mu` 同一同步边界，所有驱动 I/O 在锁外执行。普通浏览合并同代次的并发未命中请求，单个等待者取消不影响其他等待者，最后一个等待者退出后将读取标记为废弃并取消底层上下文，防止迟到响应回填或误删已刷新缓存。
- **刷新对齐与写后修补**。`refresh` 读取成功后核对完整祖先链与子目录变化，检测到结构变动或缺少完整链时推进代数并按范围失效。重命名通过 `WithWrite` 推进代数并在写入期间对普通浏览隐藏旧缓存，结束后按[变更范围](../backend/internal/directory/scope.go)修补未受影响的父目录列表（保留原始截止时间与 `can_list_children`）或按子树、父级、整连接范围失效。

## 规则引擎

[规则注册表](../backend/internal/rules/registry.go)将注册容器（`Registry` 与包内扩展入口 `newRegistryWith`）与[内置规则装配](../backend/internal/rules/builtin.go)解耦，按[内置规则定义](../backend/internal/rules/builtin.json)的顺序注册 8 条内置规则并响应 `GET /rules`；各规则按单文件实现（`padding`、`insert`、`delete`、`user_input`、`text`、`case`、`serialize`），通过 `objectReader`（对禁止额外字段的规则执行单遍保序 JSON 解码）和强类型 Go 枚举/配置结构体执行严格校验，共用[`fault.ValidationIssue`](../backend/internal/fault/error.go)结构化诊断，并通过单元测试保证与内置 Schema 及默认值等价。前端的翻译检查从该定义读取规则类型。

`DecodeSpecs` 校验规则列表及单条规则的外层字段。`Registry.Prepare` 按请求顺序解析启用规则，应用默认值并校验配置；`*Registry` 直接提供 `Apply` 方法满足重命名服务的 `RuleEngine` 端口。`Chain.Apply` 接收有序的名称和目录标志，使用同一个选中项位置执行该项的全部规则。序列编号和自定义规则按这个位置取值。发生规则错误时整批返回错误。参见[规则契约](api/rules/index.md)和[规则验收](DEVELOPMENT.md#规则引擎验收)。

## 重命名业务服务

[重命名业务包](../backend/internal/rename/)协调只读预览、快照存储、写前复核、多文件执行、单项直接执行、不确定写入核对与目录缓存更新，通过窄接口复用 `storage.Manager`、`directory.Service` 与 `rules.Registry`。参见[预览契约](api/previews/index.md)、[执行契约](api/executions/index.md)和[重命名验收](DEVELOPMENT.md#重命名业务服务与前后端集成验收)。

- **预览与快照隔离**。[预览存储](../backend/internal/rename/store.go)按 10 分钟 TTL 保存深拷贝快照，惰性清理过期条目，并维护 `epoch` 重置代数，与工厂重置回调 `PreviewStore.Clear` 配合阻断重置前的并发预览发布。[预览服务](../backend/internal/rename/preview.go)按请求顺序评估规则或 `target_name`，已知父目录时通过单次缓存目录读取同时获取源项与全部兄弟项，按 Provider 规范化与权限校验检测重复目标和目录占用，仅在新快照保存成功后释放 `previous_preview_id`。
- [多文件执行](../backend/internal/rename/execute.go)持有执行占用，使用 `ModeVerify` 实时复核，在写入前消费预览。执行按有限数量的文件推进，结果按预览顺序返回。进度以定案项计数，终态保留 10 分钟。
- [单项直接执行](../backend/internal/rename/single.go)按文件 ID 发起改名，确认返回的目标名。它有独立的请求与响应契约，与多文件执行共用连接占用和写入调度。
- [执行占用](../backend/internal/storage/rename_scope.go)覆盖同一连接、相同或嵌套的本地根，以及云盘可识别的共享资源。OneDrive 资源归属不明时按 Provider 排他占用。共享资源的其他缓存视图按身份失效，同时推进读发布代数。
- [写入调度器](../backend/internal/rename/scheduler/scheduler.go)按 Provider 共用并发额度与发出间隔。调度器在可发出的连接间轮转，云盘每次 `PATCH` 尝试、本地每次文件系统重命名都在写入边界申请额度。读请求和 OAuth 使用各自的策略。参数见 [Provider 写入配置](DEVELOPMENT.md#provider-写入配置)。
- 写响应不确定时，[写后核对](../backend/internal/rename/outcome.go)先暂停该执行的待发写入，再按文件 ID 核对。仍未知时停止派发，保留已发请求的结果，未发项按执行契约标记。客户端断开后，已接受的执行继续处理。调度期限到达后，已发出的写入与状态核对使用各自的时限完成，然后发布缓存并释放占用。

## 核心流程

- 目录浏览按连接和位置请求文件元数据。前端处理排序和选择，后端控制访问范围并确认文件身份。
- 批量预览接收有序文件列表与规则链，计算目标名并校验冲突。确认后提交 `preview_id`，写入前实时复核，过程中可查询进度。写入结果按项返回。见[批量执行契约](api/executions/execute.md)。
- 单项快速改名使用独立的请求和结果契约，共享同一连接的执行占用。见[单项执行契约](api/executions/single.md)。

## 业务与安全不变量

- 预览只读。批量执行需实时复核。写入结果不确定时按资源 ID 核对，仍未知时停止派发并等待已提交写入收尾。
- 连接 revision、账号身份和操作占用共同限定请求作用范围。目录缓存按连接及 revision 隔离，迟到的读取结果不得恢复已失效的数据。
- 本地写入必须限制在配置根目录内，保护目标文件并遵守符号链接与 Windows Junction 约束。云盘 ID 以 Provider 返回的原值为准。
- 保持本地监听范围、OAuth 校验和配置格式兼容。配置与凭据保存成功后才发布内存状态。令牌和密钥不得进入公开响应、日志或版本控制。
