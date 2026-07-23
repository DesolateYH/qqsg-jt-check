# 请假系统 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 给某个角色录入"请假 x 天"，请假期间群通报里该人行尾带"请假剩余 y 天"、两个累计计数（连续 N 天未做 / 本月第 M 次）冻结、`/C20` 公开点名名单排除该人，但仍会出现在未变化名单里。

**Architecture:** 请假数据以本地 webapp 为单一事实源，作为 `model.Leave` 存入 `PersistedData.Leaves`，随现有"推送"链路同步到远程；远程 `UnchangedPeople` / `buildNotifyMessage` / `buildChannelNotice` 消费请假窗口。请假窗口用半开区间 `[Start, End)` 的北京日期表示，"提前取消"= 把 `End` 截到今天。

**Tech Stack:** Go 1.x、gin、标准库 `time`（北京时区 `FixedZone("CST", 8*3600)`），前端单文件 `internal/webapp/static/index.html`（原生 JS）。

---

## File Structure

- `internal/model/leave.go` **(新建)** — `Leave` 类型、北京时区 `Beijing`、日期窗口纯函数（`NewLeave`/`Covers`/`RemainingDays`/`LeaveFor`/`LeaveDate`）。
- `internal/model/leave_test.go` **(新建)** — 窗口数学单测。
- `internal/model/model.go` **(改)** — `PersistedData` 增加 `Leaves []Leave`。
- `internal/remote/store.go` **(改)** — `Store` 增加 `leaves` 字段；`Load`/`ReplaceAll`/`saveLocked` 纳入 leaves。
- `internal/remote/notify.go` **(改)** — `unchangedPerson` 增加 `OnLeave`/`LeaveRemaining`；`UnchangedPeople` 用请假窗口冻结计数并标记；新增冻结版 streak/month 纯函数；`buildNotifyMessage` 渲染请假后缀；`buildChannelNotice` 排除请假的人。
- `internal/remote/notify_test.go` **(改)** — 新增请假相关用例。
- `internal/remote/store_test.go` **(改/新建用例)** — leaves 落库往返。
- `internal/webapp/model.go` **(改)** — `type Leave = model.Leave` 别名。
- `internal/webapp/store.go` **(改)** — `Store` 增加 `leaves` 字段；`Load`/`saveLocked`/`ExportPersistedData` 纳入 leaves；新增 `HasPerson`。
- `internal/webapp/leaves.go` **(新建)** — `LeaveView`、`AddLeave`/`ListActiveLeaves`/`CancelLeave` store 方法 + 三个 gin handler。
- `internal/webapp/leaves_test.go` **(新建)** — store 方法 + handler 测试。
- `internal/webapp/server.go` **(改)** — `mountAPI` 注册三个 `/api/leaves` 路由。
- `internal/webapp/static/index.html` **(改)** — "请假管理"面板 + JS。

---

## Task 1: model.Leave 类型与日期窗口纯函数

**Files:**
- Create: `internal/model/leave.go`
- Create: `internal/model/leave_test.go`
- Modify: `internal/model/model.go` (PersistedData)

- [ ] **Step 1: 写失败测试**

Create `internal/model/leave_test.go`:

