# 后端测试与验收

## 测试定位与验证

| 修改范围 | 测试入口 |
| --- | --- |
| HTTP 路由、CORS、错误编码、静态资源与实例头 | [`httpapi/server_test.go`](../../backend/internal/httpapi/server_test.go)、[`webui/check_test.go`](../../backend/internal/webui/check_test.go) |
| 存储连接、设置、授权、目录与重命名 HTTP 契约 | [`httpapi/storage_test.go`](../../backend/internal/httpapi/storage_test.go)、[`auth_test.go`](../../backend/internal/httpapi/auth_test.go)、[`directory_test.go`](../../backend/internal/httpapi/directory_test.go)、[`rename_test.go`](../../backend/internal/httpapi/rename_test.go) |
| 配置读取、`.env` / `config.toml` 与日志会话 | [`config/config_test.go`](../../backend/internal/config/config_test.go)、[`logging/session_test.go`](../../backend/internal/logging/session_test.go) |
| 状态文件原子读写、连接生命周期、revision、名称规范与注册表 | [`statefile/repository_test.go`](../../backend/internal/statefile/repository_test.go)、[`storage/storage_test.go`](../../backend/internal/storage/storage_test.go)、[`name_test.go`](../../backend/internal/storage/name_test.go)、[`registry_test.go`](../../backend/internal/storage/registry_test.go)、[`provider/builtin_test.go`](../../backend/internal/provider/builtin_test.go) |
| 目录读取模式、TLRU 缓存、并发合并与写后协调 | [`directory/cache_test.go`](../../backend/internal/directory/cache_test.go)、[`directory/service_test.go`](../../backend/internal/directory/service_test.go) |
| 规则配置校验、Unicode 行为与兼容样本 | [`rules/rules_test.go`](../../backend/internal/rules/rules_test.go)、[`rules_blackbox_test.go`](../../backend/internal/rules/rules_blackbox_test.go)、[`testdata/compatibility.json`](../../backend/internal/rules/testdata/compatibility.json) |
| 预览、批量复核与部分/未知结果、单项执行与写入调度器 | [`rename/preview_test.go`](../../backend/internal/rename/preview_test.go)、[`execute_test.go`](../../backend/internal/rename/execute_test.go)、[`single_test.go`](../../backend/internal/rename/single_test.go)、[`scheduler/scheduler_test.go`](../../backend/internal/rename/scheduler/scheduler_test.go) |
| 本地 Provider、跨平台文件原语与原生目录选择 | [`provider/local/driver_test.go`](../../backend/internal/provider/local/driver_test.go)、[`driver_windows_test.go`](../../backend/internal/provider/local/driver_windows_test.go)、[`driver_unix_test.go`](../../backend/internal/provider/local/driver_unix_test.go)、[`folderpicker/service_test.go`](../../backend/internal/folderpicker/service_test.go)、[`dpi_windows_test.go`](../../backend/internal/folderpicker/dpi_windows_test.go) |
| 云盘共享请求策略、OneDrive 与 Google Drive 驱动及认证 | [`provider/cloud/cloud_test.go`](../../backend/internal/provider/cloud/cloud_test.go)、[`onedrive/driver_test.go`](../../backend/internal/provider/onedrive/driver_test.go)、[`onedrive/auth_test.go`](../../backend/internal/provider/onedrive/auth_test.go)、[`googledrive/driver_test.go`](../../backend/internal/provider/googledrive/driver_test.go)、[`googledrive/auth_test.go`](../../backend/internal/provider/googledrive/auth_test.go) |
| 应用装配、单实例复用、系统托盘交互与发布打包工具 | [`app/app_test.go`](../../backend/internal/app/app_test.go)、[`tray/controller_test.go`](../../backend/internal/tray/controller_test.go)、[`cmd/package-release/main_test.go`](../../backend/cmd/package-release/main_test.go) |

## 真实环境验收

按本次修改选择相关场景，使用专用测试本地目录、测试云盘账号与文件副本，核对真实 API 响应与写入后的文件状态。故障注入须在隔离测试环境中进行。

| 修改范围 | 操作与通过标准 |
| --- | --- |
| Rule / 预览 | 使用含文件、文件夹、扩展名、Unicode 字符与冲突目标的副本生成预览；顺序、规则结果与冲突判定符合契约，预览不修改文件 |
| 批量改名 | 预览后改变源项或制造目标占用再执行，确认实时复核拒绝过时快照；正常执行核对逐项结果、进度与真实文件，部分成功不自动回滚；多连接无重叠资源可并发执行，重叠资源返回忙碌保护 |
| 单项改名 | 从独立单项入口提交，核对目标名、返回身份与后续浏览；不借用批量预览，同名与冲突语义遵循 Provider 与[单项 API](../api/executions/single.md) |
| 连接 / 授权 | 核对配置保存、OAuth 登录、重启后令牌刷新、断开或换号、`revision` 更新与忙碌保护；响应与日志不含令牌或密钥 |
| 本地目录选择与文件边界 | 在 Windows（NTFS）与 macOS（APFS）分别核对原生目录选择、取消、DPI 显示、符号链接与 Junction 拒绝、无覆盖改名及仅大小写改名 |
| 目录 / 缓存 | 核对根目录、子目录、真实 ID、完整分页、手动刷新、浏览器扩展外部导航与改名后缓存协调；执行前复核不使用旧缓存 |
| 未知结果 / 断连与关闭 | 优先通过自动化边界模拟核对响应丢失、按 ID 确认、停止派发后续写入、前端断连后后台完成与停机宽限收尾；真实环境仅记录实际故障并核对文件，不盲目重放写请求 |
| 发布包启动与日志 | 在 Windows（ZIP 单二进制）与 macOS（`.dmg` / `.app` 菜单栏常驻）分别按[发布包启动与日志](../LAUNCHER.md)与[发布流程](../DEVELOPMENT.md#发布流程)启动发布包，核对内嵌 WebUI、单实例复用、普通/调试模式 `app.log` 的级别与字段（对照[日志内容](../LAUNCHER.md#日志内容)）、安全退出与重启后状态保留；前端与扩展检查见[前端测试](../frontend/TEST.md)与[扩展开发](../browser-extensions/DEVELOPMENT.md#验证) |

## 验收记录

复杂任务按需在[阶段性临时文档](../generated/README.md)中记录日期、分支/提交或工作区范围、执行者、操作系统、Go 版本、Provider 与账号环境（不含凭据）、数据规模、命令/步骤、预期与实际结果。明确区分「未执行」「静态核对」「通过」「部分通过」和「失败」；失败项保留复现条件与待修复范围，每条结论绑定实际验证的版本。
