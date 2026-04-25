# 名字清洗与匹配键归一化优化 — 设计

**日期**: 2026-04-26
**作者**: brainstorm session (DesolateYH + Claude)

## 背景

OCR 识别游戏截图里的玩家名字时，同一玩家在多张截图里会出现带不同装饰符号、假名、首尾噪音字母/数字的变体（例如 `《、嫣然` / `《嫣然`、`i琴师i` / `1琴师1` / `琴师1`、`七眠11` / `七眠ii`）。当前 `internal/model/name_match.go:NormalizeName` 只处理了一部分标点（`-_.,()'"` 等），未覆盖 `、《》…|・·•` 等装饰符以及日文假名，且对"中文主体 + 1-2 个 OCR 噪音尾巴"这类典型模式没有专门规则。结果是同一玩家被识别成多个 roster 实体，匹配召回率受影响。

数据印证（`data/records.json`，511 条记录、105 个唯一名字）：53 个唯一名字含非中文字符；按"中文主干"分组可识别出至少 12 组明显的 OCR 噪音变体。

## 目标

1. **展示名清洗**：OCR 入库前剥掉装饰符号和明显的 OCR 短尾噪音，让 `records.json` 里的 `name` 字段直接是干净的形式。
2. **匹配键归一化**：让"老数据中带符号的名字"与"新数据中清洗过的名字"在匹配时能命中同一 alias，无需迁移老记录的物理存储。
3. **零误伤"字母/数字明显是身份一部分"的名字**（`伟伟4188`、`AlwAys小艾`、`Mumahaha`）。

## 非目标

- **不迁移老 records.json 的 `name` 字段**（用户决定 D1）。老记录在磁盘上保持原样；只在查询时通过 `NormalizeName` 即时清洗。
- **不修改 `rosterMatchThreshold`（0.96）**。本次清洗已在归一化阶段消化大部分 OCR 噪音，阈值语义不变。
- **不调整 `ScoreName` / Levenshtein 逻辑**。
- **不做模型微调或 PaddleOCR 升级**（这些在 `plan/ocr_accuracy_next_steps.md` 的 Step 1/5，与本次解耦）。

---

## 架构概览

```
[OCR Python 服务] → ParseOCRRecordsWithBoxes
                          ↓
                    CleanName(每条 .Name)        ← 新增（展示清洗）
                          ↓
                  store.AddRecord (持久化)
                          ↓
                  resolveCanonicalNameLocked
                          ↓
                  NormalizeName              ← 内部第一步改为先调 CleanName
                          ↓
                  alias map 命中 / Levenshtein 模糊匹配

[启动加载 records.json]
        ↓
  Load() 读 Aliases[]
        ↓
  对每个 alias 用当前 NormalizeName(alias.AliasName) 重算 key  ← 新增（自动 rekey）
        ↓
  ensureSelfAliasesLocked() 用所有 records 补齐 self-alias
```

**两个新增 / 修改点：**

1. **新增** `internal/model/name_match.go::CleanName(s string) string`
2. **修改** `internal/model/name_match.go::NormalizeName` — 第一步调 `CleanName`
3. **修改** `internal/webapp/ocr.go::ParseOCRRecords` / `ParseOCRRecordsWithBoxes` — 末尾对 `ParsedRecord.Name` 应用 `CleanName`
4. **修改** `internal/webapp/store.go::Load` 的 alias 加载循环 — 用当前 `normalizeName(alias.AliasName)` 重算 key

---

## CleanName 规则定义

**输入**：原始字符串（OCR 输出 / 老数据中的 name）
**输出**：清洗后的字符串（供展示和匹配键）

执行顺序：

1. **全角转半角**：`！-～` → 减去 `0xFEE0`；`　` 全角空格当 ASCII 空格。
2. **TrimSpace**：去掉首尾空白。
3. **整体剥离装饰符**（任意位置都剥）：
   - 标点装饰：`、 《 》 「 」 『 』 【 】 〈 〉 … ・ · • ～ ~ | ‖ ※ ★ ☆ ◇ ◆ ○ ● □ ■ △ ▲ ▽ ▼`
   - 日文假名：Unicode 范围 `U+3040-U+309F`（平假名）和 `U+30A0-U+30FF`（片假名），覆盖 `メ` `へ` `ぁ-ゖ` `ァ-ヿ` 等
4. **二次 TrimSpace + 剥首尾的 `_` `-`**。
5. **OCR 短尾剥离（仅当字符串含至少 1 个汉字 `U+4E00-U+9FFF` 时）**：
   - 首部连续 1-2 个字符且全部属于集合 `{i, I, l, 1, 0, o, O}` → 剥掉
   - 尾部连续 1-2 个字符且全部属于集合 `{i, I, l, 1, 0, o, O}` → 剥掉
   - 严格 ≤ 2 个；3 个及以上一律不剥（保护 `4188` / `AlwAys`）
   - 中间字符不动（保护 `壹芹亿个嘤嘤怪`、`三国high爷` 这种）
