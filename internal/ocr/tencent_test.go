package ocr

import (
	"bytes"
	"image"
	"image/color"
	"testing"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	tcocr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr/v20181119"
)

func TestItemsFromTextDetections(t *testing.T) {
	dets := []*tcocr.TextDetection{
		{
			DetectedText: common.StringPtr("张三"),
			Confidence:   common.Int64Ptr(99),
			Polygon: []*tcocr.Coord{
				{X: common.Int64Ptr(10), Y: common.Int64Ptr(20)},
				{X: common.Int64Ptr(110), Y: common.Int64Ptr(20)},
				{X: common.Int64Ptr(110), Y: common.Int64Ptr(40)},
				{X: common.Int64Ptr(10), Y: common.Int64Ptr(40)},
			},
		},
		// Polygon 缺失时 Box 应为空数组而不是 nil（下游 polyBoundingRect 已容错）
		{DetectedText: common.StringPtr("42"), Confidence: common.Int64Ptr(87)},
		nil,
		{DetectedText: nil},
	}

	items := itemsFromTextDetections(dets)

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}
	first := items[0]
	if first.Text != "张三" {
		t.Fatalf("text: %q", first.Text)
	}
	if first.Confidence != 0.99 {
		t.Fatalf("confidence should be scaled to 0-1, got %v", first.Confidence)
	}
	if len(first.Box) != 4 || first.Box[0][0] != 10 || first.Box[0][1] != 20 || first.Box[2][0] != 110 || first.Box[2][1] != 40 {
		t.Fatalf("box: %v", first.Box)
	}
	second := items[1]
	if second.Text != "42" || second.Confidence != 0.87 {
		t.Fatalf("second item: %+v", second)
	}
	if second.Box == nil || len(second.Box) != 0 {
		t.Fatalf("missing polygon must map to empty (non-nil) box, got %v", second.Box)
	}
}

func TestItemsFromTextDetectionsEmpty(t *testing.T) {
	if items := itemsFromTextDetections(nil); len(items) != 0 {
		t.Fatalf("expected empty, got %v", items)
	}
}

func TestPlanSlicesNotTall(t *testing.T) {
	cases := []struct{ w, h int }{
		{1920, 1080}, // 常规截图
		{159, 600},   // 长图但不超过 4:1
		{200, 800},   // 恰好 4:1，不切
		{0, 2000},    // 非法宽度
	}
	for _, c := range cases {
		if spans := planSlices(c.w, c.h); spans != nil {
			t.Fatalf("%dx%d should not be sliced, got %v", c.w, c.h, spans)
		}
	}
}

func TestPlanSlicesTallImage(t *testing.T) {
	// 复现线上问题的尺寸：159x2060 的超长福利名单截图
	spans := planSlices(159, 2060)
	if len(spans) == 0 {
		t.Fatal("159x2060 must be sliced")
	}
	// sliceHeight = 159*4 = 636 (>= minSliceHeight 512), step = 636-64 = 572
	if spans[0].y0 != 0 || spans[0].y1 != 636 {
		t.Fatalf("first span: %+v", spans[0])
	}
	if spans[0].keepMin >= 0 {
		t.Fatalf("first span must keep from the very top, keepMin=%v", spans[0].keepMin)
	}
	last := spans[len(spans)-1]
	if last.y1 != 2060 {
		t.Fatalf("last span must reach image bottom, got %+v", last)
	}
	if last.keepMax <= 2060 {
		t.Fatalf("last span must keep to the very bottom, keepMax=%v", last.keepMax)
	}
	// 相邻切片的 keep 窗口必须无缝衔接：既不漏行也不重行
	for i := 1; i < len(spans); i++ {
		if spans[i].keepMin != spans[i-1].keepMax {
			t.Fatalf("keep windows must tile exactly: span %d keepMax=%v, span %d keepMin=%v",
				i-1, spans[i-1].keepMax, i, spans[i].keepMin)
		}
		if overlap := spans[i-1].y1 - spans[i].y0; overlap != sliceOverlap {
			t.Fatalf("adjacent slices must overlap by %d, got %d", sliceOverlap, overlap)
		}
	}
}

