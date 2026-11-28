# 阶段 04：Storage 管理与持久化

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#存储管理与持久化) · [Go 后端架构](../ARCHITECTURE.md#共享状态所有权) · [存储管理验收](../../DEVELOPMENT.md#存储管理与持久化验收)

- **日期**：2026-11-28 – 2026-11-29
- **状态**：已通过用户验收并提交

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 持久化仓储 | 在 [`internal/statefile`](../../../backend/internal/statefile/) 实现兼容 Python 基线 `schema_version: 3` 的 JSON 仓储。读取时严格校验顶层字段、偏好、位置、连接键一致性和凭据类型，保留连接顺序，损坏文件返回 `PROVIDER_ERROR` 且不改写原文件；写入时采用同目录临时文件、`Sync`、`0600` 权限设置与原子替换（Windows 使用 `MoveFileExW` + `MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH`，Unix/macOS 使用 `os.Rename`），失败时清理临时文件。 |
| 存储管理与并发安全 | 在 [`internal/storage`](../../../backend/internal/storage/) 实现 `Location`、偏好与连接模型、可扩展 `Registry`、`Manager`、`ExecutionGuard` 与 `DriverLease`。采用 `commitMu` 串行化持久化提交、读写锁 `mu` 保护内存态、提交占位与 `commitDone` 通道协调 `AcquireExecution`，确保磁盘保存、配置校验和驱动关闭均在 `mu` 外执行，持久化成功后再发布内存状态；驱动通过引用计数租约延迟关闭；OAuth 回调以单调 `authID` 防止旧配置覆盖新连接，区分用户态变更（要求非忙碌）与执行期令牌刷新。 |
| 内置 Provider 与应用装配 | [`internal/provider/builtin.go`](../../../backend/internal/provider/builtin.go) 为 `local`、`onedrive`、`google_drive` 接入配置校验与能力声明（`CacheDirectories`、`AcceptsClientSecret`）。[`internal/app/app.go`](../../../backend/internal/app/app.go) 在启动时引导状态文件并装配 `storage.Manager`，关闭时在 HTTP 排空后关闭已创建的驱动。 |
| HTTP 接口与校验 | [`internal/httpapi`](../../../backend/internal/httpapi/) 在根路径与 `/api` 同步挂载 `GET/POST /storages`、`GET/PUT/DELETE /storages/{storage_id}`、`GET/PATCH /app-settings` 和 `POST /app-settings/factory-reset`。保持 `201`、`204`、空数组、显式 `null` 与严格字段校验，连接和偏好校验错误仅输出 `type`、`loc`、`msg`，不回显密钥或敏感字段。 |
| 静态检查 | 对照固定基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 核对 `storage_repository.py`、`schemas/storage.py`、`storage_manager.py`、`app_settings.py`、`dependencies.py`、`providers/*/definition.py`、API 契约与 `test_storage_connections.py`。核对 Go 包依赖方向、Windows `os.Chmod` 兼容性、锁顺序与导入完整性；未执行编译、测试或运行命令。 |
| 运行验收 | 用户于 2026 年 11 月 29 日确认阶段 04 验收通过并批准提交。验收步骤见[存储管理与持久化验收](../../DEVELOPMENT.md#存储管理与持久化验收)。内置 Provider 的实际文件系统/云盘驱动与 OAuth HTTP 协议随后续阶段接入。 |
| 下游依赖 | 阶段 05 本地 Provider、目录缓存服务、预览与执行服务可直接复用 `storage.Manager` 的 `Record`、`Revision`、`AcquireDriver`、`AcquireExecution`、`CacheInvalidator` 与 `OnReset` 边界。 |
