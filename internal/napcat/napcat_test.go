package napcat

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSendGroupMsgSuccess(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "tok", 2*time.Second)
	if err := c.SendGroupMsg(context.Background(), 123, []Segment{TextSegment("hi")}); err != nil {
		t.Fatalf("SendGroupMsg failed: %v", err)
	}
	if gotPath != "/send_group_msg" {
		t.Fatalf("path = %q, want /send_group_msg", gotPath)
	}
	if gotAuth != "Bearer tok" {
		t.Fatalf("auth = %q, want Bearer tok", gotAuth)
	}
	var req struct {
		GroupID int64     `json:"group_id"`
		Message []Segment `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &req); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if req.GroupID != 123 {
		t.Fatalf("group_id = %d, want 123", req.GroupID)
	}
	if len(req.Message) != 1 || req.Message[0].Type != "text" || req.Message[0].Data["text"] != "hi" {
		t.Fatalf("message = %+v", req.Message)
	}
}

func TestSendGroupMsgRetcodeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"failed","retcode":100,"message":"bad token"}`))
	}))
	defer srv.Close()

	c := New(srv.URL, "", time.Second)
	c.maxRetries = 0
	c.backoff = 0
	if err := c.SendGroupMsg(context.Background(), 123, []Segment{TextSegment("hi")}); err == nil {
		t.Fatal("want error on retcode != 0, got nil")
	}
}
