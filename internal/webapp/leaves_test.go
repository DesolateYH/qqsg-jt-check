package webapp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qqsg-jt-check/internal/model"
)

func newLeaveStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "records.json"))
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	return s
}

func TestAddLeaveAndListActive(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", now, 3, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Name != "张三" || views[0].Remaining != 3 || views[0].End != "2026-07-27" {
		t.Fatalf("views = %+v", views)
	}
	// 过了窗口后不再是 active
	if got := s.ListActiveLeaves(time.Date(2026, 7, 27, 10, 0, 0, 0, model.Beijing)); len(got) != 0 {
		t.Fatalf("expected no active leave after end, got %+v", got)
	}
}

func TestAddLeaveReplacesActiveWindow(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", now, 5, now); err != nil {
		t.Fatalf("add1: %v", err)
	}
	// 同一天再次请假 2 天，应替换：仅一个 active 窗口，剩余 2
	if _, err := s.AddLeave("张三", now, 2, now); err != nil {
		t.Fatalf("add2: %v", err)
	}
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Remaining != 2 || views[0].End != "2026-07-26" {
		t.Fatalf("views after replace = %+v", views)
	}
}

func TestAddLeaveBackdated(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	// 回溯到昨天(07-23)起 3 天 → [07-23, 07-26)
	start := time.Date(2026, 7, 23, 0, 0, 0, 0, model.Beijing)
	lv, err := s.AddLeave("张三", start, 3, now)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if lv.Start != "2026-07-23" || lv.End != "2026-07-26" {
		t.Fatalf("window = [%s,%s), want [2026-07-23,2026-07-26)", lv.Start, lv.End)
	}
	// 昨天的记录也落在窗口内
	if _, on := model.LeaveFor(s.ExportPersistedData().Leaves, "张三",
		time.Date(2026, 7, 23, 10, 0, 0, 0, time.UTC)); !on {
		t.Fatalf("backdated leave should cover 2026-07-23")
	}
	// active 列表里剩余按“今天(07-24)”算 = 2
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Remaining != 2 {
		t.Fatalf("views = %+v, want remaining 2 from today", views)
	}
}

func TestCancelLeaveTruncates(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", now, 5, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	// 第 2 天取消
	cancelDay := time.Date(2026, 7, 25, 10, 0, 0, 0, model.Beijing)
	if !s.CancelLeave("张三", cancelDay) {
		t.Fatalf("cancel should report changed")
	}
	// 取消当天起不再 active
	if got := s.ListActiveLeaves(cancelDay); len(got) != 0 {
		t.Fatalf("expected no active leave on cancel day, got %+v", got)
	}
	// 之前的请假日（7/24）仍被覆盖
	data := s.ExportPersistedData()
	if _, on := model.LeaveFor(data.Leaves, "张三", now); !on {
		t.Fatalf("2026-07-24 should remain covered after truncation")
	}
	// 取消不存在的请假 → false
	if s.CancelLeave("李四", cancelDay) {
		t.Fatalf("cancel of nonexistent leave should be false")
	}
}

func TestExportIncludesLeaves(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", now, 3, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got := s.ExportPersistedData().Leaves; len(got) != 1 || got[0].Name != "张三" {
		t.Fatalf("exported leaves = %+v", got)
	}
}

func newLeaveApp(t *testing.T) *App {
	t.Helper()
	return &App{store: newLeaveStore(t)}
}

func TestHandleAddLeave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":3}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Name    string `json:"name"`
			End     string `json:"end"`
			Warning string `json:"warning"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Code != 0 || resp.Data.Name != "张三" {
		t.Fatalf("resp = %s", w.Body.String())
	}
	// 名字不在记录中 → 带 warning
	if resp.Data.Warning == "" {
		t.Fatalf("expected warning for unknown name")
	}
}

func TestHandleAddLeaveWithStartDate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":3,"start":"2026-07-23"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Start string `json:"start"`
			End   string `json:"end"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Data.Start != "2026-07-23" || resp.Data.End != "2026-07-26" {
		t.Fatalf("window = [%s,%s), want [2026-07-23,2026-07-26)", resp.Data.Start, resp.Data.End)
	}
}

func TestHandleAddLeaveRejectsBadStartDate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":3,"start":"07/23/2026"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for bad start date", w.Code)
	}
}

func TestHandleAddLeaveRejectsBadDays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":0}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleListAndCancelLeave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	if _, err := a.store.AddLeave("张三", time.Now(), 3, time.Now()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	r := gin.New()
	r.GET("/api/leaves", a.handleListLeaves)
	r.DELETE("/api/leaves", a.handleCancelLeave)

	// list
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/leaves", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "张三") {
		t.Fatalf("list body = %s", w.Body.String())
	}
	// cancel
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/leaves", strings.NewReader(`{"name":"张三"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cancelled":true`) {
		t.Fatalf("cancel body = %s", w.Body.String())
	}
}

// TestLeaveRoutesWiredThroughMountAPI drives the real mountAPI router (not
// isolated handlers) end to end: POST a leave, confirm it lands in the export
// that gets synced to remote, then GET it back through the /api group.
func TestLeaveRoutesWiredThroughMountAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &App{store: newLeaveStore(t)}
	r := gin.New()
	a.mountAPI(r)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":3}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST status = %d, body = %s", w.Code, w.Body.String())
	}

	// 请假必须进入 ExportPersistedData —— 这是推送到远程的数据
	if got := a.store.ExportPersistedData().Leaves; len(got) != 1 || got[0].Name != "张三" {
		t.Fatalf("exported leaves = %+v, want 张三", got)
	}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/leaves", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "张三") {
		t.Fatalf("GET /api/leaves body = %s", w.Body.String())
	}
}
