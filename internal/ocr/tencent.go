package ocr

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	"image/png"
	"sort"
	"strings"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tcocr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr/v20181119"
)

// TencentClient calls Tencent Cloud GeneralBasicOCR and adapts the response
// to the same OCRResponse shape as the local Python service, so downstream
// result mapping is shared between engines.
type TencentClient struct {
	client *tcocr.Client

	// Logf, when set, receives one-line diagnostics about fallbacks that would
	// otherwise be invisible (the webapp points it at the UI log). Nil is
	// silent, which keeps the type usable from tests and cmd tools.
	Logf func(format string, args ...any)
}

// NewTencentClient builds a client for the given credentials. Region defaults
// to ap-guangzhou when empty.
func NewTencentClient(secretID, secretKey, region string) (*TencentClient, error) {
	if region == "" {
		region = "ap-guangzhou"
	}
	credential := common.NewCredential(secretID, secretKey)
	cpf := profile.NewClientProfile()
	// Recognition requests must not hang the /api/ocr handler. The accurate
	// model is noticeably slower than the basic one, hence the headroom over
	// the 10s this used to allow.
	cpf.HttpProfile.ReqTimeout = 20
	client, err := tcocr.NewClient(credential, region, cpf)
	if err != nil {
		return nil, fmt.Errorf("create tencent ocr client: %w", err)
	}
	return &TencentClient{client: client}, nil
}

// GeneralBasicOCR misreads extremely tall, narrow screenshots: its orientation
// detection flips the strip and every line comes back as garbage fragments.
// Long roster screenshots (e.g. 159x2060) are therefore recognized in
// overlapping horizontal slices and reassembled into one item list.
const (
	// Slice when height exceeds width by this factor.
	tallAspectRatio = 4
	// Vertical overlap between adjacent slices. Must exceed one text row's
	// height so a row cut by a slice edge appears whole in the neighbor.
	sliceOverlap = 64
	// Bounds for the computed slice height (width * tallAspectRatio).
	minSliceHeight = 512
	maxSliceHeight = 2048
)

// GeneralBasicOCR also misses tiny text: in the 159px-wide roster strip the
// count digits are only ~12x13px and a column of repeated thin-stroke values
// (e.g. "41") mostly vanishes from the response, so whole rows get dropped by
// the parser (2026-07-21: 15 of 16 counts in one slice were undetected at 1x;
// at 2x all were detected but one "40" misread as "48"; at 3x all correct).
// Narrow images are therefore upscaled before the call and returned boxes are
// mapped back to original pixel coordinates.
const (
	// Upscale images narrower than this before sending, targeting roughly
	// this width (ceil division): the 159px strip gets 3x = 477px.
	minOCRWidth = 450
	// Cap the nearest-neighbor upscale factor.
	maxOCRUpscale = 4
)

// GeneralBasicOCR's detector finds multi-digit runs reliably but drops
// isolated single digits in the roster's count column: on 2026-07-21, when
// every count was two digits (43-48), it read 11 of 11 counts in the top
// slice; on 2026-08-02, when the counts had dropped to 0-5, it read 0 of 11
// and every row was discarded by the box parser for having no numeric cell
// (leaving the single fallback record the caller synthesises from the first
// line of text). When a pass comes back with fewer digit cells than name
// cells, the slice is re-read with GeneralAccurateOCR on a binarized copy of
// the panel, which does see them. Only the digit cells of that second pass are
// merged back: binarizing costs some name accuracy, so names keep the primary
// pass's reading.
//
// That re-read used to wait until digits had fallen below half the names, which
// only catches the column going missing wholesale. On 2026-09-07 the top slice
// came back with 19 digits for 22 names - comfortably above the old bar, so it
// was never re-read - and the three rows it had dropped stayed unread all the
// way to the operator. Re-running that same slice through the accurate model
// returns all 21 counts, the three missing "9"s included, at 0.90-0.99. One
// unread row is reason enough, so the trigger is now simply digits < names.
const (
	// Binarization thresholds. Glyphs are bright on a dark panel, so a pixel
	// becomes ink when its brightest channel and its luma both clear these.
	// 120/60 keeps the thin strokes of "3" intact; a looser 90/40 eroded one
	// into "1". Hard black-and-white beats a grey ramp here even though the
	// ramp keeps glyph shapes truer: on the 2026-08-02 strip a ramp read the
	// top row's "5" correctly (binarizing rounds it to "6") but cost 8 of 73
	// rows their count entirely, which is the worse trade.
	boostChannelMin = 120
	boostLumaMin    = 60
	// The currently selected row sits on a much brighter panel than the rest
	// (a teal #418982 against the usual #072431), bright enough to clear the
	// thresholds above and flood the row with ink. A row whose own background
	// is that bright therefore raises its thresholds by these margins instead.
	// They stay small because the headroom is small: that row's count digit
	// peaks at #cab78e, only ~65 above its background. Ordinary dark rows sit
	// far below the floors above and binarize exactly as tuned.
	boostChannelMargin = 20
	boostLumaMargin    = 12
)

