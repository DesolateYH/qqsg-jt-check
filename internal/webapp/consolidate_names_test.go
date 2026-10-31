package webapp

import (
	"testing"
	"time"
)

// addAt seeds one record into a named batch, timestamped from the batch ID's own
// date so a batch can never accidentally be seeded out of order.
func addAt(t *testing.T, s *Store, batch, name, count string) {
	t.Helper()
	at, err := time.Parse("20060102", batch[:8])
	if err != nil {
		t.Fatalf("batch id %q: %v", batch, err)
	}
	at = at.Add(23 * time.Hour)
	if _, err := s.AddWithBatch(batch, name, count, "", at); err != nil {
		t.Fatalf("add %q into %s: %v", name, batch, err)
	}
}

func consolidationMap(cs []NameConsolidation) map[string]string {
	out := map[string]string{}
	for _, c := range cs {
		out[c.From] = c.To
	}
	return out
}

// 这是 2026-09-07 那次的实际症状：OCR 把名字尾巴的 ᗒ 有时读成 "e"，于是
// "十梦九你e" 变成一个独立身份，最后一条停在上个周期的 59，之后再也不更新，
// 在人员列表里就成了一行"不可能的 59 次"。ReconcileBatchNames 管不了它——
// 僵尸名是花名册里的条目，从来不会作为新读到的名字进来参与指派。
func TestConsolidateStaleNamesFoldsAVariantThatNeverCooccurs(t *testing.T) {
	s := newTestStore(t)
	addAt(t, s, "202608301", "十梦九你e", "58")
	addAt(t, s, "202608301", "青柠味", "58")
	addAt(t, s, "202608311", "十梦九你e", "59")
	addAt(t, s, "202608311", "青柠味", "59")
	// 之后 OCR 读对了，都归到 "十梦九你"
	addAt(t, s, "202609011", "十梦九你", "3")
	addAt(t, s, "202609011", "青柠味", "3")

	got := s.PlanNameConsolidation()
	if c := consolidationMap(got)["十梦九你e"]; c != "十梦九你" {
		t.Fatalf("十梦九你e -> %q，want 十梦九你（相似度 0.88、共现 0 次）", c)
	}
	// dry run 不许动数据
	for _, r := range s.List(ListQuery{Page: 1, PageSize: 100}).Items {
		if r.Name == "十梦九你" && r.OCRText != "3" {
			t.Fatalf("dry run 改了数据：%+v", r)
		}
	}

	s.ConsolidateStaleNames()
	names := map[string]int{}
	for _, r := range s.List(ListQuery{Page: 1, PageSize: 100}).Items {
		names[r.Name]++
	}
	if names["十梦九你e"] != 0 {
		t.Errorf("十梦九你e 还剩 %d 条，应该全部并走", names["十梦九你e"])
	}
	if names["十梦九你"] != 3 {
		t.Errorf("十梦九你 有 %d 条，want 3", names["十梦九你"])
	}
}

// 反面：0.95 分的 "每月冲一万"/"每月冲两万" 是两个不同的人，天天一起出现。
// 相似度分不开他们（和该并的变体同分），共现次数分得开。
func TestConsolidateStaleNamesKeepsPeopleWhoAppearTogether(t *testing.T) {
	s := newTestStore(t)
	for _, batch := range []string{"202608301", "202608311"} {
		addAt(t, s, batch, "每月冲一万", "9")
		addAt(t, s, batch, "每月冲两万", "9")
		addAt(t, s, batch, "青柠味", "9")
	}
	// 最新一批里 "每月冲两万" 缺席（比如那天他没上线），于是它成了"僵尸名"，
	// 但它跟 "每月冲一万" 共现过，绝不能并。
	addAt(t, s, "202609011", "每月冲一万", "3")
	addAt(t, s, "202609011", "青柠味", "3")

	if c, ok := consolidationMap(s.PlanNameConsolidation())["每月冲两万"]; ok {
		t.Fatalf("每月冲两万 被并到了 %q —— 他们共现过，是两个人", c)
	}
}

// 真的退会的人：跟现有花名册里谁都不像，留着不动。
func TestConsolidateStaleNamesLeavesDepartedMembersAlone(t *testing.T) {
	s := newTestStore(t)
	addAt(t, s, "202608301", "蓝染想右介", "12")
	addAt(t, s, "202608301", "青柠味", "12")
	addAt(t, s, "202608301", "妙手回春大仙术", "12")
	addAt(t, s, "202609011", "青柠味", "3")
	addAt(t, s, "202609011", "妙手回春大仙术", "3")

	if c, ok := consolidationMap(s.PlanNameConsolidation())["蓝染想右介"]; ok {
		t.Fatalf("蓝染想右介 被并到了 %q，它跟谁都不像，应该留着", c)
	}
}

// 合并之后 Count 必须重新按时间顺序编号：它是"这个人的第几条记录"，
// 两串 1..N 拼在一起会变成重复的序号。
func TestConsolidateStaleNamesRenumbersCounts(t *testing.T) {
	s := newTestStore(t)
	addAt(t, s, "202608301", "十梦九你e", "58")
	addAt(t, s, "202608301", "青柠味", "58")
	addAt(t, s, "202608311", "十梦九你e", "59")
	addAt(t, s, "202608311", "青柠味", "59")
	addAt(t, s, "202609011", "十梦九你", "3")
	addAt(t, s, "202609011", "青柠味", "3")

	s.ConsolidateStaleNames()

	var counts []int
	for _, r := range s.List(ListQuery{Page: 1, PageSize: 100, SortBy: "created_at", Order: "asc"}).Items {
		if r.Name == "十梦九你" {
			counts = append(counts, r.Count)
		}
	}
	if len(counts) != 3 {
		t.Fatalf("十梦九你 有 %d 条，want 3", len(counts))
	}
	for i, c := range counts {
		if c != i+1 {
			t.Fatalf("Count 序号 = %v，want [1 2 3]（按时间顺序稠密编号）", counts)
		}
	}
}

// 并完要登记 alias，这样以后再读出 "十梦九你e" 也会直接落到正确的人头上。
func TestConsolidateStaleNamesRegistersAlias(t *testing.T) {
	s := newTestStore(t)
	addAt(t, s, "202608301", "十梦九你e", "58")
	addAt(t, s, "202608301", "青柠味", "58")
	addAt(t, s, "202609011", "十梦九你", "3")
	addAt(t, s, "202609011", "青柠味", "3")

	s.ConsolidateStaleNames()

	if got := s.MatchKnownName("十梦九你e", rosterMatchThreshold); got != "十梦九你" {
		t.Errorf("MatchKnownName(十梦九你e) = %q，want 十梦九你（alias 应已登记）", got)
	}
}
