# OCR 修正飞轮 — 设计稿

日期：2026-10-31
状态：待评审

## 1. 动机

现在的识别链路（引擎 → box 解析 → 升序/降序一致性 → 名字归并）已经把**确定性可推导的错**吃掉了，剩下的错集中在模型对特定字形的读不准上。问题是：**这些错发生时，链路上什么证据都没留**。

- 落盘的 record 只有 `name / ocr_text / count / screenshot_path / batch_id`，每行的 `confidence / box / 原始未清洗文本 / 引擎` 全部丢弃——没有 box 就无法定位"哪一行哪一列错了"。
- 人工修正走 `Store.Update`，只在内存里取了 `oldName` 且改名时只登记一个自别名，**"错读串 → 正确值"这条最值钱的映射被扔掉**；手动补录、删除更是完全无痕。
- 诊断信息只进内存 UI 日志（上限 400 行，重启即失）。
- 唯一的量化入口 `TestOCRAccuracy` 依赖手写的 `tests/ocr_truth/*.csv`，而该目录不存在，永远 skip——线上修正完全不参与量化。

结论：要做飞轮，第一步不是训练，是**把采集地基和量化闭环搭起来**。本轮只做 A（采集）与 B（量化），不碰模型训练。

## 2. 目标 / 非目标 / 反目标

**目标**
- 每次识别把每行的原始证据（box/confidence/raw text/最终值/引擎）旁路落盘，不动 `records.json` 现有结构。
- 每次人工介入（改名、改数字、补录、删除、清批）留下 `before → after` 的修正记录。
- 把修正沉淀成可被识别流程消费的**错误词典/别名**，让同样的错第二次不再犯。
- 提供"本批已核对"动作，把核对过的批次固化成真值，让准确率变成一条可回看的分数曲线。

**非目标（本轮不做）**
- 不做双引擎互证（同图跑 Paddle+腾讯）。
- 不做 PP-OCR 模型微调，不引入任何训练依赖。
- 不重写引擎、解析、归并等既有算法。
- 不改 `records.json` 中已有字段的语义（必须向后兼容，老文件能直接读）。

**反目标（即使实现了也算失败）**
- 一次手误被自动固化成规则，之后持续污染识别结果且无法撤销。
- 采集写入拖慢或影响识别热路径，或让识别在采集失败时也不可用。
- 真值数据集把"没被改过 = 识别正确"当真值，导致准确率被高估。

## 3. 约束

- **向后兼容**：`records.json` 新字段一律 `omitempty`；采集/修正数据全部放在**旁路文件**，可整目录删除而不影响主流程。
- **热路径不能失败**：所有采集写入是"尽力而为"，任何 IO 错误只记日志、不影响识别与入库。
- **并发**：识别与人工编辑可能并发（HTTP handler 与截图流程），修正文件是 append-only，写入需加锁或用追加打开。
- **既有可观测**：沿用 `AddUILog` 输出关键动作，便于人工排查。
- **真值需要能对齐到截图**：`TestOCRAccuracy` 目前硬编码 `tests/ocr_truth/<base>.csv` ↔ 仓库根 `<base>.png`；一个日期可能对应多个批次，需解决命名冲突。
- **测试优先**：项目已有较完善的 Go 单测（`internal/webapp`、`internal/model`）。新增逻辑都要有对应单测，`go test ./...` 必须全绿。

## 4. 方案选择

曾考虑三种飞轮形态：

- **① 纯离线飞轮**：只写 jsonl，热路径完全不改识别行为，回灌靠 CLI 人工跑。最安全、最好回滚，但飞轮要手动转。
- **② 在线全自动回灌**：任何修正立即沉淀为规则并生效。闭环最快，但一次手误直接被固化，需要额外撤销机制。
- **③ 混合（已选定）**：在线只做**保守可判**的自动回灌，其余进待确认队列由 CLI 周期处理。

选 ③ 的理由：它同时满足"闭环尽量快"和"手误不会静默固化"。保守的判定边界之所以关键，是因为名字归并这一层在项目里本来就极谨慎（自动归并线 0.96，fuzzy 合并实质关闭，见 [name_match.go](../../../internal/webapp/name_match.go)、[batch_names.go](../../../internal/webapp/batch_names.go)）——飞轮的回灌必须至少同样保守，否则等于把这里苦心建立的保护从后门拆掉。

配套决策（本次已确认）：
- 真值由**新增的"本批已核对"动作**触发（而非"改过即真值"，后者会把未改动的错读当正确）。
- 本轮**不含**双引擎互证。

## 5. 设计

### 5.1 数据落点与格式

全部放在 `data/` 下，均为旁路：

