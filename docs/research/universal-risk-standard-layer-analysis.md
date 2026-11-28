# DeLens 通用风险标准层可行性与字段设计调研

调研日期：2026-11-28。本文基于 [sub2api-bailian-protocol.md](./sub2api-bailian-protocol.md) 的 System One 协议核查、OpenAI 官方 API 文档、以及 [decision-audit-gateway.md](../specs/decision-audit-gateway.md) 规格要求，分析两个协议的决策结果格式、映射可行性和通用标准层的字段设计。

## 1. System One 协议结果格式详解

### 1.1 TypeSafe 与阿里云百炼的共同子集

System One 包含三种问题类型，请求时调用方指定 `type`，响应同样包含 `type` 以及对应的结果字段：

| 问题类型 | 请求字段 | 返回字段（除 `type` 外） | 语义 |
| --- | --- | --- | --- |
| `noul` | `instructions`（可选字符串）、可选 `criteria` 对象说明 true/false | `noul` | 二元判断的肯定概率，范围 [0, 1]，0.5 表示等可能 |
| `choice` | 必填 `criteria` 对象，映射选项名 → 描述，1–255 项 | `choice`、`probabilities`、`confidence` | 多选题结果 |
| `score` | 必填 `criteria` 数组，依次描述从低到高的等级，2–10 级 | `score`、`probabilities`、`legend`、`confidence` | 评级结果 |

#### `noul` 返回值示例（来自 TypeSafe OpenAPI）
```json
{
  "type": "noul",
  "noul": 0.87
}
```

说明：
- **返回单一概率**，无单独的 `confidence` 字段。
- 值域 [0, 1]，不涉及分布。
- 百炼和 TypeSafe 一致。

#### `choice` 返回值示例（来自百炼 API 返回参数）
```json
{
  "type": "choice",
  "choice": "option_a",
  "probabilities": {
    "option_a": 0.75,
    "option_b": 0.20,
    "option_c": 0.05
  },
  "confidence": 0.92
}
```

说明：
- **`choice`**：最高概率的选项键（字符串）。
- **`probabilities`**：对象，键为选项名，值为该选项的概率。
- **`confidence`**：与某个选项的概率是不同的信号，业务阈值由调用方定义（TypeSafe 官方说明）。
- 百炼和 TypeSafe 一致；选项值为字符串。

#### `score` 返回值示例（来自百炼 API 返回参数）
```json
{
  "type": "score",
  "score": 3.5,
  "probabilities": {
    "0": 0.05,
    "1": 0.08,
    "2": 0.12,
    "3": 0.30,
    "4": 0.25,
    "5": 0.20
  },
  "legend": {
    "0": "非常低",
    "1": "低",
    "2": "中低",
    "3": "中",
    "4": "中高",
    "5": "高"
  },
  "confidence": 0.88
}
```

说明：
- **`score`**：浮点数，等级索引的概率加权期望。
- **`probabilities`**：对象，键为等级索引的 JSON 字符串（"0", "1" 等），值为该等级的概率。
- **`legend`**：对象，键为等级索引的 JSON 字符串，值为等级的文本描述。
- **`confidence`**：置信度。
- 百炼和 TypeSafe 语义一致；等级数范围 2–10（百炼硬上限 16 题时 score 2–255 级，但共同保证 2–10 级）。

### 1.2 System One 的协议约束

- **题数限制**：TypeSafe 无单请求硬上限（由上下文长度决定），百炼硬上限 16 题。**DeLens 第一版支持最多 16 题**。
- **选项值类型**：字符串（如 "option_a"、"low"、"high"）。
- **等级索引**：0 开始的整数，`probabilities` 和 `legend` 键均为 JSON 字符串形式。
- **置信度**：独立于概率的信号，官方未定义业务阈值。
- **缺失情况**：`confidence` 在 `box` 类型可为 `null`；`noul` 无 `confidence`。

---

## 2. OpenAI Decisions 协议结果格式详解

### 2.1 三种问题类型及返回字段

| 问题类型 | 请求字段 | 返回字段（除 `name`、`type` 外） | 语义 |
| --- | --- | --- | --- |
| `predicate` | `instructions`（可选字符串） | `probability` | 二元命题成立的概率，范围 [0, 1] |
| `choice` | 必填 `choices` 数组，每项含 `value`（字符串或布尔）和可选 `description` | `choice`、`confidence`、`probabilities` | 多选题结果 |
| `score` | 必填 `levels` 数组，每项含 `label` 和可选 `description`，有序从低到高 | `score`、`confidence`、包含 `label`、`value` 和 `probability` 的数组 | 评级结果 |

