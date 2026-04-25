package webapp

import (
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	p := filepath.Join(t.TempDir(), "records.json")
	s := NewStore(p)
	if err := s.Load(); err != nil {
		t.Fatalf("load store failed: %v", err)
	}
	return s
}

func TestStoreAutoCountByName(t *testing.T) {
	s := newTestStore(t)
	r1, err := s.Add("alice", "hello", "a.png")
	if err != nil {
		t.Fatalf("add1 failed: %v", err)
	}
	r2, err := s.Add("alice", "world", "b.png")
	if err != nil {
		t.Fatalf("add2 failed: %v", err)
	}
	if r1.Count != 1 || r2.Count != 2 {
		t.Fatalf("unexpected count: %d %d", r1.Count, r2.Count)
	}
}

func TestStoreListFilterAndSort(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Add("alpha", "t1", "1.png")
	_, _ = s.Add("alpha_x", "t2", "2.png")
	_, _ = s.Add("beta", "t3", "3.png")

	res := s.List(ListQuery{
		Page:     1,
		PageSize: 20,
		SortBy:   "name",
		Order:    "asc",
		Name:     "alpha",
		Fuzzy:    true,
	})
	if res.Total != 2 {
		t.Fatalf("expect 2, got %d", res.Total)
	}
	if res.Items[0].Name != "alpha" {
		t.Fatalf("sort not applied")
	}
}

func TestStoreSortByOCRTextAndTime(t *testing.T) {
	s := newTestStore(t)
	r1, _ := s.Add("u1", "14", "1.png")
	r2, _ := s.Add("u2", "11", "2.png")
	r3, _ := s.Add("u3", "12", "3.png")

	s.mu.Lock()
	s.records[0].CreatedAt = time.Now().Add(-3 * time.Hour)
	s.records[1].CreatedAt = time.Now().Add(-2 * time.Hour)
	s.records[2].CreatedAt = time.Now().Add(-1 * time.Hour)
	_ = s.saveLocked()
	s.mu.Unlock()

	ocrAsc := s.List(ListQuery{Page: 1, PageSize: 20, SortBy: "ocr_text", Order: "asc"})
	if ocrAsc.Items[0].ID != r2.ID || ocrAsc.Items[1].ID != r3.ID || ocrAsc.Items[2].ID != r1.ID {
		t.Fatalf("ocr_text asc sort mismatch")
	}

	createdDesc := s.List(ListQuery{Page: 1, PageSize: 20, SortBy: "created_at", Order: "desc"})
	if createdDesc.Items[0].ID != r3.ID {
		t.Fatalf("created_at desc sort mismatch")
	}
}

func TestStoreListWithoutPagination(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Add("u1", "11", "1.png")
	_, _ = s.Add("u2", "12", "2.png")
	_, _ = s.Add("u3", "13", "3.png")

	res := s.List(ListQuery{
		Page:     1,
		PageSize: 0,
		SortBy:   "count",
		Order:    "desc",
	})
	if res.Total != 3 || len(res.Items) != 3 {
		t.Fatalf("expect all items returned, got total=%d len=%d", res.Total, len(res.Items))
	}
}

func TestStoreListPeopleAndBatches(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Add("alice", "11", "1.png")
	_, _ = s.Add("alice", "11", "2.png")
	_, _ = s.Add("bob", "15", "3.png")

	people := s.ListPeople(ListQuery{SortBy: "name", Order: "asc"})
	if people.Total != 2 {
		t.Fatalf("expect 2 people, got %d", people.Total)
	}
	if people.Items[0].Name != "alice" {
		t.Fatalf("unexpected first name")
	}
	if !people.Items[0].NoChange {
		t.Fatalf("expect alice no_change=true")
	}
	if people.Items[0].CurrentBatch != "11" || people.Items[0].PreviousBatch != "11" {
		t.Fatalf("unexpected alice batch values")
	}

	batches := s.ListPersonBatches("alice", false)
	if len(batches.Items) != 2 {
		t.Fatalf("expect 2 alice batches, got %d", len(batches.Items))
	}
}

func TestStoreListPeopleUnchangedDaysAndStatusSort(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Add("first_only", "10", "1.png")
	_, _ = s.Add("same_user", "20", "2.png")
	_, _ = s.Add("same_user", "20", "3.png")
	_, _ = s.Add("changed_user", "30", "4.png")
	_, _ = s.Add("changed_user", "31", "5.png")
	_, _ = s.Add("stable_user", "40", "6.png")
	_, _ = s.Add("stable_user", "40", "7.png")
	_, _ = s.Add("stable_user", "40", "8.png")

	filtered := s.ListPeople(ListQuery{SortBy: "name", Order: "asc", UnchangedDay: 2})
	if filtered.Total != 2 {
		t.Fatalf("expect 2 people unchanged for recent 2 batches, got %d", filtered.Total)
	}

	filtered3 := s.ListPeople(ListQuery{SortBy: "name", Order: "asc", UnchangedDay: 3})
	if filtered3.Total != 1 || filtered3.Items[0].Name != "stable_user" {
		t.Fatalf("expect only stable_user unchanged for recent 3 batches")
	}

	sorted := s.ListPeople(ListQuery{SortBy: "no_change", Order: "asc"})
	if sorted.Total != 4 {
		t.Fatalf("expect 4 people, got %d", sorted.Total)
	}
	if sorted.Items[0].Name != "first_only" {
		t.Fatalf("expect first_only first on status asc, got %s", sorted.Items[0].Name)
	}
}