```go
package model

import (
	"testing"
	"time"
)

// day 返回北京时区当天 10:00 的时间点，模拟一条记录的 CreatedAt。
func day(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 10, 0, 0, 0, Beijing)
}

func TestNewLeaveWindow(t *testing.T) {
	lv := NewLeave("张三", 3, day(2026, 7, 24))
	if lv.Start != "2026-07-24" || lv.End != "2026-07-27" {
		t.Fatalf("window = [%s,%s), want [2026-07-24,2026-07-27)", lv.Start, lv.End)
	}
}

func TestLeaveCoversBoundaries(t *testing.T) {
	lv := NewLeave("张三", 3, day(2026, 7, 24)) // 覆盖 24/25/26，27 失效
	cases := []struct {
		d    time.Time
		want bool
	}{
		{day(2026, 7, 23), false}, // 起始前一天
		{day(2026, 7, 24), true},  // 起始当天（含）
		{day(2026, 7, 26), true},  // 末日（含）
		{day(2026, 7, 27), false}, // End 当天（排他）失效
	}
	for _, c := range cases {
		if got := lv.Covers(c.d); got != c.want {
			t.Fatalf("Covers(%s) = %v, want %v", LeaveDate(c.d), got, c.want)
		}
	}
}

func TestLeaveRemainingDays(t *testing.T) {
	lv := NewLeave("张三", 3, day(2026, 7, 24))
	if got := lv.RemainingDays(day(2026, 7, 24)); got != 3 {
		t.Fatalf("remaining on start = %d, want 3", got)
	}
	if got := lv.RemainingDays(day(2026, 7, 26)); got != 1 {
		t.Fatalf("remaining on last day = %d, want 1", got)
	}
	if got := lv.RemainingDays(day(2026, 7, 27)); got != 0 {
		t.Fatalf("remaining after end = %d, want 0", got)
	}
}

func TestLeaveCrossMonth(t *testing.T) {
	lv := NewLeave("张三", 3, day(2026, 6, 30)) // 6/30,7/1,7/2
	if !lv.Covers(day(2026, 7, 2)) {
		t.Fatalf("should cover 2026-07-02 across month boundary")
	}
	if lv.End != "2026-07-03" {
		t.Fatalf("end = %s, want 2026-07-03", lv.End)
	}
}

func TestLeaveForMatchesNameAndWindow(t *testing.T) {
	leaves := []Leave{
		NewLeave("张三", 3, day(2026, 7, 24)),
		NewLeave("李四", 2, day(2026, 7, 20)), // 已过期（覆盖 20/21）
	}
	if _, ok := LeaveFor(leaves, "张三", day(2026, 7, 25)); !ok {
		t.Fatalf("张三 should be on leave on 2026-07-25")
	}
	if _, ok := LeaveFor(leaves, "李四", day(2026, 7, 25)); ok {
		t.Fatalf("李四 leave expired, should not match on 2026-07-25")
	}
	if _, ok := LeaveFor(leaves, "王五", day(2026, 7, 25)); ok {
		t.Fatalf("unknown name should not match")
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/model/ -run TestLeave -v`
Expected: 编译失败（`Beijing`、`NewLeave`、`Leave`、`LeaveFor`、`LeaveDate` 未定义）。

- [ ] **Step 3: 实现 leave.go**

Create `internal/model/leave.go`:

```go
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
```

- [ ] **Step 4: 给 PersistedData 增加 Leaves 字段**

Modify `internal/model/model.go`, 把 `PersistedData` 改为：

```go
type PersistedData struct {
	Records     []Record     `json:"records"`
	Aliases     []NameAlias  `json:"aliases,omitempty"`
	MergeAudits []MergeAudit `json:"merge_audits,omitempty"`
	Leaves      []Leave      `json:"leaves,omitempty"`
}
```

- [ ] **Step 5: 运行确认通过**

Run: `go test ./internal/model/ -run TestLeave -v`
Expected: PASS（5 个用例全绿）。

- [ ] **Step 6: 提交**

```bash
git add internal/model/leave.go internal/model/leave_test.go internal/model/model.go
git commit -m "feat(model): 新增 Leave 类型与北京时区日期窗口纯函数"
```

---

## Task 2: 远程 Store 落库/同步纳入 leaves

**Files:**
- Modify: `internal/remote/store.go` (Store 字段、Load、ReplaceAll、saveLocked)
- Modify: `internal/remote/store_test.go` (或新建用例文件)

- [ ] **Step 1: 写失败测试**

在 `internal/remote/store_test.go` 末尾追加（若无该文件则新建，`package remote` + 需要的 import `path/filepath`/`testing`/`time`/`qqsg-jt-check/internal/model`）：

```go
func TestStoreLeavesRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remote.json")
	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	lv := model.NewLeave("张三", 3, time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing))
	if err := s.ReplaceAll(model.PersistedData{Leaves: []model.Leave{lv}}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	// 重新从磁盘加载，验证 leaves 已持久化
	s2 := NewStore(path)
	if err := s2.Load(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if len(s2.leaves) != 1 || s2.leaves[0].Name != "张三" || s2.leaves[0].End != "2026-07-27" {
		t.Fatalf("leaves after reload = %+v", s2.leaves)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run TestStoreLeavesRoundTrip -v`
Expected: 编译失败（`s2.leaves` 字段不存在）。

- [ ] **Step 3: 给 Store 增加 leaves 字段并接线**

Modify `internal/remote/store.go`:

在 `Store` struct 增加字段（放在 `mergeAudits` 后）：

```go
	mergeAudits []model.MergeAudit
	leaves      []model.Leave
```

在 `NewStore` 的返回值里初始化：

```go
		mergeAudits: make([]model.MergeAudit, 0),
		leaves:      make([]model.Leave, 0),
```

在 `Load` 里，`s.mergeAudits = ...` 之后增加：

```go
	s.leaves = data.Leaves
	if s.leaves == nil {
		s.leaves = make([]model.Leave, 0)
	}
```

在 `ReplaceAll` 里，`s.mergeAudits = ...` 之后增加同样三行：

```go
	s.leaves = data.Leaves
	if s.leaves == nil {
		s.leaves = make([]model.Leave, 0)
	}
```

在 `saveLocked` 的 `data := model.PersistedData{...}` 里增加 `Leaves`：