#### `predicate` 返回值示例（来自 OpenAI API 文档）
```json
{
  "type": "predicate",
  "probability": 0.92
}
```

说明：
- **返回单一概率**。
- **无 `confidence` 字段**（与 `noul` 的差异）。
- 值域 [0, 1]。

#### `choice` 返回值示例（来自 OpenAI API 文档）
```json
{
  "type": "choice",
  "choice": "option_a",
  "confidence": 0.95,
  "probabilities": [
    {"value": "option_a", "probability": 0.75},
    {"value": "option_b", "probability": 0.20},
    {"value": "option_c", "probability": 0.05}
  ]
}
```

说明：
- **`choice`**：选中的值（字符串或布尔）。
- **`confidence`**：置信度。
- **`probabilities`**：数组（而非对象），每项含 `value`（选项值）和 `probability`（该选项的概率）。
- **`value` 类型**：支持字符串和布尔值两种独立类型（需要在请求的 `choices` 中明确指定）。
- 与 System One 的关键差异：概率表示为数组而非对象；选项值可为布尔。

#### `score` 返回值示例（来自 OpenAI API 文档）
```json
{
  "type": "score",
  "score": 3,
  "confidence": 0.90,
  "scores": [
    {"label": "Very Low", "value": 0, "probability": 0.05},
    {"label": "Low", "value": 1, "probability": 0.08},
    {"label": "Medium", "value": 2, "probability": 0.12},
    {"label": "High", "value": 3, "probability": 0.30},
    {"label": "Very High", "value": 4, "probability": 0.25},
    {"label": "Critical", "value": 5, "probability": 0.20}
  ]
}
```

说明：
- **`score`**：整型值，选中的等级索引（与 System One 的浮点期望值不同）。
- **`confidence`**：置信度。
- **`scores`**：数组，每项含 `label`（等级描述）、`value`（整型索引）和 `probability`（该等级的概率）。
- 与 System One 的关键差异：`score` 返回整型选中值而非浮点期望值；等级信息通过数组而非对象提供。

### 2.2 OpenAI Decisions 的协议约束

- **题数限制**：1–400 题。
- **选项值类型**：字符串或布尔值。
- **等级表示**：整型索引，数组形式，`value` 和 `probability` 相邻。
- **置信度**：所有问题类型都有（包括 `predicate`）。
- **单题拒绝**：可返回 `type: "refusal"`，表示该题无法回答。
- **缓存支持**：响应包含输入缓存、输出推理的细项（DeLens 第一版暂不处理）。

---

## 3. 对比分析

### 3.1 二元问题映射：`noul` ↔ `predicate`

| 维度 | System One (`noul`) | OpenAI (`predicate`) | 映射难点 |
| --- | --- | --- | --- |
| 返回值 | `noul` 概率 | `probability` 概率 | 字段名不同，值域相同 |
| 置信度 | 无 `confidence` | 有 `confidence` | **不对称**：System One 二元问题无置信度，OpenAI 有 |
| 语义 | P(肯定) | P(命题成立) | 相同 |

**映射建议**：
- System One → OpenAI：`noul` 概率直接映射为 `probability`，若需要 `confidence` 可用 1.0（完全置信）或从其他信号推导。
- OpenAI → System One：`probability` 直接映射为 `noul`，丢弃 OpenAI 的 `confidence` 或保存在标准层的元数据中。

**待确认**：System One 是否应该提供伪 `confidence` 字段以对齐 OpenAI？或者标准层应该允许可选的 `confidence`？

### 3.2 多选题映射：`choice` ↔ `choice`

| 维度 | System One | OpenAI | 映射难点 |
| --- | --- | --- | --- |
| 选中值 | 字符串（如 "option_a"） | 字符串或布尔 | **类型不对称**：OpenAI 支持布尔，System One 仅字符串 |
| 概率表示 | 对象 `{"option_a": 0.75, ...}` | 数组 `[{"value": "option_a", "probability": 0.75}, ...]` | 表示形式不同 |
| 置信度 | 有 `confidence` | 有 `confidence` | 一致 |
| 顺序 | 对象无序 | 数组有序（按请求顺序） | 对象转数组需要保存原始顺序或重新排序 |

**映射难点详解**：

1. **选项值类型**：
   - 若 OpenAI 题的 `choices` 包含布尔值（如 `true`、`false`），转换到 System One 时需要序列化为字符串（如 `"true"`、`"false"`）。
   - 逆向映射时，标准层应记录原始类型以便恢复。

