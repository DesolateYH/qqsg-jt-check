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
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"qqsg-jt-check/internal/model"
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

	// Prefer box-based parsing when items are available; fall back to flat text.
	var records []ParsedRecord
	if len(ocrResult.Items) > 0 {
		records = ParseOCRRecordsWithBoxes(ocrResult.Items)
		records = rescoreDigitsForResult(a.ocr, img, ocrResult, records)
	}
	if len(records) == 0 {
		records = ParseOCRRecords(ocrResult.OCRText)
	}
	if len(records) == 0 {
		// Fallback to single record if parse fails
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
	var addedCount int
	for _, rec := range records {
		name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
		r, err := a.store.AddWithBatch(batchID, name, rec.Count, savePath, customTime)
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
	a.triggerPush()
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

		batchID := a.store.NewBatchID(time.Now())
		AddUILog("本次统计批次：%s", batchID)
		var last Record
		for _, row := range result.Rows {
			name := model.CleanName(strings.TrimSpace(row.Name))
			if name == "" {
				// Symbol-only player names get emptied by CleanName; keep the
				// raw text rather than silently dropping the row.
				name = strings.TrimSpace(row.Name)
			}
			if name == "" {
				continue
			}
			record, addErr := a.store.AddWithBatch(batchID, name, strings.TrimSpace(row.Number), result.ScreenshotPath, time.Time{})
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
		a.triggerPush()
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

	var records []ParsedRecord
	if len(ocrResult.Items) > 0 {
		records = ParseOCRRecordsWithBoxes(ocrResult.Items)
		records = rescoreDigitsForResult(a.ocr, img, ocrResult, records)
	}
	if len(records) == 0 {
		records = ParseOCRRecords(ocrResult.OCRText)
	}
	if len(records) == 0 {
		// If ParseOCRRecords couldn't find any "name count" pairs, fallback to basic logic
		// But still apply noise filters
		name := strings.TrimSpace(ocrResult.Name)
		count := strings.TrimSpace(ocrResult.OCRText)

		// Filter out noise even in fallback mode
		isNoise := false
		if name == "" {
			name = "unknown"
		} else if digitOnlyRe.MatchString(name) {
			isNoise = true
		} else if utf8.RuneCountInString(name) <= 1 {
			isNoise = true
		} else if punctNameRe.MatchString(name) {
			// If name is purely symbols/punctuation/noise
			isNoise = true
		}

		if !isNoise {
			records = append(records, ParsedRecord{Name: model.CleanName(name), Count: count})
		}
	}

	batchID := a.store.NewBatchID(time.Now())
	AddUILog("本次统计批次：%s", batchID)
	var last Record
	var addedCount int
	for _, rec := range records {
		name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
		r, err := a.store.AddWithBatch(batchID, name, rec.Count, path, time.Time{})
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
	a.triggerPush()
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
	a.triggerPush()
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
	a.triggerPush()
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
	a.triggerPush()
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
	a.triggerPush()
}

func (a *App) handleClearBatch(c *gin.Context) {
	var req struct {
		BatchID string `json:"batch_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	req.BatchID = strings.TrimSpace(req.BatchID)
	if req.BatchID == "" {
		fail(c, http.StatusBadRequest, 4002, "批次号不能为空")
		return
	}
	deleted, err := a.store.DeleteByBatchID(req.BatchID)
	if err != nil {
		fail(c, http.StatusInternalServerError, 5006, "清空批次数据失败")
		return
	}
	AddUILog("已清空批次 %s，共删除 %d 条记录", req.BatchID, deleted)
	ok(c, gin.H{"deleted": deleted, "batch": req.BatchID})
	a.triggerPush()
}

func (a *App) handleBatchCounts(c *gin.Context) {
	ok(c, gin.H{"items": a.store.DistinctBatchIDs()})
}

type galleryImage struct {
	Name string `json:"name"`
	Path string `json:"path"` // relative: "screenshots/xxx.png" or "uploads/xxx.png"
	Time string `json:"time"` // RFC3339
}

func (a *App) handleGallery(c *gin.Context) {
	baseDir := filepath.Dir(filepath.Dir(a.dataPath)) // project root (parent of data/)
	groups := make(map[string][]galleryImage)

	// Scan project root for YYYYMMDD.png files
	entries, err := os.ReadDir(baseDir)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() || !isImageFile(e.Name()) {
				continue
			}
			name := e.Name()
			base := strings.TrimSuffix(name, filepath.Ext(name))
			// Match YYYYMMDD format
			if len(base) == 8 {
				if t, err := time.Parse("20060102", base); err == nil {
					date := t.Format("2006-01-02")
					groups[date] = append(groups[date], galleryImage{
						Name: name,
						Path: "root/" + name,
						Time: t.Format(time.RFC3339),
					})
					continue
				}
			}
		}
	}

	// Also scan data/screenshots/ and data/uploads/
	dataDir := filepath.Dir(a.dataPath)
	scanDir := func(dir, prefix string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if e.IsDir() || !isImageFile(e.Name()) {
				continue
			}
			name := e.Name()
			var date string
			var ts time.Time
			base := strings.TrimSuffix(name, filepath.Ext(name))

			// Try YYYYMMDD prefix
			if len(base) >= 8 {
				if t, err := time.Parse("20060102", base[:8]); err == nil {
					date = t.Format("2006-01-02")
					ts = t
				}
			}
			// Try UnixNano
			if date == "" {
				if nano, err := strconv.ParseInt(base, 10, 64); err == nil && nano > 1e18 {
					ts = time.Unix(0, nano)
					date = ts.Format("2006-01-02")
				}
			}
			// Fallback to file mod time
			if date == "" {
				if info, err := e.Info(); err == nil {
					ts = info.ModTime()
					date = ts.Format("2006-01-02")
				}
			}
			if date == "" {
				continue
			}
			groups[date] = append(groups[date], galleryImage{
				Name: name,
				Path: prefix + name,
				Time: ts.Format(time.RFC3339),
			})
		}
	}
	scanDir(filepath.Join(dataDir, "screenshots"), "screenshots/")
	scanDir(filepath.Join(dataDir, "uploads"), "uploads/")

	// Sort dates descending
	dates := make([]string, 0, len(groups))
	for d := range groups {
		dates = append(dates, d)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(dates)))

	// Sort images within each date descending by time
	for _, imgs := range groups {
		sort.Slice(imgs, func(i, j int) bool {
			return imgs[i].Time > imgs[j].Time
		})
	}

	ok(c, gin.H{"dates": dates, "images": groups})
}

func (a *App) handleServeImage(c *gin.Context) {
	relPath := c.Query("path")
	if relPath == "" {
		fail(c, http.StatusBadRequest, 4001, "path参数不能为空")
		return
	}

	// Determine base directory based on prefix
	var absPath string
	baseDir := filepath.Dir(filepath.Dir(a.dataPath)) // project root
	dataDir := filepath.Dir(a.dataPath)

	switch {
	case strings.HasPrefix(relPath, "root/"):
		absPath = filepath.Join(baseDir, filepath.FromSlash(strings.TrimPrefix(relPath, "root/")))
	case strings.HasPrefix(relPath, "screenshots/"):
		absPath = filepath.Join(dataDir, filepath.FromSlash(relPath))
	case strings.HasPrefix(relPath, "uploads/"):
		absPath = filepath.Join(dataDir, filepath.FromSlash(relPath))
	default:
		fail(c, http.StatusForbidden, 4003, "不允许访问该路径")
		return
	}

	// Prevent path traversal
	absPath = filepath.Clean(absPath)
	allowedRoots := []string{
		filepath.Clean(baseDir) + string(filepath.Separator),
		filepath.Clean(dataDir) + string(filepath.Separator),
	}
	allowed := false
	for _, root := range allowedRoots {
		if strings.HasPrefix(absPath, root) {
			allowed = true
			break
		}
	}
	if !allowed {
		fail(c, http.StatusForbidden, 4003, "不允许访问该路径")
		return
	}

	c.File(absPath)
}

type deleteImagesReq struct {
	Paths []string `json:"paths"`
}

// resolveGalleryImage maps a gallery-relative path (root/xxx.png,
// screenshots/xxx.png, uploads/xxx.png) to an absolute file path.
// Only image files that are direct children of the allowed directories
// are accepted, so traversal like "screenshots/../records.json" is rejected.
func (a *App) resolveGalleryImage(relPath string) (string, bool) {
	baseDir := filepath.Dir(filepath.Dir(a.dataPath))
	dataDir := filepath.Dir(a.dataPath)

	var dir, name string
	switch {
	case strings.HasPrefix(relPath, "root/"):
		dir, name = baseDir, strings.TrimPrefix(relPath, "root/")
	case strings.HasPrefix(relPath, "screenshots/"):
		dir, name = filepath.Join(dataDir, "screenshots"), strings.TrimPrefix(relPath, "screenshots/")
	case strings.HasPrefix(relPath, "uploads/"):
		dir, name = filepath.Join(dataDir, "uploads"), strings.TrimPrefix(relPath, "uploads/")
	default:
		return "", false
	}
	if name == "" || !isImageFile(name) {
		return "", false
	}
	absPath := filepath.Clean(filepath.Join(dir, filepath.FromSlash(name)))
	if filepath.Dir(absPath) != filepath.Clean(dir) {
		return "", false
	}
	return absPath, true
}

func (a *App) handleDeleteImages(c *gin.Context) {
	var req deleteImagesReq
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Paths) == 0 {
		fail(c, http.StatusBadRequest, 4001, "paths不能为空")
		return
	}
	deleted := 0
	failed := make([]gin.H, 0)
	for _, p := range req.Paths {
		absPath, valid := a.resolveGalleryImage(p)
		if !valid {
			failed = append(failed, gin.H{"path": p, "reason": "非法路径"})
			continue
		}
		if err := os.Remove(absPath); err != nil {
			reason := "删除失败"
			if os.IsNotExist(err) {
				reason = "文件不存在"
			}
			failed = append(failed, gin.H{"path": p, "reason": reason})
			continue
		}
		deleted++
	}
	AddUILog("删除截图：成功 %d 张，失败 %d 张", deleted, len(failed))
	ok(c, gin.H{"deleted": deleted, "failed": failed})
}

func (a *App) handleOpenImageDir(c *gin.Context) {
	baseDir := filepath.Dir(filepath.Dir(a.dataPath))
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", baseDir)
	case "darwin":
		cmd = exec.Command("open", baseDir)
	default:
		cmd = exec.Command("xdg-open", baseDir)
	}
	if err := cmd.Start(); err != nil {
		fail(c, http.StatusInternalServerError, 5010, "打开目录失败: "+err.Error())
		return
	}
	ok(c, gin.H{"opened": baseDir})
}

func isImageFile(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" || ext == ".webp" || ext == ".bmp"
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
	a.triggerPush()
}
