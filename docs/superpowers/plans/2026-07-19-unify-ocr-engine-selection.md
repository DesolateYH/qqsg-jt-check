# 统一 OCR 引擎选择 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让"截图识别"和"上传图片"都走下拉框选中的同一个 OCR 引擎，消除截图路径写死本地 OCR 的问题。

**Architecture:** 三层解耦——采集层（上传 / 滚动截图）各自产出一张待识别图；识别层统一 `a.ocr.Recognize()`（跟随引擎）；解析入库层统一新的 `recognizeAndStore` helper（内部用 `ParseOCRRecordsWithBoxes`）。截图路径退休 `performOCR`/splitX/`ocr_result.csv`。

**Tech Stack:** Go；gin；`image` 标准库；robotgo（仅 `main.go`，WSL 不编译，见下）。

---

## 构建环境约束（务必先读）

- `internal/...` 包在 WSL 可编译、可跑测试：`go test ./internal/webapp/...`。
- `main.go`（package main）依赖 robotgo，**WSL 不可编译**，需在 Windows 侧构建验证（参考项目既有 `robotgo 排除 ./...` 约定）。
- 因此顺序：**先做 Task 1–4（全在 `internal/webapp`，WSL 用 TDD 验证并逐个提交）**；**再做 Task 5（`main.go`，Windows 编译验证）**；最后 Task 6 端到端。
- Task 3 改了 `LegacyCaptureResult` 结构后，`main.go` 会短暂编译不过，直到 Task 5 修好——这是接口切换的必经中间态，WSL 本来也不编译 `main.go`，可接受。

## 文件结构

- Create: `internal/webapp/recognize.go` —— 共用的"识别→解析→入库" helper `recognizeAndStore`。
- Create: `internal/webapp/recognize_test.go` —— 上面 helper 的单元测试。
- Modify: `internal/webapp/handlers.go` —— `handleUploadOCR`、`handleOCR`（含 legacy 分支）改为调用 helper。
- Modify: `internal/webapp/legacy.go` —— `LegacyCaptureResult` 改为携带 `Image`，删除 `LegacyRow`。
- Modify: `main.go` —— `runAutomation` 只产图并返回；新增 `cropLeftColumn`；删除 `performOCR`/`processLine`/`TextBlock`/`readLegacyOCRRows`；改 `captureLegacyForWeb`。

---

### Task 1: 新增共用 helper `recognizeAndStore`（webapp）

**Files:**
- Create: `internal/webapp/recognize.go`
- Test: `internal/webapp/recognize_test.go`

- [ ] **Step 1: 写失败测试**

Create `internal/webapp/recognize_test.go`:

```go
package webapp

import (
	"errors"
	"image"
	"testing"
	"time"
)

func TestRecognizeAndStore_BoxItems(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{result: OCRResult{
		Items: []OCRItem{
			{Text: "李四", Confidence: 0.88, Box: mkRect(50, 40, 130, 60)},
			{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
			{Text: "张三", Confidence: 0.95, Box: mkRect(50, 100, 130, 120)},
			{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
		},
	}}
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))

	added, last, err := a.recognizeAndStore(img, "shot.png", time.Time{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	if last.Name == "" {
		t.Fatalf("last record has empty name")
	}
}

func TestRecognizeAndStore_RecognizeError(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{err: errors.New("boom")}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))

	added, _, err := a.recognizeAndStore(img, "x.png", time.Time{})
	if err == nil {
		t.Fatalf("expected error from Recognize, got nil")
	}
	if added != 0 {
		t.Fatalf("added=%d, want 0 on error", added)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestRecognizeAndStore -v`
Expected: FAIL（编译错误：`a.recognizeAndStore` undefined）

- [ ] **Step 3: 实现 helper**

Create `internal/webapp/recognize.go`:

```go
package webapp

import (
	"image"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)

// recognizeAndStore is the shared second+third layer for every capture path
// (upload, scroll-capture screenshot, single-shot screenshot): it runs the
// selected engine via a.ocr.Recognize, parses items into records with the
// box-based parser, and writes them under one batch. batchTime defaults to
// now when customTime is zero; customTime is passed through to the record.
func (a *App) recognizeAndStore(img image.Image, screenshotPath string, customTime time.Time) (int, Record, error) {
	ocrResult, err := a.ocr.Recognize(img)
	if err != nil {
		return 0, Record{}, err
	}

	var records []ParsedRecord
	if len(ocrResult.Items) > 0 {
		records = ParseOCRRecordsWithBoxes(ocrResult.Items)
		records = rescoreDigitsForResult(a.ocr, img, ocrResult, records)
	}
	if len(records) == 0 {
		records = ParseOCRRecords(ocrResult.OCRText)
	}
	if len(records) == 0 {
		name := strings.TrimSpace(ocrResult.Name)
		count := strings.TrimSpace(ocrResult.OCRText)
		isNoise := false
		if name == "" {
			name = "unknown"
		} else if digitOnlyRe.MatchString(name) {
			isNoise = true
		} else if utf8.RuneCountInString(name) <= 1 {
			isNoise = true
		} else if punctNameRe.MatchString(name) {
			isNoise = true
		}
		if !isNoise {
			records = append(records, ParsedRecord{Name: model.CleanName(name), Count: count})
		}
	}

	batchTime := customTime
	if batchTime.IsZero() {
		batchTime = time.Now()
	}
	batchID := a.store.NewBatchID(batchTime)
	AddUILog("本次统计批次：%s", batchID)

	var last Record
	var added int
	for _, rec := range records {
		name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
		r, err := a.store.AddWithBatch(batchID, name, rec.Count, screenshotPath, customTime)
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		added++
	}
	return added, last, nil
}
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestRecognizeAndStore -v`
Expected: PASS（两个用例均通过）

- [ ] **Step 5: 提交**

```bash
git add internal/webapp/recognize.go internal/webapp/recognize_test.go
git commit -m "feat(webapp): 抽出共用 recognizeAndStore（识别+解析+入库）"
```

---

### Task 2: `handleUploadOCR` 与 `handleOCR`(非 legacy 分支) 改用 helper（webapp）

**Files:**
- Modify: `internal/webapp/handlers.go`

- [ ] **Step 1: 先跑现有 handler 测试建立基线**

Run: `go test ./internal/webapp/ -run 'TestListUpdateTimelineAndBatch|Upload|OCR' -v`
Expected: PASS（记录当前绿）

- [ ] **Step 2: 替换 `handleUploadOCR` 的解析入库块**

在 `internal/webapp/handlers.go` 中，将 `handleUploadOCR` 里从 `ocrResult, err := a.ocr.Recognize(img)`（约 132 行）到 `a.triggerPush()`（约 202 行）整段替换为：

```go
	added, last, err := a.recognizeAndStore(img, savePath, customTime)
	if err != nil {
		AddUILog("OCR识别失败：%v", err)
		fail(c, http.StatusBadGateway, 5007, "OCR识别失败")
		return
	}
	if added == 0 {
		fail(c, http.StatusInternalServerError, 5008, "保存记录失败")
		return
	}

	AddUILog("上传识别完成：新增 %d 条记录", added)
	ok(c, gin.H{
		"name":     last.Name,
		"count":    last.Count,
		"added":    added,
		"path":     savePath,
		"ocr_text": last.OCRText,
	})
	a.triggerPush()
```

- [ ] **Step 3: 替换 `handleOCR` 非 legacy 分支的解析入库块**

在 `handleOCR` 中，从 `img, path, _, err := a.screenshot.Capture()`（约 260 行）之后，将 `ocrResult, err := a.ocr.Recognize(img)` 到函数结尾的 `a.triggerPush()`（约 267–329 行）整段替换为：

```go
	added, last, err := a.recognizeAndStore(img, path, time.Time{})
	if err != nil {
		log.Printf("ocr failed: %v", err)
		AddUILog("OCR失败：%v", err)
		fail(c, http.StatusBadGateway, 5002, "OCR识别失败，请确认已安装Tesseract和语言包")
		return
	}
	if added == 0 {
		fail(c, http.StatusInternalServerError, 5003, "保存记录失败")
		return
	}

	AddUILog("识别完成：新增 %d 条记录", added)
	ok(c, last)
	a.triggerPush()
}
```

注意：保留 `img, path, _, err := a.screenshot.Capture()` 及其错误处理不动；上面替换的是它之后的部分，直到 `handleOCR` 结束的 `}`。

- [ ] **Step 4: 清理不再使用的 import（若有）**