2. **概率表示**：
   - System One 的对象形式用键查询，快速但无顺序。
   - OpenAI 的数组形式保序但需要线性查询。
   - 标准层应统一为一种形式，推荐对象（允许快速查询）。

3. **顺序语义**：
   - OpenAI 要求按原题顺序返回 `answers`，`probabilities` 数组的顺序可能也需要对应请求中 `choices` 的顺序。
   - System One 的对象无序。
   - 标准层如果需要保持顺序，应显式记录。

**映射建议**：
```
System One choice → OpenAI choice:
  1. 读 System One 的 probabilities 对象
  2. 对象键作为选项值，可转换类型（字符串或布尔）
  3. 按请求的 choices 顺序组装数组

OpenAI choice → System One choice:
  1. 读 OpenAI 的 probabilities 数组
  2. 提取 value 和 probability，组装对象
  3. 若 value 为布尔，序列化为字符串（如 "true")
  4. 返回对象形式给 System One
```

**待确认**：
- 是否需要在标准层记录原始选项顺序？
- 布尔值序列化策略是否由标准层定义还是由每个插件自己处理？

### 3.3 评级题映射：`score` ↔ `score`

| 维度 | System One | OpenAI | 映射难点 |
| --- | --- | --- | --- |
| 返回值 | 浮点期望值（如 3.5） | 整型选中值（如 3） | **语义差异**：System One 返回分布的加权期望，OpenAI 返回最可能的等级 |
| 分布表示 | 对象 `{"0": 0.05, "1": 0.08, ...}` | 数组 `[{"label": "...", "value": 0, "probability": 0.05}, ...]` | 形式不同 |
| 等级描述 | `legend` 对象 `{"0": "非常低", ...}` | 数组中的 `label` 字段 | 信息一致但表示形式不同 |
| 置信度 | 有 `confidence` | 有 `confidence` | 一致 |

**映射难点详解**：

1. **返回值的语义差异**（最关键）：
   - System One `score`: 3.5 意味着分布的加权期望是 3.5（可能在第3和第4级之间）。
   - OpenAI `score`: 3 意味着最高概率的等级是第3级。
   - **这两个值表达的是不同的决策信息**。

2. **等级数一致性**：
   - System One 承诺 2–10 级。
   - OpenAI 无单题级数限制（由 `levels` 数组定义），第一版暂无上限约束。
   - 若级数不同（如 System One 的 6 级题映射到 OpenAI 的 10 级题），需要显式映射策略。

**映射建议**：

假设已知源和目标的等级数相同（通过自定义分类定义在请求时保证）：

```
System One score → OpenAI score:
  1. 读 System One 的 probabilities 分布（对象）
  2. 计算最高概率对应的索引作为 OpenAI 的 score
  3. 重新组装为数组形式
  4. 保留原始 legend 或从 System One 的 legend 转换

OpenAI score → System One score:
  1. 读 OpenAI 的 scores 数组
  2. 提取 value 和 probability 组装分布对象
  3. 计算加权期望作为 System One 的 score
  4. 从数组的 label 字段组装 legend 对象
```

**待确认**：
- 当源和目标的等级数不同时，如何处理？（例如 System One 请求 6 级但 OpenAI 返回 10 级）
- 是否要求自定义分类必须确保同一分类的两个协议题级数相同？
- 对 System One 返回浮点期望值后，取整策略是什么？（向下取整、四舍五入、取概率最高等级？）

### 3.4 相似度与差异小结

| 属性 | System One | OpenAI | 差异等级 |
| --- | --- | --- | --- |
| 问题类型 | noul、choice、score | predicate、choice、score | 命名不同，语义大致相同 |
| 二元问题 | noul（无 confidence） | predicate（有 confidence） | ⚠️ 中等 |
| 多选题 | choice 对象形式 | choice 数组形式 + 布尔值支持 | ⚠️ 中等 |
| 评级题 | score 期望值 | score 选中值 | ⚠️ 高（语义不同） |
| 分布表示 | 对象（无序） | 数组（有序） | 低（转换可行）|
| 置信度 | 除 noul 外都有 | 所有类型都有 | 低（可选字段处理）|

---

## 4. 提议的通用风险标准层字段定义

### 4.1 设计原则

