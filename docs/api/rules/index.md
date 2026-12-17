[API Reference](../README.md) · [通用约定](../common/conventions.md) · [共享错误](../common/errors.md)

相关定义：[资源对象与接口索引](index.md) · [StorageLocation](../common/locations.md)。

<a id="rules"></a>
## 规则

### 接口索引

| 接口名称 | HTTP 方法 | 路径 | 文档 |
| --- | --- | --- | --- |
| 列出规则定义 | `GET` | `/rules` | [列出规则定义](list.md#endpoint-get-rules) |

### 对象：RuleDefinition

描述可用于预览的规则类型及其配置。

#### Attributes

| 字段 | 类型 | 可空 | 说明 |
| --- | --- | --- | --- |
| `type` | string | 否 | 稳定类型。当前为 `padding`、`replace`、`remove`、`insert`、`delete`、`case`、`serialize`、`user_input`。 |
| `config_schema` | object | 否 | 配置的 JSON Schema。 |

规则名称和说明由前端按 `type` 查找翻译。

<a id="rule-spec"></a>
### 对象：RuleSpec

用于预览请求。按数组顺序执行；禁用的规则不解析配置、不执行，但仍计入 20 条上限。

#### Attributes

| 字段 | 类型 | 必填 | 可空 | 说明 |
| --- | --- | --- | --- | --- |
| `type` | string | 是 | 否 | 至少 1 个字符；启用时须为已注册类型。 |
| `enabled` | boolean | 否 | 否 | 默认 `true`。 |
| `config` | object | 否 | 否 | 默认 `{}`；启用时须符合对应配置。 |

<a id="rule-configs"></a>
### 规则配置对象

空文本指 `""`。纯空白字符串按原文处理。跳过规则时保留当前名称，继续后续规则。长度和索引以 Unicode 码点计算，组合标记单独计数。文件扩展名指最后一个句点起的后缀。以句点开头且无其他句点的名称视为无扩展名。文件夹始终处理完整名称。

#### padding

补齐名称或其中的数字，默认保留文件扩展名。

| 字段 | 类型 | 必填 | 可空 | 默认值与约束 |
| --- | --- | --- | --- | --- |
| `mode` | string | 是 | 否 | `number` 或 `text`。数字模式对每段 ASCII 数字独立补零。 |
| `length` | integer | 是 | 否 | 1–255；达到此长度后不截断。 |
| `fill_character` | string | 否 | 否 | 默认 `""`，最多 1 个字符；文本模式为空时跳过。数字模式不使用此值。 |
| `side` | string | 否 | 否 | 默认 `left`；`left` 或 `right`，仅用于文本模式。 |
| `ignore_extension` | boolean | 否 | 否 | 默认 `true`；为 `true` 时只处理文件主名称，为 `false` 时处理完整文件名。文件夹始终处理完整名称。 |

#### replace / remove 的匹配字段

`search` 按字面文本匹配。`remove` 删除匹配，`replace` 使用 `replacement` 替换。

| 字段 | 类型 | 必填 | 可空 | 默认值与约束 |
| --- | --- | --- | --- | --- |
| `search` | string | 是 | 否 | 最长 255 字符；为空时跳过。 |
| `occurrence` | string | 否 | 否 | 默认 `all`；`all`、`first` 或 `last`。 |
| `case_sensitive` | boolean | 否 | 否 | 默认 `true`。 |
| `whole_word` | boolean | 否 | 否 | 默认 `false`；为 `true` 时匹配前后不能紧邻 Unicode 字母、数字或下划线。 |
| `ignore_extension` | boolean | 否 | 否 | 默认 `true`；文件不处理扩展名，文件夹仍处理完整名称。 |

`replace` 额外接受：

| 字段 | 类型 | 必填 | 可空 | 默认值与约束 |
| --- | --- | --- | --- | --- |
| `replacement` | string | 否 | 否 | 默认 `""`，最长 255 字符；空串表示删除匹配，反斜杠按原文处理。 |

#### insert

在文件主名称或文件夹完整名称中插入文本。

| 字段 | 类型 | 必填 | 可空 | 默认值与约束 |
| --- | --- | --- | --- | --- |
| `text` | string | 是 | 否 | 最长 255 字符；为空时跳过。 |
| `position` | string | 否 | 否 | 默认 `prefix`；`prefix`、`suffix`、`index`、`before_text` 或 `after_text`。 |
| `index` | integer | 否 | 否 | 默认 `1`，1–255；仅 `index` 位置使用。从左数的字符间隙索引，越界时插在末尾。 |
| `from_right` | boolean | 否 | 否 | 默认 `false`；仅 `index` 位置使用。为 `true` 时距末尾 `index` 个字符，越界时插在开头。 |
| `anchor` | string | 否 | 否 | 默认 `""`，最长 255 字符；相对文本位置使用首个区分大小写的字面匹配，为空或未找到时跳过。 |

#### delete

删除规则链计算到当前位置的名称中的一段字符。所有配置字段均可省略。

| 字段 | 类型 | 默认值 | 有效值 |
| --- | --- | --- | --- |
| `from_mode` | string | `position` | `position`、`delimiter`。 |
| `from_position` | integer | `1` | `1` 至 `255`，从选定方向的第 1 个字符开始计数。仅 `from_mode: "position"` 使用。 |
| `from_delimiter` | string | `""` | 最长 255 个字符。仅 `from_mode: "delimiter"` 使用。 |
| `until_mode` | string | `count` | `count` 删除指定数量的字符，`delimiter` 删除至分隔符处，`end` 删除至选定方向的末尾。 |
| `until_count` | integer | `1` | `1` 至 `255`，仅 `until_mode: "count"` 使用。剩余字符不足时删除到末尾。 |
| `until_delimiter` | string | `""` | 最长 255 个字符。仅 `until_mode: "delimiter"` 使用。 |
| `delete_current_name` | boolean | `false` | 为 `true` 时清空处理范围内的名称，优先于范围、方向和分隔符配置。 |
| `ignore_extension` | boolean | `true` | 为 `true` 时只处理文件主名称，为 `false` 时处理完整文件名。文件夹始终处理完整名称。 |
| `from_right` | boolean | `false` | 为 `true` 时从右往左计数、查找和删除。 |
| `keep_delimiters` | boolean | `false` | 为 `true` 时保留用来定位范围的分隔符。 |

分隔符按区分大小写的字面文本匹配。使用起点分隔符时，沿选定方向取首个匹配，并从其后查找终点分隔符。使用字符位置时，从该位置开始查找终点分隔符。起始位置超出名称，或需要的分隔符为空或未匹配时，跳过此规则。

按字符数删除时，从起始位置或起点分隔符的首个字符开始计数。保留分隔符时，从起点分隔符之后开始计数。按终点分隔符删除时，删除范围包含终点分隔符，保留分隔符时范围止于该分隔符之前。「之后」和「之前」均按选定方向理解。

后续规则仍可使用删除后的名称。整条规则链的最终结果接受原有名称校验和冲突检测。规则选项参照 [ReNamer Delete rule](https://www.den4b.com/docs/books/renamer/page/delete-rule)。

#### case

转换规则链当前位置的名称大小写，可指定片段和扩展名的大小写。配置字段均可省略。

| 字段 | 类型 | 默认值 | 有效值 |
| --- | --- | --- | --- |
| `mode` | string | `capitalize_words` | `capitalize_words` 将每个单词的首字母转为大写，`lower` 全部小写，`upper` 全部大写，`invert` 反转大小写，`capitalize_first` 将名称的首字母转为大写，`sentence` 将每句的首字母转为大写，`none` 跳过整体转换。 |
| `fragments` | string | `""` | 用半角逗号分隔的文本片段，例如 `CD, DVD, PhD, iPad`。忽略各片段首尾的空白和空片段。 |
| `preserve_case` | boolean | `false` | 适用于 `capitalize_words`、`capitalize_first` 和 `sentence`。为 `true` 时保留其余字母的原始大小写，为 `false` 时先将处理范围转为小写。 |
| `ignore_extension` | boolean | `true` | 为 `true` 时整体转换和片段匹配只处理文件主名称，为 `false` 时处理完整文件名。 |
| `extension_case` | string | `none` | `none` 跟随整体转换和片段设置，`upper` 将扩展名转为大写，`lower` 将扩展名转为小写。`upper` 和 `lower` 优先于其他设置。 |

整体转换完成后，按输入顺序匹配片段。匹配忽略大小写，片段前后须是名称边界或非字母数字字符，包括下划线。命中后使用输入的大小写。例如，`iPad` 可以匹配 `album_ipad` 中的 `ipad`。`sentence` 用 `. ! ? 。 ！ ？` 分隔句子。

最后应用 `extension_case`。无扩展名的文件和文件夹跳过此步骤。规则选项参照 [ReNamer Case rule](https://www.den4b.com/docs/books/renamer/page/case-rule)。

#### serialize

按预览请求的 `file_ids` 顺序为每个选中项编号，文件夹也占一个序号。每条启用的 `serialize` 规则独立使用该顺序，将编号作用于规则链计算到当前位置的名称。对于从零开始的项索引 `i`，启用分组时先计算 `i % reset_every`，随后用所得索引计算 `start + (i // repeat) * step`。每组重新从 `start` 开始，并重新计算重复次数。

配置字段均可省略。下表中的 `M` 为配置输入上限 `99999999`。整数字段使用 JSON 整数。

| 字段 | 类型 | 默认值 | 有效值 |
| --- | --- | --- | --- |
| `numbering_system` | string | `decimal` | `decimal`、`alphabetic`、`roman`、`music`、`chinese` |
| `start` | integer | `1` | 取值由编号方式决定，见下表。 |
| `repeat` | integer | `1` | `1` 至 `M`，同一编号连续使用的项数。 |
| `step` | integer | `1` | `-M` 至 `M`，负数倒序，`0` 使编号固定。 |
| `reset_every` | integer 或 null | `null` | `1` 至 `M`，每组的项数。`null` 关闭分组。 |
| `pad_length` | integer 或 null | `null` | 十进制可设为 `1` 至 `255`，达到此长度后不截断。`null` 关闭补齐。其他编号方式须为 `null`。 |
| `position` | string | `prefix` | `prefix`、`suffix`、`index`、`replace`。 |
| `index` | integer | `1` | `1` 至 `255`。仅 `position: "index"` 使用，沿用 `insert` 的字符间隙与越界处理。 |
| `from_right` | boolean | `false` | 仅 `position: "index"` 使用。`true` 从名称末尾数。 |
| `ignore_extension` | boolean | `true` | 为 `true` 时对文件主名称操作，`replace` 也保留扩展名。为 `false` 时处理完整文件名。文件夹始终处理完整名称。 |

| 编号方式 | 起始序号范围 | 转换和补齐 |
| --- | --- | --- |
| `decimal` | `-M` 至 `M` | 左侧补 `0`。负号计入长度，补齐至 3 位时 `-1` 变为 `-01`。 |
| `alphabetic` | `1` 至 `M` | 将编号减一后按 26 进制转换，`a` 表示 0、`z` 表示 25。第 26 项为 `z`，第 27 项为 `ba`。 |
| `roman` | `1` 至 `3999` | 大写罗马数字，例如 `IV`、`IX`。 |
| `music` | `1` 至 `120` | 从 `C0` 开始按半音递进，`12` 为 `B0`，`13` 为 `C1`，最后一项为 `B9`。 |
| `chinese` | `1` 至 `9999` | 使用简体中文的千、百、十位，`10` 为「一十」，`1001` 为「一千零一」。 |

十进制和英文字母的生成结果可以超过配置输入上限，分别支持 `-9007199254740991` 至 `9007199254740991` 和 `1` 至 `9007199254740991`。其他编号方式的生成范围与上表的起始序号范围相同。

上表的数值上限、零与负值约束，以及仅十进制支持补齐的规则由 Rename Studio 定义。编号转换示例见 [ReNamer Serialize rule](https://www.den4b.com/docs/books/renamer/page/serialize-rule)。

配置无效或实际生成的编号超出范围时，预览返回 HTTP 422 `RULE_CONFIGURATION_ERROR` 和 `details.rule_type: "serialize"`。配置校验错误保留错误类型、位置等诊断信息，省略原始输入。生成越界时还返回 `details.reason: "SERIALIZE_NUMBER_OUT_OF_RANGE"`，以及 `details.params` 中的 `item`（从 1 开始的请求项位置）、`min` 和 `max`。编号成功生成后，目标名称继续接受原有名称校验和冲突检测。

#### user_input

按预览请求的 `file_ids` 顺序逐行分配文本。工作台按文件表当前排序提交勾选项，文件夹也占一行。规则将分配到的文本作用于规则链计算到当前位置的名称。

配置字段均可省略。

| 字段 | 类型 | 默认值 | 有效值 |
| --- | --- | --- | --- |
| `text` | string | `""` | 每行一段文本。支持 LF、CRLF 和 CR 换行，保留行内空格。 |
| `position` | string | `replace` | `prefix` 添加到名称开头，`suffix` 添加到名称末尾，`replace` 替换当前名称。 |
| `ignore_extension` | boolean | `true` | 为 `true` 时保留文件的扩展名，为 `false` 时处理完整文件名。文件夹始终处理完整名称。 |

空行占据一个位置。对应行为空或名单提前结束时，该项保持当前名称并继续应用后续规则。超出勾选项数量的行会被忽略。预览按文件源的命名规则校验最终名称，并检查名称冲突。应用方式参照 [ReNamer User Input rule](https://www.den4b.com/docs/books/renamer/page/user-input-rule)。