```go
	data := model.PersistedData{
		Records:     s.records,
		Aliases:     s.aliases,
		MergeAudits: s.mergeAudits,
		Leaves:      s.leaves,
	}
```

- [ ] **Step 4: 运行确认通过**

Run: `go test ./internal/remote/ -run TestStoreLeavesRoundTrip -v`
Expected: PASS。

- [ ] **Step 5: 提交**

```bash
git add internal/remote/store.go internal/remote/store_test.go
git commit -m "feat(remote): Store 落库与同步纳入 leaves"
```

---

## Task 3: 远程冻结计数与 UnchangedPeople 请假标记

**Files:**
- Modify: `internal/remote/notify.go` (unchangedPerson、UnchangedPeople、新增冻结纯函数)
- Modify: `internal/remote/notify_test.go` (新增用例)

- [ ] **Step 1: 写失败测试**

在 `internal/remote/notify_test.go` 追加：

```go
func TestUnchangedPeopleFreezesLeave(t *testing.T) {
	// 张三：7/22、7/23、7/24 三批次数都相同（都没做福利）。
	// 请假覆盖 7/24（当天），因此 7/24 那次比较被冻结：
	//   无请假时 streak=2、month=2；冻结 7/24 后 streak=1、month=1，且带请假标记。
	t22 := time.Date(2026, 7, 22, 10, 0, 0, 0, time.UTC)
	t23 := time.Date(2026, 7, 23, 10, 0, 0, 0, time.UTC)
	t24 := time.Date(2026, 7, 24, 10, 0, 0, 0, time.UTC)
	s := newTestStore(t, []model.Record{
		rec("张三", "3", "202607221", t22),
		rec("张三", "3", "202607231", t23),
		rec("张三", "3", "202607241", t24),
	})
	if err := s.ReplaceAll(model.PersistedData{
		Records: []model.Record{
			rec("张三", "3", "202607221", t22),
			rec("张三", "3", "202607231", t23),
			rec("张三", "3", "202607241", t24),
		},
		Leaves: []model.Leave{model.NewLeave("张三", 1, time.Date(2026, 7, 24, 0, 0, 0, 0, model.Beijing))},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	_, people := s.UnchangedPeople()
	if len(people) != 1 {
		t.Fatalf("people = %+v, want 1", people)
	}
	p := people[0]
	if !p.OnLeave {
		t.Fatalf("张三 should be flagged OnLeave")
	}
	if p.Streak != 1 || p.MonthCount != 1 {
		t.Fatalf("frozen counts = (streak %d, month %d), want (1, 1)", p.Streak, p.MonthCount)
	}
	if p.LeaveRemaining != 1 {
		t.Fatalf("LeaveRemaining = %d, want 1", p.LeaveRemaining)
	}
}

func TestUnchangedStreakExcludingLeave(t *testing.T) {
	t22 := time.Date(2026, 7, 22, 10, 0, 0, 0, time.UTC)
	t23 := time.Date(2026, 7, 23, 10, 0, 0, 0, time.UTC)
	t24 := time.Date(2026, 7, 24, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		rec("张三", "3", "202607241", t24),
		rec("张三", "3", "202607231", t23),
		rec("张三", "3", "202607221", t22),
	}
	// 无请假：2 次比较
	none := func(model.Record) bool { return false }
	if got := unchangedStreakExcludingLeave(records, none); got != 2 {
		t.Fatalf("streak without leave = %d, want 2", got)
	}
	// 冻结最新一次比较（7/24 那条较新记录在请假中）：应为 1，且不中断连续
	onLeave := func(r model.Record) bool { return r.BatchID == "202607241" }
	if got := unchangedStreakExcludingLeave(records, onLeave); got != 1 {
		t.Fatalf("streak freezing latest = %d, want 1", got)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run 'TestUnchangedPeopleFreezesLeave|TestUnchangedStreakExcludingLeave' -v`
Expected: 编译失败（`p.OnLeave`、`unchangedStreakExcludingLeave` 未定义）。

- [ ] **Step 3: 扩展 unchangedPerson 并新增冻结纯函数**

Modify `internal/remote/notify.go`。把 `unchangedPerson` 结构体改为：

```go
type unchangedPerson struct {
	Name           string
	Count          string
	Streak         int
	MonthCount     int
	OnLeave        bool
	LeaveRemaining int
}
```

在文件中新增两个纯函数（放在 `calcMonthUnchanged` 附近）：

```go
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

// monthUnchangedExcludingLeave is calcMonthUnchanged but skips any comparison
// whose newer record is on leave.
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
```

- [ ] **Step 4: 在 UnchangedPeople 里用请假窗口冻结与标记**

Modify `internal/remote/notify.go` 的 `UnchangedPeople`，把 `people = append(...)` 那段（当前用 `CalcUnchangedStreak(records)-1` 与 `calcMonthUnchanged`）替换为：

