package webapp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

var notifyClient = &http.Client{Timeout: 30 * time.Second}

// handleNotifyQQ syncs local data to the remote server, then asks it to send
// the unchanged-people message to a QQ group via napcat.
func (a *App) handleNotifyQQ(c *gin.Context) {
	var req struct {
		URL     string `json:"url"`
		APIKey  string `json:"api_key"`
		GroupID int64  `json:"group_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数格式错误")
		return
	}
	url, apiKey := resolveRemote(req.URL, req.APIKey)
	if req.GroupID <= 0 {
		fail(c, http.StatusBadRequest, 4001, "群号必须为正整数")
		return
	}

	if err := a.pusher.PushTo(url, apiKey); err != nil {
		AddUILog("群消息推送中止，数据同步失败: %v", err)
		fail(c, http.StatusInternalServerError, 5010, "数据同步失败: "+err.Error())
		return
	}

	body, err := json.Marshal(gin.H{"group_id": req.GroupID})
	if err != nil {
		fail(c, http.StatusInternalServerError, 5020, "构造请求失败: "+err.Error())
		return
	}
	httpReq, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, url+"/api/notify", bytes.NewReader(body))
	if err != nil {
		fail(c, http.StatusInternalServerError, 5020, "构造请求失败: "+err.Error())
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("X-API-Key", apiKey)
	}

	resp, err := notifyClient.Do(httpReq)
	if err != nil {
		fail(c, http.StatusBadGateway, 5020, "群消息推送失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	var remoteResp struct {
		Code int             `json:"code"`
		Msg  string          `json:"msg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &remoteResp); err != nil {
		fail(c, http.StatusBadGateway, 5020, "群消息推送失败: http "+resp.Status)
		return
	}
	if resp.StatusCode != http.StatusOK || remoteResp.Code != 0 {
		fail(c, http.StatusBadGateway, 5020, "群消息推送失败: "+remoteResp.Msg)
		return
	}

	AddUILog("群消息已推送到 %s (group=%d)", url, req.GroupID)
	ok(c, remoteResp.Data)
}
