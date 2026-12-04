<div align="center">
  <img src="extensions/browser/icons/brand/brand-mark-128.png" alt="Rename Studio Logo" width="96" />
  <h1>Rename Studio</h1>
  <p>A cross-platform WebUI for batch file renaming across local folders, OneDrive Personal, and Google Drive "My Drive"</p>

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

Sections: [Features](#features) · [Compatibility](#compatibility) · [Quick Start](#quick-start) · [Development & Documentation](#development--documentation) · [License & Disclaimer](#license--disclaimer)

## Features

- **Local & Cloud Support**: Supports independent configuration and authorization across multiple connections for local folders, OneDrive Personal, and Google Drive "My Drive".
- **Batch & Single Rename**: Supports rule-chain batch renaming and quick single-item renaming with execution locking isolated by connection and resource.
- **Custom Rule Chains**: Supports Padding, Replace, Remove, Insert, Delete, Case, Serialize, and Custom rules applied in the order defined in the editor.
- **Preview & Pre-Write Verification**: Provides live rename previews and verifies directory state, filename validity, and naming conflicts before batch execution.

## Compatibility

| Item | Minimum Requirement or Supported Scope |
| --- | --- |
| Browser | Chrome 117+, Edge 121+, Firefox 121+, Safari 17.0+ (macOS) |
| Platform | Windows x64 (`windows/amd64`), macOS Apple Silicon (`darwin/arm64`); other architectures and operating systems require building and verifying from source |
| Network | Local file operations work offline; cloud authorization and directory operations require an internet connection |

> Minimum browser versions are based on the [MUI 9 supported browsers](https://mui.com/material-ui/migration/upgrade-to-v9/#supported-browsers-and-versions) and modern browser APIs used by the project.

## Quick Start

Release packages provide a single standalone executable with embedded frontend assets, requiring no additional runtime installation.

### 1. Download & Install

1. Download the release package for your platform from [GitHub Releases](https://github.com/runoobjerry/Rename_Studio/releases) (`Rename_Studio-v...-windows-amd64.zip` for Windows, or `Rename_Studio-v...-darwin-arm64.dmg` for macOS; the auto-generated GitHub Source code ZIP does not include built frontend assets).
2. **Windows**: Extract the full ZIP archive into a writable directory (contains `Rename Studio.exe`).
3. **macOS** (macOS 12.0+): Open the `.dmg` image and drag `Rename Studio.app` into `Applications`.

### 2. Launch

- **Windows**: Double-click `Rename Studio.exe`. The backend runs in the background without opening a terminal window, and a system tray icon appears (left-click to open WebUI; right-click for **Open WebUI** and **Quit**). For debug logs, run `& '.\Rename Studio.exe' --debug` in PowerShell and inspect `app.log` under `.runtime/logs/`.

- **macOS**: Double-click `Rename Studio.app`. The backend runs in the background without opening a Terminal window, and a menu bar icon appears with **Open WebUI** and **Quit** actions.

Once ready on `127.0.0.1:8000`, the application automatically opens your default browser at `http://localhost:8000`. Launching the app again while an instance is already running brings up the browser page directly without reporting a port conflict.

### 3. Safe Shutdown & Upgrade

- **Safe Shutdown**: On Windows, right-click the system tray icon and choose **Quit**; on macOS, click the menu bar icon and choose **Quit**. Before shutting down, the application waits for in-flight rename writes and state persistence to finish. Closing the browser tab does not stop the backend service.
- **Data & Upgrades**: On Windows, `settings.json` and `.runtime/logs/` are stored alongside the executable by default; on macOS, the `.app` stores them in `~/Library/Application Support/Rename Studio`. To upgrade, safely shut down the running instance and replace the app or executable while keeping your existing configuration.

### 4. Common Launch Flags

| Flag | Description |
| --- | --- |
| `--debug` | Record `DEBUG`-level diagnostic logs |
| `--no-log` | Disable file logging (cannot be combined with `--debug`) |
| `--no-browser` | Do not automatically open the default browser when ready |
| `--data-dir <dir>` | Specify the directory for configuration and `.runtime` logs |

For more details on runtime boundaries, single-instance behavior, and logging, see [Launcher & Logging](docs/LAUNCHER.md) (in Chinese).

## Development & Documentation

- Environment setup, Go checks, single-binary packaging, and full-stack local development: [Development & Release](docs/DEVELOPMENT.md) and [Launcher & Logging](docs/LAUNCHER.md) (in Chinese).
- System architecture, backend architecture, HTTP contracts, testing guides, and browser extension documentation: [Documentation Index](docs/README.md) (in Chinese).
- Browser extension installation and usage: [Browser Extension README](docs/browser-extensions/README.md) (in Chinese).
- AI agent collaboration rules: [AGENTS.md](AGENTS.md) (in Chinese).

## License & Disclaimer

This project is licensed under [GNU AGPL v3](LICENSE). Batch renaming modifies real files—back up important data before making changes. This project is not officially affiliated with Microsoft or other third-party service providers. Availability and terms of third-party services are governed by their respective providers; keep your local credentials and account authorizations secure. For full details, see the [Privacy Policy](https://github.com/runoobjerry/Rename_Studio/wiki/Privacy-Policy).
