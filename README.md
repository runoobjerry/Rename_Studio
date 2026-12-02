# Rename Studio

Rename Studio 是一款文件重命名 WebUI 程序，支持本地目录、OneDrive 个人账号与 Google Drive（My Drive）批量重命名。Go 后端已取代原 Python 后端，将 WebUI 静态资源内嵌到单文件可执行程序中，无需安装 Python 或额外运行时。

## 快速开始（单文件发布版）

1. 将对应平台的发布包完整解压到可写目录（Windows 为 `rename-studio.exe`，macOS 为 `rename-studio`）。
2. 启动程序：
   - **Windows**：双击 `rename-studio.exe`，或在 PowerShell 中运行 `.\rename-studio.exe`。
   - **macOS**：首次若无执行权限，先在终端执行 `chmod +x /完整路径/rename-studio`，再执行 `/完整路径/rename-studio` 或双击运行。
3. 程序在 `127.0.0.1:8000` 就绪后，会自动打开默认浏览器访问 `http://localhost:8000`。
4. 再次双击可执行文件检测到同目录实例已在运行时，会直接唤起浏览器页面，不会重复占端口报错。
5. 保持运行终端打开，按 **Ctrl+C** 安全退出；退出前会等待在途重命名写入和状态保存完成。

常用启动参数：`--debug`（记录调试日志）、`--no-log`（关闭文件日志）、`--no-browser`（不自动打开浏览器）、`--data-dir <目录>`（指定配置与 `.runtime` 日志目录）、`--version`（查看版本）。用户状态 `settings.json` 与日志 `.runtime/logs/` 默认保存在可执行文件同级目录，升级时替换可执行文件即可保留配置。

## 开发与源码文档

- 环境搭建、Go 检查、单二进制打包与前后端联调见 [开发环境](docs/DEVELOPMENT.md) 与 [启动与发布说明](docs/LAUNCHER.md)。
- 架构边界、HTTP 契约、前端与浏览器扩展说明见 [开发文档索引](docs/README.md)，阶段验收状态见 [迁移进度](docs/migration/PROGRESS/index.md)。
- 浏览器扩展接入方式见 [浏览器扩展 README](docs/browser-extensions/README.md)。

## 许可与免责声明

本项目按 [GNU AGPL v3](LICENSE) 提供。批量重命名会修改真实文件，操作前请备份重要数据。已发布的原 Python 版见 [原项目仓库](https://github.com/runoobjerry/Rename_Studio)。
