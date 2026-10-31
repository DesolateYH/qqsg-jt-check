package webapp

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)

type ParsedRecord struct {
	Name            string
	Count           string
	NameBox         [][]float64
	CountBox        [][]float64
	NameConfidence  float64
	CountConfidence float64
	// CountInferred marks a count that no engine read and that fillMissingCounts
	// derived from the neighbouring rows instead.
	CountInferred bool
	// RawName is the engine's original text for the name (before CleanName).
	RawName string
	// NameInferred marks a row whose name was not read (placeholder) or that
	// was rescued without any count to vouch for it.
	NameInferred bool
}

var digitOnlyRe = regexp.MustCompile(`^\d+$`)

// entry is one OCR cell with its box reduced to a center, as the row clusterer
// and the count-column test both need.
type entry struct {
	text       string
	confidence float64
	box        [][]float64
	cx, cy     float64
}

// ParseOCRRecordsWithBoxes uses bounding-box geometry to pair name/count per row.
// When boxes are available this is more reliable than text-line regex matching
// because PaddleOCR can interleave cells from different rows.
func ParseOCRRecordsWithBoxes(items []OCRItem) []ParsedRecord {
	if len(items) == 0 {
		return nil
	}
	entries := make([]entry, 0, len(items))
	heights := make([]float64, 0, len(items))
	for _, it := range items {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		cx, cy, h, ok := boxCenter(it.Box)
		if !ok {
			continue
		}
		entries = append(entries, entry{
			text:       text,
			confidence: it.Confidence,
			box:        it.Box,
			cx:         cx,
			cy:         cy,
		})
		heights = append(heights, h)
	}
	if len(entries) == 0 {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].cy < entries[j].cy })

	// Cluster by y proximity using a tolerance proportional to median box height.
	medianH := medianFloat(heights)
	tol := medianH * 0.6
	if tol <= 0 {
		tol = 10
	}
	var rows [][]entry
	current := []entry{entries[0]}
	for i := 1; i < len(entries); i++ {
		if entries[i].cy-current[len(current)-1].cy <= tol {
			current = append(current, entries[i])
		} else {
			rows = append(rows, current)
			current = []entry{entries[i]}
		}
	}
	rows = append(rows, current)

	// Rows are emitted in top-to-bottom order, so the slot each row occupies is
	// reserved up front: a row whose count went unread can only be judged after
	// the successful rows have shown where the count column sits, and it still
	// has to land in its original position (fillMissingCounts reads neighbours).
	results := make([]ParsedRecord, len(rows))
	filled := make([]bool, len(rows))
	var countless []int
	countColumn := newSpanAccumulator()
	unnamed := 0
	for rowIdx, row := range rows {
		sort.Slice(row, func(i, j int) bool { return row[i].cx < row[j].cx })
		// Right-most purely numeric entry is the count; everything left of it is the name.
		countIdx := -1
		for i := len(row) - 1; i >= 0; i-- {
			if digitOnlyRe.MatchString(row[i].text) {
				countIdx = i
				break
			}
		}
		if countIdx < 0 {
			countless = append(countless, rowIdx)
			continue
		}
		// Welfare counts are small numbers; a long digit run at the row's
		// right edge is watermark noise, not a count.
		if len(row[countIdx].text) > 3 {
			continue
		}
		nameParts := make([]string, 0, countIdx)
		var nameBox [][]float64
		var nameConf float64
		var nameConfN int
		for i := 0; i < countIdx; i++ {
			nameParts = append(nameParts, row[i].text)
			if nameBox == nil {
				nameBox = row[i].box
			}
			nameConf += row[i].confidence
			nameConfN++
		}
		name := strings.TrimSpace(strings.Join(nameParts, ""))
		nameInferred := false
		// A row with a plausible count is a real player even when the name is
		// pure digits or symbols ("198888802", "1992ヽヽ", "___彡、〇百"), so
		// no name-shape filtering here — only timestamp lines are excluded.
		if isTimestampLikeName(name) {
			continue
		}
		if name == "" {
			// A count-only cluster is only a real (name-unreadable) player when
			// its box spans a single row. A digit box much taller than the
			// median row is column bleed - several rows' counts detected as one
			// region (e.g. "21"+"22"+"22") - not a person.
			if _, _, h, ok := boxCenter(row[countIdx].box); ok && medianH > 0 && h > medianH*1.8 {
				continue
			}
			// Name failed OCR entirely; keep the person visible under a
			// placeholder instead of silently undercounting.
			unnamed++
			name = fmt.Sprintf("未识别(%d)", unnamed)
			nameInferred = true
		}
		confAvg := 0.0
		if nameConfN > 0 {
			confAvg = nameConf / float64(nameConfN)
		}
		cleanedName := model.CleanName(name)
		if cleanedName == "" {
			// Symbol-only names get emptied by CleanName; keep the raw text.
			cleanedName = name
		}
		results[rowIdx] = ParsedRecord{
			Name:            cleanedName,
			Count:           row[countIdx].text,
			NameBox:         nameBox,
			CountBox:        row[countIdx].box,
			NameConfidence:  confAvg,
			CountConfidence: row[countIdx].confidence,
			RawName:         name,
			NameInferred:    nameInferred,
		}
		filled[rowIdx] = true
		countColumn.add(row[countIdx].box)
	}

	rescueCountlessRows(rows, countless, countColumn, results, filled)

	out := make([]ParsedRecord, 0, len(rows))
	for i := range results {
		if filled[i] {
			out = append(out, results[i])
		}
	}
	return out
}

