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
	ok(c, gin.H{"engine": sw.Engine(), "tencentAvailable": sw.TencentAvailable()})
}
