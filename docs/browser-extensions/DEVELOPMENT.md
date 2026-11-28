# 浏览器扩展开发

[文档索引](../README.md) · [扩展 README](README.md) · [扩展架构](ARCHITECTURE.md) · [本体开发环境](../DEVELOPMENT.md)

本页维护扩展构建、调试和验证步骤。已发布版本的安装说明见 [README](README.md#快速开始)。以下安装、测试、构建与浏览器验收由用户执行，权限见[根级指令](../../AGENTS.md#验证与交付)。

## 环境与构建

需要 Node.js 22.12 或更新版本和 npm。开发环境见[工具要求](../DEVELOPMENT.md)。

在仓库的 `extensions/browser` 目录执行：

```powershell
npm ci
npm run build:dev
```

| 构建命令 | 产物目录（相对扩展目录） | 配套本体地址 |
| --- | --- | --- |
| `npm run build:dev` | `dist/development` | `http://localhost:5173`，Vite 开发页面 |
| `npm run build` | `dist/production` | `http://localhost:8000`，本体发布地址 |

扩展与本体共享仓库，依赖、构建和软件版本独立管理。构建入口见 [scripts/build.mjs](../../extensions/browser/scripts/build.mjs)，不要手改产物来切换地址；`dist/` 不提交 Git。

## 本地加载与调试

包含目录读取的联调需要可用的本体服务。Go 后端的实现状态见[迁移进度](../migration/PROGRESS/index.md)。

1. 在 `chrome://extensions` 或 `edge://extensions` 启用开发者模式，点击“加载已解压的扩展”，选择对应构建目录。
2. 启动配套模式的本体，只保留一个可用标签页；开发版与发布版扩展不要同时启用。
3. 刷新已打开的云盘网页，进入支持的普通目录后检查跳转。
4. 修改源码后重新构建，在扩展管理页点击“重新加载”，再刷新云盘网页。浏览器不会自动加载源码变化；本体页可在跳转时恢复消息接收。

调试时从扩展管理页检查 service worker，从云盘页检查按钮和提取问题，从本体页检查导航及目录读取错误。反馈记录浏览器、扩展和本体版本、页面类型、错误码和操作步骤，不记录 Token、Cookie 或原始页面上下文。

## 验证

### 自动化检查入口

扩展测试使用前端的 Vitest。先在仓库 `frontend` 目录执行 `npm ci`，再在该目录运行：

```powershell
node ./node_modules/vitest/vitest.mjs run --config ../extensions/browser/vitest.config.mjs
npm test -- src/integrations/browser/browserBridge.test.ts src/integrations/browser/navigation.test.ts src/WorkspaceApp.externalNavigation.test.tsx
```

[扩展测试](../../extensions/browser/tests)覆盖网页提取、边界校验、传输、内容脚本与按钮行为。前端测试覆盖消息桥、连接匹配和工作区导航。接口或 Provider 变更需一并检查[前端](../frontend/TEST.md)和[后端](../DEVELOPMENT.md#go-后端)。联调时从构建产物加载扩展，核对网页按钮、账号匹配和目标目录打开流程。

## 发布

Go 仓库当前提供本地扩展构建入口。扩展版本脚本和独立发布工作流在固定 Python 基线中。消息版本由协议兼容性决定，见[消息与生命周期](ARCHITECTURE.md#消息与生命周期)。[Python 基线扩展发布流程](https://github.com/runoobjerry/Rename_Studio/blob/e3cffab2054219c19fdf1cea7cf5a0191e6a505e/docs/browser-extensions/DEVELOPMENT.md#发布)
