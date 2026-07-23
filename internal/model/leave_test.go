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
