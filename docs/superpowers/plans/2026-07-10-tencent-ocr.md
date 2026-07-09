# 腾讯云 OCR 引擎实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 新增腾讯云 `GeneralBasicOCR` 作为可切换的识别引擎，前端运行时切换，腾讯失败自动回退本地 Paddle → Tesseract 链。

**Architecture:** `internal/ocr` 新增 `TencentClient`，把腾讯响应适配为现有 `OCRResponse` 结构；`internal/webapp` 的 `OCRService` 增加引擎调度（`engine` 字段 + mutex），新增 `GET/PUT /api/ocr/engine` 切换接口；`OCRResult` 增加 `Engine` 字段，腾讯产出的结果跳过数字重识别环节。

**Tech Stack:** Go 1.25、Gin、腾讯云官方 Go SDK（`github.com/tencentcloud/tencentcloud-sdk-go` 的 `common` + `ocr` 分模块）。

**规格文档：** `docs/superpowers/specs/2026-07-10-tencent-ocr-design.md`

**工作分支：** worktree `tencent-ocr`（基于 master `09f30d1`），全部提交都在此分支。

---

## 文件结构总览

| 文件 | 操作 | 职责 |
|---|---|---|
| `go.mod` / `go.sum` | 修改 | 引入腾讯云 SDK |
| `internal/ocr/tencent.go` | 新建 | `TencentClient`：调 SDK、映射响应为 `OCRResponse` |
| `internal/ocr/tencent_test.go` | 新建 | 映射函数单测 |
| `internal/model/model.go` | 修改 | `OCRResult` 增加 `Engine` 字段 |
| `internal/webapp/ocr.go` | 修改 | 引擎常量、引擎调度、`Engine`/`SetEngine`/`TencentAvailable`、共享结果映射 |
| `internal/webapp/ocr_test.go` | 新建 | `OCRService` 引擎调度单测 |
| `internal/webapp/name_match.go` | 修改 | `rescoreDigitsForResult` 包装（腾讯结果跳过重识别） |
| `internal/webapp/name_match_test.go` | 新建 | 跳过逻辑单测 |
| `internal/webapp/handlers.go` | 修改 | 两处 `rescoreDigits` 调用改为包装函数 |
| `internal/webapp/engine_handlers.go` | 新建 | `GET/PUT /api/ocr/engine` 处理器 |
| `internal/webapp/engine_handlers_test.go` | 新建 | 引擎 API 单测 |
| `internal/webapp/server.go` | 修改 | 注册两条新路由 |
| `internal/webapp/static/index.html` | 修改 | 引擎切换控件 + JS |
| `README.md` | 修改 | 环境变量与 API 文档 |

---

### Task 1: 引入腾讯云 SDK 依赖

**Files:**
- Modify: `go.mod`, `go.sum`

- [ ] **Step 1: 拉取依赖**（需要网络）

```bash
go get github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common@latest
go get github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr@latest
go mod tidy
```

预期：`go.mod` 出现上述两个 require 条目。

- [ ] **Step 2: 验证编译**

```bash
go build ./...
```

预期：编译通过，无输出。

- [ ] **Step 3: Commit**

```bash
git add go.mod go.sum
git commit -m "chore: 引入腾讯云 OCR SDK 依赖"
```

---

### Task 2: 腾讯响应映射与 TencentClient（`internal/ocr/tencent.go`）

**Files:**
- Create: `internal/ocr/tencent.go`
- Test: `internal/ocr/tencent_test.go`

- [ ] **Step 1: 写失败的映射测试**

创建 `internal/ocr/tencent_test.go`：

