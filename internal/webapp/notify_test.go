package webapp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotifyQQPushThenNotify(t *testing.T) {
	var calls []string
	var gotGroup int64
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		switch r.URL.Path {
		case "/api/push":
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
		case "/api/notify":
			var req struct {
				GroupID int64 `json:"group_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			gotGroup = req.GroupID
			_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"group_id":123,"unchanged":2}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer remote.Close()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := fmt.Sprintf(`{"url":%q,"group_id":123}`, remote.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if len(calls) != 2 || calls[0] != "/api/push" || calls[1] != "/api/notify" {
		t.Fatalf("calls = %v, want [/api/push /api/notify]", calls)
	}
	if gotGroup != 123 {
		t.Fatalf("group_id = %d, want 123", gotGroup)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Unchanged int `json:"unchanged"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Code != 0 || resp.Data.Unchanged != 2 {
		t.Fatalf("resp = %s", w.Body.String())
	}
}

func TestNotifyQQAbortsWhenPushFails(t *testing.T) {
	var notifyCalled bool
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/notify" {
			notifyCalled = true
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer remote.Close()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := fmt.Sprintf(`{"url":%q,"group_id":123}`, remote.URL)
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if notifyCalled {
		t.Fatal("notify should not be called when push fails")
	}
}

func TestNotifyQQValidatesInput(t *testing.T) {
	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	for _, body := range []string{
		`{"url":"http://127.0.0.1:1","group_id":0}`,
		`{"url":"http://127.0.0.1:1","group_id":-1}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s: status = %d, want 400", body, w.Code)
		}
	}
}

// 未填推送地址时，推送和群消息都应回退到内置默认地址，并带上默认 key。
func TestEmptyURLFallsBackToDefaultRemote(t *testing.T) {
	var calls []string
	var gotKeys []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		gotKeys = append(gotKeys, r.Header.Get("X-API-Key"))
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"unchanged":0}}`))
	}))
	defer remote.Close()

	oldURL, oldKey := defaultRemoteURL, defaultRemoteAPIKey
	defaultRemoteURL, defaultRemoteAPIKey = remote.URL, "k1"
	defer func() { defaultRemoteURL, defaultRemoteAPIKey = oldURL, oldKey }()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	for _, tc := range []struct{ path, body string }{
		{"/api/push", `{"url":"","api_key":""}`},
		{"/api/notify", `{"url":"  ","group_id":123}`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", tc.path, w.Code, w.Body.String())
		}
	}

	want := []string{"/api/push", "/api/push", "/api/notify"}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("calls = %v, want %v", calls, want)
	}
	for i, k := range gotKeys {
		if k != "k1" {
			t.Fatalf("call %d (%s) X-API-Key = %q, want k1", i, calls[i], k)
		}
	}
}
