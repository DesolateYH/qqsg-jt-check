# OCR 修正飞轮 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让识别链路把每一行的原始证据、每一次人工修正、每一个已核对批次全部旁路落盘，从而把人工修正沉淀成可被识别流程消费的别名，并把准确率变成一条可回看的分数曲线。

**Architecture:** 全部采集/修正数据写在 `data/` 下的旁路文件（`ocr_capture/`、`corrections.jsonl`、`batch_verified.json`），可整目录删除而不影响主流程；写入一律"尽力而为"，IO 错误只记日志。运行时识别只消费 Store 的别名表这一条通道，在线只做保守可判的名字类自动回灌。离线侧由一个新增的 `cmd/flywheel` CLI 负责汇总错误词典、离线重放打分与撤销回灌。

**Tech Stack:** Go 1.25（`encoding/json`、`encoding/csv`、`image/png`、`sync`）、Gin（HTTP handler）、既有 `internal/webapp` 测试基建（`newTestApp` / `newTestStore` / `mkRect`）。不引入任何新依赖。

**Spec:** [docs/superpowers/specs/2026-10-31-ocr-flywheel-design.md](../specs/2026-10-31-ocr-flywheel-design.md)

## Global Constraints

- **向后兼容**：`records.json` 新字段一律 `omitempty`；采集/修正数据全部放在旁路文件，可整目录删除而不影响主流程。
- **热路径不能失败**：所有采集写入是"尽力而为"，任何 IO 错误只记日志（`log.Printf` 或 `AddUILog`）、不影响识别与入库。
- **并发**：`corrections.jsonl` 是 append-only，写入需加锁（包级 `sync.Mutex` + `O_APPEND`）。
- **既有可观测**：沿用 `AddUILog` 输出关键动作。
- **测试优先**：`go test ./...` 必须全绿；新增逻辑都要有对应单测。
- **命名纪律**：本计划中 `welfare_*` 一律指**福利数字**，对应 `ParsedRecord.Count`（string）→ 持久化到 `Record.OCRText`。它**不是** `Record.Count`（那是每个名字的累计出现次序号，前端叫"统计批次"）。真值与打分一律用 welfare 值。
- **不做**：双引擎互证、PP-OCR 微调、重写引擎/解析/归并算法。
- **Go 版本**：`go 1.25.0`（见 [go.mod](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/go.mod)）。

## Review Focus

以下是最可能咬人的输入/条件，每一条都在其所属任务的测试步骤里被钉死：

1. **`Record.Count`（统计批次序号）与福利数字混淆** → 若采集/真值误用 `Record.Count`，会静默污染真值与打分。真值 CSV 与 capture 行必须取 `Record.OCRText`（welfare）。钉在 Task 1、Task 4。
2. **保守回灌把真人降级成别名** → 用户把一个误读改名回一个已知成员，但那个"误读串"其实是另一个真人时，不得吞并。钉在 Task 3（反例测试：raw_name 本身是成员时**不**回灌）。
3. **采集失败拖垮识别热路径** → 磁盘满/权限不足/目录只读时，识别与入库必须照常。钉在 Task 1（`writeCapture` 返回错误由调用方忽略的测试）。
4. **真值把"没被改过"当正确** → 真值只由显式"本批已核对"动作产出，且取核对时刻的最终值。钉在 Task 4。
5. **一天多批次真值互相覆盖** → 同一天第二个被核对批次必须用 `truth_<batchID>.csv`，两张真值都留在 manifest 里。钉在 Task 4。

---

## File Structure

**新增：**
- `internal/webapp/truth.go` — 真值/打分共用原语：`truthRow`、`accuracyMetrics`、`loadTruthCSV`、`scoreAgainstTruth`、manifest 读写、真值 CSV 写出。此前这些散落在 `ocr_accuracy_test.go`（测试文件，生产代码无法 import），本次提到生产文件。
- `internal/webapp/capture.go` — capture 旁路文件与识别图资产的写入/读取，路径推导。
- `internal/webapp/corrections.go` — 修正日志（append-only）类型与写入。
- `internal/webapp/reflow.go` — 保守自动回灌判定（纯函数）+ 回灌落点。
- `internal/webapp/verify.go` — "本批已核对" HTTP handler：写 `batch_verified.json`、真值 CSV、图资产、manifest。
- `internal/webapp/flywheel.go` — 离线侧：错误词典报告、待确认清单、离线重放打分、撤销回灌别名。
- `cmd/flywheel/main.go` — CLI 入口（`report` / `replay` / `undo`）。
- 各新增文件的 `_test.go`。

**修改：**
- `internal/webapp/util.go` — `ParsedRecord` 增加 `RawName`、`NameInferred` 证据字段并在解析器中赋值。
- `internal/model/model.go` — `NameAlias` 增加 `Source` 字段。
- `internal/webapp/store.go` — `Get` / `HasNormalizedMember` / `AddAlias` / `RecordsByBatchID` / `RosterSnapshot` / `DeleteAliasesBySource` / `upsertAliasWithSourceLocked`。
- `internal/webapp/recognize.go` — 入库循环收集证据并写 capture。
- `internal/webapp/handlers.go` — `handleUpdate`/`handleManualAdd`/`handleBatchDelete`/`handleClearBatch`/`handleClearAll` 写修正日志；`handleUpdate` 接保守回灌。
- `internal/webapp/server.go` — 注册 `POST /api/records/verify-batch`。
- `internal/webapp/static/index.html` — 批次工具栏加"标记已核对"按钮。
- `internal/webapp/ocr_accuracy_test.go` — 改用 `truth.go` 的原语；支持 manifest 定位真值与图像。

**执行顺序与并行（冲突提示）：** Task 1 必须最先完成。之后 Task 2 与 Task 4 可并行；Task 3（依赖 2）、Task 5、Task 6（依赖 4）可并行；Task 7 依赖 6。同一文件的改动不得并行（`handlers.go`：Task 2/3 串行；`truth.go`：Task 1/4/6 串行；`flywheel.go`：Task 6/7 串行）。

---

### Task 1: 证据地基 —— ParsedRecord 证据字段 + capture 写入 + 真值原语上提

**Files:**
- Create: `internal/webapp/truth.go`
- Create: `internal/webapp/capture.go`
- Create: `internal/webapp/capture_test.go`
- Create: `internal/webapp/truth_test.go`
- Modify: `internal/webapp/util.go`（`ParsedRecord` 定义 + `ParseOCRRecordsWithBoxes` + `rescueCountlessRows`）
- Modify: `internal/webapp/recognize.go`
- Modify: `internal/webapp/ocr_accuracy_test.go`（删除已上提的 `truthRow`/`accuracyMetrics`/`loadTruthCSV`/`scoreAgainstTruth` 定义）

