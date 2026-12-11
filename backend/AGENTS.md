# Go 后端 Agent 指令

## 技能使用

- 优先级：**对话指令 > 本文件与根级 `AGENTS.md` > 上游 Go skill**。
- 单次任务最多按需加载 1–2 个与改动直接相关的 Go skill；简单修复、局部字段调整或注释改动不加载 skill。
- 按改动类型按需路由：
  - 代码风格：`golang-code-style`
  - 锁、并发调度、取消与超时：`golang-concurrency`、`golang-context`
  - 仅审查阶段或改动涉及路径、symlink、Junction、OAuth 或凭据边界：`golang-security`
  - 调整 linter 配置：`golang-lint`

## 实现约定

- 优先使用 Go 标准库与现有组件；服务显式装配，接口围绕实际调用方定义。遵守[后端架构禁止依赖](../docs/backend/ARCHITECTURE.md#禁止依赖)与统一端口边界（`storage.Driver`、`storage.TokenSource`、`storage.AuthService`），内置 Provider 沿用 `builtin.go` 与 `builtin.json` 显式注册，云盘复用 `provider/cloud` 并禁用自动重定向。
- 沿用 `internal/fault`，保留错误链与稳定错误码；错误仅处理或向上传播一次，不在中间层重复记录并继续返回。修改请求或持久化解码时，按各自契约核对缺失字段、`null`、空集合、默认值、未知字段和类型校验。
- 遵守 `storage.Manager` 的单向编排、四级锁序（`refreshMu` → `commitMu` → `mu` → `AuthService.mu`）、锁外 I/O 及「原子写入文件成功后再发布内存状态」边界，详情见[依赖与对象装配](../docs/backend/ARCHITECTURE.md#依赖与对象装配)。
- **反过度工程化**：不为单一实现提前抽接口；不引入 DI 框架、泛化工厂、无业务价值的转发层，或 `utils`/`helpers`/`common` 包；新增 `backend/go.mod` 直接依赖前必须先说明标准库为何不足并获用户确认。
- **局部简洁边界**：允许在当前包或文件内抽取职责单一的私有辅助函数以保持清晰，无需为此停下询问。

## 写入与缓存红线

- 预览只读；批量写前实时复核，单项遵守独立契约；写入结果未知时按文件 ID 核对且禁止盲目重放。流程与收尾机制见[预览与执行](../docs/backend/ARCHITECTURE.md#预览与执行)。
- 目录缓存仅用已确认元数据修补，其余按范围失效；保持在途读取的代次检查与缓存发布在同一同步边界，见[目录读取与缓存](../docs/backend/ARCHITECTURE.md#目录读取与缓存)。
- 本地写入禁止覆盖已有目标，路径受配置根目录约束且逐分量拒绝符号链接与 Windows Junction；云盘 ID 视为不透明资源身份，见[本地 Provider](../docs/backend/ARCHITECTURE.md#本地-provider)与[业务与安全不变量](../docs/ARCHITECTURE.md#业务与安全不变量)。

## 测试约定

- 使用 `testing`、`net/http/httptest`、`t.TempDir()`、可控时钟与同步点构造确定性测试；并发场景使用同步点触发竞争并配合 `-race` 验证。
- 本地文件操作测试覆盖路径边界、符号链接与 Windows Junction 拒绝、无覆盖改名、独立硬链接、仅大小写（及 macOS NFD/NFC）改名与写后核对失败；云盘测试使用虚构凭据与本地替身服务覆盖分页、限流冷却、请求预算、明确拒绝与未知核对。
- 涉及写入与状态变更的测试重点关注实时复核、连接与资源级互斥、多连接并发调度、明确失败与未知结果、部分结果、断连后收尾及目录缓存修补或失效。

## 按任务阅读

| 任务 | 阅读入口 |
| --- | --- |
| 调整包依赖、服务装配或连接状态 | [依赖与对象装配](../docs/backend/ARCHITECTURE.md#依赖与对象装配) |
| 修改 Provider、OAuth 或本地文件操作 | [Provider 组织](../docs/backend/ARCHITECTURE.md#provider-组织) |
| 修改预览、改名、写入调度或缓存 | [预览与执行](../docs/backend/ARCHITECTURE.md#预览与执行)、[目录读取与缓存](../docs/backend/ARCHITECTURE.md#目录读取与缓存)、[执行结果契约](../docs/api/executions/index.md#execution-outcomes) |
| 修改 HTTP 或跨端字段 | [API 契约](../docs/api/README.md)、[请求解码](internal/httpapi/request.go)、[前端类型](../frontend/src/types/index.ts)、[前端客户端](../frontend/src/api/client.ts) |
| 修改规则行为 | [规则 API](../docs/api/rules/index.md)，核对现有 Unicode、扩展名和兼容样本 |
| 定位后端测试或真实环境验收场景 | [后端测试与验收](../docs/backend/TEST.md) |

## 交付前自检

- 在不触发编译或测试的前提下，修改完成后自查 diff：
  1. 未破坏单向依赖、`storage.Driver` 契约、锁序（`refreshMu` → `commitMu` → `mu` → `AuthService.mu`）及缓存代次边界；
  2. 无多余接口、中间层或未经用户确认的新增直接依赖；
  3. 无针对内部不变量的冗余 `nil` 判断、静默 fallback 或盲目 retry；
  4. 命名与错误包装和所在包既有代码一致。
- 完成全部受影响调用方改动与上述自检后再交付，不在半成品状态停下等待确认。
