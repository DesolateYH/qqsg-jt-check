# 统一 OCR 引擎选择：截图识别与上传图片走同一套引擎

日期：2026-07-19
状态：待评审

## 1. 背景与根因

用户反馈：重启服务后页面"识别引擎"显示"腾讯云 OCR"，但点击"截图识别"实际用了本地 OCR。

排查结论（证据充分）：

- **引擎显示是对的**。`/api/ocr/engine` 读的是 `OCRService` 里真实的 `engine` 字段，启动时由 `applySettings` 从 `settings.json` 恢复为 `tencent`。
- **腾讯云本身正常**。用 `cmd/tencentdebug` 拿真实截图跑，腾讯云返回 149 条、置信度全为 1.00，长图切片工作正常。"腾讯识别失败回退本地"假设被排除。
- **真正原因：截图识别这条路径根本没读引擎设置**。
  - 截图按钮 → `POST /api/ocr` → `handleOCR`（handlers.go:205）。
  - 桌面版 `main.go:171` 注册了 legacy 回调，`handleOCR` 命中 legacy 分支（handlers.go:207）→ `captureLegacyForWeb` → `runAutomation` → `performOCR`。
  - `performOCR`（main.go:1023）写死本地 Python OCR（`ocr.NewOCRClient("http://127.0.0.1:8000/ocr")`），从不调用 `a.ocr.Recognize()`，因此引擎选择对它完全无效——永远本地。
- **上传路径已经是对的**：`handleUploadOCR` → `a.ocr.Recognize()`（跟随引擎）→ `ParseOCRRecordsWithBoxes()`。

所以当前行为：选本地 → 两条路都本地（看起来一致）；选腾讯云 → 上传用腾讯、截图仍用本地（用户看到的"混用"）。

## 2. 目标架构

三层解耦，"获取图片的方式"与"用哪个引擎识别"完全正交：

```
第一层 · 获取原始图（与 OCR 无关）
   ├─ 上传图片          ┐
   └─ 截图识别(滚动拼接)  ┘ ──→ 输出：一张已预处理好、可直接识别的图

第二层 · 识别（只看下拉框选的引擎）
   a.ocr.Recognize(img) ──→ items(name/count + box)
   （切片是引擎内部私事：腾讯的长图切片 recognizeTall、
     本地 Python 内部处理，对第一层透明）

第三层 · 解析成记录（一套，共用）
   ParseOCRRecordsWithBoxes(items) ──→ records ──→ 入库
```

- 下拉框（`engine`）**只作用于第二层**。
- 第一层每种方式各自负责把原始图"预处理干净"（上传：裁掉 40px 时间戳；截图：滚动拼接 + 裁到第一列），产出的都是"可直接识别的一张图"。
- 第二、三层被两条采集路径**共用**。

## 3. 当前代码 vs 目标

截图路径当前把三层揉在一坨（都在 `main.go`）：

| 层 | 当前（截图路径） | 目标 |
|---|---|---|
| 一 · 采集 | `runAutomation` 里滚动拼接 **+ OCR + 解析 + 写 CSV** 混在一起 | `runAutomation` **只**滚动拼接、裁列、产出并返回长图（路径 + image） |
| 二 · 识别 | `performOCR` 写死本地 | 汇流到 `a.ocr.Recognize()`，跟随下拉框 |
| 三 · 解析 | `performOCR` 的 splitX 列切分 + `ocr_result.csv` | 汇流到 `ParseOCRRecordsWithBoxes()`（与上传共用） |

## 4. 详细改动

### 4.1 采集层：`runAutomation` 只产图（main.go）

- `runAutomation()` 改为返回结果，而不是内部触发 OCR：
  - 保留：滚动截图、`stitch*`、`addHeaderAndStretch`、保存 `20060102.png`（记录仍需要关联截图路径）。
  - 保留：裁到第一列（`col1Width` → `leftImg`）这一步，作为**采集层的预处理**（否则多列数据会喂给 box 解析器，导致回归）。
  - 删除：末尾 `performOCR(longImg, col1Width)` 调用。
  - 新返回：既要"保存到磁盘的整张长图路径"（作为记录的 `ScreenshotPath`），也要"用于识别的、已裁到第一列的 image"。
- 具体返回形态在实现计划里定；建议 `runAutomation` 返回 `(screenshotPath string, recogImg image.Image, err error)`。

### 4.2 采集/识别桥接：`LegacyCaptureFunc` 与 `captureLegacyForWeb`（legacy.go / main.go）

`LegacyCaptureResult` 从"预 OCR 的行"改为"待识别的图"：

```go
// 旧
type LegacyCaptureResult struct {
    ScreenshotPath string
    Rows           []LegacyRow      // 退休
}

// 新
type LegacyCaptureResult struct {
    ScreenshotPath string       // 保存到磁盘的整张长图，作为记录图片路径
    Image          image.Image  // 已预处理(裁到第一列)、交给 Recognize 的图
}
```

