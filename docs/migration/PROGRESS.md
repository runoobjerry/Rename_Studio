# 迁移进度

[文档索引](../README.md) · [开发环境](../DEVELOPMENT.md) · [迁移说明](MIGRATION.md) · [Go 后端架构](ARCHITECTURE.md) · [迁移决策](DECISIONS.md)

## 2026-11-27 开发准备

| 范围 | 状态与证据 |
| --- | --- |
| Python 基线 | 通过 `git rev-parse` 核对相邻参考仓库的提交，迁移内容从该提交导出 |
| 目标仓库 | 已初始化本地 Git，初始分支为 `main`，待首次提交 |
| 仓库整理 | 对照 221 个基线文件，其中 207 个与 Git 对象逐字节一致，14 个调整了前端开发检查或文档导航。原仓库仍为干净工作树 |
| Go 后端 | 已建立模块文件和两个目录。待添加首批 Go 源码 |
| Windows 工具 | 终端已找到 Git 2.46.0、Node.js 24.21.0 和 npm 11.19.0。Go 未在当前终端的 PATH 中发现 |
| 静态检查 | 已核对文档本地链接及锚点、Git 忽略规则、四个前端工具脚本的语法。26 个基线翻译键在 en-US 和 zh-CN 均有对应词条 |
| 运行验收 | 依赖安装、编译、测试、构建和浏览器验收均未执行 |

