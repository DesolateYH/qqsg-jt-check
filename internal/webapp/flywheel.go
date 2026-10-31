package webapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// dataPath returns the records file that sits under a repository root.
func dataPath(root string) string {
	return filepath.Join(root, "data", "records.json")
}

// BatchScore is one capture's accuracy against its verified truth, or the
// aggregate over every batch. The four rates mirror the metrics logged by
// TestOCRAccuracy so a replay curve is comparable with the online baseline.
type BatchScore struct {
	BatchID          string  `json:"batch_id"`
	Rows             int     `json:"rows"`
	TruthRows        int     `json:"truth_rows"`
	NameExactRate    float64 `json:"name_exact"`
	NameNormRate     float64 `json:"name_norm"`
	WelfareExactRate float64 `json:"welfare_exact"`
	RowRecall        float64 `json:"row_recall"`
}

// ReplayReport is the output of one offline replay run: a per-batch score and
// the aggregate over every captured batch.
type ReplayReport struct {
	GeneratedAt time.Time    `json:"generated_at"`
	Batches     []BatchScore `json:"batches"`
	Aggregate   BatchScore   `json:"aggregate"`
}

// NewRosterStore rebuilds the roster the online recognizer matched against from
// a capture-time snapshot, without touching the live records file. It fills
// only the in-memory index (nameCounter, aliases, aliasToCanonical) and never
// calls Load or saveLocked, so a replay has no side effects on real data.
func NewRosterStore(snap rosterSnapshot) *Store {
	s := NewStore(filepath.Join(os.TempDir(), "roster-replay.json"))
	for _, name := range snap.Names {
		if name == "" {
			continue
		}
		s.nameCounter[name] = 1
	}
	if snap.Aliases == nil {
		s.aliases = make(map[string]NameAlias)
	} else {
		s.aliases = snap.Aliases
	}
	for _, alias := range s.aliases {
		norm := normalizeName(alias.AliasName)
		if norm == "" {
			continue
		}
		s.aliasToCanonical[norm] = alias.CanonicalName
	}
	return s
}

// batchScoreFromCounts turns a raw tally into rates. A batch with no truth rows
// scores zero rather than dividing by zero.
func batchScoreFromCounts(batchID string, rows int, c accuracyCounts) BatchScore {
	bs := BatchScore{BatchID: batchID, Rows: rows, TruthRows: c.Total}
	if c.Total == 0 {
		return bs
	}
	total := float64(c.Total)
	bs.NameExactRate = float64(c.NameExact) / total
	bs.NameNormRate = float64(c.NameNorm) / total
	bs.WelfareExactRate = float64(c.CountExact) / total
	bs.RowRecall = float64(c.Recalled) / total
	return bs
}

// ReplayBatches re-runs the recognition pipeline offline over every capture in
// the truth manifest, using only the evidence written next to records.json. It
// is deterministic and needs neither the network nor the current time (beyond
// the report's GeneratedAt) - the same capture always scores the same.
//
// The order matches the online path in recognizeAndStore: parse the raw items
// with boxes, fill counts from the descending column, reconcile the batch's
// names against the roster, snap each name with MatchKnownName, then score.
func ReplayBatches(root string) (ReplayReport, error) {
	td := truthDir(root)
	m, ok, err := loadManifest(td)
	if err != nil {
		return ReplayReport{}, err
	}
	if !ok {
		return ReplayReport{}, errors.New("no manifest")
	}

	dp := dataPath(root)
	var batches []BatchScore
	var agg accuracyCounts
	aggRows := 0
	for _, entry := range m.Entries {
		cf, err := readCapture(filepath.Join(captureDir(dp), entry.BatchID+".jsonl"))
		if err != nil {
			continue
		}
		store := NewRosterStore(cf.RosterSnapshot)
		records := ParseOCRRecordsWithBoxes(cf.RawItems)
		fillMissingCounts(records)

		names := make([]string, 0, len(records))
		for _, rec := range records {
			names = append(names, rec.Name)
		}
		store.ReconcileBatchNames(names)

		scored := make([]ParsedRecord, 0, len(records))
		for _, rec := range records {
			final := store.MatchKnownName(rec.Name, rosterMatchThreshold)
			scored = append(scored, ParsedRecord{Name: final, Count: rec.Count})
		}

		truth, err := loadTruthCSV(filepath.Join(td, entry.Name+".csv"))
		if err != nil {
			continue
		}
		c := scoreAgainstTruthCounts(scored, truth)
		batches = append(batches, batchScoreFromCounts(entry.BatchID, len(scored), c))
		agg.NameExact += c.NameExact
		agg.NameNorm += c.NameNorm
		agg.CountExact += c.CountExact
		agg.Recalled += c.Recalled
		agg.Total += c.Total
		aggRows += len(scored)
	}

	return ReplayReport{
		GeneratedAt: time.Now(),
		Batches:     batches,
		Aggregate:   batchScoreFromCounts("AGGREGATE", aggRows, agg),
	}, nil
}

