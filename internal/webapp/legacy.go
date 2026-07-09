package webapp

import "sync"

type LegacyRow struct {
	Name   string
	Number string
}

type LegacyCaptureResult struct {
	ScreenshotPath string
	Rows           []LegacyRow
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
