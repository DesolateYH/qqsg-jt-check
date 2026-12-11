package remote

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"qqsg-jt-check/internal/model"
)

func rec(name, ocrText, batchID string, createdAt time.Time) model.Record {
	return model.Record{
		ID:        name + "-" + batchID,
		Name:      name,
		OCRText:   ocrText,
		BatchID:   batchID,
		CreatedAt: createdAt,
		UpdatedAt: createdAt,
	}
}

func newTestStore(t *testing.T, records []model.Record) *Store {
	t.Helper()
	s := NewStore(filepath.Join(t.TempDir(), "remote.json"))
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := s.ReplaceAll(model.PersistedData{Records: records}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	return s
}

func TestUnchangedPeople(t *testing.T) {
	t1 := time.Date(2026, 7, 17, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	s := newTestStore(t, []model.Record{
		// 张三：3 批全相同，最新批在 B3 → 未变化，streak 3
		rec("张三", "3", "202607171", t1),
		rec("张三", "3", "202607172", t2),
		rec("张三", "3", "202607181", t3),
		// 李四：最新批 5，上一批 4 → 有变化，不计入
		rec("李四", "4", "202607172", t2),
		rec("李四", "5", "202607181", t3),
		// 王五：两条相同但都在旧批次，不在最新批 → 不计入
		rec("王五", "2", "202607171", t1),
		rec("王五", "2", "202607172", t2),
		// 赵六：只有最新批一条记录（首次出现）→ 不计入
		rec("赵六", "7", "202607181", t3),
		// 钱七：最新批与上一批相同 → 未变化，streak 2
		rec("钱七", "9 ", "202607172", t2),
		rec("钱七", " 9", "202607181", t3),
		// 孙八：6 月有一次未变（不计入本月），7 月一次 → MonthCount 1，streak 2
		rec("孙八", "5", "202606291", time.Date(2026, 6, 29, 10, 0, 0, 0, time.UTC)),
		rec("孙八", "5", "202606301", time.Date(2026, 6, 30, 10, 0, 0, 0, time.UTC)),
		rec("孙八", "5", "202607181", t3),
	})

	batchID, people := s.UnchangedPeople(time.Date(2026, 7, 18, 12, 0, 0, 0, beijing))
	if batchID != "202607181" {
		t.Fatalf("batchID = %q, want 202607181", batchID)
	}
	if len(people) != 3 {
		t.Fatalf("people = %+v, want 3 entries", people)
	}
	// streak 降序，同 streak 按名字升序：孙八/张三 均为 2（孙 < 张），钱七 1 最后
	if people[0].Name != "孙八" || people[0].Count != "5" || people[0].Streak != 2 || people[0].MonthCount != 1 {
		t.Fatalf("people[0] = %+v", people[0])
	}
	if people[1].Name != "张三" || people[1].Count != "3" || people[1].Streak != 2 || people[1].MonthCount != 2 {
		t.Fatalf("people[1] = %+v", people[1])
	}
	if people[2].Name != "钱七" || people[2].Count != "9" || people[2].Streak != 1 || people[2].MonthCount != 1 {
		t.Fatalf("people[2] = %+v", people[2])
	}
}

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

	_, people := s.UnchangedPeople(time.Date(2026, 7, 24, 12, 0, 0, 0, beijing))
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

// 昨天的记录 + 回溯到昨天的请假：推送当天(now)在窗口内，
// 显示请假、剩余按“今天”算（而非记录日期），且昨天的漏做被豁免。
func TestUnchangedPeopleBackdatedLeaveRemainingFromToday(t *testing.T) {
	t22 := time.Date(2026, 7, 22, 10, 0, 0, 0, time.UTC)
	t23 := time.Date(2026, 7, 23, 10, 0, 0, 0, time.UTC) // 最新批次=昨天
	records := []model.Record{
		rec("张三", "3", "202607221", t22),
		rec("张三", "3", "202607231", t23),
	}
	s := newTestStore(t, records)
	// 请假回溯到 07-23 起 3 天 → [07-23, 07-26)，覆盖昨天的记录
	leaveStart := time.Date(2026, 7, 23, 0, 0, 0, 0, model.Beijing)
	if err := s.ReplaceAll(model.PersistedData{
		Records: records,
		Leaves:  []model.Leave{model.NewLeave("张三", 3, leaveStart)},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	now := time.Date(2026, 7, 24, 12, 0, 0, 0, model.Beijing) // 推送当天
	_, people := s.UnchangedPeople(now)
	if len(people) != 1 {
		t.Fatalf("people = %+v, want 1", people)
	}
	p := people[0]
	if !p.OnLeave {
		t.Fatalf("张三 should be OnLeave (record 07-23 falls in [07-23,07-26))")
	}
	if p.LeaveRemaining != 2 {
		t.Fatalf("LeaveRemaining = %d, want 2 (counted from today 07-24)", p.LeaveRemaining)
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

func TestUnchangedPeopleEmptyStore(t *testing.T) {
	s := newTestStore(t, nil)
	batchID, people := s.UnchangedPeople(time.Date(2026, 7, 18, 12, 0, 0, 0, beijing))
	if batchID != "" || len(people) != 0 {
		t.Fatalf("got (%q, %+v), want empty", batchID, people)
	}
}

func TestNotifyReportLowCount(t *testing.T) {
	prev := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		// 张三：次数没变 → 归入未变化，不算次数不足
		rec("张三", "10", "202608261", prev),
		rec("张三", "10", "202608271", last),
		// 李四今日 1 次、王五今日 2 次 → 低于基准 3，上榜
		rec("李四", "10", "202608261", prev),
		rec("李四", "11", "202608271", last),
		rec("王五", "10", "202608261", prev),
		rec("王五", "12", "202608271", last),
		// 赵六超出基准 → 不上榜
		rec("赵六", "10", "202608261", prev),
		rec("赵六", "16", "202608271", last),
		// OCR 解析不出整数 → 直接跳过，不参与投票也不上榜
		rec("孙八", "10", "202608261", prev),
		rec("孙八", "无", "202608271", last),
		// 次数倒退（OCR 噪声）→ 跳过
		rec("周九", "10", "202608261", prev),
		rec("周九", "4", "202608271", last),
		// 首次出现，没有上一批可比 → 跳过
		rec("吴十", "1", "202608271", last),
	}
	// 甲乙丙丁戊：今日 3 次，构成基准
	for _, name := range []string{"甲", "乙", "丙", "丁", "戊"} {
		records = append(records,
			rec(name, "10", "202608261", prev),
			rec(name, "13", "202608271", last),
		)
	}
	s := newTestStore(t, records)

	report := s.NotifyReport(time.Date(2026, 8, 27, 21, 30, 0, 0, beijing))
	if report.BatchID != "202608271" {
		t.Fatalf("BatchID = %q, want 202608271", report.BatchID)
	}
	if report.Expected != 3 {
		t.Fatalf("Expected = %d, want 3", report.Expected)
	}
	if len(report.LowCount) != 2 {
		t.Fatalf("LowCount = %+v, want 2 entries (李四, 王五)", report.LowCount)
	}
	// 做得最少的排最前
	if report.LowCount[0].Name != "李四" || report.LowCount[0].Today != 1 {
		t.Fatalf("LowCount[0] = %+v, want 李四 today 1", report.LowCount[0])
	}
	if report.LowCount[1].Name != "王五" || report.LowCount[1].Today != 2 {
		t.Fatalf("LowCount[1] = %+v, want 王五 today 2", report.LowCount[1])
	}
	// 未变化名单不受影响
	if len(report.Unchanged) != 1 || report.Unchanged[0].Name != "张三" {
		t.Fatalf("Unchanged = %+v, want only 张三", report.Unchanged)
	}
}

// 批次跨天（漏推一天）时，次数是两天累积出来的，基准会虚高并冤枉正常人
// —— 整段不输出。未变化名单不受影响。
func TestNotifyReportSkipsCrossDayGap(t *testing.T) {
	prev := time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC) // 缺 08-26
	last := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		rec("李四", "10", "202608251", prev),
		rec("李四", "11", "202608271", last), // 1 次，若按跨天基准会上榜
		rec("张三", "10", "202608251", prev),
		rec("张三", "10", "202608271", last), // 未变化
	}
	for _, name := range []string{"甲", "乙", "丙"} {
		records = append(records,
			rec(name, "10", "202608251", prev),
			rec(name, "13", "202608271", last),
		)
	}
	s := newTestStore(t, records)

	report := s.NotifyReport(time.Date(2026, 8, 27, 21, 30, 0, 0, beijing))
	if report.Expected != 0 {
		t.Fatalf("Expected = %d, want 0 (batch spans 2 days)", report.Expected)
	}
	if len(report.LowCount) != 0 {
		t.Fatalf("LowCount = %+v, want empty for a cross-day batch", report.LowCount)
	}
	if len(report.Unchanged) != 1 || report.Unchanged[0].Name != "张三" {
		t.Fatalf("Unchanged = %+v, want 张三 (unaffected by the gap rule)", report.Unchanged)
	}
}

// 同一天的第二个批次：次数只是当天进度，不能据此判定谁没做满。
func TestNotifyReportSkipsSameDayBatch(t *testing.T) {
	morning := time.Date(2026, 8, 27, 1, 0, 0, 0, time.UTC)
	evening := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		rec("李四", "10", "202608271", morning),
		rec("李四", "11", "202608272", evening),
	}
	for _, name := range []string{"甲", "乙", "丙"} {
		records = append(records,
			rec(name, "10", "202608271", morning),
			rec(name, "13", "202608272", evening),
		)
	}
	s := newTestStore(t, records)

	report := s.NotifyReport(time.Date(2026, 8, 27, 21, 30, 0, 0, beijing))
	if report.Expected != 0 || len(report.LowCount) != 0 {
		t.Fatalf("got Expected=%d LowCount=%+v, want both empty for a same-day batch", report.Expected, report.LowCount)
	}
}

// 花名册会静默丢行：某人上一条记录比别人旧时，只跳过这个人，不影响其他人的基准。
func TestNotifyReportSkipsPersonWithStalePrevious(t *testing.T) {
	old := time.Date(2026, 8, 20, 10, 0, 0, 0, time.UTC)
	prev := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		// 李四 08-21..08-26 被丢行，上一条是 08-20 → 单独跳过
		rec("李四", "10", "202608201", old),
		rec("李四", "11", "202608271", last),
		// 王五今日 1 次，正常上榜
		rec("王五", "10", "202608261", prev),
		rec("王五", "11", "202608271", last),
	}
	for _, name := range []string{"甲", "乙", "丙"} {
		records = append(records,
			rec(name, "10", "202608261", prev),
			rec(name, "13", "202608271", last),
		)
	}
	s := newTestStore(t, records)

	report := s.NotifyReport(time.Date(2026, 8, 27, 21, 30, 0, 0, beijing))
	if report.Expected != 3 {
		t.Fatalf("Expected = %d, want 3 (李四 skipped, 甲乙丙 still set the baseline)", report.Expected)
	}
	if len(report.LowCount) != 1 || report.LowCount[0].Name != "王五" {
		t.Fatalf("LowCount = %+v, want only 王五", report.LowCount)
	}
}

func TestNotifyReportNoBaselineWhenModeNotMajority(t *testing.T) {
	prev := time.Date(2026, 8, 22, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 8, 23, 10, 0, 0, 0, time.UTC)
	// 今日次数 1/2/2/3/3 各不相同，众数(2 或 3)只占 2/5 → 不出次数不足名单
	deltas := map[string]int{"甲": 1, "乙": 2, "丙": 2, "丁": 3, "戊": 3}
	var records []model.Record
	for name, d := range deltas {
		records = append(records,
			rec(name, "10", "202608221", prev),
			rec(name, strconv.Itoa(10+d), "202608231", last),
		)
	}
	s := newTestStore(t, records)

	report := s.NotifyReport(time.Date(2026, 8, 23, 21, 30, 0, 0, beijing))
	if report.Expected != 0 {
		t.Fatalf("Expected = %d, want 0 (no reliable baseline)", report.Expected)
	}
	if len(report.LowCount) != 0 {
		t.Fatalf("LowCount = %+v, want empty when no baseline", report.LowCount)
	}
}

func TestNotifyReportLowCountOnLeave(t *testing.T) {
	prev := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		rec("李四", "10", "202608261", prev),
		rec("李四", "11", "202608271", last), // 今日 1 次，请假中
	}
	for _, name := range []string{"甲", "乙", "丙"} {
		records = append(records,
			rec(name, "10", "202608261", prev),
			rec(name, "13", "202608271", last),
		)
	}
	s := newTestStore(t, records)
	if err := s.ReplaceAll(model.PersistedData{
		Records: records,
		Leaves:  []model.Leave{model.NewLeave("李四", 3, time.Date(2026, 8, 27, 0, 0, 0, 0, model.Beijing))},
	}); err != nil {
		t.Fatalf("replace: %v", err)
	}

	report := s.NotifyReport(time.Date(2026, 8, 27, 21, 30, 0, 0, beijing))
	if len(report.LowCount) != 1 {
		t.Fatalf("LowCount = %+v, want 1 entry", report.LowCount)
	}
	p := report.LowCount[0]
	if p.Name != "李四" || !p.OnLeave || p.LeaveRemaining != 3 {
		t.Fatalf("LowCount[0] = %+v, want 李四 on leave with 3 days left", p)
	}
}