func TestMergeSliceItems(t *testing.T) {
	span := sliceSpan{y0: 572, y1: 1208, keepMin: 604, keepMax: 1176}
	items := []OCRResultItem{
		// 中心 y 全局 = 572+20=592 < keepMin：属于上一片，丢弃
		{Text: "上一片的行", Box: [][]float64{{10, 10}, {60, 10}, {60, 30}, {10, 30}}},
		// 中心 y 全局 = 572+100=672 在窗口内：保留且坐标平移
		{Text: "本片的行", Box: [][]float64{{10, 90}, {60, 90}, {60, 110}, {10, 110}}},
		// 中心 y 全局 = 572+610=1182 >= keepMax：属于下一片，丢弃
		{Text: "下一片的行", Box: [][]float64{{10, 600}, {60, 600}, {60, 620}, {10, 620}}},
		// 无 Box 的条目无法定位，原样保留
		{Text: "无框", Box: [][]float64{}},
	}
	kept := mergeSliceItems(items, span, 1)
	if len(kept) != 2 {
		t.Fatalf("expected 2 kept items, got %d: %+v", len(kept), kept)
	}
	if kept[0].Text != "本片的行" {
		t.Fatalf("kept[0]: %+v", kept[0])
	}
	if kept[0].Box[0][1] != 662 || kept[0].Box[2][1] != 682 {
		t.Fatalf("box must be shifted into full-image coordinates: %v", kept[0].Box)
	}
	if kept[0].Box[0][0] != 10 {
		t.Fatalf("x must be unchanged: %v", kept[0].Box)
	}
	if kept[1].Text != "无框" {
		t.Fatalf("kept[1]: %+v", kept[1])
	}
}

func TestMergeSliceItemsScaled(t *testing.T) {
	// 2 倍放大送识别后，返回坐标在放大空间里；合并时必须先除以倍数
	// 再平移，keep 窗口判断也要用还原后的坐标。
	span := sliceSpan{y0: 572, y1: 1208, keepMin: 604, keepMax: 1176}
	items := []OCRResultItem{
		// 放大空间中心 y=200 → 原图 100 → 全局 672：窗口内，保留
		{Text: "本片的行", Box: [][]float64{{20, 180}, {120, 180}, {120, 220}, {20, 220}}},
		// 放大空间中心 y=40 → 原图 20 → 全局 592 < keepMin：丢弃
		{Text: "上一片的行", Box: [][]float64{{20, 20}, {120, 20}, {120, 60}, {20, 60}}},
	}
	kept := mergeSliceItems(items, span, 2)
	if len(kept) != 1 {
		t.Fatalf("expected 1 kept item, got %d: %+v", len(kept), kept)
	}
	box := kept[0].Box
	if box[0][0] != 10 || box[2][0] != 60 {
		t.Fatalf("x must be scaled back to original pixels: %v", box)
	}
	if box[0][1] != 662 || box[2][1] != 682 {
		t.Fatalf("y must be scaled back and shifted: %v", box)
	}
}

func TestOCRUpscaleFactor(t *testing.T) {
	cases := []struct{ width, want int }{
		{159, 3},  // 线上福利名单条带：3 倍时数字列全部读对
		{449, 2},  // 恰好低于阈值
		{450, 1},  // 达到阈值不放大
		{1920, 1}, // 常规截图
		{80, 4},   // ceil(450/80)=6，上限封顶
		{20, 4},   // 上限封顶
		{0, 1},    // 非法宽度
	}
	for _, c := range cases {
		if got := ocrUpscaleFactor(c.width); got != c.want {
			t.Fatalf("ocrUpscaleFactor(%d) = %d, want %d", c.width, got, c.want)
		}
	}
}

