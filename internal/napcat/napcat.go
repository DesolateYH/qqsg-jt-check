// Package napcat is a minimal OneBot11 HTTP client for sending group messages
// via a napcat server.
package napcat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Segment is one OneBot11 message segment.
type Segment struct {
	Type string         `json:"type"`
	Data map[string]any `json:"data"`
}

// TextSegment builds a plain text segment.
func TextSegment(text string) Segment {
	return Segment{Type: "text", Data: map[string]any{"text": text}}
}

// Client sends messages to QQ groups through napcat's OneBot11 HTTP API.
type Client struct {
	baseURL    string
	token      string
	http       *http.Client
	maxRetries int
	backoff    time.Duration
}

// New returns a client for baseURL with the given access token and timeout.
func New(baseURL, token string, timeout time.Duration) *Client {
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		http:       &http.Client{Timeout: timeout},
		maxRetries: 3,
		backoff:    500 * time.Millisecond,
	}
}

type sendGroupMsgReq struct {
	GroupID int64     `json:"group_id"`
	Message []Segment `json:"message"`
}

type apiResp struct {
	Status  string `json:"status"`
	Retcode int    `json:"retcode"`
	Message string `json:"message"`
	Wording string `json:"wording"`
}

// SendGroupMsg posts a segmented message to a group, retrying transient
// failures with a linear backoff.
func (c *Client) SendGroupMsg(ctx context.Context, groupID int64, segments []Segment) error {
	body, err := json.Marshal(sendGroupMsgReq{GroupID: groupID, Message: segments})
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt <= c.maxRetries; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(c.backoff * time.Duration(attempt)):
			}
		}
		lastErr = c.doSend(ctx, body)
		if lastErr == nil {
			return nil
		}
	}
	return fmt.Errorf("send_group_msg to %d failed after %d attempts: %w", groupID, c.maxRetries+1, lastErr)
}

func (c *Client) doSend(ctx context.Context, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/send_group_msg", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var r apiResp
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if r.Retcode != 0 {
		return fmt.Errorf("onebot retcode %d: %s %s", r.Retcode, r.Message, r.Wording)
	}
	return nil
}