// Recognize sends the image to GeneralBasicOCR and returns the adapted response.
// Tall, narrow images are recognized slice-by-slice and small images are
// upscaled first; see planRequest. Slices that left a row without a count are
// re-read via GeneralAccurateOCR; see digitsShortOfNames.
func (c *TencentClient) Recognize(imgData []byte) (*OCRResponse, error) {
	if items, handled, err := c.recognizePreprocessed(imgData); handled {
		if err != nil {
			return nil, err
		}
		return &OCRResponse{Status: "success", Data: items}, nil
	}
	items, err := c.recognizeOnce(imgData, false)
	if err != nil {
		return nil, err
	}
	if digitsShortOfNames(items) {
		// No decoded image on this path (it is the one taken when the bytes
		// could not be decoded), so retry without the binarization step.
		accurate, accErr := c.recognizeOnce(imgData, true)
		if accErr != nil {
			c.logf("腾讯云高精度重读失败：%v，保留基础版结果", accErr)
		} else {
			c.logf("腾讯云基础版未读到数字列，已用高精度版重读")
			items = mergeDigitPass(items, accurate)
		}
	}
	return &OCRResponse{Status: "success", Data: items}, nil
}

func (c *TencentClient) logf(format string, args ...any) {
	if c != nil && c.Logf != nil {
		c.Logf(format, args...)
	}
}

