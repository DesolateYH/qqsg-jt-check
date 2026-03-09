package webapp

import (
	"log"
	"net/http"
	"strings"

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
			record, addErr := a.store.Add(name, strings.TrimSpace(row.Number), result.ScreenshotPath)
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

	name := strings.TrimSpace(ocrResult.Name)
	if name == "" {
		name = "unknown"
	}
	record, err := a.store.Add(name, ocrResult.OCRText, path)
	if err != nil {
		log.Printf("save record failed: %v", err)
		AddUILog("保存识别记录失败：%v", err)
		fail(c, http.StatusInternalServerError, 5003, "保存识别记录失败")
		return
	}
	AddUILog("识别完成：%s，count=%d", record.Name, record.Count)
	ok(c, record)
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
	record, err := a.store.Add(name, strings.TrimSpace(req.OCRText), "")
	if err != nil {
		fail(c, http.StatusInternalServerError, 5003, "保存识别记录失败")
		return
	}
	AddUILog("手动新增记录：%s，count=%d", record.Name, record.Count)
	ok(c, record)
}
