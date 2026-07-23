package webapp

import (
	"image"

	"qqsg-jt-check/internal/model"
)

// digitRescoreConfidenceBelow defines the PaddleOCR primary-pass confidence
// below which we re-OCR the number box via the digit-specialized endpoint.
// 0.90 is deliberately conservative: confident OCR results are kept as-is to
// avoid Python round-trips on the hot path.
const digitRescoreConfidenceBelow = 0.90

// digitRescorer is satisfied by *OCRService. We type-assert instead of widening
// OCRRecognizer so the fake OCR used in tests stays minimal.
type digitRescorer interface {
	RecognizeDigitsCrop(img image.Image, box [][]float64) (string, float64, error)
}

// rescoreDigits re-runs OCR on low-confidence count boxes using the digit-only
// endpoint and swaps in the replacement when the digit-specialized confidence
// beats the original. Silently returns the input on any failure - degrading
// gracefully when the Python service is unreachable or does not expose the
// /ocr/digits endpoint.
func rescoreDigits(recognizer any, img image.Image, records []ParsedRecord) []ParsedRecord {
	rescorer, ok := recognizer.(digitRescorer)
	if !ok || img == nil {
		return records
	}
	for i := range records {
		rec := &records[i]
		if rec.CountBox == nil {
			continue
		}
		if rec.CountConfidence >= digitRescoreConfidenceBelow {
			continue
		}
		text, conf, err := rescorer.RecognizeDigitsCrop(img, rec.CountBox)
		if err != nil || text == "" {
			continue
		}
		// Welfare counts never exceed 3 digits. A longer digit run means the
		// crop bled into neighboring rows or a watermark (e.g. "21"+"22"+"22"
		// -> "212222"), so keep the original instead of swapping garbage in.
		if len(text) > 3 {
			continue
		}
		if conf > rec.CountConfidence {
			rec.Count = text
			rec.CountConfidence = conf
		}
	}
	return records
}

// rescoreDigitsForResult gates the digit rescore on the producing engine:
// Tencent reads are trusted as-is (per spec), only local Paddle results go
// through the crop-and-reread pass.
func rescoreDigitsForResult(recognizer any, img image.Image, res OCRResult, records []ParsedRecord) []ParsedRecord {
	if res.Engine == engineTencent {
		return records
	}
	return rescoreDigits(recognizer, img, records)
}

// rosterMatchThreshold controls the minimum ScoreName value at which an OCR'd
// name is snapped to an existing roster entry. Matches the store's auto_merge
// threshold (0.96) so that pairs which differ by one middle character (e.g.
// "每月冲一万" vs "每月冲两万") are never silently merged at either layer; they
// fall through to the manual_pending audit path instead.
const rosterMatchThreshold = 0.96

func normalizeName(name string) string     { return model.NormalizeName(name) }
func scoreName(left, right string) float64 { return model.ScoreName(left, right) }
