package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"qqsg-jt-check/internal/ocr"
	"qqsg-jt-check/internal/webapp"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	_ "image/jpeg"

	"unicode"

	"github.com/go-vgo/robotgo"
	"github.com/golang/freetype"
	"github.com/golang/freetype/truetype"
	hook "github.com/robotn/gohook"
	xdraw "golang.org/x/image/draw"
)

var (
	ocrMu sync.Mutex
	// ocrStarted caches "the service was reachable last time we checked".
	ocrStarted bool
	// ocrLaunchedByUs is true only when THIS process spawned start_ocr.bat.
	// Exit cleanup must not kill a service some other instance is using.
	ocrLaunchedByUs bool
)

func ensureOCRServer() error {
	ocrMu.Lock()
	defer ocrMu.Unlock()
	if ocrStarted {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:8000", 1*time.Second)
		if err == nil {
			conn.Close()
			return nil
		}
		ocrStarted = false
	}
	err := startOCRServer()
	if err == nil {
		ocrStarted = true
	}
	return err
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func normalizeNumber(s string) string {
	// Replace common OCR confusions for numbers
	// Especially 'b' -> '6' as requested
	r := strings.NewReplacer(
		"b", "6",
		"o", "0", "O", "0",
		"l", "1", "I", "1",
		"i", "1", "T", "7", "?", "0", "]", "1", "[", "1",
		"B", "0",
		"g", "9",
		"S", "5", "s", "5",
		"c", "6", "C", "6", // 'c' often misread for '6' in low res
		"(", "", ")", "", // Remove parenthesis noise
	)
	return r.Replace(s)
}

type Rect struct {
	X, Y, W, H int
}

func findBestScale(src, tpl image.Image, tol uint32) (float64, int, int, bool) {
	// Common scaling factors to try
	// 1.0 is default.
	// 1.25, 1.5, 1.75, 2.0 are common Windows scalings.
	// 0.8, 0.6, 0.5 are for smaller resolutions.
	// 1.33 is for 1440p vs 1080p roughly.
	scales := []float64{1.0, 1.25, 1.5, 1.75, 2.0, 0.75, 0.5, 0.6,
		0.8, 0.9, 1.1, 1.2, 1.3, 1.4}

	// Try 1.0 first to be fast if no change
	x, y, ok := findTemplate(src, tpl, tol)
	if ok {
		return 1.0, x, y, true
	}

	for _, scale := range scales {
		if scale == 1.0 {
			continue
		}
		fmt.Printf("Trying scale %.2f...\n", scale)
		scaledTpl := resizeImage(tpl, scale)
		x, y, ok := findTemplate(src, scaledTpl, tol)
		if ok {
			return scale, x, y, true
		}
	}
	return 1.0, 0, 0, false
}

func resizeImage(src image.Image, scale float64) image.Image {
	srcBounds := src.Bounds()
	newW := int(float64(srcBounds.Dx()) * scale)
	newH := int(float64(srcBounds.Dy()) * scale)
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
	// Use ApproxBiLinear for speed and decent quality
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, srcBounds, xdraw.Over, nil)
	return dst
}

type Entry struct {
	Name    string
	Welfare string
}

var (
	tableRect Rect
	col1Width int
	col2Width int
)

const (
	scrollStep         = -3
	scrollDelayMs      = 300
	scrollTimesPerPage = 7
	captureDelayMs     = 800

	// Stitching config
	MinOverlap = 20 // Minimum overlap in pixels
	// 16-bit r+g+b channel-sum difference above which a pixel counts as changed
	pixelDiffTol = 12000
	// Trimmed mismatch ratio above which no overlap offset is trusted and the
	// page is appended uncut instead
	maxStitchMismatch = 0.015
)

func main() {
	defer stopOCRServer()
	webapp.HookStdLogger()
	webapp.SetLegacyCaptureFunc(captureLegacyForWeb)
	webapp.SetEnsureOCRFunc(ensureOCRServer)

	// Catch termination signals to stop OCR server
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-c
		fmt.Println("\nShutting down... Stopping OCR server.")
		stopOCRServer()
		os.Exit(0)
	}()

	// Asynchronously check and start OCR server - don't block web server startup
	go func() {
		webapp.AddUILog("正在检查 OCR 服务状态...")
		if err := ensureOCRServer(); err != nil {
			webapp.AddUILog("OCR 服务自动启动失败: %v", err)
			log.Printf("OCR server auto-start failed: %v", err)
		}
	}()

	if err := webapp.Run(); err != nil {
		stopOCRServer()
		log.Fatalf("启动失败: %v", err)
	}
}

func captureLegacyForWeb() (webapp.LegacyCaptureResult, error) {
	webapp.AddUILog("旧版流程开始，准备清理历史OCR结果")
	if err := os.Remove("ocr_result.csv"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return webapp.LegacyCaptureResult{}, err
	}

	webapp.AddUILog("开始模板识别")
	if err := calibrate(); err != nil {
		return webapp.LegacyCaptureResult{}, err
	}
	webapp.AddUILog("模板识别完成，开始滚动截图")
	runAutomation()

	webapp.AddUILog("开始读取OCR结果文件")
	rows, err := readLegacyOCRRows("ocr_result.csv")
	if err != nil {
		return webapp.LegacyCaptureResult{}, err
	}
	webapp.AddUILog("OCR结果读取完成，共 %d 行", len(rows))

	wd, err := os.Getwd()
	if err != nil {
		return webapp.LegacyCaptureResult{}, err
	}
	outputFileName := filepath.Join(wd, time.Now().Format("20060102")+".png")
	webapp.AddUILog("截图流程完成，图片路径：%s", outputFileName)
	return webapp.LegacyCaptureResult{
		ScreenshotPath: outputFileName,
		Rows:           rows,
	}, nil
}