// rescueCountlessRows keeps rows whose count column came back empty. The count
// digits are the first thing an engine loses (they are the smallest glyphs on
// the panel), and dropping the whole row for it undercounts the roster with no
// trace - on 2026-08-05 that silently cost 3 of 73 people.
//
// A row only qualifies when nothing readable as a count sits where the count
// belongs. Text that spans the count column means the row is not a data row (a
// header, or the screenshot's timestamp banner), and inventing a blank count for
// it would add a phantom person instead of recovering a real one. That test
// needs at least one successfully parsed row to locate the column, so a page
// where every count failed rescues nothing and still falls through to the
// flat-text parser.
//
// A single mangled glyph sitting inside the column is the opposite case: it is
// the count, read wrong. Both rows lost on 2026-09-07 died that way with their
// names read perfectly at confidence 1.00 - "9" came back as "己" (0.45) and "8"
// as "a" (0.46) - and each cost a real person their row plus a bogus "整行未识别"
// warning. See isGarbledCountCell.
func rescueCountlessRows(rows [][]entry, countless []int, countColumn spanAccumulator, results []ParsedRecord, filled []bool) {
	if len(countless) == 0 {
		return
	}
	x0, x1, ok := countColumn.span()
	if !ok {
		return
	}
	for _, rowIdx := range countless {
		row := rows[rowIdx]
		texts := make([]string, 0, len(row))
		var nameBox [][]float64
		var nameConf float64
		occupied := false
		for _, e := range row {
			if minX, _, maxX, _, ok := boxBoundsX(e.box); ok && minX < x1 && x0 < maxX {
				if isGarbledCountCell(e, x0, x1) {
					// A failed digit read, not evidence that this is not a person.
					continue
				}
				occupied = true
				break
			}
			texts = append(texts, e.text)
			if nameBox == nil {
				nameBox = e.box
			}
			nameConf += e.confidence
		}
		if occupied || len(texts) == 0 {
			continue
		}
		name := model.CleanName(strings.TrimSpace(strings.Join(texts, "")))
		// No count to vouch for this row, so the name has to carry it on its own:
		// digit-only, single-character and punctuation-only text is noise here.
		if !isValidParsedName(name) {
			continue
		}
		results[rowIdx] = ParsedRecord{
			Name:           name,
			Count:          "",
			NameBox:        nameBox,
			NameConfidence: nameConf / float64(len(texts)),
			RawName:        strings.TrimSpace(strings.Join(texts, "")),
			NameInferred:   true,
		}
		filled[rowIdx] = true
	}
}

// isGarbledCountCell reports whether a non-digit cell in the count column is a
// count the engine failed to read rather than a reason to discard the row.
//
// Shape decides it, not text: a mangled digit occupies exactly the space a digit
// would ("己" at x=129..136 where the column is 128.7..136.3), while everything
// that legitimately disqualifies a row - the timestamp banner at x=9..158, a
// panel header - is far wider because it is not confined to the column. Length
// backs that up, since no misread of a one- or two-digit count runs long.
// Confidence deliberately does not: the observed misreads were weak (0.45/0.46)
// but so are plenty of correctly-read digits on this panel (down to 0.45), and
// betting the row on that number would trade one silent loss for another.
func isGarbledCountCell(e entry, x0, x1 float64) bool {
	if utf8.RuneCountInString(e.text) > 2 {
		return false
	}
	minX, _, maxX, _, ok := boxBoundsX(e.box)
	if !ok {
		return false
	}
	column := x1 - x0
	if column <= 0 {
		return false
	}
	// Comfortably inside the column: at most twice its width, centred on it.
	if maxX-minX > column*2 {
		return false
	}
	center := (minX + maxX) / 2
	return center > x0-column/2 && center < x1+column/2
}

