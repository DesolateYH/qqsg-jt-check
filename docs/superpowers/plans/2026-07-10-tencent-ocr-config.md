# 页面内配置腾讯云凭证实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 腾讯云凭证与引擎选择改为页面内配置，持久化到 `data/settings.json`，保存即热更新；移除腾讯相关环境变量逻辑。

**Architecture:** 新增 `SettingsStore`（原子写 JSON）作为凭证唯一事实来源；`OCRService.ConfigureTencent` 热替换腾讯客户端；`GET/PUT /api/ocr/config` 承载配置读写（SecretKey 永不回传）；前端 modal 配置对话框。

**Tech Stack:** Go 1.25、Gin、原生 JS。

**规格：** `docs/superpowers/specs/2026-07-10-tencent-ocr-config-design.md`
**分支：** worktree `tencent-ocr-config`（基于 master `cfed529`）

**设计微调（相对规格 §3）：** 凭证值（id/region）的展示数据直接从 `SettingsStore` 读取，不在 `OCRService` 里冗余保存，故不实现 `TencentCredentials()` 方法——单一事实来源，规格文档同步修订。

---

## 文件结构总览

| 文件 | 操作 | 职责 |
|---|---|---|
| `internal/webapp/settings.go` | 新建 | `Settings` 结构与 `SettingsStore`（Load/Save） |
| `internal/webapp/settings_test.go` | 新建 | 存储单测 |
| `internal/webapp/ocr.go` | 修改 | 移除环境变量；`engineMu`→`mu` 并覆盖 `tencent`；`ConfigureTencent` |
| `internal/webapp/ocr_test.go` | 修改 | 删环境变量测试，加 `ConfigureTencent` 测试 |
| `internal/webapp/engine_handlers.go` | 修改 | `tencentConfigurer` 接口、`maskSecretID`、config GET/PUT、engine PUT 持久化、`applySettings` |
| `internal/webapp/engine_handlers_test.go` | 修改 | config API 测试、engine 持久化测试 |
| `internal/webapp/handlers_test.go` | 修改 | `newTestApp` 注入 settings store |
| `internal/webapp/server.go` | 修改 | `App.settings` 字段、启动加载、注册路由 |
| `internal/webapp/static/index.html` | 修改 | 配置按钮 + modal + JS |
| `.gitignore` | 修改 | 忽略 `data/settings.json` |
| `README.md` | 修改 | 配置说明改版 |
| `docs/superpowers/specs/...-design.md` | 修改 | §3 移除 `TencentCredentials()` |

---

### Task 1: SettingsStore

**Files:** Create `internal/webapp/settings.go`、`internal/webapp/settings_test.go`；Modify `.gitignore`

- [ ] **Step 1: 失败测试** `settings_test.go`：

```go
package webapp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSettingsStoreRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := NewSettingsStore(path)

	cfg, err := s.Load()
	if err != nil {
		t.Fatalf("load missing file: %v", err)
	}
	if cfg != (Settings{}) {
		t.Fatalf("missing file must load zero value, got %+v", cfg)
	}

	want := Settings{Engine: "tencent", TencentSecretID: "AKIDxxxxyyyy", TencentSecretKey: "sk", TencentRegion: "ap-shanghai"}
	if err := s.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got != want {
		t.Fatalf("roundtrip: %+v != %+v", got, want)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("settings file must be 0600, got %o", perm)
		}
	}
}

func TestSettingsStoreCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSettingsStore(path).Load(); err == nil {
		t.Fatal("corrupt file must return error")
	}
}
```

- [ ] **Step 2: 确认失败** `go test ./internal/webapp/ -run TestSettingsStore`，预期 `undefined: NewSettingsStore`
- [ ] **Step 3: 实现** `settings.go`：

```go
package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Settings is the on-disk page-configured state. The file lives outside git
// (data/settings.json, gitignored) because it holds cloud credentials.
type Settings struct {
	Engine           string `json:"engine,omitempty"`
	TencentSecretID  string `json:"tencent_secret_id,omitempty"`
	TencentSecretKey string `json:"tencent_secret_key,omitempty"`
	TencentRegion    string `json:"tencent_region,omitempty"`
}

type SettingsStore struct {
	mu   sync.Mutex
	path string
}

func NewSettingsStore(path string) *SettingsStore {
	return &SettingsStore{path: path}
}

// Load returns the zero value (no error) when the file does not exist yet.
func (s *SettingsStore) Load() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg Settings
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Settings{}, fmt.Errorf("parse settings: %w", err)
	}
	return cfg, nil
}

// Save writes atomically (temp file + rename) with 0600 perms.
func (s *SettingsStore) Save(cfg Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
```

