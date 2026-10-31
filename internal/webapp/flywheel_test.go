package webapp

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReplayBatchesScoresCapture(t *testing.T) {
	root := t.TempDir()
	dataPath := filepath.Join(root, "data", "records.json")
	cf := captureFile{
		BatchID: "202611011", Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"张三", "李四"}, Aliases: map[string]NameAlias{}},
		RawItems: []OCRItem{
			{Text: "张三", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
			{Text: "李四", Confidence: 0.9, Box: mkRect(50, 100, 130, 120)},
			{Text: "22", Confidence: 0.9, Box: mkRect(400, 100, 450, 120)},
		},
	}
	if err := writeCapture(dataPath, cf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	td := truthDir(root)
	_ = os.MkdirAll(td, 0o755)
	if err := writeTruthCSV(filepath.Join(td, "20261101.csv"), []truthRow{{Name: "张三", Count: "33"}, {Name: "李四", Count: "22"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveManifest(td, truthManifest{Entries: []truthManifestEntry{{Name: "20261101", BatchID: "202611011", Source: "verified"}}}); err != nil {
		t.Fatal(err)
	}

	report, err := ReplayBatches(root)
	if err != nil {
		t.Fatalf("ReplayBatches: %v", err)
	}
	if len(report.Batches) != 1 {
		t.Fatalf("batches=%d", len(report.Batches))
	}
	b := report.Batches[0]
	if b.NameExactRate != 1 || b.WelfareExactRate != 1 || b.RowRecall != 1 {
		t.Fatalf("expected perfect score, got %+v", b)
	}
}

// TestReplayBatchesPenalizesNameError changes one row's raw name to "张三X"
// (the engine's misread). The roster cannot recover it, so it is scored as
// read: the name-string mismatch lowers name_exact. The row's welfare digit is
// still read correctly, and because the misread normalizes to the verified
// "张三ｘ" (half- vs full-width x) the count is still credited — so welfare_exact
// stays 1.
func TestReplayBatchesPenalizesNameError(t *testing.T) {
	root := t.TempDir()
	dataPath := filepath.Join(root, "data", "records.json")
	cf := captureFile{
		BatchID: "202611011", Engine: "paddle", TS: time.Now(),
		RosterSnapshot: rosterSnapshot{Names: []string{"李四"}, Aliases: map[string]NameAlias{}},
		RawItems: []OCRItem{
			{Text: "张三X", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
			{Text: "李四", Confidence: 0.9, Box: mkRect(50, 100, 130, 120)},
			{Text: "22", Confidence: 0.9, Box: mkRect(400, 100, 450, 120)},
		},
	}
	if err := writeCapture(dataPath, cf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	td := truthDir(root)
	_ = os.MkdirAll(td, 0o755)
	if err := writeTruthCSV(filepath.Join(td, "20261101.csv"), []truthRow{{Name: "张三ｘ", Count: "33"}, {Name: "李四", Count: "22"}}); err != nil {
		t.Fatal(err)
	}
	if err := saveManifest(td, truthManifest{Entries: []truthManifestEntry{{Name: "20261101", BatchID: "202611011", Source: "verified"}}}); err != nil {
		t.Fatal(err)
	}

	report, err := ReplayBatches(root)
	if err != nil {
		t.Fatalf("ReplayBatches: %v", err)
	}
	if len(report.Batches) != 1 {
		t.Fatalf("batches=%d", len(report.Batches))
	}
	b := report.Batches[0]
	if b.NameExactRate >= 1 {
		t.Fatalf("misread name should lower name_exact, got %+v", b)
	}
	if b.WelfareExactRate != 1 {
		t.Fatalf("welfare digits should still be exact, got %+v", b)
	}
}

func TestDigitConfusions(t *testing.T) {
	got := digitConfusions("33", "38")
	if got["3→8"] != 1 {
		t.Fatalf("got %v", got)
	}
	if len(digitConfusions("3", "38")) != 0 {
		t.Fatal("unequal length must yield no confusion")
	}
}

func TestDeleteAliasesBySource(t *testing.T) {
	s := newTestStore(t)
	if err := s.AddAlias("herox", "hero", "manual_correction"); err != nil {
		t.Fatal(err)
	}
	if err := s.AddAlias("mage", "mage", ""); err != nil {
		t.Fatal(err)
	}
	n, err := s.DeleteAliasesBySource("manual_correction")
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if got := s.MatchKnownName("herox", rosterMatchThreshold); got == "hero" {
		t.Fatalf("alias should be gone, got %q", got)
	}
}

func TestGenerateErrorsReport(t *testing.T) {
	root := t.TempDir()
	dataPath := filepath.Join(root, "data", "records.json")
	_ = os.MkdirAll(filepath.Dir(dataPath), 0o755)
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r1", Field: "name", Before: "英雄叉", After: "英雄", Source: "edit", RawName: "英雄叉", AutoApplied: true})
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r2", Field: "ocr_text", Before: "33", After: "38", Source: "edit", RawName: "某甲"})
	_ = appendCorrection(dataPath, correction{TS: time.Now(), RecordID: "r3", Field: "name", Before: "某乙x", After: "某乙", Source: "edit", RawName: "某乙x", AutoApplied: false})

	rep, err := GenerateErrorsReport(root)
	if err != nil {
		t.Fatalf("GenerateErrorsReport: %v", err)
	}
	if len(rep.NameErrors) != 2 || len(rep.WelfareErrors) != 1 {
		t.Fatalf("name=%d welfare=%d", len(rep.NameErrors), len(rep.WelfareErrors))
	}
	if rep.DigitConfusions["3→8"] != 1 {
		t.Fatalf("digit confusions=%v", rep.DigitConfusions)
	}
	if len(rep.Pending) != 1 || rep.Pending[0].AutoApplied {
		t.Fatalf("pending=%v", rep.Pending)
	}
	path, err := WriteErrorsReport(root, rep)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("report not written: %v", err)
	}
}
