# 阶段 06：目录服务与缓存

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#目录服务与缓存) · [Go 后端架构](../ARCHITECTURE.md#目录读取与写入协调) · [目录服务与缓存验收](../../DEVELOPMENT.md#目录服务与缓存验收)

- **日期**：2026-11-29
- **状态**：已通过用户验收并提交

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 共享元数据与祖先解析 | 在 [`internal/storage/files.go`](../../../backend/internal/storage/files.go) 补充 `ErrDirectoryMetadataConflict` 与 `NewDirectoryMetadataConflict`、`DirectoryHint.Breadcrumbs`、`DirectoryMetadata`、`ResolveAncestry`，以及 `CloneRenameFile`、`CloneFileItem`、`CloneDirectoryListing`、`ClonePtr`、`EqualPtr` 辅助函数（空目录 `Items` 规范化为非 nil 切片以输出 `[]`）。 |
| TLRU 目录缓存与变更范围 | 在 [`internal/directory/tlru.go`](../../../backend/internal/directory/tlru.go) 基于标准库 `container/heap` 与 `container/list` 实现同步 TLRU 淘汰存储（支持逐条目截止时间、先过期清理再 LRU 淘汰、同步移除回调，无后台协程）；在 [`internal/directory/cache.go`](../../../backend/internal/directory/cache.go) 实现 `Cache`（实现 `storage.CacheInvalidator`）、根 ID 别名解析、祖先反向索引、代数围栏、`InvalidateDirectory`、`ReconcileRefresh`、`FinishRename`、`InvalidateRename` 及父目录安全修补；在 [`internal/directory/scope.go`](../../../backend/internal/directory/scope.go) 实现并发安全的 `RenameCacheScope`。 |
| 目录服务与并发协调 | 在 [`internal/directory/service.go`](../../../backend/internal/directory/service.go) 实现 `Service`，通过窄接口 `StorageManager` 接入连接快照与驱动租约，支持 `cached`、`refresh`、`navigate`、`verify` 四种读取模式、同代次单飞合并、等待者引用计数与废弃取消、父目录提示与祖先查找（含截止时间继承与元数据冲突无提示重试）、以及 `WithWrite` 写入协调。`Cache.mu` 作为在途读取、等待者计数、写入标记、代数与缓存发布的统一同步边界，所有驱动 I/O 在锁外执行。 |
| HTTP 路由与应用装配 | 在 [`internal/httpapi/directory_handlers.go`](../../../backend/internal/httpapi/directory_handlers.go) 与 [`internal/httpapi/server.go`](../../../backend/internal/httpapi/server.go) 同时挂载根路径与 `/api` 下的 `POST /storages/{storage_id}/files/list`，按 `StorageListRequest` 契约校验 `location`、`refresh`、`reuse_ancestors`、`parent_location` 并路由读取模式；在 [`internal/app/app.go`](../../../backend/internal/app/app.go) 装配 `directory.Cache`（注入 `storage.Manager` 的 `CacheInvalidator`）与 `directory.Service`。 |
| 单元与并发测试 | 新增 [`internal/directory/cache_test.go`](../../../backend/internal/directory/cache_test.go)、[`internal/directory/service_test.go`](../../../backend/internal/directory/service_test.go) 与 [`internal/httpapi/directory_test.go`](../../../backend/internal/httpapi/directory_test.go)，更新 [`internal/httpapi/server_test.go`](../../../backend/internal/httpapi/server_test.go)。使用可控时钟、同步点与模拟云盘 Provider 覆盖全部基线测试场景、TLRU 过期优先淘汰、提示与祖先复用冲突重试、写入异常/panic 清理、高并发竞态压力测试及 HTTP 契约校验。 |
| 静态检查 | 对照固定基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 逐行核对 `directory_cache.py`、`directory_service.py`、`directory_metadata.py`、`api/storage_router.py`、`schemas/storage.py`、`test_directory_cache.py` 与 `test_directory_service.py`；核对 `Cache.mu` 与 `storage.Manager` 的无环锁顺序、全部 `httpapi.New` 调用方签名，并完成过度防御专项审查与精简（消除 `hintLocked` / `readLive` / `snapshot` 重复深拷贝、单临界区重复过期扫描与不可达索引自愈分支）；确认参考仓库 `Rename_Studio` 无任何改动。 |
| 运行验收 | 用户于 2026 年 11 月 29 日确认阶段 06 验收通过并批准提交。验收步骤见[目录服务与缓存验收](../../DEVELOPMENT.md#目录服务与缓存验收)；依赖真实云盘 ID 与完整分页的回归场景待 OneDrive 与 Google Drive Provider 接入后补验。 |
| 下游依赖 | 阶段 07 重命名预览与阶段 08 批量/单项执行可直接复用 `directory.Service`（`ModeCached` / `ModeVerify`、`ListSiblings`、`WithWrite`）及 `directory.RenameCacheScope`。 |
