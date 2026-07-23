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
	buf, err := encodeSlice(src, 0, 2, 2)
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