```go
package ocr

import (
	"testing"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcocr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr/v20181119"
)

func TestItemsFromTextDetections(t *testing.T) {
	dets := []*tcocr.TextDetection{
		{
			DetectedText: common.StringPtr("张三"),
			Confidence:   common.Int64Ptr(99),
			Polygon: []*tcocr.Coord{
				{X: common.Int64Ptr(10), Y: common.Int64Ptr(20)},
				{X: common.Int64Ptr(110), Y: common.Int64Ptr(20)},
				{X: common.Int64Ptr(110), Y: common.Int64Ptr(40)},
				{X: common.Int64Ptr(10), Y: common.Int64Ptr(40)},
			},
		},
		// Polygon 缺失时 Box 应为空数组而不是 nil（下游 polyBoundingRect 已容错）
		{DetectedText: common.StringPtr("42"), Confidence: common.Int64Ptr(87)},
		nil,
		{DetectedText: nil},
	}

	items := itemsFromTextDetections(dets)

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	first := items[0]
	if first.Text != "张三" {
		t.Fatalf("text: %q", first.Text)
	}
	if first.Confidence != 0.99 {
		t.Fatalf("confidence should be scaled to 0-1, got %v", first.Confidence)
	}
	if len(first.Box) != 4 || first.Box[0][0] != 10 || first.Box[0][1] != 20 || first.Box[2][0] != 110 || first.Box[2][1] != 40 {
		t.Fatalf("box: %v", first.Box)
	}
	second := items[1]
	if second.Text != "42" || second.Confidence != 0.87 {
		t.Fatalf("second item: %+v", second)
	}
	if second.Box == nil || len(second.Box) != 0 {
		t.Fatalf("missing polygon must map to empty (non-nil) box, got %v", second.Box)
	}
}

func TestItemsFromTextDetectionsEmpty(t *testing.T) {
	if items := itemsFromTextDetections(nil); len(items) != 0 {
		t.Fatalf("expected empty, got %v", items)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/ocr/ -run TestItemsFromTextDetections -v
```

预期：编译错误 `undefined: itemsFromTextDetections`。

- [ ] **Step 3: 实现 `internal/ocr/tencent.go`**

```go
package ocr

import (
	"encoding/base64"
	"fmt"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tcocr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr/v20181119"
)

// TencentClient calls Tencent Cloud GeneralBasicOCR and adapts the response
// to the same OCRResponse shape as the local Python service, so downstream
// result mapping is shared between engines.
type TencentClient struct {
	client *tcocr.Client
}

// NewTencentClient builds a client for the given credentials. Region defaults
// to ap-guangzhou when empty.
func NewTencentClient(secretID, secretKey, region string) (*TencentClient, error) {
	if region == "" {
		region = "ap-guangzhou"
	}
	credential := common.NewCredential(secretID, secretKey)
	cpf := profile.NewClientProfile()
	// Recognition requests must not hang the /api/ocr handler.
	cpf.HttpProfile.ReqTimeout = 10
	client, err := tcocr.NewClient(credential, region, cpf)
	if err != nil {
		return nil, fmt.Errorf("create tencent ocr client: %w", err)
	}
	return &TencentClient{client: client}, nil
}

// Recognize sends the image to GeneralBasicOCR and returns the adapted response.
func (c *TencentClient) Recognize(imgData []byte) (*OCRResponse, error) {
	req := tcocr.NewGeneralBasicOCRRequest()
	req.ImageBase64 = common.StringPtr(base64.StdEncoding.EncodeToString(imgData))
	resp, err := c.client.GeneralBasicOCR(req)
	if err != nil {
		// SDK errors carry the Tencent error code (quota, auth, network), keep it.
		return nil, fmt.Errorf("tencent GeneralBasicOCR: %w", err)
	}
	return &OCRResponse{
		Status: "success",
		Data:   itemsFromTextDetections(resp.Response.TextDetections),
	}, nil
}

// itemsFromTextDetections maps Tencent TextDetections onto the local service's
// item shape: confidence 0-100 int -> 0-1 float, Polygon -> Box points.
func itemsFromTextDetections(dets []*tcocr.TextDetection) []OCRResultItem {
	items := make([]OCRResultItem, 0, len(dets))
	for _, det := range dets {
		if det == nil || det.DetectedText == nil {
			continue
		}
		item := OCRResultItem{Text: *det.DetectedText, Box: [][]float64{}}
		if det.Confidence != nil {
			item.Confidence = float64(*det.Confidence) / 100.0
		}
		for _, pt := range det.Polygon {
			if pt == nil || pt.X == nil || pt.Y == nil {
				continue
			}
			item.Box = append(item.Box, []float64{float64(*pt.X), float64(*pt.Y)})
		}
		items = append(items, item)
	}
	return items
}
```

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/ocr/ -v
```

预期：全部 PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/ocr/tencent.go internal/ocr/tencent_test.go
git commit -m "feat(ocr): 腾讯云 GeneralBasicOCR 客户端与响应映射"
```

---

### Task 3: `OCRResult.Engine` 字段与本地链引擎标注

**Files:**
- Modify: `internal/model/model.go:84-88`（`OCRResult` 结构体）
- Modify: `internal/webapp/ocr.go`（引擎常量、共享映射、标注 paddle/tesseract）
- Test: `internal/webapp/ocr_test.go`（新建）

- [ ] **Step 1: 写失败的测试**

创建 `internal/webapp/ocr_test.go`：

