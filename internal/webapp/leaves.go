package webapp

import (
	"errors"
	"sort"
	"strings"
	"time"

	"qqsg-jt-check/internal/model"
)

// LeaveView is one active-leave row for the UI: window plus remaining days.
type LeaveView struct {
	Name      string `json:"name"`
	Start     string `json:"start"`
	End       string `json:"end"`
	Remaining int    `json:"remaining"`
}

// HasPerson reports whether name matches a known canonical name in the roster.
func (s *Store) HasPerson(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.nameCounter[strings.TrimSpace(name)]
	return ok
}

// AddLeave grants name a leave of days calendar days starting on now's Beijing
// day. Any window currently covering now is truncated to today first, so a
// person has at most one active window (new grant replaces the old).
func (s *Store) AddLeave(name string, days int, now time.Time) (Leave, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Leave{}, errors.New("角色名不能为空")
	}
	if days <= 0 {
		return Leave{}, errors.New("请假天数必须为正整数")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	today := model.LeaveDate(now)
	for i := range s.leaves {
		if s.leaves[i].Name == name && s.leaves[i].Covers(now) {
			s.leaves[i].End = today
		}
	}
	lv := model.NewLeave(name, days, now)
	s.leaves = append(s.leaves, lv)
	if err := s.saveLocked(); err != nil {
		return Leave{}, err
	}
	return lv, nil
}

// ListActiveLeaves returns windows covering now, with remaining days, sorted by
// remaining desc then name asc.
func (s *Store) ListActiveLeaves(now time.Time) []LeaveView {
	s.mu.RLock()
	defer s.mu.RUnlock()
	views := make([]LeaveView, 0)
	for i := range s.leaves {
		lv := s.leaves[i]
		if !lv.Covers(now) {
			continue
		}
		views = append(views, LeaveView{
			Name:      lv.Name,
			Start:     lv.Start,
			End:       lv.End,
			Remaining: lv.RemainingDays(now),
		})
	}
	sort.SliceStable(views, func(i, j int) bool {
		if views[i].Remaining != views[j].Remaining {
			return views[i].Remaining > views[j].Remaining
		}
		return views[i].Name < views[j].Name
	})
	return views
}

// CancelLeave truncates name's active window(s) to end today (today onward is
// no longer leave; earlier leave days stay). Returns whether anything changed.
func (s *Store) CancelLeave(name string, now time.Time) bool {
	name = strings.TrimSpace(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	today := model.LeaveDate(now)
	changed := false
	for i := range s.leaves {
		if s.leaves[i].Name == name && s.leaves[i].Covers(now) {
			s.leaves[i].End = today
			changed = true
		}
	}
	if changed {
		_ = s.saveLocked()
	}
	return changed
}
