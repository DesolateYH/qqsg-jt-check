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
)

type OCRService struct {
	lang string
}

func NewOCRService(lang string) *OCRService {
	if strings.TrimSpace(lang) == "" {
		lang = "chi_sim+eng"
	}
	return &OCRService{lang: lang}
}

func (s *OCRService) Recognize(img image.Image) (OCRResult, error) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return OCRResult{}, err
	}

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
	}, nil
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