// WriteReplayReport writes the replay report to
// <root>/tests/ocr_reports/<YYYY-MM-DD>.json and returns its absolute path.
func WriteReplayReport(root string, report ReplayReport) (string, error) {
	dir := filepath.Join(root, "tests", "ocr_reports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, report.GeneratedAt.Format("2006-01-02")+".json")
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

// NameError is one name the engine read wrong and a human corrected: the raw
// misread, the corrected name, and where it happened.
type NameError struct {
	RawName   string `json:"raw_name"`
	Corrected string `json:"corrected"`
	BatchID   string `json:"batch_id"`
	RecordID  string `json:"record_id"`
}

// WelfareError is one 福利-digit correction: before→after plus the evidence
// needed to trace it back to a capture row.
type WelfareError struct {
	Before   string `json:"before"`
	After    string `json:"after"`
	RawName  string `json:"raw_name"`
	RecordID string `json:"record_id"`
}

// ErrorsReport is the offline error dictionary: every name/welfare correction
// ever journaled, the digit-confusion histogram behind the welfare ones, and
// the still-unconfirmed name edits an operator should review.
//
// The ocr_errors.json this renders to is for human review only. It is NOT an
// input to recognition: the single channel the recognizer consumes is the
// Store alias table.
type ErrorsReport struct {
	GeneratedAt     time.Time      `json:"generated_at"`
	NameErrors      []NameError    `json:"name_errors"`
	WelfareErrors   []WelfareError `json:"welfare_errors"`
	DigitConfusions map[string]int `json:"digit_confusions"`
	Pending         []correction   `json:"pending"`
}

// digitConfusions pairs each differing position of two equal-length 福利
// strings into a "before→after" histogram. Unequal lengths carry no positional
// signal, so they yield an empty map.
func digitConfusions(before, after string) map[string]int {
	out := make(map[string]int)
	b := []rune(before)
	a := []rune(after)
	if len(b) != len(a) {
		return out
	}
	for i := range b {
		if b[i] != a[i] {
			out[string(b[i])+"→"+string(a[i])]++
		}
	}
	return out
}

// GenerateErrorsReport folds the append-only correction journal into an error
// dictionary. A missing journal is not an error - it just yields an empty
// report. Malformed lines are skipped so a partial write never blocks review.
func GenerateErrorsReport(root string) (ErrorsReport, error) {
	rep := ErrorsReport{
		GeneratedAt:     time.Now(),
		DigitConfusions: make(map[string]int),
	}
	b, err := os.ReadFile(correctionsFilePath(dataPath(root)))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return rep, nil
		}
		return rep, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var c correction
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			continue
		}
		switch c.Field {
		case "name":
			rep.NameErrors = append(rep.NameErrors, NameError{
				RawName:   c.RawName,
				Corrected: c.After,
				BatchID:   c.BatchID,
				RecordID:  c.RecordID,
			})
		case "ocr_text":
			rep.WelfareErrors = append(rep.WelfareErrors, WelfareError{
				Before:   c.Before,
				After:    c.After,
				RawName:  c.RawName,
				RecordID: c.RecordID,
			})
			for k, v := range digitConfusions(c.Before, c.After) {
				rep.DigitConfusions[k] += v
			}
		}
		if c.Source == "edit" && c.Field == "name" && !c.AutoApplied {
			rep.Pending = append(rep.Pending, c)
		}
	}
	return rep, nil
}

// WriteErrorsReport writes the error dictionary to <root>/data/ocr_errors.json
// and returns its absolute path. The file is for human review only; it is not
// read back by recognition.
func WriteErrorsReport(root string, rep ErrorsReport) (string, error) {
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "ocr_errors.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return "", err
	}
	return filepath.Abs(path)
}
