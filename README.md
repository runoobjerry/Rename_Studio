# Rename Studio

Rename Studio 是一款文件重命名 WebUI 程序，支持本地目录、OneDrive 个人账号与 Google Drive「我的云端硬盘」批量重命名。发布版将前端静态资源内嵌到单一可执行文件中，无需安装额外运行时。

章节：[特性](#特性) · [兼容性](#兼容性) · [快速开始](#快速开始) · [开发与源码文档](#开发与源码文档) · [许可与免责声明](#许可与免责声明)

## 特性

- **本地和云支持**：支持本地目录、OneDrive 个人版与 Google Drive「我的云端硬盘」多连接独立配置与授权。
- **批量与单项重命名**：支持批量规则链改名与单项快速改名，按连接与资源隔离执行占用。
- **自定义规则链**：支持填充、替换、移除、插入、删除、大小写、序列编号与「自定义」，按编辑器中的顺序应用。
- **预览与写前复核**：预览不修改文件，批量执行前实时复核目录状态、名称合法性与冲突。

## 兼容性

正式支持 **Windows 和 macOS**，Linux 或移动端未经测试。

| 项目 | 最低要求或支持范围 |
| --- | --- |
| 运行时 | 单文件可执行程序，无需额外安装运行环境，程序所在目录（或 `--data-dir` 目录）须可写 |
| 前端浏览器 | Chrome 117+、Edge 121+、Firefox 121+、Safari 17.0+（macOS） |
| 自动发布平台 | Windows x64（`windows/amd64`）、macOS Apple Silicon（`darwin/arm64`）；其他架构需自行编译验证 |
| 网络 | 本地文件操作可离线使用；云盘授权与目录操作需要联网 |

> 浏览器最低版本依据当前 MUI 9 的[官方支持版本](https://mui.com/material-ui/migration/upgrade-to-v9/#supported-browsers-and-versions)及项目使用的现代浏览器 API。

## 快速开始

1. 将对应平台的发布包完整解压到可写目录（Windows 为 `rename-studio.exe`，macOS 为 `rename-studio`）。
2. 启动程序：
   - **Windows**：双击 `rename-studio.exe`，或在 PowerShell 中运行 `.\rename-studio.exe`。
   - **macOS**：首次若无执行权限，先在终端执行 `chmod +x /完整路径/rename-studio`，再执行 `/完整路径/rename-studio` 或双击运行。
3. 程序在 `127.0.0.1:8000` 就绪后，会自动打开默认浏览器访问 `http://localhost:8000`。
4. 再次启动可执行文件检测到同目录实例已在运行时，会直接唤起浏览器页面，不会因端口占用报错。
5. 保持运行终端打开，按 **Ctrl+C** 安全退出；退出前会等待已发出的重命名写入和状态保存完成。

常用启动参数：`--debug`（记录调试日志）、`--no-log`（关闭文件日志）、`--no-browser`（不自动打开浏览器）、`--data-dir <目录>`（指定配置与 `.runtime` 日志目录）、`--version`（查看版本）。用户状态 `settings.json` 与日志 `.runtime/logs/` 默认保存在可执行文件同级目录，升级时先安全退出再替换可执行文件即可保留配置。详细说明见[发布包启动与日志](docs/LAUNCHER.md)。

## 开发与源码文档

- 环境搭建、Go 检查、单二进制打包与前后端联调见[开发与发布](docs/DEVELOPMENT.md)与[发布包启动与日志](docs/LAUNCHER.md)。
- 系统架构、后端架构、HTTP 契约、前后端测试与浏览器扩展说明见[开发文档索引](docs/README.md)。
- 浏览器扩展安装与使用见[浏览器扩展 README](docs/browser-extensions/README.md)。
- AI Agent 协作规范见[项目协作规则](AGENTS.md)。

## 许可与免责声明

本项目按 [GNU AGPL v3](LICENSE) 提供。批量重命名会修改真实文件，操作前请备份重要数据；执行失败不自动回滚，当前不提供持久化历史撤销功能。
