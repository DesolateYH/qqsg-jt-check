package remote

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"qqsg-jt-check/internal/model"
)

// unchangedPerson is one row of the group-notify message. Streak counts
// batch-to-batch comparisons without change (identical records minus one),
// so two identical batches mean Streak 1. MonthCount counts such unchanged
// comparisons whose newer record falls in the latest record's month, so a
// cross-month comparison is attributed to the newer batch's month.
type unchangedPerson struct {
	Name           string
	Count          string
	Streak         int
	MonthCount     int
	OnLeave        bool
	LeaveRemaining int
}

// lowCountPerson is one row of the "次数不足" section: someone who did do the
// welfare today but fewer times than most people did. Today is the increment
// over their previous record.
type lowCountPerson struct {
	Name           string
	Today          int
	OnLeave        bool
	LeaveRemaining int
}

// notifyReport is everything the group message needs, computed under a single
// read lock so both rosters describe the same batch.
type notifyReport struct {
	BatchID   string
	Unchanged []unchangedPerson
	// Expected is the day's baseline count; 0 when no reliable baseline was
	// found, in which case LowCount is empty. See dailyBaseline.
	Expected int
	LowCount []lowCountPerson
}

// UnchangedPeople returns the latest batch ID (the batch of the most recently
// created record) and the people whose latest record is in that batch with a
// count equal to their previous record's, sorted by streak desc then name asc.
// now is the report time (Beijing); the "请假剩余" number is counted from it.
func (s *Store) UnchangedPeople(now time.Time) (string, []unchangedPerson) {
	report := s.NotifyReport(now)
	return report.BatchID, report.Unchanged
}

// NotifyReport builds both group-message rosters from the latest batch: the
// people whose count did not move at all, and the people who moved by less
// than the day's baseline. now is the report time (Beijing); the "请假剩余"
// number is counted from it.
func (s *Store) NotifyReport(now time.Time) notifyReport {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.records) == 0 {
		return notifyReport{}
	}

	grouped := make(map[string][]model.Record, 256)
	latestBatch := s.records[0].BatchID
	latestAt := s.records[0].CreatedAt
	for i := range s.records {
		r := s.records[i]
		grouped[r.Name] = append(grouped[r.Name], r)
		if r.CreatedAt.After(latestAt) {
			latestAt = r.CreatedAt
			latestBatch = r.BatchID
		}
	}

	var (
		people []unchangedPerson
		// active holds everyone who did something today, with their increment;
		// they vote on the baseline before we know who is short.
		active []lowCountPerson
		deltas []int
	)
	for name, records := range grouped {
		sort.SliceStable(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		latest := records[0]
		if latest.BatchID != latestBatch || len(records) < 2 {
			continue
		}
		current := strings.TrimSpace(latest.OCRText)
		previous := strings.TrimSpace(records[1].OCRText)
		if previous == "" {
			continue
		}
		lv, onLeaveNow := model.LeaveFor(s.leaves, name, latest.CreatedAt)
		remaining := 0
		if onLeaveNow {
			// Count remaining from the report day so it matches intuition; if
			// the report is sent after the window ended (stale in-window data),
			// fall back to the record's day so it never shows 0/negative.
			remaining = lv.RemainingDays(now)
			if remaining <= 0 {
				remaining = lv.RemainingDays(latest.CreatedAt)
			}
		}

		if current == previous {
			onLeaveFn := func(r model.Record) bool {
				_, on := model.LeaveFor(s.leaves, name, r.CreatedAt)
				return on
			}
			people = append(people, unchangedPerson{
				Name:           name,
				Count:          current,
				Streak:         unchangedStreakExcludingLeave(records, onLeaveFn),
				MonthCount:     monthUnchangedExcludingLeave(records, onLeaveFn),
				OnLeave:        onLeaveNow,
				LeaveRemaining: remaining,
			})
			continue
		}

		// Counts moved: derive today's increment. Only a one-day gap tells us
		// what someone did *today* — a skipped day inflates the increment (and
		// with it the baseline), while a second batch on the same day only
		// shows partial progress. Roster rows also get dropped silently, so
		// this is checked per person, not per batch: a stale row skips that
		// person without disturbing everyone else's baseline.
		if beijingDayGap(records[1].CreatedAt, latest.CreatedAt) != 1 {
			continue
		}
		// Unparseable OCR and counts that went backwards are noise we cannot
		// reason about — skip them so they neither vote on the baseline nor
		// get named.
		curr, okCurr := model.TryParseInt(current)
		prev, okPrev := model.TryParseInt(previous)
		if !okCurr || !okPrev || curr <= prev {
			continue
		}
		deltas = append(deltas, curr-prev)
		active = append(active, lowCountPerson{
			Name:           name,
			Today:          curr - prev,
			OnLeave:        onLeaveNow,
			LeaveRemaining: remaining,
		})
	}

	sort.SliceStable(people, func(i, j int) bool {
		if people[i].Streak != people[j].Streak {
			return people[i].Streak > people[j].Streak
		}
		return people[i].Name < people[j].Name
	})

	// expected 0 (no reliable baseline) leaves low empty: Today is always >= 1.
	expected := dailyBaseline(deltas)
	var low []lowCountPerson
	for _, p := range active {
		if p.Today < expected {
			low = append(low, p)
		}
	}
	sort.SliceStable(low, func(i, j int) bool {
		if low[i].Today != low[j].Today {
			return low[i].Today < low[j].Today
		}
		return low[i].Name < low[j].Name
	})

	return notifyReport{BatchID: latestBatch, Unchanged: people, Expected: expected, LowCount: low}
}

