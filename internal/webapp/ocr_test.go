package webapp

import (
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"testing"

	"qqsg-jt-check/internal/ocr"
)

func TestNormalizeText(t *testing.T) {
	in := "\n 张三  \n\nabc 123 \n"
	got := normalizeText(in)
	want := "张三\nabc 123"
	if got != want {
		t.Fatalf("normalize mismatch: %q != %q", got, want)
	}
}

func TestExtractName(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"玩家A 100\n", "玩家A"},
		{"hello_01 test", "hello_01"},
		{"   ", "unknown"},
	}
	for _, c := range cases {
		if got := extractName(c.text); got != c.want {
			t.Fatalf("extract failed: %q => %q, want %q", c.text, got, c.want)
		}
	}
}

// pythonStub mimics the local Python OCR service's JSON contract.
func pythonStub(t *testing.T, body string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
}

func testImage() image.Image {
	return image.NewRGBA(image.Rect(0, 0, 4, 4))
}

func TestRecognizeLabelsPaddleEngine(t *testing.T) {
	srv := pythonStub(t, `{"status":"success","data":[{"text":"张三","confidence":0.98,"box":[[1,1],[9,1],[9,5],[1,5]]}]}`)
	defer srv.Close()

	s := &OCRService{lang: "chi_sim+eng", client: ocr.NewOCRClient(srv.URL)}
	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if res.Engine != enginePaddle {
		t.Fatalf("engine label: %q", res.Engine)
	}
	if res.Name != "张三" || len(res.Items) != 1 {
		t.Fatalf("result: %+v", res)
	}
}

type fakeTencent struct {
	resp  *ocr.OCRResponse
	err   error
	calls int
}

func (f *fakeTencent) Recognize(imgData []byte) (*ocr.OCRResponse, error) {
	f.calls++
	return f.resp, f.err
}

func TestRecognizeTencentSuccess(t *testing.T) {
	tc := &fakeTencent{resp: &ocr.OCRResponse{
		Status: "success",
		Data: []ocr.OCRResultItem{
			{Text: "李四", Confidence: 0.99, Box: [][]float64{{1, 1}, {9, 1}, {9, 5}, {1, 5}}},
			{Text: "42", Confidence: 0.97, Box: [][]float64{{1, 6}, {9, 6}, {9, 9}, {1, 9}}},
		},
	}}
	s := &OCRService{lang: "chi_sim+eng", engine: engineTencent, tencent: tc}

	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if tc.calls != 1 {
		t.Fatalf("tencent calls: %d", tc.calls)
	}
	if res.Engine != engineTencent {
		t.Fatalf("engine label: %q", res.Engine)
	}
	if res.Name != "李四" || len(res.Items) != 2 {
		t.Fatalf("result: %+v", res)
	}
}

func TestRecognizeTencentFailureFallsBackToPaddle(t *testing.T) {
	srv := pythonStub(t, `{"status":"success","data":[{"text":"王五","confidence":0.95,"box":[[1,1],[9,1],[9,5],[1,5]]}]}`)
	defer srv.Close()

	tc := &fakeTencent{err: errors.New("RequestLimitExceeded")}
	s := &OCRService{lang: "chi_sim+eng", engine: engineTencent, tencent: tc, client: ocr.NewOCRClient(srv.URL)}

	res, err := s.Recognize(testImage())
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if res.Engine != enginePaddle {
		t.Fatalf("fallback engine label: %q", res.Engine)
	}
	if res.Name != "王五" {
		t.Fatalf("result: %+v", res)
	}
}

func TestEngineAccessors(t *testing.T) {
	s := &OCRService{}
	if s.Engine() != enginePaddle {
		t.Fatalf("zero-value engine must default to paddle, got %q", s.Engine())
	}
	if s.TencentAvailable() {
		t.Fatal("tencent must be unavailable without a client")
	}
	if err := s.SetEngine(engineTencent); err == nil {
		t.Fatal("SetEngine(tencent) must fail without credentials")
	}
	if err := s.SetEngine("nope"); err == nil {
		t.Fatal("SetEngine must reject unknown engines")
	}
	if err := s.SetEngine(enginePaddle); err != nil {
		t.Fatalf("SetEngine(paddle): %v", err)
	}

	s.tencent = &fakeTencent{}
	if !s.TencentAvailable() {
		t.Fatal("tencent should be available with a client")
	}
	if err := s.SetEngine(engineTencent); err != nil {
		t.Fatalf("SetEngine(tencent): %v", err)
	}
	if s.Engine() != engineTencent {
		t.Fatalf("engine after switch: %q", s.Engine())
	}
}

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
