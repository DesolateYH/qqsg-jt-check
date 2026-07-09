package webapp

import (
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