1. **协议无关**：标准层定义的字段不涉及协议特定的命名、顺序或格式。
2. **可逆映射**：每个协议插件可以从标准层的信息还原回原协议格式，不丢失关键决策信息。
3. **自定义分类友好**：标准层支持自定义分类的需求，包括风险等级、置信度、分布等。
4. **避免过度设计**：仅包含已明确需要的字段，不为未来可能的协议预留空间。

### 4.2 通用风险标准层数据结构

每个决策结果对应一个标准层记录，记录内容包括：

```typescript
// 通用风险标准层的单题结果
interface UniversalRiskResult {
  // 源协议的问题类型（用于调试和审计）
  sourceQuestionType: "noul" | "predicate" | "choice" | "score";
  
  // 标准化的问题类型（通用分类）
  standardQuestionType: "binary" | "categorical" | "ordinal";
  
  // 二元问题（noul / predicate）
  binary?: {
    // 肯定/命题成立的概率，范围 [0, 1]
    probability: number;
    
    // 置信度，范围 [0, 1]。若源协议无 confidence，可用 1.0 或 null
    confidence?: number | null;
    
    // 源类型（用于逆向映射）
    sourceType: "noul" | "predicate";
  };
  
  // 多选题（choice）
  categorical?: {
    // 选中的值（原始类型：字符串或布尔）
    selectedValue: string | boolean;
    
    // 概率分布，键为选项值的序列化形式（字符串），值为概率
    // 例如：{"true": 0.75, "false": 0.20, "null": 0.05} 或 {"option_a": 0.75, ...}
    probabilities: Record<string, number>;
    
    // 置信度
    confidence?: number;
    
    // 原始选项值类型和顺序（用于逆向映射）
    sourceChoices: Array<{
      value: string | boolean;
      originalIndex?: number;  // OpenAI 数组式顺序
    }>;
  };
  
  // 评级题（score）
  ordinal?: {
    // 选中的等级（整型或浮点）。
    // 对于 System One：浮点期望值（如 3.5）
    // 对于 OpenAI：整型选中值（如 3）
    // 标准层应记录两者，或进行标准化处理
    selectedScore: number;
    
    // 分布，键为等级索引的字符串（"0", "1", ...），值为概率
    probabilities: Record<string, number>;
    
    // 等级描述，键为等级索引的字符串，值为描述文本
    levelLabels: Record<string, string>;
    
    // 置信度
    confidence?: number;
    
    // 等级数量（用于逆向映射时检查一致性）
    levelCount: number;
    
    // 源类型和语义（用于逆向映射）
    sourceType: "score";
    sourceScoreSemantics: "expected_value" | "most_likely";  // System One 用 expected_value，OpenAI 用 most_likely
  };
  
  // 拒绝标记（OpenAI 特有）
  refusal?: {
    reason?: string;
  };
  
  // 元数据
  metadata?: {
    // 审计用：源协议和问题类型
    sourceProtocol: "system_one" | "decisions";
    sourceQuestionId: string;  // 源题号
    
    // 审计用：映射时间戳或版本
    mappedAt?: string;  // ISO 8601
    mappingVersion?: string;
  };
}
```

### 4.3 字段定义详解

#### 4.3.1 `sourceQuestionType` 和 `standardQuestionType`

| 源协议 | 源类型 | 标准类型 | 映射 |
| --- | --- | --- | --- |
| System One | `noul` | `binary` | 二元判断 |
| OpenAI | `predicate` | `binary` | 二元判断 |
| System One | `choice` | `categorical` | 多选题 |
| OpenAI | `choice` | `categorical` | 多选题 |
| System One | `score` | `ordinal` | 有序评级 |
| OpenAI | `score` | `ordinal` | 有序评级 |

标准类型便于上层业务逻辑统一处理，源类型用于逆向映射时验证一致性。

#### 4.3.2 `binary.probability` 和 `binary.confidence`

- `probability`：必填，范围 [0, 1]。
- `confidence`：可选。
  - System One `noul`：无原生 `confidence`，可设为 `null` 或 1.0。
  - OpenAI `predicate`：有原生 `confidence`，直接映射。

#### 4.3.3 `categorical.selectedValue` 和 `categorical.probabilities`

- `selectedValue`：原始类型保留（字符串或布尔）。
- `probabilities` 键：所有值序列化为字符串（如 `"true"` 表示布尔 `true`），便于存储和序列化。
- `sourceChoices`：记录原始选项的值和顺序信息，用于逆向映射时恢复 OpenAI 的数组形式或 System One 的对象形式。

示例：
```json
{
  "selectedValue": true,
  "probabilities": {
    "true": 0.75,
    "false": 0.25
  },
  "sourceChoices": [
    {"value": true, "originalIndex": 0},
    {"value": false, "originalIndex": 1}
  ]
}
```

