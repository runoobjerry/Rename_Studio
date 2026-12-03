# 发布包启动与日志

[开发文档索引](README.md) · [开发与发布](DEVELOPMENT.md) · [系统架构](ARCHITECTURE.md)

发布包提供内嵌前端资源的单一可执行文件，无需额外安装运行环境。完整解压对应系统的发布 ZIP 至可写目录后，直接运行可执行文件即可启动服务。

## 启动与运行参数

| 系统 | 普通模式 | 调试模式 |
| --- | --- | --- |
| Windows PowerShell / CMD | `.\rename-studio.exe`（或双击运行） | `.\rename-studio.exe --debug` |
| macOS / Linux 终端 | `./rename-studio` | `./rename-studio --debug` |

支持的启动参数如下：

| 参数 | 说明 |
| --- | --- |
| `--debug` | 在文件日志中记录 `DEBUG` 级别事件与 `request_id` |
| `--no-log` | 关闭 `.runtime/logs/` 文件日志输出（不能与 `--debug` 同时使用） |
| `--no-browser` | 服务就绪后不自动打开默认浏览器 |
| `--data-dir <目录>` | 指定数据目录，优先级高于环境变量 `RENAME_STUDIO_DATA_DIR` |
| `--version` | 打印构建版本、Go 工具链版本与构建时间后退出 |

默认访问地址为 `http://localhost:8000`。在终端按 **Ctrl+C**（或发送 `SIGTERM`）可触发安全退出；关闭浏览器标签页不会中止后端服务或已提交的重命名任务。更新应用前，先安全退出运行中的服务，再替换可执行文件，保留数据目录中的 `settings.json`、可选 `.env` 与 `.runtime/`。

## 运行边界与单实例

- **地址与来源锁定**：发布模式固定监听 `127.0.0.1:8000`，并将 `FRONTEND_ORIGIN` 锁定为 `http://localhost:8000`、`STORAGE_REDIRECT_URI` 锁定为 `http://localhost:8000/auth/storage/callback`，以满足浏览器扩展来源校验与云盘 OAuth 回调要求。
- **数据目录与配置**：未传入 `--data-dir` 且未设置 `RENAME_STUDIO_DATA_DIR` 时，程序默认以可执行文件所在目录为数据目录，读取 `settings.json` 与可选的 `.env`、`cache.toml`、`providers/*.toml`，并将运行会话与日志写入同级 `.runtime/` 目录。目录缓存仅存放在进程内存中，不写入磁盘。
- **重复启动复用**：若 `127.0.0.1:8000` 已被占用，程序会结合 `.runtime/session.json` 绕过系统代理探测 `/api/health` 与 `/` 的 `X-Rename-Studio-Instance` 响应头。确认端口属于当前数据目录的运行中实例时，直接打开 `http://localhost:8000` 后退出；若端口被其他程序占用，则输出错误并在交互式终端等待按回车关闭。
- **安全退出**：收到退出信号后，服务停止接收新的重命名请求，等待已发出的写入与核对完成，随后关闭存储驱动并删除 `.runtime/session.json`。

## 查看日志

导致启动失败的错误会直接输出至终端。服务就绪后，终端会显示当前版本、页面地址 `http://localhost:8000`、本次 `app.log` 路径及安全退出提示。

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