func TestDailyBaseline(t *testing.T) {
	cases := []struct {
		name   string
		deltas []int
		want   int
	}{
		{"大部分人 3 次", []int{3, 3, 3, 1, 2}, 3},
		{"跨天批次大部分人 4 次", []int{4, 4, 4, 4, 3, 3, 1}, 4},
		{"大部分人 1 次", []int{1, 1, 1, 3}, 1},
		{"众数不过半则无基准", []int{1, 2, 2, 3, 3}, 0},
		{"完全分散则无基准", []int{1, 2, 3, 4, 5, 6}, 0},
		{"打平取较小，避免误报", []int{3, 3, 4, 4}, 3},
		{"只有一个人", []int{3}, 3},
		{"没人做", nil, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dailyBaseline(tc.deltas); got != tc.want {
				t.Fatalf("dailyBaseline(%v) = %d, want %d", tc.deltas, got, tc.want)
			}
		})
	}
}

func TestBuildNotifyMessage(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{BatchID: "202607181", Unchanged: []unchangedPerson{
		{Name: "张三", Count: "3", Streak: 4, MonthCount: 6},
		{Name: "李四", Count: "5", Streak: 2, MonthCount: 3},
	}})
	want := "【浪漫团福利检查】2026-07-18 21:30\n" +
		"最新批次：202607181\n" +
		"未变化（2 人）：\n" +
		"张三（当前次数 3，连续 4 天未做福利，本月第 6 次）\n" +
		"李四（当前次数 5，连续 2 天未做福利，本月第 3 次）\n" +
		"\n【军团频道通知】\n" +
		"/C20公布一下目前没做福利的名单，有问题的及时联系我：张三，李四。"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

