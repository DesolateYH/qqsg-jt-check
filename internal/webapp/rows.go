package webapp

import (
	"fmt"
	"strconv"
	"strings"
)

// The roster panel is sorted by the welfare count, descending - every batch
// recorded so far (2026-08-02/03/05, 214 records) is strictly non-increasing
// from top to bottom. That single invariant does two jobs:
//
//   - a count the engine failed to read is uniquely determined whenever the
//     rows above and below it agree, which is the common case in a roster where
//     most people share the same number;
//   - a count that jumps back up cannot be right, which catches the misread
//     class the confidence score does not (re-reading row 14 of 2026-08-05 in
//     isolation returned "0" at 0.71 confidence - confidently wrong).
//
// Nothing is inferred unless the column is actually descending: on any other
// image (an ad-hoc upload, a page whose counts came back scrambled) filling in
// values would fabricate data, so the check reports and changes nothing.

// countBound is the range an unresolved count is known to lie in, from its
// neighbours. An open end means the row is at the top or bottom of the page.
type countBound struct {
	Low, High       int
	HasLow, HasHigh bool
}

// countCheck reports what fillMissingCounts did and what still needs a human.
type countCheck struct {
	// Inferred holds the record indices whose count was filled in.
	Inferred []int
	// Unresolved holds the record indices still without a count, with Bounds
	// carrying whatever the neighbours constrain them to.
	Unresolved []int
	Bounds     map[int]countBound
	// Rejected holds the record indices whose count was read but cannot fit the
	// panel's descending order. Their Count is cleared before anything is
	// inferred, so a confidently-wrong digit cannot poison its neighbours'
	// bounds; Discarded keeps what was read, for the log.
	Rejected  []int
	Discarded map[int]string
	// Violations holds order breaks that were left in place. They only occur
	// when the column is too short or too scrambled to call any single reading
	// impossible, i.e. this is not a descending roster - nothing is inferred.
	Violations []int
}

// A misread count has to be recognised as the misread, not merely noticed. The
// old check compared each count with the one above it and blamed whichever row
// climbed back up, which on 2026-09-07 pointed at three correctly-read "8"s and
// left the three "0"s that caused them looking authoritative. Picking the
// longest reading of the column that never increases blames the "0"s instead,
// and - because those readings are then cleared - the rows around them stop
// being bounded to an impossible 0~0 and resolve to 8 like their neighbours.
const (
	// minCountsForOrderCheck is how many counts must have been read before the
	// descending order is established well enough to call one of them
	// impossible. On a handful of rows a single disagreement is as likely to be
	// the page not being a roster at all.
	minCountsForOrderCheck = 5
	// maxRejectShare caps the share of read counts that may be discarded as
	// misreads. Past it the column is not descending in the first place, and
	// "repairing" it would fabricate a roster out of some other panel. A third
	// is far above the real operating point (3 of 52 on 2026-09-07) and far
	// below what a genuinely unordered column costs: the longest non-increasing
	// run of n shuffled values is only about 2*sqrt(n) long, so a scrambled page
	// has to discard most of itself and is refused.
	maxRejectShare = 1.0 / 3.0
)

// fillMissingCounts discards the counts that the descending order proves wrong,
// fills every count that it determines uniquely, in place, and reports the rest.
// Records must be in top-to-bottom page order.
func fillMissingCounts(records []ParsedRecord) countCheck {
	check := countCheck{Bounds: map[int]countBound{}, Discarded: map[int]string{}}

	// numeric holds each record's parsed count, or -1 when absent/unparseable.
	numeric := make([]int, len(records))
	for i, r := range records {
		n, err := strconv.Atoi(r.Count)
		if r.Count == "" || err != nil || n < 0 {
			numeric[i] = -1
			continue
		}
		numeric[i] = n
	}

	dropImpossibleCounts(records, numeric, &check)

	// Whatever order breaks survive the pass above mean the column is not
	// descending, so nothing below may be inferred from it.
	prev := -1
	for i, n := range numeric {
		if n < 0 {
			continue
		}
		if prev >= 0 && n > prev {
			check.Violations = append(check.Violations, i)
		}
		prev = n
	}

	for i, n := range numeric {
		if n >= 0 {
			continue
		}
		low, hasLow := nextKnown(numeric, i, 1)    // below: an upper bound is above
		high, hasHigh := nextKnown(numeric, i, -1) // above: a lower bound is below
		bound := countBound{Low: low, High: high, HasLow: hasLow, HasHigh: hasHigh}
		if len(check.Violations) == 0 && hasLow && hasHigh && low == high {
			records[i].Count = strconv.Itoa(low)
			records[i].CountInferred = true
			numeric[i] = low
			check.Inferred = append(check.Inferred, i)
			continue
		}
		check.Unresolved = append(check.Unresolved, i)
		check.Bounds[i] = bound
	}
	return check
}