`.gitignore` 的 `# Data` 段追加一行 `data/settings.json`。

- [ ] **Step 4: 通过** `go test ./internal/webapp/ -run TestSettingsStore -v`
- [ ] **Step 5: Commit** `git add internal/webapp/settings.go internal/webapp/settings_test.go .gitignore && git commit -m "feat(webapp): SettingsStore 本地配置存储"`

### Task 2: OCRService 热更新与环境变量移除

**Files:** Modify `internal/webapp/ocr.go`、`internal/webapp/ocr_test.go`、规格文档

- [ ] **Step 1: 失败测试**——`ocr_test.go` 删除 `TestNewOCRServiceEngineFromEnv` 整个函数，替换为：

```go
func TestConfigureTencent(t *testing.T) {
	s := NewOCRService("")
	if s.TencentAvailable() {
		t.Fatal("fresh service must not have tencent")
	}

	if _, err := s.ConfigureTencent("id-only", "", ""); err == nil {
		t.Fatal("missing key must error")
	}

	reset, err := s.ConfigureTencent("test-id", "test-key", "")
	if err != nil || reset {
		t.Fatalf("configure: reset=%v err=%v", reset, err)
	}
	if !s.TencentAvailable() {
		t.Fatal("tencent must be available after configure")
	}
	if err := s.SetEngine(engineTencent); err != nil {
		t.Fatalf("switch: %v", err)
	}

	reset, err = s.ConfigureTencent("", "", "")
	if err != nil {
		t.Fatalf("clear: %v", err)
	}
	if !reset {
		t.Fatal("clearing creds while on tencent must reset engine")
	}
	if s.TencentAvailable() || s.Engine() != enginePaddle {
		t.Fatalf("after clear: available=%v engine=%q", s.TencentAvailable(), s.Engine())
	}
}
```

- [ ] **Step 2: 确认失败**（`undefined: ConfigureTencent`）
- [ ] **Step 3: 实现**：
  - `NewOCRService` 还原为只设 `lang`/`client`/`engine: enginePaddle`（删除全部 `TENCENT_*`、`OCR_ENGINE` 读取；`os` import 仍被 tesseract 路径使用，保留）
  - 字段改名 `engineMu`→`mu`，注释注明同时保护 `engine` 与 `tencent`；`Engine()`/`SetEngine()`/`TencentAvailable()` 改用 `mu`，`TencentAvailable` 加读锁
  - `Recognize` 的腾讯分支改为锁内取客户端：`tc := s.tencentClient()`，新增

```go
func (s *OCRService) tencentClient() tencentRecognizer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tencent
}

// ConfigureTencent hot-swaps the Tencent client. Empty id+key clears it and
// falls the engine back to paddle when it was on tencent (returns true).
func (s *OCRService) ConfigureTencent(secretID, secretKey, region string) (bool, error) {
	secretID, secretKey = strings.TrimSpace(secretID), strings.TrimSpace(secretKey)
	if region = strings.TrimSpace(region); region == "" {
		region = "ap-guangzhou"
	}
	if secretID == "" && secretKey == "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.tencent = nil
		if s.engine == engineTencent {
			s.engine = enginePaddle
			return true, nil
		}
		return false, nil
	}
	if secretID == "" || secretKey == "" {
		return false, fmt.Errorf("SecretId 与 SecretKey 不能只填一个")
	}
	tc, err := ocr.NewTencentClient(secretID, secretKey, region)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	s.tencent = tc
	s.mu.Unlock()
	return false, nil
}
```

  - 规格文档 §3：删除 `TencentCredentials()` 行，注明展示数据来自 SettingsStore
- [ ] **Step 4: 通过** `go test ./internal/webapp/ -v`
- [ ] **Step 5: Commit** `feat(ocr): ConfigureTencent 热更新，移除腾讯环境变量逻辑`

### Task 3: 配置 API 与 engine 持久化

**Files:** Modify `internal/webapp/engine_handlers.go`、`engine_handlers_test.go`、`handlers_test.go`、`server.go`

- [ ] **Step 1: 失败测试**——`newTestApp`（handlers_test.go）与 `newEngineTestApp`（engine_handlers_test.go）的 `&App{...}` 增加 `settings: NewSettingsStore(filepath.Join(tempDir, "settings.json"))`（engine 测试文件用 `t.TempDir()`）；`engine_handlers_test.go` 追加：

