package remote

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"qqsg-jt-check/internal/model"
)

// Store is a lightweight in-memory data store backed by a JSON file.
type Store struct {
	mu          sync.RWMutex
	filePath    string
	records     []model.Record
	aliases     []model.NameAlias
	mergeAudits []model.MergeAudit
	leaves      []model.Leave
}

// NewStore creates a new Store that persists data to filePath.
func NewStore(filePath string) *Store {
	return &Store{
		filePath:    filePath,
		records:     make([]model.Record, 0, 128),
		aliases:     make([]model.NameAlias, 0),
		mergeAudits: make([]model.MergeAudit, 0),
		leaves:      make([]model.Leave, 0),
	}
}

// Load reads persisted data from the JSON file on disk.
func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, err := os.ReadFile(s.filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s.saveLocked()
		}
		return err
	}

	var data model.PersistedData
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &data); err != nil {
			// fallback: try plain record array
			var records []model.Record
			if fallbackErr := json.Unmarshal(b, &records); fallbackErr != nil {
				return err
			}
			data.Records = records
		}
	}

	s.records = data.Records
	if s.records == nil {
		s.records = make([]model.Record, 0, 128)
	}
	s.aliases = data.Aliases
	if s.aliases == nil {
		s.aliases = make([]model.NameAlias, 0)
	}
	s.mergeAudits = data.MergeAudits
	if s.mergeAudits == nil {
		s.mergeAudits = make([]model.MergeAudit, 0)
	}
	s.leaves = data.Leaves
	if s.leaves == nil {
		s.leaves = make([]model.Leave, 0)
	}
	return nil
}

// ReplaceAll replaces all in-memory data with the provided PersistedData and saves to disk.
// This is used when the local instance pushes its full dataset.
func (s *Store) ReplaceAll(data model.PersistedData) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.records = data.Records
	if s.records == nil {
		s.records = make([]model.Record, 0, 128)
	}
	s.aliases = data.Aliases
	if s.aliases == nil {
		s.aliases = make([]model.NameAlias, 0)
	}
	s.mergeAudits = data.MergeAudits
	if s.mergeAudits == nil {
		s.mergeAudits = make([]model.MergeAudit, 0)
	}
	s.leaves = data.Leaves
	if s.leaves == nil {
		s.leaves = make([]model.Leave, 0)
	}
	return s.saveLocked()
}

// ListPeople groups records by name and returns a PersonListResult with summary info.
func (s *Store) ListPeople(q model.ListQuery) model.PersonListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	grouped := make(map[string][]model.Record, 256)
	for i := range s.records {
		r := s.records[i]
		if !model.MatchName(r.Name, q.Name, q.Fuzzy) {
			continue
		}
		grouped[r.Name] = append(grouped[r.Name], r)
	}

	items := make([]model.PersonSummary, 0, len(grouped))
	for name, records := range grouped {
		sort.SliceStable(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		latest := records[0]
		previous := ""
		if len(records) > 1 {
			previous = strings.TrimSpace(records[1].OCRText)
		}
		current := strings.TrimSpace(latest.OCRText)

		if q.UnchangedDay > 0 && !model.HasUnchangedRecentBatches(records, q.UnchangedDay) {
			continue
		}

		items = append(items, model.PersonSummary{
			Name:            name,
			CurrentBatch:    current,
			PreviousBatch:   previous,
			NoChange:        previous != "" && current == previous,
			UnchangedStreak: model.CalcUnchangedStreak(records),
			LastUpdated:     latest.UpdatedAt,
			BatchTotal:      len(records),
		})
	}

	model.SortPeople(items, q.SortBy, q.Order)
	return model.PersonListResult{
		Total: len(items),
		Items: items,
	}
}

// GetPerson returns the summary and all batches for a single person.
// If fuzzy is true, the name is matched with substring containment.
// Returns (summary, batches, found).
func (s *Store) GetPerson(name string, fuzzy bool) (*model.PersonSummary, []model.PersonBatch, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matched []model.Record
	for i := range s.records {
		r := s.records[i]
		if model.MatchName(r.Name, name, fuzzy) {
			matched = append(matched, r)
		}
	}
	if len(matched) == 0 {
		return nil, nil, false
	}

	sort.SliceStable(matched, func(i, j int) bool {
		return matched[i].CreatedAt.After(matched[j].CreatedAt)
	})

	latest := matched[0]
	previous := ""
	if len(matched) > 1 {
		previous = strings.TrimSpace(matched[1].OCRText)
	}
	current := strings.TrimSpace(latest.OCRText)

	summary := &model.PersonSummary{
		Name:            latest.Name,
		CurrentBatch:    current,
		PreviousBatch:   previous,
		NoChange:        previous != "" && current == previous,
		UnchangedStreak: model.CalcUnchangedStreak(matched),
		LastUpdated:     latest.UpdatedAt,
		BatchTotal:      len(matched),
	}

	batches := make([]model.PersonBatch, 0, len(matched))
	for i := range matched {
		r := matched[i]
		batches = append(batches, model.PersonBatch{
			ID:         r.ID,
			OCRText:    r.OCRText,
			Count:      r.Count,
			BatchID:    r.BatchID,
			Screenshot: r.ScreenshotPath,
			UpdatedAt:  r.UpdatedAt,
			CreatedAt:  r.CreatedAt,
		})
	}

	return summary, batches, true
}

// SearchPeople performs fuzzy search across all people by name.
// It uses model.NormalizeName and model.ScoreName for scoring, plus
// model.MatchName for substring matching.
func (s *Store) SearchPeople(query string) []model.PersonSummary {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if strings.TrimSpace(query) == "" {
		return nil
	}

	// Group all records by name first.
	grouped := make(map[string][]model.Record, 256)
	for i := range s.records {
		r := s.records[i]
		grouped[r.Name] = append(grouped[r.Name], r)
	}

	normQuery := model.NormalizeName(query)

	type scored struct {
		summary model.PersonSummary
		score   float64
	}
	var results []scored

	for name, records := range grouped {
		// Check substring match first.
		substringMatch := model.MatchName(name, query, true)

		// Score the normalized names.
		normName := model.NormalizeName(name)
		nameScore := model.ScoreName(normQuery, normName)

		if !substringMatch && nameScore < 0.5 {
			continue
		}

		sort.SliceStable(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		latest := records[0]
		previous := ""
		if len(records) > 1 {
			previous = strings.TrimSpace(records[1].OCRText)
		}
		current := strings.TrimSpace(latest.OCRText)

		s := model.PersonSummary{
			Name:            name,
			CurrentBatch:    current,
			PreviousBatch:   previous,
			NoChange:        previous != "" && current == previous,
			UnchangedStreak: model.CalcUnchangedStreak(records),
			LastUpdated:     latest.UpdatedAt,
			BatchTotal:      len(records),
		}

		effectiveScore := nameScore
		if substringMatch && effectiveScore < 0.6 {
			effectiveScore = 0.6
		}
		results = append(results, scored{summary: s, score: effectiveScore})
	}

	sort.SliceStable(results, func(i, j int) bool {
		return results[i].score > results[j].score
	})

	items := make([]model.PersonSummary, 0, len(results))
	for _, r := range results {
		items = append(items, r.summary)
	}
	return items
}

// saveLocked writes the current state to disk atomically (write .tmp then rename).
// Must be called with s.mu held.
func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}

	data := model.PersistedData{
		Records:     s.records,
		Aliases:     s.aliases,
		MergeAudits: s.mergeAudits,
		Leaves:      s.leaves,
	}
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}

	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}