```go
package webapp

import (
	"image"
	"net/http"
	"net/http/httptest"
	"testing"

	"qqsg-jt-check/internal/ocr"
)

// pythonStub mimics the local Python OCR service's JSON contract.
func pythonStub(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

func testImage() image.Image {
	return image.NewRGBA(image.Rect(0, 0, 4, 4))
}

func TestRecognizeLabelsPaddleEngine(t *testing.T) {
	srv := pythonStub(t, `{"status":"success","data":[{"text":"张三","confidence":0.98,"box":[[1,1],[9,1],[9,5],[1,5]]}]}`)
	defer srv.Close()

	s := &OCRService{lang: "chi_sim+eng", client: ocr.NewOCRClient(srv.URL)}
	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if res.Engine != enginePaddle {
		t.Fatalf("engine label: %q", res.Engine)
	}
	if res.Name != "张三" || len(res.Items) != 1 {
		t.Fatalf("result: %+v", res)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run TestRecognizeLabelsPaddleEngine -v
```

预期：编译错误 `undefined: enginePaddle` / `res.Engine undefined`。

- [ ] **Step 3: 加字段与常量，重构映射**

`internal/model/model.go` 的 `OCRResult` 增加 `Engine` 字段：

```go
type OCRResult struct {
	Name    string    `json:"name"`
	OCRText string    `json:"ocr_text"`
	Engine  string    `json:"engine,omitempty"`
	Items   []OCRItem `json:"items,omitempty"`
}
```

`internal/webapp/ocr.go` 顶部（`OCRService` 定义之前）加常量：

```go
// Engine identifiers recorded on OCRResult.Engine and used by the
// /api/ocr/engine switch. Tesseract is label-only (not user-selectable).
const (
	enginePaddle    = "paddle"
	engineTencent   = "tencent"
	engineTesseract = "tesseract"
)
```

`internal/webapp/ocr.go` 新增共享映射函数（放在 `Recognize` 之后）：

```go
// resultFromResponse converts a service response (Python or Tencent, same
// shape) into an OCRResult labeled with the producing engine.
func resultFromResponse(resp *ocr.OCRResponse, engine string) OCRResult {
	texts := make([]string, 0, len(resp.Data))
	items := make([]OCRItem, 0, len(resp.Data))
	for _, it := range resp.Data {
		texts = append(texts, it.Text)
		items = append(items, OCRItem{
			Text:       it.Text,
			Confidence: it.Confidence,
			Box:        it.Box,
		})
	}
	text := normalizeText(strings.Join(texts, "\n"))
	return OCRResult{
		Name:    extractName(text),
		OCRText: text,
		Items:   items,
		Engine:  engine,
	}
}
```

`Recognize` 中原有的 Python 成功分支（`if err == nil { ... }`，ocr.go:52-70）整体替换为：

```go
	if err == nil {
		return resultFromResponse(resp, enginePaddle), nil
	}
```

Tesseract 兜底路径的最终返回（ocr.go:101-104）改为：

```go
	return OCRResult{
		Name:    extractName(text),
		OCRText: text,
		Engine:  engineTesseract,
	}, nil
```

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/webapp/ -run TestRecognizeLabelsPaddleEngine -v
go test ./...
```

预期：全部 PASS（现有测试不受影响——`Engine` 字段带 `omitempty`）。

- [ ] **Step 5: Commit**

```bash
git add internal/model/model.go internal/webapp/ocr.go internal/webapp/ocr_test.go
git commit -m "feat(ocr): OCRResult 增加 Engine 标注，抽取共享结果映射"
```

---

### Task 4: `OCRService` 腾讯引擎调度

**Files:**
- Modify: `internal/webapp/ocr.go`
- Test: `internal/webapp/ocr_test.go`

- [ ] **Step 1: 写失败的测试**

在 `internal/webapp/ocr_test.go` 追加（import 需增加 `"errors"`）：

```go
type fakeTencent struct {
	resp  *ocr.OCRResponse
	err   error
	calls int
}

func (f *fakeTencent) Recognize(imgData []byte) (*ocr.OCRResponse, error) {
	f.calls++
	return f.resp, f.err
}

func TestRecognizeTencentSuccess(t *testing.T) {
	tc := &fakeTencent{resp: &ocr.OCRResponse{
		Status: "success",
		Data: []ocr.OCRResultItem{
			{Text: "李四", Confidence: 0.99, Box: [][]float64{{1, 1}, {9, 1}, {9, 5}, {1, 5}}},
			{Text: "42", Confidence: 0.97, Box: [][]float64{{1, 6}, {9, 6}, {9, 9}, {1, 9}}},
		},
	}}
	s := &OCRService{lang: "chi_sim+eng", engine: engineTencent, tencent: tc}

	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if tc.calls != 1 {
		t.Fatalf("tencent calls: %d", tc.calls)
	}
	if res.Engine != engineTencent {
		t.Fatalf("engine label: %q", res.Engine)
	}
	if res.Name != "李四" || len(res.Items) != 2 {
		t.Fatalf("result: %+v", res)
	}
}

