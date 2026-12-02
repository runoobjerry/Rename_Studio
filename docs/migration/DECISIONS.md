# 迁移决策

[文档索引](../README.md) · [迁移说明](MIGRATION.md) · [Go 后端架构](ARCHITECTURE.md) · [阶段进度](PROGRESS/index.md)

## Go 模块和版本

Go 模块设在 `backend/`，与前端及扩展各自的开发工具链并列。模块名 `github.com/runoobjerry/Rename_Studio_Go/backend` 根据原项目的 GitHub 所有者和目标目录名称拟定。确定远端后核对模块名。

最低版本定为 Go 1.26.0，为 macOS 12 保留工具链兼容空间。使用较新的 Go 版本构建时，需要核对其目标系统支持范围。[Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)

## Go 技术栈

| 范围 | 决定与影响 |
| --- | --- |
| HTTP 服务与 JSON | 使用 `net/http`、`http.ServeMux`、`encoding/json` 和 `html/template`。按请求类型处理字段存在性、`null`、整数精度、校验错误和额外字段。用 DTO 控制 JSON 形状，以实际调用方使用的 Schema 为兼容目标。 |
| 错误与日志 | 使用 `errors` 和 `log/slog`。业务错误携带稳定代码、可公开的诊断与内部错误链。日志保留操作关联、实例、阶段和错误码，维护基线的脱敏边界与必要的终端状态反馈。 |
| 进程与并发 | 单进程、显式装配。使用 `context`、`sync`、`time` 和标准库 HTTP 生命周期。读操作可随请求取消。已提交写入有单独的有界上下文与关闭收尾。快照、进度和缓存放在内存。 |
| 云盘与 OAuth | 使用 `net/http`、`net/url`、`mime/multipart` 等按 Provider 实现现有请求和批处理协议；OAuth 2.0 授权 URL、PKCE（S256）、授权码交换与刷新采用 `golang.org/x/oauth2`，强制 `AuthStyleInParams` 并注入禁用重定向的 `oauth2.HTTPClient`，确保单次请求无隐式探测重试且不转发凭据。`state`、并发单飞刷新、账号核验、错误脱敏与凭据发布仍由业务及 Provider 边界控制。 |
| 配置与存储 | `settings.json` 继续使用 JSON 状态文件。选择 `github.com/pelletier/go-toml/v2` 解析 `cache.toml`，并在配置包校验字段和值。保持现有 `.env` 读取语义，解析方式由配置验证结果确定。 |
| 文本与系统接口 | 名称处理优先以 `unicode`、`strings` 和码点索引实现。`golang.org/x/text` 用于专项样本证实需要的完整大小写映射或 Unicode 归一化。可用的系统文件原语在本地 Provider 封装，`golang.org/x/sys` 按已确认的 Windows/macOS 能力引入。原生目录选择采用纯 Go 跨平台库 `github.com/ncruces/zenity`（无 CGO）。 |
| 测试与交付 | 使用 `testing`、`net/http/httptest`、`t.TempDir` 与可控时间和同步点。发布方向采用 `//go:embed` 单二进制：将预构建的 `frontend/dist` 内嵌进各平台 Go 可执行文件，取消外部 `Start.ps1`/`Start.sh` 与散落 `frontend/dist` 目录，归档保留许可和校验和。 |

