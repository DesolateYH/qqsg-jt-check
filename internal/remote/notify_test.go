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
