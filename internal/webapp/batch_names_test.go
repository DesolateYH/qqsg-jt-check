package webapp

import (
	"testing"
	"time"
)

// seedRoster puts the given names on the roster the way a first capture would.
func seedRoster(t *testing.T, s *Store, names ...string) {
	t.Helper()
	for _, n := range names {
		if _, err := s.AddWithBatch("b0", n, "6", "", time.Now()); err != nil {
			t.Fatalf("seed %q: %v", n, err)
		}
	}
}

func assignmentMap(as []NameAssignment) map[string]string {
	out := map[string]string{}
	for _, a := range as {
		out[a.Raw] = a.Canonical
	}
	return out
}

// 这是整件事的核心：该并的一对（平安顿/平安颂 0.797）和绝不能并的一对
// （每月冲一万/每月冲两万 0.950）分数上分不开，任何阈值都无解。一对一指派能分开，
// 因为同批次里同时出现的两个名字各自精确命中，先被锁定，不参与竞争。
func TestReconcileBatchNamesSeparatesLookalikesThatBothAppear(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "每月冲一万", "每月冲两万", "平安颂", "青柠味")

	got := assignmentMap(s.ReconcileBatchNames([]string{"每月冲一万", "每月冲两万", "平安顿", "青柠味"}))

	if c, ok := got["平安顿"]; !ok || c != "平安颂" {
		t.Errorf("平安顿 -> %q (matched=%v), want 平安颂", c, ok)
	}
	for _, exact := range []string{"每月冲一万", "每月冲两万", "青柠味"} {
		if c, ok := got[exact]; ok {
			t.Errorf("%s 已精确命中，不该被重新指派，却指到了 %q", exact, c)
		}
	}
}

// 只有一个错读版本在场时同样要并上，而且不能抢走另一个人的位置。
func TestReconcileBatchNamesMisreadOfOneLookalike(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "每月冲一万", "每月冲两万")

	// "每月冲一万" 被读成 "每月冲—万"，"每月冲两万" 读对了
	got := assignmentMap(s.ReconcileBatchNames([]string{"每月冲—万", "每月冲两万"}))
	if c := got["每月冲—万"]; c != "每月冲一万" {
		t.Errorf("每月冲—万 -> %q, want 每月冲一万（每月冲两万 已被精确命中占用）", c)
	}
}

// 一对一：两个漂移名字都最像同一个花名册条目时，只能有一个拿到它。
func TestReconcileBatchNamesIsOneToOne(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "平安颂", "壹芹亿个嘤嘤怪")

	as := s.ReconcileBatchNames([]string{"平安顿", "平安额"})
	if len(as) != 1 {
		t.Fatalf("assignments = %+v, want exactly one of the two to claim 平安颂", as)
	}
	if as[0].Canonical != "平安颂" {
		t.Errorf("assignment = %+v, want canonical 平安颂", as[0])
	}
}

// 真正的新人不能被塞进某个离队成员的位置。
func TestReconcileBatchNamesLeavesGenuinelyNewNameAlone(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "平安颂", "壹芹亿个嘤嘤怪")

	as := s.ReconcileBatchNames([]string{"平安颂", "刚入团的新人"})
	if len(as) != 0 {
		t.Errorf("assignments = %+v, want none (新人和花名册里谁都不像)", as)
	}
}

// 指派要落成别名，这样下一批同样的错读直接精确命中，也能在 merge-audits 里查到。
func TestReconcileBatchNamesRegistersAliasSoNextBatchIsExact(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "平安颂", "壹芹亿个嘤嘤怪")
	s.ReconcileBatchNames([]string{"平安顿"})

	rec, err := s.AddWithBatch("b1", "平安顿", "6", "", time.Now())
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if rec.Name != "平安颂" {
		t.Errorf("record name = %q, want 平安颂 via the registered alias", rec.Name)
	}
	audits := s.ListMergeAudits("", "", false, 10)
	last := audits[0]
	if last.CandidateName != "平安顿" || last.MatchedName != "平安颂" || last.Decision != "auto_merge" {
		t.Errorf("audit = %+v, want 平安顿 -> 平安颂 auto_merge", last)
	}
}

// 重度错读（壤壤呦余辖 → 壞壞呦余藉 只有 0.45）低于自动归并线，只报不并——但必须
// 当天就报出来，而不是攒成第 20 个幽灵成员。
func TestReconcileBatchNamesReportsTooWeakPairWithoutMerging(t *testing.T) {
	s := newTestStore(t)
	seedRoster(t, s, "壤壤呦余辖", "青柠味")

	as := s.ReconcileBatchNames([]string{"壞壞呦余藉", "青柠味"})
	if len(as) != 1 {
		t.Fatalf("assignments = %+v, want the weak pair reported", as)
	}
	if as[0].Applied {
		t.Errorf("assignment = %+v, want Applied=false below the merge floor", as[0])
	}
	if as[0].Canonical != "壤壤呦余辖" {
		t.Errorf("assignment = %+v, want 壤壤呦余辖 as the suggestion", as[0])
	}
	// 没有登记别名：下一批还是按新名字入库，等人工确认。
	rec, err := s.AddWithBatch("b1", "壞壞呦余藉", "6", "", time.Now())
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if rec.Name != "壞壞呦余藉" {
		t.Errorf("record name = %q, want the raw name (no alias registered)", rec.Name)
	}
}

// 空批次/空花名册不能 panic。
func TestReconcileBatchNamesEdgeCases(t *testing.T) {
	s := newTestStore(t)
	if as := s.ReconcileBatchNames(nil); len(as) != 0 {
		t.Errorf("nil batch -> %+v", as)
	}
	if as := s.ReconcileBatchNames([]string{"谁都不认识"}); len(as) != 0 {
		t.Errorf("empty roster -> %+v", as)
	}
}
