package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)

const maxTier1NameRescans = 8

// BatchHealthReport summarizes how well a recognized batch aligned with the
// baseline roster template and what anomalies still need operator attention.
type BatchHealthReport struct {
	BatchID           string    `json:"batch_id"`
	TemplateActive    bool      `json:"template_active"`
	TemplateTotal     int       `json:"template_total"`
	MatchedCount      int       `json:"matched_count"`
	TotalRows         int       `json:"total_rows"`
	OutOfTemplate     []string  `json:"out_of_template,omitempty"`
	MissingMembers    []string  `json:"missing_members,omitempty"`
	EmptyWelfare      []string  `json:"empty_welfare,omitempty"`
	DuplicatesRemoved []string  `json:"duplicates_removed,omitempty"`
	RetriedCapture    bool      `json:"retried_capture"`
	RescanFixes       int       `json:"rescan_fixes"`
	RowGaps           int       `json:"row_gaps"`
	NeedsAttention    bool      `json:"needs_attention"`
	Warnings          []string  `json:"warnings,omitempty"`
	GeneratedAt       time.Time `json:"generated_at"`
}

func healthReportPath(dataPath string) string {
	return filepath.Join(filepath.Dir(dataPath), "latest_health.json")
}

func writeHealthReport(dataPath string, h BatchHealthReport) error {
	if dataPath == "" {
		return nil
	}
	path := healthReportPath(dataPath)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func readHealthReport(dataPath string) (BatchHealthReport, error) {
	var h BatchHealthReport
	if dataPath == "" {
		return h, os.ErrNotExist
	}
	b, err := os.ReadFile(healthReportPath(dataPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return h, nil
		}
		return h, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return h, nil
	}
	if err := json.Unmarshal(b, &h); err != nil {
		return BatchHealthReport{}, err
	}
	return h, nil
}

// upscaleNearest scales img by integer factor using nearest-neighbor sampling to
// preserve crisp game-UI glyph edges.
func upscaleNearest(img image.Image, scale int) image.Image {
	if img == nil || scale <= 1 {
		return img
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
	for y := 0; y < h*scale; y++ {
		sy := b.Min.Y + y/scale
		for x := 0; x < w*scale; x++ {
			dst.Set(x, y, img.At(b.Min.X+x/scale, sy))
		}
	}
	return dst
}

// encodeBinarizedUpscaled crops box from img, upscales 3x, and binarizes
// bright-on-dark glyphs into black ink on white paper for fallback rescanning.
func encodeBinarizedUpscaled(img image.Image, box [][]float64, pad, scale int) image.Image {
	crop := extractBoxCrop(img, box, pad)
	if crop == nil {
		return nil
	}
	b := crop.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	if scale < 1 {
		scale = 1
	}

	thresholds := make([][2]int, h)
	maxes := make([]int, w)
	lumas := make([]int, w)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			maxes[x], lumas[x] = glyphPixelLevels(crop.At(b.Min.X+x, b.Min.Y+y))
		}
		chMin := 120
		if v := medianIntCopy(maxes) + 20; v > chMin {
			chMin = v
		}
		luMin := 60
		if v := medianIntCopy(lumas) + 12; v > luMin {
			luMin = v
		}
		thresholds[y] = [2]int{chMin, luMin}
	}

	dst := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
	for y := 0; y < h*scale; y++ {
		sy := y / scale
		th := thresholds[sy]
		for x := 0; x < w*scale; x++ {
			px := crop.At(b.Min.X+x/scale, b.Min.Y+sy)
			ch, lu := glyphPixelLevels(px)
			if ch > th[0] && lu > th[1] {
				dst.Set(x, y, color.RGBA{A: 255})
			} else {
				dst.Set(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	return dst
}

func rescanNameFromCrop(ocr OCRRecognizer, img image.Image, box [][]float64) (string, bool) {
	if ocr == nil || img == nil || len(box) < 2 {
		return "", false
	}
	crop := extractBoxCrop(img, box, 4)
	if crop == nil {
		return "", false
	}
	upscaled := upscaleNearest(crop, 3)
	res, err := ocr.Recognize(upscaled)
	if err != nil {
		return "", false
	}
	var cand string
	if len(res.Items) > 0 {
		items := append([]OCRItem(nil), res.Items...)
		sort.SliceStable(items, func(i, j int) bool {
			cx1, _, _, ok1 := boxCenter(items[i].Box)
			cx2, _, _, ok2 := boxCenter(items[j].Box)
			if ok1 && ok2 {
				return cx1 < cx2
			}
			return i < j
		})
		parts := make([]string, 0, len(items))
		for _, it := range items {
			t := strings.TrimSpace(it.Text)
			if t != "" {
				parts = append(parts, t)
			}
		}
		cand = strings.Join(parts, "")
	}
	if cand == "" {
		cand = strings.TrimSpace(res.Name)
		if cand == "" || cand == "unknown" {
			lines := strings.Split(res.OCRText, "\n")
			if len(lines) > 0 {
				cand = strings.TrimSpace(lines[0])
			}
		}
	}
	cand = model.CleanName(cand)
	if cand == "" || cand == "unknown" {
		return "", false
	}
	return cand, true
}

func rescanDigitBox(recognizer any, img image.Image, box [][]float64) (int, float64, bool) {
	if recognizer == nil || img == nil || len(box) < 2 {
		return 0, 0, false
	}
	if rescorer, ok := recognizer.(digitRescorer); ok {
		text, conf, err := rescorer.RecognizeDigitsCrop(img, box)
		if err == nil {
			text = strings.TrimSpace(text)
			if digitOnlyRe.MatchString(text) && len(text) <= 3 {
				if n, err := strconv.Atoi(text); err == nil && n >= 0 {
					return n, conf, true
				}
			}
		}
	}
	if ocrRec, ok := recognizer.(OCRRecognizer); ok {
		binCrop := encodeBinarizedUpscaled(img, box, 2, 3)
		if binCrop == nil {
			return 0, 0, false
		}
		res, err := ocrRec.Recognize(binCrop)
		if err != nil {
			return 0, 0, false
		}
		for _, it := range res.Items {
			t := strings.TrimSpace(it.Text)
			if digitOnlyRe.MatchString(t) && len(t) <= 3 {
				if n, err := strconv.Atoi(t); err == nil && n >= 0 {
					return n, it.Confidence, true
				}
			}
		}
		txt := strings.TrimSpace(res.OCRText)
		if digitOnlyRe.MatchString(txt) && len(txt) <= 3 {
			if n, err := strconv.Atoi(txt); err == nil && n >= 0 {
				return n, 0.8, true
			}
		}
	}
	return 0, 0, false
}

// reconcileWithTemplate resolves parsed rows against the baseline template in 5
// stages: exact/alias lookup, visual glyph matching, Tier-1 in-image name
// crop re-OCR, global 1-to-1 fuzzy/unique-substring assignment against unused
// members, and same-batch deduplication.
func reconcileWithTemplate(
	records []ParsedRecord,
	tpl RosterTemplate,
	sigs map[string]glyphSignature,
	ocr OCRRecognizer,
	img image.Image,
) (
	out []ParsedRecord,
	matched map[string]bool,
	outOfTemplate []string,
	duplicatesRemoved []string,
	rescanFixes int,
	logs []string,
) {
	matched = make(map[string]bool)
	if len(records) == 0 {
		return nil, matched, nil, nil, 0, nil
	}

	rowCanon := make([]string, len(records))
	used := make(map[string]bool, len(tpl.Members))

	// Pass 1: exact / alias lookup against template.
	for i := range records {
		norm := normalizeName(records[i].Name)
		m, ok := lookupTemplateByNorm(tpl, norm)
		if !ok && norm == "" {
			trimmed := strings.TrimSpace(records[i].Name)
			for _, cand := range tpl.Members {
				if strings.TrimSpace(cand.CanonicalName) == trimmed {
					m, ok = cand, true
					break
				}
			}
		}
		if ok {
			records[i].Name = m.CanonicalName
			rowCanon[i] = m.CanonicalName
			used[m.CanonicalName] = true
			matched[m.CanonicalName] = true
		}
	}

	// Pass 2: visual crop matching for still-unmatched rows.
	if img != nil && len(sigs) > 0 {
		for i := range records {
			if rowCanon[i] != "" || len(records[i].NameBox) < 2 {
				continue
			}
			crop := extractBoxCrop(img, records[i].NameBox, 2)
			sig, ok := buildGlyphSignature(crop)
			if !ok {
				continue
			}
			canon, score := matchVisualSignature(sig, sigs, used)
			if canon == "" {
				continue
			}
			logs = append(logs, fmt.Sprintf("模板视觉匹配：%q → %q（相似度 %.2f）", records[i].Name, canon, score))
			records[i].Name = canon
			records[i].NameInferred = false
			rowCanon[i] = canon
			used[canon] = true
			matched[canon] = true
		}
	}

	// Pass 3: Tier-1 in-image crop re-OCR for remaining unmatched rows.
	if ocr != nil && img != nil {
		budget := maxTier1NameRescans
		for i := range records {
			if budget <= 0 {
				break
			}
			if rowCanon[i] != "" || len(records[i].NameBox) < 2 {
				continue
			}
			budget--
			cand, ok := rescanNameFromCrop(ocr, img, records[i].NameBox)
			if !ok {
				continue
			}
			if m, hit := lookupTemplateByNorm(tpl, normalizeName(cand)); hit {
				// Allow matching even if already used so Pass 5 can report/dedup genuine duplicates,
				// or prefer unused members cleanly.
				logs = append(logs, fmt.Sprintf("模板局部重扫命中：%q → %q（重扫读作 %q）", records[i].Name, m.CanonicalName, cand))
				records[i].Name = m.CanonicalName
				records[i].NameInferred = false
				rowCanon[i] = m.CanonicalName
				used[m.CanonicalName] = true
				matched[m.CanonicalName] = true
				rescanFixes++
				continue
			}
			if records[i].NameInferred && isValidParsedName(cand) {
				records[i].Name = cand
				records[i].NameInferred = false
				rescanFixes++
			}
		}
	}

	// Pass 4a: Global 1-to-1 fuzzy assignment against UNUSED template members only.
	type pair struct {
		rowIdx int
		free   int
		score  float64
	}
	var free []string
	for _, m := range tpl.Members {
		if !used[m.CanonicalName] {
			free = append(free, m.CanonicalName)
		}
	}
	sort.Strings(free)

	var leftovers []int
	for i := range records {
		if rowCanon[i] == "" && !records[i].NameInferred {
			leftovers = append(leftovers, i)
		}
	}
	if len(leftovers) > 0 && len(free) > 0 {
		pairs := make([]pair, 0, len(leftovers)*len(free))
		for _, rIdx := range leftovers {
			rNorm := normalizeName(records[rIdx].Name)
			if rNorm == "" {
				continue
			}
			for fIdx, fName := range free {
				sc := scoreName(rNorm, normalizeName(fName))
				if sc >= batchAssignFloor {
					pairs = append(pairs, pair{rowIdx: rIdx, free: fIdx, score: sc})
				}
			}
		}
		sort.Slice(pairs, func(a, b int) bool {
			if pairs[a].score != pairs[b].score {
				return pairs[a].score > pairs[b].score
			}
			if pairs[a].rowIdx != pairs[b].rowIdx {
				return pairs[a].rowIdx < pairs[b].rowIdx
			}
			return pairs[a].free < pairs[b].free
		})
		usedFree := make([]bool, len(free))
		for _, p := range pairs {
			if rowCanon[p.rowIdx] != "" || usedFree[p.free] {
				continue
			}
			usedFree[p.free] = true
			target := free[p.free]
			logs = append(logs, fmt.Sprintf("模板归并：%q → %q（相似度 %.2f）", records[p.rowIdx].Name, target, p.score))
			records[p.rowIdx].Name = target
			rowCanon[p.rowIdx] = target
			used[target] = true
			matched[target] = true
		}
	}

	// Pass 4b: Unique substring fallback for truncated multi-char names (e.g. "风祈" -> "流光一剑随风祈").
	for i := range records {
		if rowCanon[i] != "" || records[i].NameInferred {
			continue
		}
		rNorm := normalizeName(records[i].Name)
		if utf8.RuneCountInString(rNorm) < 2 {
			continue
		}
		var hits []string
		for _, m := range tpl.Members {
			if used[m.CanonicalName] {
				continue
			}
			tNorm := normalizeName(m.CanonicalName)
			if utf8.RuneCountInString(tNorm) < 2 {
				continue
			}
			if strings.Contains(tNorm, rNorm) || strings.Contains(rNorm, tNorm) {
				hits = append(hits, m.CanonicalName)
			}
		}
		if len(hits) == 1 {
			target := hits[0]
			logs = append(logs, fmt.Sprintf("模板残名唯一匹配：%q → %q", records[i].Name, target))
			records[i].Name = target
			rowCanon[i] = target
			used[target] = true
			matched[target] = true
		}
	}

	// Pass 5: Same-batch deduplication for template members.
	byCanon := make(map[string][]int)
	for i, c := range rowCanon {
		if c != "" {
			byCanon[c] = append(byCanon[c], i)
		}
	}
	drop := make(map[int]bool)
	dupNames := make([]string, 0)
	for c, idxs := range byCanon {
		if len(idxs) > 1 {
			dupNames = append(dupNames, c)
		}
	}
	sort.Strings(dupNames)
	for _, c := range dupNames {
		idxs := byCanon[c]
		winner := pickBestDuplicateRow(records, idxs)
		for _, idx := range idxs {
			if idx != winner {
				drop[idx] = true
			}
		}
		duplicatesRemoved = append(duplicatesRemoved, c)
		logs = append(logs, fmt.Sprintf("同批去重：模板成员 %q 出现 %d 次，保留最优行并丢弃 %d 条重复行", c, len(idxs), len(idxs)-1))
	}

	out = make([]ParsedRecord, 0, len(records)-len(drop))
	for i := range records {
		if drop[i] {
			continue
		}
		out = append(out, records[i])
		if rowCanon[i] == "" {
			outOfTemplate = append(outOfTemplate, records[i].Name)
		}
	}
	return out, matched, outOfTemplate, duplicatesRemoved, rescanFixes, logs
}

func pickBestDuplicateRow(records []ParsedRecord, idxs []int) int {
	bestIdx := idxs[0]
	bestScore := -1e9
	for _, idx := range idxs {
		rec := records[idx]
		score := rec.NameConfidence*10 + rec.CountConfidence*10
		if n, err := strconv.Atoi(strings.TrimSpace(rec.Count)); err == nil && n >= 0 {
			score += 1000
			if fitsNeighbors(records, idx, n) {
				score += 200
			}
		}
		if score > bestScore {
			bestScore = score
			bestIdx = idx
		}
	}
	return bestIdx
}

func fitsNeighbors(records []ParsedRecord, idx, val int) bool {
	for j := idx - 1; j >= 0; j-- {
		if prev, err := strconv.Atoi(strings.TrimSpace(records[j].Count)); err == nil && prev >= 0 {
			if val > prev {
				return false
			}
			break
		}
	}
	for j := idx + 1; j < len(records); j++ {
		if next, err := strconv.Atoi(strings.TrimSpace(records[j].Count)); err == nil && next >= 0 {
			if val < next {
				return false
			}
			break
		}
	}
	return true
}

// detectMonthlyReset returns true when enough comparable rows show a systemic
// downward reset (new cycle), so anti-regression must not discard valid small counts.
func detectMonthlyReset(records []ParsedRecord, prevCounts map[string]int) bool {
	if len(prevCounts) == 0 || len(records) == 0 {
		return false
	}
	comparable := 0
	decreased := 0
	var deltas []int
	for _, rec := range records {
		prev, ok := prevCounts[rec.Name]
		if !ok {
			continue
		}
		curr, err := strconv.Atoi(strings.TrimSpace(rec.Count))
		if err != nil || curr < 0 {
			continue
		}
		comparable++
		deltas = append(deltas, curr-prev)
		if curr < prev {
			decreased++
		}
	}
	if comparable < 3 {
		return false
	}
	sort.Ints(deltas)
	medianDelta := deltas[len(deltas)/2]
	if medianDelta < 0 {
		return true
	}
	return comparable >= 5 && decreased*10 >= comparable*4
}

// applyNumericBaseline checks each row against prevCounts. Regressing digits are
// first re-scanned from their crop; if still lower than prev, they are cleared
// and filled ONLY when descending neighbors + previous lower bound uniquely
// determine a single value.
func applyNumericBaseline(records []ParsedRecord, prevCounts map[string]int, recognizer any, img image.Image) (int, []string) {
	if len(records) == 0 || len(prevCounts) == 0 {
		return 0, nil
	}
	if detectMonthlyReset(records, prevCounts) {
		return 0, []string{"检测到福利周期重置，本次跳过上批次数字防倒退校验"}
	}

	var logs []string
	fixed := 0
	discarded := false

	for i := range records {
		rec := &records[i]
		prev, ok := prevCounts[rec.Name]
		if !ok {
			continue
		}
		curr, err := strconv.Atoi(strings.TrimSpace(rec.Count))
		if err != nil || curr < 0 || curr >= prev {
			continue
		}
		if rescanned, conf, hit := rescanDigitBox(recognizer, img, rec.CountBox); hit && rescanned >= prev && rescanned <= 999 {
			logs = append(logs, fmt.Sprintf("数字基线重扫修复：第%d行 %s %d → %d", i+1, rec.Name, curr, rescanned))
			rec.Count = strconv.Itoa(rescanned)
			rec.CountConfidence = conf
			rec.CountInferred = false
			fixed++
			continue
		}
		logs = append(logs, fmt.Sprintf("警告：第%d行 %s 的数字 %d 小于上批次 %d，疑似误读已丢弃", i+1, rec.Name, curr, prev))
		rec.Count = ""
		rec.CountConfidence = 0
		rec.CountInferred = false
		discarded = true
	}

	if discarded || hasBlankCount(records) {
		inferred, unresolved := fillMissingCountsWithFloors(records, prevCounts)
		for _, i := range inferred {
			logs = append(logs, fmt.Sprintf("数字基线补全：第%d行 %s=%s（降序邻居与上批次唯一确定）", i+1, records[i].Name, records[i].Count))
		}
		for _, i := range unresolved {
			if prev, ok := prevCounts[records[i].Name]; ok {
				logs = append(logs, fmt.Sprintf("警告：第%d行 %s 数字待人工确认（不小于上批次 %d）", i+1, records[i].Name, prev))
			}
		}
	}
	return fixed, logs
}

func hasBlankCount(records []ParsedRecord) bool {
	for _, r := range records {
		if strings.TrimSpace(r.Count) == "" {
			return true
		}
	}
	return false
}

func fillMissingCountsWithFloors(records []ParsedRecord, prevCounts map[string]int) (inferred []int, unresolved []int) {
	numeric := make([]int, len(records))
	for i, r := range records {
		n, err := strconv.Atoi(strings.TrimSpace(r.Count))
		if r.Count == "" || err != nil || n < 0 {
			numeric[i] = -1
			continue
		}
		numeric[i] = n
	}

	prev := -1
	violations := 0
	for _, n := range numeric {
		if n < 0 {
			continue
		}
		if prev >= 0 && n > prev {
			violations++
		}
		prev = n
	}

	for i, n := range numeric {
		if n >= 0 {
			continue
		}
		low, hasLow := nextKnown(numeric, i, 1)
		high, hasHigh := nextKnown(numeric, i, -1)
		if floor, ok := prevCounts[records[i].Name]; ok {
			if !hasLow || floor > low {
				low = floor
				hasLow = true
			}
		}
		if violations == 0 && hasLow && hasHigh && low == high {
			records[i].Count = strconv.Itoa(low)
			records[i].CountInferred = true
			numeric[i] = low
			inferred = append(inferred, i)
			continue
		}
		unresolved = append(unresolved, i)
	}
	return inferred, unresolved
}

func computeBatchHealth(
	tpl RosterTemplate,
	records []ParsedRecord,
	matched map[string]bool,
	outOfTemplate []string,
	duplicatesRemoved []string,
	rescanFixes int,
	rowGaps int,
	warnings []string,
) BatchHealthReport {
	h := BatchHealthReport{
		TemplateActive:    len(tpl.Members) > 0,
		TemplateTotal:     len(tpl.Members),
		MatchedCount:      len(matched),
		TotalRows:         len(records),
		OutOfTemplate:     outOfTemplate,
		DuplicatesRemoved: duplicatesRemoved,
		RescanFixes:       rescanFixes,
		RowGaps:           rowGaps,
		Warnings:          warnings,
		GeneratedAt:       time.Now(),
	}
	for _, m := range tpl.Members {
		if !matched[m.CanonicalName] {
			h.MissingMembers = append(h.MissingMembers, m.CanonicalName)
		}
	}
	for _, r := range records {
		if strings.TrimSpace(r.Count) == "" {
			h.EmptyWelfare = append(h.EmptyWelfare, r.Name)
		}
	}
	h.NeedsAttention = len(h.OutOfTemplate) > 0 || len(h.MissingMembers) > 0 || len(h.EmptyWelfare) > 0 || len(h.DuplicatesRemoved) > 0 || h.RowGaps > 0
	return h
}

func shouldRetryCapture(h BatchHealthReport) bool {
	if !h.TemplateActive {
		return false
	}
	if len(h.DuplicatesRemoved) > 0 || h.RowGaps > 0 {
		return true
	}
	if len(h.MissingMembers) >= 2 {
		return true
	}
	if len(h.OutOfTemplate) >= 2 && len(h.MissingMembers) >= 1 {
		return true
	}
	return false
}

// isBetterCandidate returns true if cand is strictly better than base.
func isBetterCandidate(cand, base BatchHealthReport) bool {
	if cand.MatchedCount != base.MatchedCount {
		return cand.MatchedCount > base.MatchedCount
	}
	if len(cand.EmptyWelfare) != len(base.EmptyWelfare) {
		return len(cand.EmptyWelfare) < len(base.EmptyWelfare)
	}
	candNoise := len(cand.DuplicatesRemoved) + cand.RowGaps + len(cand.OutOfTemplate)
	baseNoise := len(base.DuplicatesRemoved) + base.RowGaps + len(base.OutOfTemplate)
	return candNoise < baseNoise
}