func readLegacyOCRRows(csvPath string) ([]webapp.LegacyRow, error) {
	f, err := os.Open(csvPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	reader := csv.NewReader(f)
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	rows := make([]webapp.LegacyRow, 0, len(records))
	for i, rec := range records {
		if len(rec) < 2 {
			continue
		}
		name := strings.TrimPrefix(strings.TrimSpace(rec[0]), "\uFEFF")
		number := strings.TrimSpace(rec[1])
		if i == 0 && strings.EqualFold(name, "name") {
			continue
		}
		if name == "" {
			continue
		}

		// Apply the same noise filters as performOCR
		if isNoiseRow(name, number) {
			continue
		}

		rows = append(rows, webapp.LegacyRow{
			Name:   name,
			Number: number,
		})
	}
	return rows, nil
}

func stopOCRServer() {
	ocrMu.Lock()
	launched := ocrLaunchedByUs
	ocrMu.Unlock()
	if !launched {
		// We only found an already-running service; another instance may
		// still be using it, so leave it alone.
		return
	}

	// Find PID listening on port 8000
	// netstat -ano | findstr :8000
	cmd := exec.Command("netstat", "-ano")
	output, err := cmd.Output()
	if err != nil {
		return
	}

	lines := strings.Split(string(output), "\n")
	var pid string
	for _, line := range lines {
		if strings.Contains(line, ":8000") && strings.Contains(line, "LISTENING") {
			fields := strings.Fields(line)
			if len(fields) >= 5 {
				pid = fields[len(fields)-1]
				break
			}
		}
	}

	if pid != "" {
		fmt.Printf("Stopping OCR Server (PID: %s)...\n", pid)
		// taskkill /F /PID <pid>
		exec.Command("taskkill", "/F", "/PID", pid).Run()
	}
}

func calibrate() error {
	webapp.AddUILog("模板识别：截取全屏并匹配四个关键模板")
	fmt.Println("\n--- Calibration Phase (Auto Templates) ---")
	fmt.Println("正在通过模板图片自动识别表格区域，请保持游戏窗口完全可见。")

	// 1. 模板定位
	// 在屏幕上查找四张图片的位置： 序号.jpg 、 福利完成.jpg、箭头.jpg 和 职业.jpg。
	screenImg, err := robotgo.CaptureImg()
	if err != nil {
		return fmt.Errorf("截取全屏失败: %w", err)
	}

	seqTpl, err := loadImage("templates/序号.jpg")
	if err != nil {
		return fmt.Errorf("加载 序号.jpg 失败: %w", err)
	}
	welfareTpl, err := loadImage("templates/福利完成.jpg")
	if err != nil {
		return fmt.Errorf("加载 福利完成.jpg 失败: %w", err)
	}
	arrowTpl, err := loadImage("templates/箭头.jpg")
	if err != nil {
		return fmt.Errorf("加载 箭头.jpg 失败: %w", err)
	}
	jobTpl, err := loadImage("templates/职业.jpg")
	if err != nil {
		return fmt.Errorf("加载 职业.jpg 失败: %w", err)
	}

	fmt.Println("正在尝试多分辨率匹配...")
	// Use higher tolerance (8000) to account for resizing artifacts and color shifts
	scale, seqX, seqY, ok := findBestScale(screenImg, seqTpl, 12000)
	if !ok {
		return errors.New("没有在屏幕上识别到 序号.jpg 对应的文字，请确认它在屏幕内")
	}
	fmt.Printf("Detected UI Scale: %.2f\n", scale)
	webapp.AddUILog("模板识别：UI缩放 %.2f", scale)

	if scale != 1.0 {
		seqTpl = resizeImage(seqTpl, scale)
		welfareTpl = resizeImage(welfareTpl, scale)
		arrowTpl = resizeImage(arrowTpl, scale)
		jobTpl = resizeImage(jobTpl, scale)
	}

	// Use findRightMostTemplate for Welfare to avoid false positives on the left side
	welfareX, welfareY, ok := findRightMostTemplate(screenImg, welfareTpl, 12000)
	if !ok {
		return errors.New("没有在屏幕上识别到 福利完成.jpg 对应的文字，请确认它在屏幕内")
	}
	arrowX, arrowY, ok := findTemplate(screenImg, arrowTpl, 12000)
	if !ok {
		return errors.New("没有在屏幕上识别到 箭头.jpg 对应的图标，请确认它在屏幕内")
	}
	jobX, jobY, ok := findTemplate(screenImg, jobTpl, 12000)
	if !ok {
		return errors.New("没有在屏幕上识别到 职业.jpg 对应的文字，请确认它在屏幕内")
	}

	seqBounds := seqTpl.Bounds()
	welfareBounds := welfareTpl.Bounds()
	arrowBounds := arrowTpl.Bounds()
	// jobBounds := jobTpl.Bounds()

	fmt.Printf("Found '序号.jpg' at (%d, %d)\n", seqX, seqY)
	fmt.Printf("Found '福利完成.jpg' at (%d, %d)\n", welfareX, welfareY)
	fmt.Printf("Found '箭头.jpg' at (%d, %d)\n", arrowX, arrowY)
	fmt.Printf("Found '职业.jpg' at (%d, %d)\n", jobX, jobY)
	webapp.AddUILog("模板识别成功：序号(%d,%d) 福利(%d,%d) 箭头(%d,%d) 职业(%d,%d)", seqX, seqY, welfareX, welfareY, arrowX, arrowY, jobX, jobY)

	// 2. 确定截图区域边界
	// - 第一列数据范围：从序号右下角到职业左下角的区域
	col1LeftX := seqX + seqBounds.Dx()
	col1RightX := jobX

	// - 第二列数据范围：从福利完成左下角到福利完成右下角的区域
	col2LeftX := welfareX
	col2RightX := welfareX + welfareBounds.Dx()

	// - 上边界 (Top Y) ：比较 序号.jpg 的下边缘和 福利完成.jpg 的下边缘，取两者中 Y 值较大（位置更靠下） 的那个作为起始行
	seqBottomY := seqY + seqBounds.Dy()
	welfareBottomY := welfareY + welfareBounds.Dy()
	topY := seqBottomY
	if welfareBottomY > topY {
		topY = welfareBottomY
	}

	// - 下边界 (Bottom Y) ：取 箭头.jpg 的 下边缘
	bottomY := arrowY + arrowBounds.Dy()

	// 3. 计算区域参数
	col1Width = col1RightX - col1LeftX
	col2Width = col2RightX - col2LeftX

	if col1Width <= 0 {
		return fmt.Errorf("column 1 width invalid: Left(%d) >= Right(%d)", col1LeftX, col1RightX)
	}
	if col2Width <= 0 {
		return fmt.Errorf("column 2 width invalid: Left(%d) >= Right(%d)", col2LeftX, col2RightX)
	}

	// 整个截图区域（包含中间的空白，稍后裁切）
	// Left = Col1 Left, Right = Col2 Right
	totalWidth := col2RightX - col1LeftX
	height := bottomY - topY

	if totalWidth <= 0 {
		return fmt.Errorf("total width calculation failed: Left(%d) >= Right(%d)", col1LeftX, col2RightX)
	}
	if height <= 0 {
		return fmt.Errorf("height calculation failed: Top(%d) >= Bottom(%d)", topY, bottomY)
	}

	// Check gap
	if col1RightX > col2LeftX {
		log.Printf("Warning: Column 1 overlaps Column 2 (C1Right: %d, C2Left: %d). No gap to crop?", col1RightX, col2LeftX)
	}

	tableRect = Rect{
		X: col1LeftX,
		Y: topY,
		W: totalWidth,
		H: height,
	}

	fmt.Printf("\nFinal Screenshot Area (Before Crop): %+v\n", tableRect)
	fmt.Printf("Column 1 Width: %d\n", col1Width)
	fmt.Printf("Column 2 Width: %d\n", col2Width)
	webapp.AddUILog("截图区域已确定：x=%d y=%d w=%d h=%d", tableRect.X, tableRect.Y, tableRect.W, tableRect.H)

	fmt.Println("\n模板识别完成，请在游戏表格中点击一次鼠标左键开始截长图。")
	webapp.AddUILog("等待鼠标左键点击开始截长图")
	waitStartClick()
	return nil
}

func waitStartClick() {
	fmt.Println("等待鼠标左键点击以开始滚动截图...")
	webapp.AddUILog("监听鼠标左键中")
	evChan := hook.Start()
	defer hook.End()

	for ev := range evChan {
		if ev.Kind == hook.MouseDown && ev.Button == hook.MouseMap["left"] {
			break
		}
	}

	time.Sleep(500 * time.Millisecond)
	webapp.AddUILog("已接收到左键点击，准备滚动截图")
}

func runAutomation() {
	fmt.Println("\n--- Starting Long Screenshot Capture ---")
	fmt.Println("The program will now scroll and capture. Press 'Ctrl+C' to stop manually if needed.")
	webapp.AddUILog("滚动截图开始")
	time.Sleep(1 * time.Second)

	const maxPages = 20

	var imagesList []image.Image
	var prevImg image.Image

	for i := 0; i < maxPages; i++ {
		fmt.Printf("Capturing page %d\n", i+1)
		webapp.AddUILog("正在截图第 %d 页", i+1)
		img, err := captureStablePage()
		if err != nil {
			log.Printf("CaptureImg error: %v", err)
			webapp.AddUILog("截图失败：%v", err)
			break
		}
		if img == nil {
			break
		}

		pageImg := img

		// Crop the gap between columns
		pageImg = removeGap(pageImg, col1Width, col2Width)

		if prevImg != nil && sameImage(prevImg, pageImg) {
			fmt.Println("Reached bottom, no new content detected.")
			webapp.AddUILog("检测到已到底部，停止翻页")
			break
		}

		imgForList := pageImg
		// if i > 0 {
		// 	imgForList = cropTop(pageImg, overlapHeight)
		// }
		// Just append the full image, stitching happens later
		imagesList = append(imagesList, imgForList)
		prevImg = pageImg

		// Scroll multiple times between captures
		if i < maxPages-1 {
			for s := 0; s < scrollTimesPerPage; s++ {
				robotgo.Scroll(0, scrollStep)
				time.Sleep(time.Duration(scrollDelayMs) * time.Millisecond)
			}
			time.Sleep(time.Duration(captureDelayMs) * time.Millisecond)
		}
	}

	if len(imagesList) == 0 {
		fmt.Println("No images captured.")
		webapp.AddUILog("未捕获到任何截图")
		return
	}

	longImg := stitchSmart(imagesList)

	finalImg, err := addHeaderAndStretch(longImg)
	if err != nil {
		log.Printf("Warning: failed to add header: %v", err)
	} else {
		longImg = finalImg
	}

	outputFileName := time.Now().Format("20060102") + ".png"
	outFile, err := os.Create(outputFileName)
	if err != nil {
		log.Printf("Error creating image file: %v", err)
		webapp.AddUILog("创建长图文件失败：%v", err)
		return
	}
	defer outFile.Close()

	if err := png.Encode(outFile, longImg); err != nil {
		log.Printf("Error encoding PNG: %v", err)
		webapp.AddUILog("写入长图失败：%v", err)
		return
	}

	fmt.Printf("Saved long screenshot to %s\n", outputFileName)
	webapp.AddUILog("长图保存成功：%s", outputFileName)

	// Perform OCR on the left part of the stitched image
	webapp.AddUILog("开始执行旧版OCR识别")
	performOCR(longImg, col1Width)
}

// captureStablePage captures the table area, re-capturing until two
// consecutive frames match, so a frame caught mid scroll-animation is never
// handed to the stitcher. The cursor is parked on the header row during the
// grab: a hover-highlighted row sits at a fixed screen position instead of
// moving with the content, which poisons overlap matching between pages.
func captureStablePage() (image.Image, error) {
	mouseX, mouseY := robotgo.Location()
	robotgo.Move(tableRect.X+tableRect.W/2, tableRect.Y-15)
	defer robotgo.Move(mouseX, mouseY)
	time.Sleep(150 * time.Millisecond)

	img, err := robotgo.CaptureImg(tableRect.X, tableRect.Y, tableRect.W, tableRect.H)
	if err != nil {
		return nil, err
	}
	for try := 0; try < 5; try++ {
		time.Sleep(200 * time.Millisecond)
		next, err := robotgo.CaptureImg(tableRect.X, tableRect.Y, tableRect.W, tableRect.H)
		if err != nil || next == nil {
			return img, nil
		}
		if sameImage(img, next) {
			return next, nil
		}
		img = next
	}
	log.Printf("captureStablePage: frame did not settle after retries, using last capture")
	return img, nil
}

func stitchSmart(imagesList []image.Image) image.Image {
	if len(imagesList) == 0 {
		return nil
	}
	baseImg := imagesList[0]
	fmt.Println("Stitching images...")
	for i := 1; i < len(imagesList); i++ {
		fmt.Printf("Stitching page %d/%d...\n", i+1, len(imagesList))
		baseImg = stitchImages(baseImg, imagesList[i])
	}
	return baseImg
}

// stitchImages finds the overlap and merges two images
func stitchImages(img1, img2 image.Image) image.Image {
	bounds1 := img1.Bounds()
	bounds2 := img2.Bounds()
	w := bounds1.Dx()
	if bounds2.Dx() < w {
		w = bounds2.Dx() // Use smaller width if they differ
	}

	bestOffset := 0
	minAvgDiff := float64(1e9) // Large number

	// Compare across the full width: the row backgrounds are periodic stripes,
	// so the name text on the left is the only content that uniquely identifies
	// a row. A center-only strip mostly sees blank background and lets a
	// stripe-aligned wrong offset outscore the real overlap.
	checkXStart := 0
	checkXEnd := w

	// We assume img2's TOP overlaps with img1's BOTTOM.
	// Allow overlap up to almost the full height of the smaller image
	maxH := bounds1.Dy()
	if bounds2.Dy() < maxH {
		maxH = bounds2.Dy()
	}

	for h := MinOverlap; h < maxH; h++ {
		score := overlapMismatch(img1, img2, h, checkXStart, checkXEnd)
		if score < minAvgDiff {
			minAvgDiff = score
			bestOffset = h
		}
	}

	// If no offset matches convincingly (scrolled past a full page, or a frame
	// was captured mid-animation), cutting on the least-bad offset silently
	// drops rows. Append the full page instead: duplicated rows stay visible
	// and recoverable, dropped rows are not.
	if minAvgDiff > maxStitchMismatch {
		log.Printf("Stitch: no confident overlap (best %d px, mismatch %.4f > %.4f), appending full page", bestOffset, minAvgDiff, maxStitchMismatch)
		webapp.AddUILog("拼接告警：未找到可信重叠区（最佳 %dpx，失配率 %.1f%%），本页整页拼接以避免丢行", bestOffset, minAvgDiff*100)
		bestOffset = 0
	}

	fmt.Printf("Detected overlap: %d pixels (mismatch ratio: %.4f)\n", bestOffset, minAvgDiff)

	// Create new image
	newH := bounds1.Dy() + bounds2.Dy() - bestOffset
	newRect := image.Rect(0, 0, w, newH)
	dst := image.NewRGBA(newRect)

	// Draw Img1 fully (0 to H1).
	draw.Draw(dst, bounds1, img1, image.Point{0, 0}, draw.Src)

	// Then we draw Img2 starting from its row 'bestOffset'.
	// The position to draw Img2's (0+bestOffset) row is at H1 (bounds1.Dy())
	r2 := image.Rect(0, bounds1.Dy(), w, newH)
	sp2 := image.Point{0, bestOffset}
	draw.Draw(dst, r2, img2, sp2, draw.Src)

	return dst
}

// overlapMismatch compares img1's bottom 'h' rows with img2's top 'h' rows and
// returns the fraction of sampled pixels that differ noticeably. Counting
// changed pixels instead of averaging raw color deltas keeps sparse text
// differences from being diluted by large areas of matching background. The
// ratio is computed per row and the worst 20% of rows are trimmed away, so a
// localized artifact (a highlighted row, an animated icon) cannot outweigh a
// genuine full-height match.
func overlapMismatch(img1, img2 image.Image, h, xStart, xEnd int) float64 {
	y1Start := img1.Bounds().Dy() - h

	// Step optimization
	step := 1
	if h > 200 {
		step = 2
	}

	rowRatios := make([]float64, 0, h/step+1)
	for y := 0; y < h; y += step {
		bad, n := 0, 0
		for x := xStart; x < xEnd; x += 2 {
			r1, g1, b1, _ := img1.At(x, y1Start+y).RGBA()
			r2, g2, b2, _ := img2.At(x, y).RGBA()

			// RGBA returns 0-0xffff
			if abs(int(r1)-int(r2))+abs(int(g1)-int(g2))+abs(int(b1)-int(b2)) > pixelDiffTol {
				bad++
			}
			n++
		}
		if n > 0 {
			rowRatios = append(rowRatios, float64(bad)/float64(n))
		}
	}
	if len(rowRatios) == 0 {
		return 1e18
	}

	sort.Float64s(rowRatios)
	keep := len(rowRatios) * 8 / 10
	if keep < 1 {
		keep = 1
	}
	sum := 0.0
	for _, v := range rowRatios[:keep] {
		sum += v
	}
	return sum / float64(keep)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func stitchVertical(imagesList []image.Image) image.Image {

	first := imagesList[0]
	b := first.Bounds()
	width := b.Dx()

	totalHeight := 0
	for _, img := range imagesList {
		totalHeight += img.Bounds().Dy()
	}

	longImg := image.NewRGBA(image.Rect(0, 0, width, totalHeight))

	currentY := 0
	for _, img := range imagesList {
		h := img.Bounds().Dy()
		draw.Draw(longImg, image.Rect(0, currentY, width, currentY+h), img, image.Point{0, 0}, draw.Src)
		currentY += h
	}

	return longImg
}

func cropTop(img image.Image, top int) image.Image {
	b := img.Bounds()
	h := b.Dy()
	if top <= 0 || top >= h {
		return img
	}

	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), h-top))
	draw.Draw(dst, dst.Bounds(), img, image.Point{b.Min.X, b.Min.Y + top}, draw.Src)
	return dst
}

