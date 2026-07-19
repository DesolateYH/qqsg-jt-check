package webapp

import (
	"errors"
	"image"
	"testing"
	"time"
)

func TestRecognizeAndStore_BoxItems(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{result: OCRResult{
		Items: []OCRItem{
			{Text: "李四", Confidence: 0.88, Box: mkRect(50, 40, 130, 60)},
			{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
			{Text: "张三", Confidence: 0.95, Box: mkRect(50, 100, 130, 120)},
			{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
		},
	}}
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))

	added, last, err := a.recognizeAndStore(img, "shot.png", time.Time{})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	if last.Name == "" {
		t.Fatalf("last record has empty name")
	}
}

func TestRecognizeAndStore_RecognizeError(t *testing.T) {
	a, _ := newTestApp(t)
	a.ocr = fakeOCR{err: errors.New("boom")}
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))

	added, _, err := a.recognizeAndStore(img, "x.png", time.Time{})
	if err == nil {
		t.Fatalf("expected error from Recognize, got nil")
	}
	if added != 0 {
		t.Fatalf("added=%d, want 0 on error", added)
	}
}
