# OCR 准确率提升 — 后续待办

本轮（2026-04-19）改动覆盖：PaddleOCR PP-OCRv4→v5 升级、bounding boxes 透传到 Go 端并按坐标聚类配对 name/count、数字列低置信度重识别、历史名册模糊匹配（阈值 0.85）、多通道 detection 并集。代码已落地并通过现有 22 个单元测试。

---

## 不做这些会发生什么？

**简答：不会影响现在正常的截图识别流程。**

- Go 端所有改动都是**向后兼容**的：`OCRResult.Items` 新字段用 `omitempty`，不影响任何已持久化的 JSON。
- 新的 box 解析路径（`ParseOCRRecordsWithBoxes`）只在 `Items` 非空时走；否则回退到原先的纯文本 `ParseOCRRecords`。当前 Python 服务本来就返回 box，所以 Items 会是空的时候极少。
- 数字列重识别（`rescoreDigits`）只对 `CountConfidence < 0.9` 的行发 `/ocr/digits` 请求；如果 Python 服务没这个端点（还没重启更新），HTTP 返回 404 或超时 → 代码走 `continue` 保留原值，不中断流程。
- `MatchKnownName` 完全本地查询历史 `records.json`，不依赖外部服务。

**唯一的风险点：Python 服务被重启但 PaddleOCR 没升级。**
`ocr_server.py` 已经把 `ocr_version` 改成 `PP-OCRv5`。如果当前环境里 `paddleocr < 3.0`，服务启动时可能报错（v5 是 3.x 才支持的版本号）。

因此：
- 要么**不要重启 Python 服务**（继续用现在运行中的 v4 进程）——Go 端改动可以独立生效，多通道 detection / 数字重跑 / v5 模型这几项暂时不起作用，其它功能正常
- 要么**同时完成下面的 Step 1（pip 升级）再重启**

---

## 待办清单（按优先级从高到低）

### 【必做，阻塞后续所有 Python 侧改进】Step 1 — PaddleOCR 升级

在 `paddle_env` conda 环境里执行：

```bash
pip install -U "paddleocr>=3.0.0" "paddlepaddle>=3.0.0"
```

升级完关掉当前 Python 服务窗口，重新运行 `start_ocr.bat`。

**回滚路径**：如果升级失败或 v5 反而变差，把 `python_service/ocr_server.py:26` 里的 `'PP-OCRv5'` 改回 `'PP-OCRv4'`，`requirements.txt` 的版本 pin 也可以去掉，重启服务即可。

---

### 【高性价比，强烈推荐】Step 2 — 建立真值基线

挑 2-3 张有代表性的截图（建议 `20260415.png` / `20260417.png` / `20260418.png`），人工整理出正确的 `Name,Count` 列表，保存为：

```
tests/ocr_truth/20260415.csv
tests/ocr_truth/20260417.csv
tests/ocr_truth/20260418.csv
```

CSV 格式（第一行可有可无 header）：

```csv
Name,Count
妙手回春大仙术,40
《嫣然,40
坠洛王者,40
...
```

注意事项：
- 文件名必须和仓库根的 PNG 文件名对应（`tests/ocr_truth/20260418.csv` ↔ `20260418.png`）
- Name 写你认为**正确**的名字（如果你确定原图里是"壹婴个怪"而不是 OCR 识别出的"壹亿个怪"，就写"壹婴个怪"）
- 整理 1 张截图大约 10-15 分钟

---

### 【做完 Step 1+2 之后】Step 3 — 跑基线，记下数字

```bash
go test ./internal/webapp -run TestOCRAccuracy -v
```

输出会打印四个指标：

| 指标 | 含义 | 目标 |
|---|---|---|
| `name_exact_rate` | 名字完全一致的比例 | 相对当前基线 +10pp |
| `name_norm_rate` | 规范化后相同的比例 | 同上 |
| `count_exact_rate` | 数字一致的比例 | ≥ 0.98 |
| `row_recall` | 真值行被 OCR 召回的比例 | ≥ 0.98 |

把第一次跑出来的数字记下来（贴到这个 md 底部），之后每调一次参数再跑就能看到变化。

---

### 【跑完基线后如果效果不理想】Step 4 — 阈值/参数微调

根据基线结果决定：

- 如果 `count_exact_rate` 仍 < 0.98：说明数字列重识别不够激进。把 `internal/webapp/name_match.go` 里的 `digitRescoreConfidenceBelow` 从 0.90 提到 0.95（更多行触发重跑）。
- 如果名字里出现不同玩家被合并：说明名册匹配阈值太松。把 `internal/webapp/name_match.go:12` 的 `rosterMatchThreshold = 0.85` 调到 0.88 或 0.90。
- 如果 `row_recall` 仍 < 0.95：多通道 detection 不够。可以在 `python_service/ocr_server.py` 的 `perform_ocr` 里追加第三个通道（比如 OpenCV 的 CLAHE 增强版本），调用 `_merge_items` 再合并一次。

---

### 【可选，长期最大收益】Step 5 — 收集数据做模型微调

如果 Step 3 指标稳定后仍有 5%-10% 名字错（因为 PP-OCRv5 对这个特定游戏字体不够熟悉），考虑微调 PaddleOCR 识别头：

1. 在 `internal/webapp/handlers.go` 的 OCR 调用后面，把每个 box 的 crop + 识别文本 + 置信度存到 `data/ocr_samples/` （低置信度优先）
2. 每 50-100 张样本人工校对一次
3. 攒到 300-500 条后用 `PaddleOCR` 的训练脚本 fine-tune 一个 `rec` 模型
4. 把训练好的模型路径填进 `python_service/ocr_server.py:17-18` 注释位置的 `rec_model_dir`

这部分不在本轮代码里，等 Step 3 结果出来后再决定是否值得投入。

---

## 基线记录区（做完 Step 3 后填）

### 基线 A：升级到 PP-OCRv5 之后（Step 1 完成，其它改动生效）

- 测试时间：____
- `20260418.png`：name_exact=____, name_norm=____, count_exact=____, row_recall=____
- `20260417.png`：name_exact=____, name_norm=____, count_exact=____, row_recall=____

### 基线 B：CleanName + 自动 alias rekey 上线后 (2026-04-26)

- 改了什么：新增 `model.CleanName`，`NormalizeName` 内部接入；`ParseOCRRecords*`
  入库前清洗；`handlers.go` 两处 fallback 也清洗；`Store.Load` 自动 rekey alias
  并修正 `Reload()` 的 `s.aliases` 累积；`internal/model` 3/3 PASS，
  `internal/webapp` 24 PASS / 1 SKIP（TestOCRAccuracy）
- 测试时间：2026-04-26
- TestOCRAccuracy：skipped — Python OCR service not reachable on 127.0.0.1:8000
  （truth CSVs 尚未创建，且 OCR 服务未运行）。
  若要建立可量化基线，需先完成 Step 1（PaddleOCR 升级并启动服务），
  再按 Step 2 在 `tests/ocr_truth/` 下放置 CSV 真值文件，然后重跑：
  `go test ./internal/webapp/ -run TestOCRAccuracy -v`
