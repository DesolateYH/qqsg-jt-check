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

// defaultNotifyGroupID 是群 1：接收包含军团频道通知的完整消息。
// secondNotifyGroupID 是群 2：接收去掉军团频道通知的同一份消息。
// 两个群号都写死在代码里，页面不可编辑。
const (
	defaultNotifyGroupID int64 = 333833515
	secondNotifyGroupID  int64 = 957922968
)

// handleNotifyQQ syncs local data to the remote server, then asks it to send
// the unchanged-people message to one of the two fixed QQ groups via napcat.
func (a *App) handleNotifyQQ(c *gin.Context) {
	var req struct {
		APIKey  string `json:"api_key"`
		GroupID int64  `json:"group_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数格式错误")
		return
	}
	// 推送地址写死；群号只允许页面上那两个固定群。
	url, apiKey := fixedRemote(req.APIKey)
	groupID := req.GroupID
	skipChannelNotice := false
	switch groupID {
	case defaultNotifyGroupID:
	case secondNotifyGroupID:
		skipChannelNotice = true
	default:
		fail(c, http.StatusBadRequest, 4001, "不支持的群号")
		return
	}

	if err := a.pusher.PushTo(url, apiKey); err != nil {
		AddUILog("群消息推送中止，数据同步失败: %v", err)
		fail(c, http.StatusInternalServerError, 5010, "数据同步失败: "+err.Error())
		return
	}

	body, err := json.Marshal(gin.H{"group_id": groupID, "skip_channel_notice": skipChannelNotice})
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

	AddUILog("群消息已推送到 %s (group=%d)", url, groupID)
	ok(c, remoteResp.Data)
}
