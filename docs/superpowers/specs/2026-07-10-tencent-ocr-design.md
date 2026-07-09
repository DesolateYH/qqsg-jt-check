# 设计：新增腾讯云 OCR 识别引擎

日期：2026-07-10
分支：`tencent-ocr`（worktree 内实施）

## 1. 背景与目标

现有识别链路：Go 侧 `OCRService.Recognize`（`internal/webapp/ocr.go`）→ 本地 Python PaddleOCR 服务（`http://127.0.0.1:8000/ocr`）→ 失败时回退本地 Tesseract 命令行。

目标：新增腾讯云 OCR（通用印刷体识别 `GeneralBasicOCR`）作为**可切换的识别引擎**。用户可在前端运行时切换引擎；腾讯引擎失败时自动回退到现有本地链路，不影响既有行为。

不做的事（明确排除）：

- 不接入高精度版（`GeneralAccurateOCR`）
- 不做多引擎并行对比/融合
- 不持久化引擎开关状态（重启后回到环境变量指定的初始值）
- 腾讯引擎产出的结果不做数字二次重识别

## 2. 架构

### 2.1 腾讯客户端（`internal/ocr/tencent.go`）

新增 `TencentClient`，封装腾讯云官方 Go SDK（依赖 `tencentcloud-sdk-go` 的 `common` 与 `ocr` 模块），提供：

```go
func NewTencentClient(secretID, secretKey, region string) *TencentClient
func (c *TencentClient) Recognize(imgData []byte) (*OCRResponse, error)
```

- 复用现有 `ocr.OCRResponse` / `ocr.OCRResultItem` 结构，webapp 层结果映射代码零改动
- 图片以 Base64 内联提交（`ImageBase64` 参数；截图 PNG 远小于 7MB 上限）
- region 默认 `ap-guangzhou`

### 2.2 结果映射

`GeneralBasicOCR` 返回 `TextDetections[]{DetectedText, Confidence(0-100), Polygon[]{X,Y}}`，映射规则：

| 腾讯字段 | 现有字段 | 转换 |
|---|---|---|
| `DetectedText` | `OCRResultItem.Text` | 原样 |
| `Confidence`（0-100 整数） | `OCRResultItem.Confidence`（0-1 浮点） | 除以 100 |
| `Polygon`（四点 X/Y） | `OCRResultItem.Box`（`[][]float64` 四点） | 逐点转换 |

`Polygon` 为空时 `Box` 置空数组（下游 `polyBoundingRect` 已容错）。

### 2.3 `OCRService` 引擎调度（`internal/webapp/ocr.go`）

`OCRService` 增加字段：

- `engine string`：`"paddle"`（默认）或 `"tencent"`，`sync.RWMutex` 保护，支持运行时切换
- `tencent *ocr.TencentClient`：凭证缺失时为 nil

`Recognize` 流程：

1. `engine == "tencent"` 且客户端可用 → 调腾讯；成功则返回（`OCRResult.Engine = "tencent"`）
2. 腾讯失败（网络/额度/凭证错误）→ `AddUILog` 记录原因，落入第 3 步
3. 现有 Paddle → Tesseract 链，行为不变（`OCRResult.Engine = "paddle"` 或 `"tesseract"`）

`OCRResult` 增加 `Engine string` 字段，标记实际产出结果的引擎。

### 2.4 数字重识别跳过

现有 `digitRescorer`（`internal/webapp/name_match.go`，对置信度存疑的数字裁剪后二次识别）仅对 Paddle 产出的结果执行：调用方检查 `OCRResult.Engine`，为 `"tencent"` 时跳过整个重识别环节。腾讯失败回退到 Paddle 的结果照常重识别。

## 3. 配置

启动时读取环境变量（沿用 `OCR_LANG` 的既有风格）：

| 变量 | 必填 | 说明 |
|---|---|---|
| `TENCENT_SECRET_ID` | 用腾讯引擎时必填 | 腾讯云凭证 |
| `TENCENT_SECRET_KEY` | 用腾讯引擎时必填 | 腾讯云凭证 |
| `TENCENT_OCR_REGION` | 否 | 默认 `ap-guangzhou` |
| `OCR_ENGINE` | 否 | 初始引擎：`paddle`（默认）/ `tencent` |

凭证缺任一项 → 腾讯引擎不可用（`tencentAvailable = false`）。`OCR_ENGINE=tencent` 但凭证缺失 → 启动日志警告并降级为 `paddle`。

凭证不落盘、不进 git。

## 4. API

沿用统一返回结构 `{"code":0,"msg":"ok","data":{}}`：

- `GET /api/ocr/engine` → `data: {"engine": "paddle"|"tencent", "tencentAvailable": bool}`
- `PUT /api/ocr/engine`，body `{"engine": "paddle"|"tencent"}` → 切换引擎，返回切换后状态
  - 非法值 → 参数错误
  - 选 `tencent` 但凭证未配置 → 明确报错（msg 说明需配置环境变量）

切换即时生效，作用于后续识别请求；不持久化。

## 5. 前端（`internal/webapp/static/index.html`）

- 截图/OCR 操作区新增引擎切换控件（双态：本地 Paddle / 腾讯云）
- 页面加载时 `GET /api/ocr/engine` 初始化控件状态
- `tencentAvailable == false` 时腾讯选项禁用，提示"未配置腾讯云凭证"
- 切换时 `PUT /api/ocr/engine`，失败时还原控件并展示错误

## 6. 错误处理

- 腾讯调用失败：`AddUILog` 记录具体原因（含腾讯错误码，便于区分额度耗尽/凭证无效/网络问题），自动回退本地链，识别请求不失败
- 本地链也失败：维持现有报错行为
- SDK 调用设置 10 秒超时，避免长时间阻塞识别请求

## 7. 测试

全部离线，不调用真实腾讯 API：

1. `internal/ocr`：映射函数单测——置信度换算、Polygon→Box、空 Polygon、空结果、错误响应
2. `internal/webapp`：`OCRService` 注入 mock 腾讯客户端（以接口抽象），覆盖：
   - 腾讯成功 → `Engine == "tencent"`，结果正确
   - 腾讯失败 → 回退 Paddle 链，`Engine != "tencent"`
   - 凭证缺失 → 直接走本地链
   - `Engine == "tencent"` 时数字重识别被跳过
3. handlers：`GET/PUT /api/ocr/engine` 正常切换、非法引擎值、凭证缺失时选腾讯报错（沿用 `handlers_test.go` 风格）
4. 手工验收：配置真实凭证，对一张真实截图分别用两个引擎识别并对比结果

## 8. 实施方式

- 全部实现于 worktree `.claude/worktrees/tencent-ocr`（分支 `tencent-ocr`，基于 master `09f30d1`）
- 完成并通过 `go test ./...` 后合并回 master
