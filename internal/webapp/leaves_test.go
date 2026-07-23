package webapp

import (
	"path/filepath"
	"testing"
	"time"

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
	if _, err := s.AddLeave("张三", 3, now); err != nil {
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
	if _, err := s.AddLeave("张三", 5, now); err != nil {
		t.Fatalf("add1: %v", err)
	}
	// 同一天再次请假 2 天，应替换：仅一个 active 窗口，剩余 2
	if _, err := s.AddLeave("张三", 2, now); err != nil {
		t.Fatalf("add2: %v", err)
	}
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Remaining != 2 || views[0].End != "2026-07-26" {
		t.Fatalf("views after replace = %+v", views)
	}
}

func TestCancelLeaveTruncates(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", 5, now); err != nil {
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
	if _, err := s.AddLeave("张三", 3, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got := s.ExportPersistedData().Leaves; len(got) != 1 || got[0].Name != "张三" {
		t.Fatalf("exported leaves = %+v", got)
	}
}