func TestStoreUnchangedFilter(t *testing.T) {
	s := newTestStore(t)
	r1, _ := s.Add("n1", "t1", "1.png")
	_, _ = s.Add("n2", "t2", "2.png")

	s.mu.Lock()
	s.records[0].UpdatedAt = time.Now().AddDate(0, 0, -10)
	s.records[1].UpdatedAt = time.Now().AddDate(0, 0, -2)
	_ = s.saveLocked()
	s.mu.Unlock()

	res := s.List(ListQuery{
		Page:         1,
		PageSize:     20,
		SortBy:       "count",
		Order:        "desc",
		UnchangedDay: 7,
	})
	if res.Total != 1 {
		t.Fatalf("expect 1, got %d", res.Total)
	}
	if res.Items[0].ID != r1.ID {
		t.Fatalf("unexpected unchanged filter result")
	}
}

func TestStoreUpdateDeleteReset(t *testing.T) {
	s := newTestStore(t)
	r1, _ := s.Add("kate", "x", "1.png")
	r2, _ := s.Add("bob", "y", "2.png")

	updated, err := s.Update(r1.ID, "kate2", "z", 9)
	if err != nil {
		t.Fatalf("update failed: %v", err)
	}
	if updated.Name != "kate2" || updated.Count != 9 || updated.OCRText != "z" {
		t.Fatalf("update not applied")
	}

	if err := s.ResetCount([]string{r1.ID, r2.ID}); err != nil {
		t.Fatalf("reset failed: %v", err)
	}
	res := s.List(ListQuery{Page: 1, PageSize: 20, SortBy: "name", Order: "asc"})
	for _, r := range res.Items {
		if r.Count != 0 {
			t.Fatalf("reset not applied")
		}
	}

	if err := s.DeleteBatch([]string{r1.ID}); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	res2 := s.List(ListQuery{Page: 1, PageSize: 20, SortBy: "name", Order: "asc"})
	if res2.Total != 1 {
		t.Fatalf("delete result mismatch: %d", res2.Total)
	}
}

func TestStoreNameNormalizationAndMerge(t *testing.T) {
	s := newTestStore(t)
	r1, err := s.Add("张三丰", "10", "1.png")
	if err != nil {
		t.Fatalf("add1 failed: %v", err)
	}
	r2, err := s.Add(" 张三丰 ", "11", "2.png")
	if err != nil {
		t.Fatalf("add2 failed: %v", err)
	}
	if r2.Name != r1.Name || r2.Count != 2 {
		t.Fatalf("expect normalized alias merged into same person")
	}

	r3, err := s.Add("张山丰", "12", "3.png")
	if err != nil {
		t.Fatalf("add3 failed: %v", err)
	}
	if r3.Name == r1.Name {
		t.Fatalf("single middle-character diff should not auto merge")
	}
	if r3.Count != 1 {
		t.Fatalf("expect independent counter for distinct person, got %d", r3.Count)
	}
}

func TestStoreDifferentSurnameNotAutoMerge(t *testing.T) {
	s := newTestStore(t)
	r1, err := s.Add("王小明", "10", "1.png")
	if err != nil {
		t.Fatalf("add1 failed: %v", err)
	}
	r2, err := s.Add("李小明", "11", "2.png")
	if err != nil {
		t.Fatalf("add2 failed: %v", err)
	}
	if r1.Name == r2.Name {
		t.Fatalf("different surname should not auto merge")
	}
	if r2.Count != 1 {
		t.Fatalf("expect independent counter for new person")
	}
}

func TestStoreNoChangeSortUsesLatestUpdatedAsSecondary(t *testing.T) {
	s := newTestStore(t)
	_, _ = s.Add("王一", "20", "1.png")
	_, _ = s.Add("王一", "20", "2.png")
	_, _ = s.Add("赵九", "30", "3.png")
	_, _ = s.Add("赵九", "30", "4.png")

	now := time.Now()
	s.mu.Lock()
	for i := range s.records {
		switch s.records[i].Name {
		case "王一":
			s.records[i].UpdatedAt = now.AddDate(0, 0, -5)
		case "赵九":
			s.records[i].UpdatedAt = now.AddDate(0, 0, -1)
		}
	}
	_ = s.saveLocked()
	s.mu.Unlock()

	res := s.ListPeople(ListQuery{SortBy: "no_change", Order: "asc"})
	if res.Total != 2 {
		t.Fatalf("expect 2 people, got %d", res.Total)
	}
	if res.Items[0].Name != "赵九" {
		t.Fatalf("expect newer updated person first, got %s", res.Items[0].Name)
	}
}
