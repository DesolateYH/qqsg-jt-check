package webapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// 手动推送/群消息推送固定使用的 remote 服务（deploy/deploy-server.sh 部署，API_KEY 为空）。
// 地址写死在代码里，页面不可编辑；用 var 是为了测试里能替换成本地 httptest 地址。
var (
	defaultRemoteURL    = "http://example.com:1234"
	defaultRemoteAPIKey = ""
)

// fixedRemote 返回写死的推送地址。运行时只允许提供 API Key，地址本身不可配置。
func fixedRemote(apiKey string) (string, string) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		apiKey = defaultRemoteAPIKey
	}
	return defaultRemoteURL, apiKey
}

type Pusher struct {
	remoteURL string
	apiKey    string
	store     *Store
	client    *http.Client
	enabled   bool
}

func NewPusher(remoteURL, apiKey string, store *Store) *Pusher {
	enabled := strings.TrimSpace(remoteURL) != ""
	return &Pusher{
		remoteURL: strings.TrimRight(remoteURL, "/"),
		apiKey:    apiKey,
		store:     store,
		client:    &http.Client{Timeout: 30 * time.Second},
		enabled:   enabled,
	}
}

func (p *Pusher) Push() error {
	if !p.enabled {
		return nil
	}
	return p.PushTo(p.remoteURL, p.apiKey)
}

func (p *Pusher) PushTo(remoteURL, apiKey string) error {
	remoteURL = strings.TrimRight(strings.TrimSpace(remoteURL), "/")
	if remoteURL == "" {
		return fmt.Errorf("推送地址不能为空")
	}
	data := p.store.ExportPersistedData()
	body, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("marshal data: %w", err)
	}
	req, err := http.NewRequest("POST", remoteURL+"/api/push", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("X-API-Key", apiKey)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return fmt.Errorf("push failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("push failed: status %d", resp.StatusCode)
	}
	return nil
}
