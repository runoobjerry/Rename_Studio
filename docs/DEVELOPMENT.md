# 开发环境

[文档索引](README.md) · [Go 后端架构](migration/ARCHITECTURE.md) · [阶段进度](migration/PROGRESS/index.md)

| 工具 | 要求 |
| --- | --- |
| Git | 用于管理目标仓库及读取相邻的 Python 基线 |
| [Go](https://go.dev/doc/install) | 最低 Go 1.26.0，优先使用 Go 1.26 系列的最新补丁版本 |
| Node.js 和 npm | Node.js 22.12 或更新版本，使用 npm 和各自的锁文件安装依赖 |

Go 1.26 是最后支持 macOS 12 的 Go 版本。目标系统支持情况以迁移后的实测为准。[Go 1.26 平台说明](https://go.dev/doc/go1.26#ports)

## 环境与开发启动

以下命令由用户在目标仓库执行，示例使用 PowerShell，macOS 的终端可使用相同命令。

### Go 后端

在 Go 仓库根目录打开终端，进入模块目录，运行后端检查。

```powershell
go version
cd backend
go test ./...
go test -race ./...
go vet ./...
```

在同一终端启动服务。首次运行 Go 命令时会按 `go.mod` 和 `go.sum` 获取依赖。Windows 运行 race detector 需要 `windows/amd64` 工具链、启用 cgo，并具备兼容的 C 编译器。

```powershell
go run ./cmd/rename-studio
```

在另一个 PowerShell 终端核对响应。

```powershell
curl.exe -i http://127.0.0.1:8000/health
curl.exe -i http://127.0.0.1:8000/api/storage-providers
curl.exe -i -X POST http://127.0.0.1:8000/health
curl.exe -i http://127.0.0.1:8000/providers
```

macOS 使用 `curl`。健康检查应返回 HTTP 200、`{"status":"ok"}` 和 `X-Request-ID`。Provider 列表按 `local`、`onedrive`、`google_drive` 排列。后两项分别应返回 HTTP 405 和 HTTP 404，JSON 的 `detail` 分别为 `Method Not Allowed` 和 `Not Found`。请求体校验和 HTTP 500 脱敏通过 `httpapi` 包的测试路由验收。

从 `backend/` 启动时，服务按进程环境、`backend/.env`、仓库根目录 `.env` 的优先级读取设置。可配置字段见[迁移说明](migration/MIGRATION.md#兼容配置与用户状态)。[cache.toml](../backend/cache.toml) 设置目录缓存参数，非法配置会阻止启动。此阶段仅解析 `settings.json` 的路径，状态文件由后续连接模块管理。

普通日志写入仓库的 `.runtime/logs/session-*/app.log`。使用 `go run ./cmd/rename-studio --debug` 记录 Debug 事件，使用 `--no-log` 关闭文件日志。也可设置 `RENAME_STUDIO_DEV_LOG_LEVEL=DEBUG` 或 `OFF`。按 Ctrl+C 停止服务，正常关闭的会话会生成 `.closed` 标记。新会话保留最近的 9 个其他会话，只清理更早、已关闭且内容符合预期的日志目录。日志目录不可用时，终端提示异常，HTTP 服务仍可启动。

### 规则引擎验收

在 Go 仓库的 `backend/` 运行规则和 HTTP 测试。规则测试使用[共享样本](../backend/internal/rules/testdata/compatibility.json)，覆盖有序规则链、Unicode、扩展名、编号、配置错误和条目顺序。HTTP 测试检查 `/rules` 和 `/api/rules` 的响应及规则顺序。

```powershell
go test ./internal/rules ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

从同一目录核对参考仓库的提交。`git rev-parse` 输出应与[固定基线](migration/MIGRATION.md#python-参考基线)一致，`git diff` 不应输出参考后端的改动。使用已安装基线后端依赖的 Python 3.12 及以上解释器运行对照脚本，必要时用解释器的完整路径替换 `python`。脚本调用基线的规则注册表和规则引擎，比较同一份样本中的文件名、错误和规则定义。`-B` 禁止生成字节码缓存。运行只需要样本和规则代码。

```powershell
git -C ../../Rename_Studio rev-parse HEAD
git -C ../../Rename_Studio diff HEAD -- backend
python -B internal/rules/testdata/check_python.py ../../Rename_Studio
```

在 Go 仓库的 `frontend/` 运行 `npm run i18n:check`，核对注册规则所需的翻译键。完整前端检查使用 `npm run check`。

### 存储管理与持久化验收

在 Go 仓库的 `backend/` 运行状态仓储、Provider 校验、存储管理器（含并发与互斥测试）和 HTTP 测试。

```powershell
go test -v ./internal/statefile ./internal/provider ./internal/storage ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

使用隔离的 `STORAGE_STATE_FILE` 和 `LOCAL_STORAGE_ROOT` 启动服务，避免改动本地正式配置，再在另一个 PowerShell 终端核对连接与应用设置接口。

```powershell
$env:STORAGE_STATE_FILE = "$env:TEMP\rename-studio-test-settings.json"
$env:LOCAL_STORAGE_ROOT = "$env:TEMP\rename-studio-test-root"
go run ./cmd/rename-studio
```

```powershell
curl.exe -i http://127.0.0.1:8000/api/storages
curl.exe -i -X POST http://127.0.0.1:8000/api/storages -H "Content-Type: application/json" -d '{"provider_type":"google_drive","name":"Test GD","config":{},"client_secret":"test-secret"}'
curl.exe -i http://127.0.0.1:8000/api/app-settings
curl.exe -i -X PATCH http://127.0.0.1:8000/api/app-settings -H "Content-Type: application/json" -d '{"language":"zh-CN","theme":"dark"}'
curl.exe -i -X DELETE http://127.0.0.1:8000/api/storages/default-local
curl.exe -i -X POST http://127.0.0.1:8000/api/app-settings/factory-reset
```

预期结果：首次启动生成 `default-local` 与默认偏好；创建 `google_drive` 返回 HTTP 201 且响应不含 `test-secret`；`PATCH /api/app-settings` 返回更新后的偏好；删除 `default-local` 返回 HTTP 422 `DEFAULT_CONNECTION_DELETE_FORBIDDEN`；`POST /api/app-settings/factory-reset` 返回默认偏好并移除测试连接与凭据。验收后可删除临时状态文件与目录。

### 本地 Provider 与目录选择验收

在 Go 仓库的 `backend/` 运行本地 Provider、目录选择服务、存储层与 HTTP 测试：

```powershell
go mod tidy
go test -v ./internal/provider/local ./internal/folderpicker ./internal/provider ./internal/storage ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

测试重点覆盖：

- 大目录列表返回全部直接子项。目录优先，名称按 Unicode 大小写折叠排序。根目录及子目录的元数据与 `can_rename` 字段符合契约。
- 越界路径（`../`、盘符、UNC 路径、NUL 字符）和根目录重命名拒绝。
- 符号链接、悬空链接目标与 Windows 目录联接（Junction）在列表占位与直接访问拒绝中的行为。
- 禁止覆盖已有文件、目录、悬空链接及独立硬链接；同条目仅大小写修改（含 macOS APFS NFD/NFC 规范化）。
- Windows 文件占用（`ERROR_SHARING_VIOLATION` / `winerror: 32`）、Unix 只读目录权限错误、OS 错误分类不重试，以及写后元数据确认失败返回 `RENAME_OUTCOME_UNKNOWN`。
- 草稿目录选择不修改状态文件与磁盘；绑定连接选择核对 `STORAGE_BUSY`、`STORAGE_CONNECTION_CHANGED` 与非本地连接校验。

在 Windows 或 macOS 桌面会话中验证原生目录选择器（需使用隔离的状态文件与临时目录）：

```powershell
$env:STORAGE_STATE_FILE = "$env:TEMP\rename-studio-test-settings.json"
$env:LOCAL_STORAGE_ROOT = "$env:TEMP\rename-studio-test-root"
go run ./cmd/rename-studio
```

在另一个终端触发草稿选择与连接根目录选择，分别测试「确认选择」与「取消」：

```powershell
curl.exe -i -X POST http://127.0.0.1:8000/api/local/folder-picker
curl.exe -i -X POST http://127.0.0.1:8000/api/storages/default-local/local/pick
```

预期结果：弹出系统原生目录选择框；取消时返回 HTTP 200 与 `"selected":false` 且保留原路径与原 `revision`；确认选择时 `/api/local/folder-picker` 仅返回所选绝对路径而不改写 `settings.json`，`/api/storages/default-local/local/pick` 更新 `default-local` 的 `root_path` 并递增 `revision`。

在 Windows 上，从前台浏览器的设置页打开草稿选择框，从工作台打开绑定连接选择框。检查弹窗显示在浏览器前、任务栏有入口，后端控制台未被唤到前台。双屏环境可为两块屏幕设置不同缩放比例，再把浏览器分别移到两块屏幕上重复操作，检查弹窗与浏览器位于同一显示器且文字清晰。取消后立即重新打开，检查第二次弹窗可以正常操作。

### 目录服务与缓存验收

在 Go 仓库的 `backend/` 运行目录缓存、目录服务并发竞态与 HTTP 接口测试：

```powershell
go test -v ./internal/directory ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

测试重点覆盖：

- 空目录与非空目录的独立 TTL、`max_entries` 容量上限、过期条目先于 LRU 淘汰以及同步清理祖先反向索引。
- 根 ID 别名命中、连接与 `revision` 隔离、返回副本防外部修改、路径别名重新解析仅缓存规范位置。
- 同代次并发未命中合并为单次驱动读取、部分等待者取消不影响同批读取、全部等待者退出后废弃读取不发布也不误删缓存、旧任务完成不移除替换 flight。
- `refresh`、`navigate`、`verify` 与 `cached` 四种模式语义，刷新结构变化推进代数围栏、父提示与祖先复用继承截止时间及冲突后无提示重试。
- `WithWrite` / `RenameCacheScope` 写后父目录修补（保留原截止时间与 `can_list_children`）、目录改名子树失效、未知结果整连接失效及异常/panic 保守清理。
- `POST /storages/{storage_id}/files/list` 与 `/api/storages/{storage_id}/files/list` 的请求校验、`refresh` + `reuse_ancestors` 模式路由、空目录 `"items":[]` 与忙碌状态 `409 STORAGE_BUSY`。

使用隔离的状态文件与临时目录启动服务后，可在另一个 PowerShell 终端验证本地目录列表接口：

```powershell
$env:STORAGE_STATE_FILE = "$env:TEMP\rename-studio-test-settings.json"
$env:LOCAL_STORAGE_ROOT = "$env:TEMP\rename-studio-test-root"
go run ./cmd/rename-studio
```

```powershell
curl.exe -i -X POST http://127.0.0.1:8000/api/storages/default-local/files/list -H "Content-Type: application/json" -d '{}'
curl.exe -i -X POST http://127.0.0.1:8000/api/storages/default-local/files/list -H "Content-Type: application/json" -d '{"location":{"kind":"path","value":"../outside"}}'
```

预期结果：根目录请求返回 HTTP 200 及完整 `DirectoryListing`（`provider: "local"`、`revision: 1`、`location: {"kind":"root"}`、`breadcrumbs: null`）；越界路径返回 HTTP 422 `VALIDATION_ERROR`。依赖真实云盘 ID 与分页的回归场景将在 OneDrive 和 Google Drive Provider 接入后补验。

### 重命名业务服务与前后端集成验收

在 Go 仓库的 `backend/` 运行重命名业务层、目录缓存协同与 HTTP 契约测试：

```powershell
go test -v ./internal/rename ./internal/httpapi ./internal/directory
go test ./...
go test -race ./...
go vet ./...
```

测试重点覆盖：

- 预览只读语义、已知目录单次读取复用、请求顺序决定规则上下文、重复 ID 与缺失项校验、多所有权冲突与大小写折叠、权限拒绝、`target_name` 分流、快照深拷贝与 TTL 过期、替换失败保留旧预览、跨连接释放保护与工厂重置并发围栏。
- 批量执行写前 `ModeVerify` 实时复核、`execution_started: false`、快照单次消费、进度阶段与 10 分钟保留、`B` / `C` 批次切分边界（7、21、40、41、61、1001）、乱序完成保序返回、不确定写入按 ID 核对无重放、核对期间暂停补组、未解未知停发并标记 `RENAME_NOT_ATTEMPTED`、调用方断开后后台继续完成全部批次并修补缓存，以及组异常/panic 排空收尾期间保持 `STORAGE_BUSY`。
- 单项直接执行独立契约、`RenameFile` 允许空显示路径、不消费预览、与批量共享单连接互斥、调用方断开后后台继续完成写入并修补目录缓存，以及写后父目录缓存修补、子树失效与未知结果整连接失效。

#### 使用现有 React 前端进行首次完整集成测试

在隔离的临时测试目录与临时状态文件下启动 Go 后端（避免修改真实用户目录和正式配置）：

```powershell
$testRoot = Join-Path $env:TEMP "rename-studio-e2e-files"
New-Item -ItemType Directory -Force -Path $testRoot | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $testRoot "folder-one") | Out-Null
"a" | Set-Content -NoNewline (Join-Path $testRoot "IMG_1.jpg")
"b" | Set-Content -NoNewline (Join-Path $testRoot "IMG_2.jpg")
"c" | Set-Content -NoNewline (Join-Path $testRoot "album_ipad.TxT")
"d" | Set-Content -NoNewline (Join-Path $testRoot "folder-one\child.txt")

$env:STORAGE_STATE_FILE = Join-Path $env:TEMP "rename-studio-e2e-settings.json"
$env:LOCAL_STORAGE_ROOT = $testRoot
cd Rename_Studio_GO\backend
go run ./cmd/rename-studio --debug
```

打开第二个 PowerShell 终端，运行前端检查并启动 Vite 开发服务器（自动将 `/api/*` 代理到 `http://127.0.0.1:8000`）：

```powershell
cd Rename_Studio_GO\frontend
npm ci
npm run check
npm run dev
```

在浏览器打开 `http://localhost:5173`，依次验证以下端到端流程：

1. **初始化与浏览**：工作台加载 `default-local` 连接与 8 条规则定义，正确展示测试目录中的文件夹与文件，可进入 `folder-one` 并返回上级。
2. **规则预览与替换**：勾选多个文件，依次添加补零、替换、大小写、序列编号或用户输入规则，确认实时预览结果随顺序变化且磁盘文件未被修改；制造重名冲突时界面标红并阻止执行。
3. **批量执行与进度**：修正规则后点击执行，核对进度条状态与最终逐项结果、磁盘实际文件名及文件内容未损坏；再测试仅大小写修改（如 `album_ipad.TxT` → `Album_iPad.txt`）与文件夹改名（子文件保持原样）。
4. **复核失效保护**：生成预览后，在外部资源管理器或终端手动改名/新建冲突文件，再点击执行，确认后端返回 `PREVIEW_EXPIRED` 且提示尚未开始写入并要求重新预览。
5. **单项快速改名**：对单个文件或文件夹触发行内直接改名，分别验证成功改名、同名提交、非法名称/重名冲突在界面内返回错误而不修改磁盘。
6. **目录选择与重置**：测试本地连接目录切换（确认与取消）、偏好设置修改与工厂重置，验证重置后旧预览与自定义偏好被清理。

验收完成后按 Ctrl+C 停止前后端服务，删除 `$env:TEMP\rename-studio-e2e-files` 与 `$env:TEMP\rename-studio-e2e-settings.json`。

### OneDrive Provider 与 OAuth 验收

在 Go 仓库的 `backend/` 运行云盘基础能力、OneDrive 认证与驱动、内置注册表及 HTTP 授权接口测试：

```powershell
go test -v ./internal/provider/cloud ./internal/provider/onedrive ./internal/provider ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

自动化测试重点覆盖：

- **共用云盘能力**：`Retry-After`（数值、HTTP 日期、零值、非法值与 `NaN`/`Inf`）、指数退避、连接级 `ConnectionCooldown` 延长与等待者取消、禁用 HTTP 重定向不转发 `Authorization`、读写差异化重试与写不确定映射、401 强制刷新与日志脱敏。
- **Microsoft OAuth**：`consumers` 租户授权地址与 S256 PKCE 参数、仅 `Disconnect` 清除凭据、`StartAuthorization` 保留既有连接、账号 ID 强校验与各类故障回滚、多协程并发令牌刷新合并单次请求、刷新吊销清理与临时失败保留，以及旧配置/写盘失败/忙碌回调保护。
- **Graph API 与 `$batch`**：OneDrive 专属名称校验、Graph 嵌套错误码（`nameAlreadyExists`、`resourceModified`、`accessDenied`）映射且不泄露上游消息、写 `$batch` 单批 20 与写并发 2、并发直接读元数据（读并发 3）、外层与子项 429 延长共享冷却、含不确定子项时禁止重发、分页同源与重复 ID 校验，以及结合 `directory.Service` 与 `rename.ExecuteService` 的目录提示、祖先复用、写前实时复核与 revision 失效。
- **授权 HTTP 契约**：`GET /storages/{storage_id}/auth/status`、`POST /storages/{storage_id}/auth/start`、`DELETE /storages/{storage_id}/auth/session`、`GET /auth/storage/callback` 在根路径与 `/api` 的状态码、回调 HTML `postMessage` 载荷、`<script>` 转义、一次性 `state` 消费与 `STORAGE_BUSY` 保护。
- **并发回归**。换号后旧账号的迟到刷新无法覆盖已保存凭据，Graph 缺少可用 `mail` 时使用 `userPrincipalName`，取消并发元数据读取后停止派发余下请求。

#### 使用测试账号进行真实 OneDrive 联调

在隔离的临时状态文件下启动 Go 后端与 React 前端（需提前在 Microsoft Entra 个人账号应用中配置回调地址 `http://localhost:8000/auth/storage/callback`）：

```powershell
$env:STORAGE_STATE_FILE = Join-Path $env:TEMP "rename-studio-onedrive-settings.json"
cd Rename_Studio_GO\backend
go run ./cmd/rename-studio --debug
```

在浏览器打开 `http://localhost:5173`，依次验证：

1. 新建 OneDrive 连接并填入测试 App ID，点击连接账号完成弹窗授权，确认回调页关闭后工作台显示账号名称与邮箱且 `settings.json` 不含 `access_token`。
2. 浏览根目录与多层子目录，测试面包屑跳转（缓存命中）与手动刷新，重启后端后确认首次请求自动用 `refresh_token` 刷新访问令牌并保持连接 `revision` 不变。
3. 在专用测试目录中执行规则预览、批量重命名（含超 20 项分批）与单项重命名，核对 OneDrive 名称校验提示、远端实际文件名以及断开账号后清除默认目录记录。

验收完成后断开测试账号并删除临时状态文件 `$env:TEMP\rename-studio-onedrive-settings.json`。

### Google Drive Provider 与 OAuth 验收

在 Go 仓库的 `backend/` 运行云盘基础能力、Google Drive 认证与驱动、跨 Provider 注册表及 HTTP 授权与改名接口测试：

```powershell
go test -v ./internal/provider/cloud ./internal/provider/googledrive ./internal/provider ./internal/httpapi
go test ./...
go test -race ./...
go vet ./...
```

自动化测试重点覆盖：

- **共用接口跨 Provider 兼容性**：验证 `local`、`onedrive` 与 `google_drive` 通过统一 `storage.Registry`、`storage.Manager`、`storage.Driver` 与 `storage.AuthService` 接口正确容纳差异，包括 `client_secret` 接受策略、执行批次上限（`20/1`、`20/2`、`40/2`）、名称大小写规范化、保留名与斜杠标题策略以及 `PathLocation` 拒绝边界。
- **Google OAuth 与密钥隔离**：双凭据（`client_id` + `client_secret`）配置门槛、S256 PKCE 与 `access_type=offline` / `prompt=consent select_account`、`/drive/v3/about` 账号校验、必选 `drive.metadata` scope 检查、重启单飞刷新（保留与轮换 `refresh_token`）、吊销与降权清理但保留 `client_secret`、临时故障保留授权、修改凭据使授权失效而仅改连接名保留会话、保存失败回滚、迟到回调与迟到刷新失败保护，以及 422 请求校验与错误响应不回显 `client_secret`。
- **Drive v3 分页、批处理与 My Drive 边界**：401/403（区分 `rateLimitExceeded`/`userRateLimitExceeded` 与权限拒绝）/404/400/429/503 错误分类与重试上界、空页续翻与不透明 `pageToken`、`incompleteSearch` 与重复 ID 拒绝、同名/含 `/` 目录真实祖先 ID、My Drive 边界校验（拒绝 Shared Drive、回收站项、快捷方式、无父目录与祖先环）、空目录实时权限核验、结构冲突失效提示重试、`GetMetadataMany` 100 项分批与畸形 `multipart/mixed` 截断/缺项/重复 ID 拒绝及后续 429 冷却保留。
- **读写执行与恢复**：大小写敏感预览冲突策略、写前实时 `ModeVerify` 复核、`RenameSingle` 直接 `PATCH` 无显示路径与 `actual_name` 上报、`RenameMany` 40 项分批与只重试明确拒绝（401/403 限流/429）子项、含未知子项停止重试同批其他被拒项、81 项丢包写入按 ID 核对恢复或停止派发并标记 `RENAME_NOT_ATTEMPTED`。

#### 使用测试账号进行真实 Google Drive 联调

在隔离的临时状态文件下启动 Go 后端与 React 前端（需提前在 Google Cloud OAuth 桌面/Web 客户端配置回调地址 `http://localhost:8000/auth/storage/callback` 并启用 Google Drive API）：

```powershell
$env:STORAGE_STATE_FILE = Join-Path $env:TEMP "rename-studio-gdrive-settings.json"
cd Rename_Studio_GO\backend
go run ./cmd/rename-studio --debug
```

在浏览器打开 `http://localhost:5173`，依次验证：

1. 新建 Google Drive 连接并填入测试 Client ID 与 Client Secret，确认界面与 `GET /storages` 返回 `has_client_secret: true` 且不泄露密钥；点击连接账号完成弹窗授权，确认 `settings.json` 仅保存 `refresh_token` 而不含 `access_token`。
2. 浏览 My Drive 根目录、空目录、同名目录及含 `/` 名称的子目录，验证面包屑跳转、手动刷新与重启后端后的自动令牌刷新（保持 `revision` 不变）。
3. 在专用测试目录中执行规则预览（验证区分大小写与保留已有重名）、批量重命名（含超过 40 项分批）与单项重命名，验证快捷方式与只读项被拦截，断开连接后确认保留 `client_secret` 并清除默认目录记录。

验收完成后断开测试账号并删除临时状态文件 `$env:TEMP\rename-studio-gdrive-settings.json`。

### React 前端

从仓库根目录打开另一个终端。安装依赖后可执行前端静态检查、测试、构建和 Vite 开发预览。

```powershell
cd frontend
npm ci
npm run check
npm run dev
```

Vite 默认使用 `http://localhost:5173`，并将 `/api` 代理到 `http://127.0.0.1:8000`，转发时移除前缀。业务联调需要可用的后端服务，具体检查见[前端测试](frontend/TEST.md)。浏览器扩展使用自己的锁文件和构建命令，见[扩展开发](browser-extensions/DEVELOPMENT.md)。
