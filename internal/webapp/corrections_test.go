package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAppendCorrectionAppends(t *testing.T) {
	dir := t.TempDir()
	dataPath := filepath.Join(dir, "data", "records.json")
	for i, before := range []string{"33", "22"} {
		if err := appendCorrection(dataPath, correction{
			TS: time.Now(), RecordID: "r" + strconv.Itoa(i), Field: "ocr_text",
			Before: before, After: "44", Source: "edit",
		}); err != nil {
			t.Fatalf("appendCorrection: %v", err)
		}
	}
	lines := readCorrectionLines(t, dataPath)
	if len(lines) != 2 || lines[0].Before != "33" || lines[1].Before != "22" {
		t.Fatalf("unexpected lines: %+v", lines)
	}
}

func TestStoreGet(t *testing.T) {
	s := newTestStore(t)
	r, _ := s.Add("hero", "33", "a.png")
	got, ok := s.Get(r.ID)
	if !ok || got.Name != "hero" {
		t.Fatalf("Get(%s)=%+v ok=%v", r.ID, got, ok)
	}
	if _, ok := s.Get("missing"); ok {
		t.Fatalf("Get(missing) should be false")
	}
}

func TestHandleUpdateRecordsCorrections(t *testing.T) {
	a, r := newTestApp(t)
	rec, _ := a.store.Add("hero", "33", "a.png")
	body, _ := json.Marshal(updateReq{Name: "hero", OCRText: "44", Count: rec.Count})
	req := httptest.NewRequest(http.MethodPut, "/api/records/"+rec.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}
	lines := readCorrectionLines(t, a.dataPath)
	var found bool
	for _, c := range lines {
		if c.Source == "edit" && c.Field == "ocr_text" && c.Before == "33" && c.After == "44" {
			found = true
		}
		if c.Field == "name" {
			t.Fatalf("unchanged name must not be logged: %+v", c)
		}
	}
	if !found {
		t.Fatalf("missing ocr_text correction: %+v", lines)
	}
}

func readCorrectionLines(t *testing.T, dataPath string) []correction {
	t.Helper()
	b, err := os.ReadFile(correctionsFilePath(dataPath))
	if err != nil {
		t.Fatalf("read corrections: %v", err)
	}
	var out []correction
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var c correction
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatalf("unmarshal %q: %v", line, err)
		}
		out = append(out, c)
	}
	return out
}
