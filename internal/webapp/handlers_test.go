package webapp

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

type fakeOCR struct {
	result OCRResult
	err    error
}

func (f fakeOCR) Recognize(img image.Image) (OCRResult, error) {
	return f.result, f.err
}

type fakeScreenshot struct {
	img  image.Image
	path string
	buf  []byte
	err  error
}

func (f fakeScreenshot) Capture() (image.Image, string, []byte, error) {
	return f.img, f.path, f.buf, f.err
}

func newTestApp(t *testing.T) (*App, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tempDir := t.TempDir()
	store := NewStore(filepath.Join(tempDir, "records.json"))
	if err := store.Load(); err != nil {
		t.Fatalf("load store failed: %v", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	screenshotPath := filepath.Join(tempDir, "test.png")
	_ = os.WriteFile(screenshotPath, b.Bytes(), 0o644)
	a := &App{
		store:      store,
		ocr:        fakeOCR{result: OCRResult{Name: "hero", OCRText: "hero 10"}},
		screenshot: fakeScreenshot{img: img, path: screenshotPath, buf: b.Bytes()},
		dataPath:   store.filePath,
		settings:   NewSettingsStore(filepath.Join(tempDir, "settings.json")),
	}
	r := gin.New()
	a.mountAPI(r)
	return a, r
}

func TestListUpdateTimelineAndBatch(t *testing.T) {
	a, r := newTestApp(t)
	r1, _ := a.store.Add("hero", "txt", "a.png")
	r2, _ := a.store.Add("hero", "txt2", "b.png")
	_, _ = a.store.Add("mage", "txt3", "c.png")

	req := httptest.NewRequest(http.MethodGet, "/api/records?page=1&page_size=20&name=hero&fuzzy=true", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list status: %d", w.Code)
	}

	body, _ := json.Marshal(updateReq{Name: "hero_rename", Count: 10})
	req = httptest.NewRequest(http.MethodPut, "/api/records/"+r1.ID, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/records/timeline?name=hero&fuzzy=true", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("timeline status: %d", w.Code)
	}

	batch, _ := json.Marshal(batchReq{IDs: []string{r1.ID, r2.ID}})
	req = httptest.NewRequest(http.MethodPost, "/api/records/batch/reset", bytes.NewReader(batch))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("reset status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/records/batch/export", bytes.NewReader(batch))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("export status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/records/batch", bytes.NewReader(batch))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status: %d", w.Code)
	}
}

func TestUpdateBadRequest(t *testing.T) {
	_, r := newTestApp(t)
	req := httptest.NewRequest(http.MethodPut, "/api/records/not-found", bytes.NewReader([]byte("x")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expect 400, got %d", w.Code)
	}
}

func TestScreenshotAndOCRHandlers(t *testing.T) {
	_, r := newTestApp(t)

	req := httptest.NewRequest(http.MethodPost, "/api/screenshot", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("screenshot status: %d", w.Code)
	}
	if w.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("invalid content type: %s", w.Header().Get("Content-Type"))
	}

	req = httptest.NewRequest(http.MethodPost, "/api/ocr", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("ocr status: %d", w.Code)
	}
}

func TestManualAddPeopleAndResetAll(t *testing.T) {
	_, r := newTestApp(t)

	manual, _ := json.Marshal(manualAddReq{Name: "manual_user", OCRText: "18"})
	req := httptest.NewRequest(http.MethodPost, "/api/records/manual", bytes.NewReader(manual))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("manual add status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/people?name=manual_user&fuzzy=false", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("people status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/records/clear", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clear all status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/people?name=manual_user&fuzzy=false", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("people after clear status: %d", w.Code)
	}
	var resp APIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	m, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("invalid data type")
	}
	total, ok := m["total"].(float64)
	if !ok || int(total) != 0 {
		t.Fatalf("expect total=0 after clear")
	}
}

func TestDeleteImages(t *testing.T) {
	a, r := newTestApp(t)
	dataDir := filepath.Dir(a.dataPath)
	baseDir := filepath.Dir(dataDir)

	mkImage := func(dir, name string) string {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir failed: %v", err)
		}
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("png"), 0o644); err != nil {
			t.Fatalf("write file failed: %v", err)
		}
		return p
	}

	shot := mkImage(filepath.Join(dataDir, "screenshots"), "20260710_abc.png")
	upload := mkImage(filepath.Join(dataDir, "uploads"), "up.png")
	rootImg := mkImage(baseDir, "20260710.png")
	keep := mkImage(filepath.Join(dataDir, "screenshots"), "keep.png")

	body, _ := json.Marshal(map[string][]string{"paths": {
		"screenshots/20260710_abc.png",
		"uploads/up.png",
		"root/20260710.png",
	}})
	req := httptest.NewRequest(http.MethodPost, "/api/image/delete", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("delete status: %d, body: %s", w.Code, w.Body.String())
	}
	var resp APIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	data, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("invalid data type")
	}
	if deleted, _ := data["deleted"].(float64); int(deleted) != 3 {
		t.Fatalf("expect deleted=3, got %v", data["deleted"])
	}
	for _, p := range []string{shot, upload, rootImg} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expect %s removed, stat err: %v", p, err)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("expect keep.png untouched: %v", err)
	}
}

