package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

// newEngineTestApp wires a real *OCRService so the switch logic under the
// handlers is the production code, not a fake.
func newEngineTestApp(t *testing.T, svc *OCRService) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := NewStore(filepath.Join(t.TempDir(), "records.json"))
	if err := store.Load(); err != nil {
		t.Fatalf("load store failed: %v", err)
	}
	a := &App{store: store, ocr: svc, dataPath: store.filePath}
	r := gin.New()
	a.mountAPI(r)
	return r
}

func getEngine(t *testing.T, r *gin.Engine) (string, bool) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/ocr/engine", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get engine status: %d", w.Code)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Engine           string `json:"engine"`
			TencentAvailable bool   `json:"tencentAvailable"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Data.Engine, resp.Data.TencentAvailable
}

func putEngine(t *testing.T, r *gin.Engine, engine string) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"engine": engine})
	req := httptest.NewRequest(http.MethodPut, "/api/ocr/engine", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestEngineAPIWithTencentConfigured(t *testing.T) {
	svc := &OCRService{tencent: &fakeTencent{}}
	r := newEngineTestApp(t, svc)

	engine, available := getEngine(t, r)
	if engine != enginePaddle || !available {
		t.Fatalf("initial state: engine=%q available=%v", engine, available)
	}

	if w := putEngine(t, r, engineTencent); w.Code != http.StatusOK {
		t.Fatalf("switch to tencent: %d %s", w.Code, w.Body.String())
	}
	engine, _ = getEngine(t, r)
	if engine != engineTencent {
		t.Fatalf("engine after switch: %q", engine)
	}

	if w := putEngine(t, r, enginePaddle); w.Code != http.StatusOK {
		t.Fatalf("switch back: %d", w.Code)
	}
}

func TestEngineAPIRejectsInvalidAndUnavailable(t *testing.T) {
	svc := &OCRService{} // no tencent credentials
	r := newEngineTestApp(t, svc)

	if _, available := getEngine(t, r); available {
		t.Fatal("tencentAvailable must be false without credentials")
	}
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusBadRequest {
		t.Fatalf("tencent without creds must 400, got %d", w.Code)
	}
	if w := putEngine(t, r, "nope"); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown engine must 400, got %d", w.Code)
	}
}

func TestEngineAPIDegradesWithoutSwitcher(t *testing.T) {
	// fakeOCR (handlers_test.go) does not implement engineSwitcher.
	_, r := newTestApp(t)

	engine, available := getEngine(t, r)
	if engine != enginePaddle || available {
		t.Fatalf("non-switchable ocr: engine=%q available=%v", engine, available)
	}
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusBadRequest {
		t.Fatalf("non-switchable ocr PUT must 400, got %d", w.Code)
	}
}