Run: `go build ./internal/webapp/`
若报 `imported and not used`（如 `model`、`utf8`、`strings` 在 handlers.go 里因删除而不再用），删掉对应 import 行后再 build。
Expected: 最终 build 通过。

- [ ] **Step 5: 跑测试确认无回归**

Run: `go test ./internal/webapp/ -v`
Expected: PASS（含 Task 1 与现有 handler 测试）

- [ ] **Step 6: 提交**

```bash
git add internal/webapp/handlers.go
git commit -m "refactor(webapp): 上传与截图非legacy分支收敛到 recognizeAndStore"
```

---

### Task 3: `LegacyCaptureResult` 改为携带待识别图（webapp）

**Files:**
- Modify: `internal/webapp/legacy.go`

- [ ] **Step 1: 定位所有引用**

Run: `grep -rn "LegacyCaptureResult\|LegacyRow\|\.Rows" internal/ main.go`
Expected: 引用集中在 `legacy.go`、`handlers.go`(legacy 分支)、`main.go`(captureLegacyForWeb / readLegacyOCRRows)。记录下来，后续任务逐个处理。

- [ ] **Step 2: 修改结构定义**

在 `internal/webapp/legacy.go` 中：

将
```go
type LegacyRow struct {
	Name   string
	Number string
}

type LegacyCaptureResult struct {
	ScreenshotPath string
	Rows           []LegacyRow
}
```
替换为
```go
type LegacyCaptureResult struct {
	// ScreenshotPath 是保存到磁盘的整张长图，作为记录关联的截图路径。
	ScreenshotPath string
	// Image 是采集层已预处理好（滚动拼接 + 裁到第一列）、交给
	// recognizeAndStore 识别的图；引擎由下拉框决定，与采集方式无关。
	Image image.Image
}
```

并在文件顶部 import 中加入 `"image"`：
```go
import (
	"image"
	"sync"
)
```

- [ ] **Step 3: 确认 webapp 仍编译（handlers legacy 分支尚未改，此步可能因 `.Rows` 报错）**

Run: `go build ./internal/webapp/`
Expected: 若 `handlers.go` 的 legacy 分支还在用 `result.Rows`，会报错——这是预期的，下一 Task 修复。若想保持每步可编译，可与 Task 4 合并为一次提交；否则先记录该编译错误，直接进入 Task 4。

> 说明：Task 3 与 Task 4 紧邻，建议连续完成、在 Task 4 末尾统一提交，避免留下编译不过的中间提交。

---

### Task 4: `handleOCR` legacy 分支改用 `Image` + helper（webapp）

**Files:**
- Modify: `internal/webapp/handlers.go`
- Test: `internal/webapp/handlers_test.go`（或 `recognize_test.go` 追加）

- [ ] **Step 1: 写失败测试（legacy 分支走 helper）**

在 `internal/webapp/recognize_test.go` 追加：

```go
func TestHandleOCR_LegacyBranchUsesEngine(t *testing.T) {
	a, r := newTestApp(t)
	a.ocr = fakeOCR{result: OCRResult{
		Items: []OCRItem{
			{Text: "王五", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "42", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
		},
	}}
	// 注册一个假的采集回调：只产图，不做 OCR。
	SetLegacyCaptureFunc(func() (LegacyCaptureResult, error) {
		return LegacyCaptureResult{
			ScreenshotPath: "legacy.png",
			Image:          image.NewRGBA(image.Rect(0, 0, 10, 10)),
		}, nil
	})
	defer SetLegacyCaptureFunc(nil)

	req := httptest.NewRequest(http.MethodPost, "/api/ocr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
```

