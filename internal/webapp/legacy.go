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
