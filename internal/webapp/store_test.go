package webapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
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

func TestLoadRekeysAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")

	// Persist a store snapshot with an *orphan* alias — its CanonicalName
	// "李四" has no backing Record, so rebuildCounterLocked won't synthesize
	// a fresh entry for it. This forces the alias loop in Load() to be the
	// only path that can place the alias into the in-memory index, exposing
	// any rekey bug.
	persisted := model.PersistedData{
		Records: []Record{
			{ID: "r1", Name: "张三", OCRText: "40", Count: 1,
				CreatedAt: time.Now(), UpdatedAt: time.Now()},
		},
		Aliases: []NameAlias{
			{
				AliasName:      "《李四",
				NormalizedName: "《李四", // stale: pre-CleanName key
				CanonicalName:  "李四",  // no record with this name
				HitCount:       3,
				LastScore:      1.0,
				UpdatedAt:      time.Now(),
			},
		},
	}
	b, err := json.Marshal(persisted)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	freshNorm := normalizeName("《李四") // expect "李四"
	if freshNorm == "" {
		t.Fatalf("normalizeName empty")
	}
	if freshNorm == "《李四" {
		t.Fatalf("normalizeName did not strip 《; got %q", freshNorm)
	}

	// The orphan alias must be re-keyed under the fresh norm so future
	// lookups via NormalizeName hit it.
	canonical, ok := s.aliasToCanonical[freshNorm]
	if !ok {
		t.Fatalf("orphan alias not rekeyed: aliasToCanonical[%q] missing; aliasToCanonical=%#v",
			freshNorm, s.aliasToCanonical)
	}
	if canonical != "李四" {
		t.Fatalf("canonical = %q, want %q", canonical, "李四")
	}

	// Stale key must be absent from BOTH maps. This is the assertion that
	// would fail before the alias-loop fix: rebuildCounterLocked clears
	// aliasToCanonical but leaves s.aliases populated with the stale key.
	if _, ok := s.aliasToCanonical["《李四"]; ok {
		t.Fatalf("stale alias key %q still present in aliasToCanonical", "《李四")
	}
	if _, ok := s.aliases["《李四"]; ok {
		t.Fatalf("stale alias key %q still present in aliases", "《李四")
	}
	// Fresh key should also exist in s.aliases.
	if _, ok := s.aliases[freshNorm]; !ok {
		t.Fatalf("fresh alias key %q missing from aliases map", freshNorm)
	}
}

func TestResolveCanonical_OldNameMatchesNew(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")
	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	// Step 1: insert a record under the OLD bracketed name.
	if _, err := s.Add("《嫣然", "40", "/tmp/a.png"); err != nil {
		t.Fatalf("add 1: %v", err)
	}
	// Step 2: insert what OCR would now produce — the cleaned name.
	added, err := s.Add("嫣然", "41", "/tmp/b.png")
	if err != nil {
		t.Fatalf("add 2: %v", err)
	}
	// Add should have routed the new name through alias-merge to the
	// existing canonical.
	if added.Name != "《嫣然" {
		t.Fatalf("new record canonical = %q, want %q (auto-merge to old canonical)", added.Name, "《嫣然")
	}
}

func TestReloadDoesNotAccumulateAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")
	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("first load: %v", err)
	}

	// Add a record so an alias is created.
	if _, err := s.Add("张三", "10", "/tmp/a.png"); err != nil {
		t.Fatalf("add: %v", err)
	}

	beforeReload := len(s.aliases)
	if beforeReload == 0 {
		t.Fatalf("expected at least one alias after Add, got 0")
	}

	// Reload the store from the same file twice. s.aliases must not
	// double on each Reload — the explicit reset at the top of Load()
	// guards against the accumulation bug fixed in commit 39c3bc9.
	for i := 0; i < 3; i++ {
		if err := s.Reload(); err != nil {
			t.Fatalf("reload %d: %v", i, err)
		}
		if got := len(s.aliases); got != beforeReload {
			t.Fatalf("reload %d: alias count = %d, want %d (accumulation regression)", i, got, beforeReload)
		}
	}
}

func TestBatchIDLifecycle(t *testing.T) {
	s := newTestStore(t)
	now := time.Date(2026, 7, 9, 22, 0, 0, 0, time.Local)
	day := now.Format("20060102")

	// First run of the day.
	b1 := s.NewBatchID(now)
	if b1 != day+"1" {
		t.Fatalf("first batch id = %q, want %q", b1, day+"1")
	}
	r1, _ := s.AddWithBatch(b1, "alice", "10", "a.png")
	r2, _ := s.AddWithBatch(b1, "bob", "11", "a.png")
	if r1.BatchID != b1 || r2.BatchID != b1 {
		t.Fatalf("rows of one run must share the batch id: %q %q", r1.BatchID, r2.BatchID)
	}

	// Second run of the same day: everyone captured gets the SAME new id,
	// regardless of how many times each person appeared before.
	b2 := s.NewBatchID(now)
	if b2 != day+"2" {
		t.Fatalf("second batch id = %q, want %q", b2, day+"2")
	}
	r3, _ := s.AddWithBatch(b2, "alice", "12", "b.png")
	if r3.BatchID != b2 {
		t.Fatalf("alice's second record batch = %q, want %q", r3.BatchID, b2)
	}

	ids := s.DistinctBatchIDs()
	if len(ids) != 2 || ids[0] != b2 || ids[1] != b1 {
		t.Fatalf("distinct ids = %v, want [%s %s]", ids, b2, b1)
	}

	// Deleting a batch removes exactly that run.
	deleted, err := s.DeleteByBatchID(b1)
	if err != nil {
		t.Fatalf("delete batch failed: %v", err)
	}
	if deleted != 2 {
		t.Fatalf("deleted = %d, want 2", deleted)
	}
	res := s.List(ListQuery{})
	if len(res.Items) != 1 || res.Items[0].BatchID != b2 {
		t.Fatalf("remaining records wrong: %+v", res.Items)
	}
}

func TestBatchIDBackfillLegacyRecords(t *testing.T) {
	p := filepath.Join(t.TempDir(), "records.json")
	mk := func(name string, at time.Time) model.Record {
		return model.Record{
			ID: model.NewID(), Name: name, OCRText: "1", Count: 1,
			CreatedAt: at, UpdatedAt: at,
		}
	}
	d1 := time.Date(2026, 7, 8, 10, 0, 0, 0, time.Local)
	d2 := time.Date(2026, 7, 8, 14, 0, 0, 0, time.Local) // same day, later run
	d3 := time.Date(2026, 7, 9, 9, 0, 0, 0, time.Local)  // next day
	data := model.PersistedData{Records: []model.Record{
		mk("a", d1), mk("b", d1.Add(3*time.Second)),
		mk("a", d2), mk("c", d2.Add(5*time.Second)),
		mk("a", d3),
	}}
	b, _ := json.Marshal(data)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	s := NewStore(p)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	res := s.List(ListQuery{SortBy: "created_at", Order: "asc"})
	got := make([]string, 0, len(res.Items))
	for _, r := range res.Items {
		got = append(got, r.BatchID)
	}
	want := []string{"202607081", "202607081", "202607082", "202607082", "202607091"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("backfill ids = %v, want %v", got, want)
		}
	}

	// Backfill must be persisted so it does not depend on load order again.
	s2 := NewStore(p)
	if err := s2.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if s2.NewBatchID(d3) != "202607092" {
		t.Fatalf("next batch id after backfill = %q, want 202607092", s2.NewBatchID(d3))
	}
}