```go
func getConfig(t *testing.T, r *gin.Engine) map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/ocr/config", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get config status: %d", w.Code)
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return resp.Data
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
		t.Fatalf("update region: %d", w.Code)
	}
	cfg, _ := store.Load()
	if cfg.TencentSecretKey != "sk-1" || cfg.TencentRegion != "ap-shanghai" {
		t.Fatalf("key must be kept: %+v", cfg)
	}
	// 切到腾讯并清除凭证 → 引擎回退且持久化
	if w := putEngine(t, r, engineTencent); w.Code != http.StatusOK {
		t.Fatalf("switch: %d", w.Code)
	}
	cfg, _ = store.Load()
	if cfg.Engine != engineTencent {
		t.Fatalf("engine must persist: %+v", cfg)
	}
	if w := putConfig(t, r, map[string]string{}); w.Code != http.StatusOK {
		t.Fatalf("clear: %d", w.Code)
	}
	cfg, _ = store.Load()
	if cfg.TencentSecretID != "" || cfg.TencentSecretKey != "" || cfg.Engine != enginePaddle {
		t.Fatalf("after clear: %+v", cfg)
	}
}

func getConfigRaw(t *testing.T, r *gin.Engine) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/ocr/config", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Body.String()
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
```

  `newEngineTestApp` 重构为调用 `newEngineTestAppWithSettings(t, svc, NewSettingsStore(...))`，新函数返回 `*gin.Engine`。
- [ ] **Step 2: 确认失败**（404 / undefined）
- [ ] **Step 3: 实现** `engine_handlers.go`：
  - `App` 结构体（server.go）加字段 `settings *SettingsStore`
  - 接口与掩码：

```go
// tencentConfigurer is satisfied by *OCRService.
type tencentConfigurer interface {
	engineSwitcher
	ConfigureTencent(secretID, secretKey, region string) (bool, error)
}

func maskSecretID(id string) string {
	if id == "" {
		return ""
	}
	r := []rune(id)
	if len(r) <= 8 {
		return "********"
	}
	return string(r[:4]) + "****" + string(r[len(r)-4:])
}

func configResponse(engine string, available bool, cfg Settings) gin.H {
	region := cfg.TencentRegion
	if region == "" {
		region = "ap-guangzhou"
	}
	return gin.H{
		"engine":           engine,
		"tencentAvailable": available,
		"configured":       cfg.TencentSecretID != "",
		"secretIdMasked":   maskSecretID(cfg.TencentSecretID),
		"region":           region,
	}
}
```

  - `handleGetOCRConfig`：engine/available 取自 `engineSwitcher`（断言失败用 paddle/false），`a.settings.Load()` 失败返回 500(5020)，成功 `ok(c, configResponse(...))`
  - `handlePutOCRConfig`：绑定 `{secret_id, secret_key, region}`；断言 `tencentConfigurer`（失败 400(4002)）；`Load` 当前配置；按规格表校验（id 空 key 非空 → 400(4004)；首次缺 key → 400(4005)；留空 key 且已配置 → 沿用旧 key）；`ConfigureTencent` 失败 → 400(4006)；更新 `cfg` 字段（清除时三项置空）、`cfg.Engine = cfgr.Engine()`；`Save` 失败 → 500(5021)；`AddUILog` 记录更新/清除/引擎回退；`ok(c, configResponse(...))`
  - `handleSetOCREngine` 成功路径追加持久化：

```go
	if a.settings != nil {
		if cfg, err := a.settings.Load(); err == nil {
			cfg.Engine = sw.Engine()
			if err := a.settings.Save(cfg); err != nil {
				AddUILog("引擎选择保存失败：%v", err)
			}
		}
	}
```

  - `applySettings`（启动用，放 engine_handlers.go）：

