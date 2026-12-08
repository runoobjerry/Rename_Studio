# 系统架构

[文档索引](README.md) · [开发行为规范](../AGENTS.md) · [前端架构](frontend/ARCHITECTURE.md) · [后端架构](backend/ARCHITECTURE.md) · [扩展架构](browser-extensions/ARCHITECTURE.md) · [API](api/README.md)

章节：[系统地图](#系统地图) · [模块与依赖](#模块与依赖) · [核心流程](#核心流程) · [业务与安全不变量](#业务与安全不变量) · [能力边界](#能力边界)

## 系统地图

Rename Studio 将文件浏览、规则组合、预览校验与真实改名分开。浏览器负责交互与状态展示；Go 后端负责名称转换、校验、连接生命周期、写入调度和真实文件操作；Provider 封装本地文件系统或第三方云盘差异。

```mermaid
flowchart LR
  Extension[浏览器扩展] -->|消息协议| UI[React 工作台]
  UI -->|HTTP API| API[httpapi 路由与编解码]
  API --> Services[目录与重命名业务服务]
  Services --> Rules[rules 规则引擎]
  Services --> Storage[storage.Manager 与目录缓存]
  Storage --> Repo[statefile 原子状态文件]
  Storage --> Drivers[storage.Driver / Provider]
  Drivers --> Local[本地文件系统]
  Drivers --> Cloud[OneDrive / Google Drive / 百度网盘 API]
```

图展示主要业务调用，服务显式装配与 Provider 组织见[后端架构](backend/ARCHITECTURE.md#依赖与对象装配)。扩展消息仅请求工作台导航，详见[扩展架构](browser-extensions/ARCHITECTURE.md)。

## 模块与依赖

| 模块 / 代码入口 | 负责 | 边界 |
| --- | --- | --- |
| [前端工作台](../frontend/src/WorkspaceApp.tsx) | 布局、导航与 Hook 协调 | 不重复实现后端重命名规则或结果判定 |
| [`internal/httpapi`](../backend/internal/httpapi) | HTTP 路由、请求解码与校验、CORS、错误映射、OAuth 回调与静态 WebUI 托管 | 不承载核心业务算法 |
| [`internal/storage`](../backend/internal/storage)、[`internal/directory`](../backend/internal/directory)、[`internal/rename`](../backend/internal/rename)、[`internal/folderpicker`](../backend/internal/folderpicker) | 连接、授权、目录缓存、预览、批量/单项执行、写入调度与原生目录选择 | 跨 Provider 依赖统一接口，不在核心业务中按服务商复制分支 |
| [`internal/rules`](../backend/internal/rules) | 按规则顺序转换文件名并校验规则配置 | 不访问文件系统或云盘；顺序由输入决定 |
| [`internal/provider`](../backend/internal/provider) | 本地与云盘配置校验、认证、目录读取、名称约束与写入实现 | 不实现重命名规则，不向 UI 泄露供应商细节来决定业务状态 |
| [`internal/statefile`](../backend/internal/statefile)、[`internal/config`](../backend/internal/config) | 状态文件原子加载保存与运行配置解析 | 不承担业务决策 |
| [`cmd/rename-studio`](../backend/cmd/rename-studio)、[`internal/app`](../backend/internal/app)、[`internal/webui`](../backend/internal/webui) | 服务显式装配、单实例探活、内嵌静态资源与安全退出 | 发布版为单二进制单进程，开发版配合 Vite 代理运行 |

前端与后端通过 [HTTP 契约](api/README.md)协作；扩展与本体通过浏览器消息协作，模块边界和消息语义见[扩展架构](browser-extensions/ARCHITECTURE.md)，精确载荷由双方类型与校验器维护。HTTP 字段、错误码和结果枚举见 API 文档。

### 状态放在哪里

| 状态 | 所属位置 | 生命周期 |
| --- | --- | --- |
| 连接配置、凭据、应用偏好 | 后端 [`storage.Manager`](../backend/internal/storage/manager.go) + [`statefile.Repository`](../backend/internal/statefile/repository.go) | 原子保存至本地 `settings.json`，路径由[配置](../backend/internal/config/config.go)与启动参数决定 |
| 预览快照、执行进度、连接与资源占用、写入调度队列、目录缓存 | 后端进程内服务 | 单进程内共享，重启后清空；批量执行前实时复核源状态 |
| 服务端数据与查询缓存 | 前端 TanStack Query | 页面内存；隔离连接、revision 与目录上下文 |
| 选择、规则、最近修改记录、待核对信息 | 前端 [Zustand Store](../frontend/src/stores/useRenameStore.ts) 与工作流 Hook | 页面内存；不同状态有独立清理时机 |
| 当前连接与各连接最后成功位置 | 前端 [workspaceSession](../frontend/src/workspace/workspaceSession.ts) | 标签页 `sessionStorage`，绑定 revision 与账号；不保存凭据或执行结果 |

## 核心流程

### 浏览目录

工作台读取 Provider 能力、连接与授权状态，恢复有效位置后查询目录。后端通过目录服务与驱动返回规范位置、完整直接子项及面包屑；云盘分页由驱动聚合，前端处理排序、筛选与虚拟化。[目录 API](api/directories/list.md) 定义刷新参数，[后端目录读取与缓存](backend/ARCHITECTURE.md#目录读取与缓存)说明缓存与代次边界。

### 批量预览与执行

1. 前端从完整目录中取得当前有效选择，按当前排序发送有序文件 ID 与规则链。
2. `PreviewService` 读取源项与同目录项，调用规则引擎计算目标名，校验可改名能力、名称合法性与冲突，保存绑定连接 revision 的快照；预览不修改真实文件。
3. 用户确认后，前端提交服务端签发的 `preview_id`。`ExecuteService` 取得连接与资源级占用后以 `ModeVerify` 实时读取完整目录并重新评估，与快照逐项比对；复核失败时标记尚未开始写入。
4. 复核通过后消费快照，经按 Provider 共享的写入调度器并发改名并收集逐项结果；成功项保留，不自动回滚。请求进入执行服务后脱离前端 HTTP 连接取消，后端会继续完成已接受的任务与缓存更新。前端合并确认的文件身份并展示结果，进度查询只读。

契约见[创建预览](api/previews/create.md)、[执行预览](api/executions/execute.md)和[执行结果](api/executions/index.md#execution-outcomes)。

### 单项快速改名

唯一选中项通过 Dialog 提交文件身份、原名、完整目标名、位置与 revision。`SingleRenameService` 共用连接与资源级占用及写入调度器，按文件 ID 直接调用驱动；不创建批量预览、不复用批量复核，也不读取整个目录或比对原名。具体检查由请求校验、统一服务与驱动按[单项契约](api/executions/single.md)负责。提交会使已有批量预览失效。

### 不确定写入的核对

写入响应不确定时，后端暂停该执行的待发写入，优先按文件 ID 读取元数据核对目标名，不重放写请求；仍无法确认则保留 `unknown` 结果，停止派发后续待写项，并等待已发出写入与缓存收尾。前端将待核对信息与选择、预览分开保存，切换目录时继续保留保护；回到原连接、原目录并强制刷新成功后才解除前端门控，不重放旧请求。刷新整个浏览器页面会清空前端内存记录，刷新后应回到原目录核对真实文件。

## 业务与安全不变量

- 预览不修改真实文件；批量执行必须在写入前实时复核源状态、规则结果、合法性与冲突。
- 单项与批量遵守各自契约，分别管理预览与执行状态；单项的原名字段用于展示与记录上下文，服务端按 ID 直接执行。
- 结果区分成功、失败、部分完成与未知；逐项状态和汇总依据[执行 API](api/executions/index.md#execution-outcomes)，不从消息文本、进度完成或显示名称推断。
- 未知写入不推断成功、不盲目重试；按 ID 核对、写入收尾与连接/资源级互斥保护不可绕过。
- 连接配置、revision、账号身份和执行占用共同约束操作范围；旧连接、旧账号和迟到响应不得污染当前工作区或目录缓存。
- 文件 ID 是资源身份，`StorageLocation` 是位置对象，显示路径仅作浏览与展示上下文；本地改名后 ID 随路径变化，云盘 ID 不得当作路径解析。本地操作限制在配置根目录内，拒绝符号链接与 Windows Junction，且不得覆盖已有目标。见[位置](api/common/locations.md)与[文件元数据](api/common/files.md)。
- 保持本地监听范围、OAuth 回调校验与配置格式兼容。配置与凭据原子保存成功后才发布内存状态；访问令牌、刷新令牌与密钥不得进入日志、公开响应、测试样本或发布包。
- API 字段、错误码和结构化结果是跨端契约，变更时同步调用方、类型、测试和对应主题文档。

## 能力边界

支持本地目录、OneDrive 个人版、Google Drive「我的云端硬盘」与百度网盘，规则能力由[规则 API](api/rules/index.md) 定义。选中文件夹只重命名其自身，不递归修改内部文件。当前不提供持久化改名历史、撤销/重做、规则集 UI 或页面关闭后的任务结果提醒。

开发模式由 Vite 代理 `/api` 至本地 Go 服务；发布模式将预构建前端内嵌为单一可执行文件，单进程同时提供静态页面、根路径 API 与 `/api`。进程内状态不支持多实例或外部负载均衡部署。环境搭建见[开发与发布](DEVELOPMENT.md#环境与开发启动)，发布边界与日志见[发布包启动与日志](LAUNCHER.md)及[发布流程](DEVELOPMENT.md#发布流程)。
