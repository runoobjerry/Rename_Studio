# 系统架构

[文档索引](README.md) · [开发行为规范](../AGENTS.md) · [前端架构](frontend/ARCHITECTURE.md) · [后端架构](backend/ARCHITECTURE.md) · [扩展架构](browser-extensions/ARCHITECTURE.md) · [API](api/README.md)

章节：[系统地图](#系统地图) · [模块与状态归属](#模块与状态归属) · [业务与安全不变量](#业务与安全不变量) · [能力边界](#能力边界)

## 系统地图

Rename Studio 将文件浏览、规则组合、预览校验与真实改名分开：React 浏览器工作台负责交互与状态展示，Go 后端负责名称转换、校验、连接生命周期、写入调度和真实文件操作，Provider 封装本地文件系统或第三方云盘差异，浏览器扩展通过消息协议请求工作台导航。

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

各端代码地图、依赖边界与核心机制详见[后端架构](backend/ARCHITECTURE.md)、[前端架构](frontend/ARCHITECTURE.md)和[扩展架构](browser-extensions/ARCHITECTURE.md)；跨端接口与结果枚举见 [API 契约](api/README.md)。

## 模块与状态归属

| 端 / 模块 | 技术栈与入口 | 职责边界 |
| --- | --- | --- |
| 浏览器扩展 | WebExtensions（[扩展架构](browser-extensions/ARCHITECTURE.md)） | 识别云盘页面并通过消息协议请求工作台导航，不直接操作文件 |
| React 工作台 | React + TypeScript + MUI + TanStack Query + Zustand（[WorkspaceApp](../frontend/src/WorkspaceApp.tsx)） | 布局、导航、Hook 协调、排序筛选与错误展示；不重复实现后端规则或结果判定 |
| Go 后端服务 | Go 标准库 + `httpapi` / `storage` / `directory` / `rename` / `rules` / `provider`（[app.go](../backend/internal/app/app.go)） | HTTP 路由与编解码、连接与 OAuth 编排、目录缓存、规则计算、预览复核、写入调度、本地/云盘驱动与原子状态持久化 |

### 状态放在哪里

| 状态 | 所属位置 | 生命周期 |
| --- | --- | --- |
| 连接配置、凭据、应用偏好 | 后端 [`storage.Manager`](../backend/internal/storage/manager.go) + [`statefile.Repository`](../backend/internal/statefile/repository.go) | 原子保存至本地 `settings.json`，路径由[配置](../backend/internal/config/config.go)与启动参数决定 |
| 预览快照、执行进度、连接与资源占用、写入调度队列、目录缓存 | 后端进程内服务 | 单进程内共享，重启后清空；批量执行前实时复核源状态 |
| 服务端数据与查询缓存 | 前端 TanStack Query | 页面内存；隔离连接、revision 与目录上下文 |
| 选择、规则、最近修改记录、待核对信息 | 前端 [工作区 Store](../frontend/src/stores/workspace/createWorkspaceStore.ts) | 页面内存；不同状态有独立清理时机 |
| 当前连接与各连接最后成功位置 | 前端 [workspaceSession](../frontend/src/workspace/workspaceSession.ts) | 标签页 `sessionStorage`，绑定 revision 与账号；不保存凭据或执行结果 |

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

支持本地目录、OneDrive 个人版、Google Drive「我的云端硬盘」与百度网盘，规则能力由[规则 API](api/rules/index.md)定义；选中文件夹只重命名其自身，不递归修改内部文件。

开发模式由 Vite 代理 `/api` 至本地 Go 服务；发布模式将预构建前端内嵌为单一可执行文件，单进程同时提供静态页面、根路径 API 与 `/api`。进程内状态不支持多实例或外部负载均衡部署。环境搭建见[开发与发布](DEVELOPMENT.md#环境与开发启动)，发布边界与日志见[发布包启动与日志](LAUNCHER.md)及[发布流程](DEVELOPMENT.md#发布流程)。
