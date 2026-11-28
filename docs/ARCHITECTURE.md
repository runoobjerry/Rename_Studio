# 系统架构

[文档索引](README.md) · [前端架构](frontend/ARCHITECTURE.md) · [扩展架构](browser-extensions/ARCHITECTURE.md) · [Go 后端架构](migration/ARCHITECTURE.md)

[React 工作台](../frontend/src/WorkspaceApp.tsx)管理文件浏览、规则编辑和重命名交互，经[前端客户端](../frontend/src/api/client.ts)调用后端。浏览器扩展通过[浏览器消息](browser-extensions/ARCHITECTURE.md#消息与生命周期)请求工作台导航。Go 后端当前提供[健康检查](api/health/index.md)、[Provider 定义](api/providers/index.md)和[规则定义](api/rules/list.md)。下列业务流程按[迁移进度](migration/PROGRESS/index.md)分阶段接入。

## 后端基础设施

[进程入口](../backend/cmd/rename-studio/main.go)接收日志参数和系统信号。[应用装配](../backend/internal/app/app.go)读取配置，注册 Provider，在 `127.0.0.1:8000` 接收请求。根路径和 `/api` 共用同一个注册表。收到关闭信号后，服务停止接收新请求，给在途 HTTP 请求留出 10 秒，随后关闭日志文件并标记会话结束。

[HTTP 层](../backend/internal/httpapi/)负责请求 ID、CORS、JSON 编解码和状态映射。[业务错误](../backend/internal/fault/error.go)区分公开诊断与内部原因。意外错误返回 HTTP 500，响应携带可关联日志的请求 ID。请求日志只记录已注册的路由模板、受限的方法名、状态和耗时。Debug 模式附加请求 ID，发生 panic 时记录应用函数及行号。

[内置 Provider 元数据](../backend/internal/provider/builtin.json)同时供 Go 注册表和前端翻译检查使用。当前只接入能力查询。目录读取、OAuth 和重命名驱动随对应用例接入。

## 规则引擎

[规则注册表](../backend/internal/rules/registry.go)按[内置规则定义](../backend/internal/rules/builtin.json)的顺序注册规则，以内置定义响应 `GET /rules`；各规则使用强类型 Go 配置结构体执行严格 JSON 解码与校验，并通过单元测试保证与内置 Schema 一致。前端的翻译检查从该定义读取规则类型。

`DecodeSpecs` 校验规则列表及单条规则的外层字段。`Registry.Prepare` 按请求顺序解析启用规则，应用默认值并校验配置。`Chain.Apply` 接收有序的名称和目录标志，使用同一个选中项位置执行该项的全部规则。序列编号和自定义规则按这个位置取值。发生规则错误时整批返回错误。预览服务接入后负责提供名称和选中顺序，并检查候选名称和冲突。参见[规则契约](api/rules/index.md)和[规则验收](DEVELOPMENT.md#规则引擎验收)。

## 核心流程

- 目录浏览按连接和位置请求文件元数据。前端处理排序和选择，后端控制访问范围并确认文件身份。
- 批量预览接收有序文件列表与规则链，计算目标名并校验冲突。确认后提交 `preview_id`，写入前实时复核，过程中可查询进度。写入结果按项返回。见[批量执行契约](api/executions/execute.md)。
- 单项快速改名使用独立的请求和结果契约，共享同一连接的执行占用。见[单项执行契约](api/executions/single.md)。

## 业务与安全不变量

- 预览只读。批量执行需实时复核。写入结果不确定时按资源 ID 核对，仍未知时停止派发并等待已提交写入收尾。
- 连接 revision、账号身份和操作占用共同限定请求作用范围。目录缓存按连接及 revision 隔离，迟到的读取结果不得恢复已失效的数据。
- 本地写入必须限制在配置根目录内，保护目标文件并遵守符号链接与 Windows Junction 约束。云盘 ID 以 Provider 返回的原值为准。
- 保持本地监听范围、OAuth 校验和配置格式兼容。配置与凭据保存成功后才发布内存状态。令牌和密钥不得进入公开响应、日志或版本控制。
