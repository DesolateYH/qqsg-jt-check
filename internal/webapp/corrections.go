package webapp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// correction is one human edit to a record, appended to corrections.jsonl: a
// before→after for a single field. It is a sidecar next to records.json and
// can be deleted wholesale without affecting the main pipeline.
type correction struct {
	TS          time.Time `json:"ts"`
	BatchID     string    `json:"batch_id"`
	RecordID    string    `json:"record_id"`
	Field       string    `json:"field"`
	Before      string    `json:"before"`
	After       string    `json:"after"`
	Source      string    `json:"source"`
	RawName     string    `json:"raw_name,omitempty"`
	AutoApplied bool      `json:"auto_applied"`
}

// correctionsMu serializes appends to corrections.jsonl across goroutines.
var correctionsMu sync.Mutex

// correctionsFilePath returns the append-only correction journal that sits
// beside records.json.
func correctionsFilePath(dataPath string) string {
	return filepath.Join(filepath.Dir(dataPath), "corrections.jsonl")
}

// appendCorrection appends one correction as a JSON line. Errors are returned
// for the caller to log and ignore: the journal is best-effort and must never
// fail the request it is recording.
func appendCorrection(dataPath string, c correction) error {
	path := correctionsFilePath(dataPath)
	correctionsMu.Lock()
	defer correctionsMu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// captureRawName returns the engine's original (pre-cleaning) name for one
// record from its capture sidecar. Returns "" when the sidecar or row is
// missing; the caller treats an empty raw name as "no evidence".
func captureRawName(dataPath, batchID, recordID string) string {
	if batchID == "" || recordID == "" {
		return ""
	}
	cf, err := readCapture(captureFilePath(dataPath, batchID))
	if err != nil {
		return ""
	}
	for i := range cf.Rows {
		if cf.Rows[i].RecordID == recordID {
			return cf.Rows[i].RawName
		}
	}
	return ""
}
