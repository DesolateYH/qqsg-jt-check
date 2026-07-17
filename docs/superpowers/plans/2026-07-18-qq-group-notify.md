# QQ 群消息推送（未变化名单）实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 页面输入服务器地址和群号，点击"推送到QQ群"后，先同步数据到 remote 服务，再由 remote 服务通过 napcat 向 QQ 群发送最新批次未变化名单（含次数、连续未变批次数、日期时间）。

**Architecture:** 本地 webapp 新增 `POST /api/notify` 代理接口：先复用 `Pusher.PushTo` 同步数据到 remote `/api/push`，再转调 remote 新接口 `POST /api/notify`；remote 从自身 store 组装消息文本，调本机 napcat（OneBot11 `send_group_msg`）发群。napcat 地址/token 只存在于 remote 服务端环境变量。

**Tech Stack:** Go + gin（已有），napcat OneBot11 HTTP API（客户端从 qqsg-loudspeaker-monitor 移植），原生 JS 前端（index.html）。

**Spec:** `docs/superpowers/specs/2026-07-18-qq-group-notify-design.md`

**关键既有代码（实现前请先读）：**
- `internal/remote/store.go` — remote 数据存储，`ListPeople` 里有"未变化"口径参考
- `internal/remote/handlers.go` — `handlePush` 的 X-API-Key 鉴权写法、`ok`/`fail` 助手
- `internal/webapp/server.go:218` — `handleManualPush`（本地代理 handler 的参考）
- `internal/webapp/pusher.go` — `PushTo(url, apiKey)`
- `internal/model/helpers.go:36` — `CalcUnchangedStreak`
- 领域约定："次数"= `Record.OCRText`（去空格后的字符串，页面"最新批次"列显示的就是它）；`Record.Count` 是另一个字段，本功能不用它。

---

### Task 1: `internal/napcat` OneBot11 客户端（从 loudspeaker-monitor 移植，仅文本消息）

**Files:**
- Create: `internal/napcat/napcat.go`
- Test: `internal/napcat/napcat_test.go`

- [ ] **Step 1: 写失败测试**

创建 `internal/napcat/napcat_test.go`：

```go
package napcat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSendGroupMsgSuccess(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", 2*time.Second)
	if err := c.SendGroupMsg(context.Background(), 123, []Segment{TextSegment("hi")}); err != nil {
		t.Fatalf("SendGroupMsg failed: %v", err)
	}
	if gotPath != "/send_group_msg" {
		t.Fatalf("path = %q, want /send_group_msg", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("auth = %q, want Bearer tok", gotAuth)
	}
	var req struct {
		GroupID int64     `json:"group_id"`
		Message []Segment `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if req.GroupID != 123 {
		t.Fatalf("group_id = %d, want 123", req.GroupID)
	}
	if len(req.Message) != 1 || req.Message[0].Type != "text" || req.Message[0].Data["text"] != "hi" {
		t.Fatalf("message = %+v", req.Message)
	}
}

func TestSendGroupMsgRetcodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"failed","retcode":100,"message":"bad token"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "", time.Second)
	c.maxRetries = 0
	c.backoff = 0
	if err := c.SendGroupMsg(context.Background(), 123, []Segment{TextSegment("hi")}); err == nil {
		t.Fatal("want error on retcode != 0, got nil")
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/napcat/ -v`
Expected: FAIL（编译错误，`New`/`Segment` 未定义）

- [ ] **Step 3: 写实现**

创建 `internal/napcat/napcat.go`（从 `/home/YH123/GolandProjects/qqsg-loudspeaker-monitor/internal/napcat/napcat.go` 移植，去掉 ImageSegment 和 base64 依赖）：

```go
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
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/napcat/ -v`
Expected: PASS（2 个测试）

- [ ] **Step 5: 提交**

```bash
git add internal/napcat/
git commit -m "feat(napcat): OneBot11 群消息客户端（自 loudspeaker-monitor 移植，仅文本）"
```

---

### Task 2: remote store 的 `UnchangedPeople` 方法

**Files:**
- Create: `internal/remote/notify.go`
- Test: `internal/remote/notify_test.go`

口径（与设计文档一致）：最新批次 = **CreatedAt 最大的那条记录**的 BatchID（不要按 BatchID 字符串/数值比大小，跨天会出错）；未变化 = 此人最新记录属于最新批次，且去空格后的 OCRText 与上一条记录相同（首次出现、只有一条记录的人不计入）。排序：连续未变批次数降序，同数按名字升序。

- [ ] **Step 1: 写失败测试**

创建 `internal/remote/notify_test.go`：

```go
package remote

import (
	"path/filepath"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
)

func rec(name, ocrText, batchID string, createdAt time.Time) model.Record {
	return model.Record{
		ID:        name + "-" + batchID,
		Name:      name,
		OCRText:   ocrText,
		BatchID:   batchID,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
}

func newTestStore(t *testing.T, records []model.Record) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "remote.json"))
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := s.ReplaceAll(model.PersistedData{Records: records}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	return s
}

func TestUnchangedPeople(t *testing.T) {
	t1 := time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	s := newTestStore(t, []model.Record{
		// 张三：3 批全相同，最新批在 B3 → 未变化，streak 3
		rec("张三", "3", "202607171", t1),
		rec("张三", "3", "202607172", t2),
		rec("张三", "3", "202607181", t3),
		// 李四：最新批 5，上一批 4 → 有变化，不计入
		rec("李四", "4", "202607172", t2),
		rec("李四", "5", "202607181", t3),
		// 王五：两条相同但都在旧批次，不在最新批 → 不计入
		rec("王五", "2", "202607171", t1),
		rec("王五", "2", "202607172", t2),
		// 赵六：只有最新批一条记录（首次出现）→ 不计入
		rec("赵六", "7", "202607181", t3),
		// 钱七：最新批与上一批相同 → 未变化，streak 2
		rec("钱七", "9 ", "202607172", t2),
		rec("钱七", " 9", "202607181", t3),
	})

	batchID, people := s.UnchangedPeople()
	if batchID != "202607181" {
		t.Fatalf("batchID = %q, want 202607181", batchID)
	}
	if len(people) != 2 {
		t.Fatalf("people = %+v, want 2 entries", people)
	}
	// streak 降序：张三(3) 在前，钱七(2) 在后
	if people[0].Name != "张三" || people[0].Count != "3" || people[0].Streak != 3 {
		t.Fatalf("people[0] = %+v", people[0])
	}
	if people[1].Name != "钱七" || people[1].Count != "9" || people[1].Streak != 2 {
		t.Fatalf("people[1] = %+v", people[1])
	}
}