func removeGap(img image.Image, c1w, c2w int) image.Image {
	b := img.Bounds()
	h := b.Dy()
	totalW := b.Dx()

	// Validation
	if c1w+c2w > totalW {
		// Should not happen if calibrate is correct, but safe fallback
		return img
	}

	dst := image.NewRGBA(image.Rect(0, 0, c1w+c2w, h))

	// Draw Column 1
	draw.Draw(dst, image.Rect(0, 0, c1w, h), img, b.Min, draw.Src)

	// Draw Column 2
	// Source X for Col2 is at (totalW - c2w) relative to b.Min.X
	srcCol2X := b.Min.X + (totalW - c2w)
	draw.Draw(dst, image.Rect(c1w, 0, c1w+c2w, h), img, image.Point{srcCol2X, b.Min.Y}, draw.Src)

	return dst
}

func sameImage(a, b image.Image) bool {
	ba := a.Bounds()
	bb := b.Bounds()
	if !ba.Eq(bb) {
		return false
	}

	w, h := ba.Dx(), ba.Dy()

	// Sample roughly 100 points
	stepX := w / 10
	if stepX < 1 {
		stepX = 1
	}
	stepY := h / 10
	if stepY < 1 {
		stepY = 1
	}

	diffCount := 0
	totalChecked := 0
	tolerance := uint32(8000) // Allow some color drift

	for y := 0; y < h; y += stepY {
		for x := 0; x < w; x += stepX {
			totalChecked++
			r1, g1, b1, _ := a.At(ba.Min.X+x, ba.Min.Y+y).RGBA()
			r2, g2, b2, _ := b.At(bb.Min.X+x, bb.Min.Y+y).RGBA()

			if diffUint32(r1, r2) > tolerance || diffUint32(g1, g2) > tolerance || diffUint32(b1, b2) > tolerance {
				diffCount++
			}
		}
	}

	// Allow up to 5% of pixels to differ (e.g. blinking cursor, small animations)
	diffRatio := float64(diffCount) / float64(totalChecked)
	isSame := diffRatio < 0.05

	if !isSame {
		// Log only if it's close, to avoid spamming, or always log for debug?
		// fmt.Printf("Diff Ratio: %.2f%%\n", diffRatio*100)
	} else {
		fmt.Printf("Images are similar (Diff: %.2f%%)\n", diffRatio*100)
	}

	return isSame
}

func loadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	return img, nil
}

func findTemplate(src image.Image, tpl image.Image, tol uint32) (int, int, bool) {
	sb := src.Bounds()
	tb := tpl.Bounds()

	sw, sh := sb.Dx(), sb.Dy()
	tw, th := tb.Dx(), tb.Dy()

	if tw > sw || th > sh {
		return 0, 0, false
	}

	samples := buildSamplePoints(tw, th)

	for y := sb.Min.Y; y <= sb.Min.Y+sh-th; y++ {
		for x := sb.Min.X; x <= sb.Min.X+sw-tw; x++ {
			if matchAt(src, tpl, x, y, samples, tb.Min, tol) {
				return x, y, true
			}
		}
	}

	return 0, 0, false
}

func findRightMostTemplate(src image.Image, tpl image.Image, tol uint32) (int, int, bool) {
	sb := src.Bounds()
	tb := tpl.Bounds()

	sw, sh := sb.Dx(), sb.Dy()
	tw, th := tb.Dx(), tb.Dy()

	if tw > sw || th > sh {
		return 0, 0, false
	}

	samples := buildSamplePoints(tw, th)

	maxX := -1
	bestY := -1
	found := false

	for y := sb.Min.Y; y <= sb.Min.Y+sh-th; y++ {
		for x := sb.Min.X; x <= sb.Min.X+sw-tw; x++ {
			if matchAt(src, tpl, x, y, samples, tb.Min, tol) {
				// Keep track of the right-most match
				if x > maxX {
					maxX = x
					bestY = y
					found = true
				}
			}
		}
	}

	return maxX, bestY, found
}