#### 4.3.4 `ordinal.selectedScore` 和 `ordinal.sourceScoreSemantics`

- `selectedScore`：记录原始值。
  - System One：浮点期望值。
  - OpenAI：整型选中值。
- `sourceScoreSemantics`：标记语义差异，用于后续处理或转换时决策取整策略。
- `probabilities` 和 `levelLabels`：键均为字符串索引（"0", "1", ...），确保跨协议一致。

示例（System One）：
```json
{
  "selectedScore": 3.5,
  "probabilities": {"0": 0.05, "1": 0.08, "2": 0.12, "3": 0.30, "4": 0.25, "5": 0.20},
  "levelLabels": {"0": "非常低", "1": "低", "2": "中低", "3": "中", "4": "中高", "5": "高"},
  "levelCount": 6,
  "sourceScoreSemantics": "expected_value"
}
```

示例（OpenAI）：
```json
{
  "selectedScore": 3,
  "probabilities": {"0": 0.05, "1": 0.08, "2": 0.12, "3": 0.30, "4": 0.25, "5": 0.20},
  "levelLabels": {"0": "Very Low", "1": "Low", "2": "Medium", "3": "High", "4": "Very High", "5": "Critical"},
  "levelCount": 6,
  "sourceScoreSemantics": "most_likely"
}
```

#### 4.3.5 `refusal`

用于 OpenAI 的 `type: "refusal"` 情况。System One 目前不返回拒绝，该字段为 `undefined`。

#### 4.3.6 `metadata`

审计和可追溯性字段，记录源信息和映射版本。

### 4.4 映射伪代码

#### System One `noul` → 标准层

```go
func MapSystemOneNoulToStandard(noulResult AnswerNoul) UniversalRiskResult {
  return UniversalRiskResult{
    sourceQuestionType: "noul",
    standardQuestionType: "binary",
    binary: &BinaryResult{
      probability: noulResult.Noul,
      confidence: nil,  // System One noul 无 confidence
      sourceType: "noul",
    },
    metadata: {
      sourceProtocol: "system_one",
      sourceQuestionId: questionID,
    },
  }
}
```

#### OpenAI `predicate` → 标准层

```go
func MapOpenAIPredicateToStandard(predicateResult AnswerPredicate) UniversalRiskResult {
  return UniversalRiskResult{
    sourceQuestionType: "predicate",
    standardQuestionType: "binary",
    binary: &BinaryResult{
      probability: predicateResult.Probability,
      confidence: predicateResult.Confidence,
      sourceType: "predicate",
    },
    metadata: {
      sourceProtocol: "decisions",
      sourceQuestionId: questionID,
    },
  }
}
```

#### System One `choice` → 标准层

```go
func MapSystemOneChoiceToStandard(
  choiceResult AnswerChoice,
  originalCriteria map[string]string,  // 请求中的 choice criteria
) UniversalRiskResult {
  sourceChoices := make([]SourceChoice, 0, len(originalCriteria))
  for key := range originalCriteria {
    sourceChoices = append(sourceChoices, SourceChoice{
      value: key,
      originalIndex: nil,  // System One 无序
    })
  }
  
  return UniversalRiskResult{
    sourceQuestionType: "choice",
    standardQuestionType: "categorical",
    categorical: &CategoricalResult{
      selectedValue: choiceResult.Choice,
      probabilities: choiceResult.Probabilities,  // 已是对象形式
      confidence: choiceResult.Confidence,
      sourceChoices: sourceChoices,
    },
  }
}
```

#### OpenAI `choice` → 标准层

```go
func MapOpenAIChoiceToStandard(
  choiceResult AnswerChoice,
  originalChoices []Choice,  // 请求中的 choice choices 数组
) UniversalRiskResult {
  // 将 OpenAI 的概率数组转为对象
  probabilities := make(map[string]float64)
  sourceChoices := make([]SourceChoice, len(choiceResult.Probabilities))
  
  for i, prob := range choiceResult.Probabilities {
    key := fmt.Sprintf("%v", prob.Value)  // 序列化值为字符串
    probabilities[key] = prob.Probability
    sourceChoices[i] = SourceChoice{
      value: prob.Value,
      originalIndex: i,
    }
  }
  
  return UniversalRiskResult{
    sourceQuestionType: "choice",
    standardQuestionType: "categorical",
    categorical: &CategoricalResult{
      selectedValue: choiceResult.Choice,
      probabilities: probabilities,
      confidence: choiceResult.Confidence,
      sourceChoices: sourceChoices,
    },
  }
}
```