func TestUnchangedPeopleEmptyStore(t *testing.T) {
	s := newTestStore(t, nil)
	batchID, people := s.UnchangedPeople()
	if batchID != "" || len(people) != 0 {
		t.Fatalf("got (%q, %+v), want empty", batchID, people)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run TestUnchangedPeople -v`
Expected: FAIL（编译错误，`UnchangedPeople` 未定义）

- [ ] **Step 3: 写实现**

创建 `internal/remote/notify.go`：

```go
package remote

import (
	"sort"
	"strings"

	"qqsg-jt-check/internal/model"
)

// unchangedPerson is one row of the group-notify message.
type unchangedPerson struct {
	Name   string
	Count  string
	Streak int
}

// UnchangedPeople returns the latest batch ID (the batch of the most recently
// created record) and the people whose latest record is in that batch with a
// count equal to their previous record's, sorted by streak desc then name asc.
func (s *Store) UnchangedPeople() (string, []unchangedPerson) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.records) == 0 {
		return "", nil
	}

	grouped := make(map[string][]model.Record, 256)
	latestBatch := s.records[0].BatchID
	latestAt := s.records[0].CreatedAt
	for i := range s.records {
		r := s.records[i]
		grouped[r.Name] = append(grouped[r.Name], r)
		if r.CreatedAt.After(latestAt) {
			latestAt = r.CreatedAt
			latestBatch = r.BatchID
		}
	}

	var people []unchangedPerson
	for name, records := range grouped {
		sort.SliceStable(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		latest := records[0]
		if latest.BatchID != latestBatch || len(records) < 2 {
			continue
		}
		current := strings.TrimSpace(latest.OCRText)
		previous := strings.TrimSpace(records[1].OCRText)
		if previous == "" || current != previous {
			continue
		}
		people = append(people, unchangedPerson{
			Name:   name,
			Count:  current,
			Streak: model.CalcUnchangedStreak(records),
		})
	}

	sort.SliceStable(people, func(i, j int) bool {
		if people[i].Streak != people[j].Streak {
			return people[i].Streak > people[j].Streak
		}
		return people[i].Name < people[j].Name
	})
	return latestBatch, people
}
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/remote/ -run TestUnchangedPeople -v`
Expected: PASS（2 个测试）

- [ ] **Step 5: 提交**

```bash
git add internal/remote/notify.go internal/remote/notify_test.go
git commit -m "feat(remote): UnchangedPeople 返回最新批次未变化名单"
```

---

### Task 3: 消息组装纯函数 `buildNotifyMessage`

**Files:**
- Modify: `internal/remote/notify.go`（追加）
- Test: `internal/remote/notify_test.go`（追加）

- [ ] **Step 1: 写失败测试**

在 `internal/remote/notify_test.go` 追加（import 增加 `strings`）：

```go
func TestBuildNotifyMessage(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, "202607181", []unchangedPerson{
		{Name: "张三", Count: "3", Streak: 4},
		{Name: "李四", Count: "5", Streak: 2},
	})
	want := "【集团检查】2026-07-18 21:30\n" +
		"最新批次：202607181\n" +
		"未变化（2 人）：\n" +
		"张三（次数 3，连续 4 批未变）\n" +
		"李四（次数 5，连续 2 批未变）"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

func TestBuildNotifyMessageEmpty(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, "202607181", nil)
	want := "【集团检查】2026-07-18 21:30\n" +
		"最新批次：202607181\n" +
		"本批次无未变化人员"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

func TestBuildNotifyMessageTruncates(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	people := make([]unchangedPerson, 300)
	for i := range people {
		people[i] = unchangedPerson{Name: "很长很长的游戏角色名字", Count: "12", Streak: 3}
	}
	msg := buildNotifyMessage(now, "202607181", people)
	if got := len([]rune(msg)); got > 4000+30 {
		t.Fatalf("message rune length = %d, want <= ~4000", got)
	}
	if !strings.Contains(msg, "……等共 300 人") {
		t.Fatalf("truncated message should mention total, got tail: %s", msg[len(msg)-90:])
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run TestBuildNotifyMessage -v`
Expected: FAIL（编译错误，`buildNotifyMessage` 未定义）

- [ ] **Step 3: 写实现**

在 `internal/remote/notify.go` 追加（import 增加 `fmt`、`time`）：

```go
// maxNotifyRunes caps the message body; QQ rejects overly long messages.
const maxNotifyRunes = 4000

// buildNotifyMessage renders the group message for the given time, latest
// batch and unchanged people (already sorted). Truncates past maxNotifyRunes,
// appending the total count.
func buildNotifyMessage(now time.Time, batchID string, people []unchangedPerson) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【集团检查】%s\n", now.Format("2006-01-02 15:04"))
	if batchID != "" {
		fmt.Fprintf(&b, "最新批次：%s\n", batchID)
	}
	if len(people) == 0 {
		b.WriteString("本批次无未变化人员")
		return b.String()
	}
	fmt.Fprintf(&b, "未变化（%d 人）：", len(people))
	used := len([]rune(b.String()))
	for _, p := range people {
		line := fmt.Sprintf("\n%s（次数 %s，连续 %d 批未变）", p.Name, p.Count, p.Streak)
		n := len([]rune(line))
		if used+n > maxNotifyRunes {
			fmt.Fprintf(&b, "\n……等共 %d 人", len(people))
			break
		}
		b.WriteString(line)
		used += n
	}
	return b.String()
}
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/remote/ -run TestBuildNotifyMessage -v`
Expected: PASS（3 个测试）

- [ ] **Step 5: 提交**

```bash
git add internal/remote/notify.go internal/remote/notify_test.go
git commit -m "feat(remote): buildNotifyMessage 组装群消息文本（空名单/截断）"
```

---

### Task 4: remote `POST /api/notify` 接口 + napcat 注入 + cmd/server 环境变量

**Files:**
- Modify: `internal/remote/server.go`（Server 结构体、NewServer 签名、路由）
- Modify: `internal/remote/handlers.go`（新增 handleNotify、提取 checkAPIKey）
- Modify: `cmd/server/main.go`（读 NAPCAT_URL / NAPCAT_TOKEN）
- Test: `internal/remote/notify_test.go`（追加 handler 测试）

- [ ] **Step 1: 写失败测试**

在 `internal/remote/notify_test.go` 追加（import 增加 `encoding/json`、`io`、`net/http`、`net/http/httptest`、`github.com/gin-gonic/gin`）：

```go
func newNotifyEngine(t *testing.T, napcatURL string, records []model.Record) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s := NewServer(filepath.Join(t.TempDir(), "remote.json"), "0", "", napcatURL, "")
	if err := s.store.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := s.store.ReplaceAll(model.PersistedData{Records: records}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	r := gin.New()
	r.POST("/api/notify", s.handleNotify)
	return r
}

func TestHandleNotifySendsToNapcat(t *testing.T) {
	var gotBody []byte
	napcatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer napcatSrv.Close()

	t2 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	r := newNotifyEngine(t, napcatSrv.URL, []model.Record{
		rec("张三", "3", "202607172", t2),
		rec("张三", "3", "202607181", t3),
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123456}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var sent struct {
		GroupID int64 `json:"group_id"`
		Message []struct {
			Type string            `json:"type"`
			Data map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal napcat body: %v", err)
	}
	if sent.GroupID != 123456 {
		t.Fatalf("napcat group_id = %d, want 123456", sent.GroupID)
	}
	text := sent.Message[0].Data["text"]
	for _, want := range []string{"【集团检查】", "最新批次：202607181", "未变化（1 人）", "张三（次数 3，连续 2 批未变）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message %q should contain %q", text, want)
		}
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Unchanged int `json:"unchanged"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if resp.Code != 0 || resp.Data.Unchanged != 1 {
		t.Fatalf("resp = %s", w.Body.String())
	}
}

func TestHandleNotifyRejectsBadGroupID(t *testing.T) {
	r := newNotifyEngine(t, "http://127.0.0.1:1", nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":0}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleNotifyWithoutNapcatConfig(t *testing.T) {
	r := newNotifyEngine(t, "", nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if !strings.Contains(w.Body.String(), "未配置 napcat") {
		t.Fatalf("body = %s", w.Body.String())
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run TestHandleNotify -v`
Expected: FAIL（编译错误，`NewServer` 参数个数不符、`handleNotify` 未定义）

- [ ] **Step 3: 改 `internal/remote/server.go`**

Server 结构体与 NewServer 改为（import 增加 `strings`、`time`、`qqsg-jt-check/internal/napcat`）：

```go
// Server is the remote query server.
type Server struct {
	store  *Store
	port   string
	apiKey string
	napcat *napcat.Client
}

// NewServer creates a Server backed by the given data file path. napcatURL
// may be empty, which disables the /api/notify endpoint.
func NewServer(dataPath, port, apiKey, napcatURL, napcatToken string) *Server {
	s := &Server{
		store:  NewStore(dataPath),
		port:   port,
		apiKey: apiKey,
	}
	if strings.TrimSpace(napcatURL) != "" {
		s.napcat = napcat.New(strings.TrimSpace(napcatURL), strings.TrimSpace(napcatToken), 10*time.Second)
	}
	return s
}
```

路由组内、`api.POST("/push", s.handlePush)` 之后加一行：

```go
		api.POST("/notify", s.handleNotify)
```

- [ ] **Step 4: 改 `internal/remote/handlers.go`**

把 `handlePush` 开头的鉴权块提取为助手，并新增 `handleNotify`（import 增加 `time`）。

`handlePush` 开头的这段：

```go
	if s.apiKey != "" {
		key := strings.TrimSpace(c.GetHeader("X-API-Key"))
		if key != s.apiKey {
			fail(c, http.StatusUnauthorized, 4010, "invalid api key")
			return
		}
	}
```

替换为：

```go
	if !s.checkAPIKey(c) {
		return
	}
```

文件中追加：

```go
// checkAPIKey validates the X-API-Key header when the server has one
// configured. On failure it writes a 401 response and returns false.
func (s *Server) checkAPIKey(c *gin.Context) bool {
	if s.apiKey == "" {
		return true
	}
	if strings.TrimSpace(c.GetHeader("X-API-Key")) != s.apiKey {
		fail(c, http.StatusUnauthorized, 4010, "invalid api key")
		return false
	}
	return true
}

// beijing is the timezone used in notify messages; FixedZone avoids a
// dependency on the server's tzdata.
var beijing = time.FixedZone("CST", 8*3600)

func (s *Server) handleNotify(c *gin.Context) {
	if !s.checkAPIKey(c) {
		return
	}

	var req struct {
		GroupID int64 `json:"group_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.GroupID <= 0 {
		fail(c, http.StatusBadRequest, 4001, "group_id 必须为正整数")
		return
	}
	if s.napcat == nil {
		fail(c, http.StatusInternalServerError, 5002, "服务端未配置 napcat（需设置 NAPCAT_URL）")
		return
	}

	batchID, people := s.store.UnchangedPeople()
	msg := buildNotifyMessage(time.Now().In(beijing), batchID, people)
	if err := s.napcat.SendGroupMsg(c.Request.Context(), req.GroupID, []napcat.Segment{napcat.TextSegment(msg)}); err != nil {
		fail(c, http.StatusBadGateway, 5021, "发送群消息失败: "+err.Error())
		return
	}
	ok(c, gin.H{"group_id": req.GroupID, "unchanged": len(people)})
}
```

handlers.go 的 import 需要加 `"time"` 和 `"qqsg-jt-check/internal/napcat"`。

- [ ] **Step 5: 改 `cmd/server/main.go`**

`apiKey := ...` 之后、`log.Printf` 之前插入：

```go
	napcatURL := strings.TrimSpace(os.Getenv("NAPCAT_URL"))
	napcatToken := strings.TrimSpace(os.Getenv("NAPCAT_TOKEN"))
```

`NewServer` 调用改为：

```go
	srv := remote.NewServer(dataPath, port, apiKey, napcatURL, napcatToken)
```

- [ ] **Step 6: 运行确认通过**

Run: `go build ./... && go test ./internal/remote/ -v`
Expected: 编译通过，所有测试 PASS

- [ ] **Step 7: 提交**

```bash
git add internal/remote/ cmd/server/main.go
git commit -m "feat(remote): POST /api/notify 经 napcat 推送未变化名单到 QQ 群"
```

---

### Task 5: webapp 本地代理接口 `POST /api/notify`

**Files:**
- Create: `internal/webapp/notify.go`
- Modify: `internal/webapp/server.go`（加路由）
- Test: `internal/webapp/notify_test.go`

- [ ] **Step 1: 写失败测试**

创建 `internal/webapp/notify_test.go`：

```go
package webapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotifyQQPushThenNotify(t *testing.T) {
	var calls []string
	var gotGroup int64
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/push":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
		case "/api/notify":
			var req struct {
				GroupID int64 `json:"group_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotGroup = req.GroupID
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"group_id":123,"unchanged":2}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := fmt.Sprintf(`{"url":%q,"group_id":123}`, remote.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(calls) != 2 || calls[0] != "/api/push" || calls[1] != "/api/notify" {
		t.Fatalf("calls = %v, want [/api/push /api/notify]", calls)
	}
	if gotGroup != 123 {
		t.Fatalf("group_id = %d, want 123", gotGroup)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Unchanged int `json:"unchanged"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Code != 0 || resp.Data.Unchanged != 2 {
		t.Fatalf("resp = %s", w.Body.String())
	}
}

func TestNotifyQQAbortsWhenPushFails(t *testing.T) {
	var notifyCalled bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/notify" {
			notifyCalled = true
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer remote.Close()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := fmt.Sprintf(`{"url":%q,"group_id":123}`, remote.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if notifyCalled {
		t.Fatal("notify should not be called when push fails")
	}
}

func TestNotifyQQValidatesInput(t *testing.T) {
	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	for _, body := range []string{
		`{"url":"","group_id":123}`,
		`{"url":"http://127.0.0.1:1","group_id":0}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400", body, w.Code)
		}
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run TestNotifyQQ -v`
Expected: FAIL（404，路由 `/api/notify` 不存在）

- [ ] **Step 3: 写实现**

创建 `internal/webapp/notify.go`：

```go
package webapp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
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
	url := strings.TrimRight(strings.TrimSpace(req.URL), "/")
	if url == "" {
		fail(c, http.StatusBadRequest, 4001, "推送地址不能为空")
		return
	}
	if req.GroupID <= 0 {
		fail(c, http.StatusBadRequest, 4001, "群号必须为正整数")
		return
	}

	if err := a.pusher.PushTo(url, req.APIKey); err != nil {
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
	if key := strings.TrimSpace(req.APIKey); key != "" {
		httpReq.Header.Set("X-API-Key", key)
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
```

在 `internal/webapp/server.go` 的 `mountAPI` 中，`api.POST("/push", a.handleManualPush)` 之后加一行：

```go
		api.POST("/notify", a.handleNotifyQQ)
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/webapp/ -run TestNotifyQQ -v`
Expected: PASS（3 个测试）

- [ ] **Step 5: 提交**

```bash
git add internal/webapp/notify.go internal/webapp/notify_test.go internal/webapp/server.go
git commit -m "feat(webapp): POST /api/notify 先同步数据再触发远端群消息推送"
```

---

### Task 6: 前端"推送到QQ群"控件

**Files:**
- Modify: `internal/webapp/static/index.html`（两处：HTML 面板、JS）

前端无自动化测试，靠 Task 7 的端到端验证。

- [ ] **Step 1: 加 HTML**

在"数据推送"面板中、`<div id="pushStatus" ...>` 那一行**之前**插入（即紧跟现有的 grid div 之后）：

```html
            <div style="display:grid;grid-template-columns:1fr auto;gap:10px;align-items:end;margin-top:10px;">
              <div class="form-group" style="margin-bottom:0;">
                <label class="form-label">QQ 群号</label>
                <input id="notifyGroupID" class="form-input" style="width:200px;" placeholder="例如 123456789" />
              </div>
              <button id="btnNotifyQQ" class="btn btn-primary">推送到QQ群</button>
            </div>
```

- [ ] **Step 2: 加 JS**

在 `/* === Push === */` 段落中、`document.getElementById('btnPush').onclick` 整个函数块**之后**追加：

```js
document.getElementById('notifyGroupID').value = localStorage.getItem('notifyGroupID') || '';

document.getElementById('btnNotifyQQ').onclick = async () => {
  const url = document.getElementById('pushURL').value.trim();
  const apiKey = document.getElementById('pushAPIKey').value.trim();
  const groupRaw = document.getElementById('notifyGroupID').value.trim();
  if (!url) { setStatus('请输入推送地址', 'error'); return; }
  if (!/^\d+$/.test(groupRaw) || Number(groupRaw) <= 0) {
    setStatus('群号必须为正整数', 'error');
    document.getElementById('pushStatus').textContent = '群号必须为正整数';
    return;
  }
  localStorage.setItem('pushURL', url);
  localStorage.setItem('pushAPIKey', apiKey);
  localStorage.setItem('notifyGroupID', groupRaw);

  setStatus('推送群消息中...', 'busy');
  document.getElementById('pushStatus').textContent = '同步数据并推送群消息...';
  try {
    const json = await apiJSON('/api/notify', {
      method: 'POST',
      body: JSON.stringify({ url, api_key: apiKey, group_id: Number(groupRaw) })
    });
    if (json.code !== 0) {
      setStatus('群消息推送失败', 'error');
      document.getElementById('pushStatus').textContent = '群消息推送失败: ' + json.msg;
      return;
    }
    setStatus('群消息推送成功');
    document.getElementById('pushStatus').textContent = `已推送到群 ${groupRaw}（未变化 ${json.data.unchanged} 人）`;
  } catch (e) {
    setStatus('群消息推送失败', 'error');
    document.getElementById('pushStatus').textContent = '群消息推送失败: ' + e.message;
  }
};
```

- [ ] **Step 3: 编译自检**

Run: `go build ./...`（index.html 是 embed 资源，编译能发现路径问题）
Expected: 编译通过

- [ ] **Step 4: 提交**

```bash
git add internal/webapp/static/index.html
git commit -m "feat(webapp): 前端 QQ 群号输入与推送到QQ群按钮"
```

---

### Task 7: README 部署说明 + 全量验证

**Files:**
- Modify: `README.md`

- [ ] **Step 1: README 追加说明**

在 README 服务端相关章节（含 `PORT` 环境变量说明的位置）追加：

```markdown
### QQ 群消息推送

远程服务端（`cmd/server`）支持把"最新批次未变化名单"推送到 QQ 群，依赖同机部署的 napcat（OneBot11 HTTP）：

| 环境变量 | 说明 | 示例 |
| --- | --- | --- |
| `NAPCAT_URL` | napcat 的 OneBot11 HTTP 地址，不设置则禁用群推送 | `http://127.0.0.1:3000` |
| `NAPCAT_TOKEN` | napcat access token，无则留空 | |

接口：`POST /api/notify`，Body `{"group_id": 123456789}`，鉴权同 `/api/push`（`X-API-Key`）。

本地页面用法：在"数据推送"面板填写推送地址、API Key 和 QQ 群号，点击"推送到QQ群"。本地会先同步数据到远程服务端，再由服务端组装消息并经 napcat 发送，保证群消息基于最新数据。
```

- [ ] **Step 2: 全量验证**

Run: `gofmt -l . | grep -v node_modules; go build ./... && go test ./...`
Expected: gofmt 无输出（排除 node_modules），编译通过，全部测试 PASS

- [ ] **Step 3: 提交**

```bash
git add README.md
git commit -m "docs: QQ 群消息推送部署与使用说明"
```

---

## 部署提醒（人工步骤，不在代码任务内）

服务器 120.48.178.102 需重新编译部署 `cmd/server`，启动前设置：

```bash
export NAPCAT_URL=http://127.0.0.1:3000
export NAPCAT_TOKEN=<napcat access token>
```

token 与 `qqsg-loudspeaker-monitor/config.yaml` 中 `napcat.access_token` 相同；不要提交进仓库。