**Interfaces:**
- Consumes: `model.OCRItem`、`model.CleanName`、`Store.RosterSnapshot`（本任务新增）。
- Produces:
  - `ParsedRecord.RawName string`（引擎原始未清洗名字）、`ParsedRecord.NameInferred bool`
  - `type rosterSnapshot struct { Names []string \`json:"names"\`; Aliases map[string]NameAlias \`json:"aliases"\` }`
  - `type captureRow struct { RecordID string \`json:"record_id"\`; RowIndex int \`json:"row_index"\`; RawName string \`json:"raw_name"\`; CleanName string \`json:"clean_name"\`; FinalName string \`json:"final_name"\`; WelfareRaw string \`json:"welfare_raw"\`; WelfareFinal string \`json:"welfare_final"\`; NameConf float64 \`json:"name_conf"\`; WelfareConf float64 \`json:"welfare_conf"\`; NameBox [][]float64 \`json:"name_box,omitempty"\`; WelfareBox [][]float64 \`json:"welfare_box,omitempty"\`; NameInferred bool \`json:"name_inferred"\`; WelfareInferred bool \`json:"welfare_inferred"\` }`
  - `type captureFile struct { BatchID string \`json:"batch_id"\`; Engine string \`json:"engine"\`; TS time.Time \`json:"ts"\`; ScreenshotPath string \`json:"screenshot_path"\`; ImagePath string \`json:"image_path,omitempty"\`; RosterSnapshot rosterSnapshot \`json:"roster_snapshot"\`; RawItems []OCRItem \`json:"raw_items"\`; Rows []captureRow \`json:"rows"\` }`
  - `func captureDir(dataPath string) string` → `filepath.Join(filepath.Dir(dataPath), "ocr_capture")`
  - `func captureFilePath(dataPath, batchID string) string` → `<captureDir>/<batchID>.jsonl`
  - `func captureAssetPath(dataPath, batchID string) string` → `<captureDir>/assets/<batchID>.png`
  - `func writeCapture(dataPath string, cf captureFile, img image.Image) error`
  - `func readCapture(path string) (captureFile, error)`
  - `func (s *Store) RosterSnapshot() rosterSnapshot`
  - truth.go: `truthRow`、`accuracyMetrics`、`loadTruthCSV`、`scoreAgainstTruth`（签名与现测试文件一致）

- [ ] **Step 1: 写失败测试 —— 解析器保留引擎原始名**

在 `internal/webapp/capture_test.go`：

```go
func TestParseOCRRecordsWithBoxesKeepsRawName(t *testing.T) {
	items := []OCRItem{
		{Text: "张三、", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
		{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
	}
	recs := ParseOCRRecordsWithBoxes(items)
	if len(recs) != 1 {
		t.Fatalf("want 1 record, got %d", len(recs))
	}
	if recs[0].RawName != "张三、" {
		t.Fatalf("RawName=%q, want 张三、", recs[0].RawName)
	}
	if recs[0].Name != model.CleanName("张三、") {
		t.Fatalf("Name=%q, want cleaned", recs[0].Name)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestParseOCRRecordsWithBoxesKeepsRawName -v`
Expected: FAIL —— `RawName` 字段不存在（编译错误）。

- [ ] **Step 3: 给 `ParsedRecord` 加证据字段并在解析器赋值**

