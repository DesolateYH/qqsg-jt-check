package webapp

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// 2026-09-07 的真实腾讯云返回（132 个文本框，testdata/tencent_items_20260907.json
// 由 cmd/ocrdump 重放 20260907.png 得到），配上人工从长图上核对的 75 行真值。
//
// 当时的输出：75 行只入库 73 行，21 行数字留空，3 行把 "8" 读成了 "0" 并原样入库，
// 另有 3 条把读对了的 "8" 说成"破坏降序，疑似误读"。这个用例把那一整页钉死。
func TestParseAndFillOnTheSeptember7Capture(t *testing.T) {
	raw, err := os.ReadFile("testdata/tencent_items_20260907.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var items []OCRItem
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}

	// 长图上逐行数出来的真值：1 行 12、8 行 11、8 行 10、3 行 9、48 行 8、3 行 7、
	// 2 行 6、2 行 5，共 75 行。
	var truth []int
	for _, run := range []struct{ count, rows int }{
		{12, 1}, {11, 8}, {10, 8}, {9, 3}, {8, 48}, {7, 3}, {6, 2}, {5, 2},
	} {
		for i := 0; i < run.rows; i++ {
			truth = append(truth, run.count)
		}
	}
	if len(truth) != 75 {
		t.Fatalf("truth table has %d rows, want 75", len(truth))
	}

	records := ParseOCRRecordsWithBoxes(items)
	if len(records) != len(truth) {
		t.Fatalf("解析出 %d 行，真值 75 行（数字读糊的那一行不该整行丢掉）", len(records))
	}
	msgs := strings.Join(rowCheckMessages(records), "\n")

	// 行序对得上：错一行，下面所有的真值比对都没意义了。
	for _, at := range []struct {
		row  int
		name string
	}{{1, "李宗林"}, {18, "壹芹亿个嘤嘤怪"}, {21, "意知卿卿"}, {63, "清菀"}, {68, "婵间酒"}, {75, "混沌铁芹王"}} {
		if got := records[at.row-1].Name; got != at.name {
			t.Fatalf("第 %d 行是 %q，真值 %q，行序对不上", at.row, got, at.name)
		}
	}

	var blank []int
	for i, r := range records {
		if r.Count == "" {
			blank = append(blank, i+1)
			continue
		}
		if r.Count != strconv.Itoa(truth[i]) {
			t.Errorf("第 %d 行 %s 的数字 = %q，真值 %d（inferred=%v）",
				i+1, r.Name, r.Count, truth[i], r.CountInferred)
		}
	}

	// 留空的只能是那三行真的 9：它们上面是 10、下面是 8，降序只能把它们框到
	// 8~10，谁也定不下来。其余 72 行必须全部有值且正确。
	want := []int{18, 19, 20}
	if len(blank) != len(want) {
		t.Fatalf("留空 %v，只应留空 %v（第 18/19/20 行真值 9，夹在 10 和 8 之间无法唯一确定）", blank, want)
	}
	for i := range want {
		if blank[i] != want[i] {
			t.Fatalf("留空 %v，只应留空 %v", blank, want)
		}
	}

	// 三个被读成 "0" 的 8 要作为误读被点名丢弃，而不是反过来去怪它们下面读对了的 8。
	for _, name := range []string{"淘县子午谷", "与安生", "流光一剑随风祈"} {
		if !strings.Contains(msgs, name+" 的数字读成了 0") {
			t.Errorf("没有把 %s 的 \"0\" 判成误读：\n%s", name, msgs)
		}
	}
	if strings.Contains(msgs, "破坏花名册降序") {
		t.Errorf("不该再有'破坏降序'的报警（那几行本来就是读对的）：\n%s", msgs)
	}
	if strings.Contains(msgs, "整行未识别") {
		t.Errorf("两行都救回来了，不该再报整行未识别：\n%s", msgs)
	}
}
