package webapp

import (
	"encoding/csv"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"qqsg-jt-check/internal/model"
)

// TestOCRAccuracy runs the full OCR pipeline against ground-truth CSVs placed
// in tests/ocr_truth/. For each YYYYMMDD.csv, there must be a matching
// YYYYMMDD.png at the repo root. The test reports four rates via t.Logf:
//
//	name_exact_rate        — name strings equal
//	name_normalized_rate   — names equal after model.NormalizeName
//	count_exact_rate       — count strings equal
//	row_recall             — fraction of truth rows found in OCR output
//
// It skips (never fails) when the Python OCR service is unreachable, when
// there are no fixture CSVs, or when the matching screenshot is missing.
// Treat it as a measurement tool, not an assertion: run it before and after
// each pipeline change to track deltas.
func TestOCRAccuracy(t *testing.T) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		t.Skipf("cannot locate repo root: %v", err)
	}
	truthDir := filepath.Join(repoRoot, "tests", "ocr_truth")
	truthEntries, err := os.ReadDir(truthDir)
	if err != nil {
		t.Skipf("no truth dir at %s: %v", truthDir, err)
	}
	if !ocrServiceReachable() {
		t.Skip("Python OCR service not reachable on 127.0.0.1:8000 — skipping baseline")
	}

	ocr := NewOCRService("chi_sim+eng")
	fixturesRun := 0
	for _, entry := range truthEntries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".csv") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".csv")
		imgPath := filepath.Join(repoRoot, base+".png")
		if _, err := os.Stat(imgPath); err != nil {
			t.Logf("skip %s: screenshot %s missing", entry.Name(), imgPath)
			continue
		}
		truth, err := loadTruthCSV(filepath.Join(truthDir, entry.Name()))
		if err != nil {
			t.Logf("skip %s: %v", entry.Name(), err)
			continue
		}
		f, err := os.Open(imgPath)
		if err != nil {
			t.Logf("skip %s: %v", imgPath, err)
			continue
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Logf("skip %s: decode error %v", imgPath, err)
			continue
		}
		result, err := ocr.Recognize(img)
		if err != nil {
			t.Logf("ocr failed for %s: %v", imgPath, err)
			continue
		}
		var records []ParsedRecord
		if len(result.Items) > 0 {
			records = ParseOCRRecordsWithBoxes(result.Items)
		}
		if len(records) == 0 {
			records = ParseOCRRecords(result.OCRText)
		}

		metrics := scoreAgainstTruth(records, truth)
		t.Logf("%-16s rows=%d truth=%d name_exact=%.3f name_norm=%.3f count_exact=%.3f row_recall=%.3f",
			base, len(records), len(truth),
			metrics.nameExactRate, metrics.nameNormRate, metrics.countExactRate, metrics.rowRecall)
		fixturesRun++
	}
	if fixturesRun == 0 {
		t.Skip("no fixtures with matching screenshots — add tests/ocr_truth/YYYYMMDD.csv and YYYYMMDD.png at repo root")
	}
}

type truthRow struct {
	Name  string
	Count string
}

type accuracyMetrics struct {
	nameExactRate, nameNormRate, countExactRate, rowRecall float64
}

func loadTruthCSV(path string) ([]truthRow, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	reader := csv.NewReader(f)
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	out := make([]truthRow, 0, len(rows))
	for i, row := range rows {
		if len(row) < 2 {
			continue
		}
		name := strings.TrimSpace(row[0])
		count := strings.TrimSpace(row[1])
		if i == 0 && strings.EqualFold(name, "name") && strings.EqualFold(count, "count") {
			continue // header
		}
		if name == "" {
			continue
		}
		out = append(out, truthRow{Name: name, Count: count})
	}
	return out, nil
}

func scoreAgainstTruth(got []ParsedRecord, want []truthRow) accuracyMetrics {
	if len(want) == 0 {
		return accuracyMetrics{}
	}
	// Build a map from normalized name → truth row to allow order-insensitive matching.
	wantByNorm := make(map[string]truthRow, len(want))
	for _, w := range want {
		wantByNorm[model.NormalizeName(w.Name)] = w
	}

	var nameExact, nameNorm, countExact, recalled int
	matched := make(map[string]struct{}, len(want))
	for _, g := range got {
		norm := model.NormalizeName(g.Name)
		w, ok := wantByNorm[norm]
		if !ok {
			continue
		}
		// Normalized-name match counts toward nameNorm regardless of exact match.
		nameNorm++
		if g.Name == w.Name {
			nameExact++
		}
		if g.Count == w.Count {
			countExact++
		}
		matched[norm] = struct{}{}
	}
	recalled = len(matched)

	total := float64(len(want))
	return accuracyMetrics{
		nameExactRate:  float64(nameExact) / total,
		nameNormRate:   float64(nameNorm) / total,
		countExactRate: float64(countExact) / total,
		rowRecall:      float64(recalled) / total,
	}
}

func findRepoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func ocrServiceReachable() bool {
	conn, err := net.Dial("tcp", "127.0.0.1:8000")
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