func matchAt(src image.Image, tpl image.Image, x, y int, samples []image.Point, tplMin image.Point, tol uint32) bool {
	for _, p := range samples {
		sx := x + p.X
		sy := y + p.Y
		tx := tplMin.X + p.X
		ty := tplMin.Y + p.Y

		r1, g1, b1, a1 := src.At(sx, sy).RGBA()
		r2, g2, b2, a2 := tpl.At(tx, ty).RGBA()

		if !colorsClose(r1, g1, b1, a1, r2, g2, b2, a2, tol) {
			return false
		}
	}

	return true
}

func buildSamplePoints(w, h int) []image.Point {
	if w <= 0 || h <= 0 {
		return nil
	}

	// For very small images, just check center
	if w < 5 || h < 5 {
		return []image.Point{{w / 2, h / 2}}
	}

	// Use a grid of points, avoiding the extreme edges where resizing artifacts are worst
	// Inset by roughly 10%
	insetX := w / 8
	if insetX < 1 {
		insetX = 1
	}
	insetY := h / 8
	if insetY < 1 {
		insetY = 1
	}

	startX := insetX
	endX := w - insetX - 1
	startY := insetY
	endY := h - insetY - 1

	if startX >= endX {
		startX = 0
		endX = w - 1
	}
	if startY >= endY {
		startY = 0
		endY = h - 1
	}

	var points []image.Point

	// 5x5 grid = 25 points
	steps := 4
	for i := 0; i <= steps; i++ {
		y := startY + (endY-startY)*i/steps
		for j := 0; j <= steps; j++ {
			x := startX + (endX-startX)*j/steps
			points = append(points, image.Point{x, y})
		}
	}

	return points
}

func colorsClose(r1, g1, b1, a1, r2, g2, b2, a2 uint32, tol uint32) bool {
	if diffUint32(r1, r2) > tol {
		return false
	}
	if diffUint32(g1, g2) > tol {
		return false
	}
	if diffUint32(b1, b2) > tol {
		return false
	}
	if diffUint32(a1, a2) > tol {
		return false
	}

	return true
}

func diffUint32(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}