func TestBuildNotifyMessageEmpty(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{BatchID: "202607181"})
	want := "【浪漫团福利检查】2026-07-18 21:30\n" +
		"最新批次：202607181\n" +
		"本批次无未变化人员"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

func TestBuildNotifyMessageLeaveSuffix(t *testing.T) {
	now := time.Date(2026, 7, 24, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{BatchID: "202607241", Unchanged: []unchangedPerson{
		{Name: "张三", Count: "3", Streak: 2, MonthCount: 2, OnLeave: true, LeaveRemaining: 3},
		{Name: "李四", Count: "5", Streak: 0, MonthCount: 0, OnLeave: true, LeaveRemaining: 1},
		{Name: "王五", Count: "7", Streak: 4, MonthCount: 6},
	}})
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
	if !strings.Contains(msg, "/C20公布一下目前没做福利的名单，有问题的及时联系我：王五。") {
		t.Fatalf("channel notice should name only 王五, got:\n%s", msg)
	}
	if strings.Contains(msg, "联系我：张三") || strings.Contains(msg, "，张三，") || strings.Contains(msg, "，李四。") {
		t.Fatalf("channel notice must exclude on-leave people, got:\n%s", msg)
	}
}

func TestBuildNotifyMessageLowCountSection(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{
		BatchID:   "202608271",
		Unchanged: []unchangedPerson{{Name: "张三", Count: "12", Streak: 3, MonthCount: 5}},
		Expected:  4,
		LowCount: []lowCountPerson{
			{Name: "李四", Today: 1},
			{Name: "王五", Today: 2},
		},
	})
	want := "【浪漫团福利检查】2026-08-27 21:30\n" +
		"最新批次：202608271\n" +
		"未变化（1 人）：\n" +
		"张三（当前次数 12，连续 3 天未做福利，本月第 5 次）\n" +
		"\n次数不足（2 人，今日应 4 次）：\n" +
		"李四（今日 1 次）\n" +
		"王五（今日 2 次）\n" +
		"\n【军团频道通知】\n" +
		"/C20公布一下目前没做福利的名单，有问题的及时联系我：张三。"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

