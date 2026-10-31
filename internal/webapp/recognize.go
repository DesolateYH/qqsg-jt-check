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

	// Snapshot the welfare numbers before rowCheckMessages rewrites Count in
	// place (fillMissingCounts fills unread counts from neighbours), so the
	// capture records what each row actually carried off the panel.
	welfareRaw := make([]string, len(records))
	for i := range records {
		welfareRaw[i] = records[i].Count
	}

	// Report - and where the roster's descending order allows it, repair - before
	// anything is written. A row the engine read the name of but not the count
	// used to vanish here without a word.
	for _, msg := range rowCheckMessages(records) {
		AddUILog("%s", msg)
	}

	batchTime := customTime
	if batchTime.IsZero() {
		batchTime = time.Now()
	}
	batchID := a.store.NewBatchID(batchTime)
	AddUILog("本次统计批次：%s", batchID)

	// Resolve the whole batch's names against the roster before writing any of
	// them: matching one name at a time cannot tell a misreading from a genuinely
	// similar teammate, matching the batch as a set can. See ReconcileBatchNames.
	names := make([]string, 0, len(records))
	for _, rec := range records {
		names = append(names, rec.Name)
	}
	for _, asg := range a.store.ReconcileBatchNames(names) {
		if asg.Applied {
			AddUILog("名字归并：%q → %q（相似度 %.2f）", asg.Raw, asg.Canonical, asg.Score)
			continue
		}
		AddUILog("提示：%q 与花名册里的 %q 相似度 %.2f，低于自动归并线，若是同一人请手工改名",
			asg.Raw, asg.Canonical, asg.Score)
	}

	var last Record
	var added int
	captureRows := make([]captureRow, 0, len(records))
	for i, rec := range records {
		name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
		r, err := a.store.AddWithBatch(batchID, name, rec.Count, screenshotPath, customTime)
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		added++
		captureRows = append(captureRows, captureRow{
			RecordID:        r.ID,
			RowIndex:        i,
			RawName:         rec.RawName,
			CleanName:       rec.Name,
			FinalName:       r.Name,
			WelfareRaw:      welfareRaw[i],
			WelfareFinal:    rec.Count,
			NameConf:        rec.NameConfidence,
			WelfareConf:     rec.CountConfidence,
			NameBox:         rec.NameBox,
			WelfareBox:      rec.CountBox,
			NameInferred:    rec.NameInferred,
			WelfareInferred: rec.CountInferred,
		})
	}

	// Best-effort sidecar: a disk-full or read-only failure here must never
	// take down recognition or the just-completed insertions.
	if len(captureRows) > 0 {
		cf := captureFile{
			BatchID:        batchID,
			Engine:         ocrResult.Engine,
			TS:             time.Now(),
			ScreenshotPath: screenshotPath,
			RosterSnapshot: a.store.RosterSnapshot(),
			RawItems:       ocrResult.Items,
			Rows:           captureRows,
		}
		if err := writeCapture(a.dataPath, cf, img); err != nil {
			log.Printf("write capture failed: %v", err)
		}
	}
	return added, last, nil
}