func performOCR(img image.Image, width int) {
	fmt.Println("\n--- Starting OCR on Left Section ---")
	webapp.AddUILog("旧版OCR开始处理拼接长图")

	b := img.Bounds()
	// Crop the left part (0 to width)
	// We add extra padding (e.g. 150px) to ensure we capture the number column on the right,
	// which might be slightly outside the calibrated 'col1Width' (which ends at 'Job' icon).
	cropWidth := width + 150
	if cropWidth > b.Dx() {
		cropWidth = b.Dx()
	}

	leftImg := image.NewRGBA(image.Rect(0, 0, cropWidth, b.Dy()))
	draw.Draw(leftImg, leftImg.Bounds(), img, b.Min, draw.Src)

	// DEBUG: Save the cropped image to disk
	debugFile, _ := os.Create("debug_ocr_input.png")
	png.Encode(debugFile, leftImg)
	debugFile.Close()

	// CRITICAL FIX: splitX should be based on the ORIGINAL col1Width, not the expanded cropWidth.
	// The Name ends around 'width', and Number starts after it.
	// So we can say anything beyond 80% of original width might be number territory?
	// Or use a slightly safer margin.
	splitX := float64(width) * 0.8
	log.Printf("OCR Split Configuration: Original Width=%d, Crop Width=%d, SplitX=%.2f", width, cropWidth, splitX)

	// Update width for next processing steps if needed, but splitX is already set
	width = cropWidth

	// Encode image to memory for sending
	var imgBuf bytes.Buffer
	if err := png.Encode(&imgBuf, leftImg); err != nil {
		log.Printf("OCR: Error encoding image to buffer: %v", err)
		webapp.AddUILog("旧版OCR编码图片失败：%v", err)
		return
	}

	// Create OCR client
	client := ocr.NewOCRClient("http://127.0.0.1:8000/ocr")
	fmt.Println("Sending image to OCR server...")

	// Ensure server is running
	if err := ensureOCRServer(); err != nil {
		log.Printf("OCR: Warning: Could not verify/start OCR server: %v", err)
		webapp.AddUILog("OCR服务检查告警：%v", err)
	}

	response, err := client.Recognize(imgBuf.Bytes())
	if err != nil {
		// The service may have died mid-request; restart and retry once.
		webapp.AddUILog("调用OCR服务失败：%v，正在重启OCR服务后重试...", err)
		if ensureErr := ensureOCRServer(); ensureErr == nil {
			response, err = client.Recognize(imgBuf.Bytes())
		}
	}
	if err != nil {
		log.Printf("OCR: Error calling OCR server: %v", err)
		log.Println("Make sure the python ocr_server.py is running (use start_ocr.bat).")
		webapp.AddUILog("调用OCR服务失败：%v", err)
		return
	}

	fmt.Println("OCR Request successful. Parsing results...")

	if response.Status != "success" {
		log.Printf("OCR Server returned error: %s", response.Message)
		webapp.AddUILog("OCR服务返回失败：%s", response.Message)
		return
	}

	// Process data to extract Name and Number
	// Logic: The OCR returns a list of text blocks with coordinates (box).
	// We assume "Name" is on the left and "Number" is on the right within the column.
	// Or they are just text lines.
	// The user said: "每一列，是由左边的名字和右边的数字组成".
	// Since we cropped only the first column (col1Width), we are looking at Name + Number pairs.
	// They might be on the same line (y-coordinate close) or recognized as separate blocks.

	var blocks []TextBlock
	for _, item := range response.Data {
		// Calculate center Y
		if len(item.Box) < 4 {
			continue
		}
		// Box is usually [[x1,y1], [x2,y2], [x3,y3], [x4,y4]]
		// Center Y = (y1 + y3) / 2
		// Center X = (x1 + x2) / 2
		y1 := item.Box[0][1]
		y3 := item.Box[2][1]
		centerY := (y1 + y3) / 2

		x1 := item.Box[0][0]
		x3 := item.Box[2][0]
		centerX := (x1 + x3) / 2

		// Debug log
		// fmt.Printf("Block: '%s' X:%.1f Y:%.1f SplitX:%.1f\n", item.Text, centerX, centerY, splitX)

		blocks = append(blocks, TextBlock{
			Text:    item.Text,
			Box:     item.Box,
			CenterY: centerY,
			CenterX: centerX,
		})
	}

	// Sort blocks by Y coordinate
	sort.Slice(blocks, func(i, j int) bool {
		return blocks[i].CenterY < blocks[j].CenterY
	})

	// Group blocks into lines
	// If CenterY difference is small (e.g., < 10 pixels), consider them the same line.
	type Row struct {
		Name   string
		Number string
		Y      float64
	}

	var rows []Row

	// Use position-based separation
	// splitX is already calculated above (based on original width)
	// Do NOT recalculate it based on cropWidth!

	// Print slice info
	fmt.Printf("DEBUG: Column Width=%d, CropWidth=%d, Split Line at X=%.1f\n", width, cropWidth, splitX)

	lineThreshold := 10.0 // pixels (Reduced from 35.0 to 10.0 to prevent merging adjacent rows which are ~34px apart)

	currentLineBlocks := []TextBlock{}
	if len(blocks) > 0 {
		currentLineBlocks = append(currentLineBlocks, blocks[0])
	}

	for i := 1; i < len(blocks); i++ {
		prev := currentLineBlocks[0] // use the first one of current line as reference
		curr := blocks[i]

		if absFloat(curr.CenterY-prev.CenterY) < lineThreshold {
			currentLineBlocks = append(currentLineBlocks, curr)
		} else {
			// Process completed line
			rows = append(rows, processLine(currentLineBlocks, splitX))
			// Start new line
			currentLineBlocks = []TextBlock{curr}
		}
	}
	// Process last line
	if len(currentLineBlocks) > 0 {
		rows = append(rows, processLine(currentLineBlocks, splitX))
	}

	// --- Merge Orphaned Rows ---
	var mergedRows []Row
	skipNext := false
	for i := 0; i < len(rows); i++ {
		if skipNext {
			skipNext = false
			continue
		}
		curr := rows[i]

		// Check if current is orphaned Name and next is orphaned Number
		if i < len(rows)-1 {
			next := rows[i+1]
			if curr.Name != "" && curr.Number == "" && next.Name == "" && next.Number != "" {
				// Check vertical distance (allow up to 60px, approx 2-3 lines height just in case)
				dist := absFloat(curr.Y - next.Y)
				if dist < 60.0 {
					curr.Number = next.Number
					mergedRows = append(mergedRows, curr)
					skipNext = true
					fmt.Printf("Merged orphaned rows: '%s' + '%s' (Dist: %.1f)\n", curr.Name, next.Number, dist)
					continue
				}
			}
		}
		mergedRows = append(mergedRows, curr)
	}
	rows = mergedRows
	// ---------------------------

	// Write to CSV
	csvFile, err := os.Create("ocr_result.csv")
	if err != nil {
		log.Printf("OCR: Error creating CSV file: %v", err)
		webapp.AddUILog("写入OCR结果失败：%v", err)
		return
	}
	defer csvFile.Close()

	// Add BOM for Excel UTF-8 compatibility
	csvFile.Write([]byte{0xEF, 0xBB, 0xBF})

	writer := csv.NewWriter(csvFile)
	defer writer.Flush()

	// Header
	writer.Write([]string{"Name", "Number"})

	count := 0
	unnamed := 0
	for _, r := range rows {
		name := strings.TrimSpace(r.Name)
		number := strings.TrimSpace(r.Number)

		if isNoiseRow(name, number) {
			if name != "" || number != "" {
				log.Printf("OCR: dropping noise row: name=%q number=%q", name, number)
			}
			continue
		}

		// A row whose number was read but whose name was not is still a real
		// player (e.g. a symbol-only name OCR cannot decode). Keep it visible
		// under a placeholder instead of silently undercounting.
		// The "(N)" form survives model.CleanName, which strips a bare
		// trailing digit after Han characters as OCR tail noise.
		if name == "" {
			unnamed++
			name = fmt.Sprintf("未识别(%d)", unnamed)
			webapp.AddUILog("OCR：有一行名字未识别，记为 %s（数值 %s），请对照截图核对", name, number)
		}

		writer.Write([]string{name, number})
		count++
	}

	fmt.Printf("OCR processing complete. Extracted %d rows to ocr_result.csv\n", count)
	webapp.AddUILog("旧版OCR处理完成，提取 %d 行", count)
}