// spanAccumulator collects the horizontal extent of the count column from the
// rows that did parse, so rows that did not can be tested against it.
type spanAccumulator struct {
	mins, maxs []float64
}

func newSpanAccumulator() spanAccumulator { return spanAccumulator{} }

func (s *spanAccumulator) add(box [][]float64) {
	minX, _, maxX, _, ok := boxBoundsX(box)
	if !ok {
		return
	}
	s.mins = append(s.mins, minX)
	s.maxs = append(s.maxs, maxX)
}

// span returns the median left and right edge of the collected boxes. Medians
// rather than extremes: one column-bleed box must not stretch the column across
// half the page.
func (s spanAccumulator) span() (x0, x1 float64, ok bool) {
	if len(s.mins) == 0 {
		return 0, 0, false
	}
	return medianFloat(s.mins), medianFloat(s.maxs), true
}

func boxBoundsX(box [][]float64) (minX, minY, maxX, maxY float64, ok bool) {
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		if !ok {
			minX, maxX, minY, maxY, ok = pt[0], pt[0], pt[1], pt[1], true
			continue
		}
		if pt[0] < minX {
			minX = pt[0]
		}
		if pt[0] > maxX {
			maxX = pt[0]
		}
		if pt[1] < minY {
			minY = pt[1]
		}
		if pt[1] > maxY {
			maxY = pt[1]
		}
	}
	return minX, minY, maxX, maxY, ok
}

func boxCenter(box [][]float64) (cx, cy, height float64, ok bool) {
	if len(box) < 2 {
		return 0, 0, 0, false
	}
	var minX, minY, maxX, maxY float64
	first := true
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		x, y := pt[0], pt[1]
		if first {
			minX, maxX = x, x
			minY, maxY = y, y
			first = false
			continue
		}
		if x < minX {
			minX = x
		} else if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		} else if y > maxY {
			maxY = y
		}
	}
	if first {
		return 0, 0, 0, false
	}
	return (minX + maxX) / 2, (minY + maxY) / 2, maxY - minY, true
}

func medianFloat(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	sorted := append([]float64(nil), xs...)
	sort.Float64s(sorted)
	return sorted[len(sorted)/2]
}

var (
	punctNameRe = regexp.MustCompile(`^[_\-\.、，。；！？\s®]+$`)
	dateNameRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// isTimestampLikeName reports whether the text is a leftover of the screenshot
// timestamp header rather than a player name.
func isTimestampLikeName(name string) bool {
	return strings.Contains(name, ":") || dateNameRe.MatchString(name)
}

// isValidParsedName applies name-shape noise filters. Only use it where there
// is no accompanying count to vouch for the row (e.g. the flat-text fallback
// parser); players named with pure digits or symbols do exist.
func isValidParsedName(name string) bool {
	if name == "" {
		return false
	}
	if isTimestampLikeName(name) {
		return false
	}
	if digitOnlyRe.MatchString(name) {
		return false
	}
	if utf8.RuneCountInString(name) <= 1 {
		return false
	}
	if punctNameRe.MatchString(name) {
		return false
	}
	return true
}

func ParseOCRRecords(text string) []ParsedRecord {
	var results []ParsedRecord

	text = strings.ReplaceAll(text, "\r", "\n")

	re := regexp.MustCompile(`([^\s]+)\s+(\d+)`)
	matches := re.FindAllStringSubmatch(text, -1)

	for _, match := range matches {
		if len(match) == 3 {
			name := strings.TrimSpace(match[1])
			count := strings.TrimSpace(match[2])
			if !isValidParsedName(name) {
				continue
			}
			results = append(results, ParsedRecord{
				Name:  model.CleanName(name),
				Count: count,
			})
		}
	}
	return results
}

func isChinese(str string) bool {
	for _, r := range str {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

func intToString(v int) string {
	return strconv.Itoa(v)
}

func csvEscape(s string) string {
	if strings.ContainsAny(s, "\",\n\r") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}
