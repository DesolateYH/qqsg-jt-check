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

	app := &App{
		store:      NewStore(dataPath),
		ocr:        NewOCRService(os.Getenv("OCR_LANG")),
		screenshot: NewScreenshotService(imageDir),
		dataPath:   dataPath,
	}
	if err := app.store.Load(); err != nil {
		return err
	}
	go app.watchDataFile()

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
		c.Data(http.StatusOK, "text/html; charset=utf-8", content)
	})
}

func (a *App) mountAPI(r *gin.Engine) {
	api := r.Group("/api")
	{
		api.POST("/screenshot", a.handleScreenshotBinary)
		api.POST("/ocr", a.handleOCR)
		api.POST("/upload", a.handleUploadOCR)
		api.GET("/logs", a.handleLogs)
		api.GET("/records", a.handleList)
		api.GET("/people", a.handlePeople)
		api.GET("/people/:name/batches", a.handlePersonBatches)
		api.GET("/aliases", a.handleAliases)
		api.GET("/merge-audits", a.handleMergeAudits)
		api.GET("/records/timeline", a.handleTimeline)
		api.POST("/records/manual", a.handleManualAdd)
		api.POST("/records/clear", a.handleClearAll)
		api.PUT("/records/:id", a.handleUpdate)
		api.DELETE("/records/batch", a.handleBatchDelete)
		api.POST("/records/batch/reset", a.handleBatchReset)
		api.POST("/records/batch/export", a.handleBatchExport)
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
