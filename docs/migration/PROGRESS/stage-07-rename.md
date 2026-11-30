# 阶段 07：重命名业务服务

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#重命名业务服务) · [Go 后端架构](../ARCHITECTURE.md#预览批量执行与单项执行) · [重命名业务服务与前后端集成验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)

- **日期**：2026-11-29
- **状态**：已通过用户验收并提交

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 预览快照与评估服务 | 新增 [`internal/rename/types.go`](../../../backend/internal/rename/types.go)、[`internal/rename/store.go`](../../../backend/internal/rename/store.go) 与 [`internal/rename/preview.go`](../../../backend/internal/rename/preview.go)。`PreviewStore` 提供 10 分钟默认 TTL、惰性过期清理、按连接隔离的幂等释放、深拷贝副本，以及 `Epoch` / `SaveIfEpoch` 重置代数围栏，防止并发工厂重置前的预览结果回写。`PreviewService` 实现只读评估、重复 ID 与目录缺失检查、已知位置单次目录列表复用、未知位置批量元数据读取、规则引擎与 `target_name` 分流、Provider 名称校验、权限覆盖及全部同级冲突检查。 |
| 写后核对与批量执行调度 | 新增 [`internal/rename/outcome.go`](../../../backend/internal/rename/outcome.go) 与 [`internal/rename/execute.go`](../../../backend/internal/rename/execute.go)。实现 `resolveOutcome` 按资源 ID 核对不确定写入（禁止重放）、按 `actual_name` 区分 `renamed` / `failed` / `unknown`；`ExecuteService` 提供进程级串行批量入场信号量（支持等待取消）、10 分钟终态进度保留、写前 `ModeVerify` 实时复核（失败附加 `execution_started: false` 并失效父目录缓存）、复核后消费快照、按 `B` / `C` 规则切分批次（`B < N ≤ 2B` 且 `C ≥ 2` 均分两批）、最大 `C` 组并发派发、未知写入进入核对前暂停补组、按组序号收集、未解未知后停发并标记 `RENAME_NOT_ATTEMPTED`，以及在调用方取消或组异常时用独立有界上下文收尾全部在途写入后再释放连接占用与刷新缓存。 |
| 单项直接执行与目录作用域 | 新增 [`internal/rename/single.go`](../../../backend/internal/rename/single.go) 并在 [`internal/directory/scope.go`](../../../backend/internal/directory/scope.go) 补充 `RenameCacheScope.MarkStaleParent`。`SingleRenameService` 共享 `storage.Manager.AcquireExecution` 连接互斥，跳过目录列表与预览消费，按 `file_id` 直接调用 `Driver.RenameSingle`，强制目标名确认并在取消时等待已启动写入及缓存收尾后释放占用。 |
| HTTP 路由与应用生命周期 | 新增 [`internal/httpapi/rename_handlers.go`](../../../backend/internal/httpapi/rename_handlers.go)，扩展 [`internal/httpapi/request.go`](../../../backend/internal/httpapi/request.go)（字符串列表、严格整数与 UUID 校验）与 [`internal/httpapi/server.go`](../../../backend/internal/httpapi/server.go)，在根路径与 `/api` 同时挂载 `POST /storages/{storage_id}/rename/preview`、`DELETE /storages/{storage_id}/rename/previews/{preview_id}`、`POST /rename/execute`、`GET /rename/progress/{preview_id}` 和 `POST /storages/{storage_id}/rename/single/execute`。在 [`internal/app/app.go`](../../../backend/internal/app/app.go) 装配重命名服务，将 `PreviewStore.Clear` 接入 `storage.Manager` 的 `OnReset` 回调，并在关闭流程中先等待已提交重命名收尾再关闭驱动与日志。 |
| 单元、并发与契约测试 | 新增 [`internal/rename/preview_test.go`](../../../backend/internal/rename/preview_test.go)、[`internal/rename/execute_test.go`](../../../backend/internal/rename/execute_test.go)、[`internal/rename/single_test.go`](../../../backend/internal/rename/single_test.go) 与 [`internal/httpapi/rename_test.go`](../../../backend/internal/httpapi/rename_test.go)，并更新 [`internal/httpapi/server_test.go`](../../../backend/internal/httpapi/server_test.go) 与 [`internal/httpapi/directory_test.go`](../../../backend/internal/httpapi/directory_test.go)。使用可控时钟、确定性逻辑分组闸门与模拟云盘驱动覆盖全部基线测试场景、并发竞态、未知暂停补组、取消/异常收尾、缓存修补与失效、工厂重置清快照及 HTTP 契约。 |
| 静态检查 | 对照固定基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 逐行核对 `preview_store.py`、`preview_service.py`、`write_outcome.py`、`batch_execute_service.py`、`single_rename_service.py`、`schemas/rename*.py`、`api/{router,storage_router}.py` 与 5 份基线测试文件；逐文件核对导入、窄接口签名、锁顺序无环（`batchSem` → 叶子锁与 `Cache.mu`、`Manager.mu` 分离）、Go 协程竞态确定性及前端 `frontend/src/api/client.ts` 与 `types/index.ts` 的全部本地重命名契约；完成过度防御专项审查并精简 6 处冗余深拷贝、不可达死分支、非 `*fault.Error` 降级兜底与可简化控制流；确认参考仓库 `Rename_Studio` 未修改。 |
| 运行验收 | 用户于 2026 年 11 月 29 日确认阶段 07 验收通过并批准提交，达成里程碑 M1（Go 版本实现本地文件完整重命名业务闭环，完成与现有 React 前端的首次完整集成测试）。验收步骤见[重命名业务服务与前后端集成验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)；依赖真实云盘 ID、分页及限流的回归场景待 OneDrive 与 Google Drive Provider 接入后补验。 |
| 下游依赖 | 阶段 07 验收通过后，本地文件源全链路（浏览、目录选择、规则配置、预览、批量执行、进度轮询、单项快速改名、偏好与工厂重置）已完整可用；后续可并行推进 OneDrive 与 Google Drive Provider 及 OAuth 迁移。 |