```go
		onLeaveFn := func(r model.Record) bool {
			_, on := model.LeaveFor(s.leaves, name, r.CreatedAt)
			return on
		}
		lv, onLeaveNow := model.LeaveFor(s.leaves, name, latest.CreatedAt)
		remaining := 0
		if onLeaveNow {
			remaining = lv.RemainingDays(latest.CreatedAt)
		}
		people = append(people, unchangedPerson{
			Name:           name,
			Count:          current,
			Streak:         unchangedStreakExcludingLeave(records, onLeaveFn),
			MonthCount:     monthUnchangedExcludingLeave(records, onLeaveFn),
			OnLeave:        onLeaveNow,
			LeaveRemaining: remaining,
		})
```

（`latest` 已是排序后的 `records[0]`；`name` 是 range 的 key，都在作用域内。删掉原来对 `model.CalcUnchangedStreak` 和 `calcMonthUnchanged` 的调用行——保留 `calcMonthUnchanged` 函数本身不删，供 `monthUnchangedExcludingLeave` 复用逻辑参考即可；若变为未使用会编译报错，见下一步处理。）

- [ ] **Step 5: 处理可能出现的未使用函数/import**

`calcMonthUnchanged` 若不再被调用会触发 Go 的"declared and not used"？——不会，Go 只对局部变量和 import 报错，未使用的包级函数允许存在。但为保持整洁，**删除 `calcMonthUnchanged` 函数**（其逻辑已并入 `monthUnchangedExcludingLeave`）。确认 `notify.go` 仍 import 了 `strings`、`sort`、`fmt`、`time` 与 `qqsg-jt-check/internal/model`（`UnchangedPeople` 现在用到 `model.LeaveFor`）。

- [ ] **Step 6: 运行确认通过**

Run: `go test ./internal/remote/ -run 'TestUnchangedPeople|TestUnchangedStreak' -v`
Expected: PASS，且原有 `TestUnchangedPeople`（无请假）仍通过（冻结函数在无请假时与旧逻辑等价）。

- [ ] **Step 7: 提交**

```bash
git add internal/remote/notify.go internal/remote/notify_test.go
git commit -m "feat(remote): 请假期间冻结连续/本月计数并标记 OnLeave"
```

---

## Task 4: 通报文案后缀与 /C20 排除

**Files:**
- Modify: `internal/remote/notify.go` (buildNotifyMessage、buildChannelNotice)
- Modify: `internal/remote/notify_test.go`

- [ ] **Step 1: 写失败测试**

在 `internal/remote/notify_test.go` 追加：

```go
func TestBuildNotifyMessageLeaveSuffix(t *testing.T) {
	now := time.Date(2026, 7, 24, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, "202607241", []unchangedPerson{
		{Name: "张三", Count: "3", Streak: 2, MonthCount: 2, OnLeave: true, LeaveRemaining: 3},
		{Name: "李四", Count: "5", Streak: 0, MonthCount: 0, OnLeave: true, LeaveRemaining: 1},
		{Name: "王五", Count: "7", Streak: 4, MonthCount: 6},
	})
	// 有历史累计的请假：完整行 + 请假剩余
	if !strings.Contains(msg, "张三（当前次数 3，连续 2 天未做福利，本月第 2 次，请假剩余 3 天）") {
		t.Fatalf("missing 张三 leave line, got:\n%s", msg)
	}
	// 首次漏做即在请假（streak 0）：简化文案
	if !strings.Contains(msg, "李四（当前次数 5，请假中，剩余 1 天）") {
		t.Fatalf("missing 李四 simplified line, got:\n%s", msg)
	}
	// 非请假：原样
	if !strings.Contains(msg, "王五（当前次数 7，连续 4 天未做福利，本月第 6 次）") {
		t.Fatalf("missing 王五 normal line, got:\n%s", msg)
	}
	// /C20 点名只含王五，不含请假的张三/李四
	if !strings.Contains(msg, "/C20公布一下今天没做福利的名单，王五。") {
		t.Fatalf("channel notice should name only 王五, got:\n%s", msg)
	}
	if strings.Contains(msg, "名单，张三") || strings.Contains(msg, "，张三，") || strings.Contains(msg, "，李四。") {
		t.Fatalf("channel notice must exclude on-leave people, got:\n%s", msg)
	}
}

func TestBuildChannelNoticeExcludesLeave(t *testing.T) {
	segs := buildChannelNotice([]unchangedPerson{
		{Name: "张三", OnLeave: true},
		{Name: "李四"},
	})
	want := []string{"/C20公布一下今天没做福利的名单，李四。"}
	if len(segs) != 1 || segs[0] != want[0] {
		t.Fatalf("segs = %q, want %q", segs, want)
	}
}

func TestBuildChannelNoticeAllOnLeave(t *testing.T) {
	if segs := buildChannelNotice([]unchangedPerson{{Name: "张三", OnLeave: true}}); segs != nil {
		t.Fatalf("segs = %q, want nil when everyone is on leave", segs)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/remote/ -run 'TestBuildNotifyMessageLeaveSuffix|TestBuildChannelNoticeExcludesLeave|TestBuildChannelNoticeAllOnLeave' -v`
