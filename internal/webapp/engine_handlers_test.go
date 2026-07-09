package webapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// newEngineTestApp wires a real *OCRService so the switch logic under the
// handlers is the production code, not a fake.
func newEngineTestApp(t *testing.T, svc *OCRService) *gin.Engine {
	t.Helper()
	return newEngineTestAppWithSettings(t, svc, NewSettingsStore(filepath.Join(t.TempDir(), "settings.json")))
}

func newEngineTestAppWithSettings(t *testing.T, svc *OCRService, settings *SettingsStore) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := NewStore(filepath.Join(t.TempDir(), "records.json"))
	if err := store.Load(); err != nil {
		t.Fatalf("load store failed: %v", err)
	}
	a := &App{store: store, ocr: svc, dataPath: store.filePath, settings: settings}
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

func getConfig(t *testing.T, r *gin.Engine) map[string]any {
	t.Helper()
	var resp struct {
		Data map[string]any `json:"data"`
	}
	raw := getConfigRaw(t, r)
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Data
}

func getConfigRaw(t *testing.T, r *gin.Engine) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/ocr/config", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get config status: %d", w.Code)
	}
	return w.Body.String()
}

func putConfig(t *testing.T, r *gin.Engine, body map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPut, "/api/ocr/config", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestConfigAPILifecycle(t *testing.T) {
	svc := NewOCRService("")
	store := NewSettingsStore(filepath.Join(t.TempDir(), "settings.json"))
	r := newEngineTestAppWithSettings(t, svc, store)

	data := getConfig(t, r)
	if data["configured"].(bool) || data["tencentAvailable"].(bool) {
		t.Fatalf("initial config: %+v", data)
	}

	// 首次配置缺 key → 400
	if w := putConfig(t, r, map[string]string{"secret_id": "AKIDabcdefgh1234"}); w.Code != http.StatusBadRequest {
		t.Fatalf("first-time config without key must 400, got %d", w.Code)
	}
	// id 空 key 非空 → 400
	if w := putConfig(t, r, map[string]string{"secret_key": "sk"}); w.Code != http.StatusBadRequest {
		t.Fatalf("key without id must 400, got %d", w.Code)
	}
	// 正常配置
	if w := putConfig(t, r, map[string]string{"secret_id": "AKIDabcdefgh1234", "secret_key": "sk-1"}); w.Code != http.StatusOK {
		t.Fatalf("configure: %d %s", w.Code, w.Body.String())
	}
	data = getConfig(t, r)
	if !data["configured"].(bool) || !data["tencentAvailable"].(bool) {
		t.Fatalf("after configure: %+v", data)
	}
	if data["secretIdMasked"] != "AKID****1234" {
		t.Fatalf("mask: %v", data["secretIdMasked"])
	}
	if data["region"] != "ap-guangzhou" {
		t.Fatalf("region default: %v", data["region"])
	}
	// 响应绝不含明文
	raw := getConfigRaw(t, r)
	if strings.Contains(raw, "sk-1") || strings.Contains(raw, "AKIDabcdefgh1234") {
		t.Fatalf("response leaks secrets: %s", raw)
	}
	// 留空 key 改 region → key 保留
	if w := putConfig(t, r, map[string]string{"secret_id": "AKIDabcdefgh1234", "region": "ap-shanghai"}); w.Code != http.StatusOK {
		t.Fatalf("update region: %d %s", w.Code, w.Body.String())
	}
	cfg, err := store.Load()
	if err != nil {
		t.Fatalf("load settings: %v", err)
	}
	if cfg.TencentSecretKey != "sk-1" || cfg.TencentRegion != "ap-shanghai" {
		t.Fatalf("key must be kept: %+v", cfg)
	}
	// 切到腾讯 → engine 持久化
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusOK {
		t.Fatalf("switch: %d", w.Code)
	}
	cfg, _ = store.Load()
	if cfg.Engine != engineTencent {
		t.Fatalf("engine must persist: %+v", cfg)
	}
	// 清除凭证 → 引擎回退且持久化
	if w := putConfig(t, r, map[string]string{}); w.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", w.Code, w.Body.String())
	}
	cfg, _ = store.Load()
	if cfg.TencentSecretID != "" || cfg.TencentSecretKey != "" || cfg.Engine != enginePaddle {
		t.Fatalf("after clear: %+v", cfg)
	}
	if svc.TencentAvailable() || svc.Engine() != enginePaddle {
		t.Fatalf("service after clear: available=%v engine=%q", svc.TencentAvailable(), svc.Engine())
	}
}

func TestMaskSecretID(t *testing.T) {
	cases := map[string]string{
		"":                 "",
		"short":            "********",
		"12345678":         "********",
		"AKIDabcdefgh1234": "AKID****1234",
	}
	for in, want := range cases {
		if got := maskSecretID(in); got != want {
			t.Fatalf("mask(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestApplySettings(t *testing.T) {
	svc := NewOCRService("")
	applySettings(svc, Settings{Engine: engineTencent, TencentSecretID: "id", TencentSecretKey: "key"})
	if !svc.TencentAvailable() || svc.Engine() != engineTencent {
		t.Fatalf("apply: available=%v engine=%q", svc.TencentAvailable(), svc.Engine())
	}

	fresh := NewOCRService("")
	applySettings(fresh, Settings{Engine: engineTencent}) // 引擎要求腾讯但无凭证
	if fresh.Engine() != enginePaddle {
		t.Fatalf("engine without creds must stay paddle, got %q", fresh.Engine())
	}
}
