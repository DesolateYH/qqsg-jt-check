package ocr

import (
	"encoding/base64"
	"fmt"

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

// Recognize sends the image to GeneralBasicOCR and returns the adapted response.
func (c *TencentClient) Recognize(imgData []byte) (*OCRResponse, error) {
	req := tcocr.NewGeneralBasicOCRRequest()
	req.ImageBase64 = common.StringPtr(base64.StdEncoding.EncodeToString(imgData))
	resp, err := c.client.GeneralBasicOCR(req)
	if err != nil {
		// SDK errors carry the Tencent error code (quota, auth, network), keep it.
		return nil, fmt.Errorf("tencent GeneralBasicOCR: %w", err)
	}
	return &OCRResponse{
		Status: "success",
		Data:   itemsFromTextDetections(resp.Response.TextDetections),
	}, nil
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