| 文件 | 谁写 | 谁读 | 内容 |
|---|---|---|---|
| `data/ocr_capture/<batchID>.jsonl` | 识别流程 | CLI / 离线打分 | 引擎原始 items + 行级结果 + 花名册快照 |
| `data/corrections.jsonl` | 人工操作 | CLI / 离线打分 | 每次人工介入的 before→after |
| `data/batch_verified.json` | "本批已核对"动作 | CLI | 已核对批次的集合 |
| `data/ocr_errors.json` | CLI 生成 | **仅人工**（离线报告，不是识别输入） | 错误词典与数字混淆统计 |
| `tests/ocr_truth/<name>.csv` + `tests/ocr_truth/assets/<batchID>.png` + `manifest.json` | **服务端**（核对时） | `TestOCRAccuracy` / 离线打分 | 真值、被识别的那张裁剪图、映射 |
| `tests/ocr_reports/<date>.json` | 离线打分 | 人工 | 分数快照 |

**capture 文件结构**：整文件一条记录（不是每行一条 jsonl 记录），含

- `batch_id, engine, ts, screenshot_path`
- `roster_snapshot`：识别时刻的成员名单 + 别名对（**必须存**，否则离线重放的结果会随花名册增长而漂移、曲线不可比）
- `raw_items`：**引擎原始 cell 级 items**（`text / confidence / box`），来自 `OCRResult.Items`。没有它就无法重放解析层（y 聚类、count 列判定、`rescueCountlessRows`、`findRowGaps`）。
- `rows`：解析后的行级结果

**行级字段（`rows` 里每条）**：
`record_id, row_index, raw_name, clean_name, final_name, welfare_raw, welfare_final, name_conf, welfare_conf, name_box, welfare_box, name_inferred, welfare_inferred`

- `raw_name` 是**引擎原始输出**（清洗前），`clean_name` 是 `CleanName` 之后，`final_name` 是归并/匹配之后写库的值——三者都留才能区分"模型错"还是"清洗/归并错"。
- **命名纪律**：这里的 `welfare_*` 指的是**福利数字**，对应 `ParsedRecord.Count`（string）→ 持久化到 `Record.OCRText`。它**不是** `Record.Count`（那是每个名字的累计出现次序号，前端叫"统计批次"）。真值与打分一律用 welfare 值，用错 `Record.Count` 会静默污染数据。
- `welfare_raw` 取"临近一致性修复前"的值（`rescoreDigits` 之后、`rowCheckMessages` 之前必须先做快照，因为 `rowCheckMessages` 会**就地改写**它），`welfare_final` 取修复后。
- 写入时机在 store 写入**之后**，因为要带上 `record_id`（`AddWithBatch` 返回），这是 corrections 与 capture 的 join key。

**corrections 行**关联到 record_id 与 batch_id，记录 `field, before, after, source`（`edit / delete / manual_add / clear_batch`），并把该 record 对应的 capture 行里的 `raw_name` 一并冗余进来（否则 record 被删除后就 join 不上了）。

### 5.2 采集点

- [recognize.go](../../../internal/webapp/recognize.go)：`recognizeAndStore` 在入库循环里收集 `(Record, ParsedRecord)` 对，循环结束后写 capture jsonl。
- [handlers.go](../../../internal/webapp/handlers.go) `handleUpdate`（PUT `/api/records/:id`）：记 `edit`，字段级 diff。
- `handleManualAdd`：记 `manual_add`（这是"整行漏识"的信号）。
- `handleBatchDelete`：记 `delete`（这是"误识/噪音行"的信号，含被删 record 的原始字段）。
- `handleClearBatch` / `handleClearAll`：记 `clear_batch` / `clear_all`（标记这批数据不可信，避免污染词典）。

### 5.3 保守自动回灌（在线部分，风险最高）

**只处理名字类修正，且必须满足全部条件才自动生效：**

1. 是一次 `edit`，且只改了 `name`（数字改动不参与自动回灌）。
2. 该 record 在 capture 里**有 `raw_name`**（引擎原始误读串）。**拿不到就不自动回灌**——退回"改前的 canonical 名"是错的：那个名字是已入库的成员名，拿它当错读串会把真人降级成别名（见下条）。此时只记 corrections，不生效。
3. 新名字 `normalizeName(after)` 能在现有成员名单里**精确命中一个已存在成员**（`normalizeName` 相等）——即用户把一个误读改写回一个已知的人。
4. `normalizeName(raw_name)` **不等于任何已有成员的名字**（同样按 `normalizeName` 判定），否则该"误读串"本就是别的真人，不能吞并。

命中则把 `raw_name → after` 登记为别名并立即持久化，下次识别即生效。每条自动回灌都要 `AddUILog`，并带来源标记以便回滚。

不满足条件的（改数字、新名字不是已知成员、删除、补录、无 raw_name）**只收集不自动应用**，进 `data/corrections.jsonl`，由 CLI 汇入待确认报告。

**单一别名通道（避免两套归并互相打架）**：运行时识别消费别名**只走 Store 的别名表**（即 `records.json` 的 `aliases`，经既有 `MatchKnownName`/`ReconcileBatchNames`/`resolveCanonicalNameLocked` 生效）。`data/ocr_errors.json` **不作为识别输入**，它只是 CLI 产出的离线报告与数字混淆统计。