Expected: FAIL（未处理 OnLeave，文案不含请假后缀 / 名单仍含张三）。

- [ ] **Step 3: 在 buildNotifyMessage 里按请假分支渲染行**

Modify `internal/remote/notify.go` 的 `buildNotifyMessage`，把 for 循环里构造 `line` 的那一行替换为：

```go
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
```

- [ ] **Step 4: 在 buildChannelNotice 里排除请假的人**

Modify `internal/remote/notify.go` 的 `buildChannelNotice`，在函数开头（`if len(people) == 0` 之前）先过滤：

```go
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
	// ...（其余逻辑不变，继续用 people）
```

- [ ] **Step 5: 运行确认通过（含全部 remote 测试回归）**

Run: `go test ./internal/remote/ -v`
Expected: 全部 PASS（新用例 + 原有 `TestBuildNotifyMessage`/`TestBuildChannelNotice*` 等）。

- [ ] **Step 6: 提交**

```bash
git add internal/remote/notify.go internal/remote/notify_test.go
git commit -m "feat(remote): 通报行尾附请假剩余，/C20 名单排除请假的人"
```

---

## Task 5: 本地 webapp Store 请假读写

**Files:**
- Modify: `internal/webapp/model.go` (Leave 别名)
- Modify: `internal/webapp/store.go` (leaves 字段、Load、saveLocked、ExportPersistedData)
- Create: `internal/webapp/leaves.go` (LeaveView + store 方法)
- Create: `internal/webapp/leaves_test.go`

- [ ] **Step 1: 写失败测试**

Create `internal/webapp/leaves_test.go`:

```go
package webapp

import (
	"path/filepath"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
)

func newLeaveStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "records.json"))
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	return s
}

func TestAddLeaveAndListActive(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", 3, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Name != "张三" || views[0].Remaining != 3 || views[0].End != "2026-07-27" {
		t.Fatalf("views = %+v", views)
	}
	// 过了窗口后不再是 active
	if got := s.ListActiveLeaves(time.Date(2026, 7, 27, 10, 0, 0, 0, model.Beijing)); len(got) != 0 {
		t.Fatalf("expected no active leave after end, got %+v", got)
	}
}

func TestAddLeaveReplacesActiveWindow(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", 5, now); err != nil {
		t.Fatalf("add1: %v", err)
	}
	// 同一天再次请假 2 天，应替换：仅一个 active 窗口，剩余 2
	if _, err := s.AddLeave("张三", 2, now); err != nil {
		t.Fatalf("add2: %v", err)
	}
	views := s.ListActiveLeaves(now)
	if len(views) != 1 || views[0].Remaining != 2 || views[0].End != "2026-07-26" {
		t.Fatalf("views after replace = %+v", views)
	}
}

func TestCancelLeaveTruncates(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", 5, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	// 第 2 天取消
	cancelDay := time.Date(2026, 7, 25, 10, 0, 0, 0, model.Beijing)
	if !s.CancelLeave("张三", cancelDay) {
		t.Fatalf("cancel should report changed")
	}
	// 取消当天起不再 active
	if got := s.ListActiveLeaves(cancelDay); len(got) != 0 {
		t.Fatalf("expected no active leave on cancel day, got %+v", got)
	}
	// 之前的请假日（7/24）仍被覆盖
	data := s.ExportPersistedData()
	if _, on := model.LeaveFor(data.Leaves, "张三", now); !on {
		t.Fatalf("2026-07-24 should remain covered after truncation")
	}
	// 取消不存在的请假 → false
	if s.CancelLeave("李四", cancelDay) {
		t.Fatalf("cancel of nonexistent leave should be false")
	}
}

func TestExportIncludesLeaves(t *testing.T) {
	s := newLeaveStore(t)
	now := time.Date(2026, 7, 24, 10, 0, 0, 0, model.Beijing)
	if _, err := s.AddLeave("张三", 3, now); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got := s.ExportPersistedData().Leaves; len(got) != 1 || got[0].Name != "张三" {
		t.Fatalf("exported leaves = %+v", got)
	}
}
```

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run 'TestAddLeave|TestCancelLeave|TestExportIncludesLeaves' -v`
Expected: 编译失败（`AddLeave`/`ListActiveLeaves`/`CancelLeave`/`LeaveView` 未定义，`Leaves` 字段未导出）。

- [ ] **Step 3: 加 Leave 别名**

Modify `internal/webapp/model.go`，在末尾增加：

```go
type Leave = model.Leave
```

- [ ] **Step 4: Store 结构体与落库接线**

Modify `internal/webapp/store.go`:

在 `Store` struct 增加字段（`mergeAudits` 后）：

```go
	mergeAudits      []MergeAudit
	leaves           []Leave