func TestBuildNotifyMessageWithoutChannelNotice(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessageWithoutChannelNotice(now, notifyReport{
		BatchID:   "202608271",
		Unchanged: []unchangedPerson{{Name: "张三", Count: "12", Streak: 3, MonthCount: 5}},
		Expected:  4,
		LowCount: []lowCountPerson{
			{Name: "李四", Today: 1},
			{Name: "王五", Today: 2},
		},
	})
	want := "【浪漫团福利检查】2026-08-27 21:30\n" +
		"最新批次：202608271\n" +
		"未变化（1 人）：\n" +
		"张三（当前次数 12，连续 3 天未做福利，本月第 5 次）\n" +
		"\n次数不足（2 人，今日应 4 次）：\n" +
		"李四（今日 1 次）\n" +
		"王五（今日 2 次）"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
	if strings.Contains(msg, "【军团频道通知】") || strings.Contains(msg, "/C20") {
		t.Fatalf("brief message should not contain channel notice, got:\n%s", msg)
	}
}

func TestBuildNotifyMessageLowCountLeaveSuffix(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{
		BatchID:  "202608271",
		Expected: 3,
		LowCount: []lowCountPerson{{Name: "李四", Today: 1, OnLeave: true, LeaveRemaining: 2}},
	})
	if !strings.Contains(msg, "李四（今日 1 次，请假剩余 2 天）") {
		t.Fatalf("missing 李四 leave suffix, got:\n%s", msg)
	}
}

