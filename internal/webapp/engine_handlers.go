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

// tencentConfigurer is satisfied by *OCRService.
type tencentConfigurer interface {
	engineSwitcher
	ConfigureTencent(secretID, secretKey, region string) (bool, error)
}

func maskSecretID(id string) string {
	if id == "" {
		return ""
	}
	r := []rune(id)
	if len(r) <= 8 {
		return "********"
	}
	return string(r[:4]) + "****" + string(r[len(r)-4:])
}

func configResponse(engine string, available bool, cfg Settings) gin.H {
	region := cfg.TencentRegion
	if region == "" {
		region = "ap-guangzhou"
	}
	return gin.H{
		"engine":           engine,
		"tencentAvailable": available,
		"configured":       cfg.TencentSecretID != "",
		"secretIdMasked":   maskSecretID(cfg.TencentSecretID),
		"region":           region,
	}
}

func (a *App) handleGetOCRConfig(c *gin.Context) {
	engine := enginePaddle
	available := false
	if sw, okAssert := a.ocr.(engineSwitcher); okAssert {
		engine = sw.Engine()
		available = sw.TencentAvailable()
	}
	cfg, err := a.settings.Load()
	if err != nil {
		fail(c, http.StatusInternalServerError, 5020, "读取配置失败: "+err.Error())
		return
	}
	ok(c, configResponse(engine, available, cfg))
}

func (a *App) handlePutOCRConfig(c *gin.Context) {
	var req struct {
		SecretID  string `json:"secret_id"`
		SecretKey string `json:"secret_key"`
		Region    string `json:"region"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数错误")
		return
	}
	cfgr, okAssert := a.ocr.(tencentConfigurer)
	if !okAssert {
		fail(c, http.StatusBadRequest, 4002, "当前OCR服务不支持配置腾讯云凭证")
		return
	}
	cfg, err := a.settings.Load()
	if err != nil {
		fail(c, http.StatusInternalServerError, 5020, "读取配置失败: "+err.Error())
		return
	}
	id := strings.TrimSpace(req.SecretID)
	key := strings.TrimSpace(req.SecretKey)
	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = "ap-guangzhou"
	}
	switch {
	case id == "" && key != "":
		fail(c, http.StatusBadRequest, 4004, "SecretId 必填")
		return
	case id != "" && key == "" && cfg.TencentSecretKey == "":
		fail(c, http.StatusBadRequest, 4005, "首次配置必须提供 SecretKey")
		return
	case id != "" && key == "":
		key = cfg.TencentSecretKey // 留空保持不变
	}
	engineReset, err := cfgr.ConfigureTencent(id, key, region)
	if err != nil {
		fail(c, http.StatusBadRequest, 4006, "凭证配置失败: "+err.Error())
		return
	}
	if id == "" {
		cfg.TencentSecretID, cfg.TencentSecretKey, cfg.TencentRegion = "", "", ""
		AddUILog("已清除腾讯云凭证")
	} else {
		cfg.TencentSecretID, cfg.TencentSecretKey, cfg.TencentRegion = id, key, region
		AddUILog("腾讯云凭证已更新")
	}
	if engineReset {
		AddUILog("腾讯云凭证已清除，识别引擎回退为本地 Paddle")
	}
	cfg.Engine = cfgr.Engine()
	if err := a.settings.Save(cfg); err != nil {
		fail(c, http.StatusInternalServerError, 5021, "保存配置失败: "+err.Error())
		return
	}
	ok(c, configResponse(cfgr.Engine(), cfgr.TencentAvailable(), cfg))
}

// applySettings restores page-configured state on startup. Errors are
// surfaced to the UI log only - the app must still come up on paddle.
func applySettings(recognizer OCRRecognizer, cfg Settings) {
	cfgr, okAssert := recognizer.(tencentConfigurer)
	if !okAssert {
		return
	}
	if cfg.TencentSecretID != "" && cfg.TencentSecretKey != "" {
		if _, err := cfgr.ConfigureTencent(cfg.TencentSecretID, cfg.TencentSecretKey, cfg.TencentRegion); err != nil {
			AddUILog("腾讯云凭证初始化失败：%v", err)
		}
	}
	if cfg.Engine != "" {
		if err := cfgr.SetEngine(cfg.Engine); err != nil {
			AddUILog("恢复引擎选择失败：%v，使用本地引擎", err)
		}
	}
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
	if a.settings != nil {
		if cfg, err := a.settings.Load(); err == nil {
			cfg.Engine = sw.Engine()
			if err := a.settings.Save(cfg); err != nil {
				AddUILog("引擎选择保存失败：%v", err)
			}
		}
	}
	ok(c, gin.H{"engine": sw.Engine(), "tencentAvailable": sw.TencentAvailable()})
}
