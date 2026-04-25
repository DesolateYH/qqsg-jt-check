package webapp

import (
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
}

var digitOnlyRe = regexp.MustCompile(`^\d+$`)

// ParseOCRRecordsWithBoxes uses bounding-box geometry to pair name/count per row.
// When boxes are available this is more reliable than text-line regex matching
// because PaddleOCR can interleave cells from different rows.
func ParseOCRRecordsWithBoxes(items []OCRItem) []ParsedRecord {
	if len(items) == 0 {
		return nil
	}
	type entry struct {
		text       string
		confidence float64
		box        [][]float64
		cx, cy     float64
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
	tol := medianFloat(heights) * 0.6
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

	results := make([]ParsedRecord, 0, len(rows))
	for _, row := range rows {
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
		if !isValidParsedName(name) {
			continue
		}
		confAvg := 0.0
		if nameConfN > 0 {
			confAvg = nameConf / float64(nameConfN)
		}
		cleanedName := model.CleanName(name)
		results = append(results, ParsedRecord{
			Name:            cleanedName,
			Count:           row[countIdx].text,
			NameBox:         nameBox,
			CountBox:        row[countIdx].box,
			NameConfidence:  confAvg,
			CountConfidence: row[countIdx].confidence,
		})
	}
	return results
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

var punctNameRe = regexp.MustCompile(`^[_\-\.、，。；！？\s®]+$`)

func isValidParsedName(name string) bool {
	if name == "" {
		return false
	}
	if strings.Contains(name, ":") {
		return false
	}
	if regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(name) {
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