#### 标准层 → System One `choice` 或 OpenAI `choice`

```go
func ComposeStandardToCategoryResult(
  standardResult UniversalRiskResult,
  targetProtocol string,  // "system_one" 或 "decisions"
) interface{} {
  cat := standardResult.categorical
  
  if targetProtocol == "system_one" {
    // 返回 System One 格式：probabilities 对象
    return map[string]interface{}{
      "type": "choice",
      "choice": cat.selectedValue,
      "probabilities": cat.probabilities,
      "confidence": cat.confidence,
    }
  } else if targetProtocol == "decisions" {
    // 返回 OpenAI 格式：probabilities 数组，按 sourceChoices 的 originalIndex 排序
    probArray := make([]map[string]interface{}, len(cat.probabilities))
    for _, src := range cat.sourceChoices {
      key := fmt.Sprintf("%v", src.value)
      prob := cat.probabilities[key]
      idx := src.originalIndex
      if idx != nil {
        probArray[*idx] = map[string]interface{}{
          "value": src.value,
          "probability": prob,
        }
      }
    }
    return map[string]interface{}{
      "type": "choice",
      "choice": cat.selectedValue,
      "confidence": cat.confidence,
      "probabilities": probArray,
    }
  }
  return nil
}
```

#### System One `score` → 标准层

```go
func MapSystemOneScoreToStandard(
  scoreResult AnswerScore,
  originalCriteria []string,  // 请求中的 score criteria 数组
) UniversalRiskResult {
  return UniversalRiskResult{
    sourceQuestionType: "score",
    standardQuestionType: "ordinal",
    ordinal: &OrdinalResult{
      selectedScore: scoreResult.Score,  // 浮点期望值
      probabilities: scoreResult.Probabilities,
      levelLabels: scoreResult.Legend,
      confidence: scoreResult.Confidence,
      levelCount: len(originalCriteria),
      sourceType: "score",
      sourceScoreSemantics: "expected_value",
    },
  }
}
```

#### OpenAI `score` → 标准层

```go
func MapOpenAIScoreToStandard(
  scoreResult AnswerScore,
) UniversalRiskResult {
  // 从 scores 数组提取分布和标签
  probabilities := make(map[string]float64)
  levelLabels := make(map[string]string)
  
  for _, item := range scoreResult.Scores {
    key := fmt.Sprintf("%d", item.Value)
    probabilities[key] = item.Probability
    levelLabels[key] = item.Label
  }
  
  return UniversalRiskResult{
    sourceQuestionType: "score",
    standardQuestionType: "ordinal",
    ordinal: &OrdinalResult{
      selectedScore: float64(scoreResult.Score),  // 整型选中值转浮点存储
      probabilities: probabilities,
      levelLabels: levelLabels,
      confidence: scoreResult.Confidence,
      levelCount: len(scoreResult.Scores),
      sourceType: "score",
      sourceScoreSemantics: "most_likely",
    },
  }
}
```

---

## 5. 未解决的问题与建议下一步验证

### 5.1 二元问题的置信度不对称

**问题**：System One `noul` 无原生 `confidence`，而 OpenAI `predicate` 有。自定义分类从一个协议映射到另一个时，如何处理缺失的置信度？

**现有方案**：
1. 丢弃置信度信息（损失决策信号）。
2. 使用占位符（如 1.0 表示完全置信）。
3. 从其他源推导（例如从概率分布的熵计算）。

**建议**：
- 询问决策上游（TypeSafe、百炼、OpenAI）是否计划在相应问题类型补充置信度信号。
- 或由 DeLens 配置决策规则：当检测到置信度缺失时，是否要求重新调用决策上游；或允许使用默认值。

### 5.2 评级题的语义差异（期望值 vs 选中值）

**问题**：System One 返回浮点期望值（如 3.5），OpenAI 返回整型选中值（如 3）。两者用于不同的业务决策，转换时可能丢失精度或改变决策结果。

**现有方案**：
1. 在标准层同时记录原始值和语义标记。
2. 由上层业务逻辑决定使用哪个值。
3. 定义取整策略（向下取整、四舍五入、或取最高概率等级）。

**建议**：
- 在自定义分类的定义时，明确指定：该分类对应的 System One 题返回的 `score` 应该如何被使用（原始期望值、或取整后的等级）。
- 对于转换到 OpenAI 的情况，定义对齐策略（例如 System One 的 3.5 → OpenAI 的 4，即向上取整）。
- 建议测试在实际业务中，期望值和选中值的决策结果是否一致。

