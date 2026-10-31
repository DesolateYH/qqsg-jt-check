package webapp

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"qqsg-jt-check/internal/model"
)

// truthRow is one ground-truth entry: a name and its 福利 number (welfare,
// i.e. Record.OCRText), never Record.Count.
type truthRow struct {
	Name  string
	Count string
}

type accuracyMetrics struct {
	nameExactRate, nameNormRate, countExactRate, rowRecall float64
}

// accuracyCounts is the raw tally behind accuracyMetrics, so callers that
// aggregate several captures can sum counts first and take the rates once.
type accuracyCounts struct {
	NameExact  int
	NameNorm   int
	CountExact int
	Recalled   int
	Total      int
}

// scoreAgainstTruthCounts is scoreAgainstTruth's tally: it walks the same pairs
// and returns the counts, leaving the rate arithmetic to the caller.
func scoreAgainstTruthCounts(got []ParsedRecord, want []truthRow) accuracyCounts {
	// Build a map from normalized name → truth row to allow order-insensitive matching.
	wantByNorm := make(map[string]truthRow, len(want))
	for _, w := range want {
		wantByNorm[model.NormalizeName(w.Name)] = w
	}

	var c accuracyCounts
	c.Total = len(want)
	matched := make(map[string]struct{}, len(want))
	for _, g := range got {
		norm := model.NormalizeName(g.Name)
		w, ok := wantByNorm[norm]
		if !ok {
			continue
		}
		// Normalized-name match counts toward nameNorm regardless of exact match.
		c.NameNorm++
		if g.Name == w.Name {
			c.NameExact++
		}
		if g.Count == w.Count {
			c.CountExact++
		}
		matched[norm] = struct{}{}
	}
	c.Recalled = len(matched)
	return c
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
	c := scoreAgainstTruthCounts(got, want)
	total := float64(c.Total)
	return accuracyMetrics{
		nameExactRate:  float64(c.NameExact) / total,
		nameNormRate:   float64(c.NameNorm) / total,
		countExactRate: float64(c.CountExact) / total,
		rowRecall:      float64(c.Recalled) / total,
	}
}

// truthManifestEntry links one truth CSV to the capture run it came from and
// to its bundled screenshot asset, so the accuracy test can find both.
type truthManifestEntry struct {
	Name    string `json:"name"`
	Image   string `json:"image,omitempty"`
	BatchID string `json:"batch_id"`
	Source  string `json:"source"`
}

// truthManifest is the index of every verified truth CSV.
type truthManifest struct {
	Entries []truthManifestEntry `json:"entries"`
}

// truthDir returns the ground-truth directory under the repository root.
func truthDir(root string) string {
	return filepath.Join(root, "tests", "ocr_truth")
}

func manifestPath(truthDir string) string {
	return filepath.Join(truthDir, "manifest.json")
}

// loadManifest reads the truth manifest. The second return reports whether the
// file exists; a missing file is not an error.
func loadManifest(truthDir string) (truthManifest, bool, error) {
	var m truthManifest
	b, err := os.ReadFile(manifestPath(truthDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, false, nil
		}
		return m, false, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return m, true, nil
	}
	if err := json.Unmarshal(b, &m); err != nil {
		return m, true, err
	}
	return m, true, nil
}

// saveManifest writes the truth manifest, creating the directory if needed.
func saveManifest(truthDir string, m truthManifest) error {
	if err := os.MkdirAll(truthDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(manifestPath(truthDir), b, 0o644)
}

// writeTruthCSV writes a truth CSV with the header "name,count". Count carries
// the 福利 number (Record.OCRText), never Record.Count.
func writeTruthCSV(path string, rows []truthRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	if err := w.Write([]string{"name", "count"}); err != nil {
		return err
	}
	for _, row := range rows {
		if err := w.Write([]string{row.Name, row.Count}); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// truthCSVName names the truth CSV for a verified batch. The first verified
// batch of a day owns "<day>.csv"; any further batch the same day gets a
// batch-qualified name so the two files do not overwrite each other.
func truthCSVName(batchID string, verifiedCountSameDay int) string {
	day := batchID
	if len(batchID) >= 9 {
		day = batchID[:8]
	}
	if verifiedCountSameDay <= 1 {
		return day + ".csv"
	}
	return "truth_" + batchID + ".csv"
}

// ocrFixture is one ground-truth pair the accuracy test can run against: a
// truth CSV and the screenshot to feed the OCR engine.
type ocrFixture struct {
	Base  string
	CSV   string
	Image string
}

// loadFixtures locates accuracy fixtures. When a manifest is present it is the
// source of truth for both the CSV and the bundled screenshot. Otherwise it
// falls back to the legacy layout: every "<truthDir>/*.csv" pairs with a
// "<repoRoot>/<base>.png" screenshot.
func loadFixtures(truthDir, repoRoot string) []ocrFixture {
	if m, ok, err := loadManifest(truthDir); err == nil && ok {
		fx := make([]ocrFixture, 0, len(m.Entries))
		for _, e := range m.Entries {
			if e.Name == "" {
				continue
			}
			f := ocrFixture{
				Base: e.Name,
				CSV:  filepath.Join(truthDir, e.Name+".csv"),
			}
			if e.Image != "" {
				f.Image = filepath.Join(truthDir, e.Image)
			}
			fx = append(fx, f)
		}
		return fx
	}

	entries, err := os.ReadDir(truthDir)
	if err != nil {
		return nil
	}
	var fx []ocrFixture
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".csv") {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".csv")
		fx = append(fx, ocrFixture{
			Base:  base,
			CSV:   filepath.Join(truthDir, entry.Name()),
			Image: filepath.Join(repoRoot, base+".png"),
		})
	}
	return fx
}