// unchangedStreakExcludingLeave counts no-change comparisons from newest,
// skipping any comparison whose newer record is on leave (neither counted nor
// treated as a break), stopping at the first changed comparison. Records must
// be sorted newest-first.
func unchangedStreakExcludingLeave(records []model.Record, onLeave func(model.Record) bool) int {
	streak := 0
	for i := 0; i+1 < len(records); i++ {
		if strings.TrimSpace(records[i].OCRText) != strings.TrimSpace(records[i+1].OCRText) {
			break
		}
		if onLeave(records[i]) {
			continue
		}
		streak++
	}
	return streak
}

// monthUnchangedExcludingLeave counts, over records sorted newest-first, the
// adjacent pairs with identical counts whose newer record falls in the same
// month as the person's latest record, skipping any pair whose newer record is
// on leave.
func monthUnchangedExcludingLeave(records []model.Record, onLeave func(model.Record) bool) int {
	if len(records) < 2 {
		return 0
	}
	latest := records[0].CreatedAt.In(beijing)
	year, month := latest.Year(), latest.Month()
	count := 0
	for i := 0; i+1 < len(records); i++ {
		newer := records[i].CreatedAt.In(beijing)
		if newer.Year() != year || newer.Month() != month {
			break
		}
		if onLeave(records[i]) {
			continue
		}
		if strings.TrimSpace(records[i].OCRText) == strings.TrimSpace(records[i+1].OCRText) {
			count++
		}
	}
	return count
}

// beijingDayGap returns the number of whole Beijing calendar days from `from`
// to `to`. Both are truncated to midnight first, so 08-26 23:00 → 08-27 01:00
// is one day apart, not zero.
func beijingDayGap(from, to time.Time) int {
	f := from.In(beijing)
	t := to.In(beijing)
	fromDay := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, beijing)
	toDay := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, beijing)
	return int(toDay.Sub(fromDay) / (24 * time.Hour))
}

// dailyBaseline returns the day's expected count — the most common value among
// the given per-person daily increments (only people who did something at all
// are passed in). It returns 0 when no value is common enough to call "what
// most people did", i.e. when the mode covers less than half the input; on a
// tie it picks the smaller value so a split day (some 3, some 4) never reports
// the 3s as short.
func dailyBaseline(deltas []int) int {
	if len(deltas) == 0 {
		return 0
	}
	freq := make(map[int]int, len(deltas))
	for _, d := range deltas {
		freq[d]++
	}
	mode, modeCount := 0, 0
	for value, count := range freq {
		if count > modeCount || (count == modeCount && value < mode) {
			mode, modeCount = value, count
		}
	}
	if modeCount*2 < len(deltas) {
		return 0
	}
	return mode
}

// maxNotifyRunes caps the message body; QQ rejects overly long messages.
const maxNotifyRunes = 4000

// buildNotifyMessage renders the full group message, including the /C20
// channel notice.
func buildNotifyMessage(now time.Time, report notifyReport) string {
	return buildNotifyMessageWithOptions(now, report, true)
}

// buildNotifyMessageWithoutChannelNotice renders the same message minus the
// trailing 【军团频道通知】 section.
func buildNotifyMessageWithoutChannelNotice(now time.Time, report notifyReport) string {
	return buildNotifyMessageWithOptions(now, report, false)
}

