package webapp

import (
	"reflect"
	"testing"
)

func TestParseOCRRecordsWithBoxes(t *testing.T) {
	// Two rows, each with a name on the left and a count on the right.
	// The items are intentionally supplied out of natural reading order to
	// verify that y-clustering + x-sorting correctly pairs them.
	items := []OCRItem{
		// Row 2 first (higher y), count before name, to stress-test ordering.
		{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
		{Text: "张三", Confidence: 0.95, Box: mkRect(50, 100, 130, 120)},
		// Row 1 (lower y).
		{Text: "李四", Confidence: 0.88, Box: mkRect(50, 40, 130, 60)},
		{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"李四", "40"},
		{"张三", "33"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Errorf("row %d: got (%q,%q), want (%q,%q)", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
	if got[0].CountConfidence != 0.92 || got[1].CountConfidence != 0.97 {
		t.Errorf("count confidences not carried through: %v / %v", got[0].CountConfidence, got[1].CountConfidence)
	}
}

// A non-digit cell sitting in the count column is not a missing count - it is
// either a header row or a misread we must not guess about, so the row is still
// dropped.
func TestParseOCRRecordsWithBoxesSkipsRowsWithoutDigit(t *testing.T) {
	items := []OCRItem{
		{Text: "张三", Confidence: 0.95, Box: mkRect(50, 40, 130, 60)},
		{Text: "管理员", Confidence: 0.90, Box: mkRect(400, 40, 500, 60)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	if len(got) != 0 {
		t.Errorf("expected no records (no digit box in row), got %v", got)
	}
}

// 2026-08-05：腾讯云把第 7/14/16 行的名字读得很准（conf 1.00）却一个数字都没返回，
// 这三行被整行丢掉，73 人只入库 70 条，且没有任何日志。名字读到了就说明这一行是人，
// 数字空着也要留下来。
func TestParseOCRRecordsWithBoxesKeepsRowWhoseCountWentUnread(t *testing.T) {
	items := []OCRItem{
		{Text: "嫣然", Confidence: 1.00, Box: mkRect(20, 186, 76, 200)},
		{Text: "9", Confidence: 0.97, Box: mkRect(128, 187, 137, 199)},
		// 数字列里什么都没读到的一行
		{Text: "坠洛王者", Confidence: 1.00, Box: mkRect(20, 213, 76, 227)},
		{Text: "J绝世YY", Confidence: 1.00, Box: mkRect(20, 241, 76, 255)},
		{Text: "9", Confidence: 0.96, Box: mkRect(128, 242, 137, 254)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"嫣然", "9"},
		{"坠洛王者", ""},
		{"J绝世YY", "9"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records %+v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Errorf("row %d: got (%q,%q), want (%q,%q)", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
}

// 2026-09-07：整页只丢了两行，两行的死因一模一样——名字读得好好的（conf 1.00），
// 数字列里却蹲着一个把数字读糊了的单字（"9"→"己" conf 0.45、"8"→"a" conf 0.46）。
// 那一格既然不是数字，这一行就被整行扔了。读糊的数字不是"这行不是人"的证据。
func TestParseOCRRecordsWithBoxesKeepsRowWhoseCountCameBackAsGarbledGlyph(t *testing.T) {
	items := []OCRItem{
		{Text: "北風", Confidence: 1.00, Box: mkRect(25, 489, 60, 502)},
		{Text: "10", Confidence: 1.00, Box: mkRect(126, 488, 139, 501)},
		// "9" 被读成了 "己"，正好落在数字列里
		{Text: "壹芹亿个嘤嘤怪", Confidence: 1.00, Box: mkRect(0, 516, 85, 530)},
		{Text: "己", Confidence: 0.45, Box: mkRect(129, 517, 136, 529)},
		{Text: "意知卿卿", Confidence: 1.00, Box: mkRect(18, 599, 66, 612)},
		{Text: "8", Confidence: 0.65, Box: mkRect(130, 600, 136, 612)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"北風", "10"},
		{"壹芹亿个嘤嘤怪", ""},
		{"意知卿卿", "8"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records %+v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Errorf("row %d: got (%q,%q), want (%q,%q)", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
}

// 反过来，横跨整行的文字（截图顶上的时间戳、面板表头）压在数字列上时，
// 那不是读糊的数字，这一行照旧不要。
func TestParseOCRRecordsWithBoxesStillDropsWideNonDigitRows(t *testing.T) {
	items := []OCRItem{
		{Text: "2026-09-07 00:00:53", Confidence: 1.00, Box: mkRect(9, 9, 158, 25)},
		{Text: "北風", Confidence: 1.00, Box: mkRect(25, 489, 60, 502)},
		{Text: "10", Confidence: 1.00, Box: mkRect(126, 488, 139, 501)},
		{Text: "意知卿卿", Confidence: 1.00, Box: mkRect(18, 599, 66, 612)},
		{Text: "8", Confidence: 0.65, Box: mkRect(130, 600, 136, 612)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	if len(got) != 2 {
		t.Fatalf("got %d records %+v, want just the two data rows", len(got), got)
	}
}

// Without a single successfully parsed row there is no way to tell where the
// count column is, so nothing is rescued and the flat-text fallback still runs.
func TestParseOCRRecordsWithBoxesNeedsOneGoodRowToRescueOthers(t *testing.T) {
	items := []OCRItem{
		{Text: "坠洛王者", Confidence: 1.00, Box: mkRect(20, 213, 76, 227)},
		{Text: "青涩大男孩", Confidence: 1.00, Box: mkRect(20, 241, 76, 255)},
	}
	if got := ParseOCRRecordsWithBoxes(items); len(got) != 0 {
		t.Errorf("expected no records without a count column to anchor on, got %+v", got)
	}
}

func mkRect(x1, y1, x2, y2 float64) [][]float64 {
	return [][]float64{{x1, y1}, {x2, y1}, {x2, y2}, {x1, y2}}
}

func TestParseOCRRecordsWithBoxes_AppliesCleanName(t *testing.T) {
	items := []OCRItem{
		{Text: "《嫣然", Confidence: 0.95, Box: mkRect(50, 40, 200, 60)},
		{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
		{Text: "i琴师i", Confidence: 0.88, Box: mkRect(50, 100, 200, 120)},
		{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"嫣然", "40"},
		{"琴师", "33"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Errorf("row %d: got (%q,%q), want (%q,%q)", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
}

func TestParseOCRRecords_AppliesCleanName(t *testing.T) {
	text := "《嫣然 40\ni琴师i 33\n"
	got := ParseOCRRecords(text)
	want := []ParsedRecord{
		{Name: "嫣然", Count: "40"},
		{Name: "琴师", Count: "33"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseOCRRecords(t *testing.T) {
	cases := []struct {
		name string
		text string
		want []ParsedRecord
	}{
		{
			name: "Normal case",
			text: "《嫣然 23 _青柠味 22",
			want: []ParsedRecord{
				{Name: "嫣然", Count: "23"},
				{Name: "青柠味", Count: "22"},
			},
		},
		{
			name: "Garbage characters filtered",
			text: "电 1 M 1 A 1 4 1 3 1 张三 10",
			want: []ParsedRecord{
				{Name: "张三", Count: "10"},
			},
		},
		{
			name: "Names with numbers and symbols are kept intact",
			text: "User123你好 5 _name_ 6 a.b 7",
			want: []ParsedRecord{
				{Name: "User123你好", Count: "5"},
				{Name: "name", Count: "6"},
				{Name: "a.b", Count: "7"},
			},
		},
		{
			name: "Timestamps are ignored",
			text: "2026-03-10 12:34:56 张三 10",
			want: []ParsedRecord{
				{Name: "张三", Count: "10"},
			},
		},
		{
			name: "Digits only names are ignored",
			text: "4 10 123 5",
			want: nil,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ParseOCRRecords(c.text)
			if len(got) == 0 && len(c.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("ParseOCRRecords() = %v, want %v", got, c.want)
			}
		})
	}
}

// Regression: rows with a plausible count are real players — digit-only,
// symbol-only, and OCR-unreadable names must not be dropped (a 75-person
// screenshot once produced only 72 records because of name-shape filters).
func TestParseOCRRecordsWithBoxesKeepsWeirdNamesWithCount(t *testing.T) {
	items := []OCRItem{
		{Text: "198888802", Confidence: 0.95, Box: mkRect(50, 40, 180, 60)},
		{Text: "17", Confidence: 0.96, Box: mkRect(400, 40, 450, 60)},
		{Text: "1992", Confidence: 0.93, Box: mkRect(50, 100, 120, 120)},
		{Text: "18", Confidence: 0.95, Box: mkRect(400, 100, 450, 120)},
		{Text: "___", Confidence: 0.60, Box: mkRect(50, 160, 120, 180)},
		{Text: "17", Confidence: 0.94, Box: mkRect(400, 160, 450, 180)},
		// Name failed OCR entirely: count-only row -> placeholder.
		{Text: "17", Confidence: 0.94, Box: mkRect(400, 220, 450, 240)},
		// Watermark digit run must still be rejected (count too long).
		{Text: "1111111", Confidence: 0.40, Box: mkRect(200, 280, 350, 300)},
		// Count-only cluster whose box spans several rows is column bleed
		// (misdetected region over "21"/"22"/"22"), not an unreadable player.
		{Text: "21", Confidence: 0.42, Box: mkRect(400, 340, 450, 420)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"198888802", "17"},
		{"1992", "18"},
		{"___", "17"},
		{"未识别(1)", "17"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records %+v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Fatalf("record %d = %q/%q, want %q/%q", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
}
