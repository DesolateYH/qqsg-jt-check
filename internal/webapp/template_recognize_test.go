package webapp

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type scriptedOCR struct {
	fn func(img image.Image) (OCRResult, error)
}

func (s scriptedOCR) Recognize(img image.Image) (OCRResult, error) {
	return s.fn(img)
}

func TestTemplateRecognize_AnchoredAndOutOfTemplate(t *testing.T) {
	a, _ := newTestApp(t)
	ts := a.ensureTemplateStore()

	// Dirty historical record exists in store; template has the clean names.
	_, _ = a.store.AddWithBatch("202612011", "指尖谈桑情", "10", "old.png")
	if _, err := ts.AddMember("指尖谈柔情", []string{"指尖谈桑情"}, nil); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if _, err := ts.AddMember("宁采臣", nil, nil); err != nil {
		t.Fatalf("add member: %v", err)
	}
	if _, err := ts.AddMember("漏扫队友", nil, nil); err != nil {
		t.Fatalf("add member: %v", err)
	}

	a.ocr = fakeOCR{result: OCRResult{
		Engine: engineTencent,
		Items: []OCRItem{
			{Text: "指尖谈柔情", Confidence: 1.0, Box: mkRect(10, 40, 80, 56)},
			{Text: "20", Confidence: 0.99, Box: mkRect(126, 40, 140, 56)},
			// Drifted reading of 宁采臣
			{Text: "宁采臣7", Confidence: 0.9, Box: mkRect(10, 70, 80, 86)},
			{Text: "18", Confidence: 0.98, Box: mkRect(126, 70, 140, 86)},
			// Out-of-template row (newcomer or noise)
			{Text: "王小虎", Confidence: 0.95, Box: mkRect(10, 100, 80, 116)},
			{Text: "5", Confidence: 0.96, Box: mkRect(126, 100, 140, 116)},
		},
	}}

	img := image.NewRGBA(image.Rect(0, 0, 160, 140))
	added, _, health, err := a.recognizeAndStoreWithHealth(img, "cap.png", time.Time{})
	if err != nil {
		t.Fatalf("recognizeAndStoreWithHealth: %v", err)
	}
	if added != 3 {
		t.Fatalf("added=%d, want 3", added)
	}
	if !health.TemplateActive || health.MatchedCount != 2 || health.TemplateTotal != 3 {
		t.Fatalf("unexpected health: %+v", health)
	}
	if len(health.OutOfTemplate) != 1 || health.OutOfTemplate[0] != "王小虎" {
		t.Fatalf("OutOfTemplate=%v, want [王小虎]", health.OutOfTemplate)
	}
	if len(health.MissingMembers) != 1 || health.MissingMembers[0] != "漏扫队友" {
		t.Fatalf("MissingMembers=%v, want [漏扫队友]", health.MissingMembers)
	}

	// Ensure 指尖谈柔情 stayed 指尖谈柔情 (not pulled back to historical 指尖谈桑情)
	recs := a.store.RecordsByBatchID(health.BatchID)
	if recs[0].Name != "指尖谈柔情" || recs[1].Name != "宁采臣" || recs[2].Name != "王小虎" {
		t.Fatalf("resolved names = [%s, %s, %s]", recs[0].Name, recs[1].Name, recs[2].Name)
	}
	// Out-of-template row must NOT auto-enter template.
	if len(ts.Get().Members) != 3 {
		t.Fatalf("template polluted, members=%d", len(ts.Get().Members))
	}
}

func TestTemplateRecognize_VisualMatchRescuesGarbledName(t *testing.T) {
	a, _ := newTestApp(t)
	ts := a.ensureTemplateStore()

	darkBg := color.RGBA{R: 7, G: 36, B: 49, A: 255}
	tealBg := color.RGBA{R: 65, G: 137, B: 130, A: 255}
	whiteInk := color.RGBA{R: 240, G: 240, B: 240, A: 255}
	goldInk := color.RGBA{R: 202, G: 183, B: 142, A: 255}

	bars := [][4]int{
		{4, 2, 10, 14},
		{10, 6, 38, 10},
		{38, 2, 44, 14},
		{20, 2, 26, 14},
	}
	cropTpl := drawGlyphPattern(darkBg, whiteInk, 56, 18, bars)
	if _, err := ts.AddMember("壞壞呦余藉", nil, cropTpl); err != nil {
		t.Fatalf("add member: %v", err)
	}

	// Full capture image places the same glyph on a teal highlighted background at y=10..28.
	fullImg := drawGlyphPattern(tealBg, goldInk, 160, 60, [][4]int{
		{12, 12, 18, 24},
		{18, 16, 46, 20},
		{46, 12, 52, 24},
		{28, 12, 34, 24},
	})

	a.ocr = fakeOCR{result: OCRResult{
		Engine: engineTencent,
		Items: []OCRItem{
			{Text: "???", Confidence: 0.40, Box: mkRect(8, 10, 62, 28)},
			{Text: "16", Confidence: 0.99, Box: mkRect(126, 10, 140, 26)},
		},
	}}

	added, last, health, err := a.recognizeAndStoreWithHealth(fullImg, "cap.png", time.Time{})
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if added != 1 || last.Name != "壞壞呦余藉" {
		t.Fatalf("expected visual match to rescue name to 壞壞呦余藉, got added=%d name=%q", added, last.Name)
	}
	if health.MatchedCount != 1 || len(health.OutOfTemplate) != 0 {
		t.Fatalf("unexpected health: %+v", health)
	}
}