- `captureLegacyForWeb`：去掉"删旧 csv / `readLegacyOCRRows`"，调用改造后的 `runAutomation`，返回 `Image` + `ScreenshotPath`。
- `LegacyRow` 类型随 `Rows` 一并退休。

### 4.3 识别 + 解析 + 入库：抽共用 helper（webapp）

`handleOCR`（legacy 分支和非 legacy 分支）与 `handleUploadOCR` 目前有近乎重复的"Recognize → box 解析 → rescore → 兜底 → 批量入库"块。抽成一个共用方法：

```go
// 伪签名，细节在实现计划里定
func (a *App) recognizeAndStore(img image.Image, screenshotPath string, batchTime time.Time) (added int, last Record, err error)
```

内部：`a.ocr.Recognize(img)` → 若有 items 用 `ParseOCRRecordsWithBoxes` + `rescoreDigitsForResult` → 空则 `ParseOCRRecords` 兜底 → 再空则单条噪声过滤兜底 → `NewBatchID` + `MatchKnownName` + `AddWithBatch`。

- `handleUploadOCR`：解码上传 + 裁 40px 后调用 `recognizeAndStore`。
- `handleOCR`（legacy 分支）：`legacyFn()` 拿到 `Image`/`ScreenshotPath` 后调用 `recognizeAndStore`。
- `handleOCR`（非 legacy 分支，`a.screenshot.Capture()` 单张截图）：同样调用 `recognizeAndStore`（这条已是引擎感知，一并收敛去重）。

这样三条入口全部汇流到同一套第二/三层。

### 4.4 退休清单（删除或不再引用）

- `performOCR`（main.go:983）——本地写死 OCR + splitX + CSV。
- `processLine`、`TextBlock`——splitX 列切分辅助。
- `readLegacyOCRRows`、`LegacyRow`——CSV 回读。
- 不再生成/读取 `ocr_result.csv`（`debug_ocr_input.png` 等调试产物可一并清理）。

## 5. 关键预处理细节（避免回归）

- **裁到第一列**：截图采集必须保留 `col1Width` 裁剪，产出的识别图与旧 `performOCR` 喂给 OCR 的 `leftImg` 一致，保证 box 解析器拿到的版式不变。
- **`addHeaderAndStretch`**：当前对整张长图生效（影响保存与 OCR 输入）。实现时需确认：交给 Recognize 的图是否要包含合成表头。默认与旧行为保持一致（`performOCR` 收到的是 `addHeaderAndStretch` 之后的 `longImg` 再裁列），实现计划里核对。
- **上传路径**：维持裁掉 40px 时间戳表头不变。

## 6. 错误处理

- `a.ocr.Recognize()` 内部保留既有兜底链（腾讯失败→本地 Python→Tesseract），行为不变。
- 采集层错误（截图/拼接失败）与识别层错误分别返回，`handleOCR` 分别给出对应的 UILog 与 HTTP 错误码，沿用现有码值。
- （可选、非本次核心）腾讯失败静默回退本地目前只写一条 UILog，是最初困惑的来源之一；本次不改其行为，仅记录为后续可优化项。

## 7. 测试与验证

- 单元：
  - 采集/识别/解析拆分后，`recognizeAndStore` 用假 `OCRRecognizer` 覆盖 items→records→入库。
  - 现有 `ocr_test.go`/`name_match_test.go`/`util_test.go` 保持通过。
- 端到端（WSL 可跑的部分）：用 `cmd/tencentdebug` 或等价手段，对真实长图分别验证 box 解析结果。
- **回归重点**：选**本地**时的"截图识别"结果——解析器从旧 splitX 换成 box 解析器，需人工对比一批真实长图，确认名字+次数配对没退化。
- 冒烟：下拉切换本地/腾讯，分别跑上传与截图，确认结果里的引擎与选择一致、不再混用。

## 8. 影响与风险

- **行为变化（已与用户确认接受）**：截图路径退休 splitX 解析器，改用 box 解析器（上传路径早已在用）。即使选本地，截图解析也从 splitX 变为 box 解析，需回归验证。
- 选本地时识别引擎仍是本地 Python OCR，OCR 结果本身不变；仅"解析"环节统一。
- `main.go` 删除大段 legacy OCR/解析代码，文件体积下降，职责更清晰。

## 9. 非目标（Out of Scope）

- 不改滚动截图/拼接算法本身（`stitch*`、`captureStablePage`、`calibrate` 等）。
- 不改腾讯长图切片 `recognizeTall` 与本地 Python 服务内部逻辑。
- 不改引擎下拉框 UI 与 `/api/ocr/config`、`/api/ocr/engine` 接口。
- 不改腾讯静默回退的提示方式（仅记录为后续可选优化）。
