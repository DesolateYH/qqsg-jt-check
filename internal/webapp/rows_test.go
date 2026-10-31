package webapp

import (
	"strings"
	"testing"
)

func recs(pairs ...string) []ParsedRecord {
	out := make([]ParsedRecord, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, ParsedRecord{Name: "n", Count: p})
	}
	return out
}

func counts(records []ParsedRecord) []string {
	out := make([]string, 0, len(records))
	for _, r := range records {
		out = append(out, r.Count)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// 2026-08-05 的真实情形：第 7 行夹在两个 9 之间、第 14 行夹在两个 8 之间，取值唯一确定。
func TestFillMissingCountsBetweenEqualNeighbours(t *testing.T) {
	records := recs("11", "10", "10", "9", "9", "9", "", "9", "8", "8")
	check := fillMissingCounts(records)
	eq(t, counts(records), []string{"11", "10", "10", "9", "9", "9", "9", "9", "8", "8"})
	if len(check.Inferred) != 1 || check.Inferred[0] != 6 {
		t.Fatalf("Inferred = %v, want [6]", check.Inferred)
	}
	if len(check.Unresolved) != 0 {
		t.Fatalf("Unresolved = %v, want none", check.Unresolved)
	}
	if !records[6].CountInferred {
		t.Fatal("filled record must be flagged as inferred")
	}
}

// 第 16 行夹在 8 和 6 之间，只能缩到 6~8，不能猜。
func TestFillMissingCountsLeavesAmbiguousRowAlone(t *testing.T) {
	records := recs("8", "", "6")
	check := fillMissingCounts(records)
	eq(t, counts(records), []string{"8", "", "6"})
	if len(check.Unresolved) != 1 || check.Unresolved[0] != 1 {
		t.Fatalf("Unresolved = %v, want [1]", check.Unresolved)
	}
	if check.Unresolved[0] != 1 || check.Bounds[1].Low != 6 || check.Bounds[1].High != 8 {
		t.Fatalf("bounds for row 1 = %+v, want 6..8", check.Bounds[1])
	}
}

// 连续两行都缺，两侧相等时同样唯一确定。
func TestFillMissingCountsAdjacentGaps(t *testing.T) {
	records := recs("6", "", "", "6")
	fillMissingCounts(records)
	eq(t, counts(records), []string{"6", "6", "6", "6"})
}

// 首行/末行缺失时一侧没有邻居，无法确定。
func TestFillMissingCountsAtEdgesStaysUnresolved(t *testing.T) {
	records := recs("", "9", "9", "")
	check := fillMissingCounts(records)
	eq(t, counts(records), []string{"", "9", "9", ""})
	if len(check.Unresolved) != 2 {
		t.Fatalf("Unresolved = %v, want both edges", check.Unresolved)
	}
}

// 补齐的前提是这一列真的是降序的。不降序说明这不是花名册面板（或读数已经乱了），
// 这时候一个都不能猜。
func TestFillMissingCountsRefusesWhenColumnNotDescending(t *testing.T) {
	records := recs("3", "9", "", "9")
	check := fillMissingCounts(records)
	eq(t, counts(records), []string{"3", "9", "", "9"})
	if len(check.Inferred) != 0 {
		t.Fatalf("Inferred = %v, want none on a non-descending column", check.Inferred)
	}
	if len(check.Violations) == 0 {
		t.Fatal("a non-descending column must be reported as a violation")
	}
}

// 端到端复现 2026-08-05：第 7/14/16 行只有名字没有数字（真实坐标，行距 27.5px）。
// 三行都必须保住，7 和 14 能由降序唯一确定，16 夹在 8 和 6 之间只能留空并报警。
func TestRowCheckMessagesOnTheAugust5Regression(t *testing.T) {
	type row struct {
		name  string
		count string
	}
	rows := []row{
		{"杨子", "9"}, {"馍蘺", "9"}, {"嫣然", "9"}, {"坠洛王者", ""}, {"J绝世YY", "9"},
		{"李宗林", "9"}, {"抖音小王总", "9"}, {"不误卿卿", "9"}, {"念旧小", "9"},
		{"追不到的风", "8"}, {"青涩大男孩", ""}, {"北海怪兽", "8"}, {"蓝染想右介", ""},
		{"意知卿卿", "6"}, {"AlWAyS小艾", "6"},
	}
	var items []OCRItem
	for i, r := range rows {
		y := 138.0 + 27.5*float64(i)
		items = append(items, OCRItem{Text: r.name, Confidence: 1, Box: mkRect(20, y-7, 76, y+7)})
		if r.count != "" {
			items = append(items, OCRItem{Text: r.count, Confidence: 0.97, Box: mkRect(128, y-6, 137, y+6)})
		}
	}

	records := ParseOCRRecordsWithBoxes(items)
	if len(records) != len(rows) {
		t.Fatalf("parsed %d records, want all %d rows", len(records), len(rows))
	}
	msgs := rowCheckMessages(records)

	if records[3].Count != "9" || !records[3].CountInferred {
		t.Errorf("坠洛王者 count = %q (inferred=%v), want 9 by descending order", records[3].Count, records[3].CountInferred)
	}
	if records[10].Count != "8" || !records[10].CountInferred {
		t.Errorf("青涩大男孩 count = %q (inferred=%v), want 8", records[10].Count, records[10].CountInferred)
	}
	if records[12].Count != "" {
		t.Errorf("蓝染想右介 count = %q, want left empty (only bounded to 6~8)", records[12].Count)
	}
	joined := strings.Join(msgs, "\n")
	for _, want := range []string{"本次解析 15 行", "坠洛王者=9", "青涩大男孩=8", "蓝染想右介 数字未读到且无法唯一确定（取值 6~8）"} {
		if !strings.Contains(joined, want) {
			t.Errorf("messages missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "整行未识别") {
		t.Errorf("no row is wholly missing here, should not warn about gaps:\n%s", joined)
	}
}

func rowsAt(ys ...float64) []ParsedRecord {
	out := make([]ParsedRecord, 0, len(ys))
	for _, y := range ys {
		out = append(out, ParsedRecord{Name: "n", Count: "6", CountBox: mkRect(128, y-6, 137, y+6)})
	}
	return out
}

// 行距 27.5px 的花名册，中间空掉一整行（名字和数字都没读到）时间距变成两倍。
func TestFindRowGapsSpotsAWhollyUnreadRow(t *testing.T) {
	pitch, gaps := findRowGaps(rowsAt(56, 84, 111, 139, 194, 221, 249))
	if pitch < 26 || pitch > 29 {
		t.Fatalf("pitch = %v, want ~27.5", pitch)
	}
	if len(gaps) != 1 || gaps[0].After != 3 || gaps[0].Rows != 1 {
		t.Fatalf("gaps = %+v, want one 1-row hole after index 3", gaps)
	}
}

func TestFindRowGapsQuietOnEvenlySpacedRows(t *testing.T) {
	_, gaps := findRowGaps(rowsAt(56, 84, 111, 139, 166, 194, 221))
	if len(gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", gaps)
	}
}

func TestFindRowGapsNeedsEnoughRowsToEstimatePitch(t *testing.T) {
	if pitch, gaps := findRowGaps(rowsAt(56, 84, 300)); pitch != 0 || gaps != nil {
		t.Fatalf("pitch/gaps = %v/%+v, want no estimate from 3 rows", pitch, gaps)
	}
}

// 单调性反过来还能当校验：夹在两个 6 之间的 1 只能是误读。要报的是那个 1（第 2 行），
// 不是它后面那个把顺序"升回去"的 6。
func TestFillMissingCountsReportsMisreadThatBreaksOrder(t *testing.T) {
	records := recs("6", "6", "1", "6", "6")
	check := fillMissingCounts(records)
	if len(check.Rejected) != 1 || check.Rejected[0] != 2 {
		t.Fatalf("Rejected = %v, want [2] (the misread itself, not the row after it)", check.Rejected)
	}
	if check.Discarded[2] != "1" {
		t.Fatalf("Discarded[2] = %q, want %q", check.Discarded[2], "1")
	}
	// 扔掉之后两侧都是 6，这一行反而能被唯一确定。
	eq(t, counts(records), []string{"6", "6", "6", "6", "6"})
}

// 2026-09-07 的头号问题：页面底部三个 "8" 被读成 "0"，仅仅因为存在一处顺序冲突，
// 整页 17 个本来两侧相等、能唯一确定的空格全部没被补上。冲突必须只影响它自己那一段。
func TestFillMissingCountsFillsTopWhenBottomHasAMisread(t *testing.T) {
	// 前段：8 中间空一行，两侧都是 8，唯一确定。后段：一个不可能的 0。
	records := recs("9", "8", "", "8", "8", "8", "8", "0", "8", "7")
	check := fillMissingCounts(records)
	if records[2].Count != "8" || !records[2].CountInferred {
		t.Fatalf("第 3 行 count = %q (inferred=%v)，页面别处的误读不该影响它",
			records[2].Count, records[2].CountInferred)
	}
	if len(check.Rejected) != 1 || check.Rejected[0] != 7 {
		t.Fatalf("Rejected = %v, want [7] (那个 0)", check.Rejected)
	}
}

// 一连串误读也要认得出来：8 与 8 之间不可能有 0，哪怕连着好几个、中间还夹着空行。
// 这是 2026-09-07 第 58~73 行的真实形状（第 59~65 行真值全是 8）——留住那三个 0
// 就得把它们下面十三行全判成误读，长度上完全说不通。
func TestFillMissingCountsRejectsARunOfImpossibleZeros(t *testing.T) {
	records := recs("8", "8", "8", "", "0", "", "0", "", "", "0", "8", "7", "7", "7", "6", "6", "5", "5")
	check := fillMissingCounts(records)
	eq(t, counts(records), []string{
		"8", "8", "8", "8", "8", "8", "8", "8", "8", "8", "8", "7", "7", "7", "6", "6", "5", "5"})
	if len(check.Rejected) != 3 {
		t.Fatalf("Rejected = %v, want the three 0s at 4/6/9", check.Rejected)
	}
	for _, i := range check.Rejected {
		if check.Discarded[i] != "0" {
			t.Fatalf("Discarded[%d] = %q, want %q", i, check.Discarded[i], "0")
		}
	}
}

// 长度打平时才轮到置信度说话：短短一段里 8 和 0 各留三个都说得通，
// 这时按引擎自己的把握度选（真实取值：8 读到 1.00/0.72/0.62，0 只有 0.66/0.53/0.61）。
func TestFillMissingCountsBreaksLengthTiesByConfidence(t *testing.T) {
	records := []ParsedRecord{
		{Name: "n", Count: "8", CountConfidence: 1.00},
		{Name: "n", Count: "8", CountConfidence: 0.72},
		{Name: "n", Count: "8", CountConfidence: 0.62},
		{Name: "n", Count: "0", CountConfidence: 0.66},
		{Name: "n", Count: "0", CountConfidence: 0.53},
		{Name: "n", Count: "0", CountConfidence: 0.61},
		{Name: "n", Count: "8", CountConfidence: 0.68},
		{Name: "n", Count: "7", CountConfidence: 0.91},
		{Name: "n", Count: "7", CountConfidence: 0.83},
	}
	check := fillMissingCounts(records)
	if len(check.Rejected) != 3 {
		t.Fatalf("Rejected = %v, want the three 0s at 3/4/5", check.Rejected)
	}
	eq(t, counts(records), []string{"8", "8", "8", "8", "8", "8", "8", "7", "7"})
}

// 长页面也不能乱救：一列本来就没有降序的数字（别的面板、随手传的图），
// 得扔掉一大半才能凑出降序来，这时候一个都不许动，照旧报"破坏降序"。
func TestFillMissingCountsRefusesToRepairAScrambledColumn(t *testing.T) {
	records := recs("3", "9", "1", "7", "2", "8", "", "4", "9", "2", "6", "1")
	check := fillMissingCounts(records)
	if len(check.Rejected) != 0 {
		t.Fatalf("Rejected = %v，这一列根本不是降序，不该去修它", check.Rejected)
	}
	if len(check.Inferred) != 0 {
		t.Fatalf("Inferred = %v, want none", check.Inferred)
	}
	if len(check.Violations) == 0 {
		t.Fatal("乱序的一列必须报出来")
	}
	eq(t, counts(records), []string{"3", "9", "1", "7", "2", "8", "", "4", "9", "2", "6", "1"})
}

// 真的降下去就不能当误读扔掉：连续下降的一段本身就是合法的降序。
func TestFillMissingCountsKeepsAGenuineDropToZero(t *testing.T) {
	records := recs("8", "8", "5", "3", "0", "0", "0")
	check := fillMissingCounts(records)
	if len(check.Rejected) != 0 {
		t.Fatalf("Rejected = %v, want none — 这一列本来就是降序", check.Rejected)
	}
	eq(t, counts(records), []string{"8", "8", "5", "3", "0", "0", "0"})
}