[util.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/util.go#L14-L24) 的 `ParsedRecord` 增加：

```go
	// RawName is the engine's original text for the name (before CleanName).
	RawName string
	// NameInferred marks a row whose name was not read (placeholder) or that
	// was rescued without any count to vouch for it.
	NameInferred bool
```

在 `ParseOCRRecordsWithBoxes` 里：`results[rowIdx] = ParsedRecord{...}` 处补 `RawName: name`；`name == ""` 占位分支（`name = fmt.Sprintf("未识别(%d)", unnamed)`）处置 `NameInferred: true`。在 `rescueCountlessRows` 构造 `ParsedRecord` 处置 `RawName: strings.TrimSpace(strings.Join(texts, ""))`、`NameInferred: true`。

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestParseOCRRecordsWithBoxesKeepsRawName -v`
Expected: PASS

- [ ] **Step 5: 写失败测试 —— capture 往返 + 图资产落盘**

在 `internal/webapp/capture_test.go`：

```go
func TestWriteCaptureRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data", "records.json")
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	cf := captureFile{
		BatchID: "202611011", Engine: "paddle", TS: time.Now(), ScreenshotPath: "20261101.png",
		RosterSnapshot: rosterSnapshot{Names: []string{"张三"}, Aliases: map[string]NameAlias{}},
		RawItems: []OCRItem{
			{Text: "张三", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
		},
		Rows: []captureRow{{
			RecordID: "r1", RowIndex: 0, RawName: "张三", CleanName: "张三", FinalName: "张三",
			WelfareRaw: "33", WelfareFinal: "33", NameConf: 0.9, WelfareConf: 0.9,
		}},
	}
	if err := writeCapture(dataPath, cf, img); err != nil {
		t.Fatalf("writeCapture: %v", err)
	}
	got, err := readCapture(captureFilePath(dataPath, "202611011"))
	if err != nil {
		t.Fatalf("readCapture: %v", err)
	}
	if got.BatchID != "202611011" || len(got.Rows) != 1 || got.Rows[0].WelfareRaw != "33" {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if len(got.RawItems) != 2 {
		t.Fatalf("raw_items=%d, want 2", len(got.RawItems))
	}
	if _, err := os.Stat(captureAssetPath(dataPath, "202611011")); err != nil {
		t.Fatalf("capture asset missing: %v", err)
	}
}
```

- [ ] **Step 6: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestWriteCaptureRoundTrip -v`
Expected: FAIL —— `writeCapture` / `readCapture` 未定义。

- [ ] **Step 7: 实现 capture.go**

`writeCapture`：`os.MkdirAll(captureDir(dataPath))` → `json.Marshal(cf)` → `os.WriteFile(captureFilePath(dataPath, cf.BatchID), append(b, '\n'), 0o644)`；随后把 `img` 以 PNG 写到 `captureAssetPath`（`MkdirAll` 其父目录）。`cf.ImagePath` 在写出前若为空则置为相对 `ocr_capture/` 的 `assets/<batchID>.png`。任一步出错直接返回该错误（调用方负责忽略）。

`readCapture`：`os.ReadFile` → `json.Unmarshal` 整个文件内容（容忍尾部换行）。

- [ ] **Step 8: 写失败测试 —— recognize 落 capture**

在 `internal/webapp/capture_test.go`：

```go
func TestRecognizeAndStoreWritesCapture(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{result: OCRResult{Engine: "paddle", Items: []OCRItem{
		{Text: "李四", Confidence: 0.88, Box: mkRect(50, 40, 130, 60)},
		{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
		{Text: "张三", Confidence: 0.95, Box: mkRect(50, 100, 130, 120)},
		{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
	}}}
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if _, _, err := a.recognizeAndStore(img, "shot.png", time.Time{}); err != nil {
		t.Fatalf("recognizeAndStore: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(captureDir(a.dataPath), "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("capture files=%v, want 1", files)
	}
	cf, err := readCapture(files[0])
	if err != nil {
		t.Fatalf("readCapture: %v", err)
	}
	if len(cf.Rows) != 2 || cf.Engine != "paddle" {
		t.Fatalf("rows=%d engine=%q", len(cf.Rows), cf.Engine)
	}
	for _, row := range cf.Rows {
		if row.RecordID == "" || row.FinalName == "" {
			t.Fatalf("row missing join key: %+v", row)
		}
	}
}
```

- [ ] **Step 9: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestRecognizeAndStoreWritesCapture -v`
Expected: FAIL —— 没有 capture 文件。

- [ ] **Step 10: 在 `recognizeAndStore` 落 capture**

[recognize.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/recognize.go) 里：

1. 在 `for _, msg := range rowCheckMessages(records)` **之前**做快照：`welfareRaw := make([]string, len(records)); for i := range records { welfareRaw[i] = records[i].Count }`（`rowCheckMessages` 会就地改写 `Count`）。
2. 入库循环收集 `(Record, ParsedRecord, welfareFinal)` 三元组：把现有 `for _, rec := range records` 改为带索引的 `for i, rec := range records`，`AddWithBatch` 成功后按 `captureRow` 组装：`RecordID: r.ID, RowIndex: i, RawName: rec.RawName, CleanName: rec.Name, FinalName: r.Name, WelfareRaw: welfareRaw[i], WelfareFinal: rec.Count, NameConf: rec.NameConfidence, WelfareConf: rec.CountConfidence, NameBox: rec.NameBox, WelfareBox: rec.CountBox, NameInferred: rec.NameInferred, WelfareInferred: rec.CountInferred`。
3. 循环后若收集到行：构造 `captureFile`（`Engine: ocrResult.Engine`、`RosterSnapshot: a.store.RosterSnapshot()`、`RawItems: ocrResult.Items`、`ScreenshotPath: screenshotPath`），`if err := writeCapture(a.dataPath, cf, img); err != nil { log.Printf("write capture failed: %v", err) }`（**忽略错误**）。

- [ ] **Step 11: 加 `RosterSnapshot` 并实现 truth.go**

[store.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/store.go) 加：

```go
func (s *Store) RosterSnapshot() rosterSnapshot
```

（RLock；`Names` = `s.nameCounter` 的非空 key 排序；`Aliases` = `s.aliases` 的浅拷贝。）

新建 `truth.go`，把 `ocr_accuracy_test.go` 中 `truthRow`、`accuracyMetrics`、`loadTruthCSV`、`scoreAgainstTruth` 原样搬入（仅改包内可见性不变），并从测试文件删除这四个定义。

- [ ] **Step 12: 运行确认通过（含既有测试不回归）**

Run: `go test ./...`
Expected: 全绿（`TestOCRAccuracy` 仍因无真值而 skip）。

- [ ] **Step 13: 提交**

```bash
git add internal/webapp/truth.go internal/webapp/capture.go internal/webapp/capture_test.go internal/webapp/truth_test.go internal/webapp/util.go internal/webapp/recognize.go internal/webapp/store.go internal/webapp/ocr_accuracy_test.go
git commit -m "feat(flywheel): capture per-row OCR evidence and extract truth primitives"
```

---

### Task 2: 修正日志 —— edit / manual_add / delete / clear 的 before→after

**Files:**
- Create: `internal/webapp/corrections.go`
- Create: `internal/webapp/corrections_test.go`
- Modify: `internal/webapp/handlers.go`（`handleUpdate` / `handleManualAdd` / `handleBatchDelete` / `handleClearBatch` / `handleClearAll`）
- Modify: `internal/webapp/store.go`（新增 `Get`）

**Interfaces:**
- Consumes: `captureFilePath`/`readCapture`（Task 1）。
- Produces:
  - `type correction struct { TS time.Time \`json:"ts"\`; BatchID string \`json:"batch_id"\`; RecordID string \`json:"record_id"\`; Field string \`json:"field"\`; Before string \`json:"before"\`; After string \`json:"after"\`; Source string \`json:"source"\`; RawName string \`json:"raw_name,omitempty"\`; AutoApplied bool \`json:"auto_applied"\` }`
  - `func correctionsFilePath(dataPath string) string` → `filepath.Join(filepath.Dir(dataPath), "corrections.jsonl")`
  - `func appendCorrection(dataPath string, c correction) error`（包级 `sync.Mutex`，`O_APPEND|O_CREATE|O_WRONLY`）
  - `func (s *Store) Get(id string) (Record, bool)`

- [ ] **Step 1: 写失败测试 —— `Store.Get` 与 `appendCorrection` 追加**

在 `internal/webapp/corrections_test.go`：

```go
func TestAppendCorrectionAppends(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data", "records.json")
	for i, before := range []string{"33", "22"} {
		if err := appendCorrection(dataPath, correction{
			TS: time.Now(), RecordID: "r" + strconv.Itoa(i), Field: "ocr_text",
			Before: before, After: "44", Source: "edit",
		}); err != nil {
			t.Fatalf("appendCorrection: %v", err)
		}
	}
	lines := readCorrectionLines(t, dataPath)
	if len(lines) != 2 || lines[0].Before != "33" || lines[1].Before != "22" {
		t.Fatalf("unexpected lines: %+v", lines)
	}
}

func TestStoreGet(t *testing.T) {
	s := newTestStore(t)
	r, _ := s.Add("hero", "33", "a.png")
	got, ok := s.Get(r.ID)
	if !ok || got.Name != "hero" {
		t.Fatalf("Get(%s)=%+v ok=%v", r.ID, got, ok)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatalf("Get(missing) should be false")
	}
}
```

`readCorrectionLines` 辅助（同文件）：

```go
func readCorrectionLines(t *testing.T, dataPath string) []correction {
	t.Helper()
	b, err := os.ReadFile(correctionsFilePath(dataPath))
	if err != nil {
		t.Fatalf("read corrections: %v", err)
	}
	var out []correction
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c correction
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("unmarshal %q: %v", line, err)
		}
		out = append(out, c)
	}
	return out
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run 'TestAppendCorrectionAppends|TestStoreGet' -v`
Expected: FAIL —— `appendCorrection` / `Store.Get` 未定义。

- [ ] **Step 3: 实现 corrections.go 与 `Store.Get`**

`appendCorrection`：加锁 → `os.MkdirAll(filepath.Dir(path))` → `os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)` → 写 `json.Marshal(c)` + `'\n'` → Close。任何错误原样返回，由调用方忽略。

`Store.Get`：`RLock` 遍历 `s.records` 命中 `ID` 返回。

- [ ] **Step 4: 写失败测试 —— edit 记录字段级 diff**

在 `internal/webapp/corrections_test.go`：

```go
func TestHandleUpdateRecordsCorrections(t *testing.T) {
	a, r := newTestApp(t)
	rec, _ := a.store.Add("hero", "33", "a.png")
	body, _ := json.Marshal(updateReq{Name: "hero", OCRText: "44", Count: rec.Count})
	req := httptest.NewRequest(http.MethodPut, "/api/records/"+rec.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	lines := readCorrectionLines(t, a.dataPath)
	var found bool
	for _, c := range lines {
		if c.Source == "edit" && c.Field == "ocr_text" && c.Before == "33" && c.After == "44" {
			found = true
		}
		if c.Field == "name" {
			t.Fatalf("unchanged name must not be logged: %+v", c)
		}
	}
	if !found {
		t.Fatalf("missing ocr_text correction: %+v", lines)
	}
}
```

- [ ] **Step 5: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestHandleUpdateRecordsCorrections -v`
Expected: FAIL —— 没有 corrections 文件。

- [ ] **Step 6: 在 handlers 里接修正日志**

[handlers.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/handlers.go) 各 handler（用 `a.dataPath` 写、忽略错误）：

- `handleUpdate`：先 `old, ok := a.store.Get(id)`；`ok` 则按字段 diff，各自 `appendCorrection`：
  - 名字变化 → `Field:"name", Before: old.Name, After: strings.TrimSpace(req.Name), Source:"edit"`；
  - `req.OCRText != "" && req.OCRText != old.OCRText` → `Field:"ocr_text", Before: old.OCRText, After: req.OCRText`；
  - `req.Count >= 0 && req.Count != old.Count` → `Field:"count", Before: strconv.Itoa(old.Count), After: strconv.Itoa(req.Count)`。
  每条修正的 `RawName` 来自 capture：按 `old.BatchID` 读 `captureFilePath(a.dataPath, old.BatchID)`，取 `RecordID == id` 的行 `RawName`（读不到留空）。`BatchID: old.BatchID`、`RecordID: id`。
- `handleManualAdd`：`Source:"manual_add", Field:"name"`（Before 空、After 新名）+ `Field:"ocr_text"`（After 为传入值）。
- `handleBatchDelete`：对每个 id `Get` 后写一条 `Source:"delete", Field:"row", Before: name+"|"+ocrText, After:""`。
- `handleClearBatch`：`Source:"clear_batch", Field:"batch", Before: batchID, After:""`。
- `handleClearAll`：`Source:"clear_all", Field:"all"`。

- [ ] **Step 7: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestHandleUpdateRecordsCorrections -v`
Expected: PASS

- [ ] **Step 8: 提交**

```bash
git add internal/webapp/corrections.go internal/webapp/corrections_test.go internal/webapp/handlers.go internal/webapp/store.go
git commit -m "feat(flywheel): journal human corrections (edit/add/delete/clear)"
```

---

### Task 3: 保守自动回灌（在线）

**Files:**
- Create: `internal/webapp/reflow.go`
- Create: `internal/webapp/reflow_test.go`
- Modify: `internal/model/model.go`（`NameAlias.Source`）
- Modify: `internal/webapp/store.go`（`upsertAliasWithSourceLocked` 重构、`AddAlias`、`HasNormalizedMember`）
- Modify: `internal/webapp/handlers.go`（`handleUpdate` 接回灌；Task 2 已建立 diff 读取）

**Interfaces:**
- Consumes: Task 1 的 capture 读取；Task 2 的 `correction`。
- Produces:
  - `model.NameAlias.Source string \`json:"source,omitempty"\``
  - `func shouldAutoReflow(rawName, afterName string, memberNorm func(string) bool) bool`
  - `func (s *Store) HasNormalizedMember(norm string) bool`
  - `func (s *Store) AddAlias(aliasName, canonicalName, source string) error`
  - `func (s *Store) upsertAliasWithSourceLocked(aliasName, canonicalName string, score float64, source string)`

- [ ] **Step 1: 写失败测试 —— 判定纯函数（含反例）**

在 `internal/webapp/reflow_test.go`：

```go
func TestShouldAutoReflow(t *testing.T) {
	member := func(norm string) bool { return norm == "hero" || norm == "mage" }

	if !shouldAutoReflow("herox", "hero", member) {
		t.Fatal("raw 非成员、after 是成员：应回灌")
	}
	if shouldAutoReflow("", "hero", member) {
		t.Fatal("拿不到 raw_name：不应回灌")
	}
	if shouldAutoReflow("mage", "hero", member) {
		t.Fatal("raw_name 本身是成员（真人）：不应吞并")
	}
	if shouldAutoReflow("herox", "herox2", member) {
		t.Fatal("after 不是已知成员：不应回灌")
	}
	if shouldAutoReflow("hero", "hero", member) {
		t.Fatal("raw 与 after 同归一：无信息，不应回灌")
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestShouldAutoReflow -v`
Expected: FAIL —— `shouldAutoReflow` 未定义。

- [ ] **Step 3: 实现 `shouldAutoReflow`**

```go
// shouldAutoReflow decides whether a name-only edit may be learned as an alias.
// It requires an engine raw_name, an after-name that is an existing member, and
// a raw_name that is not itself an existing member.
func shouldAutoReflow(rawName, afterName string, memberNorm func(string) bool) bool {
	rawNorm := normalizeName(rawName)
	afterNorm := normalizeName(afterName)
	if rawNorm == "" || afterNorm == "" || rawNorm == afterNorm {
		return false
	}
	if !memberNorm(afterNorm) {
		return false
	}
	if memberNorm(rawNorm) {
		return false
	}
	return true
}
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestShouldAutoReflow -v`
Expected: PASS

- [ ] **Step 5: 写失败测试 —— 回灌集成（正例 + 反例）**

在 `internal/webapp/reflow_test.go`：

```go
func TestHandleUpdateAutoReflow(t *testing.T) {
	a, r := newTestApp(t)
	_, _ = a.store.Add("英雄", "10", "seed.png") // 让"英雄"成为既有成员
	victim, _ := a.store.Add("英雄叉", "20", "v.png")
	// 该 record 的 capture 行提供引擎原始误读串
	_ = writeCapture(a.dataPath, captureFile{
		BatchID: victim.BatchID, Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"英雄", "英雄叉"}, Aliases: map[string]NameAlias{}},
		Rows: []captureRow{{RecordID: victim.ID, RawName: "英雄叉", CleanName: "英雄叉", FinalName: "英雄叉"}},
	}, image.NewRGBA(image.Rect(0, 0, 2, 2)))

	body, _ := json.Marshal(updateReq{Name: "英雄", OCRText: "20", Count: victim.Count})
	req := httptest.NewRequest(http.MethodPut, "/api/records/"+victim.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	got := a.store.MatchKnownName("英雄叉", rosterMatchThreshold)
	if got != "英雄" {
		t.Fatalf("alias not learned: MatchKnownName=%q", got)
	}
	var logged bool
	for _, c := range readCorrectionLines(t, a.dataPath) {
		if c.Source == "edit" && c.Field == "name" && c.AutoApplied {
			logged = true
		}
	}
	if !logged {
		t.Fatal("auto-applied correction should be flagged")
	}
}
```

反例（独立测试）：把 victim 改名为一个**非成员**新名（如 `"英雄乙"`），断言 `MatchKnownName("英雄叉", ...) == "英雄叉"` 且没有 `AutoApplied` 的修正行。

- [ ] **Step 6: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestHandleUpdateAutoReflow -v`
Expected: FAIL —— 别名未学习。

- [ ] **Step 7: 加 `NameAlias.Source` 与 Store 接口**

[model.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/model/model.go#L97-L104) 的 `NameAlias` 增加 `Source string \`json:"source,omitempty"\``。

[store.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/store.go#L771-L801) 重构：

```go
func (s *Store) upsertAliasLocked(aliasName, canonicalName string, score float64) {
	s.upsertAliasWithSourceLocked(aliasName, canonicalName, score, "")
}

func (s *Store) upsertAliasWithSourceLocked(aliasName, canonicalName string, score float64, source string) {
	// 既有逻辑不变；新建别名时 Source: source；已存在时 if source != "" { existing.Source = source }
}

func (s *Store) AddAlias(aliasName, canonicalName, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upsertAliasWithSourceLocked(aliasName, canonicalName, 1, source)
	return s.saveLocked()
}

func (s *Store) HasNormalizedMember(norm string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if norm == "" {
		return false
	}
	for candidate := range s.nameCounter {
		if normalizeName(candidate) == norm {
			return true
		}
	}
	return false
}
```

- [ ] **Step 8: 在 `handleUpdate` 接回灌**

[handlers.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/handlers.go#L283-L301) 的 `handleUpdate`：

1. 在调用 `a.store.Update` **之前**读取 `old`，算出 `onlyNameChanged := nameChanged && !welfareChanged && !countChanged`。
2. `onlyNameChanged` 时取 `rawName`（来自 capture，同 Task 2 的读取），在 **Update 之前**（此时花名册仍是改动前状态）判定：`apply := shouldAutoReflow(rawName, strings.TrimSpace(req.Name), a.store.HasNormalizedMember)`。
3. 调用 `a.store.Update(...)`。
4. `apply` 为真时：`a.store.AddAlias(rawName, strings.TrimSpace(req.Name), "manual_correction")`，并 `AddUILog("自动回灌别名：%q → %q（来源 manual_correction）", rawName, strings.TrimSpace(req.Name))`；否则不学。
5. 写 `name` 修正行时用 `AutoApplied: apply`。

- [ ] **Step 9: 运行确认通过**

Run: `go test ./internal/webapp/ -run 'TestShouldAutoReflow|TestHandleUpdateAutoReflow' -v`
Expected: PASS

- [ ] **Step 10: 提交**

```bash
git add internal/webapp/reflow.go internal/webapp/reflow_test.go internal/model/model.go internal/webapp/store.go internal/webapp/handlers.go
git commit -m "feat(flywheel): conservative auto-reflow of name-only corrections"
```

---

### Task 4: "本批已核对" → 真值 CSV + 裁剪图 + manifest

**Files:**
- Modify: `internal/webapp/truth.go`（manifest 读写、`writeTruthCSV`、`truthCSVName`）
- Create: `internal/webapp/verify.go`
- Create: `internal/webapp/verify_test.go`
- Modify: `internal/webapp/store.go`（`RecordsByBatchID`）
- Modify: `internal/webapp/server.go`（路由）
- Modify: `internal/webapp/static/index.html`（按钮 + 事件）

**Interfaces:**
- Consumes: `captureAssetPath`（Task 1）、`truthRow`/`writeTruthCSV`。
- Produces:
  - `type truthManifestEntry struct { Name string \`json:"name"\`; Image string \`json:"image,omitempty"\`; BatchID string \`json:"batch_id"\`; Source string \`json:"source"\` }`
  - `type truthManifest struct { Entries []truthManifestEntry \`json:"entries"\` }`
  - `func truthDir(root string) string` → `<root>/tests/ocr_truth`
  - `func loadManifest(truthDir string) (truthManifest, bool, error)`（第二返回值=文件是否存在）
  - `func saveManifest(truthDir string, m truthManifest) error`
  - `func writeTruthCSV(path string, rows []truthRow) error`（写头 `name,count`）
  - `func truthCSVName(batchID string, verifiedCountSameDay int) string`
  - `func verifiedFilePath(dataPath string) string` → `<dataDir>/batch_verified.json`
  - `func loadVerifiedBatches(dataPath string) ([]string, error)`
  - `func markBatchVerified(dataPath, batchID string) error`（幂等去重）
  - `func (s *Store) RecordsByBatchID(batchID string) []Record`
  - `func (a *App) handleVerifyBatch(c *gin.Context)`

- [ ] **Step 1: 写失败测试 —— 真值 CSV 命名**

在 `internal/webapp/verify_test.go`：

```go
func TestTruthCSVName(t *testing.T) {
	if got := truthCSVName("202611011", 1); got != "20261101.csv" {
		t.Fatalf("single batch got %q", got)
	}
	if got := truthCSVName("202611011", 2); got != "truth_202611011.csv" {
		t.Fatalf("multi batch got %q", got)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestTruthCSVName -v`
Expected: FAIL —— `truthCSVName` 未定义。

- [ ] **Step 3: 实现 truth.go 的新增部分**

`truthCSVName`：`day := batchID[:8]`（长度 <9 时直接用 batchID）；`verifiedCountSameDay <= 1` → `day + ".csv"`，否则 `"truth_" + batchID + ".csv"`。

`writeTruthCSV`：用 `encoding/csv` 写头 `name,count`，逐行 `row.Name`、`row.Count`（`MkdirAll(filepath.Dir(path))`）。

`loadManifest` / `saveManifest`：`<truthDir>/manifest.json`，`json.Unmarshal`/`MarshalIndent`。

- [ ] **Step 4: 写失败测试 —— verify handler 产出真值/资产/manifest**

在 `internal/webapp/verify_test.go`：

```go
func TestHandleVerifyBatchWritesTruth(t *testing.T) {
	a, r := newTestApp(t)
	root := t.TempDir()
	a.dataPath = filepath.Join(root, "data", "records.json")
	if err := os.MkdirAll(filepath.Dir(a.dataPath), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _ = a.store.AddWithBatch("202611011", "张三", "33", "s.png")
	_, _ = a.store.AddWithBatch("202611011", "李四", "22", "s.png")
	// 预先放好 capture 阶段的裁剪图
	if err := os.MkdirAll(filepath.Dir(captureAssetPath(a.dataPath, "202611011")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(captureAssetPath(a.dataPath, "202611011"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"batch_id": "202611011"})
	req := httptest.NewRequest(http.MethodPost, "/api/records/verify-batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}

	csvPath := filepath.Join(truthDir(root), "20261101.csv")
	rows, err := loadTruthCSV(csvPath)
	if err != nil {
		t.Fatalf("truth csv: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("truth rows=%d, want 2", len(rows))
	}
	// 真值列必须是 welfare 值（Record.OCRText），不是 Record.Count
	for _, row := range rows {
		if row.Count != "33" && row.Count != "22" {
			t.Fatalf("truth count=%q looks like a batch ordinal, not welfare", row.Count)
		}
	}
	if _, err := os.Stat(filepath.Join(truthDir(root), "assets", "202611011.png")); err != nil {
		t.Fatalf("truth asset missing: %v", err)
	}
	m, ok, err := loadManifest(truthDir(root))
	if err != nil || !ok || len(m.Entries) != 1 || m.Entries[0].BatchID != "202611011" {
		t.Fatalf("manifest=%+v ok=%v err=%v", m, ok, err)
	}
	verified, _ := loadVerifiedBatches(a.dataPath)
	if len(verified) != 1 || verified[0] != "202611011" {
		t.Fatalf("verified=%v", verified)
	}
}
```

- [ ] **Step 5: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestHandleVerifyBatchWritesTruth -v`
Expected: FAIL —— 路由/handler 不存在。

- [ ] **Step 6: 实现 verify.go + 路由 + `RecordsByBatchID`**

`handleVerifyBatch(c)`：
1. 解析 `{batch_id}`；空 → 400。
2. `recs := a.store.RecordsByBatchID(batchID)`；空 → 400 "该批次无记录"。
3. `verified, _ := loadVerifiedBatches(a.dataPath)`；`markBatchVerified`（幂等）。
4. 计算同日已核对数量：`day := batchID[:8]`；统计 `verified` 中前缀等于 `day` 的个数（含本次）。`name := truthCSVName(batchID, countSameDay)`。
5. `root := filepath.Dir(filepath.Dir(a.dataPath))`；`td := truthDir(root)`。
6. 真值行：`[]truthRow{{Name: rec.Name, Count: rec.OCRText}}`（**welfare**）；`writeTruthCSV(filepath.Join(td, name+".csv"), rows)`。
7. 若 `captureAssetPath(a.dataPath, batchID)` 存在：拷贝到 `filepath.Join(td, "assets", batchID+".png")`（`MkdirAll` + `io.Copy`/`os.WriteFile`）。
8. 读 `manifest`（缺则空），upsert 条目 `{Name: strings.TrimSuffix(name, ".csv"), Image: assetRel, BatchID: batchID, Source: "verified"}`（无资产则 `Image` 留空），`saveManifest` 写回。
9. `AddUILog` + `ok(c, gin.H{"batch": batchID, "rows": len(recs), "truth_csv": name})`。

[server.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/server.go#L136) 的 `mountAPI` 加：`api.POST("/records/verify-batch", a.handleVerifyBatch)`。

`conflict` 提示：`markBatchVerified` 若 batchID 已存在则不重复追加。

- [ ] **Step 7: 写失败测试 —— 一天两批次不互相覆盖**

在 `internal/webapp/verify_test.go`：

```go
func TestVerifyTwoBatchesSameDayKeepsBoth(t *testing.T) {
	a, r := newTestApp(t)
	root := t.TempDir()
	a.dataPath = filepath.Join(root, "data", "records.json")
	_ = os.MkdirAll(filepath.Dir(a.dataPath), 0o755)
	_, _ = a.store.AddWithBatch("202611011", "张三", "33", "s.png")
	_, _ = a.store.AddWithBatch("202611012", "李四", "22", "s.png")

	for _, batch := range []string{"202611011", "202611012"} {
		body, _ := json.Marshal(map[string]string{"batch_id": batch})
		req := httptest.NewRequest(http.MethodPost, "/api/records/verify-batch", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("verify %s status=%d", batch, w.Code)
		}
	}
	entries, _ := os.ReadDir(truthDir(root))
	csvCount := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".csv") {
			csvCount++
		}
	}
	if csvCount != 2 {
		t.Fatalf("csv files=%d, want 2", csvCount)
	}
}
```

- [ ] **Step 8: 运行确认通过**

Run: `go test ./internal/webapp/ -run 'TestTruthCSVName|TestHandleVerifyBatchWritesTruth|TestVerifyTwoBatchesSameDayKeepsBoth' -v`
Expected: PASS

- [ ] **Step 9: 前端按钮**

[index.html](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/static/index.html#L407) 在 `btnClearBatch` 前加：

```html
<button id="btnVerifyBatch" class="btn btn-secondary">标记已核对</button>
```

在 `clearBatch` 附近加 `verifyBatch()`：

```javascript
async function verifyBatch() {
  const sel = document.getElementById('batchCountSelect');
  const batchId = sel.value;
  if (!batchId) { setStatus('请先选择要核对的批次', 'error'); return; }
  const json = await apiJSON('/api/records/verify-batch', {
    method: 'POST',
    body: JSON.stringify({ batch_id: batchId })
  });
  if (json.code !== 0) { setStatus(json.msg, 'error'); return; }
  setStatus(`已核对批次 ${formatBatchID(batchId)}，产出真值 ${json.data.truth_csv}`);
}
```

并在事件绑定处（[index.html:1140](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/static/index.html#L1140) 附近）加 `document.getElementById('btnVerifyBatch').onclick = verifyBatch;`。

- [ ] **Step 10: 提交**

```bash
git add internal/webapp/truth.go internal/webapp/verify.go internal/webapp/verify_test.go internal/webapp/store.go internal/webapp/server.go internal/webapp/static/index.html
git commit -m "feat(flywheel): verify-batch action produces truth csv, asset, manifest"
```

---

### Task 5: TestOCRAccuracy 支持 manifest 定位真值与图像

**Files:**
- Modify: `internal/webapp/truth.go`（`loadFixtures`）
- Modify: `internal/webapp/ocr_accuracy_test.go`
- Create/Modify: `internal/webapp/truth_test.go`（`TestLoadFixturesManifest`）

**Interfaces:**
- Consumes: `loadManifest`（Task 4）。
- Produces:
  - `type ocrFixture struct { Base, CSV, Image string }`
  - `func loadFixtures(truthDir, repoRoot string) []ocrFixture`

- [ ] **Step 1: 写失败测试 —— manifest 优先、回退旧布局**

在 `internal/webapp/truth_test.go`：

```go
func TestLoadFixturesManifest(t *testing.T) {
	truthDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(truthDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(truthDir, "20261101.csv"), []byte("name,count\n张三,33\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(truthDir, "assets", "202611011.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveManifest(truthDir, truthManifest{Entries: []truthManifestEntry{
		{Name: "20261101", Image: "assets/202611011.png", BatchID: "202611011", Source: "verified"},
	}}); err != nil {
		t.Fatal(err)
	}

	fx := loadFixtures(truthDir, t.TempDir())
	if len(fx) != 1 {
		t.Fatalf("fixtures=%d, want 1", len(fx))
	}
	if !strings.HasSuffix(fx[0].CSV, "20261101.csv") || !strings.HasSuffix(fx[0].Image, "202611011.png") {
		t.Fatalf("fixture paths wrong: %+v", fx[0])
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestLoadFixturesManifest -v`
Expected: FAIL —— `loadFixtures` 未定义。

- [ ] **Step 3: 实现 `loadFixtures`**

有 `manifest.json` 时：对每条 entry 产出 `{Base: entry.Name, CSV: <truthDir>/<entry.Name>.csv, Image: <truthDir>/<entry.Image>}`（`entry.Image` 为空则 `Image` 留空，供在线测试跳过）。无 manifest 时退回旧布局：扫描 `truthDir/*.csv`，`Base` = 去后缀名，`Image` = `<repoRoot>/<base>.png`。

- [ ] **Step 4: 改写 `TestOCRAccuracy` 用 `loadFixtures`**

[ocr_accuracy_test.go](file:///c:/Users/DesolateYH/GolandProjects/qqsg-jt-check/internal/webapp/ocr_accuracy_test.go#L30-L94) 的循环改为遍历 `loadFixtures(truthDir, repoRoot)`：`Image == ""` 或文件不存在 → `t.Logf` 跳过该 fixture；其余逻辑不变（`loadTruthCSV`、`ParseOCRRecordsWithBoxes`、`scoreAgainstTruth`）。

- [ ] **Step 5: 运行确认通过**

Run: `go test ./internal/webapp/ -run 'TestLoadFixturesManifest|TestOCRAccuracy' -v`
Expected: PASS（`TestOCRAccuracy` 在无 Python 服务时 skip）。

- [ ] **Step 6: 提交**

```bash
git add internal/webapp/truth.go internal/webapp/truth_test.go internal/webapp/ocr_accuracy_test.go
git commit -m "test(flywheel): locate accuracy fixtures via truth manifest"
```

---

### Task 6: 离线重放打分器

**Files:**
- Modify: `internal/webapp/truth.go`（`accuracyCounts` + `scoreAgainstTruthCounts`，`scoreAgainstTruth` 改为其包装）
- Create: `internal/webapp/flywheel.go`
- Create: `internal/webapp/flywheel_test.go`

**Interfaces:**
- Consumes: `readCapture`、`rosterSnapshot`、`loadManifest`、`loadTruthCSV`、`ParseOCRRecordsWithBoxes`、`fillMissingCounts`、`ReconcileBatchNames`、`MatchKnownName`、`rosterMatchThreshold`。
- Produces:
  - `type accuracyCounts struct { NameExact, NameNorm, CountExact, Recalled, Total int }`
  - `func scoreAgainstTruthCounts(got []ParsedRecord, want []truthRow) accuracyCounts`
  - `func NewRosterStore(snap rosterSnapshot) *Store`（内存花名册，不落盘主文件）
  - `type BatchScore struct { BatchID string \`json:"batch_id"\`; Rows int \`json:"rows"\`; TruthRows int \`json:"truth_rows"\`; NameExactRate float64 \`json:"name_exact"\`; NameNormRate float64 \`json:"name_norm"\`; WelfareExactRate float64 \`json:"welfare_exact"\`; RowRecall float64 \`json:"row_recall"\` }`
  - `type ReplayReport struct { GeneratedAt time.Time \`json:"generated_at"\`; Batches []BatchScore \`json:"batches"\`; Aggregate BatchScore \`json:"aggregate"\` }`
  - `func ReplayBatches(root string) (ReplayReport, error)`
  - `func WriteReplayReport(root string, report ReplayReport) (string, error)` → `<root>/tests/ocr_reports/<YYYY-MM-DD>.json`（导出以便 `cmd/flywheel` 调用）

- [ ] **Step 1: 写失败测试 —— 重放一张与真值一致的 capture 得满分**

在 `internal/webapp/flywheel_test.go`：

```go
func TestReplayBatchesScoresCapture(t *testing.T) {
	root := t.TempDir()
	dataPath := filepath.Join(root, "data", "records.json")
	cf := captureFile{
		BatchID: "202611011", Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"张三", "李四"}, Aliases: map[string]NameAlias{}},
		RawItems: []OCRItem{
			{Text: "张三", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
			{Text: "李四", Confidence: 0.9, Box: mkRect(50, 100, 130, 120)},
			{Text: "22", Confidence: 0.9, Box: mkRect(400, 100, 450, 120)},
		},
	}
	if err := writeCapture(dataPath, cf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	td := truthDir(root)
	_ = os.MkdirAll(td, 0o755)
	if err := writeTruthCSV(filepath.Join(td, "20261101.csv"), []truthRow{{Name: "张三", Count: "33"}, {Name: "李四", Count: "22"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveManifest(td, truthManifest{Entries: []truthManifestEntry{{Name: "20261101", BatchID: "202611011", Source: "verified"}}}); err != nil {
		t.Fatal(err)
	}

	report, err := ReplayBatches(root)
	if err != nil {
		t.Fatalf("ReplayBatches: %v", err)
	}
	if len(report.Batches) != 1 {
		t.Fatalf("batches=%d", len(report.Batches))
	}
	b := report.Batches[0]
	if b.NameExactRate != 1 || b.WelfareExactRate != 1 || b.RowRecall != 1 {
		t.Fatalf("expected perfect score, got %+v", b)
	}
}
```

第二个测试（独立函数）：把某行 `RawItems` 的名字改成 `"张三X"`（不在花名册、与真值不等）→ 断言 `NameExactRate < 1` 且 `WelfareExactRate == 1`（数字仍对）。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestReplayBatchesScoresCapture -v`
Expected: FAIL —— `ReplayBatches` 未定义。

- [ ] **Step 3: 实现 counts 变体**

`scoreAgainstTruthCounts`：与 `scoreAgainstTruth` 同循环，但返回计数（`NameExact/NameNorm/CountExact/Recalled/Total`）。`scoreAgainstTruth` 改为调用它并除以 `Total`（`Total==0` 时返回零值 `accuracyMetrics`）。

- [ ] **Step 4: 实现 `flywheel.go` 的重放部分**

`NewRosterStore(snap)`：`NewStore(filepath.Join(os.TempDir(), "roster-replay.json"))`；`s.nameCounter[candidate]=1`（遍历 `snap.Names`）；`s.aliases = snp.Aliases`（nil → 空 map）；由 aliases 重建 `s.aliasToCanonical`。**不调用 `Load`/`saveLocked`**（重放期间 `ReconcileBatchNames` 可能触发的保存只写到临时文件，无副作用）。

`ReplayBatches(root)`：
1. `td := truthDir(root)`；`m, ok, _ := loadManifest(td)`；`!ok` → 返回错误 "no manifest"。
2. 遍历 `m.Entries`：`cap := readCapture(filepath.Join(captureDir(dataPath(root)), entry.BatchID+".jsonl"))`（`dataPath(root) = <root>/data/records.json`）；读不到则跳过。
3. `store := NewRosterStore(cap.RosterSnapshot)`。
4. `records := ParseOCRRecordsWithBoxes(cap.RawItems)`；`fillMissingCounts(records)`（就地改写 welfare）。
5. `names := ...`；`store.ReconcileBatchNames(names)`；再对每条 `rec` 取 `final := store.MatchKnownName(rec.Name, rosterMatchThreshold)`，组装 `[]ParsedRecord{{Name: final, Count: rec.Count}}`。
6. `truth := loadTruthCSV(filepath.Join(td, entry.Name+".csv"))`；`c := scoreAgainstTruthCounts(scored, truth)` → 填 `BatchScore`。
7. `Aggregate`：累加各批 counts 后统一算率；`BatchID: "AGGREGATE"`。
8. 返回 `ReplayReport{GeneratedAt: time.Now(), Batches: ..., Aggregate: ...}`。

`WriteReplayReport`：`MkdirAll(<root>/tests/ocr_reports)` → 写 `<YYYY-MM-DD>.json`（`MarshalIndent`）→ 返回绝对路径。

- [ ] **Step 5: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestReplayBatches -v`
Expected: PASS

- [ ] **Step 6: 提交**

```bash
git add internal/webapp/truth.go internal/webapp/flywheel.go internal/webapp/flywheel_test.go
git commit -m "feat(flywheel): offline replay scorer over captured raw items"
```

---

### Task 7: Flywheel CLI —— 错误词典、待确认清单、撤销回灌

**Files:**
- Modify: `internal/webapp/flywheel.go`
- Modify: `internal/webapp/store.go`（`DeleteAliasesBySource`）
- Modify: `internal/webapp/flywheel_test.go`
- Create: `cmd/flywheel/main.go`

**Interfaces:**
- Consumes: `correction`（Task 2）、`captureFile`（Task 1）、`ReplayBatches`/`writeReplayReport`（Task 6）。
- Produces:
  - `type NameError struct { RawName, Corrected, BatchID, RecordID string \`json:"..."\` }`
  - `type WelfareError struct { Before, After, RawName, RecordID string }`
  - `type ErrorsReport struct { GeneratedAt time.Time \`json:"generated_at"\`; NameErrors []NameError \`json:"name_errors"\`; WelfareErrors []WelfareError \`json:"welfare_errors"\`; DigitConfusions map[string]int \`json:"digit_confusions"\`; Pending []correction \`json:"pending"\` }`
  - `func GenerateErrorsReport(root string) (ErrorsReport, error)`
  - `func WriteErrorsReport(root string, rep ErrorsReport) (string, error)` → `<root>/data/ocr_errors.json`（导出以便 `cmd/flywheel` 调用）
  - `func digitConfusions(before, after string) map[string]int`（等长逐字符，产出 `"3→8"` 计数；不等长返回空）
  - `func (s *Store) DeleteAliasesBySource(source string) (int, error)`

- [ ] **Step 1: 写失败测试 —— 数字混淆与撤销**

在 `internal/webapp/flywheel_test.go`：

```go
func TestDigitConfusions(t *testing.T) {
	got := digitConfusions("33", "38")
	if got["3→8"] != 1 {
		t.Fatalf("got %v", got)
	}
	if len(digitConfusions("3", "38")) != 0 {
		t.Fatal("unequal length must yield no confusion")
	}
}

func TestDeleteAliasesBySource(t *testing.T) {
	s := newTestStore(t)
	if err := s.AddAlias("herox", "hero", "manual_correction"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAlias("mage", "mage", ""); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteAliasesBySource("manual_correction")
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if got := s.MatchKnownName("herox", rosterMatchThreshold); got == "hero" {
		t.Fatalf("alias should be gone, got %q", got)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run 'TestDigitConfusions|TestDeleteAliasesBySource' -v`
Expected: FAIL —— 未定义。

- [ ] **Step 3: 实现 `digitConfusions` 与 `DeleteAliasesBySource`**

`digitConfusions`：`[]rune` 等长才比较，`b != a` 时 `m[string(a)+"→"+string(b)]++`。

`DeleteAliasesBySource`：`Lock`；遍历 `s.aliases`，`a.Source == source` 时从 `s.aliases` 与 `s.aliasToCanonical` 删除并计数；`n == 0` 返回 `(0, nil)`，否则 `saveLocked` 后返回 `(n, err)`。

- [ ] **Step 4: 写失败测试 —— 报表聚合**

在 `internal/webapp/flywheel_test.go`：

```go
func TestGenerateErrorsReport(t *testing.T) {
	root := t.TempDir()
	dataPath := filepath.Join(root, "data", "records.json")
	_ = os.MkdirAll(filepath.Dir(dataPath), 0o755)
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r1", Field: "name", Before: "英雄叉", After: "英雄", Source: "edit", RawName: "英雄叉", AutoApplied: true})
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r2", Field: "ocr_text", Before: "33", After: "38", Source: "edit", RawName: "某甲"})
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r3", Field: "name", Before: "某乙x", After: "某乙", Source: "edit", RawName: "某乙x", AutoApplied: false})

	rep, err := GenerateErrorsReport(root)
	if err != nil {
		t.Fatalf("GenerateErrorsReport: %v", err)
	}
	if len(rep.NameErrors) != 2 || len(rep.WelfareErrors) != 1 {
		t.Fatalf("name=%d welfare=%d", len(rep.NameErrors), len(rep.WelfareErrors))
	}
	if rep.DigitConfusions["3→8"] != 1 {
		t.Fatalf("digit confusions=%v", rep.DigitConfusions)
	}
	if len(rep.Pending) != 1 || rep.Pending[0].AutoApplied {
		t.Fatalf("pending=%v", rep.Pending)
	}
	path, err := writeErrorsReport(root, rep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("report not written: %v", err)
	}
}
```

- [ ] **Step 5: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestGenerateErrorsReport -v`
Expected: FAIL —— 未定义。

- [ ] **Step 6: 实现 `GenerateErrorsReport` / `writeErrorsReport`**

`dataPath(root) = <root>/data/records.json`；读 `correctionsFilePath`（不存在 → 空报表）。
- `field=="name"` → `NameError{RawName, Corrected: After, BatchID, RecordID}`。
- `field=="ocr_text"` → `WelfareError` + 累加 `digitConfusions(Before, After)`。
- `Source=="edit" && Field=="name" && !AutoApplied` → `Pending`。
- `writeErrorsReport`：`MkdirAll(<root>/data)` → 写 `<root>/data/ocr_errors.json`（`MarshalIndent`）。导出为 `WriteErrorsReport` 供 CLI 调用。
- 说明注释：`ocr_errors.json` **仅供人工查看**，不是识别输入（单一别名通道）。

- [ ] **Step 7: 写 CLI**

新建 `cmd/flywheel/main.go`：

```
用法：
  flywheel report [--root DIR]     # 生成 data/ocr_errors.json + 打印摘要
  flywheel replay [--root DIR]     # 离线重放打分，写 tests/ocr_reports/<date>.json
  flywheel undo   [--root DIR] [--source manual_correction] [--dry-run]
```

- `--root` 默认当前工作目录。
- `report`：`webapp.GenerateErrorsReport(root)` → `webapp.WriteErrorsReport(root, rep)` → `fmt.Printf` 计数摘要。
- `replay`：`webapp.ReplayBatches(root)` → `webapp.WriteReplayReport(root, rep)` → 打印各批与聚合四项分数。
- `undo`：`s := webapp.NewStore(filepath.Join(root,"data","records.json"))`，`s.Load()`；`--dry-run` 时先 `s.ListAliases("", false, 0)` 统计 `Source==source` 的数量；否则 `n, err := s.DeleteAliasesBySource(source)`，打印 `n`。
- 未知子命令 → 打印用法、`os.Exit(2)`。

（`WriteReplayReport`/`WriteErrorsReport`/`ReplayBatches`/`GenerateErrorsReport` 均为导出名，供 `cmd/flywheel` 调用。）

- [ ] **Step 8: 运行确认通过 + 编译 CLI**

Run: `go test ./internal/webapp/ -run 'TestGenerateErrorsReport|TestDigitConfusions|TestDeleteAliasesBySource' -v`
Expected: PASS

Run: `go build ./cmd/flywheel`
Expected: 无输出（成功）。

- [ ] **Step 9: 提交**

```bash
git add internal/webapp/flywheel.go internal/webapp/store.go internal/webapp/flywheel_test.go cmd/flywheel/main.go
git commit -m "feat(flywheel): CLI for error dictionary, pending review, and alias undo"
```

---

## 全量验收

- [ ] `go test ./...` 全绿。
- [ ] `go build ./...` 成功（含 `cmd/flywheel`）。
- [ ] 手动走查：跑一次识别 → 改一个名字 → 点"标记已核对" → `go run ./cmd/flywheel report` 看到错误词典与待确认；`go run ./cmd/flywheel replay` 看到四项分数。
- [ ] 把 `data/` 整个删掉后，主流程（识别/入库/推送/列表）照常。
