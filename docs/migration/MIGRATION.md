# 后端迁移说明

[文档索引](../README.md) · [Go 后端架构](ARCHITECTURE.md) · [迁移决策](DECISIONS.md) · [阶段进度](PROGRESS.md)

将 Rename Studio 的 Python 后端迁移到 Go。兼容范围包括现有业务行为、[HTTP 契约](../api/README.md)、[安全约束](../ARCHITECTURE.md#业务与安全不变量)、React 前端、浏览器扩展和用户持久化格式。

## Python 参考基线

| 项目 | 记录 |
| --- | --- |
| 参考仓库 | 相对 Go 仓库根目录的 `../Rename_Studio` |
| 固定提交 | [`e3cffab2054219c19fdf1cea7cf5a0191e6a505e`](https://github.com/runoobjerry/Rename_Studio/tree/e3cffab2054219c19fdf1cea7cf5a0191e6a505e) |
| 提交说明 | `feat(rules): add case conversion rule (#16)` |

按固定提交阅读 Python 的 `backend/app/`、`backend/tests/`、`docs/backend/` 及发布相关文件。PowerShell 中从 Go 仓库根目录可读取相应的 Git 对象。

```powershell
git -C ../Rename_Studio show e3cffab2054219c19fdf1cea7cf5a0191e6a505e:backend/app/main.py
```

## 仓库内容

| 内容 | 在目标仓库中的状态 |
| --- | --- |
| React 前端和浏览器扩展 | 保留基线源码、资源、测试和锁文件。前端开发检查见[迁移决策](DECISIONS.md#前端开发检查) |
| HTTP 契约、客户端文档和许可证 | 延续基线内容，补充 Go 开发与迁移导航 |
| Python 后端、测试、启动器、发布脚本及相关工作流 | 在固定基线中供只读对照 |
| 本地状态、凭据、日志、缓存及构建产物 | 保存在各自的本地环境 |
