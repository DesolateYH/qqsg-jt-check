package webapp

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"

	"qqsg-jt-check/internal/model"

	"github.com/vcaesar/screenshot"
)

type ScreenshotService struct {
	dir string
}

func NewScreenshotService(dir string) *ScreenshotService {
	return &ScreenshotService{dir: dir}
}

func (s *ScreenshotService) Capture() (image.Image, string, []byte, error) {
	img, err := screenshot.CaptureDisplay(0)
	if err != nil {
		return nil, "", nil, err
	}

	var buf []byte
	temp := filepath.Join(s.dir, "tmp_"+time.Now().Format("20060102150405")+".png")
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return nil, "", nil, err
	}

	f, err := os.Create(temp)
	if err != nil {
		return nil, "", nil, err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return nil, "", nil, err
	}
	if err := f.Close(); err != nil {
		return nil, "", nil, err
	}

	buf, err = os.ReadFile(temp)
	if err != nil {
		return nil, "", nil, err
	}

	finalPath := filepath.Join(s.dir, time.Now().Format("20060102")+"_"+model.NewID()+".png")
	if err := os.Rename(temp, finalPath); err != nil {
		return nil, "", nil, err
	}

	return img, finalPath, buf, nil
}