6. **空串保护**：如果上述步骤后 `result == ""`，返回**原始输入**（不剥任何东西）。

### 验证表

| 输入 | 输出 | 说明 |
|---|---|---|
| `《、嫣然` | `嫣然` | 装饰符剥除 |
| `メ馍、蘿へ` | `馍蘿` | 假名+`、`剥除 |
| `i琴师i` | `琴师` | OCR 短尾 |
| `七眠11` | `七眠` | OCR 短尾 |
| `枕酒为后1` | `枕酒为后` | OCR 单字符尾 |
| `北海怪兽i` | `北海怪兽` | OCR 单字符尾 |
| `指尖谈柔情0` | `指尖谈柔情` | OCR 单字符尾 |
| `…茉婚\|` | `茉婚` | 装饰符剥除 |
| `自由大徒、` | `自由大徒` | 装饰符剥除 |
| `伟伟4188` | `伟伟4188` | 4 个数字 ≥ 3 → 保留 |
| `AlwAys小艾` | `AlwAys小艾` | 6 个字母 ≥ 3 → 保留 |
| `Mumahaha` | `Mumahaha` | 无中文 → 不进 Step 5 |
| `三国high爷` | `三国high爷` | 字母不在首尾 → 保留 |
| `每月冲一万` | `每月冲一万` | 无变化 |
| `` | `` | 空 → 空 |
| `、《》…` | `、《》…` | 全装饰符 → Step 6 回退 |
| `メへ` | `メへ` | 全假名无中文 → Step 6 回退 |

### 实现约束

- 全程用 `[]rune` 或 `for _, r := range s`，禁止按字节切（防 UTF-8 半字符）
- 装饰符集合用 `map[rune]bool` 或 switch case，避免每次构造
- `CleanName` 必须是幂等：`CleanName(CleanName(s)) == CleanName(s)`，便于 NormalizeName 多次调用安全

---

## NormalizeName 改动

现有逻辑（`internal/model/name_match.go:8-38`）：

```go
func NormalizeName(name string) string {
    s := strings.TrimSpace(strings.ToLower(name))
    if s == "" { return "" }
    // ... 全角→半角、ShouldDropRune、数字混淆映射 0→o 1→l 5→s 8→b
}
```

改后：

```go
func NormalizeName(name string) string {
    s := CleanName(name)                    // ← 新增第一步
    s = strings.TrimSpace(strings.ToLower(s))
    if s == "" { return "" }
    // 其余逻辑原样保留：ShouldDropRune、数字混淆映射
}
```

**为何 CleanName 在最前**：CleanName 已做 TrimSpace 和全角→半角，后续步骤幂等无副作用；ShouldDropRune 与 CleanName 处理的字符集合不重叠（`-_.,()` 与 `、《》…` 互斥），保留 ShouldDropRune 维持现有语义清晰。

**数字混淆映射保留**：CleanName 的 Step 5 已剥首尾的孤立 `0/1/i/l/o`；中间残留的数字（如 `伟伟4188` 的 `4188`）才会进入混淆映射，让 OCR 把 `4188` 错认成 `4l88` / `4lbb` 等变体能匹配上 — 是好行为。

---

## OCR 入库前的清洗调用点

**`internal/webapp/ocr.go`** 内的 `ParseOCRRecords` 和 `ParseOCRRecordsWithBoxes` 函数末尾返回 `[]ParsedRecord` 之前，遍历每条记录：

```go
for i := range records {
    cleaned := model.CleanName(records[i].Name)
    if cleaned != records[i].Name {
        log.Printf("INFO: cleaned name: %q -> %q", records[i].Name, cleaned)
    }
    records[i].Name = cleaned
}
```

**`ocr_text` 字段不变**：原始 OCR 文本仍保留在 `Record.OCRText`（用于审计追溯）。

---

## Alias 表自动 rekey（方案 X）

**关键观察**（`store.go:65-77`）：每次 `Load()` 都会先把 `storeData.Aliases[]` 按 `alias.NormalizedName` 字段直接灌进内存 map，然后 `ensureSelfAliasesLocked()` 用当前 `normalizeName` 为所有 records 补 self-alias。

**改动**（`store.go:67-73`）：

```go
for i := range storeData.Aliases {
    alias := storeData.Aliases[i]
    // Recompute key with current NormalizeName so alias map survives
    // CleanName / NormalizeName upgrades.
    freshNorm := normalizeName(alias.AliasName)
    if freshNorm == "" {
        continue
    }
    alias.NormalizedName = freshNorm
    s.aliasToCanonical[freshNorm] = alias.CanonicalName
    s.aliases[freshNorm] = alias
}
```

**效果**：