// 没人未变化但有人次数不足：仍要出次数不足名单，且没有可点名的人时不带军团频道段
func TestBuildNotifyMessageLowCountWithoutUnchanged(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{
		BatchID:  "202608271",
		Expected: 3,
		LowCount: []lowCountPerson{{Name: "李四", Today: 1}},
	})
	want := "【浪漫团福利检查】2026-08-27 21:30\n" +
		"最新批次：202608271\n" +
		"本批次无未变化人员\n" +
		"\n次数不足（1 人，今日应 3 次）：\n" +
		"李四（今日 1 次）"
	if msg != want {
		t.Fatalf("msg =\n%s\nwant\n%s", msg, want)
	}
}

// 没有基准（Expected 0）时整段不出现
func TestBuildNotifyMessageNoLowCountSectionWithoutBaseline(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	msg := buildNotifyMessage(now, notifyReport{
		BatchID:   "202608271",
		Unchanged: []unchangedPerson{{Name: "张三", Count: "12", Streak: 1, MonthCount: 1}},
	})
	if strings.Contains(msg, "次数不足") {
		t.Fatalf("message should not mention 次数不足 without a baseline, got:\n%s", msg)
	}
}

// 字数上限跨两段生效：未变化名单已经吃满 4000 时，次数不足段也要被截断
func TestBuildNotifyMessageTruncatesAcrossSections(t *testing.T) {
	now := time.Date(2026, 8, 27, 21, 30, 0, 0, time.UTC)
	unchanged := make([]unchangedPerson, 300)
	for i := range unchanged {
		unchanged[i] = unchangedPerson{Name: "很长很长的游戏角色名字", Count: "12", Streak: 3}
	}
	low := make([]lowCountPerson, 50)
	for i := range low {
		low[i] = lowCountPerson{Name: "另一个很长的游戏角色名字", Today: 1}
	}
	msg := buildNotifyMessage(now, notifyReport{
		BatchID:   "202608271",
		Unchanged: unchanged,
		Expected:  3,
		LowCount:  low,
	})
	roster, _, _ := strings.Cut(msg, "\n\n【军团频道通知】")
	if got := len([]rune(roster)); got > 4000+80 {
		t.Fatalf("roster rune length = %d, want <= ~4000", got)
	}
	if !strings.Contains(roster, "次数不足（50 人，今日应 3 次）") {
		t.Fatalf("low-count header should survive truncation, got:\n%s", roster)
	}
	if !strings.Contains(roster, "……等共 50 人") {
		t.Fatalf("truncated low-count roster should mention its total, got:\n%s", roster)
	}
}

