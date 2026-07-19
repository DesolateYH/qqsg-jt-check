package webapp

import (
	"image"
	"sync"
)

type LegacyCaptureResult struct {
	// ScreenshotPath is the full stitched long image saved to disk; it becomes
	// the record's associated screenshot path.
	ScreenshotPath string
	// Image is the acquisition layer's output — already preprocessed (scroll
	// stitched + cropped to the first column) and ready for recognition. Which
	// engine recognizes it is decided by the dropdown, independent of how it
	// was acquired.
	Image image.Image
}

type LegacyCaptureFunc func() (LegacyCaptureResult, error)

var (
	legacyCaptureFn   LegacyCaptureFunc
	legacyCaptureLock sync.RWMutex
)

func SetLegacyCaptureFunc(fn LegacyCaptureFunc) {
	legacyCaptureLock.Lock()
	legacyCaptureFn = fn
	legacyCaptureLock.Unlock()
}

func getLegacyCaptureFunc() LegacyCaptureFunc {
	legacyCaptureLock.RLock()
	defer legacyCaptureLock.RUnlock()
	return legacyCaptureFn
}

var (
	ensureOCRFn   func() error
	ensureOCRLock sync.RWMutex
)

// SetEnsureOCRFunc registers a callback that (re)starts the Python OCR
// service and blocks until it is reachable. OCRService uses it to retry a
// failed request once before falling back to local Tesseract.
func SetEnsureOCRFunc(fn func() error) {
	ensureOCRLock.Lock()
	ensureOCRFn = fn
	ensureOCRLock.Unlock()
}

func getEnsureOCRFunc() func() error {
	ensureOCRLock.RLock()
	defer ensureOCRLock.RUnlock()
	return ensureOCRFn
}