用户安装 Go 后可验证模块是否可识别。首个 Go 包和 HTTP 服务入口建立后，再运行[后端验收命令](../DEVELOPMENT.md#go-后端)，以[健康状态契约](../api/health/index.md)验证首个接口和 Vite 代理。Windows 与 macOS 的实际文件操作、前后端联调和发布流程待相应实现阶段验收。

## 2026-11-27 基线分析与迁移设计

| 范围 | 状态与证据 |
| --- | --- |
| 基线、契约与流程 | 已完成静态梳理。Codex 在 Windows 工作区通过 `git show`、`git grep`、`git ls-tree` 核对固定 SHA 中的路由、Schema、服务、驱动、状态和发布入口，并对照目标仓库中的 API 文档、React 客户端及扩展导航约束。 |
| Go 设计 | 已确定[目录与模块边界](ARCHITECTURE.md#go-目录与模块边界)及[目标技术栈](DECISIONS.md#go-技术栈)。平台原语、库选型细节及跨端验证依赖见下表。 |
| 测试映射 | 已静态索引基线的 22 个 `test_*.py` 文件和共用 Provider fixtures，并按 Go 任务登记代表场景。该数字按文件计数，验收以迁移后的场景通过为准。 |
| Go 实现与运行验收 | 目标仓库已有准备提交 `6b719fb`。Go 后端仍为骨架。依赖安装、编译、测试、构建、专项实测和浏览器验收均未执行。 |

## 2026-11-27 阶段 02 后端基础设施

| 范围 | 交付与证据 |
| --- | --- |
| 服务与 HTTP | [进程入口](../../backend/cmd/rename-studio/main.go)装配 loopback 服务。根路径及 `/api` 提供健康检查与 Provider 定义。已编写双路径、CORS、请求 ID、404、405、请求体校验、错误码映射及异常脱敏的[契约测试](../../backend/internal/httpapi/server_test.go)。批量执行请求 DTO 的校验通过测试路由覆盖，正式执行接口待业务阶段接入。 |
| 配置与 Provider | 核对固定基线的 `core/config.py`、三个 Provider 的 `definition.py` 和客户端字段。已编写配置优先级、缓存默认值和非法 TOML 的[配置测试](../../backend/internal/config/config_test.go)。前端检查直接使用 Go 的 Provider 注册数据。 |
| 日志与关闭 | 已编写普通、Debug、关闭日志、会话保留及链接保护的[日志测试](../../backend/internal/logging/session_test.go)。[关闭测试](../../backend/internal/app/app_test.go)使用临时 loopback 端口，检查已接收的请求能完成响应。 |
| 静态检查 | Codex 在 Windows 工作区核对 Go 导入和格式、Provider JSON 与 API 示例、稳定错误码与 HTTP 映射、前端检查脚本语法及变更文档链接。 |
| 运行验收 | 用户于 2026 年 11 月 27 日确认阶段 02 验收完成并批准提交。逐项命令输出和跨平台结果未随确认提供。验收步骤见[后端检查及启动验收](../DEVELOPMENT.md#go-后端)。 |

## 2026-11-27 阶段 03 规则引擎

| 范围 | 交付与证据 |
| --- | --- |
| 引擎与元数据 | 迁移基线注册的 8 条规则、配置解析和有序名称变换。`GET /rules` 和 `GET /api/rules` 共用规则注册表，前端翻译检查读取内置定义。参见[规则引擎](../ARCHITECTURE.md#规则引擎)。 |
| 静态检查 | 2026-11-27 Codex 核对固定基线的规则实现、注册顺序、API Schema、样本 JSON 与两套词典规则键。2026-11-28 经用户确认完成两轮 Go 原生化调整：改为直接使用 Go 1.26 原生 Unicode 17.0；8 条规则改为强类型配置结构体与统一严格 JSON 校验，`padding` 移除 `regexp` 改用单遍扫描，校验错误移除 Pydantic 文档链接与 Python 术语分裂。共享样本调整为 129 条，Go 专属单测覆盖 Unicode 17、严格 JSON 类型、Go 原生错误诊断及 `builtin.json` 一致性校验，并同步更新[迁移决策](DECISIONS.md)与[系统架构](../ARCHITECTURE.md)。 |
| 运行验收 | 用户于 2026 年 11 月 28 日确认阶段 03 验收通过并批准提交。逐项命令输出、Python 对照脚本与跨平台结果未随确认提供。验收步骤见[规则引擎验收](../DEVELOPMENT.md#规则引擎验收)。 |
| 下游依赖 | 预览任务使用规则引擎计算候选名称。目录数据、Provider 名称校验、冲突和预览快照随预览阶段接入。 |

## 迁移任务与测试映射

HTTP 与进程基础设施（阶段 02）及规则引擎（阶段 03）已通过用户验收。Python 测试相对于固定提交的 [`backend/tests/`](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/backend/tests)。按任务迁移可观察结果与故障分支。同一文件中的跨模块场景按最早具备完整调用链的任务验收。查找基线实现见[职责与依赖表](ARCHITECTURE.md#python-基线职责与依赖)。

| Go 任务与前置依赖 | Python 测试及应继承的场景 | Go 验收入口 |
| --- | --- | --- |
| **HTTP 与进程骨架**。阶段 02 已通过用户验收。 | `test_api.py` 的标准校验错误与移除路由；`test_logging.py` 的日志格式、级别与异常脱敏。健康检查以 API 文档为依据。 | `cmd/rename-studio`、`app`、`httpapi`、`fault`。用 `httptest` 验证 `GET /health`、HTTP 200 与 JSON、CORS 和错误编码。用户联调 Vite `/api/health`。 |
| **配置、连接与应用设置**。依赖 HTTP 骨架的 DTO 和错误形状；可用测试 Provider 验证状态。 | `test_storage_connections.py` 的首次初始化、Documents、损坏状态、失败保存、无变化提交、名称变更、默认连接保护、跨账号默认目录、PATCH 与重置。OAuth 和预览清理由依赖任务补验。 | `config`、`statefile`、`storage`、连接和设置 API。用隔离的 v3 状态样本双向读取，注入保存失败，检查旧状态与凭据，验证忙碌及版本检查。 |
| **本地 Provider 与目录选择**。依赖连接能力和[本地文件专项验证](#专项技术验证)。 | `test_local_provider.py` 的排序、路径边界、保留名、链接与 Junction、已占用目标、硬链接、目录改名和 OS 错误分类；`test_api.py` 的仅大小写变化；`test_storage_connections.py` 的草稿选择无写入。 | `provider/local`、`folderpicker`、两个选择接口。用临时文件树验证无覆盖、链接策略、身份变化和目录内项目不被改动；用户在 Windows/macOS 验证原生选择与取消。 |
| **规则与元数据**。阶段 03 已通过用户验收。 | `test_rename_engine.py` 的配置解析、有序链及空规则，七份规则测试中的参数化输入、Unicode、扩展名和返回值，以及 `test_api.py` 的元数据、严格整数与结果顺序。 | [共享样本与验收命令](../DEVELOPMENT.md#规则引擎验收)。 |
| **目录读取与缓存**。依赖连接快照、Provider 目录能力；并发边界可用测试驱动先行。 | `test_directory_cache.py`、`test_directory_service.py` 的 TTL / LRU、合并读取、等待者取消、迟到失败、别名与祖先、刷新、revision 及写入协调。云盘各自场景见下表对应任务。 | `directory` 和目录 API。用可控时钟与同步点验证四种模式、连接隔离、在途读代次和修补范围。云盘接入后补验真实位置与完整分页。 |
| **重命名预览**。依赖目录、规则和 Provider 命名能力。 | `test_preview_service.py` 的只读、有序源项、重复 ID、重复目标、同目录已有项目、链接与过期；`test_api.py` 的替换、失败保留及释放；`test_storage_rename_contract.py` 的多个重名所有者与 Provider 权限。 | `rename` 预览与快照、预览 API。核对逐项数组、快照副本、revision 和冲突集合。重置、替换、释放与过期均按固定契约验证。 |
| **批量执行与进度**。依赖预览、实时目录读取和连接占用。 | `test_execute_service.py` 的复核、消费、进度、部分失败及目录改名；`test_storage_rename_contract.py` 的分组边界、完成顺序、未知暂停补组、取消与收尾；`test_api.py` 的未知 HTTP 结果、进度和有序预览执行。 | `rename` 调度、进度与执行 API。构造写后断线、未知恢复失败、确认名称不同、多个在途组与取消；核对各项结果、补组行为和缓存。 |
| **单项直接执行**。依赖连接占用与 Provider 单项读写；与批量相交的互斥场景在两者就绪后验收。 | `test_single_rename_service.py` 的未知核对、旧 revision、忙碌及取消；`test_storage_rename_contract.py` 的名称限制、权限及无重放；`test_api.py` 的独立输入、同名、权限和错误响应。 | `rename` 单项与单项 API。验证原名仅为上下文、`RenameFile` 可无显示路径、不消费预览，以及单项与批量不能同时占用同一连接。 |
| **OneDrive**。依赖连接和对应目录、读写能力接口。 | `test_onedrive_auth.py` 的个人账号、PKCE 与身份；`test_onedrive_provider.py` 的分页、真实 ID、路径提示、批子项、并发上限、明确拒绝、坏元数据和未知；`test_storage_connections.py` 的通用授权提交保护。 | `provider/onedrive` 与授权、目录、改名接口。用本地 HTTP 替身核对 Graph 编解码、请求次数和错误映射，用户用测试账号联调。 |
| **Google Drive**。依赖连接和对应目录、读写能力接口。 | `test_google_drive_auth.py` 的密钥隔离、状态校验、换号、迟到提交、失败保存及刷新；`test_google_drive_provider.py` 的 My Drive 限制、祖先与分页、multipart、只重试明确拒绝、未知核对和权限。 | `provider/googledrive` 与授权、目录、改名接口。用本地 HTTP 替身核对 multipart、预算、冷却、401/403/429 分类与未知分支，用户用测试账号联调。 |
| **发布、前端与扩展联调**。依赖完整 API 和目标平台专项结果。 | `test_logging.py` 的脱敏场景、[基线后端验收](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/docs/backend/TEST.md)的实际启动与关闭场景，以及现存前端、扩展测试。 | 核对同进程根路径和 `/api`、WebUI 静态文件、OAuth 弹窗、导航账号与实时目录、复核失败、未知恢复、用户状态保留和打包排除项。[前端测试](../frontend/TEST.md) · [扩展验证](../browser-extensions/DEVELOPMENT.md#验证) |

`provider_fixtures.py` 中的虚构 Provider 配置和可控冷却时钟可作为协议测试设计依据。客户端契约优先从基线提取脱敏的 HTTP 请求及响应样本。并发测试使用可控同步点复现顺序，写入测试使用临时目录或本地 HTTP 替身。按任务保留现有测试断言所验证的行为。

## 专项技术验证

下表均待验证。验证产物包括环境、输入或故障场景、实际输出和通过条件；不同平台或 Provider 分别记录。Agent 可准备验证代码与静态证据，运行由用户执行。[验证权限](../../AGENTS.md#验证与交付)

| 问题与前置阶段 | 方法与通过条件 |
| --- | --- |
| **本地文件边界与无覆盖改名**。本地 Provider 写入前。 | 在 Windows NTFS 和 macOS APFS 上验证候选系统原语，包含文件与目录、大小写敏感及不敏感情形、源或祖先链接替换、Junction、悬空目标、独立硬链接、目标并发出现和权限错误。通过标准为没有根外访问、没有覆盖、受限链接不可改名，大小写改名及错误映射符合契约。记录卷类型、系统版本和可用原语。 |
| **状态替换与配置兼容**。配置与连接任务正式接入前。 | 用脱敏 v3 样本检查缺失与默认、空对象、凭据、字段和值的校验，以及环境和两个 `.env` 的优先级。Windows/macOS 上注入保存、替换和重启故障，验证目标文件为完整旧版或完整新版，失败不发布内存变更，状态文件权限和备份可恢复。 |
| **规则文本与整数**。阶段 03 已通过用户验收。 | [共享样本](../../backend/internal/rules/testdata/compatibility.json)覆盖 `ß`、希腊 sigma、土耳其语 I、CJK、组合字符、emoji、下划线、词边界、扩展名和数值范围；Go 专项单测覆盖原生 Unicode 17 与严格 JSON 校验。 |
| **HTTP 兼容**。首批带 JSON 请求体的 API 前。 | 在隔离端口用相同样本比较两后端的状态、媒体类型、字段、错误码和 `details`。覆盖缺失、`null`、空集合、未知字段、大整数、路径参数编码、CORS、204 与分离的单项结果。验证前端解析关键字段，并对比规则及 Provider Schema 的表单行为。 |
| **连接、目录与执行并发**。目录缓存和执行实现前建立测试场景。 | 使用同步点驱动取消、连接更新或重置、旧读迟到、OAuth 提交、未知停组和服务关闭。断言快照释放可重复操作、同一连接互斥、全局批量占用、版本和代次隔离、已提交写入收尾后释放占用，以及旧结果无法回填。用户运行 race detector。 |
| **云盘重试、批协议与结果核对**。云盘实际写入前。 | 用 HTTP 替身注入超时、明确认证或限流拒绝、跨 origin 分页或重定向、异常批封包、缺少子响应及服务端写入后断连。断言连接共享冷却、请求预算、批次及并发上限，确认无非预期传输层重送、无越界转发凭据、未知停组且按 ID 核对。真实测试账号复核分页、权限和写后状态。 |
| **OAuth 会话与浏览器回调**。云账号联调前。 | 比较两种 Provider 的授权能力、state/PKCE、交换和刷新请求数、会话重用、失效及并发更新。测试 callback HTML 的消息转义、origin、弹窗源、连接 ID、200/400 和脱敏。通过标准为拒绝无效或迟到提交，同账号刷新正确保留身份，授权端点不自动重试。 |
| **系统目录选择与发布**。对应平台功能交付前。 | 在 Windows 与 macOS 验证 Documents 重定向或默认值、原生对话框、用户取消及选择时连接变化。验证实际支持的系统和架构上的启动、端口已占用、就绪探测、双路径、静态页面、关停期间写入收尾、退出后重启与状态恢复。检查 ZIP、许可、校验和及状态、凭据、日志排除项。 |

## 下一项可独立开展的任务

下一阶段可以在现有配置和注册表上接入 v3 状态文件、连接与应用设置。先验证隔离样本的首次初始化、失败保存和重新加载，再接入对应的 HTTP 路由。需要写入本地或云盘的任务各自依赖对应专项结果。

用户在 `backend/` 执行 `go test ./...`、`go test -race ./...`、`go vet ./...`，再按[开发环境](../DEVELOPMENT.md)验证 Vite 代理。后续记录注明日期、版本或工作区、环境、执行者、命令或场景、结果和剩余依赖。
