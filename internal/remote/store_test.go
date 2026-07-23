package remote

import (
	"path/filepath"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
)

func TestStoreLeavesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote.json")
	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	lv := model.NewLeave("张三", 3, time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing))
	if err := s.ReplaceAll(model.PersistedData{Leaves: []model.Leave{lv}}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	// 重新从磁盘加载，验证 leaves 已持久化
	s2 := NewStore(path)
	if err := s2.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(s2.leaves) != 1 || s2.leaves[0].Name != "张三" || s2.leaves[0].End != "2026-07-27" {
		t.Fatalf("leaves after reload = %+v", s2.leaves)
	}
}
