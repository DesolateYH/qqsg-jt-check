package webapp

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"

	"qqsg-jt-check/internal/ocr"
)

// Engine identifiers recorded on OCRResult.Engine and used by the
// /api/ocr/engine switch. Tesseract is label-only (not user-selectable).
const (
	enginePaddle    = "paddle"
	engineTencent   = "tencent"
	engineTesseract = "tesseract"
)

// tencentRecognizer is satisfied by *ocr.TencentClient; tests inject a fake.
type tencentRecognizer interface {
	Recognize(imgData []byte) (*ocr.OCRResponse, error)
}

type OCRService struct {
	lang   string
	client *ocr.OCRClient

	engineMu sync.RWMutex
	engine   string // enginePaddle (default) or engineTencent

	// tencent is nil when TENCENT_SECRET_ID/KEY are not configured.
	tencent tencentRecognizer
}

// Engine returns the currently selected engine, defaulting to paddle.
func (s *OCRService) Engine() string {
	s.engineMu.RLock()
	defer s.engineMu.RUnlock()
	if s.engine == "" {
		return enginePaddle
	}
	return s.engine
}

// TencentAvailable reports whether Tencent credentials were configured.
func (s *OCRService) TencentAvailable() bool {
	return s.tencent != nil
}

// SetEngine switches the active engine. Selecting tencent without
// credentials is rejected so the UI can surface the reason.
func (s *OCRService) SetEngine(engine string) error {
	switch engine {
	case enginePaddle:
	case engineTencent:
		if s.tencent == nil {
			return fmt.Errorf("未配置腾讯云凭证（需设置 TENCENT_SECRET_ID / TENCENT_SECRET_KEY）")
		}
	default:
		return fmt.Errorf("未知引擎：%s", engine)
	}
	s.engineMu.Lock()
	s.engine = engine
	s.engineMu.Unlock()
	return nil
}

func NewOCRService(lang string) *OCRService {
	if strings.TrimSpace(lang) == "" {
		lang = "chi_sim+eng"
	}
	s := &OCRService{
		lang:   lang,
		client: ocr.NewOCRClient("http://127.0.0.1:8000/ocr"),
		engine: enginePaddle,
	}
	secretID := strings.TrimSpace(os.Getenv("TENCENT_SECRET_ID"))
	secretKey := strings.TrimSpace(os.Getenv("TENCENT_SECRET_KEY"))
	if secretID != "" && secretKey != "" {
		region := strings.TrimSpace(os.Getenv("TENCENT_OCR_REGION"))
		tc, err := ocr.NewTencentClient(secretID, secretKey, region)
		if err != nil {
			AddUILog("腾讯云OCR客户端初始化失败：%v", err)
		} else {
			s.tencent = tc
		}
	}
	if eng := strings.TrimSpace(os.Getenv("OCR_ENGINE")); eng == engineTencent {
		if s.tencent != nil {
			s.engine = engineTencent
		} else {
			AddUILog("OCR_ENGINE=tencent 但未配置腾讯云凭证，已降级为本地引擎")
		}
	}
	return s
}

func (s *OCRService) Recognize(img image.Image) (OCRResult, error) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return OCRResult{}, fmt.Errorf("failed to encode image: %w", err)
	}

	if s.Engine() == engineTencent && s.tencent != nil {
		resp, err := s.tencent.Recognize(b.Bytes())
		if err == nil {
			return resultFromResponse(resp, engineTencent), nil
		}
		AddUILog("腾讯云OCR识别失败：%v，回退本地识别", err)
	}

	// Try Python OCR service first
	resp, err := s.client.Recognize(b.Bytes())
	if err != nil {
		// The service may have died mid-request (e.g. another exiting app
		// instance cleaned up port 8000). Restart it and retry once before
		// abandoning the far more accurate Python path.
		if ensure := getEnsureOCRFunc(); ensure != nil {
			AddUILog("Python OCR 请求失败：%v，正在重启OCR服务后重试...", err)
			if ensureErr := ensure(); ensureErr == nil {
				resp, err = s.client.Recognize(b.Bytes())
			} else {
				AddUILog("OCR服务重启失败：%v", ensureErr)
			}
		}
	}
	if err == nil {
		return resultFromResponse(resp, enginePaddle), nil
	}

	// Log the error to help debugging, but don't stop execution
	fmt.Printf("Python OCR service failed: %v\n", err)
	AddUILog("Python OCR 服务连接失败: %v，尝试使用本地 Tesseract...", err)

	tempFile, err := os.CreateTemp("", "ocr-*.png")
	if err != nil {
		return OCRResult{}, err
	}
	defer os.Remove(tempFile.Name())

	if _, err := tempFile.Write(b.Bytes()); err != nil {
		_ = tempFile.Close()
		return OCRResult{}, err
	}
	if err := tempFile.Close(); err != nil {
		return OCRResult{}, err
	}

	cmd := exec.Command("tesseract", tempFile.Name(), "stdout", "-l", s.lang)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return OCRResult{}, fmt.Errorf("tesseract执行失败: %w, output: %s", err, string(out))
	}
	text := string(out)
	lowerText := strings.ToLower(text)
	if strings.Contains(lowerText, "error opening data file") || strings.Contains(lowerText, "failed loading language") {
		return OCRResult{}, fmt.Errorf("tesseract语言包异常: %s", text)
	}
	text = normalizeText(text)
	return OCRResult{
		Name:    extractName(text),
		OCRText: text,
		Engine:  engineTesseract,
	}, nil
}

