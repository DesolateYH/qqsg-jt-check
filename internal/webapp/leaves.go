package webapp

import (
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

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

// AddLeave grants name a leave of days calendar days over [start, start+days)
// (start truncated to its Beijing day; start may be backdated). Any window
// still active as of now is truncated to today first, so a person has at most
// one active window (new grant replaces the old).
func (s *Store) AddLeave(name string, start time.Time, days int, now time.Time) (Leave, error) {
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
	lv := model.NewLeave(name, days, start)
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

func (a *App) handleAddLeave(c *gin.Context) {
	var req struct {
		Name  string `json:"name"`
		Days  int    `json:"days"`
		Start string `json:"start"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "角色名不能为空")
		return
	}
	if req.Days <= 0 {
		fail(c, http.StatusBadRequest, 4001, "请假天数必须为正整数")
		return
	}
	now := time.Now()
	start := now
	if raw := strings.TrimSpace(req.Start); raw != "" {
		t, err := time.ParseInLocation("2006-01-02", raw, model.Beijing)
		if err != nil {
			fail(c, http.StatusBadRequest, 4001, "起始日期格式错误，应为 YYYY-MM-DD")
			return
		}
		start = t
	}
	lv, err := a.store.AddLeave(name, start, req.Days, now)
	if err != nil {
		fail(c, http.StatusInternalServerError, 5001, "保存失败: "+err.Error())
		return
	}
	warning := ""
	if !a.store.HasPerson(name) {
		warning = "该角色名不在现有记录中，请确认名字是否正确"
	}
	AddUILog("已为 %s 登记请假 %d 天（%s ~ %s）", name, req.Days, lv.Start, lv.End)
	ok(c, gin.H{
		"name":      lv.Name,
		"start":     lv.Start,
		"end":       lv.End,
		"remaining": lv.RemainingDays(now),
		"warning":   warning,
	})
}

func (a *App) handleListLeaves(c *gin.Context) {
	ok(c, gin.H{"items": a.store.ListActiveLeaves(time.Now())})
}

func (a *App) handleCancelLeave(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "参数格式错误")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		fail(c, http.StatusBadRequest, 4001, "角色名不能为空")
		return
	}
	if !a.store.CancelLeave(name, time.Now()) {
		ok(c, gin.H{"cancelled": false, "message": "未找到进行中的请假"})
		return
	}
	AddUILog("已取消 %s 的请假", name)
	ok(c, gin.H{"cancelled": true})
}