func TestBuildChannelNoticeExcludesLeave(t *testing.T) {
	segs := buildChannelNotice([]unchangedPerson{
		{Name: "张三", OnLeave: true},
		{Name: "李四"},
	})
	want := []string{"/C20公布一下目前没做福利的名单，有问题的及时联系我：李四。"}
	if len(segs) != 1 || segs[0] != want[0] {
		t.Fatalf("segs = %q, want %q", segs, want)
	}
}

func TestBuildChannelNoticeAllOnLeave(t *testing.T) {
	if segs := buildChannelNotice([]unchangedPerson{{Name: "张三", OnLeave: true}}); segs != nil {
		t.Fatalf("segs = %q, want nil when everyone is on leave", segs)
	}
}

func TestBuildNotifyMessageTruncates(t *testing.T) {
	now := time.Date(2026, 7, 18, 21, 30, 0, 0, time.UTC)
	people := make([]unchangedPerson, 300)
	for i := range people {
		people[i] = unchangedPerson{Name: "很长很长的游戏角色名字", Count: "12", Streak: 3}
	}
	msg := buildNotifyMessage(now, notifyReport{BatchID: "202607181", Unchanged: people})
	roster, _, found := strings.Cut(msg, "\n\n【军团频道通知】")
	if !found {
		t.Fatalf("message should contain channel notice section")
	}
	if got := len([]rune(roster)); got > 4000+30 {
		t.Fatalf("roster rune length = %d, want <= ~4000", got)
	}
	if !strings.Contains(roster, "……等共 300 人") {
		t.Fatalf("truncated roster should mention total, got tail: %s", roster[len(roster)-90:])
	}
}

func TestBuildChannelNoticeSingleSegment(t *testing.T) {
	segs := buildChannelNotice([]unchangedPerson{
		{Name: "张三"}, {Name: "李四"},
	})
	want := []string{"/C20公布一下目前没做福利的名单，有问题的及时联系我：张三，李四。"}
	if len(segs) != 1 || segs[0] != want[0] {
		t.Fatalf("segs = %q, want %q", segs, want)
	}
}

func TestBuildChannelNoticeSplits(t *testing.T) {
	people := make([]unchangedPerson, 40)
	for i := range people {
		people[i] = unchangedPerson{Name: "游戏角色名字"}
	}
	segs := buildChannelNotice(people)
	if len(segs) < 2 {
		t.Fatalf("expected multiple segments, got %d: %q", len(segs), segs)
	}
	totalNames := 0
	for i, seg := range segs {
		if !strings.HasPrefix(seg, "/C20") {
			t.Fatalf("segment %d should start with /C20: %q", i, seg)
		}
		if !strings.HasSuffix(seg, "。") {
			t.Fatalf("segment %d should end with 。: %q", i, seg)
		}
		if got := len([]rune(seg)); got > 100 {
			t.Fatalf("segment %d rune length = %d, want <= 100: %q", i, got, seg)
		}
		totalNames += strings.Count(seg, "游戏角色名字")
	}
	if totalNames != 40 {
		t.Fatalf("names across segments = %d, want 40", totalNames)
	}
	if !strings.HasPrefix(segs[0], "/C20公布一下目前没做福利的名单，有问题的及时联系我：") {
		t.Fatalf("first segment should carry announcement prefix: %q", segs[0])
	}
	if strings.Contains(segs[1], "公布一下") {
		t.Fatalf("continuation segment should not repeat announcement: %q", segs[1])
	}
}

func TestBuildChannelNoticeEmpty(t *testing.T) {
	if segs := buildChannelNotice(nil); segs != nil {
		t.Fatalf("segs = %q, want nil", segs)
	}
}

func newNotifyEngine(t *testing.T, napcatURL string, records []model.Record) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	s := NewServer(filepath.Join(t.TempDir(), "remote.json"), "0", "", napcatURL, "")
	if err := s.store.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := s.store.ReplaceAll(model.PersistedData{Records: records}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	r := gin.New()
	r.POST("/api/notify", s.handleNotify)
	return r
}

