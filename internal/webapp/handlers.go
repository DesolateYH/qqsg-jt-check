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

	added, last, health, err := a.recognizeAndStoreWithHealth(img, savePath, customTime)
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
		"health":   health,
	})
	a.triggerPush()
}

// ocrResponse is a freshly stored Record plus a browser-fetchable URL for the
// screenshot it came from, so the UI can show a preview right after recognise.
type ocrResponse struct {
	Record
	ImageURL string             `json:"image_url,omitempty"`
	Health   *BatchHealthReport `json:"health,omitempty"`
}

// imageURLFor maps a stored screenshot path to the "screenshots/…", "uploads/…"
// or "root/…" form that GET /api/image accepts. The screenshot service stores
// absolute paths, which that endpoint rejects. Returns "" when the file lies
// outside the served directories.
func (a *App) imageURLFor(stored string) string {
	if stored == "" {
		return ""
	}
	baseDir := filepath.Dir(filepath.Dir(a.dataPath))
	dataDir := filepath.Dir(a.dataPath)
	abs := stored
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(baseDir, filepath.FromSlash(abs))
	}
	abs = filepath.Clean(abs)

	if rel, err := filepath.Rel(dataDir, abs); err == nil {
		slashRel := filepath.ToSlash(rel)
		if strings.HasPrefix(slashRel, "screenshots/") || strings.HasPrefix(slashRel, "uploads/") {
			return slashRel
		}
	}
	if rel, err := filepath.Rel(baseDir, abs); err == nil && !strings.HasPrefix(filepath.ToSlash(rel), "../") {
		return "root/" + filepath.ToSlash(rel)
	}
	return ""
}

func (a *App) handleOCR(c *gin.Context) {
	AddUILog("开始执行截图并识别")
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
		pb1, err := a.prepareRecognition(result.Image, result.ScreenshotPath)
		if err != nil {
			log.Printf("legacy ocr failed: %v", err)
			AddUILog("OCR失败：%v", err)
			fail(c, http.StatusBadGateway, 5002, "OCR识别失败")
			return
		}
		winner := pb1
		if a.templateStore() != nil && a.templateStore().HasTemplate() && shouldRetryCapture(pb1.health) {
			AddUILog("检测到疑似截图/识别异常（命中 %d/%d，模板外 %d，漏扫 %d，重复去重 %d，断层 %d），正在自动重新滚动截图 1 次...",
				pb1.health.MatchedCount, pb1.health.TemplateTotal,
				len(pb1.health.OutOfTemplate), len(pb1.health.MissingMembers),
				len(pb1.health.DuplicatesRemoved), pb1.health.RowGaps)
			result2, err2 := legacyFn()
			if err2 == nil && result2.Image != nil {
				if pb2, perr2 := a.prepareRecognition(result2.Image, result2.ScreenshotPath); perr2 == nil {
					if isBetterCandidate(pb2.health, pb1.health) {
						winner = pb2
						AddUILog("自动重截择优：采用第 2 次截图（命中 %d/%d > 第 1 次 %d/%d）",
							pb2.health.MatchedCount, pb2.health.TemplateTotal,
							pb1.health.MatchedCount, pb1.health.TemplateTotal)
					} else {
						AddUILog("自动重截择优：保留第 1 次截图（命中 %d/%d vs 第 2 次 %d/%d）",
							pb1.health.MatchedCount, pb1.health.TemplateTotal,
							pb2.health.MatchedCount, pb2.health.TemplateTotal)
					}
					winner.health.RetriedCapture = true
				}
			} else if err2 != nil {
				AddUILog("自动重截失败：%v，保留第 1 次结果", err2)
			}
		}
		added, last, health, err := a.commitPreparedBatch(winner, time.Time{})
		if err != nil {
			log.Printf("legacy commit failed: %v", err)
			AddUILog("OCR保存失败：%v", err)
			fail(c, http.StatusBadGateway, 5002, "OCR识别失败")
			return
		}
		if added == 0 {
			AddUILog("识别未产出有效记录")
			fail(c, http.StatusBadGateway, 5002, "OCR识别未返回有效数据")
			return
		}
		AddUILog("识别完成：新增 %d 条记录", added)
		ok(c, ocrResponse{Record: last, ImageURL: a.imageURLFor(last.ScreenshotPath), Health: &health})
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
	ok(c, ocrResponse{Record: last, ImageURL: a.imageURLFor(last.ScreenshotPath)})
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
	old, found := a.store.Get(id)
	newName := strings.TrimSpace(req.Name)

	// Conservative auto-reflow: judged against the pre-edit roster, only for
	// name-only edits, and only when the capture carries an engine raw_name.
	var rawName string
	autoApplied := false
	if found {
		nameChanged := newName != "" && newName != old.Name
		welfareChanged := req.OCRText != "" && req.OCRText != old.OCRText
		countChanged := req.Count >= 0 && req.Count != old.Count
		if nameChanged && !welfareChanged && !countChanged {
			rawName = captureRawName(a.dataPath, old.BatchID, id)
			oldNorm := normalizeName(old.Name)
			// Exclude the record's own current name: the misread raw_name has
			// itself already been stored as a member (it is this very record),
			// so counting it as "another member" would block all learning.
			memberNorm := func(norm string) bool {
				return norm != oldNorm && a.store.HasNormalizedMember(norm)
			}
			autoApplied = shouldAutoReflow(rawName, newName, memberNorm)
		}
	}

	record, err := a.store.Update(id, newName, req.OCRText, req.Count)
	if err != nil {
		fail(c, http.StatusNotFound, 4041, "记录不存在")
		return
	}
	if autoApplied {
		if err := a.store.AddAlias(rawName, newName, "manual_correction"); err != nil {
			log.Printf("auto reflow alias failed: %v", err)
		}
		AddUILog("自动回灌别名：%q → %q（来源 manual_correction）", rawName, newName)
	}
	if found {
		a.journalUpdate(id, old, newName, req, autoApplied)
	}
	ok(c, record)
	a.triggerPush()
}