func startOCRServer() error {
	// Check if port 8000 is open
	conn, err := net.DialTimeout("tcp", "127.0.0.1:8000", 1*time.Second)
	if err == nil {
		conn.Close()
		webapp.AddUILog("OCR服务已在线")
		return nil // Already running
	}

	fmt.Println("OCR server not running. Starting it...")
	webapp.AddUILog("OCR服务未运行，尝试自动启动")
	// Start the batch file in a new window minimized
	cmd := exec.Command("cmd", "/C", "start", "/min", "start_ocr.bat")
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start OCR server: %v", err)
	}
	// Caller (ensureOCRServer) holds ocrMu.
	ocrLaunchedByUs = true

	// Wait for it to be ready
	fmt.Print("Waiting for OCR server to start...")
	for i := 0; i < 60; i++ { // Wait up to 60 seconds
		time.Sleep(1 * time.Second)
		conn, err = net.DialTimeout("tcp", "127.0.0.1:8000", 1*time.Second)
		if err == nil {
			conn.Close()
			fmt.Println(" Ready!")
			webapp.AddUILog("OCR服务启动成功")
			return nil
		}
		fmt.Print(".")
	}
	fmt.Println()
	webapp.AddUILog("OCR服务启动超时")
	return fmt.Errorf("timed out waiting for OCR server")
}

type TextBlock struct {
	Text    string
	Box     [][]float64
	CenterY float64
	CenterX float64
}

func processLine(blocks []TextBlock, splitX float64) struct {
	Name   string
	Number string
	Y      float64
} {
	// Sort by X
	sort.Slice(blocks, func(i, j int) bool {
		return blocks[i].CenterX < blocks[j].CenterX
	})

	var nameParts []string
	var numberParts []string

	// Strategy 1: Gap Detection
	// If there is a significant horizontal gap, split there.
	splitIndex := -1
	maxGap := 0.0

	for i := 0; i < len(blocks)-1; i++ {
		// Calculate gap between current block and next block
		// Current Block Right Edge (approx max of x values)
		currRight := blocks[i].Box[1][0]
		if blocks[i].Box[2][0] > currRight {
			currRight = blocks[i].Box[2][0]
		}

		// Next Block Left Edge (approx min of x values)
		nextLeft := blocks[i+1].Box[0][0]
		if blocks[i+1].Box[3][0] < nextLeft {
			nextLeft = blocks[i+1].Box[3][0]
		}

		gap := nextLeft - currRight
		if gap > 40.0 { // 40px threshold for column separation
			if gap > maxGap {
				maxGap = gap
				splitIndex = i
			}
		}
	}

	if splitIndex != -1 {
		// We found a split point
		for i, b := range blocks {
			if i <= splitIndex {
				nameParts = append(nameParts, b.Text)
			} else {
				numberParts = append(numberParts, normalizeNumber(b.Text))
			}
		}
	} else {
		// Strategy 2: Fallback to SplitX and Heuristics
		for _, b := range blocks {
			if b.CenterX > splitX {
				// Check if it really looks like a number (digits, dots, commas, dashes)
				// If it contains CJK characters, it's likely part of a long name
				if containsHan(b.Text) {
					nameParts = append(nameParts, b.Text)
				} else {
					// Heuristic: Normalize common OCR errors for numbers
					// e.g. "b" -> "6", "O" -> "0"
					normalized := normalizeNumber(b.Text)
					numberParts = append(numberParts, normalized)
				}
			} else {
				nameParts = append(nameParts, b.Text)
			}
		}
	}

	// Heuristics to fix misclassification
	numRe := regexp.MustCompile(`^[\d,.-]+$`)
	// Match name ending with digits OR common OCR misread chars for digits (b, B, o, O, l, I, S, c, C, T, ], [, ?)
	// 'c' or 'C' often appears as '0' or '6' in some fonts or partial detections

	// Case: Number is empty, but we have content in Name
	if len(numberParts) == 0 && len(nameParts) > 0 {
		// Check the last part of Name
		lastIdx := len(nameParts) - 1
		lastText := nameParts[lastIdx]

		if numRe.MatchString(lastText) {
			// The last block is purely numeric -> Move to Number
			numberParts = append(numberParts, normalizeNumber(lastText))
			nameParts = nameParts[:lastIdx]
		} else {
			// Check for Name + Number merge (e.g., "Name1" or "Name12")
			// But be careful: some names actually end in numbers.
			// Heuristic: If we haven't found a number block for this row, AND the name ends in digits,
			// AND the digits are "1", "7", "3" (common thin digits merged), split it.
			// Or just use strict regex for the number part.

			// Fix for "星月池1" where 1 is noise and actual number is 0 (missing).
			// If we have "Name1" and NO number block, we might split it.
			// But if the number is truly missing, we should probably output "Name", "1".
			// However, user says "星月池i" is actually 0.
			// So "1" or "i" at the end of name might be noise if we expect a number column.

			// Let's rely on the X coordinate separation.
			// If the text is all in the Name column (X < 100), treat it as Name.
			// If the OCR detected "星月池1" as a single block at X=33, it's a Name.
			// If we didn't find a separate number block, then Number is empty.
			// But we want to extract the number if it was merged.
			// "星月池1" -> "星月池", "1"?
			// Only if "1" is clearly a number.

			// Existing logic:
			// if re.MatchString(text) { ... } -> If it's PURE number, it's a number.
			// "星月池1" is NOT pure number. So it's treated as Name.

			// Check if we can split trailing digits
			// Regex to find Name + Number pattern
			reNameNumMerged := regexp.MustCompile(`^([\p{Han}a-zA-Z\.]+[\d])(\d+)$`)

			if groups := reNameNumMerged.FindStringSubmatch(lastText); len(groups) == 3 {
				// Potential split
				// namePart := groups[1]
				// numPart := groups[2]
				// But "Level1" is a valid name. "User1" is valid.
				// "星月池1" -> "星月池", "1".
				// Since we expect a number column, and we didn't find one (implied by this being a single block row),
				// maybe we should assume the number was merged?
				// But wait, "星月池" is X=33. "1" is usually X=160.
				// If they are merged, the box would be wide?
				// "星月池1" box width is 87-33 = 54. Normal name width.
				// So "1" is physically close to "Name".
				// It's likely NOT the column number (which is far away).
				// It's noise OR part of the name.

				// User says "Actual is 0". The 0 is missing.
				// The "1" is noise.
				// If we can't find the 0, we can't invent it.
				// But we can clean the name?
				// If the user says "1" is not part of the name.

				// Let's just strictly enforce that Number must be in the Number column (X > 100).
				// If we have a row with ONLY a Name block (X < 100), and NO Number block,
				// output Name, Empty Number.
				// Currently, "星月池1" is detected as Name. Number is Empty.
				// CSV: "星月池1, "
				// User complains "星月池i, actual is 0".
				// This implies they see "i" or "1" in the name/number?
				// If they see "星月池i" in CSV name column, and empty number.
				// Then they want "星月池" and "0".
				// We missed "0".

				// Strategy:
				// 1. Try to find "0" (We lowered thresholds).
				// 2. Clean up "Name1" noise if it looks suspicious?
				//    If we output "星月池1, ", user is unhappy.
				//    If we output "星月池, ", user is happier (name is correct, number still missing).
				//    Let's clean trailing '1' if it follows Chinese characters?
			}

			// Clean trailing '1', 'i', 'l' if they follow Chinese characters and we don't have a number
			// This is a heuristic for this specific game/font issue.
			reNoise := regexp.MustCompile(`([\p{Han}]+)[1ilI]$`)
			if groups := reNoise.FindStringSubmatch(lastText); len(groups) == 2 {
				// Replace with just the name part
				// fmt.Printf("Cleaning noise from name: %s -> %s\n", text, groups[1])
				nameParts[lastIdx] = groups[1]
			}
		}
	}

	return struct {
		Name   string
		Number string
		Y      float64
	}{
		Name:   strings.Join(nameParts, ""),
		Number: strings.Join(numberParts, ""),
		Y:      blocks[0].CenterY,
	}
}

