# 发布包启动与日志

[开发文档索引](README.md) · [开发与发布](DEVELOPMENT.md) · [系统架构](ARCHITECTURE.md)

章节：[调试启动与参数](#调试启动与参数) · [运行边界与单实例](#运行边界与单实例) · [日志内容与保留](#日志内容与保留)

## 调试启动与参数

| 平台 | 调试模式启动命令 | 说明 |
| --- | --- | --- |
| Windows（PowerShell） | `& '.\Rename Studio.exe' --debug` | GUI 子系统程序，无控制台输出，调试日志写入 `app.log` |
| macOS 终端 | `Rename Studio.app/Contents/MacOS/rename-studio --debug` | 直接运行包内后端，前台输出日志且不创建菜单栏图标，按 `Ctrl+C` 退出 |
| Linux 终端 | `./rename-studio --debug` | 前台输出日志，按 `Ctrl+C` 或发送 `SIGTERM` 退出 |

支持的后端启动参数（`--no-browser` 仅在发布模式生效，开发模式默认不自动打开浏览器）：

| 参数 | 说明 |
| --- | --- |
| `--debug` | 在 `app.log` 记录 `DEBUG` 级别事件与 HTTP `request_id` |
| `--no-log` | 关闭 `.runtime/logs/` 文件日志输出（与 `--debug` 互斥） |
| `--no-browser` | 发布模式服务就绪后不自动打开默认浏览器 |
| `--exit-on-stdin-eof` | 标准输入到达 `EOF` 时触发安全退出（供 macOS 菜单栏宿主与自动化验证使用） |
| `--data-dir <目录>` | 指定数据目录，优先级高于环境变量 `RENAME_STUDIO_DATA_DIR` |

未传入 `--debug` 或 `--no-log` 时，可通过环境变量 `RENAME_STUDIO_DEV_LOG_LEVEL` 设置日志级别（`DEBUG` 或 `OFF`）。

## 运行边界与单实例

- **监听与来源锁定**：发布模式固定监听 `127.0.0.1:8000`（默认页面 `http://localhost:8000`），将 `FRONTEND_ORIGIN` 锁定为 `http://localhost:8000`、`STORAGE_REDIRECT_URI` 锁定为 `http://localhost:8000/auth/storage/callback`。
- **数据目录与配置**：按 `--data-dir`、`RENAME_STUDIO_DATA_DIR`、平台默认路径解析数据目录（Windows / Linux 为可执行文件目录，macOS 为 `~/Library/Application Support/Rename Studio`）。程序从数据目录读取 `settings.json`（可通过 `STORAGE_STATE_FILE` 覆盖）与可选的 `.env`、`cache.toml`、`providers/*.toml`（不读取上级 `.env`，进程环境变量优先于 `.env`），运行态文件写入 `<data-dir>/.runtime/`；目录列表缓存仅存放在进程内存中。
- **单实例复用**：若 `127.0.0.1:8000` 已被占用，发布模式绕过系统代理读取 `.runtime/session.json` 并探测 `/api/health` 与 `/` 的 `X-Rename-Studio-Instance` 响应头；匹配当前数据目录的实例时打开浏览器页面后退出，不新增托盘或菜单栏图标。端口被其他程序占用或配置无效时，桌面版弹出错误框（日志目录存在时支持打开），终端模式输出至 `stderr`。
- **安全退出**：关闭浏览器标签页不会中断后端服务或已接受的任务。收到退出信号后，服务停止接收新任务，等待在途写入与核对完成后关闭存储驱动、删除 `.runtime/session.json` 并写入 `.closed` 标记。

## 日志内容与保留

文件日志位于 `<data-dir>/.runtime/logs/session-*/app.log`。

### 日志内容

| 位置与类别 | 普通模式 | 调试模式（`--debug`） |
| --- | --- | --- |
| 终端输出（仅终端模式） | 版本、页面地址、`app.log` 路径、错误提示及退出状态 | 与普通模式相同 |
| `app.log` · 业务日志 | `INFO` 及以上（启停、连接与授权、目录读取、预览与改名摘要、警告与错误） | 增加 `DEBUG`（缓存命中与失效、执行前复核、写入调度与写后核对） |
| `app.log` · HTTP 请求 | 记录 `4xx`、`5xx`、未处理异常，以及耗时不少于 1 秒的成功请求 | 补充其余成功请求 |
| `app.log` · 排查字段 | `method`、路由模板 `route`、`status`、`duration_ms`，出错时附 `error_code` / `exception_type` | 额外记录 `request_id`，未处理 panic 附应用栈帧 `error_stack` |

两种模式均省略 `/health`（含 `/api/health`）与静态资源等未匹配路径的成功请求日志，`4xx` 与 `5xx` 仍记录。HTTP 日志仅记录路由模板，不记录访问令牌、`client_secret`、授权码、原始文件路径、查询参数或请求体。

### 保留策略

正常退出时，程序在当前会话目录写入 `.closed`。新会话启动时保留当前会话与最近 9 个已正常关闭的会话目录（共 10 个），清理更早且已关闭的目录；未关闭会话或用户自行放入的文件不会删除。