## JSON 解析维护

HTTP 请求与规则配置通过 [`internal/jsonvalue`](../../../backend/internal/jsonvalue/scalar.go) 共用字符串、布尔值、`null` 和严格整数的解析逻辑。各入口继续处理字段是否提交、数值范围和错误诊断。已静态核对调用点及整数溢出分支，补充单项 `revision` 和序列化规则的回归用例。Go 测试和 `go vet` 待用户在 [Go 后端验收](../../DEVELOPMENT.md#go-后端) 中执行。

HTTP 校验文案使用 JSON 对象、位置字段 `kind` 和 UUID 字符串来描述输入要求。静态核对确认校验分支、HTTP 状态、错误类型和字段位置沿用现有契约。已补充错误响应测试用例，待运行验证。

## M1 后续调整

简化重命名服务模块执行流程，使关闭前端页面后后端改名任务继续正常进行（暂不实现提醒机制）：

- [`ExecuteService`](../../../backend/internal/rename/execute.go) 与 [`SingleRenameService`](../../../backend/internal/rename/single.go) 在 `Execute` 入口通过 `activeWG` 与 `context.WithoutCancel` 将任务生命周期与调用方断开信号分离：调用方断开时立即返回 `ctx.Err()`，后台继续完成排队等待、复核、全部分组或单项写入、未知核对及目录缓存修补，并移除 `renameInBatches` 与 `SingleRenameService` 中围绕客户端中断的冗余取消分支。
- [`httpapi.Server`](../../../backend/internal/httpapi/server.go) 在客户端断开导致 `context.Canceled` 时返回状态 `499` 并跳过内部错误 500 编码与 `ERROR [API]` 日志。
- 更新 [`internal/rename/execute_test.go`](../../../backend/internal/rename/execute_test.go)、[`internal/rename/single_test.go`](../../../backend/internal/rename/single_test.go) 与 [`internal/httpapi/rename_test.go`](../../../backend/internal/httpapi/rename_test.go)，覆盖调用方取消/HTTP 断连后后台继续完成批量与单项重命名、维持 `STORAGE_BUSY` 互斥、完成进度推进及修补目录缓存。用户已于 2026 年 11 月 29 日确认测试通过并批准提交。

## 多连接重命名并发

单项和多文件改名共用进程内写入调度器。同一 Provider 的连接共用并发额度和最小发出间隔，OneDrive 与 Google Drive 逐文件写入。运行机制和配置见[重命名业务服务](../../ARCHITECTURE.md#重命名业务服务)及 [Provider 写入配置](../../DEVELOPMENT.md#provider-写入配置)。设计参考了 rclone 的并发与限频配置，以及 OpenList 的 worker 配置。[rclone 文档](https://rclone.org/docs/#max-connections-int) · [OpenList 文档](https://doc.oplist.org/configuration/configuration#tasks)

用户于 2026 年 11 月 30 日确认当前 Go 工作区的新并发模块测试已完成并批准提交。具体命令、平台和云盘场景未逐项报告。验收入口见[重命名业务服务与前后端集成验收](../../DEVELOPMENT.md#重命名业务服务与前后端集成验收)。