// dropImpossibleCounts clears the counts that are not part of the column's
// longest non-increasing reading, recording them on check. It is a no-op when
// too few counts were read to judge, or when so many disagree that the column
// simply is not descending; numeric and the records are then left untouched and
// the caller's order check reports the breaks as before.
func dropImpossibleCounts(records []ParsedRecord, numeric []int, check *countCheck) {
	read := make([]int, 0, len(numeric))
	for i, n := range numeric {
		if n >= 0 {
			read = append(read, i)
		}
	}
	if len(read) < minCountsForOrderCheck {
		return
	}
	vals := make([]int, len(read))
	confs := make([]float64, len(read))
	for k, i := range read {
		vals[k], confs[k] = numeric[i], records[i].CountConfidence
	}
	keep := longestNonIncreasing(vals, confs)
	var drop []int
	for k, i := range read {
		if !keep[k] {
			drop = append(drop, i)
		}
	}
	if float64(len(drop)) > float64(len(read))*maxRejectShare {
		return
	}
	for _, i := range drop {
		check.Discarded[i] = records[i].Count
		check.Rejected = append(check.Rejected, i)
		records[i].Count = ""
		records[i].CountConfidence = 0
		numeric[i] = -1
	}
}

// longestNonIncreasing marks, for counts given in page order, the longest
// subsequence that never increases. Length decides first: on a full page the
// three "0"s of 2026-09-07 could only be kept by discarding every one of the
// thirteen rows below them. Equal-length readings are then settled by total
// confidence, which is what separates them on a short page - there the engine
// was surer of the "8"s (1.00/0.72/0.62) than of the "0"s (0.66/0.53/0.61).
func longestNonIncreasing(vals []int, confs []float64) []bool {
	n := len(vals)
	if n == 0 {
		return nil
	}
	length := make([]int, n)
	score := make([]float64, n)
	prev := make([]int, n)
	best := 0
	for i := 0; i < n; i++ {
		length[i], score[i], prev[i] = 1, confs[i], -1
		for j := 0; j < i; j++ {
			if vals[j] < vals[i] {
				continue
			}
			if length[j]+1 > length[i] || (length[j]+1 == length[i] && score[j]+confs[i] > score[i]) {
				length[i], score[i], prev[i] = length[j]+1, score[j]+confs[i], j
			}
		}
		if length[i] > length[best] || (length[i] == length[best] && score[i] > score[best]) {
			best = i
		}
	}
	keep := make([]bool, n)
	for i := best; i >= 0; i = prev[i] {
		keep[i] = true
	}
	return keep
}

// minRowsForPitch is how many parsed rows it takes before their spacing is a
// trustworthy estimate of the panel's row pitch. Below that a single tall or
// merged box skews the median enough to invent gaps.
const minRowsForPitch = 5

// rowGap is a stretch of page where the row pitch says rows exist but nothing
// was parsed: After is the index of the last record before the hole and Rows is
// how many rows fit in it.
type rowGap struct {
	After int
	Rows  int
}

