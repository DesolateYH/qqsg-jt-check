package webapp

import (
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
	"time"
)

const maxUILogs = 400

var (
	uiLogMu sync.RWMutex
	uiLogs  []string
)

type uiLogWriter struct{}

func (uiLogWriter) Write(p []byte) (int, error) {
	text := strings.TrimSpace(string(p))
	if text == "" {
		return len(p), nil
	}
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		AddUILog("%s", line)
	}
	return len(p), nil
}

func HookStdLogger() {
	log.SetOutput(io.MultiWriter(os.Stdout, uiLogWriter{}))
}

func AddUILog(format string, args ...interface{}) {
	msg := strings.TrimSpace(fmt.Sprintf(format, args...))
	if msg == "" {
		return
	}
	line := time.Now().Format("15:04:05") + " " + msg
	uiLogMu.Lock()
	uiLogs = append(uiLogs, line)
	if len(uiLogs) > maxUILogs {
		uiLogs = append([]string(nil), uiLogs[len(uiLogs)-maxUILogs:]...)
	}
	uiLogMu.Unlock()
}

func GetUILogs(limit int) []string {
	uiLogMu.RLock()
	defer uiLogMu.RUnlock()
	if limit <= 0 || limit > len(uiLogs) {
		limit = len(uiLogs)
	}
	start := len(uiLogs) - limit
	out := make([]string, 0, limit)
	out = append(out, uiLogs[start:]...)
	return out
}