// isDigitsOnly reports whether the cell holds nothing but digits, i.e. whether
// the box parser would accept it as a row's count.
func isDigitsOnly(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// mergeDigitPass unions the two passes' cells, letting the accurate pass win
// wherever the two overlap: an overlapping primary cell is the same glyph read
// worse (a "5" comes back as "C"), and leaving it in would glue that letter onto
// the row's name.
//
// The union matters as much as the preference. The two passes miss *different*
// rows - on 2026-08-05 the binarized accurate pass read the counts of rows 8-13
// and 15 but not row 16, while the same slice read without binarization got row
// 16 and lost 8-15. Replacing the primary pass's digits wholesale therefore
// throws away counts nobody else read, and a row left without a count is
// discarded outright by the box parser.
func mergeDigitPass(base, accurate []OCRResultItem) []OCRResultItem {
	digits := make([]OCRResultItem, 0, len(accurate))
	for _, it := range accurate {
		if isDigitsOnly(it.Text) {
			digits = append(digits, it)
		}
	}
	if len(digits) == 0 {
		return base
	}
	merged := make([]OCRResultItem, 0, len(base)+len(digits))
	for _, it := range base {
		if overlapsAny(it.Box, digits) {
			continue
		}
		merged = append(merged, it)
	}
	return append(merged, digits...)
}

func overlapsAny(box [][]float64, others []OCRResultItem) bool {
	for _, other := range others {
		if boxesOverlap(box, other.Box) {
			return true
		}
	}
	return false
}

// boxesOverlap reports whether two polygons' axis-aligned bounds intersect.
func boxesOverlap(a, b [][]float64) bool {
	aMinX, aMinY, aMaxX, aMaxY, aOK := boxBounds(a)
	bMinX, bMinY, bMaxX, bMaxY, bOK := boxBounds(b)
	if !aOK || !bOK {
		return false
	}
	return aMinX < bMaxX && bMinX < aMaxX && aMinY < bMaxY && bMinY < aMaxY
}

// ocrUpscaleFactor returns the integer factor a width-pixel image should be
// upscaled by so its text is large enough for reliable detection.
func ocrUpscaleFactor(width int) int {
	if width <= 0 || width >= minOCRWidth {
		return 1
	}
	scale := (minOCRWidth + width - 1) / width
	if scale > maxOCRUpscale {
		scale = maxOCRUpscale
	}
	return scale
}

// planRequest combines slicing and upscaling decisions. It returns nil spans
// when the image needs no preprocessing; otherwise every returned span is
// recognized at the given scale. A small image that needs upscaling but no
// slicing is represented as one span covering the whole height.
func planRequest(width, height int) ([]sliceSpan, int) {
	scale := ocrUpscaleFactor(width)
	spans := planSlices(width, height)
	if len(spans) == 0 && scale > 1 {
		spans = []sliceSpan{{y0: 0, y1: height, keepMin: -1, keepMax: float64(height + 1)}}
	}
	return spans, scale
}

// recognizeOnce performs a single OCR call, against the accurate model when
// asked. Both models return the same TextDetection shape.
func (c *TencentClient) recognizeOnce(imgData []byte, accurate bool) ([]OCRResultItem, error) {
	b64 := common.StringPtr(base64.StdEncoding.EncodeToString(imgData))
	if accurate {
		req := tcocr.NewGeneralAccurateOCRRequest()
		req.ImageBase64 = b64
		resp, err := c.client.GeneralAccurateOCR(req)
		if err != nil {
			return nil, fmt.Errorf("tencent GeneralAccurateOCR: %w", err)
		}
		return itemsFromTextDetections(resp.Response.TextDetections), nil
	}
	req := tcocr.NewGeneralBasicOCRRequest()
	req.ImageBase64 = b64
	resp, err := c.client.GeneralBasicOCR(req)
	if err != nil {
		// SDK errors carry the Tencent error code (quota, auth, network), keep it.
		return nil, fmt.Errorf("tencent GeneralBasicOCR: %w", err)
	}
	return itemsFromTextDetections(resp.Response.TextDetections), nil
}

// sliceSpan is one horizontal slice of a tall image. Items whose vertical
// center (in full-image coordinates) falls inside [keepMin, keepMax) are
// attributed to this slice; the overlap band is split in the middle so every
// row belongs to exactly one slice.
type sliceSpan struct {
	y0, y1           int
	keepMin, keepMax float64
}

// planSlices returns the slice layout for an image, or nil when the image is
// not tall enough to need slicing.
func planSlices(width, height int) []sliceSpan {
	if width <= 0 || height <= width*tallAspectRatio {
		return nil
	}
	sliceHeight := width * tallAspectRatio
	if sliceHeight < minSliceHeight {
		sliceHeight = minSliceHeight
	}
	if sliceHeight > maxSliceHeight {
		sliceHeight = maxSliceHeight
	}
	if height <= sliceHeight {
		return nil
	}
	step := sliceHeight - sliceOverlap
	var spans []sliceSpan
	for y0 := 0; ; y0 += step {
		s := sliceSpan{
			y0:      y0,
			y1:      y0 + sliceHeight,
			keepMin: float64(y0 + sliceOverlap/2),
		}
		if y0 == 0 {
			s.keepMin = -1
		}
		if s.y1 >= height {
			s.y1 = height
			s.keepMax = float64(height + 1)
			spans = append(spans, s)
			return spans
		}
		s.keepMax = float64(s.y1 - sliceOverlap/2)
		spans = append(spans, s)
	}
}

// recognizePreprocessed handles images that need slicing and/or upscaling:
// it recognizes each planned span at the planned scale and merges the items
// back into original full-image coordinates. handled=false means the image
// needs no preprocessing (or could not be decoded) and the caller should fall
// back to a single as-is request.
func (c *TencentClient) recognizePreprocessed(imgData []byte) (items []OCRResultItem, handled bool, err error) {
	cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(imgData))
	if cfgErr != nil {
		return nil, false, nil
	}
	spans, scale := planRequest(cfg.Width, cfg.Height)
	if len(spans) == 0 {
		return nil, false, nil
	}
	img, _, decErr := image.Decode(bytes.NewReader(imgData))
	if decErr != nil {
		return nil, false, nil
	}

	retried := 0
	for _, span := range spans {
		buf, encErr := encodeSlice(img, span.y0, span.y1, scale, false)
		if encErr != nil {
			return nil, true, fmt.Errorf("encode slice at y=%d: %w", span.y0, encErr)
		}
		sliceItems, callErr := c.recognizeOnce(buf, false)
		if callErr != nil {
			return nil, true, callErr
		}
		if digitsShortOfNames(sliceItems) {
			sliceItems = c.rereadDigits(img, span, scale, sliceItems)
			retried++
		}
		items = append(items, mergeSliceItems(sliceItems, span, scale)...)
	}
	if retried > 0 {
		c.logf("腾讯云基础版未读到数字列，%d/%d 个切片已用高精度版重读", retried, len(spans))
	}
	return items, true, nil
}

