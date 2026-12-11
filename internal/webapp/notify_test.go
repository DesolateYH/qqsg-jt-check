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
	cases := []struct {
		name      string
		groupID   int64
		wantGroup int64
		wantSkip  bool
	}{
		{"群1完整消息", defaultNotifyGroupID, defaultNotifyGroupID, false},
		{"群2去掉频道通知", secondNotifyGroupID, secondNotifyGroupID, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			var gotGroup int64
			var gotSkip bool
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.Path)
				switch r.URL.Path {
				case "/api/push":
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
				case "/api/notify":
					var req struct {
						GroupID           int64 `json:"group_id"`
						SkipChannelNotice bool  `json:"skip_channel_notice"`
					}
					_ = json.NewDecoder(r.Body).Decode(&req)
					gotGroup = req.GroupID
					gotSkip = req.SkipChannelNotice
					_, _ = w.Write([]byte(`{"code":0,"msg":"ok","data":{"group_id":123,"unchanged":2}}`))
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer remote.Close()

			oldURL, oldKey := defaultRemoteURL, defaultRemoteAPIKey
			defaultRemoteURL, defaultRemoteAPIKey = remote.URL, ""
			defer func() { defaultRemoteURL, defaultRemoteAPIKey = oldURL, oldKey }()

			a, r := newTestApp(t)
			a.pusher = NewPusher("", "", a.store)

			// 推送地址仍写死；群号必须来自两个固定群之一。
			body := fmt.Sprintf(`{"url":"http://127.0.0.1:1","group_id":%d}`, tc.groupID)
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
			if gotGroup != tc.wantGroup {
				t.Fatalf("group_id = %d, want %d", gotGroup, tc.wantGroup)
			}
			if gotSkip != tc.wantSkip {
				t.Fatalf("skip_channel_notice = %v, want %v", gotSkip, tc.wantSkip)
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
		})
	}
}

// 只允许页面上的两个固定群号，其他群号直接拒绝，且不能触发数据同步。
func TestNotifyQQRejectsUnknownGroup(t *testing.T) {
	var calls []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	defer remote.Close()

	oldURL, oldKey := defaultRemoteURL, defaultRemoteAPIKey
	defaultRemoteURL, defaultRemoteAPIKey = remote.URL, ""
	defer func() { defaultRemoteURL, defaultRemoteAPIKey = oldURL, oldKey }()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := `{"group_id":123}`
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", w.Code, w.Body.String())
	}
	if len(calls) != 0 {
		t.Fatalf("calls = %v, want none", calls)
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

	oldURL, oldKey := defaultRemoteURL, defaultRemoteAPIKey
	defaultRemoteURL, defaultRemoteAPIKey = remote.URL, ""
	defer func() { defaultRemoteURL, defaultRemoteAPIKey = oldURL, oldKey }()

	a, r := newTestApp(t)
	a.pusher = NewPusher("", "", a.store)

	body := `{"group_id":333833515}`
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

// 页面必须展示写死的推送地址和群号，并设为只读，避免再次丢失或被修改。
func TestIndexHardcodesPushDestination(t *testing.T) {
	a, r := newTestApp(t)
	a.mountStatic(r)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`id="pushURL"`,
		`value="` + defaultRemoteURL + `"`,
		`id="notifyGroupID"`,
		`value="` + fmt.Sprint(defaultNotifyGroupID) + `"`,
		`id="notifyGroupID2"`,
		`value="` + fmt.Sprint(secondNotifyGroupID) + `"`,
		`id="btnNotifyQQ"`,
		`id="btnNotifyQQ2"`,
		`readonly`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("index.html missing %q", want)
		}
	}
}

// 推送地址写死在代码里：客户端传来的 url 必须被忽略，推送和群消息都走内置地址。
func TestPushAlwaysUsesFixedRemote(t *testing.T) {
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
		{"/api/push", `{"url":"http://127.0.0.1:1","api_key":"","group_id":999}`},
		{"/api/notify", `{"url":"http://127.0.0.1:1","group_id":333833515}`},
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