func TestPlanRequest(t *testing.T) {
	// 长窄图：切片 + 放大
	spans, scale := planRequest(159, 2060)
	if len(spans) < 2 || scale != 3 {
		t.Fatalf("tall narrow image must slice and upscale, got %d spans scale %d", len(spans), scale)
	}
	// 短窄图：不切片，但仍需放大 → 单个覆盖全图的伪切片
	spans, scale = planRequest(159, 500)
	if len(spans) != 1 || scale != 3 {
		t.Fatalf("short narrow image must upscale via one span, got %d spans scale %d", len(spans), scale)
	}
	if spans[0].y0 != 0 || spans[0].y1 != 500 {
		t.Fatalf("single span must cover the whole image: %+v", spans[0])
	}
	if spans[0].keepMin >= 0 || spans[0].keepMax <= 500 {
		t.Fatalf("single span must keep everything: %+v", spans[0])
	}
	// 常规截图：不做任何预处理
	if spans, scale = planRequest(1920, 1080); spans != nil || scale != 1 {
		t.Fatalf("regular screenshot needs no preprocessing, got %v scale %d", spans, scale)
	}
}

func TestNeedsAccurateRetry(t *testing.T) {
	name := func(s string) OCRResultItem { return OCRResultItem{Text: s} }
	cases := []struct {
		label string
		items []OCRResultItem
		want  bool
	}{
		{
			// 正常一趟：每行一个名字一个数字
			label: "healthy",
			items: []OCRResultItem{name("青柠味"), name("48"), name("嫣然"), name("43")},
			want:  false,
		},
		{
			// 2026-08-02 的故障：数字列一个都没检出
			label: "no digits at all",
			items: []OCRResultItem{name("青柠味"), name("C"), name("嫣然"), name("l")},
			want:  true,
		},
		{
			// 日志里"新增 3 条"的那次：漏检大半，严格判 0 会漏掉这种
			label: "mostly missing",
			items: []OCRResultItem{name("甲"), name("乙"), name("丙"), name("丁"), name("戊"), name("3")},
			want:  true,
		},
		{
			// 空白页/纯图，没有文字可参照，不该白花高精度的钱
			label: "no names",
			items: []OCRResultItem{name("  "), name("")},
			want:  false,
		},
		{
			label: "empty",
			items: nil,
			want:  false,
		},
	}
	for _, c := range cases {
		if got := digitsShortOfNames(c.items); got != c.want {
			t.Fatalf("%s: digitsShortOfNames = %v, want %v", c.label, got, c.want)
		}
	}
}

func TestMergeDigitPass(t *testing.T) {
	box := func(x0, y0, x1, y1 float64) [][]float64 {
		return [][]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	}
	base := []OCRResultItem{
		{Text: "李宗林01", Box: box(18, 256, 66, 270)},
		// 数字列里被读成字母的同一个字形，必须随数字一起换掉，
		// 否则会被行解析拼到名字尾巴上（"李宗林01l"）
		{Text: "l", Box: box(128, 256, 135, 268)},
		// 基础版偶尔蒙对的数字也让位给高精度版
		{Text: "9", Box: box(128, 284, 135, 296)},
		{Text: "抖音小王总", Box: box(6, 284, 76, 297)},
	}
	accurate := []OCRResultItem{
		// 高精度版把名字读差了，这些一律丢弃
		{Text: "李荣林", Box: box(18, 256, 66, 270)},
		{Text: "3", Box: box(128, 256, 135, 268)},
		{Text: "3", Box: box(128, 284, 135, 296)},
	}

	merged := mergeDigitPass(base, accurate)

	var texts []string
	for _, it := range merged {
		texts = append(texts, it.Text)
	}
	want := []string{"李宗林01", "抖音小王总", "3", "3"}
	if len(texts) != len(want) {
		t.Fatalf("merged = %v, want %v", texts, want)
	}
	for i := range want {
		if texts[i] != want[i] {
			t.Fatalf("merged = %v, want %v", texts, want)
		}
	}
}