func TestTemplateRecognize_Tier1CropRescan(t *testing.T) {
	a, _ := newTestApp(t)
	ts := a.ensureTemplateStore()
	if _, err := ts.AddMember("指尖谈柔情", nil, nil); err != nil {
		t.Fatalf("add member: %v", err)
	}

	calls := 0
	a.ocr = scriptedOCR{fn: func(img image.Image) (OCRResult, error) {
		calls++
		if calls == 1 {
			// Primary full-image OCR misreads completely
			return OCRResult{
				Engine: engineTencent,
				Items: []OCRItem{
					{Text: "完全错乱", Confidence: 0.5, Box: mkRect(10, 20, 80, 36)},
					{Text: "15", Confidence: 0.99, Box: mkRect(126, 20, 140, 36)},
				},
			}, nil
		}
		// Tier-1 upscaled crop rescan reads it right
		return OCRResult{
			Engine: engineTencent,
			Items: []OCRItem{
				{Text: "指尖谈柔情", Confidence: 0.98, Box: mkRect(2, 2, 60, 14)},
			},
		}, nil
	}}

	img := image.NewRGBA(image.Rect(0, 0, 160, 60))
	added, last, health, err := a.recognizeAndStoreWithHealth(img, "cap.png", time.Time{})
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if added != 1 || last.Name != "指尖谈柔情" {
		t.Fatalf("expected Tier-1 rescan to resolve 指尖谈柔情, got %q", last.Name)
	}
	if health.RescanFixes < 1 || calls < 2 {
		t.Fatalf("expected rescan fix >=1 and >=2 OCR calls, got fixes=%d calls=%d", health.RescanFixes, calls)
	}
}