func TestRecognizeTencentFailureFallsBackToPaddle(t *testing.T) {
	srv := pythonStub(t, `{"status":"success","data":[{"text":"王五","confidence":0.95,"box":[[1,1],[9,1],[9,5],[1,5]]}]}`)
	defer srv.Close()

	tc := &fakeTencent{err: errors.New("RequestLimitExceeded")}
	s := &OCRService{lang: "chi_sim+eng", engine: engineTencent, tencent: tc, client: ocr.NewOCRClient(srv.URL)}

	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if res.Engine != enginePaddle {
		t.Fatalf("fallback engine label: %q", res.Engine)
	}
	if res.Name != "王五" {
		t.Fatalf("result: %+v", res)
	}
}

func TestEngineAccessors(t *testing.T) {
	s := &OCRService{}
	if s.Engine() != enginePaddle {
		t.Fatalf("zero-value engine must default to paddle, got %q", s.Engine())
	}
	if s.TencentAvailable() {
		t.Fatal("tencent must be unavailable without a client")
	}
	if err := s.SetEngine(engineTencent); err == nil {
		t.Fatal("SetEngine(tencent) must fail without credentials")
	}
	if err := s.SetEngine("nope"); err == nil {
		t.Fatal("SetEngine must reject unknown engines")
	}
	if err := s.SetEngine(enginePaddle); err != nil {
		t.Fatalf("SetEngine(paddle): %v", err)
	}

	s.tencent = &fakeTencent{}
	if !s.TencentAvailable() {
		t.Fatal("tencent should be available with a client")
	}
	if err := s.SetEngine(engineTencent); err != nil {
		t.Fatalf("SetEngine(tencent): %v", err)
	}
	if s.Engine() != engineTencent {
		t.Fatalf("engine after switch: %q", s.Engine())
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run 'TestRecognizeTencent|TestEngineAccessors' -v
```

预期：编译错误（`OCRService` 无 `engine`/`tencent` 字段、无 `Engine`/`SetEngine`/`TencentAvailable` 方法）。

- [ ] **Step 3: 实现引擎调度**

`internal/webapp/ocr.go`——`OCRService` 结构体与新方法（import 增加 `"sync"`）：

```go
// tencentRecognizer is satisfied by *ocr.TencentClient; tests inject a fake.
type tencentRecognizer interface {
	Recognize(imgData []byte) (*ocr.OCRResponse, error)
}

type OCRService struct {
	lang   string
	client *ocr.OCRClient

	engineMu sync.RWMutex
	engine   string // enginePaddle (default) or engineTencent

	// tencent is nil when TENCENT_SECRET_ID/KEY are not configured.
	tencent tencentRecognizer
}

// Engine returns the currently selected engine, defaulting to paddle.
func (s *OCRService) Engine() string {
	s.engineMu.RLock()
	defer s.engineMu.RUnlock()
	if s.engine == "" {
		return enginePaddle
	}
	return s.engine
}

// TencentAvailable reports whether Tencent credentials were configured.
func (s *OCRService) TencentAvailable() bool {
	return s.tencent != nil
}

// SetEngine switches the active engine. Selecting tencent without
// credentials is rejected so the UI can surface the reason.
func (s *OCRService) SetEngine(engine string) error {
	switch engine {
	case enginePaddle:
	case engineTencent:
		if s.tencent == nil {
			return fmt.Errorf("未配置腾讯云凭证（需设置 TENCENT_SECRET_ID / TENCENT_SECRET_KEY）")
		}
	default:
		return fmt.Errorf("未知引擎：%s", engine)
	}
	s.engineMu.Lock()
	s.engine = engine
	s.engineMu.Unlock()
	return nil
}
```

`Recognize` 在 PNG 编码之后、调用 Python 服务之前插入腾讯分支（即 ocr.go 现第 36 行 `png.Encode` 错误检查之后）：

```go
	if s.Engine() == engineTencent && s.tencent != nil {
		resp, err := s.tencent.Recognize(b.Bytes())
		if err == nil {
			return resultFromResponse(resp, engineTencent), nil
		}
		AddUILog("腾讯云OCR识别失败：%v，回退本地识别", err)
	}
```

注意：现有 Python 分支里 `resp, err := s.client.Recognize(...)` 的变量名与腾讯分支局部变量不冲突（腾讯分支自成作用域）。

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/webapp/ -v
```

预期：全部 PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/webapp/ocr.go internal/webapp/ocr_test.go
git commit -m "feat(ocr): OCRService 支持腾讯云引擎调度与运行时切换"
```

---

### Task 5: 腾讯结果跳过数字重识别

**Files:**
- Modify: `internal/webapp/name_match.go`
- Modify: `internal/webapp/handlers.go:143`、`internal/webapp/handlers.go:278`
- Test: `internal/webapp/name_match_test.go`（若不存在则新建）

- [ ] **Step 1: 写失败的测试**

在 `internal/webapp/name_match_test.go` 中添加（若文件已存在则追加，注意去重 import）：

```go
package webapp

import (
	"image"
	"testing"
)

type fakeDigitRescorer struct {
	called bool
}

func (f *fakeDigitRescorer) Recognize(img image.Image) (OCRResult, error) {
	return OCRResult{}, nil
}

func (f *fakeDigitRescorer) RecognizeDigitsCrop(img image.Image, box [][]float64) (string, float64, error) {
	f.called = true
	return "12", 0.99, nil
}

func TestRescoreDigitsForResultSkipsTencent(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	makeRecords := func() []ParsedRecord {
		return []ParsedRecord{{
			Name:            "张三",
			Count:           "5",
			CountBox:        [][]float64{{1, 1}, {5, 1}, {5, 5}, {1, 5}},
			CountConfidence: 0.5,
		}}
	}

	rescorer := &fakeDigitRescorer{}
	out := rescoreDigitsForResult(rescorer, img, OCRResult{Engine: engineTencent}, makeRecords())
	if rescorer.called {
		t.Fatal("tencent result must skip digit rescore")
	}
	if out[0].Count != "5" {
		t.Fatalf("count must be untouched, got %q", out[0].Count)
	}

	out = rescoreDigitsForResult(rescorer, img, OCRResult{Engine: enginePaddle}, makeRecords())
	if !rescorer.called {
		t.Fatal("paddle result must go through digit rescore")
	}
	if out[0].Count != "12" {
		t.Fatalf("count should be rescored, got %q", out[0].Count)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run TestRescoreDigitsForResultSkipsTencent -v
```

预期：编译错误 `undefined: rescoreDigitsForResult`。

- [ ] **Step 3: 实现包装函数并替换调用点**

`internal/webapp/name_match.go` 在 `rescoreDigits` 之后添加：

```go
// rescoreDigitsForResult gates the digit rescore on the producing engine:
// Tencent reads are trusted as-is (per spec), only local Paddle results go
// through the crop-and-reread pass.
func rescoreDigitsForResult(recognizer any, img image.Image, res OCRResult, records []ParsedRecord) []ParsedRecord {
	if res.Engine == engineTencent {
		return records
	}
	return rescoreDigits(recognizer, img, records)
}
```

`internal/webapp/handlers.go` 两处调用点（第 143 行与第 278 行附近）：

```go
		records = rescoreDigits(a.ocr, img, records)
```

均替换为：

```go
		records = rescoreDigitsForResult(a.ocr, img, ocrResult, records)
```

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/webapp/ -v
```

预期：全部 PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/webapp/name_match.go internal/webapp/name_match_test.go internal/webapp/handlers.go
git commit -m "feat(ocr): 腾讯引擎结果跳过数字重识别"
```

---

### Task 6: 引擎查询/切换 API

**Files:**
- Create: `internal/webapp/engine_handlers.go`
- Modify: `internal/webapp/server.go:112`（`mountAPI` 中 `/ocr` 路由之后）
- Test: `internal/webapp/engine_handlers_test.go`

- [ ] **Step 1: 写失败的测试**

创建 `internal/webapp/engine_handlers_test.go`：

```go
package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

// newEngineTestApp wires a real *OCRService so the switch logic under the
// handlers is the production code, not a fake.
func newEngineTestApp(t *testing.T, svc *OCRService) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := NewStore(filepath.Join(t.TempDir(), "records.json"))
	if err := store.Load(); err != nil {
		t.Fatalf("load store failed: %v", err)
	}
	a := &App{store: store, ocr: svc, dataPath: store.filePath}
	r := gin.New()
	a.mountAPI(r)
	return r
}

func getEngine(t *testing.T, r *gin.Engine) (string, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/ocr/engine", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get engine status: %d", w.Code)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Engine           string `json:"engine"`
			TencentAvailable bool   `json:"tencentAvailable"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Data.Engine, resp.Data.TencentAvailable
}

func putEngine(t *testing.T, r *gin.Engine, engine string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"engine": engine})
	req := httptest.NewRequest(http.MethodPut, "/api/ocr/engine", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestEngineAPIWithTencentConfigured(t *testing.T) {
	svc := &OCRService{tencent: &fakeTencent{}}
	r := newEngineTestApp(t, svc)

	engine, available := getEngine(t, r)
	if engine != enginePaddle || !available {
		t.Fatalf("initial state: engine=%q available=%v", engine, available)
	}

	if w := putEngine(t, r, engineTencent); w.Code != http.StatusOK {
		t.Fatalf("switch to tencent: %d %s", w.Code, w.Body.String())
	}
	engine, _ = getEngine(t, r)
	if engine != engineTencent {
		t.Fatalf("engine after switch: %q", engine)
	}

	if w := putEngine(t, r, enginePaddle); w.Code != http.StatusOK {
		t.Fatalf("switch back: %d", w.Code)
	}
}

func TestEngineAPIRejectsInvalidAndUnavailable(t *testing.T) {
	svc := &OCRService{} // no tencent credentials
	r := newEngineTestApp(t, svc)

	if _, available := getEngine(t, r); available {
		t.Fatal("tencentAvailable must be false without credentials")
	}
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusBadRequest {
		t.Fatalf("tencent without creds must 400, got %d", w.Code)
	}
	if w := putEngine(t, r, "nope"); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown engine must 400, got %d", w.Code)
	}
}

func TestEngineAPIDegradesWithoutSwitcher(t *testing.T) {
	// fakeOCR (handlers_test.go) does not implement engineSwitcher.
	_, r := newTestApp(t)

	engine, available := getEngine(t, r)
	if engine != enginePaddle || available {
		t.Fatalf("non-switchable ocr: engine=%q available=%v", engine, available)
	}
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusBadRequest {
		t.Fatalf("non-switchable ocr PUT must 400, got %d", w.Code)
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run TestEngineAPI -v
```

预期：404（路由不存在）或编译错误。

- [ ] **Step 3: 实现处理器与路由**

创建 `internal/webapp/engine_handlers.go`：

```go
package webapp

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// engineSwitcher is satisfied by *OCRService. Type-asserted (like
// digitRescorer) so the minimal fake OCR used in tests stays untouched.
type engineSwitcher interface {
	Engine() string
	SetEngine(engine string) error
	TencentAvailable() bool
}

func (a *App) handleGetOCREngine(c *gin.Context) {
	sw, okAssert := a.ocr.(engineSwitcher)
	if !okAssert {
		ok(c, gin.H{"engine": enginePaddle, "tencentAvailable": false})
		return
	}
	ok(c, gin.H{"engine": sw.Engine(), "tencentAvailable": sw.TencentAvailable()})
}

func (a *App) handleSetOCREngine(c *gin.Context) {
	var req struct {
		Engine string `json:"engine"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数错误")
		return
	}
	sw, okAssert := a.ocr.(engineSwitcher)
	if !okAssert {
		fail(c, http.StatusBadRequest, 4002, "当前OCR服务不支持切换引擎")
		return
	}
	if err := sw.SetEngine(strings.TrimSpace(req.Engine)); err != nil {
		fail(c, http.StatusBadRequest, 4003, err.Error())
		return
	}
	AddUILog("OCR引擎已切换为：%s", sw.Engine())
	ok(c, gin.H{"engine": sw.Engine(), "tencentAvailable": sw.TencentAvailable()})
}
```

`internal/webapp/server.go` 的 `mountAPI` 中，`api.POST("/ocr", a.handleOCR)` 之后加：

```go
		api.GET("/ocr/engine", a.handleGetOCREngine)
		api.PUT("/ocr/engine", a.handleSetOCREngine)
```

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/webapp/ -v
```

预期：全部 PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/webapp/engine_handlers.go internal/webapp/engine_handlers_test.go internal/webapp/server.go
git commit -m "feat(webapp): 新增 GET/PUT /api/ocr/engine 引擎切换接口"
```

---

### Task 7: `NewOCRService` 环境变量接入与启动降级

**Files:**
- Modify: `internal/webapp/ocr.go:21-29`（`NewOCRService`）
- Test: `internal/webapp/ocr_test.go`

- [ ] **Step 1: 写失败的测试**

在 `internal/webapp/ocr_test.go` 追加：

```go
func TestNewOCRServiceEngineFromEnv(t *testing.T) {
	t.Setenv("TENCENT_SECRET_ID", "")
	t.Setenv("TENCENT_SECRET_KEY", "")
	t.Setenv("OCR_ENGINE", "tencent")
	s := NewOCRService("")
	if s.Engine() != enginePaddle {
		t.Fatalf("missing creds must degrade to paddle, got %q", s.Engine())
	}
	if s.TencentAvailable() {
		t.Fatal("tencent must be unavailable without creds")
	}

	t.Setenv("TENCENT_SECRET_ID", "test-id")
	t.Setenv("TENCENT_SECRET_KEY", "test-key")
	s = NewOCRService("")
	if !s.TencentAvailable() {
		t.Fatal("tencent should be available with creds")
	}
	if s.Engine() != engineTencent {
		t.Fatalf("OCR_ENGINE=tencent with creds should start on tencent, got %q", s.Engine())
	}

	t.Setenv("OCR_ENGINE", "")
	s = NewOCRService("")
	if s.Engine() != enginePaddle {
		t.Fatalf("default engine must be paddle, got %q", s.Engine())
	}
}
```

- [ ] **Step 2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run TestNewOCRServiceEngineFromEnv -v
```

预期：FAIL——`OCR_ENGINE=tencent` 且有凭证时 `Engine()` 仍返回 `paddle`（当前 `NewOCRService` 不读这些变量）。

- [ ] **Step 3: 实现**

`internal/webapp/ocr.go` 的 `NewOCRService` 替换为：

```go
func NewOCRService(lang string) *OCRService {
	if strings.TrimSpace(lang) == "" {
		lang = "chi_sim+eng"
	}
	s := &OCRService{
		lang:   lang,
		client: ocr.NewOCRClient("http://127.0.0.1:8000/ocr"),
		engine: enginePaddle,
	}
	secretID := strings.TrimSpace(os.Getenv("TENCENT_SECRET_ID"))
	secretKey := strings.TrimSpace(os.Getenv("TENCENT_SECRET_KEY"))
	if secretID != "" && secretKey != "" {
		region := strings.TrimSpace(os.Getenv("TENCENT_OCR_REGION"))
		tc, err := ocr.NewTencentClient(secretID, secretKey, region)
		if err != nil {
			AddUILog("腾讯云OCR客户端初始化失败：%v", err)
		} else {
			s.tencent = tc
		}
	}
	if eng := strings.TrimSpace(os.Getenv("OCR_ENGINE")); eng == engineTencent {
		if s.tencent != nil {
			s.engine = engineTencent
		} else {
			AddUILog("OCR_ENGINE=tencent 但未配置腾讯云凭证，已降级为本地引擎")
		}
	}
	return s
}
```

（`os`、`strings` 已在 ocr.go 的 import 中。）

- [ ] **Step 4: 跑测试确认通过**

```bash
go test ./internal/webapp/ -v
```

预期：全部 PASS。

- [ ] **Step 5: Commit**

```bash
git add internal/webapp/ocr.go internal/webapp/ocr_test.go
git commit -m "feat(ocr): 启动时读取腾讯云凭证与 OCR_ENGINE 初始引擎"
```

---

### Task 8: 前端引擎切换控件

**Files:**
- Modify: `internal/webapp/static/index.html`（"截图与识别"面板 action-row，约 254-265 行；JS Init 区，约 1269 行）

- [ ] **Step 1: 添加控件 HTML**

在"截图与识别"面板中，现有 `<div class="action-row">…</div>`（含 `btnUpload`）的**闭合标签之后**、`<div class="preview-area">` 之前插入：

```html
            <div class="action-row" style="margin-top:8px">
              <label for="ocrEngine" style="font-size:13px;color:#4a5568">识别引擎</label>
              <select id="ocrEngine" class="form-input form-input--sm">
                <option value="paddle">本地 Paddle</option>
                <option value="tencent">腾讯云 OCR</option>
              </select>
              <span id="ocrEngineHint" style="font-size:12px;color:#94a3b8"></span>
            </div>
```

- [ ] **Step 2: 添加 JS**

在 `<script>` 内、`/* === Init === */` 注释之前添加：

```js
/* === OCR Engine Switch === */
async function initOcrEngine() {
  const sel = document.getElementById('ocrEngine');
  const hint = document.getElementById('ocrEngineHint');
  let current = 'paddle';
  try {
    const json = await apiJSON('/api/ocr/engine');
    if (json.code !== 0) return;
    current = json.data.engine;
    sel.value = current;
    if (!json.data.tencentAvailable) {
      sel.querySelector('option[value="tencent"]').disabled = true;
      hint.textContent = '未配置腾讯云凭证';
    }
  } catch (e) {
    return;
  }
  sel.onchange = async () => {
    try {
      const json = await apiJSON('/api/ocr/engine', { method: 'PUT', body: JSON.stringify({ engine: sel.value }) });
      if (json.code !== 0) {
        setStatus(json.msg, 'error');
        sel.value = current;
        return;
      }
      current = json.data.engine;
      setStatus('识别引擎已切换：' + (current === 'tencent' ? '腾讯云 OCR' : '本地 Paddle'));
    } catch (e) {
      setStatus('切换引擎失败：' + e.message, 'error');
      sel.value = current;
    }
  };
}
```

在文件末尾 `/* === Init === */` 块中（`loadGallery();` 之后）加一行：

```js
initOcrEngine();
```

- [ ] **Step 3: 手工验证**

```bash
go run .
```

浏览器打开 `http://127.0.0.1:8080`，确认：

1. "截图与识别"面板出现"识别引擎"下拉框，默认"本地 Paddle"
2. 未设置腾讯凭证时"腾讯云 OCR"选项置灰，提示"未配置腾讯云凭证"
3. 切换到置灰选项不可选；`curl http://127.0.0.1:8080/api/ocr/engine` 返回 `{"engine":"paddle","tencentAvailable":false}`

验证完 Ctrl+C 停止服务。

- [ ] **Step 4: Commit**

```bash
git add internal/webapp/static/index.html
git commit -m "feat(webapp): 前端识别引擎切换控件"
```

---

### Task 9: README 文档更新

**Files:**
- Modify: `README.md`（"依赖安装"、"启动方式"环境变量、"API 列表"三处）

- [ ] **Step 1: 更新文档**

"可选环境变量"列表追加：

```markdown
- `OCR_ENGINE`：初始识别引擎，`paddle`（默认，本地 PaddleOCR）或 `tencent`（腾讯云 OCR）
- `TENCENT_SECRET_ID` / `TENCENT_SECRET_KEY`：腾讯云凭证，使用腾讯云引擎时必填
- `TENCENT_OCR_REGION`：腾讯云地域，默认 `ap-guangzhou`
```

"API 列表"追加：

```markdown
- `GET /api/ocr/engine`：查询当前识别引擎与腾讯云可用性
- `PUT /api/ocr/engine`：切换识别引擎，body `{"engine":"paddle"|"tencent"}`（运行时生效，不持久化）
```

- [ ] **Step 2: Commit**

```bash
git add README.md
git commit -m "docs: 腾讯云 OCR 引擎环境变量与 API 说明"
```

---

### Task 10: 收尾验证

- [ ] **Step 1: 全量检查**

```bash
gofmt -l ./internal ./cmd . | grep -v '^$' ; go vet ./... && go test ./...
```

预期：gofmt 无输出（无未格式化文件）、vet 通过、全部测试 PASS。

- [ ] **Step 2: 真实凭证手工验收（可选，需用户提供凭证）**

```bash
TENCENT_SECRET_ID=xxx TENCENT_SECRET_KEY=yyy go run .
```

前端切到"腾讯云 OCR"，对一张真实截图执行"上传并识别"，对比本地 Paddle 引擎的识别结果；确认 UI 日志无报错、记录正常落库。

- [ ] **Step 3: 提交遗留改动（如有）并汇报**

```bash
git status --short
git log --oneline master..tencent-ocr
```

分支就绪后，由用户确认合并回 master。

---

## 自审记录

- **规格覆盖**：规格 §2.1-2.4（客户端/映射/调度/跳过重识别）→ Task 2/3/4/5；§3（环境变量）→ Task 7；§4（API）→ Task 6；§5（前端）→ Task 8;§6（错误处理）→ Task 2（错误包装）、Task 4（回退+UI日志）、Task 7（启动降级）；§7（测试）→ 各任务 TDD 步骤 + Task 10；§8（worktree）→ 全程在 `tencent-ocr` 分支。README 更新为规格未列出的合理补充（Task 9）。
- **占位符**：无 TBD/TODO；所有代码步骤给出完整代码。
- **类型一致性**：`tencentRecognizer.Recognize([]byte) (*ocr.OCRResponse, error)` 与 `*ocr.TencentClient.Recognize` 签名一致；`engineSwitcher` 三方法与 Task 4 的 `OCRService` 方法一致；`fakeTencent` 在 Task 4 定义、Task 6 复用（同包测试文件）；`resultFromResponse` 在 Task 3 定义、Task 4 复用。