- 启动时所有持久化 alias 自动 rekey；无需 schema 版本号、无需手动命令
- 多个老 alias 因新 norm 相同被合并；HitCount/UpdatedAt 取最后处理的那条 — 副作用可接受（canonical 关系完全正确）
- 第一次 `Save()` 后磁盘 `Aliases[]` 自然以新 norm 写入

**风险**：几乎为零。`upsertAliasLocked`（`store.go:658`）本身就用 `normalizeName(aliasName)` 算 key — 持久化字段只是缓存，本次只是不再相信缓存。

---

## 错误处理与边界

| 场景 | 行为 |
|---|---|
| 输入空串 | `CleanName("")` → `""`，`NormalizeName` 现有空串保护链路 |
| 输入仅装饰符 (`、《》…`) | Step 6 回退原样，避免不同装饰串错配 |
| 输入仅假名 (`メへ`) | Step 6 回退原样 |
| OCR 输出含 nil/控制字符 | `for _, r := range` 跳过；非打印字符进入 ShouldDropRune 已有逻辑 |
| Load 时 alias 的 AliasName 为空 | 现有 `if alias.NormalizedName == ""` 在新代码里改成 `if freshNorm == ""`，行为等价 |
| `CleanName` 多次调用 | 必须幂等（实现约束） |

---

## 性能

- `CleanName`：O(n)，n ≤ 几十字符；微秒级
- OCR 入库前每条记录调一次 — 几十条/截图，总开销忽略
- 匹配时 `NormalizeName` 多调一次 `CleanName` — 比 Levenshtein 便宜数量级
- `Load()` 时多算一遍 `normalizeName(alias.AliasName)` — 当前 alias 数量百级别，毫秒级一次性开销

---

## 日志

`ParseOCRRecords` / `ParseOCRRecordsWithBoxes` 内每当 `CleanName(in) != in` 打一行 INFO（见上节代码），便于排查"为什么这个名字被合并/没被合并"。`Load()` 中 alias rekey 在末尾打一行 INFO 总数：`alias index rebuilt: %d entries`。

---

## 测试覆盖

### 1. `internal/model/name_match_test.go`（新增 / 扩展）

**`TestCleanName`** 表驱动，覆盖验证表所有 17 个用例（含空串、全装饰符、全假名回退）。

**`TestCleanName_Idempotent`** 用例：对验证表所有输入，断言 `CleanName(CleanName(s)) == CleanName(s)`。

**`TestNormalizeName`** 扩展用例：

```go
{input: "《嫣然",      want: "嫣然"},
{input: "i琴师I",      want: "琴师"},
{input: "伟伟4188",    want: "伟伟4lbb"},  // 4 个数字保留 → 进入混淆映射
{input: "メ馍、蘿へ",  want: "馍蘿"},
```

### 2. `internal/webapp/store_test.go`（扩展）

**`TestLoadRekeysAliases`**：构造旧版 `records.json` 的 `Aliases[]`（含 `NormalizedName: "iqinshil"` 这种旧 norm），Load 后断言 `aliasToCanonical[新norm]` 命中。

**`TestResolveCanonical_OldNameMatchesNewName`**：先插入老 record `name: "《嫣然"`，再插入新 record `name: "嫣然"`，断言后者被 auto_merge 到老 canonical。

### 3. `internal/webapp/ocr_accuracy_test.go`（扩展）

现有 `TestOCRAccuracy` 框架沿用；跑完看 `name_norm_rate` 相对当前基线提升。基线对照点：`plan/ocr_accuracy_next_steps.md` 的"基线 A"区块。

### 4. 不需改动

`handlers_test.go` / `ocr_test.go` 现有用例的输入若是带装饰符的 fixture（如 `《嫣然`），断言通常对中文主体生效不受影响；个别失配 fixture 在实现阶段顺手更新。

---

## 实施步骤建议（写给后续 writing-plans）

1. 实现 `CleanName` + 它的单测（含幂等性）
2. 改 `NormalizeName` 接入 `CleanName` + 它的单测
3. 改 `ocr.go` 两个 Parse 函数 + 在 `ocr_test.go` 加 1 个集成 case
4. 改 `store.go::Load` alias rekey + `store_test.go` 加 2 个 case
5. 跑 `go test ./...` 全绿
6. 跑 `TestOCRAccuracy` 记录新基线（更新 `plan/ocr_accuracy_next_steps.md` 的基线 B 区）

---

## 决策记录

- **Q1 答 C**：同时做"匹配键归一化"和"展示名清洗"
- **Q2 / Q3 答 B2**：分层规则 + 仅剥首尾 1-2 个孤立 OCR 噪音字符 `{i,I,l,1,0,o,O}`，3 个及以上保留
- **Q4 答 D1**：仅对新数据清洗，不迁移老 `records.json` 的 `name` 字段
- **路径选 1**：双函数分层（CleanName 独立 + NormalizeName 内部调用）
- **方案 X**：alias 表 Load 时自动 rekey，无需 schema 版本号或手动命令
