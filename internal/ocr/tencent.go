package ocr

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	_ "image/jpeg"
	"image/png"

	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common"
	"github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common/profile"
	tcocr "github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/ocr/v20181119"
)

// TencentClient calls Tencent Cloud GeneralBasicOCR and adapts the response
// to the same OCRResponse shape as the local Python service, so downstream
// result mapping is shared between engines.
type TencentClient struct {
	client *tcocr.Client
}

// NewTencentClient builds a client for the given credentials. Region defaults
// to ap-guangzhou when empty.
func NewTencentClient(secretID, secretKey, region string) (*TencentClient, error) {
	if region == "" {
		region = "ap-guangzhou"
	}
	credential := common.NewCredential(secretID, secretKey)
	cpf := profile.NewClientProfile()
	// Recognition requests must not hang the /api/ocr handler.
	cpf.HttpProfile.ReqTimeout = 10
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

// Recognize sends the image to GeneralBasicOCR and returns the adapted response.
// Tall, narrow images are recognized slice-by-slice and small images are
// upscaled first; see planRequest.
func (c *TencentClient) Recognize(imgData []byte) (*OCRResponse, error) {
	if items, handled, err := c.recognizePreprocessed(imgData); handled {
		if err != nil {
			return nil, err
		}
		return &OCRResponse{Status: "success", Data: items}, nil
	}
	items, err := c.recognizeOnce(imgData)
	if err != nil {
		return nil, err
	}
	return &OCRResponse{Status: "success", Data: items}, nil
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

// recognizeOnce performs a single GeneralBasicOCR call.
func (c *TencentClient) recognizeOnce(imgData []byte) ([]OCRResultItem, error) {
	req := tcocr.NewGeneralBasicOCRRequest()
	req.ImageBase64 = common.StringPtr(base64.StdEncoding.EncodeToString(imgData))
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

	for _, span := range spans {
		buf, encErr := encodeSlice(img, span.y0, span.y1, scale)
		if encErr != nil {
			return nil, true, fmt.Errorf("encode slice at y=%d: %w", span.y0, encErr)
		}
		sliceItems, callErr := c.recognizeOnce(buf)
		if callErr != nil {
			return nil, true, callErr
		}
		items = append(items, mergeSliceItems(sliceItems, span, scale)...)
	}
	return items, true, nil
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
// than interpolated blur at these sizes.
func encodeSlice(img image.Image, y0, y1, scale int) ([]byte, error) {
	if scale < 1 {
		scale = 1
	}
	bounds := img.Bounds()
	rect := image.Rect(bounds.Min.X, bounds.Min.Y+y0, bounds.Max.X, bounds.Min.Y+y1)
	w, h := rect.Dx(), rect.Dy()
	slice := image.NewRGBA(image.Rect(0, 0, w*scale, h*scale))
	if scale == 1 {
		draw.Draw(slice, slice.Bounds(), img, rect.Min, draw.Src)
	} else {
		for y := 0; y < h*scale; y++ {
			srcY := rect.Min.Y + y/scale
			for x := 0; x < w*scale; x++ {
				slice.Set(x, y, img.At(rect.Min.X+x/scale, srcY))
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, slice); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// boxCenterY returns the vertical center of a polygon in slice coordinates.
func boxCenterY(box [][]float64) (float64, bool) {
	minY, maxY := 0.0, 0.0
	seen := false
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		if !seen {
			minY, maxY = pt[1], pt[1]
			seen = true
			continue
		}
		if pt[1] < minY {
			minY = pt[1]
		}
		if pt[1] > maxY {
			maxY = pt[1]
		}
	}
	if !seen {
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
