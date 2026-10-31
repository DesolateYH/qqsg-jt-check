package webapp

import (
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestOCRAccuracy runs the full OCR pipeline against ground-truth CSVs placed
// in tests/ocr_truth/. Fixtures are located via the truth manifest when one is
// present (each entry names its CSV and bundled screenshot); otherwise the
// legacy layout is used, where each YYYYMMDD.csv pairs with a YYYYMMDD.png at
// the repo root. The test reports four rates via t.Logf:
//
//	name_exact_rate        — name strings equal
//	name_normalized_rate   — names equal after model.NormalizeName
//	count_exact_rate       — count strings equal
//	row_recall             — fraction of truth rows found in OCR output
//
// It skips (never fails) when the Python OCR service is unreachable, when
// there are no fixtures, or when a fixture's screenshot is missing.
// Treat it as a measurement tool, not an assertion: run it before and after
// each pipeline change to track deltas.
func TestOCRAccuracy(t *testing.T) {
	repoRoot, err := findRepoRoot()
	if err != nil {
		t.Skipf("cannot locate repo root: %v", err)
	}
	truthDir := filepath.Join(repoRoot, "tests", "ocr_truth")
	fixtures := loadFixtures(truthDir, repoRoot)
	if !ocrServiceReachable() {
		t.Skip("Python OCR service not reachable on 127.0.0.1:8000 — skipping baseline")
	}

	ocr := NewOCRService("chi_sim+eng")
	fixturesRun := 0
	for _, fx := range fixtures {
		if fx.Image == "" {
			t.Logf("skip %s: no screenshot for fixture", fx.Base)
			continue
		}
		if _, err := os.Stat(fx.Image); err != nil {
			t.Logf("skip %s: screenshot %s missing", fx.Base, fx.Image)
			continue
		}
		truth, err := loadTruthCSV(fx.CSV)
		if err != nil {
			t.Logf("skip %s: %v", fx.Base, err)
			continue
		}
		f, err := os.Open(fx.Image)
		if err != nil {
			t.Logf("skip %s: %v", fx.Image, err)
			continue
		}
		img, _, err := image.Decode(f)
		_ = f.Close()
		if err != nil {
			t.Logf("skip %s: decode error %v", fx.Image, err)
			continue
		}
		result, err := ocr.Recognize(img)
		if err != nil {
			t.Logf("ocr failed for %s: %v", fx.Image, err)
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
			fx.Base, len(records), len(truth),
			metrics.nameExactRate, metrics.nameNormRate, metrics.countExactRate, metrics.rowRecall)
		fixturesRun++
	}
	if fixturesRun == 0 {
		t.Skip("no fixtures with matching screenshots — add tests/ocr_truth/YYYYMMDD.csv and YYYYMMDD.png at repo root")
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
