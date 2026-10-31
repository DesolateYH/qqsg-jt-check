package webapp

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"time"
)

// rosterSnapshot is the roster state at capture time: the names that existed
// and the alias table, so an offline replay can reconstruct what the online
// recognizer saw without touching the live store.
type rosterSnapshot struct {
	Names   []string             `json:"names"`
	Aliases map[string]NameAlias `json:"aliases"`
}

// captureRow is the per-row evidence trail: what the engine read (raw), what
// cleaning left, and what was finally stored. Welfare* carry the 福利
// number (ParsedRecord.Count, a string), never Record.Count.
type captureRow struct {
	RecordID        string      `json:"record_id"`
	RowIndex        int         `json:"row_index"`
	RawName         string      `json:"raw_name"`
	CleanName       string      `json:"clean_name"`
	FinalName       string      `json:"final_name"`
	WelfareRaw      string      `json:"welfare_raw"`
	WelfareFinal    string      `json:"welfare_final"`
	NameConf        float64     `json:"name_conf"`
	WelfareConf     float64     `json:"welfare_conf"`
	NameBox         [][]float64 `json:"name_box,omitempty"`
	WelfareBox      [][]float64 `json:"welfare_box,omitempty"`
	NameInferred    bool        `json:"name_inferred"`
	WelfareInferred bool        `json:"welfare_inferred"`
}

// captureFile is one capture run's sidecar evidence, written next to the
// screenshot asset it describes. Delete data/ocr_capture/ wholesale and the
// recognition pipeline is unaffected.
type captureFile struct {
	BatchID        string         `json:"batch_id"`
	Engine         string         `json:"engine"`
	TS             time.Time      `json:"ts"`
	ScreenshotPath string         `json:"screenshot_path"`
	ImagePath      string         `json:"image_path,omitempty"`
	RosterSnapshot rosterSnapshot `json:"roster_snapshot"`
	RawItems       []OCRItem      `json:"raw_items"`
	Rows           []captureRow   `json:"rows"`
}

// captureDir returns the sidecar directory that sits beside records.json.
func captureDir(dataPath string) string {
	return filepath.Join(filepath.Dir(dataPath), "ocr_capture")
}

// captureFilePath returns the JSONL evidence file for one capture run.
func captureFilePath(dataPath, batchID string) string {
	return filepath.Join(captureDir(dataPath), batchID+".jsonl")
}

// captureAssetPath returns the PNG asset (the capture-time screenshot) for one
// capture run.
func captureAssetPath(dataPath, batchID string) string {
	return filepath.Join(captureDir(dataPath), "assets", batchID+".png")
}

// writeCapture writes one capture run's evidence file and its screenshot asset.
// Every error is returned for the caller to log and ignore — capture is
// best-effort and must never fail the recognition hot path.
func writeCapture(dataPath string, cf captureFile, img image.Image) error {
	if cf.ImagePath == "" {
		cf.ImagePath = filepath.Join("assets", cf.BatchID+".png")
	}
	if err := os.MkdirAll(captureDir(dataPath), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(cf)
	if err != nil {
		return err
	}
	if err := os.WriteFile(captureFilePath(dataPath, cf.BatchID), append(b, '\n'), 0o644); err != nil {
		return err
	}
	if img == nil {
		return nil
	}
	asset := captureAssetPath(dataPath, cf.BatchID)
	if err := os.MkdirAll(filepath.Dir(asset), 0o755); err != nil {
		return err
	}
	f, err := os.Create(asset)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// readCapture loads one capture run's evidence file. The trailing newline
// writeCapture appends is tolerated by json.Unmarshal.
func readCapture(path string) (captureFile, error) {
	var cf captureFile
	b, err := os.ReadFile(path)
	if err != nil {
		return cf, err
	}
	if err := json.Unmarshal(b, &cf); err != nil {
		return cf, err
	}
	return cf, nil
}
