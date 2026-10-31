package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTruthCSVName(t *testing.T) {
	if got := truthCSVName("202611011", 1); got != "20261101.csv" {
		t.Fatalf("single batch got %q", got)
	}
	if got := truthCSVName("202611011", 2); got != "truth_202611011.csv" {
		t.Fatalf("multi batch got %q", got)
	}
}

func TestHandleVerifyBatchWritesTruth(t *testing.T) {
	a, r := newTestApp(t)
	root := t.TempDir()
	a.dataPath = filepath.Join(root, "data", "records.json")
	if err := os.MkdirAll(filepath.Dir(a.dataPath), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _ = a.store.AddWithBatch("202611011", "张三", "33", "s.png")
	_, _ = a.store.AddWithBatch("202611011", "李四", "22", "s.png")
	// 预先放好 capture 阶段的裁剪图
	if err := os.MkdirAll(filepath.Dir(captureAssetPath(a.dataPath, "202611011")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(captureAssetPath(a.dataPath, "202611011"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"batch_id": "202611011"})
	req := httptest.NewRequest(http.MethodPost, "/api/records/verify-batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}

	csvPath := filepath.Join(truthDir(root), "20261101.csv")
	rows, err := loadTruthCSV(csvPath)
	if err != nil {
		t.Fatalf("truth csv: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("truth rows=%d, want 2", len(rows))
	}
	// 真值列必须是 welfare 值（Record.OCRText），不是 Record.Count
	for _, row := range rows {
		if row.Count != "33" && row.Count != "22" {
			t.Fatalf("truth count=%q looks like a batch ordinal, not welfare", row.Count)
		}
	}
	if _, err := os.Stat(filepath.Join(truthDir(root), "assets", "202611011.png")); err != nil {
		t.Fatalf("truth asset missing: %v", err)
	}
	m, ok, err := loadManifest(truthDir(root))
	if err != nil || !ok || len(m.Entries) != 1 || m.Entries[0].BatchID != "202611011" {
		t.Fatalf("manifest=%+v ok=%v err=%v", m, ok, err)
	}
	verified, _ := loadVerifiedBatches(a.dataPath)
	if len(verified) != 1 || verified[0] != "202611011" {
		t.Fatalf("verified=%v", verified)
	}
}

func TestVerifyTwoBatchesSameDayKeepsBoth(t *testing.T) {
	a, r := newTestApp(t)
	root := t.TempDir()
	a.dataPath = filepath.Join(root, "data", "records.json")
	_ = os.MkdirAll(filepath.Dir(a.dataPath), 0o755)
	_, _ = a.store.AddWithBatch("202611011", "张三", "33", "s.png")
	_, _ = a.store.AddWithBatch("202611012", "李四", "22", "s.png")

	for _, batch := range []string{"202611011", "202611012"} {
		body, _ := json.Marshal(map[string]string{"batch_id": batch})
		req := httptest.NewRequest(http.MethodPost, "/api/records/verify-batch", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("verify %s status=%d", batch, w.Code)
		}
	}
	entries, _ := os.ReadDir(truthDir(root))
	csvCount := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".csv") {
			csvCount++
		}
	}
	if csvCount != 2 {
		t.Fatalf("csv files=%d, want 2", csvCount)
	}
}