func TestDeleteImagesRejectsUnsafePaths(t *testing.T) {
	a, r := newTestApp(t)
	dataDir := filepath.Dir(a.dataPath)

	// A sensitive non-image file that must survive traversal attempts.
	if err := os.WriteFile(filepath.Join(dataDir, "secret.json"), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write secret failed: %v", err)
	}

	for _, p := range []string{
		"screenshots/../secret.json",
		"../secret.json",
		"secret.json",
		"root/data/secret.json",
		"screenshots/not-image.txt",
	} {
		body, _ := json.Marshal(map[string][]string{"paths": {p}})
		req := httptest.NewRequest(http.MethodPost, "/api/image/delete", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("path %q status: %d", p, w.Code)
		}
		var resp APIResponse
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response failed: %v", err)
		}
		data, ok := resp.Data.(map[string]interface{})
		if !ok {
			t.Fatalf("invalid data type")
		}
		if deleted, _ := data["deleted"].(float64); int(deleted) != 0 {
			t.Fatalf("path %q: expect deleted=0, got %v", p, data["deleted"])
		}
		failed, ok := data["failed"].([]interface{})
		if !ok || len(failed) != 1 {
			t.Fatalf("path %q: expect 1 failed entry, got %v", p, data["failed"])
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "secret.json")); err != nil {
		t.Fatalf("secret.json must not be deleted: %v", err)
	}
}

func TestDeleteImagesEmptyPaths(t *testing.T) {
	_, r := newTestApp(t)
	req := httptest.NewRequest(http.MethodPost, "/api/image/delete", bytes.NewReader([]byte(`{"paths":[]}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expect 400 for empty paths, got %d", w.Code)
	}
}

func TestAliasesAndMergeAuditsHandlers(t *testing.T) {
	a, r := newTestApp(t)
	_, _ = a.store.Add("张三丰", "10", "1.png")
	_, _ = a.store.Add(" 张三丰 ", "11", "2.png")
	_, _ = a.store.Add("张山丰", "12", "3.png")

	req := httptest.NewRequest(http.MethodGet, "/api/aliases?name=张三丰&fuzzy=true", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("aliases status: %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/merge-audits?decision=auto_merge", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("merge audits status: %d", w.Code)
	}
}

func TestPeopleFilterByRecentUnchangedBatches(t *testing.T) {
	a, r := newTestApp(t)
	_, _ = a.store.Add("same_user", "20", "1.png")
	_, _ = a.store.Add("same_user", "20", "2.png")
	_, _ = a.store.Add("changed_user", "30", "3.png")
	_, _ = a.store.Add("changed_user", "31", "4.png")

	req := httptest.NewRequest(http.MethodGet, "/api/people?unchanged_days=2", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("people filter status: %d", w.Code)
	}

	var resp APIResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	data, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("invalid data type")
	}
	total, ok := data["total"].(float64)
	if !ok || int(total) != 1 {
		t.Fatalf("expect total=1, got %v", data["total"])
	}
}

// TestImageURLFor covers the mapping from a stored screenshot path (absolute,
// as the screenshot service writes it) to the form GET /api/image accepts.
func TestImageURLFor(t *testing.T) {
	a, _ := newTestApp(t)
	root := t.TempDir()
	outside := t.TempDir()
	a.dataPath = filepath.Join(root, "data", "records.json")

	cases := []struct{ in, want string }{
		{"", ""},
		{filepath.Join(root, "data", "screenshots", "20261101_ab.png"), "screenshots/20261101_ab.png"},
		{filepath.Join(root, "data", "uploads", "up.png"), "uploads/up.png"},
		{filepath.Join(root, "20261101.png"), "root/20261101.png"},
		{"20261101.png", "root/20261101.png"},
		{filepath.Join(outside, "x.png"), ""},
	}
	for _, tc := range cases {
		if got := a.imageURLFor(tc.in); got != tc.want {
			t.Errorf("imageURLFor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
