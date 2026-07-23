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

// UnchangedPeople returns the latest batch ID (the batch of the most recently
// created record) and the people whose latest record is in that batch with a
// count equal to their previous record's, sorted by streak desc then name asc.
// now is the report time (Beijing); the "请假剩余" number is counted from it.
func (s *Store) UnchangedPeople(now time.Time) (string, []unchangedPerson) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.records) == 0 {
		return "", nil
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

	var people []unchangedPerson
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
		if previous == "" || current != previous {
			continue
		}
		onLeaveFn := func(r model.Record) bool {
			_, on := model.LeaveFor(s.leaves, name, r.CreatedAt)
			return on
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
		people = append(people, unchangedPerson{
			Name:           name,
			Count:          current,
			Streak:         unchangedStreakExcludingLeave(records, onLeaveFn),
			MonthCount:     monthUnchangedExcludingLeave(records, onLeaveFn),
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
	return latestBatch, people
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

// maxNotifyRunes caps the message body; QQ rejects overly long messages.
const maxNotifyRunes = 4000

// buildNotifyMessage renders the group message for the given time, latest
// batch and unchanged people (already sorted). Truncates past maxNotifyRunes,
// appending the total count.
func buildNotifyMessage(now time.Time, batchID string, people []unchangedPerson) string {
	var b strings.Builder
	fmt.Fprintf(&b, "【浪漫团福利检查】%s\n", now.Format("2006-01-02 15:04"))
	if batchID != "" {
		fmt.Fprintf(&b, "最新批次：%s\n", batchID)
	}
	if len(people) == 0 {
		b.WriteString("本批次无未变化人员")
		return b.String()
	}
	fmt.Fprintf(&b, "未变化（%d 人）：", len(people))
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
	b.WriteString("\n\n【军团频道通知】")
	for _, seg := range buildChannelNotice(people) {
		b.WriteString("\n" + seg)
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
	cur := "/C20公布一下今天没做福利的名单，"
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