// 2026-08-05：两版各自漏掉不同的行——二值化高精度版读到第 8~13/15 行的数字却漏了
// 第 16 行，不二值化的高精度版正好相反。合并时若把基础版的数字整批丢掉，只要高精度版
// 在某一行没读到，这一行就连数字都没有，随后被行解析整行丢弃。所以只丢与高精度数字框
// 重叠的那些，其余取并集。
func TestMergeDigitPassKeepsBaseDigitsAccurateMissed(t *testing.T) {
	box := func(x0, y0, x1, y1 float64) [][]float64 {
		return [][]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	}
	base := []OCRResultItem{
		{Text: "蓝染想右介", Box: box(20, 462, 76, 476)},
		{Text: "8", Box: box(128, 462, 136, 475)},
		{Text: "意知卿卿", Box: box(20, 489, 66, 503)},
		{Text: "6", Box: box(128, 489, 136, 502)},
	}
	// 高精度版只读到了后一行的数字
	accurate := []OCRResultItem{{Text: "6", Box: box(128, 489, 136, 502)}}

	merged := mergeDigitPass(base, accurate)

	got := map[string]bool{}
	for _, it := range merged {
		got[it.Text] = true
	}
	for _, want := range []string{"蓝染想右介", "8", "意知卿卿", "6"} {
		if !got[want] {
			t.Fatalf("merged lost %q: %+v", want, merged)
		}
	}
	if len(merged) != 4 {
		t.Fatalf("merged = %+v, want 4 cells", merged)
	}
}

func TestMergeDigitPassKeepsBaseWhenAccurateHasNoDigits(t *testing.T) {
	base := []OCRResultItem{{Text: "青柠味"}, {Text: "5"}}
	merged := mergeDigitPass(base, []OCRResultItem{{Text: "青柠味"}})
	if len(merged) != 2 || merged[1].Text != "5" {
		t.Fatalf("a digit-less accurate pass must not throw away the base pass, got %+v", merged)
	}
}

func TestBoxesOverlap(t *testing.T) {
	a := [][]float64{{0, 0}, {10, 0}, {10, 10}, {0, 10}}
	if !boxesOverlap(a, [][]float64{{5, 5}, {15, 5}, {15, 15}, {5, 15}}) {
		t.Fatal("overlapping boxes reported as disjoint")
	}
	if boxesOverlap(a, [][]float64{{10, 0}, {20, 0}, {20, 10}, {10, 10}}) {
		t.Fatal("boxes that only touch at an edge must not count as overlapping")
	}
	if boxesOverlap(a, nil) {
		t.Fatal("a box without points cannot overlap anything")
	}
}