// journalUpdate records the field-level before→after of one edit. Each field is
// logged only when it actually changed. Writes are best-effort: failures are
// logged and never affect the response. autoApplied flags the name correction
// that was also learned as an alias by the conservative reflow path.
func (a *App) journalUpdate(id string, old Record, newName string, req updateReq, autoApplied bool) {
	rawName := captureRawName(a.dataPath, old.BatchID, id)
	logCorrection := func(c correction) {
		if err := appendCorrection(a.dataPath, c); err != nil {
			log.Printf("append correction failed: %v", err)
		}
	}

	if newName != "" && newName != old.Name {
		logCorrection(correction{
			TS: time.Now(), BatchID: old.BatchID, RecordID: id,
			Field: "name", Before: old.Name, After: newName,
			Source: "edit", RawName: rawName, AutoApplied: autoApplied,
		})
	}
	if req.OCRText != "" && req.OCRText != old.OCRText {
		logCorrection(correction{
			TS: time.Now(), BatchID: old.BatchID, RecordID: id,
			Field: "ocr_text", Before: old.OCRText, After: req.OCRText,
			Source: "edit", RawName: rawName,
		})
	}
	if req.Count >= 0 && req.Count != old.Count {
		logCorrection(correction{
			TS: time.Now(), BatchID: old.BatchID, RecordID: id,
			Field: "count", Before: strconv.Itoa(old.Count), After: strconv.Itoa(req.Count),
			Source: "edit", RawName: rawName,
		})
	}
}

func (a *App) handleBatchDelete(c *gin.Context) {
	var req batchReq
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	// Snapshot the records before deletion so the journal can record what was
	// removed; after DeleteBatch they are gone.
	olds := make([]Record, 0, len(req.IDs))
	for _, id := range req.IDs {
		if old, found := a.store.Get(id); found {
			olds = append(olds, old)
		}
	}
	if err := a.store.DeleteBatch(req.IDs); err != nil {
		fail(c, http.StatusInternalServerError, 5004, "批量删除失败")
		return
	}
	for _, old := range olds {
		if err := appendCorrection(a.dataPath, correction{
			TS: time.Now(), BatchID: old.BatchID, RecordID: old.ID,
			Field: "row", Before: old.Name + "|" + old.OCRText, After: "",
			Source: "delete",
		}); err != nil {
			log.Printf("append correction failed: %v", err)
		}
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
	if err := appendCorrection(a.dataPath, correction{
		TS: time.Now(), Field: "all", Source: "clear_all",
	}); err != nil {
		log.Printf("append correction failed: %v", err)
	}
	AddUILog("已执行一键清空全部业务数据（基准模板已保留）")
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
	if err := appendCorrection(a.dataPath, correction{
		TS: time.Now(), BatchID: req.BatchID, Field: "batch", Before: req.BatchID,
		Source: "clear_batch",
	}); err != nil {
		log.Printf("append correction failed: %v", err)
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
	ocrText := strings.TrimSpace(req.OCRText)
	for _, c := range []correction{
		{TS: time.Now(), BatchID: record.BatchID, RecordID: record.ID, Field: "name", After: name, Source: "manual_add"},
		{TS: time.Now(), BatchID: record.BatchID, RecordID: record.ID, Field: "ocr_text", After: ocrText, Source: "manual_add"},
	} {
		if err := appendCorrection(a.dataPath, c); err != nil {
			log.Printf("append correction failed: %v", err)
		}
	}
	AddUILog("手动新增记录：%s，count=%d", record.Name, record.Count)
	ok(c, record)
	a.triggerPush()
}
