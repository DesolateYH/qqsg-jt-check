package webapp

import (
	"image"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)

type preparedBatch struct {
	img            image.Image
	screenshotPath string
	ocrResult      OCRResult
	records        []ParsedRecord
	welfareRaw     []string
	hasTemplate    bool
	matched        map[string]bool
	logs           []string
	health         BatchHealthReport
}

// recognizeAndStore is the shared second+third layer for every capture path
// (upload, scroll-capture screenshot, single-shot screenshot): it runs the
// selected engine via a.ocr.Recognize, parses items into records with the
// box-based parser, and writes them under one batch. batchTime defaults to
// now when customTime is zero; customTime is passed through to the record.
func (a *App) recognizeAndStore(img image.Image, screenshotPath string, customTime time.Time) (int, Record, error) {
	added, last, _, err := a.recognizeAndStoreWithHealth(img, screenshotPath, customTime)
	return added, last, err
}

func (a *App) recognizeAndStoreWithHealth(img image.Image, screenshotPath string, customTime time.Time) (int, Record, BatchHealthReport, error) {
	pb, err := a.prepareRecognition(img, screenshotPath)
	if err != nil {
		return 0, Record{}, BatchHealthReport{}, err
	}
	return a.commitPreparedBatch(pb, customTime)
}

func (a *App) prepareRecognition(img image.Image, screenshotPath string) (*preparedBatch, error) {
	ocrResult, err := a.ocr.Recognize(img)
	if err != nil {
		return nil, err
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

	pb := &preparedBatch{
		img:            img,
		screenshotPath: screenshotPath,
		ocrResult:      ocrResult,
		records:        records,
	}

	tplStore := a.templateStore()
	if tplStore != nil && tplStore.HasTemplate() {
		pb.hasTemplate = true
		tpl := tplStore.Get()
		sigs := tplStore.LoadGlyphSignatures()

		var outOfTemplate, dupsRemoved, tplLogs []string
		var rescanFixes int
		pb.records, pb.matched, outOfTemplate, dupsRemoved, rescanFixes, tplLogs = reconcileWithTemplate(pb.records, tpl, sigs, a.ocr, img)

		pb.welfareRaw = make([]string, len(pb.records))
		for i := range pb.records {
			pb.welfareRaw[i] = pb.records[i].Count
		}

		rowMsgs := rowCheckMessages(pb.records)
		prevCounts := a.store.LatestBatchWelfare()
		numFixes, baseLogs := applyNumericBaseline(pb.records, prevCounts, a.ocr, img)
		_, gaps := findRowGaps(pb.records)

		pb.logs = append(pb.logs, tplLogs...)
		pb.logs = append(pb.logs, rowMsgs...)
		pb.logs = append(pb.logs, baseLogs...)

		var warnings []string
		for _, m := range rowMsgs {
			if strings.HasPrefix(m, "警告：") {
				warnings = append(warnings, m)
			}
		}
		for _, m := range baseLogs {
			if strings.HasPrefix(m, "警告：") {
				warnings = append(warnings, m)
			}
		}

		pb.health = computeBatchHealth(
			tpl,
			pb.records,
			pb.matched,
			outOfTemplate,
			dupsRemoved,
			rescanFixes+numFixes,
			len(gaps),
			warnings,
		)
		return pb, nil
	}

	// Snapshot the welfare numbers before rowCheckMessages rewrites Count in
	// place (fillMissingCounts fills unread counts from neighbours), so the
	// capture records what each row actually carried off the panel.
	pb.welfareRaw = make([]string, len(pb.records))
	for i := range pb.records {
		pb.welfareRaw[i] = pb.records[i].Count
	}

	// Report - and where the roster's descending order allows it, repair - before
	// anything is written. A row the engine read the name of but not the count
	// used to vanish here without a word.
	pb.logs = rowCheckMessages(pb.records)
	pb.health = BatchHealthReport{
		TemplateActive: false,
		TotalRows:      len(pb.records),
		GeneratedAt:    time.Now(),
	}
	return pb, nil
}

func (a *App) commitPreparedBatch(pb *preparedBatch, customTime time.Time) (int, Record, BatchHealthReport, error) {
	for _, msg := range pb.logs {
		AddUILog("%s", msg)
	}

	batchTime := customTime
	if batchTime.IsZero() {
		batchTime = time.Now()
	}
	batchID := a.store.NewBatchID(batchTime)
	AddUILog("本次统计批次：%s", batchID)

	if !pb.hasTemplate {
		// Resolve the whole batch's names against the roster before writing any of
		// them: matching one name at a time cannot tell a misreading from a genuinely
		// similar teammate, matching the batch as a set can. See ReconcileBatchNames.
		names := make([]string, 0, len(pb.records))
		for _, rec := range pb.records {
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
	}

	var last Record
	var added int
	captureRows := make([]captureRow, 0, len(pb.records))
	tplStore := a.templateStore()

	for i, rec := range pb.records {
		var r Record
		var err error
		if pb.hasTemplate {
			r, err = a.store.AddWithBatchExact(batchID, rec.Name, rec.Count, pb.screenshotPath, customTime)
			if err == nil && tplStore != nil && pb.matched[rec.Name] && rec.NameConfidence >= 0.85 && len(rec.NameBox) >= 2 {
				tplStore.BackfillCropIfMissing(rec.Name, pb.img, rec.NameBox)
			}
		} else {
			name := a.store.MatchKnownName(rec.Name, rosterMatchThreshold)
			r, err = a.store.AddWithBatch(batchID, name, rec.Count, pb.screenshotPath, customTime)
		}
		if err != nil {
			log.Printf("save record failed: %v", err)
			continue
		}
		last = r
		added++
		welfareRaw := ""
		if i < len(pb.welfareRaw) {
			welfareRaw = pb.welfareRaw[i]
		}
		captureRows = append(captureRows, captureRow{
			RecordID:        r.ID,
			RowIndex:        i,
			RawName:         rec.RawName,
			CleanName:       rec.Name,
			FinalName:       r.Name,
			WelfareRaw:      welfareRaw,
			WelfareFinal:    rec.Count,
			NameConf:        rec.NameConfidence,
			WelfareConf:     rec.CountConfidence,
			NameBox:         rec.NameBox,
			WelfareBox:      rec.CountBox,
			NameInferred:    rec.NameInferred,
			WelfareInferred: rec.CountInferred,
		})
	}

	pb.health.BatchID = batchID
	pb.health.GeneratedAt = time.Now()
	if pb.hasTemplate {
		AddUILog("模板体检：命中 %d/%d，模板外 %d，漏扫 %d，待填数字 %d",
			pb.health.MatchedCount, pb.health.TemplateTotal,
			len(pb.health.OutOfTemplate), len(pb.health.MissingMembers), len(pb.health.EmptyWelfare))
	}
	if err := writeHealthReport(a.dataPath, pb.health); err != nil {
		log.Printf("write health report failed: %v", err)
	}

	// Best-effort sidecar: a disk-full or read-only failure here must never
	// take down recognition or the just-completed insertions.
	if len(captureRows) > 0 {
		cf := captureFile{
			BatchID:        batchID,
			Engine:         pb.ocrResult.Engine,
			TS:             time.Now(),
			ScreenshotPath: pb.screenshotPath,
			RosterSnapshot: a.store.RosterSnapshot(),
			RawItems:       pb.ocrResult.Items,
			Rows:           captureRows,
		}
		if err := writeCapture(a.dataPath, cf, pb.img); err != nil {
			log.Printf("write capture failed: %v", err)
		}
	}
	return added, last, pb.health, nil
}