// rereadDigits re-reads one slice with the accurate model and splices its digit
// cells into the primary result. Any failure (encoding, quota, the accurate API
// not enabled on the account) degrades to what it has so far instead of failing
// the whole recognition.
//
// Binarizing wins on most rows but not all, and the rows it loses are not the
// rows the plain pixels lose: on the 2026-08-05 top slice the binarized pass
// read the counts of rows 8-13 and 15 while missing row 16, and the same slice
// read unbinarized got row 16 ("8" at 0.95) and missed 8-15. So when digits are
// still missing after the binarized pass, the slice is read once more as-is,
// purely to fill the holes - existing readings are left alone, since the pass
// that already found a digit is the one that could see it.
func (c *TencentClient) rereadDigits(img image.Image, span sliceSpan, scale int, base []OCRResultItem) []OCRResultItem {
	merged := base
	if accurate, ok := c.accuratePass(img, span, scale, true); ok {
		merged = mergeDigitPass(merged, accurate)
	}
	if digitsShortOfNames(merged) {
		if accurate, ok := c.accuratePass(img, span, scale, false); ok {
			merged = addMissingDigits(merged, accurate)
		}
	}
	return merged
}

// accuratePass encodes one slice (binarized or as-is) and runs the accurate
// model over it. ok is false when either step failed, which is logged.
func (c *TencentClient) accuratePass(img image.Image, span sliceSpan, scale int, boost bool) ([]OCRResultItem, bool) {
	label := "原图"
	if boost {
		label = "二值化"
	}
	buf, err := encodeSlice(img, span.y0, span.y1, scale, boost)
	if err != nil {
		c.logf("腾讯云高精度重读失败（切片 y=%d %s 编码）：%v，保留已有结果", span.y0, label, err)
		return nil, false
	}
	items, err := c.recognizeOnce(buf, true)
	if err != nil {
		c.logf("腾讯云高精度重读失败（切片 y=%d %s）：%v，保留已有结果", span.y0, label, err)
		return nil, false
	}
	return items, true
}

// digitsShortOfNames reports whether some row has no count: a healthy slice
// returns one digit cell per name cell. It is both the trigger for the accurate
// re-read and the test for whether that re-read left anything behind.
func digitsShortOfNames(items []OCRResultItem) bool {
	digits, names := 0, 0
	for _, it := range items {
		switch {
		case isDigitsOnly(it.Text):
			digits++
		case strings.TrimSpace(it.Text) != "":
			names++
		}
	}
	return names > 0 && digits < names
}

