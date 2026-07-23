package model

import "time"

// Beijing is the timezone used for all leave-window date math. FixedZone avoids
// a dependency on the host's tzdata.
var Beijing = time.FixedZone("CST", 8*3600)

const leaveDateLayout = "2006-01-02"

// Leave marks a person as on approved leave over the half-open Beijing date
// window [Start, End): Start inclusive, End exclusive. Dates are "2006-01-02".
type Leave struct {
	Name      string    `json:"name"`
	Start     string    `json:"start"`
	End       string    `json:"end"`
	CreatedAt time.Time `json:"created_at"`
}

// LeaveDate formats t's Beijing calendar day as "2006-01-02".
func LeaveDate(t time.Time) string {
	return t.In(Beijing).Format(leaveDateLayout)
}

func parseLeaveDate(s string) (time.Time, bool) {
	t, err := time.ParseInLocation(leaveDateLayout, s, Beijing)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// NewLeave builds a leave starting on now's Beijing calendar day, spanning days
// calendar days (End exclusive).
func NewLeave(name string, days int, now time.Time) Leave {
	b := now.In(Beijing)
	start := time.Date(b.Year(), b.Month(), b.Day(), 0, 0, 0, 0, Beijing)
	return Leave{
		Name:      name,
		Start:     start.Format(leaveDateLayout),
		End:       start.AddDate(0, 0, days).Format(leaveDateLayout),
		CreatedAt: now,
	}
}

// Covers reports whether t's Beijing calendar day falls in [Start, End).
// Zero-padded YYYY-MM-DD strings compare chronologically.
func (l Leave) Covers(t time.Time) bool {
	day := LeaveDate(t)
	return l.Start <= day && day < l.End
}

// RemainingDays returns End - t's day in whole days (inclusive of t's day) when
// the window covers t, else 0.
func (l Leave) RemainingDays(t time.Time) int {
	if !l.Covers(t) {
		return 0
	}
	end, ok1 := parseLeaveDate(l.End)
	day, ok2 := parseLeaveDate(LeaveDate(t))
	if !ok1 || !ok2 {
		return 0
	}
	return int(end.Sub(day).Hours()) / 24
}

// LeaveFor returns the leave window for name that covers t, if any.
func LeaveFor(leaves []Leave, name string, t time.Time) (Leave, bool) {
	for _, l := range leaves {
		if l.Name == name && l.Covers(t) {
			return l, true
		}
	}
	return Leave{}, false
}