**来源标记**：给 `model.NameAlias` 增加一个 `Source string \`json:"source,omitempty"\`` 字段（向后兼容），自动回灌写入 `manual_correction`，供 CLI 撤销与统计区分"自动学到"和"整批归并学到"的别名。

**回滚**：CLI 提供按 `Source`/时间戳撤销自动回灌别名的命令。

### 5.4 "本批已核对" → 真值

- 新增接口与 UI 动作（批次行上一个按钮）；**服务端在核对时负责产出真值**（它此刻同时握有内存数据与图像字节）：
  - 把 batchID 写入 `data/batch_verified.json`；
  - 用该批次 record 的 `final_name + welfare 值（即 Record.OCRText）` 写 `tests/ocr_truth/<name>.csv`——**真值列是 welfare 值，不是 `Record.Count`**；
  - 把**当时真正喂给引擎的那张图**（`cropLeftColumn` 的产物，而非仓库根整图）存到 `tests/ocr_truth/assets/<batchID>.png`，并在 `manifest.json` 记 `csv → image` 映射。
- `TestOCRAccuracy` 改为**优先读 manifest** 定位真值与图像，读不到再退回 `<base>.png`（兼容旧的手写 CSV）。这样一来，线上核对批次与在线回归对同一张图，可复现。
- 命名：同一日期只有一个已核对批次时用 `<YYYYMMDD>.csv`；一天多批次时用 `truth_<batchID>.csv`。命名细节留给 builder。

### 5.5 两个打分器（B 的核心）

区分两类回归，缺一不可：

- **离线重放打分**（新增，飞轮主指标）：读 `data/ocr_capture/*` 的 `raw_items` + 真值，**只重放 Go 侧解析/一致性/归并这几层**（不跑引擎），复现"改成现在这样会不会更好"。因为用的是 capture 里的 `raw_items` 与 `roster_snapshot`，同一批的分数**不随花名册增长而漂移**，秒级、确定性。用当前代码重放历史批次 = 拿今天的算法打昨天的图。
- **在线 `TestOCRAccuracy`**（改造）：仍需 Python 服务在跑，衡量**引擎/预处理层**的改动效果。改造后支持 manifest 定位真值与图像。

期望产出：一个可回看的分数曲线（每次改动前后对比 `name_exact / name_norm / welfare_exact / row_recall`）。

### 5.6 CLI 职责（离线飞轮）

一个本地 CLI（不进现有 `cmd/cli`——它是连远端 :9090 的 HTTP 客户端，语义不同）：
- 由 capture + corrections 汇总生成/更新 `data/ocr_errors.json`（错误词典、数字混淆统计；**仅供人看，不进识别路径**）。
- 维护 `tests/ocr_truth/manifest.json`（真值 CSV 由服务端在核对时产出，CLI 负责汇总与补全映射）。
- 生成待确认报告（哪些修正够格但没自动回灌、哪些行被删/被改进可疑）。
- 撤销已自动回灌的别名（按 `NameAlias.Source`/时间戳）。

## 6. 交付物与验收

- 新的旁路数据文件在上述位置按预期产生，且 `data/` 整个删掉后主流程照常。
- `go test ./...` 全绿，且新增：capture 写入、corrections 记录、保守回灌判定（含反例：改数字/新名不是已知成员时**不**回灌）、离线重放打分、manifest 定位。
- `TestOCRAccuracy` 在有真值时能跑出四项分数（此前一直 skip）。
- 一次真人操作可完整走通：识别 → 改错 → 标"已核对" → 跑 CLI → 看到词典与分数变化。

## 7. 留给 builder 的部分

- 具体 struct 字段名、文件与函数划分、是否新增 `cmd/flywheel` 还是复用现有工具形态。
- 采样/裁剪（是否把名字列的 crop 存图）本轮不做，但 capture 已留 `name_box`，后续可扩展。
- UI 按钮的样式与文案；是否需要额外的只读"飞轮状态"面板。
- 回灌别名的失效/撤销的 CLI 参数细节。

## 8. 已确认决策与小记

- 用户决策：混合回灌；新增"本批已核对"动作；本轮不含双引擎互证；**B 做完整版（含离线重放打分器）**。
- 我的判断（builder 可复核）：
  - 旁路文件布局；capture 在入库后写以带 `record_id`；welfare 与 `Record.Count` 的命名纪律。
  - capture 连带存引擎原始 items 与花名册快照，让离线重放既覆盖解析层又不受花名册漂移影响。
  - 保守回灌四条判定（去掉"退回改前 canonical 名"的歧义回退；第 3/4 条按 `normalizeName` 判定）。
  - 单一别名通道：运行时只认 Store 别名表，`ocr_errors.json` 仅为离线报告。
  - 真值由服务端在核对时产出，并存下被识别的那张裁剪图 + manifest；`NameAlias` 新增 `Source` 字段。
  - 离线重放作为飞轮主指标。
