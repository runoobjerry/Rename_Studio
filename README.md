<div align="center">
  <img src="extensions/browser/icons/brand/brand-mark-128.png" alt="Rename Studio Logo" width="96" />
  <h1>Rename Studio</h1>
  <p>一款支持本地和云端文件的跨平台批量格式化文件重命名 WebUI 程序</p>

  <p>
    <a href="https://github.com/runoobjerry/Rename_Studio/releases/tag/v1.0.0-alpha4"><img src="https://img.shields.io/badge/Version-v1.0.0--alpha4-10B981?style=flat-square&logo=github&logoColor=white" alt="Version v1.0.0-alpha4" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0-3B82F6?style=flat-square" alt="License AGPL-3.0" /></a>
    <img src="https://img.shields.io/badge/Platform-Windows%20x64%20%7C%20macOS%20ARM64-64748B?style=flat-square" alt="Platform Windows x64 | macOS ARM64" />
  </p>
  <p>
    <img src="https://img.shields.io/badge/Go-1.26.0-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26.0" />
    <img src="https://img.shields.io/badge/React-18.3.1-61DAFB?style=flat-square&logo=react&logoColor=black" alt="React 18.3.1" />
    <img src="https://img.shields.io/badge/TypeScript-5.9.3-3178C6?style=flat-square&logo=typescript&logoColor=white" alt="TypeScript 5.9.3" />
    <img src="https://img.shields.io/badge/MUI-9.4.0-007FFF?style=flat-square&logo=mui&logoColor=white" alt="MUI 9.4.0" />
    <img src="https://img.shields.io/badge/Vite-5.4.21-646CFF?style=flat-square&logo=vite&logoColor=white" alt="Vite 5.4.21" />
  </p>

  <p>
    <a href="./README.md"><img alt="简体中文文件" src="https://img.shields.io/badge/简体中文-d9d9d9"></a>
    <a href="./README_EN.md"><img alt="README in English" src="https://img.shields.io/badge/English-d9d9d9"></a>
  </p>
</div>

---

章节：[特性](#特性) · [兼容性](#兼容性) · [快速开始](#快速开始) · [开发与源码文档](#开发与源码文档) · [许可与免责声明](#许可与免责声明)

## 特性

### 云存储支持

当前支持下列第三方云盘，可授权和配置多个账号。

- OneDrive 个人版
- Google Drive
- 百度网盘

### 自定义规则链

目前支持填充、替换、移除、插入、删除、大小写、序列编号与自定义输入命名规则，可在按编辑器中调整顺序进行组合使用。

## 兼容性

| 项目 | 最低要求或支持范围 |
| --- | --- |
| 浏览器 | Chrome 117+、Edge 121+、Firefox 121+、Safari 17.0+（macOS） |
| 平台 | Windows 10+ x64（`windows/amd64`）、macOS 12.0+ Apple Silicon（`darwin/arm64`）；其他架构和系统需自行编译验证 |

> 浏览器最低版本依据当前 MUI 9 的[官方支持版本](https://mui.com/material-ui/migration/upgrade-to-v9/#supported-browsers-and-versions)及项目使用的现代浏览器 API。

## 快速开始

发布包提供内嵌前端资源的单一可执行文件，无需额外安装运行环境。

### 下载与安装

1. 从 [GitHub Releases](https://github.com/runoobjerry/Rename_Studio/releases) 下载对应平台的发布包
2. **Windows**（Windows 10+）：将 ZIP 完整解压到可写目录（内含 `Rename Studio.exe`）。
3. **macOS**（macOS 12.0+）：打开 `.dmg` 并将 `Rename Studio.app` 拖入 `Applications` 目录。

### 启动程序

- **Windows**：双击 `Rename Studio.exe` 启动。后端在后台常驻运行，系统托盘会显示应用图标（单击图标可打开 WebUI）。

- **macOS**：双击 `Rename Studio.app` 启动。后端在后台常驻运行，顶部菜单栏会显示应用图标。

程序在 `127.0.0.1:8000` 不被占用的情况下，自动打开默认浏览器访问 `http://localhost:8000`。再次启动程序时，若检测到实例已在运行，会直接唤起浏览器页面。

### 安全退出与升级

- **安全退出**：Windows 右键系统托盘图标选择 **退出**；macOS 在顶部菜单栏点击应用图标选择 **退出**。退出前程序会等待已发出的重命名写入与状态保存完成；关闭浏览器标签页不会停止后端服务。
- **配置与升级**：Windows 默认将 `settings.json` 与 `.runtime/logs/` 保存在可执行文件同级目录；macOS `.app` 默认保存在 `~/Library/Application Support/Rename Studio`。升级时先安全退出运行中的实例，再替换应用或可执行文件即可。

## 开发与源码文档

- 环境搭建、运行检查、二进制构建与发布流程见[开发与发布](docs/DEVELOPMENT.md)与[启动与日志](docs/LAUNCHER.md)。
- 系统架构、后端架构、HTTP 契约、前后端测试与浏览器扩展说明见[开发文档索引](docs/README.md)。
- 浏览器扩展安装与使用见[浏览器扩展 README](docs/browser-extensions/README.md)。
- AI Agent 协作规范见[项目协作规则](AGENTS.md)。

## 许可与免责声明

本项目按 [GNU AGPL v3](LICENSE) 提供。批量重命名会修改真实文件，操作前请备份重要数据；项目与 Microsoft 等第三方服务商无官方关联，第三方服务的可用性与条款由其提供方决定；请妥善保护本地凭据与账号授权。完整说明见[隐私政策](https://github.com/runoobjerry/Rename_Studio/wiki/Privacy-Policy)。
