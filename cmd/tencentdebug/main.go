package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strconv"

	"qqsg-jt-check/internal/ocr"
	"qqsg-jt-check/internal/webapp"
)

// Debug harness: replays an uploaded screenshot through the Tencent OCR
// client and the box-based row parser to inspect where records get lost.
func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: tencentdebug <image.png>")
		os.Exit(1)
	}
	var settings struct {
		SecretID  string `json:"tencent_secret_id"`
		SecretKey string `json:"tencent_secret_key"`
		Region    string `json:"tencent_region"`
	}
	raw, err := os.ReadFile("data/settings.json")
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		panic(err)
	}

	f, err := os.Open(os.Args[1])
	if err != nil {
		panic(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		panic(err)
	}
	// Same header crop as handleUploadOCR.
	bounds := img.Bounds()
	if bounds.Dy() > 40 {
		if s, ok := img.(interface {
			SubImage(r image.Rectangle) image.Image
		}); ok {
			img = s.SubImage(image.Rect(bounds.Min.X, bounds.Min.Y+40, bounds.Max.X, bounds.Max.Y))
		}
	}

	// Optional experiment flags: top/bottom crop and integer upscale.
	top, bottom, scale := 0, 0, 1
	if len(os.Args) >= 4 {
		top, _ = strconv.Atoi(os.Args[2])
		bottom, _ = strconv.Atoi(os.Args[3])
	}
	if len(os.Args) >= 5 {
		scale, _ = strconv.Atoi(os.Args[4])
	}
	if bottom > top {
		b := img.Bounds()
		if s, ok := img.(interface {
			SubImage(r image.Rectangle) image.Image
		}); ok {
			img = s.SubImage(image.Rect(b.Min.X, b.Min.Y+top, b.Max.X, b.Min.Y+bottom))
		}
	}
	if scale > 1 {
		img = scaleNearest(img, scale)
	}
	fmt.Printf("sending image %v\n", img.Bounds())

	client, err := ocr.NewTencentClient(settings.SecretID, settings.SecretKey, settings.Region)
	if err != nil {
		panic(err)
	}
	buf, err := encodePNG(img)
	if err != nil {
		panic(err)
	}
	resp, err := client.Recognize(buf)
	if err != nil {
		panic(err)
	}
	fmt.Printf("tencent returned %d items\n", len(resp.Data))
	items := make([]webapp.OCRItem, 0, len(resp.Data))
	for i, it := range resp.Data {
		fmt.Printf("[%02d] conf=%.2f box=%v text=%q\n", i, it.Confidence, it.Box, it.Text)
		items = append(items, webapp.OCRItem{Text: it.Text, Confidence: it.Confidence, Box: it.Box})
	}
	records := webapp.ParseOCRRecordsWithBoxes(items)
	fmt.Printf("\nParseOCRRecordsWithBoxes -> %d records\n", len(records))
	for _, r := range records {
		fmt.Printf("  name=%q count=%q\n", r.Name, r.Count)
	}
}

func scaleNearest(src image.Image, n int) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx()*n, b.Dy()*n))
	for y := 0; y < b.Dy()*n; y++ {
		for x := 0; x < b.Dx()*n; x++ {
			dst.Set(x, y, color.RGBAModel.Convert(src.At(b.Min.X+x/n, b.Min.Y+y/n)))
		}
	}
	return dst
}

func encodePNG(img image.Image) ([]byte, error) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
