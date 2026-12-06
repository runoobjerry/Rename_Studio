# Go 后端 Agent 指令

适用于 `backend/` 及其子目录。运行、Git 和文档维护权限见 [根级 AGENTS.md](../AGENTS.md)。

## 技能使用

- 编写和审查 go 代码时按需使用仓库中的 golang skill ，优先遵守对话指令。

## 实现约定

- 优先使用标准库与现有组件。服务显式装配，接口围绕实际调用方定义。核心通过 `storage.Driver`、`storage.TokenSource` 和 `storage.AuthService` 使用存储、令牌与授权能力，服务商差异留在对应 Provider。内置 Provider 沿用 `builtin.go` 和 `builtin.json` 的显式注册。云盘复用 `provider/cloud` 的 HTTP、OAuth 协议客户端、请求预算和连接级限流冷却，保持禁用自动重定向。
- 沿用 `internal/fault`，保留错误链与稳定错误码。改请求或持久化解码时，按各自契约核对缺失字段、`null`、空集合、默认值、未知字段和类型校验。日志、公开响应和测试样本不得包含真实令牌、密钥或授权码。
- 授权与刷新保持单向调用：会话、去重、落盘与令牌刷新由 `storage.Manager` 编排，`AuthService` 仅负责协议交互与内存令牌缓存，不得反调 `storage.Manager`。加锁顺序固定为 `refreshMu` → `commitMu` → `mu` → `AuthService.mu`；持久化、路径检查、网络请求和驱动关闭在 `mu` 外执行。配置与凭据原子保存成功后再发布内存状态，保留同账号令牌轮换与换号的不同语义。

## 写入与缓存

- 预览保持只读。批量写入前实时复核，单项遵守独立契约。两条写入路径均校验连接 revision，并共用资源级占用与 Provider 写入调度。执行服务接收任务后，由服务负责写入和缓存收尾，客户端断开不打断收尾。停机时关闭新任务准入，已发出的写入和缓存处理结束后再释放占用。
- 写入结果不确定时暂停该次执行的新写入，按文件 ID 核对真实状态，禁止盲目重放。核对仍未知时停止后续派发。目录缓存只用已确认的元数据修补，其余按影响范围失效。保持在途读取的代次检查与缓存发布在同一同步边界，阻止迟到响应恢复已失效的数据。
- 本地写入须防止覆盖已有目标。路径解析受配置根目录约束，逐分量拒绝符号链接和 Windows Junction。修改本地改名时，核对各平台及文件系统回退分支的覆盖保护和竞态边界。按契约处理 `StorageLocation`，将云盘 ID 视为不透明的资源身份，显示路径只用于浏览和展示。

## 按任务阅读

| 任务 | 阅读入口 |
| --- | --- |
| 调整包依赖、服务装配或连接状态 | [依赖与对象装配](../docs/backend/ARCHITECTURE.md#依赖与对象装配) |
| 修改 Provider、OAuth 或本地文件操作 | [Provider 组织](../docs/backend/ARCHITECTURE.md#provider-组织) |
| 修改预览、改名、写入调度或缓存 | [预览与执行](../docs/backend/ARCHITECTURE.md#预览与执行)、[目录读取与缓存](../docs/backend/ARCHITECTURE.md#目录读取与缓存)、[执行结果契约](../docs/api/executions/index.md#execution-outcomes) |
| 修改 HTTP 或跨端字段 | [API 契约](../docs/api/README.md)、[请求解码](internal/httpapi/request.go)、[前端类型](../frontend/src/types/index.ts)、[前端客户端](../frontend/src/api/client.ts) |
| 修改规则行为 | [规则 API](../docs/api/rules/index.md)、[后端测试定位](../docs/backend/TEST.md#测试定位与验证)，核对现有 Unicode、扩展名和兼容样本 |

按受影响行为选取回归场景，优先复用临时目录、`httptest` 和可控同步点。并发、真实云盘和平台文件操作的验收场景见 [后端测试与验收](../docs/backend/TEST.md)。