### 5.3 多选题的选项值类型不对称

**问题**：OpenAI 的 `choice.value` 支持字符串和布尔值两种类型，System One 仅支持字符串。跨协议映射时，布尔值需要序列化和反序列化。

**现有方案**：
1. 在标准层记录原始值类型。
2. 序列化布尔为字符串（如 `"true"`、`"false"`）。
3. 逆向映射时恢复原始类型。

**建议**：
- 建议自定义分类配置时，对于使用布尔值的 OpenAI 题，同步定义 System One 映射题的字符串值（如 `"true"` ↔ `true`）。
- 或者由 DeLens 配置定义一套标准的布尔映射规则（例如全局约定 `"true"` → `true`、`"false"` → `false`）。

### 5.4 等级数不一致时的映射策略

**问题**：System One 题最多 10 级，OpenAI 题无上限。若自定义分类对应的两个题等级数不同（如 System One 6 级 vs OpenAI 10 级），如何进行映射？

**现有方案**：
1. 要求自定义分类定义时确保等级数相同（由配置校验保证）。
2. 实现等级缩放函数（如线性映射）。

**建议**：
- 第一版建议强制要求等级数一致，配置校验层拒绝不匹配的分类。
- 若未来需要支持等级缩放，应定义显式的映射表（例如 System One 的 6 级 → OpenAI 的 10 级的映射规则）。

### 5.5 题数限制和协议差异

**问题**：System One（TypeSafe）无单请求硬上限，百炼硬上限 16 题；OpenAI 支持 1–400 题。DeLens 第一版支持最多 16 题。

**建议**：
- 配置校验时，限制总题数不超过 16 题（包括自定义分类注入的题）。
- 或者针对不同协议设置不同的题数限制，但这会增加复杂性。

### 5.6 标准层的 JSON 序列化和存储

**问题**：标准层的数据结构需要序列化到数据库或审计日志。`sourceChoices` 中的 `value` 可能是布尔或其他复杂类型，序列化时可能引入歧义。

**建议**：
- 定义明确的 JSON Schema 或 Protocol Buffer 格式。
- 建议 `sourceChoices[].value` 在存储时也序列化为字符串（与 `probabilities` 的键保持一致）。
- 在逆向映射时，根据 `sourceChoices` 中的类型信息还原原始类型。

### 5.7 下一步验证方式

#### 5.7.1 编写转换测试 fixture

创建 `tests/mappers/` 目录，为每种问题类型编写双向映射的单元测试：

```
tests/mappers/
  ├── test_binary_mapping.go       # noul ↔ predicate
  ├── test_categorical_mapping.go  # choice ↔ choice（含布尔值）
  ├── test_ordinal_mapping.go      # score ↔ score（含期望值vs选中值）
  └── fixtures/
      ├── system_one_response.json
      └── openai_response.json
```

#### 5.7.2 实现协议插件的映射方法

在 `internal/adapters/systemone/mapper.go` 和 `internal/adapters/decisions/mapper.go` 中实现完整的映射逻辑，并通过测试验证。

#### 5.7.3 端到端测试

设计集成测试场景：
1. 通过 System One 插件接收自定义分类配置。
2. 调用 System One 决策上游。
3. 映射结果到标准层。
4. 配置回填到 OpenAI 协议格式。
5. 验证回填后的字段值与原协议兼容。

#### 5.7.4 实际部署验证

在目标决策上游（TypeSafe、百炼、OpenAI）部署测试，验证：
1. 映射的准确性（例如概率分布是否保留）。
2. 置信度丢失是否影响业务决策。
3. 评级题的期望值 vs 选中值在实际风控中的差异。
4. 布尔值选项的序列化是否导致问题。

---

## 6. 总结与建议

### 6.1 设计的可行性评估

**整体可行**。两个协议的三种问题类型存在明确的对应关系：

| System One | OpenAI | 映射难度 |
| --- | --- | --- |
| `noul` | `predicate` | ✅ 简单（置信度缺失可处理）|
| `choice` | `choice` | ⚠️ 中等（类型和形式转换） |
| `score` | `score` | ⚠️ 中等（语义差异需记录） |

通过标准层记录源信息和语义差异，可实现可逆映射且不丢失关键决策信息。

### 6.2 实现建议