// addMissingDigits appends the digit cells of extra that land where base read
// nothing at all. Unlike mergeDigitPass it never overrides an existing cell -
// it is used for a fallback pass whose job is only to fill holes.
func addMissingDigits(base, extra []OCRResultItem) []OCRResultItem {
	out := base
	for _, it := range extra {
		if !isDigitsOnly(it.Text) || overlapsAny(it.Box, base) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// mergeSliceItems maps slice-local boxes (possibly in upscaled coordinates)
// back into original full-image coordinates and drops items outside the
// span's keep window. Items without a usable box cannot be positioned and
// are kept as-is.
func mergeSliceItems(sliceItems []OCRResultItem, span sliceSpan, scale int) []OCRResultItem {
	if scale < 1 {
		scale = 1
	}
	factor := float64(scale)
	kept := make([]OCRResultItem, 0, len(sliceItems))
	for _, it := range sliceItems {
		cy, ok := boxCenterY(it.Box)
		if ok {
			cy = cy/factor + float64(span.y0)
			if cy < span.keepMin || cy >= span.keepMax {
				continue
			}
			for _, pt := range it.Box {
				if len(pt) >= 2 {
					pt[0] /= factor
					pt[1] = pt[1]/factor + float64(span.y0)
				}
			}
		}
		kept = append(kept, it)
	}
	return kept
}

// encodeSlice re-encodes rows [y0, y1) of img as PNG, upscaled by scale.
// Nearest neighbor keeps the sharp edges of UI text, which recognizes better
// than interpolated blur at these sizes. With boost set the panel is binarized
// to black-on-white first; see boostPixel.
func encodeSlice(img image.Image, y0, y1, scale int, boost bool) ([]byte, error) {
	if scale < 1 {
		scale = 1
	}
	bounds := img.Bounds()
	rect := image.Rect(bounds.Min.X, bounds.Min.Y+y0, bounds.Max.X, bounds.Min.Y+y1)
	w, h := rect.Dx(), rect.Dy()
	slice := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
	if scale == 1 && !boost {
		draw.Draw(slice, slice.Bounds(), img, rect.Min, draw.Src)
	} else {
		var thresholds [][2]int
		if boost {
			thresholds = boostRowThresholds(img, rect)
		}
		for y := 0; y < h*scale; y++ {
			srcY := rect.Min.Y + y/scale
			for x := 0; x < w*scale; x++ {
				px := img.At(rect.Min.X+x/scale, srcY)
				if boost {
					th := thresholds[srcY-rect.Min.Y]
					px = boostPixel(px, th[0], th[1])
				}
				slice.Set(x, y, px)
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, slice); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// pixelLevels returns the two quantities the binarizer thresholds on: the
// brightest channel and the luma. Both are needed - a luma-only rule loses the
// thin orange-red count digits, whose luma sits close to the background's.
func pixelLevels(c color.Color) (maxChannel, luma int) {
	r, g, b, _ := c.RGBA()
	r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
	maxChannel = r8
	if g8 > maxChannel {
		maxChannel = g8
	}
	if b8 > maxChannel {
		maxChannel = b8
	}
	return maxChannel, (299*r8 + 587*g8 + 114*b8) / 1000
}

// boostRowThresholds returns each source row's {channel, luma} thresholds,
// indexed from rect.Min.Y. Glyphs are a minority of any row, so the row's
// median is its background level; see boostChannelMargin.
func boostRowThresholds(img image.Image, rect image.Rectangle) [][2]int {
	out := make([][2]int, rect.Dy())
	maxes := make([]int, rect.Dx())
	lumas := make([]int, rect.Dx())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			maxes[x-rect.Min.X], lumas[x-rect.Min.X] = pixelLevels(img.At(x, y))
		}
		channelMin, lumaMin := boostChannelMin, boostLumaMin
		if v := medianInt(maxes) + boostChannelMargin; v > channelMin {
			channelMin = v
		}
		if v := medianInt(lumas) + boostLumaMargin; v > lumaMin {
			lumaMin = v
		}
		out[y-rect.Min.Y] = [2]int{channelMin, lumaMin}
	}
	return out
}

func medianInt(xs []int) int {
	if len(xs) == 0 {
		return 0
	}
	sorted := append([]int(nil), xs...)
	sort.Ints(sorted)
	return sorted[len(sorted)/2]
}

// boostPixel maps a game-panel pixel to black ink on white paper.
func boostPixel(c color.Color, channelMin, lumaMin int) color.Color {
	if maxChannel, luma := pixelLevels(c); maxChannel > channelMin && luma > lumaMin {
		return color.RGBA{A: 255}
	}
	return color.RGBA{R: 255, G: 255, B: 255, A: 255}
}

// boxBounds returns the axis-aligned bounds of a polygon.
func boxBounds(box [][]float64) (minX, minY, maxX, maxY float64, ok bool) {
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		if !ok {
			minX, maxX = pt[0], pt[0]
			minY, maxY = pt[1], pt[1]
			ok = true
			continue
		}
		if pt[0] < minX {
			minX = pt[0]
		}
		if pt[0] > maxX {
			maxX = pt[0]
		}
		if pt[1] < minY {
			minY = pt[1]
		}
		if pt[1] > maxY {
			maxY = pt[1]
		}
	}
	return minX, minY, maxX, maxY, ok
}

// boxCenterY returns the vertical center of a polygon in slice coordinates.
func boxCenterY(box [][]float64) (float64, bool) {
	_, minY, _, maxY, ok := boxBounds(box)
	if !ok {
		return 0, false
	}
	return (minY + maxY) / 2, true
}

// itemsFromTextDetections maps Tencent TextDetections onto the local service's
// item shape: confidence 0-100 int -> 0-1 float, Polygon -> Box points.
func itemsFromTextDetections(dets []*tcocr.TextDetection) []OCRResultItem {
	items := make([]OCRResultItem, 0, len(dets))
	for _, det := range dets {
		if det == nil || det.DetectedText == nil {
			continue
		}
		item := OCRResultItem{Text: *det.DetectedText, Box: [][]float64{}}
		if det.Confidence != nil {
			item.Confidence = float64(*det.Confidence) / 100.0
		}
		for _, pt := range det.Polygon {
			if pt == nil || pt.X == nil || pt.Y == nil {
				continue
			}
			item.Box = append(item.Box, []float64{float64(*pt.X), float64(*pt.Y)})
		}
		items = append(items, item)
	}
	return items
}