```go
// applySettings restores page-configured state on startup. Errors are
// surfaced to the UI log only - the app must still come up on paddle.
func applySettings(recognizer OCRRecognizer, cfg Settings) {
	cfgr, okAssert := recognizer.(tencentConfigurer)
	if !okAssert {
		return
	}
	if cfg.TencentSecretID != "" && cfg.TencentSecretKey != "" {
		if _, err := cfgr.ConfigureTencent(cfg.TencentSecretID, cfg.TencentSecretKey, cfg.TencentRegion); err != nil {
			AddUILog("腾讯云凭证初始化失败：%v", err)
		}
	}
	if cfg.Engine != "" {
		if err := cfgr.SetEngine(cfg.Engine); err != nil {
			AddUILog("恢复引擎选择失败：%v，使用本地引擎", err)
		}
	}
}
```

  - 路由（server.go `mountAPI`，engine 路由之后）：`api.GET("/ocr/config", a.handleGetOCRConfig)`、`api.PUT("/ocr/config", a.handlePutOCRConfig)`
  - `Run()`（server.go）：构造 `settings := NewSettingsStore(filepath.Join(baseDir, "data", "settings.json"))`，`App` 字面量加 `settings: settings`；`store.Load()` 之后：

```go
	if cfg, err := settings.Load(); err != nil {
		AddUILog("读取本地配置失败：%v，按默认配置启动", err)
	} else {
		applySettings(app.ocr, cfg)
	}
```

  - `applySettings` 单测：`NewOCRService("")` + `Settings{Engine:"tencent", TencentSecretID:"id", TencentSecretKey:"key"}` → available 且 engine==tencent；凭证缺失时 engine 保持 paddle
- [ ] **Step 4: 通过** `go test ./internal/webapp/ -v`
- [ ] **Step 5: Commit** `feat(webapp): GET/PUT /api/ocr/config 页面配置凭证，engine 持久化`

### Task 4: 前端配置对话框

**Files:** Modify `internal/webapp/static/index.html`

- [ ] **Step 1: 引擎行加按钮**——`ocrEngineHint` span 之前插入：

```html
              <button id="btnOcrConfig" class="btn btn-ghost btn-sm">配置凭证</button>
```

- [ ] **Step 2: modal 结构**——`addModal` 闭合后追加（沿用 editModal 结构）：

```html
  <div id="ocrConfigModal" class="modal-overlay">
    <div class="modal modal--sm">
      <div class="modal-head">
        <h3 class="modal-title">腾讯云 OCR 凭证</h3>
        <button id="btnCloseOcrConfig" class="btn btn-secondary btn-sm">关闭</button>
      </div>
      <div class="modal-body">
        <div class="form-group">
          <label class="form-label">SecretId</label>
          <input id="cfgSecretId" class="form-input form-input--full" autocomplete="off" />
        </div>
        <div class="form-group">
          <label class="form-label">SecretKey</label>
          <input id="cfgSecretKey" type="password" class="form-input form-input--full" autocomplete="new-password" />
        </div>
        <div class="form-group">
          <label class="form-label">地域（可选）</label>
          <input id="cfgRegion" class="form-input form-input--full" placeholder="ap-guangzhou" />
        </div>
        <div style="font-size:12px;color:#94a3b8">两项都清空并保存可清除凭证；凭证保存在本地 data/settings.json，请勿外传该文件。</div>
      </div>
      <div class="modal-footer">
        <button id="btnSaveOcrConfig" class="btn btn-primary">保存</button>
      </div>
    </div>
  </div>
```

- [ ] **Step 3: JS**——`initOcrEngine` 改为从 `/api/ocr/config` 初始化并暴露刷新函数；新增 modal 逻辑：

