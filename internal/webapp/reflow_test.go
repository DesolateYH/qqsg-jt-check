package webapp

import (
	"bytes"
	"encoding/json"
	"image"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShouldAutoReflow(t *testing.T) {
	member := func(norm string) bool { return norm == "hero" || norm == "mage" }

	if !shouldAutoReflow("herox", "hero", member) {
		t.Fatal("raw 非成员、after 是成员：应回灌")
	}
	if shouldAutoReflow("", "hero", member) {
		t.Fatal("拿不到 raw_name：不应回灌")
	}
	if shouldAutoReflow("mage", "hero", member) {
		t.Fatal("raw_name 本身是成员（真人）：不应吞并")
	}
	if shouldAutoReflow("herox", "herox2", member) {
		t.Fatal("after 不是已知成员：不应回灌")
	}
	if shouldAutoReflow("hero", "hero", member) {
		t.Fatal("raw 与 after 同归一：无信息，不应回灌")
	}
}

func TestHandleUpdateAutoReflow(t *testing.T) {
	a, r := newTestApp(t)
	const batch = "202611011"
	_, _ = a.store.Add("英雄", "10", "seed.png") // 让"英雄"成为既有成员
	victim, _ := a.store.AddWithBatch(batch, "英雄叉", "20", "v.png")
	// 该 record 的 capture 行提供引擎原始误读串
	_ = writeCapture(a.dataPath, captureFile{
		BatchID: victim.BatchID, Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"英雄", "英雄叉"}, Aliases: map[string]NameAlias{}},
		Rows:           []captureRow{{RecordID: victim.ID, RawName: "英雄叉", CleanName: "英雄叉", FinalName: "英雄叉"}},
	}, image.NewRGBA(image.Rect(0, 0, 2, 2)))

	body, _ := json.Marshal(updateReq{Name: "英雄", OCRText: "20", Count: victim.Count})
	req := httptest.NewRequest(http.MethodPut, "/api/records/"+victim.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	got := a.store.MatchKnownName("英雄叉", rosterMatchThreshold)
	if got != "英雄" {
		t.Fatalf("alias not learned: MatchKnownName=%q", got)
	}
	var logged bool
	for _, c := range readCorrectionLines(t, a.dataPath) {
		if c.Source == "edit" && c.Field == "name" && c.AutoApplied {
			logged = true
		}
	}
	if !logged {
		t.Fatal("auto-applied correction should be flagged")
	}
}

// TestHandleUpdateNoReflowNonMemberTarget is the反例: renaming the record to a
// brand-new (non-member) name must not swallow the raw misread string.
func TestHandleUpdateNoReflowNonMemberTarget(t *testing.T) {
	a, r := newTestApp(t)
	const batch = "202611012"
	_, _ = a.store.Add("英雄", "10", "seed.png")
	victim, _ := a.store.AddWithBatch(batch, "英雄叉", "20", "v.png")
	_ = writeCapture(a.dataPath, captureFile{
		BatchID: victim.BatchID, Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"英雄", "英雄叉"}, Aliases: map[string]NameAlias{}},
		Rows:           []captureRow{{RecordID: victim.ID, RawName: "英雄叉", CleanName: "英雄叉", FinalName: "英雄叉"}},
	}, image.NewRGBA(image.Rect(0, 0, 2, 2)))

	body, _ := json.Marshal(updateReq{Name: "英雄乙", OCRText: "20", Count: victim.Count})
	req := httptest.NewRequest(http.MethodPut, "/api/records/"+victim.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	if got := a.store.MatchKnownName("英雄叉", rosterMatchThreshold); got != "英雄叉" {
		t.Fatalf("non-member target must not swallow raw: MatchKnownName=%q", got)
	}
	for _, c := range readCorrectionLines(t, a.dataPath) {
		if c.AutoApplied {
			t.Fatalf("no correction should be auto-applied: %+v", c)
		}
	}
}
