package webapp

import (
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

type updateReq struct {
	Name    string `json:"name"`
	OCRText string `json:"ocr_text"`
	Count   int    `json:"count"`
}

type batchReq struct {
	IDs []string `json:"ids"`
}

type manualAddReq struct {
	Name    string `json:"name"`
	OCRText string `json:"ocr_text"`
}

func (a *App) handleScreenshotBinary(c *gin.Context) {
	AddUILog("开始截图预览")
	_, path, buf, err := a.screenshot.Capture()
	if err != nil {
		log.Printf("capture failed: %v", err)
		AddUILog("截图失败：%v", err)
		fail(c, http.StatusInternalServerError, 5001, "截图失败，请检查系统权限")
		return
	}
	AddUILog("截图完成：%s", path)
	c.Header("X-Screenshot-Path", path)
	c.Data(http.StatusOK, "image/png", buf)
}

func (a *App) handleUploadOCR(c *gin.Context) {
	file, header, err := c.Request.FormFile("file")
	if err != nil {
		fail(c, http.StatusBadRequest, 4001, "上传文件失败")
		return
	}
	defer file.Close()

	dateStr := c.PostForm("date")
	var customTime time.Time
	if dateStr != "" {
		if t, err := time.Parse("2006-01-02", dateStr); err == nil {
			// Set time to end of day or just use the date part?
			// Usually users select a date, so let's use that date at current time or fixed time.
			// To preserve order, maybe we want to keep it simple.
			// Let's use the date provided.
			customTime = t
		}
	}

	uploadDir := filepath.Join(filepath.Dir(a.dataPath), "uploads")
	if err := os.MkdirAll(uploadDir, 0755); err != nil {
		fail(c, http.StatusInternalServerError, 5002, "创建上传目录失败")
		return
	}
	filename := fmt.Sprintf("%d%s", time.Now().UnixNano(), filepath.Ext(header.Filename))
	savePath := filepath.Join(uploadDir, filename)

	out, err := os.Create(savePath)
	if err != nil {
		fail(c, http.StatusInternalServerError, 5003, "保存文件失败")
		return
	}
	defer out.Close()

	if _, err := io.Copy(out, file); err != nil {
		fail(c, http.StatusInternalServerError, 5004, "写入文件失败")
		return
	}

	// Re-open for OCR
	imgFile, err := os.Open(savePath)
	if err != nil {
		fail(c, http.StatusInternalServerError, 5005, "读取文件失败")
		return
	}
	defer imgFile.Close()

	img, _, err := image.Decode(imgFile)
	if err != nil {
		// Try to just decode config first or handle error?
		// image.Decode requires registered formats.
		// We need to import image/jpeg and image/png in main or here.
		// Assuming they are imported in screenshot.go or similar.
		// Let's assume standard formats.
		// But wait, image package needs side-effect imports.
		// If not present, this will fail.
		// Let's rely on ocr service if it takes a path or image.
		// The interface `Recognize(img image.Image)` requires an image object.
		// So I must decode it.
		// I need to add imports for image/jpeg and image/png.
		fail(c, http.StatusBadRequest, 4006, "无法识别图片格式")
		return
	}

	// Crop header (timestamp)
	// According to main.go, headerH is 40 pixels.
	// We crop the top 40 pixels to remove the timestamp.
	bounds := img.Bounds()
	if bounds.Dy() > 40 {
		if interfaceImg, ok := img.(interface {
			SubImage(r image.Rectangle) image.Image
		}); ok {
			img = interfaceImg.SubImage(image.Rect(bounds.Min.X, bounds.Min.Y+40, bounds.Max.X, bounds.Max.Y))
		}
	}

	ocrResult, err := a.ocr.Recognize(img)
	if err != nil {
		AddUILog("OCR识别失败：%v", err)
		fail(c, http.StatusBadGateway, 5007, "OCR识别失败")
		return
	}

	// Parse records
	records := ParseOCRRecords(ocrResult.OCRText)
	if len(records) == 0 {
		// Fallback to single record if parse fails
		name := strings.TrimSpace(ocrResult.Name)
		if name == "" {
			name = "unknown"
		}
		records = append(records, ParsedRecord{Name: name, Count: ocrResult.OCRText})
	}

	var last Record
	var addedCount int
	for _, rec := range records {
		r, err := a.store.Add(rec.Name, rec.Count, savePath, customTime)
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		addedCount++
	}

	if addedCount == 0 {
		fail(c, http.StatusInternalServerError, 5008, "保存记录失败")
		return
	}

	AddUILog("上传识别完成：新增 %d 条记录", addedCount)
	// Return the last record or a summary
	ok(c, gin.H{
		"name":     last.Name,
		"count":    last.Count, // This is batch count, not value
		"added":    addedCount,
		"path":     savePath,
		"ocr_text": last.OCRText,
	})
}

func (a *App) handleOCR(c *gin.Context) {
	AddUILog("开始执行截图并识别")
	if legacyFn := getLegacyCaptureFunc(); legacyFn != nil {
		AddUILog("使用旧版流程：模板识别 + 左键触发 + 滚动长截图")
		result, err := legacyFn()
		if err != nil {
			log.Printf("legacy ocr failed: %v", err)
			AddUILog("旧版流程失败：%v", err)
			fail(c, http.StatusBadGateway, 5002, "OCR识别失败，请确认OCR服务与模板界面状态")
			return
		}
		if len(result.Rows) == 0 {
			AddUILog("旧版流程未返回有效行")
			fail(c, http.StatusBadGateway, 5002, "OCR识别未返回有效行数据")
			return
		}

		var last Record
		for _, row := range result.Rows {
			name := strings.TrimSpace(row.Name)
			if name == "" {
				continue
			}
			record, addErr := a.store.Add(name, strings.TrimSpace(row.Number), result.ScreenshotPath, time.Time{})
			if addErr != nil {
				log.Printf("save legacy record failed: %v", addErr)
				AddUILog("保存识别记录失败：%v", addErr)
				fail(c, http.StatusInternalServerError, 5003, "保存识别记录失败")
				return
			}
			last = record
		}
		if last.ID == "" {
			AddUILog("旧版流程无有效姓名")
			fail(c, http.StatusBadGateway, 5002, "OCR识别未返回有效姓名")
			return
		}
		AddUILog("识别完成：新增 %d 行，最后记录 %s，count=%d", len(result.Rows), last.Name, last.Count)
		ok(c, gin.H{
			"name":  last.Name,
			"count": last.Count,
			"added": len(result.Rows),
			"path":  result.ScreenshotPath,
		})
		return
	}

	img, path, _, err := a.screenshot.Capture()
	if err != nil {
		log.Printf("capture failed: %v", err)
		AddUILog("截图失败：%v", err)
		fail(c, http.StatusInternalServerError, 5001, "截图失败，请检查系统权限")
		return
	}
	ocrResult, err := a.ocr.Recognize(img)
	if err != nil {
		log.Printf("ocr failed: %v", err)
		AddUILog("OCR失败：%v", err)
		fail(c, http.StatusBadGateway, 5002, "OCR识别失败，请确认已安装Tesseract和语言包")
		return
	}

	records := ParseOCRRecords(ocrResult.OCRText)
	if len(records) == 0 {
		name := strings.TrimSpace(ocrResult.Name)
		if name == "" {
			name = "unknown"
		}
		records = append(records, ParsedRecord{Name: name, Count: ocrResult.OCRText})
	}

	var last Record
	var addedCount int
	for _, rec := range records {
		r, err := a.store.Add(rec.Name, rec.Count, path, time.Time{})
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		addedCount++
	}

	if addedCount == 0 {
		fail(c, http.StatusInternalServerError, 5003, "保存记录失败")
		return
	}

	AddUILog("识别完成：新增 %d 条记录", addedCount)
	ok(c, last)
}

func (a *App) handleLogs(c *gin.Context) {
	limit := parseInt(c, "limit", 100)
	ok(c, gin.H{"items": GetUILogs(limit)})
}

func (a *App) handleList(c *gin.Context) {
	query := ListQuery{
		Page:         parseInt(c, "page", 1),
		PageSize:     parseInt(c, "page_size", 0),
		SortBy:       c.DefaultQuery("sort_by", "count"),
		Order:        c.DefaultQuery("order", "desc"),
		Name:         strings.TrimSpace(c.Query("name")),
		Fuzzy:        strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true",
		UnchangedDay: parseInt(c, "unchanged_days", 0),
	}
	ok(c, a.store.List(query))
}

func (a *App) handlePeople(c *gin.Context) {
	query := ListQuery{
		SortBy:       c.DefaultQuery("sort_by", "last_updated"),
		Order:        c.DefaultQuery("order", "desc"),
		Name:         strings.TrimSpace(c.Query("name")),
		Fuzzy:        strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true",
		UnchangedDay: parseInt(c, "unchanged_days", 0),
	}
	ok(c, a.store.ListPeople(query))
}

func (a *App) handleAliases(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	fuzzy := strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true"
	limit := parseInt(c, "limit", 100)
	all := a.store.ListAliases(name, fuzzy, 0)
	items := all
	if limit > 0 && len(items) > limit {
		items = items[:limit]
	}
	ok(c, gin.H{
		"total": len(all),
		"items": items,
	})
}

func (a *App) handleMergeAudits(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	decision := strings.TrimSpace(c.Query("decision"))
	fuzzy := strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true"
	limit := parseInt(c, "limit", 100)
	ok(c, gin.H{
		"items": a.store.ListMergeAudits(name, decision, fuzzy, limit),
	})
}

func (a *App) handlePersonBatches(c *gin.Context) {
	name := strings.TrimSpace(c.Param("name"))
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "name不能为空")
		return
	}
	fuzzy := strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true"
	ok(c, a.store.ListPersonBatches(name, fuzzy))
}