```

在 `NewStore` 返回值增加：

```go
		mergeAudits:      make([]MergeAudit, 0, 128),
		leaves:           make([]Leave, 0),
```

在 `Load` 里初始化 storeData 时也给 Leaves 一个空切片，并在赋值 `s.records`/`s.mergeAudits` 附近加载 leaves。具体：把 `storeData := model.PersistedData{...}` 改为包含 `Leaves`：

```go
	storeData := model.PersistedData{
		Records:     make([]Record, 0, 128),
		Aliases:     make([]NameAlias, 0, 128),
		MergeAudits: make([]MergeAudit, 0, 128),
		Leaves:      make([]Leave, 0),
	}
```

并在 `s.mergeAudits = storeData.MergeAudits` 之后增加：

```go
	s.leaves = storeData.Leaves
	if s.leaves == nil {
		s.leaves = make([]Leave, 0)
	}
```

在 `saveLocked` 的 `data := model.PersistedData{...}` 增加 `Leaves: s.leaves,`：

```go
	data := model.PersistedData{
		Records:     s.records,
		Aliases:     aliases,
		MergeAudits: s.mergeAudits,
		Leaves:      s.leaves,
	}
```

在 `ExportPersistedData` 的返回值增加 `Leaves`：

```go
	return model.PersistedData{
		Records:     append([]Record(nil), s.records...),
		Aliases:     aliases,
		MergeAudits: append([]MergeAudit(nil), s.mergeAudits...),
		Leaves:      append([]Leave(nil), s.leaves...),
	}
```

- [ ] **Step 5: 新建 leaves.go（store 方法 + LeaveView + HasPerson）**

Create `internal/webapp/leaves.go`:

```go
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
```

- [ ] **Step 6: 运行确认通过**

Run: `go test ./internal/webapp/ -run 'TestAddLeave|TestCancelLeave|TestExportIncludesLeaves' -v`
Expected: PASS。

- [ ] **Step 7: 提交**

```bash
git add internal/webapp/model.go internal/webapp/store.go internal/webapp/leaves.go internal/webapp/leaves_test.go
git commit -m "feat(webapp): Store 请假读写（增/查/取消）与导出同步"
```

---

## Task 6: webapp 请假 API handler 与路由

**Files:**
- Modify: `internal/webapp/leaves.go` (追加三个 handler)
- Modify: `internal/webapp/server.go` (mountAPI 注册路由)
- Modify: `internal/webapp/leaves_test.go` (handler 测试)

- [ ] **Step 1: 写失败测试**

在 `internal/webapp/leaves_test.go` 追加（新增 import：`encoding/json`、`net/http`、`net/http/httptest`、`strings`）：

```go
func newLeaveApp(t *testing.T) *App {
	t.Helper()
	return &App{store: newLeaveStore(t)}
}

