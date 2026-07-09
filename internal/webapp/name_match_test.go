package webapp

import (
	"image"
	"testing"
)

type fakeDigitRescorer struct {
	called bool
}

func (f *fakeDigitRescorer) Recognize(img image.Image) (OCRResult, error) {
	return OCRResult{}, nil
}

func (f *fakeDigitRescorer) RecognizeDigitsCrop(img image.Image, box [][]float64) (string, float64, error) {
	f.called = true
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
