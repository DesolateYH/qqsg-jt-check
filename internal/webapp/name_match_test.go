package webapp

import (
	"image"
	"testing"
)

type fakeDigitRescorer struct {
	called bool
	text   string
}

func (f *fakeDigitRescorer) Recognize(img image.Image) (OCRResult, error) {
	return OCRResult{}, nil
}

func (f *fakeDigitRescorer) RecognizeDigitsCrop(img image.Image, box [][]float64) (string, float64, error) {
	f.called = true
	if f.text != "" {
		return f.text, 0.99, nil
	}
	return "12", 0.99, nil
}

func TestRescoreDigitsForResultSkipsTencent(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	makeRecords := func() []ParsedRecord {
		return []ParsedRecord{{
			Name:            "张三",
			Count:           "5",
			CountBox:        [][]float64{{1, 1}, {5, 1}, {5, 5}, {1, 5}},
			CountConfidence: 0.5,
		}}
	}

	rescorer := &fakeDigitRescorer{}
	out := rescoreDigitsForResult(rescorer, img, OCRResult{Engine: engineTencent}, makeRecords())
	if rescorer.called {
		t.Fatal("tencent result must skip digit rescore")
	}
	if out[0].Count != "5" {
		t.Fatalf("count must be untouched, got %q", out[0].Count)
	}

	out = rescoreDigitsForResult(rescorer, img, OCRResult{Engine: enginePaddle}, makeRecords())
	if !rescorer.called {
		t.Fatal("paddle result must go through digit rescore")
	}
	if out[0].Count != "12" {
		t.Fatalf("count should be rescored, got %q", out[0].Count)
	}
}

// Regression: a crop that bleeds into neighboring rows makes the digit endpoint
// return a concatenation like "212222" (21+22+22). Such over-long reads must
// never replace the original count (a real record once showed 212222 in the UI).
func TestRescoreDigitsRejectsOverlongReplacement(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	records := []ParsedRecord{{
		Name:            "未识别(1)",
		Count:           "21",
		CountBox:        [][]float64{{1, 1}, {5, 1}, {5, 5}, {1, 5}},
		CountConfidence: 0.5,
	}}
	rescorer := &fakeDigitRescorer{text: "212222"}
	out := rescoreDigits(rescorer, img, records)
	if !rescorer.called {
		t.Fatal("low-confidence count must be rescored")
	}
	if out[0].Count != "21" {
		t.Fatalf("overlong digit read must not replace the count, got %q", out[0].Count)
	}
}
