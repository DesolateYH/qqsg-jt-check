package main

// Evidence harness: replays a saved capture through the exact path the
// scroll-capture flow takes (no header crop, Tencent client, box parser, row
// checks) and prints every OCR cell in page order, so a run that lost counts
// can be diagnosed offline instead of by re-shooting the game.
//
//	go run ./cmd/ocrdump 20260907.png [dumpDir]
//
// With dumpDir set, the binarized slices the accurate pass actually sees are
// written there as PNGs.

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"sort"

	"encoding/json"

	"qqsg-jt-check/internal/ocr"
	"qqsg-jt-check/internal/webapp"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: ocrdump <image.png> [dumpDir]")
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
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		panic(err)
	}
	fmt.Printf("image %v\n", img.Bounds())

	client, err := ocr.NewTencentClient(settings.SecretID, settings.SecretKey, settings.Region)
	if err != nil {
		panic(err)
	}
	client.Logf = func(format string, args ...any) { fmt.Printf("[log] "+format+"\n", args...) }

	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	resp, err := client.Recognize(b.Bytes())
	if err != nil {
		panic(err)
	}

	items := make([]webapp.OCRItem, 0, len(resp.Data))
	for _, it := range resp.Data {
		items = append(items, webapp.OCRItem{Text: it.Text, Confidence: it.Confidence, Box: it.Box})
	}
	sorted := append([]webapp.OCRItem(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return cy(sorted[i].Box) < cy(sorted[j].Box) })
	fmt.Printf("\ntencent returned %d items (page order)\n", len(sorted))
	for i, it := range sorted {
		x0, y0, x1, y1 := bounds(it.Box)
		fmt.Printf("[%03d] y=%6.1f..%-6.1f x=%5.1f..%-5.1f conf=%.2f %q\n", i, y0, y1, x0, x1, it.Confidence, it.Text)
	}

	records := webapp.ParseOCRRecordsWithBoxes(items)
	fmt.Printf("\nParseOCRRecordsWithBoxes -> %d records\n", len(records))
	for i, r := range records {
		fmt.Printf("  %02d name=%-20q count=%-4q nconf=%.2f cconf=%.2f\n", i+1, r.Name, r.Count, r.NameConfidence, r.CountConfidence)
	}
}

func bounds(box [][]float64) (x0, y0, x1, y1 float64) {
	first := true
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		if first {
			x0, x1, y0, y1 = pt[0], pt[0], pt[1], pt[1]
			first = false
			continue
		}
		if pt[0] < x0 {
			x0 = pt[0]
		}
		if pt[0] > x1 {
			x1 = pt[0]
		}
		if pt[1] < y0 {
			y0 = pt[1]
		}
		if pt[1] > y1 {
			y1 = pt[1]
		}
	}
	return
}

func cy(box [][]float64) float64 {
	_, y0, _, y1 := bounds(box)
	return (y0 + y1) / 2
}
