package webapp

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
)

func TestParseOCRRecordsWithBoxesKeepsRawName(t *testing.T) {
	items := []OCRItem{
		{Text: "张三、", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
		{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
	}
	recs := ParseOCRRecordsWithBoxes(items)
	if len(recs) != 1 {
		t.Fatalf("want 1 record, got %d", len(recs))
	}
	if recs[0].RawName != "张三、" {
		t.Fatalf("RawName=%q, want 张三、", recs[0].RawName)
	}
	if recs[0].Name != model.CleanName("张三、") {
		t.Fatalf("Name=%q, want cleaned", recs[0].Name)
	}
}

func TestWriteCaptureRoundTrip(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data", "records.json")
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	cf := captureFile{
		BatchID: "202611011", Engine: "paddle", TS: time.Now(), ScreenshotPath: "20261101.png",
		RosterSnapshot: rosterSnapshot{Names: []string{"张三"}, Aliases: map[string]NameAlias{}},
		RawItems: []OCRItem{
			{Text: "张三", Confidence: 0.9, Box: mkRect(50, 40, 130, 60)},
			{Text: "33", Confidence: 0.9, Box: mkRect(400, 40, 450, 60)},
		},
		Rows: []captureRow{{
			RecordID: "r1", RowIndex: 0, RawName: "张三", CleanName: "张三", FinalName: "张三",
			WelfareRaw: "33", WelfareFinal: "33", NameConf: 0.9, WelfareConf: 0.9,
		}},
	}
	if err := writeCapture(dataPath, cf, img); err != nil {
		t.Fatalf("writeCapture: %v", err)
	}
	got, err := readCapture(captureFilePath(dataPath, "202611011"))
	if err != nil {
		t.Fatalf("readCapture: %v", err)
	}
	if got.BatchID != "202611011" || len(got.Rows) != 1 || got.Rows[0].WelfareRaw != "33" {
		t.Fatalf("round trip mismatch: %+v", got)
	}
	if len(got.RawItems) != 2 {
		t.Fatalf("raw_items=%d, want 2", len(got.RawItems))
	}
	if _, err := os.Stat(captureAssetPath(dataPath, "202611011")); err != nil {
		t.Fatalf("capture asset missing: %v", err)
	}
}

func TestRecognizeAndStoreWritesCapture(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{result: OCRResult{Engine: "paddle", Items: []OCRItem{
		{Text: "李四", Confidence: 0.88, Box: mkRect(50, 40, 130, 60)},
		{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
		{Text: "张三", Confidence: 0.95, Box: mkRect(50, 100, 130, 120)},
		{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
	}}}
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if _, _, err := a.recognizeAndStore(img, "shot.png", time.Time{}); err != nil {
		t.Fatalf("recognizeAndStore: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(captureDir(a.dataPath), "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("capture files=%v, want 1", files)
	}
	cf, err := readCapture(files[0])
	if err != nil {
		t.Fatalf("readCapture: %v", err)
	}
	if len(cf.Rows) != 2 || cf.Engine != "paddle" {
		t.Fatalf("rows=%d engine=%q", len(cf.Rows), cf.Engine)
	}
	for _, row := range cf.Rows {
		if row.RecordID == "" || row.FinalName == "" {
			t.Fatalf("row missing join key: %+v", row)
		}
	}
}