阶段 02 在[模块文件](../../backend/go.mod)固定 TOML 解码器和 `golang.org/x/sys` 版本。缓存配置保留键名大小写及 TOML 原始值类型，再逐字段校验。Windows 通过 Known Folder API 获取当前用户的 Documents 路径，保留目录重定向。运行结果见[阶段进度](PROGRESS/index.md)。[标准 HTTP Transport](https://pkg.go.dev/net/http#Transport) · [TOML 解码器](https://pkg.go.dev/github.com/pelletier/go-toml/v2) · [Unicode 大小写](https://pkg.go.dev/golang.org/x/text/cases) · [OAuth2](https://pkg.go.dev/golang.org/x/oauth2)

## 已确定的实现差异

| 决定 | 依据与兼容边界 |
| --- | --- |
| Go 入口显式装配实例，路由共享同一实例 | Python 在 `api/dependencies.py` 以进程级缓存装配。显式装配使测试可以隔离状态，并让根路径和 `/api` 在发布版共用连接、预览与进度。 |
| 以使用场景划分 DTO、业务对象和状态文件结构 | Python Schema 同时服务路由、业务与持久化。Go 在各自边界做转换，公开字段、缺失和空值语义及持久化结构保持兼容。按基线校验模型处理严格与可忽略的额外字段。 |
| 产品 API 沿用已登记的路由 | 基线另有 FastAPI 生成的文档 UI 和 OpenAPI 路由。已检查的 React 客户端和扩展依赖产品 API、`config_schema` 与消息协议。Go 首期以 API Markdown 和注册表满足这些调用，框架自带开发路由是否另行提供留待确认。 |
| 规则跟随 Go 标准库的 Unicode 版本（Go 1.26 为 Unicode 17.0） | 字面匹配使用显式的 Unicode 词边界和单码点忽略大小写匹配，整体大小写转换保留多码点展开及词尾 sigma。字符属性与简单大小写映射直接复用 Go 标准库 `unicode` 包，不再为 Python 3.12 基线的 Unicode 15.0 做人工降级；仅对 Unicode 15.1 至 17.0 新增或变更属性的码点存在有意差异（由 Go 单元测试覆盖），常规字符与现有 129 条共享样本一致。参见 [Unicode 数据](https://www.unicode.org/Public/17.0.0/ucd/SpecialCasing.txt)和[完整大小写数据](../../backend/internal/rules/unicode_data.go)。 |
| 规则配置采用强类型 Go 结构体与严格 JSON 校验 | [内置定义](../../backend/internal/rules/builtin.json)继续作为 `GET /rules` 元数据与前端 i18n 检查的单一来源，由单元测试核对其字段、默认值、范围、可空性与额外字段策略。配置解码改为各规则的强类型 Go 结构体与统一严格 JSON 类型校验（布尔仅接受 `true`/`false`，整数仅接受无小数部分的 JSON 整数），不再模拟 Python/Pydantic 的宽松类型强转；校验错误保留 `details.errors` 的 `type`、`loc`、`msg` 结构，移除 Pydantic 文档链接与 Python 术语（非对象错误统一为 `object_type`，枚举错误统一为 `enum`）。序列编号在乘法前核对范围。运行对照见[阶段 3 规则引擎进度](PROGRESS/stage-03-rules.md)。 |
| 本地写入与状态保存采用各自的系统原语 | 项目定位为轻量、单机本地、用户自身权限运行，不面向对抗性本地多用户竞态场景，因此不再实施逐级句柄/fd 遍历防祖先替换 TOCTOU。本地路径访问采用逐分量路径检查拒绝符号链接与 Windows Junction（Windows 通过 `GetFileAttributesEx` 与重解析标签 `IO_REPARSE_TAG_SYMLINK`/`IO_REPARSE_TAG_MOUNT_POINT` 识别，避免误伤 OneDrive 云占位文件；Unix/macOS 通过 `Lstat` 逐分量检查）。无覆盖改名使用平台内核原语（Windows `MoveFileExW(..., 0)`、macOS `renamex_np(..., RENAME_EXCL)` 与同条目仅大小写/NFD-NFC `rename`、Linux `renameat2(..., RENAME_NOREPLACE)`）。原生目录选择采用纯 Go 跨平台库 `github.com/ncruces/zenity`。实际卷格式行为待用户跨平台运行[专项验证](PROGRESS/verifications.md)。 |
| 云盘出站请求启用 HTTP/2 | Python 基线使用 `httpx` 默认协议配置。Go 版为 OneDrive、Google Drive 及其 OAuth 请求启用 HTTP/2 和 HTTP/1.1，由 TLS 握手协商协议。写入发出后遇到响应体超时，按资源 ID 核对结果。见[云盘请求基础能力](../ARCHITECTURE.md#云盘请求基础能力与云端-provider)。 |
| 本地目录使用 Go 标准库枚举 | Windows、macOS 和 Linux 的目录枚举由 Go 标准库处理，减少项目维护的系统记录解析。Windows 保留重解析标签分类，Unix 保留相对目录文件描述符的元数据读取。列表契约见[本地 Provider 架构](../ARCHITECTURE.md#本地-provider-与目录选择)。 |
| 重命名执行与前端页面断开解耦 | 与 Python 基线在客户端断开时中断后续批次不同，Go 版的批量与单项重命名在请求进入服务后脱离调用方取消信号运行。关闭前端页面仅使当前 HTTP 请求立即结束（`httpapi` 记录状态 `499` 而非内部错误），后端任务继续按原有复核、分批、未知核对和目录缓存修补流程执行至完成，并继续通过 `STORAGE_BUSY` 保护并发。前端断线重连后的结果提醒机制暂不实现。 |
| 发布态改为 `go:embed` 单二进制自启动 | 经用户确认，Go 发布版取消 Python 基线的外部 `Start.ps1`/`Start.sh`、`venv` 与散落 `frontend/dist` 目录，改由 `-tags release` 构建时通过 `//go:embed` 内嵌静态资源，并由 Go 主程序承担端到端启动职责（按可执行文件目录或 `--data-dir` 定位配置与 `.runtime/`、强制锁定 `http://localhost:8000` 来源与 OAuth 回调地址、通过 `.runtime/session.json` 与 `X-Rename-Studio-Instance` 探活复用已有实例、自动打开默认浏览器，以及终端 `Ctrl+C` / `SIGTERM` 安全退出）。`go test`/`go run` 默认使用 `!release` 标签，不依赖预构建 `frontend/dist`。 |

## 待专项验证的决策

| 决策点 | 当前边界 |
| --- | --- |
| Windows/macOS 文件原语、状态替换和目录选择 | 以[专项验证](PROGRESS/verifications.md)的系统实测确定链接拒绝、文件和目录无覆盖改名、仅大小写变化、原子状态替换和对话框实现。平台选择需覆盖发布目标实际使用的卷格式。 |
| OAuth 与 Provider 网络机制 | 基线区分业务请求恢复及授权交换、刷新。验证库的授权头与请求次数、传输层重送和重定向策略、分页与批子项校验后再确定适配实现。 |
| 发布与启动器 | 保留 loopback、`http://localhost:8000` 浏览器入口、探活复用、优雅收尾与用户状态；已确定采用 `go:embed` 单二进制并由 `cmd/package-release` 打包，待用户执行目标平台运行验证。 |

后续如需改变公开契约、安全语义或用户可见行为，应记录基线证据、影响和验收条件，再按 [AGENTS.md](../../AGENTS.md#迁移原则)确认。迁移任务和专项验证的当前状态见[迁移进度](PROGRESS/index.md)。

## 前端开发检查

i18n 检查继续校验源码和翻译词典。Provider 翻译键取自 [Provider 定义](../../backend/internal/provider/builtin.json)，规则的名称和说明翻译键取自[规则定义](../../backend/internal/rules/builtin.json)。

Frontend CI 将 `backend/` 的 PR 变更交给完整前端检查。纯翻译变更继续使用原有分流。