func TestHandleAddLeave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":3}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Name    string `json:"name"`
			End     string `json:"end"`
			Warning string `json:"warning"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Code != 0 || resp.Data.Name != "张三" {
		t.Fatalf("resp = %s", w.Body.String())
	}
	// 名字不在记录中 → 带 warning
	if resp.Data.Warning == "" {
		t.Fatalf("expected warning for unknown name")
	}
}

func TestHandleAddLeaveRejectsBadDays(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	r := gin.New()
	r.POST("/api/leaves", a.handleAddLeave)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/leaves", strings.NewReader(`{"name":"张三","days":0}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleListAndCancelLeave(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newLeaveApp(t)
	if _, err := a.store.AddLeave("张三", 3, time.Now()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	r := gin.New()
	r.GET("/api/leaves", a.handleListLeaves)
	r.DELETE("/api/leaves", a.handleCancelLeave)

	// list
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/leaves", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "张三") {
		t.Fatalf("list body = %s", w.Body.String())
	}
	// cancel
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/leaves", strings.NewReader(`{"name":"张三"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cancelled":true`) {
		t.Fatalf("cancel body = %s", w.Body.String())
	}
}
```

在文件顶部 import 补上 `"github.com/gin-gonic/gin"`。

- [ ] **Step 2: 运行确认失败**

Run: `go test ./internal/webapp/ -run 'TestHandleAddLeave|TestHandleListAndCancelLeave' -v`
Expected: 编译失败（`a.handleAddLeave` 等未定义）。

- [ ] **Step 3: 实现三个 handler**

在 `internal/webapp/leaves.go` 追加（顶部 import 增加 `"net/http"` 和 `"github.com/gin-gonic/gin"`）：

```go
func (a *App) handleAddLeave(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
		Days int    `json:"days"`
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
	lv, err := a.store.AddLeave(name, req.Days, now)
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
```

- [ ] **Step 4: 注册路由**

Modify `internal/webapp/server.go` 的 `mountAPI`，在 `api.POST("/notify", a.handleNotifyQQ)` 之后增加：

```go
			api.POST("/leaves", a.handleAddLeave)
			api.GET("/leaves", a.handleListLeaves)
			api.DELETE("/leaves", a.handleCancelLeave)
```

- [ ] **Step 5: 运行确认通过（含 webapp 全量回归）**

Run: `go test ./internal/webapp/ -v`
Expected: 全部 PASS。

- [ ] **Step 6: 提交**

```bash
git add internal/webapp/leaves.go internal/webapp/leaves_test.go internal/webapp/server.go
git commit -m "feat(webapp): 请假 API（POST/GET/DELETE /api/leaves）"
```

---

## Task 7: 前端"请假管理"面板

**Files:**
- Modify: `internal/webapp/static/index.html`

无自动化测试（纯静态前端）；用 `go build` + 手动验证收尾。

- [ ] **Step 1: 加入"请假管理"面板 HTML**

Modify `internal/webapp/static/index.html`，在 `<!-- Push Panel -->` 的 `</section>`（第 350 行附近，`section-push` 结束）之后、`<!-- Data Table Section -->` 之前，插入：

```html
      <!-- Leave Panel -->
      <section id="section-leave">
        <div class="panel panel--collapsible open">
          <div class="panel-header" onclick="this.parentElement.classList.toggle('open')">
            <h3>请假管理</h3>
            <span class="collapse-icon">&#9660;</span>
          </div>
          <div class="panel-body">
            <div style="display:flex;gap:8px;align-items:end;flex-wrap:wrap;">
              <div class="form-group" style="margin-bottom:0;">
                <label class="form-label">角色名</label>
                <input id="leaveName" class="form-input" style="width:200px;" placeholder="输入角色名" />
              </div>
              <div class="form-group" style="margin-bottom:0;">
                <label class="form-label">请假天数</label>
                <input id="leaveDays" type="number" min="1" step="1" class="form-input" style="width:120px;" placeholder="例如 3" />
              </div>
              <button id="btnAddLeave" class="btn btn-primary">请假</button>
            </div>
            <div class="text-muted mt-sm">请假从今天（北京时间）开始；保存后将在下次“推送到QQ群”后生效。</div>
            <div id="leaveList" class="mt-sm"></div>
            <div id="leaveStatus" class="text-muted mt-sm"></div>
          </div>
        </div>
      </section>
```

- [ ] **Step 2: 加入请假面板 JS**

Modify `internal/webapp/static/index.html`，在 `/* === Push === */` 区块之前（第 1122 行附近，`addModal.addEventListener` 之后）插入：

```javascript
/* === Leave === */
async function loadLeaves() {
  const box = document.getElementById('leaveList');
  try {
    const json = await apiJSON('/api/leaves');
    const items = (json.data && json.data.items) || [];
    if (!items.length) {
      box.innerHTML = '<span class="text-muted">当前无人请假</span>';
      return;
    }
    box.innerHTML = items.map(it =>
      `<div style="display:flex;gap:12px;align-items:center;padding:4px 0;">
         <span style="min-width:160px;">${it.name}</span>
         <span class="text-muted">剩余 ${it.remaining} 天（${it.start} ~ ${it.end}）</span>
         <button class="btn btn-danger" data-leave-cancel="${encodeURIComponent(it.name)}">取消</button>
       </div>`
    ).join('');
    box.querySelectorAll('[data-leave-cancel]').forEach(btn => {
      btn.onclick = () => cancelLeave(decodeURIComponent(btn.getAttribute('data-leave-cancel')));
    });
  } catch (e) {
    box.innerHTML = '<span class="text-muted">加载请假列表失败: ' + e.message + '</span>';
  }
}

async function cancelLeave(name) {
  try {
    const json = await apiJSON('/api/leaves', { method: 'DELETE', body: JSON.stringify({ name }) });
    document.getElementById('leaveStatus').textContent = json.data && json.data.cancelled
      ? `已取消 ${name} 的请假` : (json.data && json.data.message) || '未找到进行中的请假';
  } catch (e) {
    document.getElementById('leaveStatus').textContent = '取消失败: ' + e.message;
  }
  loadLeaves();
}

document.getElementById('btnAddLeave').onclick = async () => {
  const name = document.getElementById('leaveName').value.trim();
  const days = Number(document.getElementById('leaveDays').value.trim());
  const status = document.getElementById('leaveStatus');
  if (!name) { status.textContent = '请输入角色名'; return; }
  if (!Number.isInteger(days) || days <= 0) { status.textContent = '请假天数必须为正整数'; return; }
  try {
    const json = await apiJSON('/api/leaves', { method: 'POST', body: JSON.stringify({ name, days }) });
    if (json.code !== 0) { status.textContent = '登记失败: ' + json.msg; return; }
    const d = json.data || {};
    status.textContent = `已登记 ${d.name} 请假至 ${d.end}（剩余 ${d.remaining} 天）` + (d.warning ? `，注意：${d.warning}` : '');
    document.getElementById('leaveName').value = '';
    document.getElementById('leaveDays').value = '';
  } catch (e) {
    status.textContent = '登记失败: ' + e.message;
  }
  loadLeaves();
};

loadLeaves();
```

（若 `apiJSON` 默认方法不是 GET，请确认 `apiJSON('/api/leaves')` 走 GET；本仓库 `apiJSON` 现有用法中不带 method 即 GET，见 `/api/push` 调用对比。）

- [ ] **Step 3: 编译整个项目确认无破坏**

Run: `go build ./cmd/... ./internal/...`
Expected: 无错误（注意：仓库约定 robotgo 相关不走 `./...`，故显式列出 `cmd` 与 `internal`）。

- [ ] **Step 4: 手动验证（本地起 webapp）**

Run: `go run ./cmd/cli`（或既有的 webapp 启动入口）后在浏览器打开首页：
- "请假管理"面板可见；输入角色名 + 天数点"请假" → 列表出现该人 + 剩余天数；
- 点"取消" → 该人从列表消失；
- 检查 `data/records.json` 出现 `"leaves"` 字段。

Expected: 上述行为符合预期。若 webapp 启动入口与此不同，按仓库现有 README/启动方式运行。

- [ ] **Step 5: 提交**

```bash
git add internal/webapp/static/index.html
git commit -m "feat(webapp): 前端请假管理面板（录入/列表/取消）"
```

---

## Task 8: 端到端回归与文档

**Files:**
- 无新增代码；可选更新 `README.md`

- [ ] **Step 1: 全量测试**

Run: `go test ./cmd/... ./internal/...`
Expected: 全部 PASS。

- [ ] **Step 2: （可选）README 补充请假用法**

若 `README.md` 有"推送到QQ群"章节，补一句请假说明：请假从当天起算 x 天，期间该人通报带"请假剩余 y 天"、不计入连续/本月累计、不进 /C20 点名，需下次推送生效。

- [ ] **Step 3: 提交**

```bash
git add README.md
git commit -m "docs: 补充请假系统使用说明"
```

---

## Self-Review

**Spec coverage:**
- 按自然日、起止日期窗口 → Task 1（`NewLeave`/`Covers`/`RemainingDays`）。
- 只在没做福利时列入 + 行尾请假剩余 → Task 3（进入名单判定不变）+ Task 4（后缀两种文案）。
- 两个计数都冻结 → Task 3（`unchangedStreakExcludingLeave` + `monthUnchangedExcludingLeave`，跳过在窗口内的较新记录）。
- /C20 不点名 → Task 4（`buildChannelNotice` 过滤 OnLeave）。
- 网页 UI 录入/列表/取消 + 随 PersistedData 同步 → Task 5（store + Export）、Task 6（API）、Task 7（前端）；远程接收 → Task 2（`ReplaceAll` 纳入 leaves）。
- 取消=截断 End 到今天，历史保留 → Task 5（`CancelLeave`）+ 用例 `TestCancelLeaveTruncates`。
- 天数≤0 报错、名字不在记录中提示 → Task 6（`handleAddLeave` 校验 + warning）。
- 旧数据无 leaves 字段兼容 → `omitempty` + Load 里 nil→空切片（Task 1/2/5）。

**Placeholder scan:** 无 TBD/TODO；每个代码步骤都给出完整代码与命令。

**Type consistency:**
- `Leave{Name,Start,End,CreatedAt}` 全程一致；webapp 用 `type Leave = model.Leave` 别名。
- `unchangedPerson` 新字段 `OnLeave bool` / `LeaveRemaining int` 在 Task 3 定义，Task 4 使用，命名一致。
- store 方法名 `AddLeave`/`ListActiveLeaves`/`CancelLeave`/`HasPerson`、handler 名 `handleAddLeave`/`handleListLeaves`/`handleCancelLeave` 在定义与路由/测试中一致。
- 纯函数 `unchangedStreakExcludingLeave`/`monthUnchangedExcludingLeave` 定义（Task 3 Step 3）与调用（Task 3 Step 4）签名一致：`(records []model.Record, onLeave func(model.Record) bool) int`。