在该测试文件 import 中补 `"net/http"` 与 `"net/http/httptest"`（若尚未引入）。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestHandleOCR_LegacyBranchUsesEngine -v`
Expected: FAIL（当前 legacy 分支用 `result.Rows`，编译不过或行为不符）

- [ ] **Step 3: 改 legacy 分支**

在 `internal/webapp/handlers.go` 的 `handleOCR` 中，将 legacy 分支整段（从 `if legacyFn := getLegacyCaptureFunc(); legacyFn != nil {` 到该分支闭合的 `}` 之间、原先遍历 `result.Rows` 的实现）替换为：

```go
	if legacyFn := getLegacyCaptureFunc(); legacyFn != nil {
		AddUILog("使用滚动截图采集")
		result, err := legacyFn()
		if err != nil {
			log.Printf("legacy capture failed: %v", err)
			AddUILog("截图采集失败：%v", err)
			fail(c, http.StatusBadGateway, 5002, "截图采集失败，请确认模板界面状态")
			return
		}
		if result.Image == nil {
			AddUILog("截图采集未返回图像")
			fail(c, http.StatusBadGateway, 5002, "截图采集未返回图像")
			return
		}
		added, last, err := a.recognizeAndStore(result.Image, result.ScreenshotPath, time.Time{})
		if err != nil {
			log.Printf("legacy ocr failed: %v", err)
			AddUILog("OCR失败：%v", err)
			fail(c, http.StatusBadGateway, 5002, "OCR识别失败")
			return
		}
		if added == 0 {
			AddUILog("识别未产出有效记录")
			fail(c, http.StatusBadGateway, 5002, "OCR识别未返回有效数据")
			return
		}
		AddUILog("识别完成：新增 %d 条记录", added)
		ok(c, last)
		a.triggerPush()
		return
	}
