# 阶段 05：本地文件 Provider

[迁移进度](index.md) · [系统架构](../../ARCHITECTURE.md#本地-provider-与目录选择) · [Go 后端架构](../ARCHITECTURE.md#provider-与发布) · [本地 Provider 验收](../../DEVELOPMENT.md#本地-provider-与目录选择验收)

- **日期**：2026-11-29
- **状态**：已通过用户验收并提交

## 交付与证据

| 范围 | 交付与证据 |
| --- | --- |
| 统一驱动契约与共享名称规则 | 在 [`internal/storage/files.go`](../../../backend/internal/storage/files.go) 与 [`internal/storage/name.go`](../../../backend/internal/storage/name.go) 定义 `FileItem`、`RenameFile`、`DirectoryListing`、`DirectoryReadOptions`、`ExecutionLimits`、`RenameRequest`、`RenameOutcome`、统一 `Driver` 接口、`ValidatePortableName` 及 Unicode 完整大小写折叠 `CaseFold`；为 `UpdateRequest` 增加 `ExpectedRevision` 原子版本校验。 |
| 本地 Provider 驱动与平台原语 | 在 [`internal/provider/local/`](../../../backend/internal/provider/local/) 实现目录列表与排序（预计算 `CaseFold` 排序键）、单条与批量元数据读取、名称校验、单项及批量写入（默认批次 20、并发 1）。按「轻量、单机本地、用户自身权限运行」定位采用简洁的逐分量路径链接检查与平台无覆盖改名原语（不实施逐级句柄/fd 遍历防对抗性祖先替换）：Windows 使用 `GetFileAttributesEx`+重解析标签拒绝符号链接与 Junction、`NtQueryDirectoryFile`（64 KB 池化缓冲与 `FileFullDirectoryInformation`）批量枚举、`MoveFileExW(..., 0)` 无覆盖改名；macOS 使用 `Lstat` 逐分量检查、`getattrlistbulk` 批量枚举（不支持时回退至 `ReadDir`+`Fstatat`）及 `renamex_np(RENAME_EXCL)`（已核验同条目仅大小写或 APFS NFD/NFC 改名走 `rename`）；Linux 使用 `getdents`+`fstatat` 枚举与 `renameat2(RENAME_NOREPLACE)`。在 [`internal/provider/builtin.go`](../../../backend/internal/provider/builtin.go) 为 `local` 绑定 `DriverFactory`。 |
| 原生目录选择器与 HTTP 接口 | 在 [`internal/folderpicker/`](../../../backend/internal/folderpicker/) 实现 `Service` 与基于 `github.com/ncruces/zenity` 的跨平台原生目录选择器（纯 Go 无 CGO，统一处理 `zenity.ErrCanceled` 取消与 `zenity.ErrUnsupported` 不可用状态；Windows 在进程启动与弹窗阶段启用 Per-Monitor V2 HiDPI 感知并在独立 STA COM 线程调用弹窗）。在 [`internal/app/app.go`](../../../backend/internal/app/app.go) 与 [`internal/httpapi/`](../../../backend/internal/httpapi/) 同时挂载根路径与 `/api` 下的 `POST /local/folder-picker` 和 `POST /storages/{storage_id}/local/pick`。 |
| 单元与接口测试 | 新增 [`internal/storage/name_test.go`](../../../backend/internal/storage/name_test.go)、[`internal/provider/local/driver_test.go`](../../../backend/internal/provider/local/driver_test.go)、[`driver_windows_test.go`](../../../backend/internal/provider/local/driver_windows_test.go)、[`driver_unix_test.go`](../../../backend/internal/provider/local/driver_unix_test.go)、[`internal/folderpicker/service_test.go`](../../../backend/internal/folderpicker/service_test.go)，并扩展 [`internal/provider/builtin_test.go`](../../../backend/internal/provider/builtin_test.go) 与 [`internal/httpapi/storage_test.go`](../../../backend/internal/httpapi/storage_test.go)。覆盖排序、越界、保留名、符号链接、Windows Junction、Windows 文件占用、Unix 权限错误、无覆盖、硬链接冲突、仅大小写改名、OS 错误分类、写后未知恢复及目录选择并发校验。 |
| 静态检查 | 对照固定基线 `e3cffab2054219c19fdf1cea7cf5a0191e6a505e` 核对 `providers/base.py`、`providers/local/{definition,driver}.py`、`providers/shared/name_validation.py`、`services/storage/local_folder_picker.py`、`api/storage_router.py`、`test_local_provider.py` 与 `test_storage_connections.py`。核对 `golang.org/x/sys` 缓存源码中的 Windows/Darwin/Linux 结构体字段、常量与系统调用签名、构建标签互斥性，并完成过度防御专项审查与轻量化简化；确认参考仓库 `Rename_Studio` 无任何改动。 |
| 运行验收 | 用户于 2026 年 11 月 29 日确认阶段 05 验收通过并批准提交。验收步骤见[本地 Provider 与目录选择验收](../../DEVELOPMENT.md#本地-provider-与目录选择验收)。 |
| 下游依赖 | 阶段 06 目录读取与缓存服务可直接通过 `storage.Manager.AcquireDriver` 调用统一 `storage.Driver` 接口读取本地目录，并复用 `DirectoryListing`、`DirectoryReadOptions` 与 `FileItem` 类型。 |

## M1 后续调整

本地配置校验和驱动构造移至 [本地 Provider 定义](../../../backend/internal/provider/local/definition.go)。共享 `storage.Driver` 移除 `ListDirectory`、`Rename` 和 `ValidateName`。目录读取、单项与批量改名及元数据核对接口继续供后续云盘迁移使用。

静态核对了共享接口的调用点、本地配置校验与工厂迁移前后的行为，以及现有集成测试对 `RenameSingle` 返回 ID 的断言。

本地目录枚举随后改用 Go 标准库。静态核对了 Go 1.26 的目录读取实现、Windows 重解析标签分类及 Unix 相对目录文件描述符的元数据读取。现有大目录测试改为逐项检查返回值与顺序。用户已于 2026 年 11 月 29 日确认上述 M1 后续调整测试与验收通过。

## Windows 目录选择器简化

Windows 目录选择器改为在锁定的 OS 线程同步打开弹窗，完成线程资源清理后返回。常规 Win32 调用移除重复的符号查找，保留 DPI API 的版本检查及回退。现有窗口测试在同一 OS 线程创建和销毁窗口。

静态核对了清理顺序、Win32 调用及前台激活顺序。Go 测试与 Windows 桌面实测待用户执行，步骤见[本地 Provider 与目录选择验收](../../DEVELOPMENT.md#本地-provider-与目录选择验收)。
