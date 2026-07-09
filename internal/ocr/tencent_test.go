package ocr

import (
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