func TestTemplateRecognize_Tier2AutoRecapture(t *testing.T) {
	a, r := newTestApp(t)
	ts := a.ensureTemplateStore()
	for _, n := range []string{"甲", "乙", "丙"} {
		if _, err := ts.AddMember(n, nil, nil); err != nil {
			t.Fatalf("add %s: %v", n, err)
		}
	}

	captureNum := 0
	SetLegacyCaptureFunc(func() (LegacyCaptureResult, error) {
		captureNum++
		return LegacyCaptureResult{
			ScreenshotPath: "cap.png",
			Image:          image.NewRGBA(image.Rect(0, 0, 160, 120)),
		}, nil
	})
	defer SetLegacyCaptureFunc(nil)

	ocrCall := 0
	a.ocr = scriptedOCR{fn: func(img image.Image) (OCRResult, error) {
		ocrCall++
		if captureNum == 1 {
			// First capture misses 乙 and 丙 (2 missing -> triggers Tier-2 retry)
			return OCRResult{
				Engine: engineTencent,
				Items: []OCRItem{
					{Text: "甲", Confidence: 1, Box: mkRect(10, 10, 50, 24)},
					{Text: "20", Confidence: 1, Box: mkRect(126, 10, 140, 24)},
				},
			}, nil
		}
		// Second capture gets all 3 members cleanly
		return OCRResult{
			Engine: engineTencent,
			Items: []OCRItem{
				{Text: "甲", Confidence: 1, Box: mkRect(10, 10, 50, 24)},
				{Text: "20", Confidence: 1, Box: mkRect(126, 10, 140, 24)},
				{Text: "乙", Confidence: 1, Box: mkRect(10, 40, 50, 54)},
				{Text: "19", Confidence: 1, Box: mkRect(126, 40, 140, 54)},
				{Text: "丙", Confidence: 1, Box: mkRect(10, 70, 50, 84)},
				{Text: "18", Confidence: 1, Box: mkRect(126, 70, 140, 84)},
			},
		}, nil
	}}

	req := httptest.NewRequest(http.MethodPost, "/api/ocr", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if captureNum != 2 {
		t.Fatalf("captureNum=%d, want 2 (1 retry)", captureNum)
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			BatchID string             `json:"batch_id"`
			Health  *BatchHealthReport `json:"health"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode resp: %v", err)
	}
	if resp.Data.Health == nil || !resp.Data.Health.RetriedCapture || resp.Data.Health.MatchedCount != 3 {
		t.Fatalf("unexpected health: %+v", resp.Data.Health)
	}
	// Only the winning batch (3 rows) should be committed to Store.
	recs := a.store.RecordsByBatchID(resp.Data.BatchID)
	if len(recs) != 3 {
		t.Fatalf("committed rows=%d, want 3", len(recs))
	}
}

func TestTemplateRecognize_SameBatchDeduplication(t *testing.T) {
	a, _ := newTestApp(t)
	ts := a.ensureTemplateStore()
	_, _ = ts.AddMember("十梦九你", nil, nil)
	_, _ = ts.AddMember("与安生", nil, nil)

	a.ocr = fakeOCR{result: OCRResult{
		Engine: engineTencent,
		Items: []OCRItem{
			{Text: "十梦九你", Confidence: 1.0, Box: mkRect(10, 10, 60, 24)},
			{Text: "18", Confidence: 0.88, Box: mkRect(126, 10, 140, 24)},
			// Duplicate stitch row with missing count
			{Text: "十梦九你", Confidence: 0.90, Box: mkRect(10, 40, 60, 54)},
			{Text: "与安生", Confidence: 1.0, Box: mkRect(10, 70, 60, 84)},
			{Text: "18", Confidence: 0.98, Box: mkRect(126, 70, 140, 84)},
		},
	}}

	img := image.NewRGBA(image.Rect(0, 0, 160, 120))
	added, _, health, err := a.recognizeAndStoreWithHealth(img, "cap.png", time.Time{})
	if err != nil {
		t.Fatalf("recognize: %v", err)
	}
	if added != 2 {
		t.Fatalf("added=%d, want 2 after deduplication", added)
	}
	if len(health.DuplicatesRemoved) != 1 || health.DuplicatesRemoved[0] != "十梦九你" {
		t.Fatalf("DuplicatesRemoved=%v, want [十梦九你]", health.DuplicatesRemoved)
	}
	recs := a.store.RecordsByBatchID(health.BatchID)
	if recs[0].OCRText != "18" {
		t.Fatalf("expected deduplication to keep the row with valid count 18, got %q", recs[0].OCRText)
	}
}

func TestNumericBaseline_AntiRegressionAndMonthlyReset(t *testing.T) {
	t.Run("anti_regression_rescan_and_bounded_fill", func(t *testing.T) {
		a, _ := newTestApp(t)
		ts := a.ensureTemplateStore()
		for _, n := range []string{"甲", "绝世", "丙"} {
			_, _ = ts.AddMember(n, nil, nil)
		}
		// Previous batch: 甲=6, 绝世=6, 丙=6
		tPrev := time.Now().Add(-24 * time.Hour)
		_, _ = a.store.AddWithBatchExact("202612031", "甲", "6", "p.png", tPrev)
		_, _ = a.store.AddWithBatchExact("202612031", "绝世", "6", "p.png", tPrev)
		_, _ = a.store.AddWithBatchExact("202612031", "丙", "6", "p.png", tPrev)

		// Current batch: 绝世 regresses to "5" while neighbors are 6 and 6;
		// digit crop rescan still returns "5", so it is discarded and
		// then uniquely inferred as 6 from neighbors (6..6) + floor (6).
		calls := 0
		a.ocr = scriptedOCR{fn: func(img image.Image) (OCRResult, error) {
			calls++
			if calls == 1 {
				return OCRResult{
					Engine: engineTencent,
					Items: []OCRItem{
						{Text: "甲", Confidence: 1, Box: mkRect(10, 10, 50, 24)},
						{Text: "6", Confidence: 1, Box: mkRect(126, 10, 140, 24)},
						{Text: "绝世", Confidence: 1, Box: mkRect(10, 40, 50, 54)},
						{Text: "5", Confidence: 0.9, Box: mkRect(126, 40, 140, 54)},
						{Text: "丙", Confidence: 1, Box: mkRect(10, 70, 50, 84)},
						{Text: "6", Confidence: 1, Box: mkRect(126, 70, 140, 84)},
					},
				}, nil
			}
			return OCRResult{
				Engine: engineTencent,
				Items:  []OCRItem{{Text: "5", Confidence: 0.85, Box: mkRect(0, 0, 10, 10)}},
			}, nil
		}}

		img := image.NewRGBA(image.Rect(0, 0, 160, 100))
		_, _, health, err := a.recognizeAndStoreWithHealth(img, "cur.png", time.Time{})
		if err != nil {
			t.Fatalf("recognize: %v", err)
		}
		recs := a.store.RecordsByBatchID(health.BatchID)
		if recs[1].OCRText != "6" {
			t.Fatalf("expected 绝世 to infer back to 6, got %q", recs[1].OCRText)
		}
	})

	t.Run("monthly_reset_skips_anti_regression", func(t *testing.T) {
		a, _ := newTestApp(t)
		ts := a.ensureTemplateStore()
		for _, n := range []string{"甲", "乙", "丙", "丁"} {
			_, _ = ts.AddMember(n, nil, nil)
		}
		tPrev := time.Now().Add(-24 * time.Hour)
		for _, n := range []string{"甲", "乙", "丙", "丁"} {
			_, _ = a.store.AddWithBatchExact("202611301", n, "45", "p.png", tPrev)
		}

		// Monthly reset: everyone drops to 1..3
		a.ocr = fakeOCR{result: OCRResult{
			Engine: engineTencent,
			Items: []OCRItem{
				{Text: "甲", Confidence: 1, Box: mkRect(10, 10, 50, 24)},
				{Text: "3", Confidence: 1, Box: mkRect(126, 10, 140, 24)},
				{Text: "乙", Confidence: 1, Box: mkRect(10, 40, 50, 54)},
				{Text: "2", Confidence: 1, Box: mkRect(126, 40, 140, 54)},
				{Text: "丙", Confidence: 1, Box: mkRect(10, 70, 50, 84)},
				{Text: "2", Confidence: 1, Box: mkRect(126, 70, 140, 84)},
				{Text: "丁", Confidence: 1, Box: mkRect(10, 100, 50, 114)},
				{Text: "1", Confidence: 1, Box: mkRect(126, 100, 140, 114)},
			},
		}}

		img := image.NewRGBA(image.Rect(0, 0, 160, 130))
		_, _, health, err := a.recognizeAndStoreWithHealth(img, "reset.png", time.Time{})
		if err != nil {
			t.Fatalf("recognize: %v", err)
		}
		if len(health.EmptyWelfare) != 0 {
			t.Fatalf("expected monthly reset to keep valid low counts, EmptyWelfare=%v", health.EmptyWelfare)
		}
		recs := a.store.RecordsByBatchID(health.BatchID)
		if recs[0].OCRText != "3" || recs[3].OCRText != "1" {
			t.Fatalf("unexpected counts after reset: %s .. %s", recs[0].OCRText, recs[3].OCRText)
		}
	})
}

func TestRenameMember_AndTemplateHTTPHandlers(t *testing.T) {
	a, r := newTestApp(t)
	_, _ = a.store.AddWithBatch("202612091", "指尖谈桑情", "15", "a.png")
	_, _ = a.store.AddWithBatch("202612101", "指尖谈桑情", "16", "b.png")

	// 1. Build template from batch
	body, _ := json.Marshal(map[string]string{"batch_id": "202612091"})
	req := httptest.NewRequest(http.MethodPost, "/api/template/from-batch", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("from-batch status=%d body=%s", w.Code, w.Body.String())
	}

	// 2. GET /api/template
	req = httptest.NewRequest(http.MethodGet, "/api/template", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get template status=%d", w.Code)
	}
	var tplResp struct {
		Code int            `json:"code"`
		Data RosterTemplate `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &tplResp); err != nil || len(tplResp.Data.Members) != 1 {
		t.Fatalf("unexpected template response: %s", w.Body.String())
	}
	memberID := tplResp.Data.Members[0].ID

	// 3. PUT /api/template/members/:id with sync_records=true
	putBody, _ := json.Marshal(map[string]any{
		"canonical_name":    "指尖谈柔情",
		"aliases":           []string{"指尖谈柔情0"},
		"sync_records":      true,
		"keep_old_as_alias": true,
	})
	req = httptest.NewRequest(http.MethodPut, "/api/template/members/"+memberID, bytes.NewReader(putBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("update member status=%d body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"renamed_records":2`) {
		t.Fatalf("expected renamed_records=2, body=%s", w.Body.String())
	}
	for _, rec := range a.store.RecordsByBatchID("202612101") {
		if rec.Name != "指尖谈柔情" {
			t.Fatalf("expected synced record name 指尖谈柔情, got %q", rec.Name)
		}
	}

	// 4. POST /api/template/members
	addBody, _ := json.Marshal(map[string]any{"canonical_name": "新成员"})
	req = httptest.NewRequest(http.MethodPost, "/api/template/members", bytes.NewReader(addBody))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("add member status=%d body=%s", w.Code, w.Body.String())
	}

	// 5. Reject path traversal on crop route
	req = httptest.NewRequest(http.MethodGet, "/api/template/crop/..records.json", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid crop name, got %d", w.Code)
	}

	// 6. GET /api/ocr/health
	req = httptest.NewRequest(http.MethodGet, "/api/ocr/health", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("health status=%d", w.Code)
	}

	// 7. DELETE /api/template
	req = httptest.NewRequest(http.MethodDelete, "/api/template", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("clear template status=%d", w.Code)
	}
}