var (
	pureDigitsRe = regexp.MustCompile(`^\d+$`)
	purePunctRe  = regexp.MustCompile(`^[_\-\.、，。；！？\s®]+$`)
)

// isNoiseRow reports whether an OCR row should be discarded as noise.
//
// A row that has a recognized number is always kept (except timestamp lines):
// the number column only exists on real table rows, and players named with
// pure digits ("198888802"), a leading year ("1992ヽヽ" read as "1992") or
// symbols only ("___彡、〇百" read as underscores) are real people — dropping
// them silently undercounts. The name-shape noise filters only apply to rows
// that have no number, which is where watermark fragments and stray marks
// show up.
func isNoiseRow(name, number string) bool {
	if name == "" && number == "" {
		return true
	}

	// Timestamp header line (e.g. "2026-02-11" / "2026-07-09 22:56:22")
	if (strings.Contains(name, "202") && strings.Count(name, "-") >= 2) ||
		(strings.Contains(number, "202") && strings.Count(number, "-") >= 2) {
		return true
	}

	if number != "" {
		return false
	}

	// If name is purely digits, it's noise
	if pureDigitsRe.MatchString(name) {
		return true
	}
	// Single character (letter, digit, punctuation, or common OCR noise like '电', '点', '、')
	if utf8.RuneCountInString(name) <= 1 {
		return true
	}
	// Purely non-alphanumeric/non-Chinese characters (e.g. "--", "- -", "._", "®")
	if purePunctRe.MatchString(name) {
		return true
	}

	return false
}

func absFloat(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func addHeaderAndStretch(img image.Image) (image.Image, error) {
	// 1. Load Font
	fontBytes, err := os.ReadFile("C:\\Windows\\Fonts\\simhei.ttf")
	if err != nil {
		return nil, fmt.Errorf("failed to read font: %v", err)
	}
	f, err := truetype.Parse(fontBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to parse font: %v", err)
	}

	// 2. Calculate dimensions
	bounds := img.Bounds()
	originalW := bounds.Dx()
	originalH := bounds.Dy()

	// Stretch original image height by 1.1x
	stretchScale := 1.1
	stretchedH := int(float64(originalH) * stretchScale)

	headerH := 40
	totalH := stretchedH + headerH

	// 3. Create new image
	dst := image.NewRGBA(image.Rect(0, 0, originalW, totalH))

	// 4. Fill header with white
	draw.Draw(dst, image.Rect(0, 0, originalW, headerH), image.NewUniform(color.White), image.Point{}, draw.Src)

	// 5. Draw stretched original image below header
	dstRect := image.Rect(0, headerH, originalW, totalH)
	xdraw.ApproxBiLinear.Scale(dst, dstRect, img, bounds, xdraw.Over, nil)

	// 6. Draw Text
	c := freetype.NewContext()
	c.SetDPI(72)
	c.SetFont(f)
	fontSize := 16.0
	c.SetFontSize(fontSize)
	c.SetClip(dst.Bounds())
	c.SetDst(dst)
	c.SetSrc(image.NewUniform(color.Black))

	currentTime := time.Now().Format("2006-01-02 15:04:05")
	text := currentTime

	// Approx width calculation for centering
	// 19 ASCII chars
	textWidth := 19.0 * (fontSize / 2.0)

	textX := int((float64(originalW) - textWidth) / 2.0)
	if textX < 10 {
		textX = 10
	}

	// Y position: vertically centered in header
	textY := int(float64(headerH)/2.0 + fontSize/2.0 - 5)

	pt := freetype.Pt(textX, textY)
	_, err = c.DrawString(text, pt)
	if err != nil {
		return nil, err
	}

	return dst, nil
}
