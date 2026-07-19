package webapp

import (
	"image"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)

// recognizeAndStore is the shared second+third layer for every capture path
// (upload, scroll-capture screenshot, single-shot screenshot): it runs the
// selected engine via a.ocr.Recognize, parses items into records with the
// box-based parser, and writes them under one batch. batchTime defaults to
// now when customTime is zero; customTime is passed through to the record.
func (a *App) recognizeAndStore(img image.Image, screenshotPath string, customTime time.Time) (int, Record, error) {
	ocrResult, err := a.ocr.Recognize(img)
	if err != nil {
		return 0, Record{}, err
	}

	var records []ParsedRecord
	if len(ocrResult.Items) > 0 {
		records = ParseOCRRecordsWithBoxes(ocrResult.Items)
		records = rescoreDigitsForResult(a.ocr, img, ocrResult, records)
	}
	if len(records) == 0 {
		records = ParseOCRRecords(ocrResult.OCRText)
	}
	if len(records) == 0 {
		name := strings.TrimSpace(ocrResult.Name)
		count := strings.TrimSpace(ocrResult.OCRText)
		isNoise := false
		if name == "" {
			name = "unknown"
		} else if digitOnlyRe.MatchString(name) {
			isNoise = true
		} else if utf8.RuneCountInString(name) <= 1 {
			isNoise = true
		} else if punctNameRe.MatchString(name) {
			isNoise = true
		}
		if !isNoise {
			records = append(records, ParsedRecord{Name: model.CleanName(name), Count: count})
		}
	}

	batchTime := customTime
	if batchTime.IsZero() {
		batchTime = time.Now()
	}
	batchID := a.store.NewBatchID(batchTime)
	AddUILog("本次统计批次：%s", batchID)

	var last Record
	var added int
	for _, rec := range records {
		name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
		r, err := a.store.AddWithBatch(batchID, name, rec.Count, screenshotPath, customTime)
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		added++
	}
	return added, last, nil
}