1. **阶段一**（第一版）：
   - 实现基础的双向映射（noul ↔ predicate、choice ↔ choice、score ↔ score）。
   - 在标准层记录源类型和语义差异。
   - 编写完整的映射单元测试。
   - 配置校验确保自定义分类的等级数一致。

2. **阶段二**（后续版本）：
   - 支持等级缩放映射（若业务需求）。
   - 实现置信度信号的更聪慧处理（例如从熵推导）。
   - 支持更复杂的结果后处理（例如多题的综合评分）。

3. **文档**：
   - 在 `docs/specs/decision-audit-gateway.md` 补充通用标准层的完整定义。
   - 在各协议插件的文档中说明映射规则和已知限制。
   - 为自定义分类配置提供示例和最佳实践。

### 6.3 关键设计决策

**已确定**：
- 标准层采用分类设计（`binary`、`categorical`、`ordinal`）。
- 保存源类型信息用于逆向映射和审计。
- 使用对象形式存储概率（便于跨协议一致）。
- **（TASK-12 已确认）** `predicate` 与 `noul` 都没有 `confidence`：入映射 `binary.confidence` 恒为空，出映射丢弃（依据官方文档，见勘误与 ADR-0005 附录 B.1）。
- **（TASK-12 已确认）** 两个协议的 `score` 都是概率加权期望：概率分布是 `ordinal` 的权威表示，选中等级需要时由 `Argmax`（并列取较高）导出，出映射由分布重算 `score`；`most_likely` 语义标记已删除（ADR-0005 附录 B.2）。
- **（TASK-12 已确认）** 自定义分类的等级数必须一致（范围 2–10），不一致的运行时答案直接作为异常答案处理，不做等级缩放；概率和容差 1e-3；布尔选项序列化为 `"true"`/`"false"` 并在出映射时按目标请求的选项定义恢复布尔类型；`sourceChoices` 记录源选项的顺序与类型，出映射以目标请求为准（ADR-0005 附录 B.5）。
- **（TASK-12 已确认）** 布尔序列化策略由标准层（`domain.OptionKey`）统一定义，不由各插件自行处理；标准层记录 `sourceChoices`。

**待确认**（需与产品/业务确认；I-02、I-06 保持开放，待研究）：
- **I-06**：置信度缺失时的处理策略（丢弃、使用 1.0、或推导）。当前实现只是约定：出映射在 `confidence` 缺失时填 1（不代表模型置信度），由往返测试固定。
- **I-06**：评级题的取整/映射策略（向下、四舍五入、取最高概率等级）。当前不对 `score` 取整；期望值与最高概率等级可以不同，往返测试固定了这一现状；该差异对真实风控业务的影响尚未验证。
- **I-02**：`predicate` 无 `confidence` 仅按官方文档核实，没有真实响应；`score` 为加权期望亦未经真实抓包验证（I-01）。入映射不核对上游 `score` 与分布的一致性，也不对上游取整行为作假设。

---

## 参考文献

- [sub2api-bailian-protocol.md](./sub2api-bailian-protocol.md) - System One 协议核查
- [decision-audit-gateway.md](../specs/decision-audit-gateway.md) - 规格定义
- [TypeSafe System One API](https://docs.typesafe.ai/api/system-one)
- [阿里云百炼决策模型 API](https://help.aliyun.com/zh/model-studio/decision-model-api)
- [OpenAI Decisions API](https://developers.openai.com/api/reference/resources/decisions/methods/create)


## 勘误（2026-11-28，TASK-08 对照 OpenAI 官方 Decisions 文档核实）

- **`predicate` 无 `confidence`**：官方文档中 `predicate` 答案仅含 `type`、`name`、`probability`。正文 §2.2、§3.1 中"`predicate` 有 `confidence`"的描述与官方文档不符，以本勘误为准；§2.1 的描述是正确的。标准层 `binary.confidence` 对 `predicate` 保持空值（该字段仍保持可空）。
- **Decisions `score` 是期望值，不是选中的整数等级**：官方指南说明 `score` 为各等级索引概率的加权期望，可为小数（如 1.1）；§3.3 及 §6.3 中"OpenAI 返回整型选中值/最可能的等级"的描述不准确，此处与 System One 的语义差异实际并不存在。TASK-12 已据此修正 `domain` 中的语义标记（删除 `ScoreMostLikely`，两个协议均为期望值）与 ADR-0005 的相应表述（附录 B）；§4.2、§4.3.4、§4.4 中的 `most_likely` 与"OpenAI 整型选中值"示例同样作废。
- 以上核实仅基于官方文档（`doc-derived`），没有真实抓包，I-01 仍开放。