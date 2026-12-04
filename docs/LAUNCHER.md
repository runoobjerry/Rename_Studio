# 发布包启动与日志

[开发文档索引](README.md) · [开发与发布](DEVELOPMENT.md) · [系统架构](ARCHITECTURE.md)

发布包内置前端资源，无需额外安装运行环境。Windows 提供单文件发布 ZIP（完整解压至可写目录后运行），macOS 提供 `.dmg` 镜像（拖拽 `Rename Studio.app` 至 `Applications` 后打开，支持 macOS 12.0 及以上）。

## 启动与运行参数

| 系统 | 普通模式 | 调试模式 |
| --- | --- | --- |
| Windows 应用 | 双击 `Rename Studio.exe`（常驻系统托盘，不显示终端） | 在 PowerShell 运行 `& '.\Rename Studio.exe' --debug` |
| macOS 应用 | 双击 `Rename Studio.app`（常驻菜单栏，不显示终端） | 在终端运行 `Rename Studio.app/Contents/MacOS/rename-studio --debug` |
| Linux 终端 | `./rename-studio` | `./rename-studio --debug` |

支持的后端启动参数如下：

| 参数 | 说明 |
| --- | --- |
| `--debug` | 在文件日志中记录 `DEBUG` 级别事件与 `request_id` |
| `--no-log` | 关闭 `.runtime/logs/` 文件日志输出（不能与 `--debug` 同时使用） |
| `--no-browser` | 服务就绪后不自动打开默认浏览器 |
| `--exit-on-stdin-eof` | 标准输入到达 `EOF` 时触发安全退出（供 macOS 菜单栏宿主与自动化冒烟验证使用） |
| `--data-dir <目录>` | 指定数据目录，优先级高于环境变量 `RENAME_STUDIO_DATA_DIR` |

默认访问地址为 `http://localhost:8000`。Windows 应用模式下服务在后台常驻并收起至系统托盘，左键单击托盘图标打开 WebUI，右键图标选择 **打开 WebUI** 或 **退出**；macOS 应用模式下点击顶部菜单栏图标选择 **打开 WebUI** 或 **退出**；Linux / 终端调试模式下按 **Ctrl+C**（或发送 `SIGTERM`）安全退出。关闭浏览器标签页不会中止后端服务或已提交的重命名任务。更新应用前先安全退出运行中的服务，再替换应用或可执行文件。

## 运行边界与单实例

- **地址与来源锁定**：发布模式固定监听 `127.0.0.1:8000`，并将 `FRONTEND_ORIGIN` 锁定为 `http://localhost:8000`、`STORAGE_REDIRECT_URI` 锁定为 `http://localhost:8000/auth/storage/callback`，以满足浏览器扩展来源校验与云盘 OAuth 回调要求。
- **数据目录与配置**：未传入 `--data-dir` 且未设置 `RENAME_STUDIO_DATA_DIR` 时，Windows / Linux 发布版默认以可执行文件所在目录为数据目录，macOS 发布版（包括 `.app` 与终端调试运行）默认使用 `~/Library/Application Support/Rename Studio`，读取 `settings.json` 与可选的 `.env`、`cache.toml`、`providers/*.toml`，并将运行会话与日志写入同级 `.runtime/` 目录。目录缓存仅存放在进程内存中，不写入磁盘。
- **重复启动复用**：若 `127.0.0.1:8000` 已被占用，程序会结合 `.runtime/session.json` 绕过系统代理探测 `/api/health` 与 `/` 的 `X-Rename-Studio-Instance` 响应头。确认端口属于当前数据目录的运行中实例时，直接打开 `http://localhost:8000` 后退出且不新增托盘图标；若端口被其他程序占用或配置无效，Windows 与 macOS 发布版均会弹出原生错误对话框展示排查提示与原始错误信息（日志目录存在时支持直接打开），终端模式则输出错误并在交互式终端等待按回车关闭。
- **安全退出**：收到退出信号后，服务停止接收新的重命名请求，等待已发出的写入与核对完成，随后关闭存储驱动并删除 `.runtime/session.json`。

## 查看日志

Windows 发布版与 macOS `.app` 均无终端窗口，启动失败时会弹出原生错误对话框展示排查提示与原始错误信息，日志目录存在时可直接点击打开。排查问题时，Windows 可查看可执行文件同级 `.runtime/logs/` 下的 `app.log`，macOS 可查看 `~/Library/Application Support/Rename Studio/.runtime/logs/` 下的 `app.log`。终端启动模式（Linux 及调试终端）下，启动失败的错误会直接输出至终端，服务就绪后会显示当前版本、页面地址 `http://localhost:8000`、本次 `app.log` 路径及安全退出提示。

### 日志内容

| 位置与内容 | 普通模式 | 调试模式 |
| --- | --- | --- |
| 终端输出 | 启动状态、页面地址、日志路径、错误提示及退出状态 | 与普通模式相同 |
| `app.log` · 后端与业务 | `INFO` 及以上，记录服务启停、连接与授权操作、目录读取、预览与重命名摘要、警告和错误 | 增加 `DEBUG`，记录缓存命中与失效、执行前复核、限流调度与写后核对细节 |
| `app.log` · HTTP 请求 | 记录 `4xx`、`5xx`、未处理异常，以及耗时至少 1 秒的成功请求 | 补充其他成功请求，适用下方的省略规则 |
| `app.log` · 排查字段 | 记录请求方法、路由模板、状态码、耗时（`duration_ms`），出错时附应用错误码（`error_code`）、异常类型（`exception_type`）与应用函数行号（`error_stack`） | 额外记录 `request_id` 以关联同一 HTTP 请求 |

两种模式均省略 `/health` 与未匹配路由的成功请求日志。文件日志使用路由模板，不记录访问令牌、`client_secret`、授权码、原始文件路径、查询参数或请求体。

## 保留策略

文件日志位于 `<data-dir>/.runtime/logs/session-*/app.log`。正常退出时，程序会在当前会话目录写入 `.closed` 标记。启动新会话时，程序保留最近 9 个其他会话（连同当前会话共 10 个），仅清理更早且已正常关闭的日志目录；未关闭的会话或用户自行放入的其他文件不会被自动删除。
