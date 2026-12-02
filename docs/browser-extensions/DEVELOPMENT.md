# 浏览器扩展开发

[文档索引](../README.md) · [扩展 README](README.md) · [扩展架构](ARCHITECTURE.md) · [本体开发环境](../DEVELOPMENT.md) · [本体发布流程](../DEVELOPMENT.md#发布流程)

本页维护浏览器扩展的源码构建、本地调试、回归验证、版本管理与独立发布流程。模块职责、消息协议与安全约束见[扩展架构](ARCHITECTURE.md)，最终用户安装方式见 [README](README.md#快速开始)。以下依赖安装、测试、构建与浏览器验收由用户执行，AI 权限边界见[根级指令](../../AGENTS.md#验证与交付)。

章节：[环境与构建](#环境与构建) · [本地加载与调试](#本地加载与调试) · [验证](#验证) · [版本管理](#版本管理) · [发布](#发布)

## 环境与构建

需要 Node.js 22.12 或更新版本与 npm。本体开发环境按[开发环境](../DEVELOPMENT.md#环境与开发启动)准备；仅安装已发布的扩展 ZIP 时无需本地构建。

在仓库的 `extensions/browser/` 目录执行（示例使用 PowerShell，macOS 终端可执行相同命令）：

```powershell
npm ci
npm run build:dev
```

| 构建命令 | 产物目录（相对扩展目录） | 配套本体地址 |
| --- | --- | --- |
| `npm run build:dev` | `dist/development` | `http://localhost:5173`，Vite 开发页面 |
| `npm run build` | `dist/production` | `http://localhost:8000`，本体发布模式 |

扩展与本体共享仓库，但依赖、构建产物与版本号独立管理。构建入口见 [scripts/build.mjs](../../extensions/browser/scripts/build.mjs)；不要手动修改构建产物来切换本体地址，`dist/` 目录不提交至 Git。

## 本地加载与调试

1. 在 `chrome://extensions` 或 `edge://extensions` 启用开发者模式，点击「加载已解压的扩展」，选择对应的构建目录。
2. 启动配套模式的本体服务，仅保留一个可用的本体标签页；不要同时启用开发版与发布版扩展。
3. 刷新已打开的云盘网页，进入支持的普通目录后检查页面跳转。
4. 修改源码后重新执行构建，在扩展管理页点击「重新加载」，再刷新云盘网页。浏览器不会自动加载源码变化；本体页面会在跳转时恢复消息接收。

调试时，在扩展管理页检查 Service Worker 日志，在云盘页面检查浮动按钮与路径提取问题，在本体页面检查工作区导航与目录读取错误。提交问题反馈时记录浏览器版本、扩展版本、本体版本、页面类型、错误码与复现步骤，不记录 Token、Cookie 或原始页面上下文。

## 验证

### 自动化检查入口

扩展自动化测试复用前端目录的 Vitest。先在仓库的 `frontend/` 目录执行 `npm ci`，再在同一目录运行：

```powershell
node ./node_modules/vitest/vitest.mjs run --config ../extensions/browser/vitest.config.mjs
npm test -- src/integrations/browser/browserBridge.test.ts src/integrations/browser/navigation.test.ts src/WorkspaceApp.externalNavigation.test.tsx
```

[扩展测试](../../extensions/browser/tests)覆盖网页提取、边界校验、消息传输、内容脚本与按钮行为；本体前端测试覆盖消息桥、连接匹配与工作区导航。涉及目录 HTTP 契约或 Provider 变更时，一并执行[前端测试](../frontend/TEST.md)与[Go 后端检查](../DEVELOPMENT.md#go-后端)。完成代码变更后，运行对应构建命令并从产物目录加载扩展，在真实浏览器中核对网页按钮、账号匹配与目标目录打开流程。

## 版本管理

扩展版本仅支持数字三段式（`X.Y.Z`），不支持预发布后缀，且每段取值范围为 `0` 至 `65535`（不能全为 `0`）。在仓库根目录执行以下命令，将 `X.Y.Z` 替换为目标扩展版本：

```powershell
node scripts/set-version.mjs X.Y.Z --target browser --dry-run
node scripts/set-version.mjs X.Y.Z --target browser
node scripts/set-version.mjs X.Y.Z --target browser --check
```

[set-version.mjs](../../scripts/set-version.mjs) 使用 Node.js 内置模块同步 `extensions/browser/manifest.json`、`extensions/browser/package.json` 与 `extensions/browser/package-lock.json` 的版本，不修改本体版本。若 `--check` 失败，先修复版本不一致，再提交或发布。消息协议版本独立维护，软件版本升级不自动递增消息版本，兼容约束见[扩展架构](ARCHITECTURE.md#消息与生命周期)。

## 发布

扩展通过 [Release Browser Extension](../../.github/workflows/browser-release.yml) 独立发布，不打入本体发布 ZIP，Chrome 与 Edge 共用同一发布包。发布本体时无需重发扩展，更新扩展时也无需重发本体。

首次启用自动发布前，确认工作流已合入默认分支，且仓库已启用 GitHub Actions 与工作流声明的发布权限。工作流使用内置 `GITHUB_TOKEN`，无需商店凭据或额外 PAT。

| 触发方式 | 产出结果 |
| --- | --- |
| Actions → Release Browser Extension → Run workflow，选择待验收分支 | 下载 `browser-package-vX.Y.Z` Artifact，获取 ZIP 与校验和；不创建 Release |
| 推送 `browser-vX.Y.Z` 标签 | 版本检查与构建通过后创建 Release 草稿，附带独立 ZIP 与校验和；不设为仓库 Latest |

发布由维护者按以下步骤完成，提交、分支推送、标签推送及公开权限遵守[项目 Git 权限](../../AGENTS.md#git-权限)：

1. 更新扩展版本，完成[自动化检查与真实浏览器验收](#验证)，准备更新说明，经审查后合入 `main`。合入前可通过 Actions 手动试跑待验收分支。
2. 确认目标提交与 `node scripts/set-version.mjs X.Y.Z --target browser --check` 结果一致后，为目标提交创建 `browser-vX.Y.Z` 标签并推送标签；普通分支推送不触发发布，标签版本必须与扩展版本一致。
3. 确认 Actions 运行成功并打开生成的 Release 草稿。工作流仅校验版本、构建与包内资源，不执行扩展或本体回归测试，也不替代真实浏览器验收。
4. 下载草稿附件 `Rename_Studio-Browser-vX.Y.Z.zip` 与 `SHA256SUMS.txt`，核对压缩包的 SHA-256 校验和。Windows 可运行 `Get-FileHash -Algorithm SHA256 .\Rename_Studio-Browser-vX.Y.Z.zip`，macOS 可运行 `shasum -a 256 Rename_Studio-Browser-vX.Y.Z.zip`。
5. 按 [README](README.md#快速开始) 从草稿 ZIP 安装并验收，确认 ZIP 根目录直接包含 `manifest.json`，并在草稿正文补充本次变更与**实际验收的本体版本**。
6. 核对附件、更新说明与验收结果无误后，由维护者手动点击「Publish release」。保持不将扩展设为仓库 Latest，避免覆盖本体下载入口。