```

- [ ] **Step 4: 清理 import 并编译**

Run: `go build ./internal/webapp/`
若报 `model`/`strings`/`utf8` 等 import 未使用（因 legacy 分支不再用它们），删除对应 import。
Expected: build 通过。

- [ ] **Step 5: 跑全部 webapp 测试**

Run: `go test ./internal/webapp/ -v`
Expected: PASS（含新加的 legacy 分支测试）

- [ ] **Step 6: 提交（含 Task 3 的结构改动）**

```bash
git add internal/webapp/legacy.go internal/webapp/handlers.go internal/webapp/recognize_test.go
git commit -m "feat(webapp): 截图legacy分支改为只采集图并走选中引擎"
```

---

### Task 5: `main.go` —— `runAutomation` 只产图 + 删除旧 OCR/解析（Windows 构建）

**Files:**
- Modify: `main.go`

> 本任务在 **Windows** 侧编译验证（robotgo）。WSL 无法 `go build .`。

- [ ] **Step 1: 新增 `cropLeftColumn` helper**

在 `main.go` 内（如放在 `runAutomation` 附近）新增，逻辑照搬原 `performOCR` 的裁列部分：

```go
// cropLeftColumn 返回长图左侧第一列区域（含 150px 右侧余量以覆盖数字列），
// 供 recognizeAndStore 识别。等价于旧 performOCR 送给 OCR 的 leftImg。
func cropLeftColumn(img image.Image, col1Width int) image.Image {
	b := img.Bounds()
	cropWidth := col1Width + 150
	if cropWidth > b.Dx() {
		cropWidth = b.Dx()
	}
	leftImg := image.NewRGBA(image.Rect(0, 0, cropWidth, b.Dy()))
	draw.Draw(leftImg, leftImg.Bounds(), img, b.Min, draw.Src)
	return leftImg
}
```

- [ ] **Step 2: 改 `runAutomation` 签名与结尾**

将 `func runAutomation() {` 改为 `func runAutomation() (string, image.Image, error) {`。

把函数体内所有裸 `return`（capture 失败 break 之后的 `if len(imagesList) == 0` 分支、创建/编码文件失败分支）改为返回三元组：

- `if len(imagesList) == 0 { ... return "", nil, fmt.Errorf("未捕获到任何截图") }`
- 创建文件失败：`return "", nil, fmt.Errorf("创建长图文件失败: %w", err)`
- 编码失败：`return "", nil, fmt.Errorf("写入长图失败: %w", err)`

将结尾这三行
```go
	// Perform OCR on the left part of the stitched image
	webapp.AddUILog("开始执行旧版OCR识别")
	performOCR(longImg, col1Width)
}
```
替换为
```go
	recogImg := cropLeftColumn(longImg, col1Width)
	return outputFileName, recogImg, nil
}
```

- [ ] **Step 3: 改 `captureLegacyForWeb`**

将整个 `captureLegacyForWeb` 替换为：

```go
func captureLegacyForWeb() (webapp.LegacyCaptureResult, error) {
	webapp.AddUILog("滚动截图采集开始")
	webapp.AddUILog("开始模板识别")
	if err := calibrate(); err != nil {
		return webapp.LegacyCaptureResult{}, err
	}
	webapp.AddUILog("模板识别完成，开始滚动截图")
	path, recogImg, err := runAutomation()
	if err != nil {
		return webapp.LegacyCaptureResult{}, err
	}
	absPath := path
	if wd, werr := os.Getwd(); werr == nil {
		absPath = filepath.Join(wd, path)
	}
	webapp.AddUILog("截图流程完成，图片路径：%s", absPath)
	return webapp.LegacyCaptureResult{
		ScreenshotPath: absPath,
		Image:          recogImg,
	}, nil
}
```

- [ ] **Step 4: 删除退休代码**

删除以下已无引用的函数/类型：
- `func performOCR(...)`（原 983 行起整段）
- `func processLine(...)`（原 1262 行起整段）
- `type TextBlock struct{...}`（原 1255 行）
- `func readLegacyOCRRows(...)`（原 231 行起整段）

- [ ] **Step 5: 清理 import 并在 Windows 编译**

删除因上述删除而不再使用的 import（可能有 `encoding/csv`、`sort`、`bufio` 等——以编译器报错为准）。

Run（Windows）：`go build .`
Expected: 编译通过。若报某 import 未使用，删除后重试。

- [ ] **Step 6: `go vet` 兜底**

Run（Windows）：`go vet .`
Expected: 无新增告警。

- [ ] **Step 7: 提交**

```bash
git add main.go
git commit -m "refactor: runAutomation 只产图，删除旧版OCR/splitX/CSV"
```

---

### Task 6: 端到端验证与本地截图回归（Windows 运行）

**Files:** 无（验证任务）

- [ ] **Step 1: 启动服务并确认引擎显示**

在 Windows 运行程序，打开页面，确认"识别引擎"下拉与设置一致。

- [ ] **Step 2: 腾讯云引擎——两条路径一致**

下拉选"腾讯云 OCR"。分别执行：
- 上传一张真实长图 → 记录正确入库；
- 点击"截图识别" → 记录正确入库。
观察 UILog / 结果，确认两者都走腾讯云（无"回退本地"日志）。

- [ ] **Step 3: 本地引擎——两条路径一致 + 回归对比**

下拉选"本地 Paddle"。分别执行上传与截图识别。
**回归重点**：对同一批真实长图，对比"截图识别"新结果（box 解析器）与改动前 `ocr_result.csv`（splitX 解析器）的名字+次数配对，确认没有明显退化。若发现退化，记录样例，回到 systematic-debugging 排查 `cropLeftColumn` 裁剪宽度或 box 解析器阈值。

- [ ] **Step 4: 确认不再生成 `ocr_result.csv`**

截图识别后，确认工作目录不再新增/更新 `ocr_result.csv`（旧解析器已退休）。

- [ ] **Step 5: 收尾提交（如验证中有小修）**

```bash
git add -A
git commit -m "test: 统一引擎端到端验证与本地截图回归"
```

---

## Self-Review

- **Spec coverage：**
  - 三层架构 → Task 1（识别+解析层 helper）、Task 5（采集层只产图）✅
  - 引擎跟随下拉框 → Task 2/4（三入口收敛到 `a.ocr.Recognize`）✅
  - 退休 splitX/CSV/readLegacyOCRRows → Task 5 Step 4 ✅
  - 保留左列裁剪预处理 → Task 5 Step 1 `cropLeftColumn`（`col1Width+150`，与旧 `performOCR` 一致）✅
  - `LegacyCaptureResult` 携带 `Image` → Task 3 ✅
  - 保留滚动拼接/切片不动 → Task 5 只删 OCR 段，`stitch*`/`recognizeTall` 未触碰 ✅
  - 测试与本地回归 → Task 6 ✅
- **Placeholder scan：** 无 TBD/TODO；每个改代码步骤均含完整代码或精确定位与替换内容。
- **Type consistency：** helper 统一为 `recognizeAndStore(img image.Image, screenshotPath string, customTime time.Time) (int, Record, error)`，Task 2/4 调用签名一致；`LegacyCaptureResult{ScreenshotPath, Image}` 在 Task 3 定义、Task 4/5 使用一致；`runAutomation() (string, image.Image, error)` 在 Task 5 定义并被 `captureLegacyForWeb` 一致消费。
- **构建约束：** 已在顶部与 Task 5/6 标注 WSL 与 Windows 的分工与验证命令。