func TestHandleNotifySendsToNapcat(t *testing.T) {
	var gotBody []byte
	napcatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer napcatSrv.Close()

	t2 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	r := newNotifyEngine(t, napcatSrv.URL, []model.Record{
		rec("张三", "3", "202607172", t2),
		rec("张三", "3", "202607181", t3),
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123456}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var sent struct {
		GroupID int64 `json:"group_id"`
		Message []struct {
			Type string            `json:"type"`
			Data map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal napcat body: %v", err)
	}
	if sent.GroupID != 123456 {
		t.Fatalf("napcat group_id = %d, want 123456", sent.GroupID)
	}
	text := sent.Message[0].Data["text"]
	for _, want := range []string{"【浪漫团福利检查】", "最新批次：202607181", "未变化（1 人）", "张三（当前次数 3，连续 1 天未做福利，本月第 1 次）", "【军团频道通知】", "/C20"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message %q should contain %q", text, want)
		}
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Unchanged int `json:"unchanged"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if resp.Code != 0 || resp.Data.Unchanged != 1 {
		t.Fatalf("resp = %s", w.Body.String())
	}
}

// skip_channel_notice=true 时，群消息保留名单和次数不足段，但不发 /C20 频道点名。
func TestHandleNotifySkipsChannelNotice(t *testing.T) {
	var gotBody []byte
	napcatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer napcatSrv.Close()

	t2 := time.Date(2026, 7, 17, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 18, 10, 0, 0, 0, time.UTC)
	r := newNotifyEngine(t, napcatSrv.URL, []model.Record{
		rec("张三", "3", "202607172", t2),
		rec("张三", "3", "202607181", t3),
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123456,"skip_channel_notice":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var sent struct {
		Message []struct {
			Data map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal napcat body: %v", err)
	}
	text := sent.Message[0].Data["text"]
	for _, want := range []string{"【浪漫团福利检查】", "最新批次：202607181", "未变化（1 人）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message %q should contain %q", text, want)
		}
	}
	if strings.Contains(text, "【军团频道通知】") || strings.Contains(text, "/C20") {
		t.Fatalf("message should skip channel notice, got:\n%s", text)
	}
}

// 次数不足名单要真的随群消息发出去，而不是只在 NotifyReport 里算出来。
func TestHandleNotifyIncludesLowCount(t *testing.T) {
	var gotBody []byte
	napcatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"status":"ok","retcode":0}`))
	}))
	defer napcatSrv.Close()

	prev := time.Date(2026, 8, 26, 10, 0, 0, 0, time.UTC)
	last := time.Date(2026, 8, 27, 10, 0, 0, 0, time.UTC)
	records := []model.Record{
		rec("李四", "10", "202608261", prev),
		rec("李四", "11", "202608271", last), // 今日 1 次
	}
	for _, name := range []string{"甲", "乙", "丙"} {
		records = append(records,
			rec(name, "10", "202608261", prev),
			rec(name, "13", "202608271", last), // 今日 3 次 → 基准
		)
	}
	r := newNotifyEngine(t, napcatSrv.URL, records)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123456}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}

	var sent struct {
		Message []struct {
			Data map[string]string `json:"data"`
		} `json:"message"`
	}
	if err := json.Unmarshal(gotBody, &sent); err != nil {
		t.Fatalf("unmarshal napcat body: %v", err)
	}
	text := sent.Message[0].Data["text"]
	for _, want := range []string{"次数不足（1 人，今日应 3 次）", "李四（今日 1 次）"} {
		if !strings.Contains(text, want) {
			t.Fatalf("group message should contain %q, got:\n%s", want, text)
		}
	}
}

func TestHandleNotifyRejectsBadGroupID(t *testing.T) {
	r := newNotifyEngine(t, "http://127.0.0.1:1", nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":0}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleNotifyWithoutNapcatConfig(t *testing.T) {
	r := newNotifyEngine(t, "", nil)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify", strings.NewReader(`{"group_id":123}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if !strings.Contains(w.Body.String(), "未配置 napcat") {
		t.Fatalf("body = %s", w.Body.String())
	}
}
