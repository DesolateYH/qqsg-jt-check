package webapp

import (
	"embed"
	"image"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gin-gonic/gin"
)

//go:embed static/*
var staticFiles embed.FS

type App struct {
	store      *Store
	ocr        OCRRecognizer
	screenshot ScreenshotCapturer
	dataPath   string
	pusher     *Pusher
	pushCh     chan struct{}
	settings   *SettingsStore
	template   *TemplateStore
}

func (a *App) templateStore() *TemplateStore {
	if a == nil {
		return nil
	}
	return a.template
}

type OCRRecognizer interface {
	Recognize(img image.Image) (OCRResult, error)
}

type ScreenshotCapturer interface {
	Capture() (image.Image, string, []byte, error)
}

func Run() error {
	baseDir, err := os.Getwd()
	if err != nil {
		return err
	}
	dataPath := filepath.Join(baseDir, "data", "records.json")
	imageDir := filepath.Join(baseDir, "data", "screenshots")

	store := NewStore(dataPath)
	settings := NewSettingsStore(filepath.Join(baseDir, "data", "settings.json"))
	tplStore := NewTemplateStore(dataPath)
	if err := tplStore.Load(); err != nil {
		AddUILog("读取基准模板失败：%v", err)
	}
	app := &App{
		store:      store,
		ocr:        NewOCRService(os.Getenv("OCR_LANG")),
		screenshot: NewScreenshotService(imageDir),
		dataPath:   dataPath,
		pusher:     NewPusher(os.Getenv("REMOTE_URL"), os.Getenv("REMOTE_API_KEY"), store),
		pushCh:     make(chan struct{}, 1),
		settings:   settings,
		template:   tplStore,
	}
	if err := app.store.Load(); err != nil {
		return err
	}
	if cfg, err := settings.Load(); err != nil {
		AddUILog("读取本地配置失败：%v，按默认配置启动", err)
	} else {
		applySettings(app.ocr, cfg)
	}
	go app.watchDataFile()
	go app.pushLoop()

	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery())
	router.Use(func(c *gin.Context) {
		c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	})

	app.mountStatic(router)
	app.mountAPI(router)

	port := "8080"
	if p := strings.TrimSpace(os.Getenv("PORT")); p != "" {
		port = p
	}
	url := "http://127.0.0.1:" + port
	go openBrowser(url)
	log.Printf("server started at %s", url)
	AddUILog("服务启动：%s", url)
	return router.Run(":" + port)
}

func (a *App) mountStatic(r *gin.Engine) {
	sub, err := fs.Sub(staticFiles, "static")
	if err != nil {
		panic(err)
	}
	r.StaticFS("/assets", http.FS(sub))
	r.GET("/", func(c *gin.Context) {
		content, err := fs.ReadFile(sub, "index.html")
		if err != nil {
			c.String(http.StatusInternalServerError, "index not found")
			return
		}
		// 推送地址和 QQ 群号写死在代码里，页面只读展示，避免再次丢失或被误改。
		html := strings.ReplaceAll(string(content), "{{PUSH_URL}}", defaultRemoteURL)
		html = strings.ReplaceAll(html, "{{NOTIFY_GROUP_ID}}", strconv.FormatInt(defaultNotifyGroupID, 10))
		html = strings.ReplaceAll(html, "{{NOTIFY_SECOND_GROUP_ID}}", strconv.FormatInt(secondNotifyGroupID, 10))
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(html))
	})
}

