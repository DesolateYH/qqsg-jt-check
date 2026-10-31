package webapp

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// verifiedFilePath returns the sidecar ledger of batches the operator has
// explicitly marked as reviewed.
func verifiedFilePath(dataPath string) string {
	return filepath.Join(filepath.Dir(dataPath), "batch_verified.json")
}

// loadVerifiedBatches reads the verified-batch ledger. A missing file yields an
// empty list and no error.
func loadVerifiedBatches(dataPath string) ([]string, error) {
	b, err := os.ReadFile(verifiedFilePath(dataPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return nil, nil
	}
	var out []string
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// markBatchVerified appends batchID to the verified ledger. It is idempotent:
// an already-present batch ID is not appended twice.
func markBatchVerified(dataPath, batchID string) error {
	verified, err := loadVerifiedBatches(dataPath)
	if err != nil {
		return err
	}
	for _, b := range verified {
		if b == batchID {
			return nil
		}
	}
	verified = append(verified, batchID)
	b, err := json.MarshalIndent(verified, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(verifiedFilePath(dataPath)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(verifiedFilePath(dataPath), b, 0o644)
}

// handleVerifyBatch turns "this batch is reviewed" into ground truth: a truth
// CSV, a copy of the capture-time screenshot, and a manifest entry. All writes
// are best-effort — IO errors are logged and never fail the response.
func (a *App) handleVerifyBatch(c *gin.Context) {
	var req struct {
		BatchID string `json:"batch_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, 4001, "请求参数错误")
		return
	}
	batchID := strings.TrimSpace(req.BatchID)
	if batchID == "" {
		fail(c, http.StatusBadRequest, 4002, "批次号不能为空")
		return
	}
	recs := a.store.RecordsByBatchID(batchID)
	if len(recs) == 0 {
		fail(c, http.StatusBadRequest, 4003, "该批次无记录")
		return
	}

	if err := markBatchVerified(a.dataPath, batchID); err != nil {
		log.Printf("mark batch verified failed: %v", err)
	}
	verified, _ := loadVerifiedBatches(a.dataPath)
	day := batchID
	if len(batchID) >= 9 {
		day = batchID[:8]
	}
	countSameDay := 0
	for _, b := range verified {
		if strings.HasPrefix(b, day) {
			countSameDay++
		}
	}
	name := truthCSVName(batchID, countSameDay)

	root := filepath.Dir(filepath.Dir(a.dataPath))
	td := truthDir(root)

	// Truth rows use the welfare number (Record.OCRText), never Record.Count.
	rows := make([]truthRow, 0, len(recs))
	for _, rec := range recs {
		rows = append(rows, truthRow{Name: rec.Name, Count: rec.OCRText})
	}
	if err := writeTruthCSV(filepath.Join(td, name), rows); err != nil {
		log.Printf("write truth csv failed: %v", err)
	}

	assetRel := ""
	if src := captureAssetPath(a.dataPath, batchID); fileExists(src) {
		dst := filepath.Join(td, "assets", batchID+".png")
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			log.Printf("create truth asset dir failed: %v", err)
		} else if data, err := os.ReadFile(src); err != nil {
			log.Printf("read capture asset failed: %v", err)
		} else if err := os.WriteFile(dst, data, 0o644); err != nil {
			log.Printf("write truth asset failed: %v", err)
		} else {
			assetRel = filepath.ToSlash(filepath.Join("assets", batchID+".png"))
		}
	}

	m, _, err := loadManifest(td)
	if err != nil {
		log.Printf("load truth manifest failed: %v", err)
	}
	entry := truthManifestEntry{
		Name:    strings.TrimSuffix(name, ".csv"),
		Image:   assetRel,
		BatchID: batchID,
		Source:  "verified",
	}
	replaced := false
	for i := range m.Entries {
		if m.Entries[i].BatchID == batchID {
			m.Entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		m.Entries = append(m.Entries, entry)
	}
	if err := saveManifest(td, m); err != nil {
		log.Printf("save truth manifest failed: %v", err)
	}

	AddUILog("已核对批次 %s，产出真值 %s（%d 行）", batchID, name, len(recs))
	ok(c, gin.H{"batch": batchID, "rows": len(recs), "truth_csv": name})
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