// findRowGaps reports rows that produced no record at all - neither name nor
// count read, so rescueCountlessRows has nothing to work with either. The
// roster's rows are evenly spaced (27.5px on the 2026-08 captures), so a gap of
// roughly twice the pitch between two parsed rows means one row went missing
// entirely. Returns the estimated pitch and the gaps found.
func findRowGaps(records []ParsedRecord) (float64, []rowGap) {
	centers := make([]float64, 0, len(records))
	for _, r := range records {
		box := r.CountBox
		if box == nil {
			box = r.NameBox
		}
		if _, cy, _, ok := boxCenter(box); ok {
			centers = append(centers, cy)
		} else {
			// A record with no geometry breaks the chain; give up rather than
			// measure across it.
			return 0, nil
		}
	}
	if len(centers) < minRowsForPitch {
		return 0, nil
	}
	diffs := make([]float64, 0, len(centers)-1)
	for i := 1; i < len(centers); i++ {
		diffs = append(diffs, centers[i]-centers[i-1])
	}
	pitch := medianFloat(diffs)
	if pitch <= 0 {
		return 0, nil
	}
	var gaps []rowGap
	for i, d := range diffs {
		// Round to the nearest whole number of pitches; 1 means adjacent rows.
		k := int(d/pitch + 0.5)
		if k > 1 {
			gaps = append(gaps, rowGap{After: i, Rows: k - 1})
		}
	}
	return pitch, gaps
}

// rowCheckMessages fills in every count the descending order determines and
// returns the diagnostics the operator needs to see. Undercounting used to be
// completely silent - on 2026-08-05 three of 73 people were dropped and the log
// only said "识别完成：新增 70 条记录" - so every rescue, every guess and every
// hole is reported by name and row number here.
func rowCheckMessages(records []ParsedRecord) []string {
	if len(records) == 0 {
		return nil
	}
	check := fillMissingCounts(records)
	_, gaps := findRowGaps(records)

	msgs := []string{fmt.Sprintf("本次解析 %d 行", len(records))}
	for _, i := range check.Rejected {
		msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 的数字读成了 %s，与花名册降序矛盾，已按误读丢弃",
			i+1, records[i].Name, check.Discarded[i]))
	}
	if len(check.Inferred) > 0 {
		parts := make([]string, 0, len(check.Inferred))
		for _, i := range check.Inferred {
			parts = append(parts, fmt.Sprintf("第%d行 %s=%s", i+1, records[i].Name, records[i].Count))
		}
		msgs = append(msgs, fmt.Sprintf("%d 行数字未读到，已按降序邻居唯一确定：%s",
			len(check.Inferred), strings.Join(parts, "、")))
	}
	for _, i := range check.Unresolved {
		b := check.Bounds[i]
		switch {
		case b.HasLow && b.HasHigh:
			msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 数字未读到且无法唯一确定（取值 %d~%d），已留空待人工填写",
				i+1, records[i].Name, b.Low, b.High))
		case b.HasHigh:
			msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 数字未读到（不大于 %d），已留空待人工填写",
				i+1, records[i].Name, b.High))
		case b.HasLow:
			msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 数字未读到（不小于 %d），已留空待人工填写",
				i+1, records[i].Name, b.Low))
		default:
			msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 数字未读到，已留空待人工填写", i+1, records[i].Name))
		}
	}
	for _, i := range check.Violations {
		msgs = append(msgs, fmt.Sprintf("警告：第%d行 %s 的数字 %s 大于上一行，破坏花名册降序，疑似误读",
			i+1, records[i].Name, records[i].Count))
	}
	for _, g := range gaps {
		msgs = append(msgs, fmt.Sprintf("警告：第%d行与第%d行之间按行距应还有 %d 行，整行未识别（名字和数字都没读到）",
			g.After+1, g.After+2, g.Rows))
	}
	return msgs
}

// nextKnown walks from i in the given direction and returns the first count
// that was actually read.
func nextKnown(numeric []int, i, step int) (int, bool) {
	for j := i + step; j >= 0 && j < len(numeric); j += step {
		if numeric[j] >= 0 {
			return numeric[j], true
		}
	}
	return 0, false
}