// buildNotifyMessageWithOptions renders the group message for the given time,
// latest batch and unchanged people (already sorted). Truncates past
// maxNotifyRunes, appending the total count. includeChannelNotice controls
// whether the trailing /C20 channel-notice section is appended.
func buildNotifyMessageWithOptions(now time.Time, report notifyReport, includeChannelNotice bool) string {
	batchID, people := report.BatchID, report.Unchanged
	var b strings.Builder
	fmt.Fprintf(&b, "【浪漫团福利检查】%s\n", now.Format("2006-01-02 15:04"))
	if batchID != "" {
		fmt.Fprintf(&b, "最新批次：%s\n", batchID)
	}
	if len(people) == 0 {
		b.WriteString("本批次无未变化人员")
	} else {
		fmt.Fprintf(&b, "未变化（%d 人）：", len(people))
	}
	// used is the running rune budget and spans both rosters, so a huge
	// unchanged list cannot push the whole message past the limit.
	used := len([]rune(b.String()))
	for _, p := range people {
		var line string
		switch {
		case p.OnLeave && p.Streak >= 1:
			line = fmt.Sprintf("\n%s（当前次数 %s，连续 %d 天未做福利，本月第 %d 次，请假剩余 %d 天）", p.Name, p.Count, p.Streak, p.MonthCount, p.LeaveRemaining)
		case p.OnLeave:
			line = fmt.Sprintf("\n%s（当前次数 %s，请假中，剩余 %d 天）", p.Name, p.Count, p.LeaveRemaining)
		default:
			line = fmt.Sprintf("\n%s（当前次数 %s，连续 %d 天未做福利，本月第 %d 次）", p.Name, p.Count, p.Streak, p.MonthCount)
		}
		n := len([]rune(line))
		if used+n > maxNotifyRunes {
			fmt.Fprintf(&b, "\n……等共 %d 人", len(people))
			break
		}
		b.WriteString(line)
		used += n
	}

	// 次数不足段：做了但比大多数人少的人。Expected is guaranteed > 0 whenever
	// LowCount is non-empty (see NotifyReport).
	if len(report.LowCount) > 0 {
		header := fmt.Sprintf("\n\n次数不足（%d 人，今日应 %d 次）：", len(report.LowCount), report.Expected)
		b.WriteString(header)
		used += len([]rune(header))
		for _, p := range report.LowCount {
			line := fmt.Sprintf("\n%s（今日 %d 次）", p.Name, p.Today)
			if p.OnLeave {
				line = fmt.Sprintf("\n%s（今日 %d 次，请假剩余 %d 天）", p.Name, p.Today, p.LeaveRemaining)
			}
			n := len([]rune(line))
			if used+n > maxNotifyRunes {
				fmt.Fprintf(&b, "\n……等共 %d 人", len(report.LowCount))
				break
			}
			b.WriteString(line)
			used += n
		}
	}

	// The channel notice only ever names unchanged people, so it stays tied to
	// that roster being non-empty.
	if includeChannelNotice && len(people) > 0 {
		b.WriteString("\n\n【军团频道通知】")
		for _, seg := range buildChannelNotice(people) {
			b.WriteString("\n" + seg)
		}
	}
	return b.String()
}

// maxChannelSegmentRunes is the in-game channel message length limit; longer
// rosters are split into multiple paste-ready lines.
const maxChannelSegmentRunes = 100

// buildChannelNotice renders in-game channel paste lines. The first segment
// carries the announcement prefix; every segment starts with /C20, stays
// within maxChannelSegmentRunes runes and ends with "。".
func buildChannelNotice(people []unchangedPerson) []string {
	active := make([]unchangedPerson, 0, len(people))
	for _, p := range people {
		if p.OnLeave {
			continue
		}
		active = append(active, p)
	}
	people = active
	if len(people) == 0 {
		return nil
	}
	var segs []string
	cur := "/C20公布一下目前没做福利的名单，有问题的及时联系我："
	hasName := false
	for _, p := range people {
		sep := ""
		if hasName {
			sep = "，"
		}
		// +1 reserves room for the trailing "。".
		if hasName && len([]rune(cur))+len([]rune(sep+p.Name))+1 > maxChannelSegmentRunes {
			segs = append(segs, cur+"。")
			cur = "/C20"
			sep = ""
		}
		cur += sep + p.Name
		hasName = true
	}
	return append(segs, cur+"。")
}