// resultFromResponse converts a service response (Python or Tencent, same
// shape) into an OCRResult labeled with the producing engine.
func resultFromResponse(resp *ocr.OCRResponse, engine string) OCRResult {
	texts := make([]string, 0, len(resp.Data))
	items := make([]OCRItem, 0, len(resp.Data))
	for _, it := range resp.Data {
		texts = append(texts, it.Text)
		items = append(items, OCRItem{
			Text:       it.Text,
			Confidence: it.Confidence,
			Box:        it.Box,
		})
	}
	text := normalizeText(strings.Join(texts, "\n"))
	return OCRResult{
		Name:    extractName(text),
		OCRText: text,
		Items:   items,
		Engine:  engine,
	}
}

// RecognizeDigitsCrop crops img to the axis-aligned bounding box of the given
// polygon and asks the Python service to re-identify digits with a whitelist.
// Returns the recognized string and its confidence; falls back to ("", 0, err)
// when the service is unreachable. The caller is expected to only invoke this
// for boxes whose primary-pass confidence is already suspect.
func (s *OCRService) RecognizeDigitsCrop(img image.Image, box [][]float64) (string, float64, error) {
	if s.client == nil {
		return "", 0, fmt.Errorf("python OCR client not configured")
	}
	rect, ok := polyBoundingRect(box, img.Bounds())
	if !ok {
		return "", 0, fmt.Errorf("invalid bounding box")
	}
	sub, ok := img.(interface {
		SubImage(r image.Rectangle) image.Image
	})
	if !ok {
		return "", 0, fmt.Errorf("image does not support SubImage")
	}
	crop := sub.SubImage(rect)
	var b bytes.Buffer
	if err := png.Encode(&b, crop); err != nil {
		return "", 0, fmt.Errorf("encode crop: %w", err)
	}
	resp, err := s.client.RecognizeDigits(b.Bytes())
	if err != nil {
		return "", 0, err
	}
	if resp == nil || len(resp.Data) == 0 {
		return "", 0, nil
	}
	best := resp.Data[0]
	return best.Text, best.Confidence, nil
}

func polyBoundingRect(box [][]float64, bounds image.Rectangle) (image.Rectangle, bool) {
	if len(box) < 2 {
		return image.Rectangle{}, false
	}
	minX, minY := 1e18, 1e18
	maxX, maxY := -1e18, -1e18
	seen := false
	for _, pt := range box {
		if len(pt) < 2 {
			continue
		}
		x, y := pt[0], pt[1]
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
		seen = true
	}
	if !seen {
		return image.Rectangle{}, false
	}
	// Pad a couple of pixels so we don't cut glyph edges.
	pad := 2
	rect := image.Rect(int(minX)-pad, int(minY)-pad, int(maxX)+pad+1, int(maxY)+pad+1)
	rect = rect.Intersect(bounds)
	if rect.Dx() <= 0 || rect.Dy() <= 0 {
		return image.Rectangle{}, false
	}
	return rect, true
}

func normalizeText(in string) string {
	lines := strings.Split(in, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		cleaned = append(cleaned, line)
	}
	return strings.Join(cleaned, "\n")
}

func extractName(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 {
		return "unknown"
	}

	nameRegex := regexp.MustCompile(`[\p{Han}A-Za-z0-9_]{2,}`)
	for _, line := range lines {
		matches := nameRegex.FindAllString(line, -1)
		if len(matches) > 0 {
			return matches[0]
		}
	}
	return "unknown"
}