```js
/* === OCR Engine & Credentials === */
let ocrEngineCurrent = 'paddle';
async function refreshOcrConfig() {
  const sel = document.getElementById('ocrEngine');
  const hint = document.getElementById('ocrEngineHint');
  try {
    const json = await apiJSON('/api/ocr/config');
    if (json.code !== 0) return null;
    const d = json.data;
    ocrEngineCurrent = d.engine;
    sel.value = d.engine;
    sel.querySelector('option[value="tencent"]').disabled = !d.tencentAvailable;
    hint.textContent = d.tencentAvailable ? '' : (d.configured ? '腾讯云客户端初始化失败' : '未配置腾讯云凭证');
    return d;
  } catch (e) {
    return null;
  }
}
function initOcrEngine() {
  const sel = document.getElementById('ocrEngine');
  refreshOcrConfig();
  sel.onchange = async () => {
    try {
      const json = await apiJSON('/api/ocr/engine', { method: 'PUT', body: JSON.stringify({ engine: sel.value }) });
      if (json.code !== 0) {
        setStatus(json.msg, 'error');
        sel.value = ocrEngineCurrent;
        return;
      }
      ocrEngineCurrent = json.data.engine;
      setStatus('识别引擎已切换：' + (ocrEngineCurrent === 'tencent' ? '腾讯云 OCR' : '本地 Paddle'));
    } catch (e) {
      setStatus('切换引擎失败：' + e.message, 'error');
      sel.value = ocrEngineCurrent;
    }
  };
}
const ocrConfigModal = document.getElementById('ocrConfigModal');
document.getElementById('btnOcrConfig').onclick = async () => {
  const d = await refreshOcrConfig();
  document.getElementById('cfgSecretId').value = '';
  document.getElementById('cfgSecretKey').value = '';
  document.getElementById('cfgRegion').value = '';
  document.getElementById('cfgSecretId').placeholder = d && d.configured ? d.secretIdMasked : '';
  document.getElementById('cfgSecretKey').placeholder = d && d.configured ? '留空保持不变' : '';
  document.getElementById('cfgRegion').placeholder = (d && d.region) || 'ap-guangzhou';
  ocrConfigModal.classList.add('open');
};
document.getElementById('btnCloseOcrConfig').onclick = () => ocrConfigModal.classList.remove('open');
ocrConfigModal.addEventListener('click', e => { if (e.target === ocrConfigModal) ocrConfigModal.classList.remove('open'); });
document.getElementById('btnSaveOcrConfig').onclick = async () => {
  const body = {
    secret_id: document.getElementById('cfgSecretId').value.trim(),
    secret_key: document.getElementById('cfgSecretKey').value.trim(),
    region: document.getElementById('cfgRegion').value.trim(),
  };
  try {
    const json = await apiJSON('/api/ocr/config', { method: 'PUT', body: JSON.stringify(body) });
    if (json.code !== 0) { setStatus(json.msg, 'error'); return; }
    ocrConfigModal.classList.remove('open');
    setStatus(json.data.configured ? '腾讯云凭证已保存' : '腾讯云凭证已清除');
    await refreshOcrConfig();
  } catch (e) {
    setStatus('保存失败：' + e.message, 'error');
  }
};
```

  注意：`cfgSecretId` 留空但已配置时表示"沿用原 id"？规格规定 id 留空且 key 留空 = 清除；**id 留空 key 非空 = 报错**。为避免误清除：保存时若 id 为空且 placeholder 显示已配置且 key 也为空，弹 `confirm('将清除腾讯云凭证，确认？')`，取消则中止。
- [ ] **Step 4: 验证** `go build ./internal/...`；`sed -n '/<script>/,/<\/script>/p' internal/webapp/static/index.html | sed '1d;$d' > /tmp/c.js && node --check /tmp/c.js`
- [ ] **Step 5: Commit** `feat(webapp): 前端腾讯云凭证配置对话框`

### Task 5: README 与收尾

- [ ] **Step 1: README**——环境变量列表删除 `OCR_ENGINE`/`TENCENT_*` 三行，改为：

```markdown
- 腾讯云 OCR：在页面"截图与识别"面板点击"配置凭证"填写 SecretId/SecretKey（腾讯云控制台 → 访问管理 → API 密钥管理），保存即生效；凭证与引擎选择保存在本地 `data/settings.json`（已 gitignore，含敏感信息请勿外传）
```

  API 列表追加：

```markdown
- `GET /api/ocr/config`：查询识别引擎与腾讯云凭证状态（SecretId 掩码，绝不回传 SecretKey）
- `PUT /api/ocr/config`：保存/清除腾讯云凭证，body `{"secret_id","secret_key","region"}`，保存即热生效
```

- [ ] **Step 2: 全量验证** `gofmt -l ./internal ; go vet ./internal/... && go test -count=1 ./internal/...`
- [ ] **Step 3: Commit** `docs: 页面配置凭证说明`；随后合并回 master 并推送（用户已授权自动执行）

---

## 自审记录

- **规格覆盖**：§2 存储 → Task 1；§3 热更新+环境变量移除 → Task 2；§4 API/掩码/规则表（六种输入组合在 `TestConfigAPILifecycle` 全覆盖）→ Task 3；§5 前端 → Task 4；§6 错误处理 → Task 2/3（400/500 路径与 AddUILog）；§7 测试 → 各任务；§8 文档 → Task 5。
- **占位符**：无。
- **类型一致性**：`ConfigureTencent(string, string, string) (bool, error)` 在 Task 2 定义、Task 3 接口引用一致；`Settings` 字段名在 Task 1/3 一致；`newEngineTestAppWithSettings` 在 Task 3 内定义并使用。
- **规格偏差**：`TencentCredentials()` 取消（数据源统一为 SettingsStore），已在计划头部注明并同步修订规格文档。
