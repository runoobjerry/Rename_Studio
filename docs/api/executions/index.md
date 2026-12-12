[API Reference](../README.md) · [通用约定](../common/conventions.md) · [共享错误](../common/errors.md)

相关定义：[资源对象与接口索引](index.md) · [StorageLocation](../common/locations.md) · [文件元数据](../common/files.md)。

<a id="executions"></a>
## 重命名执行

### 接口索引

| 接口名称 | HTTP 方法 | 路径 | 文档 |
| --- | --- | --- | --- |
| 获取执行进度 | `GET` | `/rename/progress/{preview_id}` | [获取执行进度](index.md#endpoint-get-rename-progress-preview-id) |
| 执行预览 | `POST` | `/rename/execute` | [执行预览](execute.md#endpoint-post-rename-execute) |
| 单项直接执行 | `POST` | `/storages/{storage_id}/rename/single/execute` | [单项直接执行](single.md#endpoint-post-storages-storage-id-rename-single-execute) |

### 对象：RenameExecuteResponse

表示批量执行的最终结果。

#### Attributes

| 字段 | 类型 | 必含 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `preview_id` | string | 是 | 否 | 执行的预览标识。 |
| `status` | string | 是 | 否 | `completed` 或 `incomplete`，含义见下表。 |
| `counts` | RenameResultCounts | 是 | 否 | 四种逐项状态的数量，按本次响应的 `items` 计算。 |
| `items` | array of ExecuteItem | 是 | 否 | 按预览顺序返回；实际完成顺序可能不同。 |

| `status` | 含义 |
| --- | --- |
| `completed` | 每项均已确认重命名或无需修改。 |
| `incomplete` | 至少一项失败、结果未知，或因执行停止而未提交。已确认成功项仍保留。 |

### 对象：SingleRenameExecuteResponse

表示单项直接执行的最终结果。

#### Attributes

| 字段 | 类型 | 必含 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `operation_id` | string | 是 | 否 | 请求 UUID 的标准字符串形式。 |
| `status` | string | 是 | 否 | `completed` 或 `incomplete`；单项成功为 `completed`，失败或未知为 `incomplete`。 |
| `counts` | RenameResultCounts | 是 | 否 | 四种逐项状态的数量，按本次响应的 `items` 计算。 |
| `items` | array of SingleExecuteItem | 是 | 否 | 当前固定为 1 个结果项。 |

### 对象：RenameResultCounts

表示本次响应中四种逐项状态的数量。字段均必定返回、不可空，无默认值，合计等于 `items` 长度。

#### Attributes

| 字段 | 类型 | 必含 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `renamed` | integer | 是 | 否 | 已确认重命名项数，≥ 0。 |
| `skipped` | integer | 是 | 否 | 跳过项数，包括无需修改和因执行停止而未提交的项目，≥ 0。 |
| `failed` | integer | 是 | 否 | 已确认未达到目标的项数，≥ 0。 |
| `unknown` | integer | 是 | 否 | 最终结果无法确认的项数，≥ 0。 |

<a id="execution-items"></a>
### 对象：ExecuteItem 与 SingleExecuteItem

两种结果项共用以下字段。`ExecuteItem.current_file` 为 [FileItem](../common/files.md#files)，`SingleExecuteItem.current_file` 为 [RenameFile](../common/files.md#files)。

#### Attributes

| 字段 | 类型 | 必含 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `file_id` | string | 是 | 否 | 原请求 ID，不因重命名后的身份变化而改写。 |
| `original_name` | string | 是 | 否 | 预览原名或单项请求携带的原名。 |
| `new_name` | string | 是 | 否 | 最终目标名。 |
| `status` | string | 是 | 否 | `renamed`、`skipped`、`failed` 或 `unknown`。单项当前返回 `renamed`、`failed` 或 `unknown`。 |
| `error` | string | 是 | 是 | 诊断信息，默认 `null`。 |
| `error_code` | string | 是 | 是 | [统一错误码](../common/errors.md#errors)，默认 `null`。 |
| `details` | object | 是 | 是 | 附加详情，包括[校验原因](../common/errors.md#validation-reasons)，默认 `null`。 |
| `actual_name` | string | 是 | 是 | 成功时为已确认名称，无需修改时为预览原名，失败时为已核实名称或 `null`。结果未知或因执行停止而未提交时为 `null`。默认 `null`。 |
| `current_file` | FileItem / RenameFile | 是 | 是 | 成功写入后确认的元数据；默认 `null`；写入结果见 `status`。 |

<a id="execution-outcomes"></a>
### 操作结果

逐项 `status` 表示执行结果，`error_code` 和 `details` 补充原因。

| `status` | 含义 |
| --- | --- |
| `renamed` | 已确认达到目标名。 |
| `skipped` | 无需修改，或因执行停止而跳过写入。后一种情况的 `details.reason` 为 `RENAME_NOT_ATTEMPTED`。 |
| `failed` | 已确认未达到目标；当前名称可能是原名或其他名称，已核实时由 `actual_name` 返回。 |
| `unknown` | 最终结果无法确认，需核对真实文件。 |

总体 `status` 表示本次操作是否全部完成，客户端使用 `counts` 和逐项状态展示各类结果。存在未知或缺失结果时，优先提示待核对；`details.stop_reason` 说明停止提交的原因。

`actual_name` 是已确认的当前名称，`new_name` 始终是请求目标。`current_file` 提供确认元数据；使用其返回 ID 更新文件身份。名称或元数据为 `null` 时，继续按 `status` 处理结果，按需重新读取文件信息。

出现未知写入时，暂停该执行新的写入并按文件 ID 核实。云盘写入遇到传输错误、HTTP 408 或 5xx 时，后端最多读取 3 次元数据。查到目标名则返回 `renamed`。若只查到其他名称或无法读取，保留 `unknown`，因为云盘可能仍在处理原请求。其他未知写入沿用单次核对，查到其他名称时返回 `failed`。

核对后仍为 `unknown` 时，停止后续写入，等待已发请求收尾。未提交项返回 `skipped`，并带有 `details.reason: RENAME_NOT_ATTEMPTED`。已确认成功项继续保留。

客户端收到 `unknown`、缺失结果项或丢失整个执行响应时，不自动重发。向发起操作的连接（同一 `revision`）和目录发出 `refresh: true` 并成功读取后解除待核对保护，恢复单项改名和批量预览。旧预览作废。切换目录清理当前选择和预览，最近修改记录与待核对保护继续保留。

以下为未知写入导致后续项目未提交的结果示例：

```json
{
  "file_id": "file-3",
  "original_name": "C.txt",
  "new_name": "Z.txt",
  "status": "skipped",
  "error": "Rename was not attempted before dispatch stopped",
  "error_code": "PROVIDER_ERROR",
  "details": {"reason": "RENAME_NOT_ATTEMPTED", "stop_reason": "RENAME_OUTCOME_UNKNOWN"},
  "actual_name": null,
  "current_file": null
}
```

### 对象：RenameProgress

表示批量执行的阶段与已定案数量。最终逐项结果见执行响应。

#### Attributes

| 字段 | 类型 | 必含 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `preview_id` | string | 是 | 否 | 预览标识。 |
| `total` | integer | 是 | 否 | 名称变化的预览项目数，≥ 0。 |
| `processed` | integer | 是 | 否 | 已定案项目数，≥ 0，包括失败和最终未尝试项。初始为 `0`。 |
| `phase` | string | 是 | 否 | 阶段，见下表；初始为 `waiting`。 |
| `error` | string | 是 | 是 | 请求异常终止时的诊断信息。 |

| `phase` | 含义 |
| --- | --- |
| `waiting` | 预览存在，尚未开始执行。 |
| `validating` | 执行前复核。 |
| `renaming` | 写入目标名称。 |
| `finished` | 执行响应已就绪，可能为 `completed` 或 `incomplete`。 |
| `failed` | 执行请求复核失败、异常或中断；最终结果由执行响应或文件核对取得。 |

`phase` 和 `processed` 用于展示执行阶段与已定案数量。逐项结果从执行响应取得；响应丢失时进入待核对流程。

<a id="endpoint-get-rename-progress-preview-id"></a>
### 获取执行进度

读取批量执行的当前进度。

`GET /rename/progress/{preview_id}`

#### Parameters

路径参数 `preview_id`：string，必填，不可空，服务端预览标识。

#### Returns

HTTP 200，返回 `RenameProgress`。有效预览执行前为 `waiting`；执行结束后进度保留 10 分钟。客户端据此更新进度展示，并按执行响应展示逐项结果。

#### Request / Response 示例

```http
GET /rename/progress/4db956a6-c583-47af-bcde-9ea71312fc36
```

```json
{
  "preview_id":"4db956a6-c583-47af-bcde-9ea71312fc36",
  "total":1,
  "processed":1,
  "phase":"finished",
  "error":null
}
```

#### Errors

- 404 `PREVIEW_NOT_FOUND`：进度已清理且无可用预览，或 ID 无效。停止轮询；已提交的写入通过执行响应或真实文件核对结果。
- 409 `PREVIEW_EXPIRED`：尚未执行的预览过期。重新预览。
