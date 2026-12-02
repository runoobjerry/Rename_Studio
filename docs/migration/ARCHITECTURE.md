# Go 后端架构

[文档索引](../README.md) · [系统架构](../ARCHITECTURE.md) · [迁移说明](MIGRATION.md) · [迁移决策](DECISIONS.md) · [阶段进度](PROGRESS/index.md)

本文记录固定 Python 基线中的后端职责和 Go 目标结构。已实现的 HTTP、配置、日志和 Provider 注册关系见[系统架构](../ARCHITECTURE.md#后端基础设施)。其余包随对应业务接入，验收状态见[迁移进度](PROGRESS/index.md)。

## Python 基线职责与依赖

下表路径相对于固定提交 `backend/app/`。从[基线源码目录](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/app)打开对应文件，或使用[本地 Git 对象](MIGRATION.md#python-参考基线)。

| Python 入口 | 职责与直接依赖 |
| --- | --- |
| `main.py`、`api/{router,storage_router,app_settings_router}.py`、`schemas/` | 注册 HTTP 路由、校验请求、序列化响应、处理异常和 CORS。路由通过 `api/dependencies.py` 装配单进程服务和注册表。 |
| `services/storage/storage_manager.py` | 文件源管理器。管理连接、配置、驱动与认证实例、账号、执行占用和 OAuth 会话。依赖 Provider 注册表、JSON Repository 和目录缓存失效入口。 |
| `services/app_settings.py`、`services/storage/local_folder_picker.py` | 工厂重置协调文件源管理器和预览存储。选择器调用后端机器的原生对话框，连接根目录变动交给管理器。 |
| `repositories/storage_repository.py`、`core/config.py` | 加载并保存状态；读取系统 Documents、环境变量和缓存配置。 |
| `services/directory/{directory_service,directory_cache}.py` | 从管理器取驱动和连接版本，协同读取、缓存、祖先、并发合并及改名失效。Provider 提供真实位置与子项。 |
| `services/rename/{rename_engine,preview_service,preview_store}.py`、`rules/` | 规则注册、配置校验和有序名称变换。预览使用目录服务、驱动名称与权限规则，保存绑定 revision 的快照。 |
| `services/rename/{batch_execute_service,single_rename_service,write_outcome}.py` | 批量复用预览评估及目录实时复核；单项调用驱动独立写入。共享文件源执行保护、写后核对及缓存协调。 |
| `providers/{registry,builtin,base,auth}.py`、`providers/shared/` | 定义 Provider、驱动能力与 OAuth 边界，显式注册内置实现。共享名称校验、目录元数据、请求预算、限流等待和错误诊断。 |
| `providers/{local,onedrive,google_drive}/` | Local 处理文件系统。云盘各自实现配置、OAuth、HTTP 客户端、目录和读写协议。Provider 转换第三方错误和身份，业务层使用统一能力。 |
| `core/{errors,log_http,log_context,log_config,log_sessions}.py`、`launcher.py`、`release.py` | 结构化错误、操作关联与日志脱敏。发布入口组装静态页面与 API，监听所属启动器状态并协调退出。 |

## 核心业务流程

### 连接设置与授权

文件源管理器读取持久化状态，按 Provider 校验配置。提交配置、偏好、授权或重置时先构造新状态，再保存和发布。连接名称变更可保留 revision 与授权。根目录、OAuth 配置或凭据身份变化按基线规则推进 revision、回收旧驱动并失效目录状态。云盘默认目录绑定 `storage_id` 与 `account_id`，换号或断开时清除已失配记录。工厂重置检查所有连接的执行占用，恢复默认连接并清除偏好、会话、目录缓存与预览。

OAuth 开始时生成一次性会话，关联 `storage_id`、revision、PKCE verifier、回调地址和有效期。回调消费会话，完成 Token 交换与真实账号核验后再次检查连接版本、认证对象和提交资格，原子保存凭据。同一 Provider 的同一账号仅可绑定到一个连接。同账号刷新保留 revision，刷新明确被拒绝时清除失效授权，临时失败保留已有授权。两种 Provider 的客户端密钥能力、用户身份格式与刷新细节以各自的 `definition.py` 和 `auth.py` 为准。

### 目录读取与写入协调

| 内部模式 | 数据来源与缓存关系 |
| --- | --- |
| `cached` | 普通浏览。支持缓存且授权可用时，按连接、revision、规范位置及代次复用结果或在途读取。父位置仅在该模式作为提示。 |
| `refresh` | 手动刷新与未知结果后的目录核对。实时读取内容与目录关系，成功后协调缓存。 |
| `navigate` | 外部导航。实时读取目标及内容，允许复用有效祖先，来源为 `refresh: true, reuse_ancestors: true`。 |
| `verify` | 执行前复核。按真实目录位置实时取得完整直接子项，跳过浏览缓存、祖先和普通读取合并。 |

空列表与非空列表使用各自 TTL，容量按 LRU 管理，祖先索引随列表维护。请求方取消只结束自己的等待。最后一个等待者退出后，废弃读取不得发布或剔除新结果。在写入阶段绕开旧浏览缓存，原有列表可用于安全修补。结束时按已确认的资源、父目录和名称更新缓存。目录重命名、未知结果、位置缺失或中断按影响范围失效；发布或失效前检查 revision、代次和在途读取身份。

### 预览、批量执行与单项执行

```mermaid
flowchart TB
  Preview["预览请求"] --> Read["读取同目录源项及目标占用"]
  Read --> Rules["计算有序目标并按 Provider 校验"]
  Rules --> Snapshot["保存快照并按请求替换旧预览"]
  Snapshot --> Batch["批量占用与连接占用"]
  Batch --> Verify["再次读取完整目录并比较逐项预览"]
  Verify --> Consume["复核通过后消费快照"]
  Consume --> Dispatch["调度需改名的项目"]
  Single["单项请求"] --> Direct["取得连接占用后按 ID 写入"]
  Dispatch --> Outcomes["收集结果及核对未知写入"]
  Direct --> Outcomes
  Outcomes --> Finish["协调缓存、返回结果并释放占用"]
```

- **预览**。公开请求默认使用根位置，已知位置时从一份目录列表取得源项与冲突集合；内部缺少位置时可按 ID 读取元数据。按请求顺序生成规则上下文。名称互换、同批重复目标及其他目录项占用均按冲突语义处理，已有重名可原样保留。快照持有原请求、源项、逐项结果和 revision，默认有效期 10 分钟。替换成功后释放指定连接的旧预览，失败时保留旧预览；释放可重复调用。
- **批量**。复核复用评估规则并比较快照。无效快照、源消失、预览变化或连接冲突进入各自 API 错误分支。设待写项数为 `N`、Provider 单批上限为 `B`、并发上限为 `C`。`N=0` 时无写入，`N≤B` 时一批；`B<N≤2B` 且 `C≥2` 时均分两批，奇数时前批多取一项；其余按 `B` 切组，最多 `C` 组在途。进度随定案推进，结果按请求顺序返回，终态进度保留 10 分钟。
- **单项**。按连接 revision 和 `file_id` 使用 Provider 的直接改名，保留 `operation_id`，返回独立的 `RenameFile` 元数据形状。单项与批量互斥范围为同一连接，且单项不受规则数量或文本规则长度限制。
- **写后核对**。按[写入结果与取消约束](MIGRATION.md#业务与安全不变量)收集、确认及清理。直接响应与核对读取分别按 Provider 契约判断。更新浏览缓存需确认目标名称及可用位置。意外中断不能跳过已提交写入的收尾。

### Provider 与发布

| 基线实现 | 关键边界 |
| --- | --- |
| `local` | 按根相对路径标识项目，改名后 ID 随路径变化。列表先目录后文件，按名称折叠排序。链接可作为列表项和占用项，直接访问受限。默认执行批次为 20、并发 1，驱动内逐项改名。 |
| `onedrive` | Microsoft Graph 个人账号。保留真实 drive/item 身份、完整分页、保留名规则与返回错误码。Graph 读元数据批次上限 20、并发 3，写入批次上限 20、并发 2。 |
| `google_drive` | 保留 My Drive 目录和项目权限校验、真实根 ID、完整分页及 multipart 子项匹配。读元数据可按 100 项分批，执行写入上限 40、并发 2。单项使用直接 `PATCH`，目标冲突遵循 Google Drive 的实际响应。 |

云 Provider 的客户端及批处理共享请求预算规则，每份预算允许初次尝试及最多 3 次重试。同连接的读写共享冷却窗口，较晚到达的限流响应可以延长窗口。显式授权拒绝或限流按各自协议恢复，写入的传输错误、超时、服务端错误及无法解析的结果进入不确定分支。准确的重试条件与错误对应关系以各自 `client.py`、`driver.py` 和 `providers/shared/request_policy.py` 为准。

发布版在单进程内提供根路径 API、`/api` 与内嵌静态 WebUI（`-tags release` 通过 `internal/webui` 打包）。启动器探活端口与同目录实例后等待服务就绪并自动打开默认浏览器，关闭时先停止接收新请求，再完成已提交写入并释放资源。预览、进度、缓存和执行占用由当前进程持有。

## Go 目录与模块边界

下表路径相对于 `backend/`，目录随首个调用方建立。技术选型见[迁移决策](DECISIONS.md#go-技术栈)。

| Go 目录 | 职责与依赖 |
| --- | --- |
| `cmd/rename-studio/` | 进程入口、CLI 参数、系统信号（`Ctrl+C` / `SIGTERM`）控停、数据目录与发布模式判定，调用 `internal/app`。 |
| `cmd/package-release/` | 跨平台单二进制构建、ZIP 打包（含 Unix 可执行权限与 `.sha256`）及隔离冒烟验证入口。 |
| `internal/webui/` | `-tags release` 下通过 `//go:embed` 打包 `frontend/dist`，并在启动前校验 `index.html` 与资产引用完整。 |
| `internal/app/` | 显式装配各服务和 Provider、单实例探活复用、打开浏览器及优雅关闭收尾，协调跨服务操作如工厂重置。 |
| `internal/httpapi/` | 路由、HTTP DTO、按对象解码校验、错误响应、CORS、OAuth 回调 HTML、静态 WebUI 托管与实例标识头。通过实际用例接口调用业务层。 |
| `internal/config/`、`internal/statefile/` | 分别读取配置及实现 `storage` 所需的状态加载和替换接口。持久化结构和公开 DTO 独立编码。 |
| `internal/storage/` | 连接及偏好状态、Provider 定义与共享存储业务类型，拥有 revision、账号会话、驱动引用与执行占用。接受 Repository 与缓存失效边界，由装配层注入实现。 |
| `internal/provider/{cloud,local,onedrive,googledrive}/` | 各 Provider 实现，使用 `storage` 的业务类型。云端共用 HTTP 客户端、重试预算、限流冷却、OAuth 辅助与脱敏日志放在 `internal/provider/cloud/`；名称规则、文件系统操作、具体 OAuth 与远端协议留在对应包。公开标识继续使用 `google_drive`。 |
| `internal/directory/` | 目录模式、缓存、在途读取、祖先索引与写入协调。通过窄接口获取连接快照和 Provider 能力。 |
| `internal/rules/` | 规则定义、解析和有序变换，接收名称及规则上下文。可独立单测。 |
| `internal/rename/` | 预览、快照、进度、批量调度、单项及未知核对。依赖存储能力、目录和规则，通过结果观察协调缓存。 |
| `internal/fault/` | 稳定业务错误码、可公开诊断细节和内部错误链。HTTP 映射在 `httpapi`。 |
| `internal/folderpicker/` | Windows、macOS 原生目录选择的系统边界。会话版本校验和配置提交由应用用例与 `storage` 协调。 |

```mermaid
flowchart LR
  Cmd["cmd/rename-studio"] --> App["app 装配与生命周期"]
  App --> HTTP["httpapi"]
  App --> Provider["provider"]
  App --> State["statefile"]
  HTTP --> Rename["rename"]
  HTTP --> Storage["storage"]
  HTTP --> Directory["directory"]
  Rename --> Directory
  Rename --> Rules["rules"]
  Rename --> Storage
  Directory --> Storage
  Provider --> Storage
  State --> Storage
```

箭头表示主要包依赖。`storage` 声明使用的端口，具体 Provider、持久化及缓存实现由 `app` 装配，避免连接包反向导入。Provider 读取祖先通过目录服务传入的查找能力完成。API DTO、持久化结构与第三方报文在各自边界转换。

### 共享状态所有权

| 所有者 | 需要原子化的行为 |
| --- | --- |
| `storage` | 校验 revision、账号和占用，并在同一临界区保留写入资格。按旧状态构造并串行提交持久化变更，保存成功后更新版本及发布失效。OAuth 网络调用在锁外，提交时重新匹配连接及认证会话。驱动关闭须协调仍在使用的引用。 |
| `directory` | 读取占位、等待者计数、代次与发布检查共享同一同步边界。目录 I/O 在锁外。写入后的缓存修补或失效完成后再释放相应执行占用。 |
| `rename` | 快照与进度对外返回稳定副本。全局批量占用控制入场，未知核对和补组由同一调度状态协调。批量与单项执行在后台与调用方连接取消解耦并受有界写入超时约束；组异常或超时时停止派发并等待在途写入收尾，关闭前端页面不中断已提交的后端任务。 |
| `app` | 工厂重置与连接提交、预览发布协调，防止重置前的并发结果重新发布。关闭顺序为停止入场、收尾已提交操作、停止清理任务并关闭 Provider。 |