func (a *App) mountAPI(r *gin.Engine) {
	api := r.Group("/api")
	{
		api.POST("/screenshot", a.handleScreenshotBinary)
		api.POST("/ocr", a.handleOCR)
		api.GET("/ocr/engine", a.handleGetOCREngine)
		api.PUT("/ocr/engine", a.handleSetOCREngine)
		api.GET("/ocr/config", a.handleGetOCRConfig)
		api.PUT("/ocr/config", a.handlePutOCRConfig)
		api.GET("/ocr/health", a.handleGetOCRHealth)
		api.POST("/upload", a.handleUploadOCR)
		api.GET("/template", a.handleGetTemplate)
		api.POST("/template/from-batch", a.handleTemplateFromBatch)
		api.POST("/template/members", a.handleTemplateAddMember)
		api.PUT("/template/members/:id", a.handleTemplateUpdateMember)
		api.DELETE("/template/members/:id", a.handleTemplateDeleteMember)
		api.DELETE("/template", a.handleTemplateClear)
		api.GET("/template/crop/:file", a.handleServeTemplateCrop)
		api.GET("/logs", a.handleLogs)
		api.GET("/records", a.handleList)
		api.GET("/people", a.handlePeople)
		api.GET("/people/:name/batches", a.handlePersonBatches)
		api.GET("/aliases", a.handleAliases)
		api.GET("/merge-audits", a.handleMergeAudits)
		api.GET("/records/timeline", a.handleTimeline)
		api.POST("/records/manual", a.handleManualAdd)
		api.POST("/records/clear", a.handleClearAll)
		api.POST("/records/clear-batch", a.handleClearBatch)
		api.GET("/records/batch-counts", a.handleBatchCounts)
		api.POST("/records/verify-batch", a.handleVerifyBatch)
		api.PUT("/records/:id", a.handleUpdate)
		api.DELETE("/records/batch", a.handleBatchDelete)
		api.POST("/records/batch/reset", a.handleBatchReset)
		api.POST("/records/batch/export", a.handleBatchExport)
		api.POST("/push", a.handleManualPush)
		api.POST("/notify", a.handleNotifyQQ)
		api.POST("/leaves", a.handleAddLeave)
		api.GET("/leaves", a.handleListLeaves)
		api.DELETE("/leaves", a.handleCancelLeave)
		api.GET("/gallery", a.handleGallery)
		api.GET("/image", a.handleServeImage)
		api.POST("/image/delete", a.handleDeleteImages)
		api.POST("/open-image-dir", a.handleOpenImageDir)
	}
}

func (a *App) watchDataFile() {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return
	}
	defer watcher.Close()

	dataDir := filepath.Dir(a.dataPath)
	if err := watcher.Add(dataDir); err != nil {
		return
	}

	for {
		select {
		case ev, ok := <-watcher.Events:
			if !ok {
				return
			}
			if filepath.Clean(ev.Name) == filepath.Clean(a.dataPath) {
				if ev.Has(fsnotify.Write) || ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename) {
					_ = a.store.Reload()
				}
			}
		case <-watcher.Errors:
		}
	}
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

func parseInt(c *gin.Context, key string, fallback int) int {
	val := strings.TrimSpace(c.Query(key))
	if val == "" {
		return fallback
	}
	num, err := strconv.Atoi(val)
	if err != nil || num <= 0 {
		return fallback
	}
	return num
}

func ok(c *gin.Context, data interface{}) {
	c.JSON(http.StatusOK, APIResponse{
		Code: 0,
		Msg:  "ok",
		Data: data,
	})
}

func fail(c *gin.Context, status, code int, msg string) {
	c.JSON(status, APIResponse{
		Code: code,
		Msg:  msg,
		Data: nil,
	})
}

func (a *App) handleManualPush(c *gin.Context) {
	var req struct {
		APIKey string `json:"api_key"`
	}
	_ = c.ShouldBindJSON(&req)

	// 推送地址写死在代码里，忽略客户端传来的 url。
	url, apiKey := fixedRemote(req.APIKey)
	data := a.store.ExportPersistedData()
	if err := a.pusher.PushTo(url, apiKey); err != nil {
		log.Printf("manual push to %s failed: %v", url, err)
		AddUILog("推送失败: %v", err)
		fail(c, http.StatusInternalServerError, 5010, "推送失败: "+err.Error())
		return
	}
	AddUILog("数据已推送到 %s (records=%d)", url, len(data.Records))
	ok(c, gin.H{"pushed": true, "records": len(data.Records), "aliases": len(data.Aliases)})
}

func (a *App) triggerPush() {
	select {
	case a.pushCh <- struct{}{}:
	default:
	}
}

func (a *App) pushLoop() {
	var timer *time.Timer
	for range a.pushCh {
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(3*time.Second, func() {
			if err := a.pusher.Push(); err != nil {
				log.Printf("auto push failed: %v", err)
			}
		})
	}
}