func (a *App) handleTimeline(c *gin.Context) {
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "name不能为空")
		return
	}
	fuzzy := strings.ToLower(c.DefaultQuery("fuzzy", "false")) == "true"
	ok(c, a.store.Timeline(name, fuzzy))
}

func (a *App) handleUpdate(c *gin.Context) {
	id := c.Param("id")
	var req updateReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	if req.Count < 0 {
		fail(c, http.StatusBadRequest, 4002, "count不能小于0")
		return
	}
	record, err := a.store.Update(id, strings.TrimSpace(req.Name), req.OCRText, req.Count)
	if err != nil {
		fail(c, http.StatusNotFound, 4041, "记录不存在")
		return
	}
	ok(c, record)
}

func (a *App) handleBatchDelete(c *gin.Context) {
	var req batchReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	if err := a.store.DeleteBatch(req.IDs); err != nil {
		fail(c, http.StatusInternalServerError, 5004, "批量删除失败")
		return
	}
	ok(c, gin.H{"deleted": len(req.IDs)})
}

func (a *App) handleBatchReset(c *gin.Context) {
	var req batchReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	if err := a.store.ResetCount(req.IDs); err != nil {
		fail(c, http.StatusInternalServerError, 5005, "批量重置失败")
		return
	}
	ok(c, gin.H{"reset": len(req.IDs)})
}

func (a *App) handleBatchExport(c *gin.Context) {
	var req batchReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	csvContent := a.store.ExportCSV(req.IDs)
	ok(c, gin.H{"csv": csvContent})
}

func (a *App) handleClearAll(c *gin.Context) {
	if err := a.store.ClearAll(); err != nil {
		fail(c, http.StatusInternalServerError, 5006, "清空数据失败")
		return
	}
	AddUILog("已执行一键清空全部数据")
	ok(c, gin.H{"cleared": true})
}

func (a *App) handleManualAdd(c *gin.Context) {
	var req manualAddReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "name不能为空")
		return
	}
	record, err := a.store.Add(name, strings.TrimSpace(req.OCRText), "", time.Time{})
	if err != nil {
		fail(c, http.StatusInternalServerError, 5003, "保存识别记录失败")
		return
	}
	AddUILog("手动新增记录：%s，count=%d", record.Name, record.Count)
	ok(c, record)
}