func TestEncodeSliceBoostBinarizes(t *testing.T) {
	// 一行深底：背景 #072431，数字笔画 #ff834f（线上福利名单的实际取色）
	bg := color.RGBA{R: 0x07, G: 0x24, B: 0x31, A: 255}
	digit := color.RGBA{R: 0xff, G: 0x83, B: 0x4f, A: 255}
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for x := 0; x < 4; x++ {
		src.Set(x, 0, bg)
		src.Set(x, 1, bg)
	}
	src.Set(2, 0, digit)

	buf, err := encodeSlice(src, 0, 2, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := image.Decode(bytes.NewReader(buf))
	if err != nil {
		t.Fatal(err)
	}
	black := color.RGBA{A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	if got := color.RGBAModel.Convert(out.At(2, 0)).(color.RGBA); got != black {
		t.Fatalf("digit stroke must become ink, got %v", got)
	}
	if got := color.RGBAModel.Convert(out.At(0, 0)).(color.RGBA); got != white {
		t.Fatalf("dark background must become paper, got %v", got)
	}
}

func TestEncodeSliceBoostAdaptsToHighlightedRow(t *testing.T) {
	// 选中行的底色 #418982 本身就亮过全局阈值，按全局阈值会整行糊成墨；
	// 阈值必须跟着本行背景抬高，让 #cab78e 的数字笔画仍然是墨。
	highlight := color.RGBA{R: 0x41, G: 0x89, B: 0x82, A: 255}
	digit := color.RGBA{R: 0xca, G: 0xb7, B: 0x8e, A: 255}
	src := image.NewRGBA(image.Rect(0, 0, 4, 1))
	for x := 0; x < 4; x++ {
		src.Set(x, 0, highlight)
	}
	src.Set(1, 0, digit)

	buf, err := encodeSlice(src, 0, 1, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := image.Decode(bytes.NewReader(buf))
	if err != nil {
		t.Fatal(err)
	}
	black := color.RGBA{A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	if got := color.RGBAModel.Convert(out.At(1, 0)).(color.RGBA); got != black {
		t.Fatalf("digit on the highlighted row must stay ink, got %v", got)
	}
	if got := color.RGBAModel.Convert(out.At(0, 0)).(color.RGBA); got != white {
		t.Fatalf("highlight background must become paper, got %v", got)
	}
}

func TestEncodeSliceUpscaled(t *testing.T) {
	// 4x2 双色图，取整幅放大 2 倍：尺寸翻倍，最近邻保持硬边缘。
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			if x < 2 {
				src.Set(x, y, red)
			} else {
				src.Set(x, y, blue)
			}
		}
	}
	buf, err := encodeSlice(src, 0, 2, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := image.Decode(bytes.NewReader(buf))
	if err != nil {
		t.Fatal(err)
	}
	if out.Bounds().Dx() != 8 || out.Bounds().Dy() != 4 {
		t.Fatalf("expected 8x4 output, got %v", out.Bounds())
	}
	// 最近邻：左半仍是纯红，右半仍是纯蓝，边界锐利
	if got := color.RGBAModel.Convert(out.At(3, 1)).(color.RGBA); got != red {
		t.Fatalf("left half must stay red, got %v", got)
	}
	if got := color.RGBAModel.Convert(out.At(4, 1)).(color.RGBA); got != blue {
		t.Fatalf("right half must stay blue, got %v", got)
	}
}

func TestAddMissingDigitsOnlyFillsHoles(t *testing.T) {
	box := func(x0, y0, x1, y1 float64) [][]float64 {
		return [][]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
	}
	base := []OCRResultItem{
		{Text: "北海怪兽", Box: box(20, 435, 76, 449)},
		{Text: "8", Box: box(128, 435, 136, 448), Confidence: 0.76},
		// 第 16 行只有名字，数字二值化那版没读到
		{Text: "蓝染想右介", Box: box(20, 462, 76, 476)},
	}
	// 不二值化那版读到了第 16 行的 8，也重读了第 15 行（读成 3，不能让它顶掉原来的 8）
	extra := []OCRResultItem{
		{Text: "3", Box: box(128, 435, 136, 448), Confidence: 0.60},
		{Text: "8", Box: box(128, 462, 136, 475), Confidence: 0.95},
	}

	out := addMissingDigits(base, extra)

	if len(out) != 4 {
		t.Fatalf("out = %+v, want the 3 base cells plus the one hole filled", out)
	}
	if out[1].Text != "8" || out[1].Confidence != 0.76 {
		t.Errorf("existing reading was overridden: %+v", out[1])
	}
	if out[3].Text != "8" || out[3].Confidence != 0.95 {
		t.Errorf("hole not filled from the fallback pass: %+v", out[3])
	}
}

func TestDigitsShortOfNames(t *testing.T) {
	full := []OCRResultItem{{Text: "a"}, {Text: "1"}, {Text: "b"}, {Text: "2"}}
	if digitsShortOfNames(full) {
		t.Error("a slice with one digit per name is not short")
	}
	short := []OCRResultItem{{Text: "a"}, {Text: "1"}, {Text: "b"}}
	if !digitsShortOfNames(short) {
		t.Error("a row without a digit must be reported as short")
	}
	if digitsShortOfNames(nil) {
		t.Error("no items means nothing to report")
	}
}
