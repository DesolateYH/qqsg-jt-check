package webapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sort"
	"strings"
	"sync"
	"time"
)

type Store struct {
	mu          sync.RWMutex
	filePath    string
	records     []Record
	nameCounter map[string]int
}

func NewStore(filePath string) *Store {
	return &Store{
		filePath:    filePath,
		records:     make([]Record, 0, 128),
		nameCounter: make(map[string]int),
	}
}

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

	var records []Record
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &records); err != nil {
			return err
		}
	}

	s.records = records
	s.rebuildCounterLocked()
	return nil
}

func (s *Store) Reload() error {
	return s.Load()
}

func (s *Store) Add(name, ocrText, screenshotPath string, customTime time.Time) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	if !customTime.IsZero() {
		now = customTime
	}
	current := s.nameCounter[name]
	current++
	s.nameCounter[name] = current

	record := Record{
		ID:             newID(),
		Name:           name,
		OCRText:        ocrText,
		ScreenshotPath: screenshotPath,
		Count:          current,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	s.records = append(s.records, record)
	if err := s.saveLocked(); err != nil {
		return Record{}, err
	}
	return record, nil
}

func (s *Store) List(q ListQuery) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	filtered := make([]Record, 0, len(s.records))
	for i := range s.records {
		r := s.records[i]
		if !matchName(r.Name, q.Name, q.Fuzzy) {
			continue
		}
		if q.UnchangedDay > 0 && !s.isUnchangedLocked(r, q.UnchangedDay) {
			continue
		}
		filtered = append(filtered, r)
	}

	sortRecords(filtered, q.SortBy, q.Order)

	total := len(filtered)
	if q.PageSize <= 0 {
		return ListResult{
			Total:   total,
			Page:    1,
			PerPage: total,
			Items:   filtered,
		}
	}
	start := (q.Page - 1) * q.PageSize
	if start > total {
		start = total
	}
	end := start + q.PageSize
	if end > total {
		end = total
	}

	return ListResult{
		Total:   total,
		Page:    q.Page,
		PerPage: q.PageSize,
		Items:   filtered[start:end],
	}
}

func (s *Store) Timeline(name string, fuzzy bool) TimelineResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := make([]Record, 0, 64)
	for i := range s.records {
		r := s.records[i]
		if matchName(r.Name, name, fuzzy) {
			items = append(items, r)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].UpdatedAt.Before(items[j].UpdatedAt)
	})

	series := make([]TimelinePoint, 0, len(items))
	for i := range items {
		series = append(series, TimelinePoint{
			Time:  items[i].UpdatedAt,
			Count: items[i].Count,
		})
	}

	return TimelineResult{
		Name:   name,
		Series: series,
		Items:  items,
	}
}

func (s *Store) ListPeople(q ListQuery) PersonListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	grouped := make(map[string][]Record, 256)
	for i := range s.records {
		r := s.records[i]
		if !matchName(r.Name, q.Name, q.Fuzzy) {
			continue
		}
		grouped[r.Name] = append(grouped[r.Name], r)
	}

	items := make([]PersonSummary, 0, len(grouped))
	threshold := time.Now().AddDate(0, 0, -q.UnchangedDay)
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
		lastChangeAt := calcLastChangeAt(records)
		if q.UnchangedDay > 0 && lastChangeAt.After(threshold) {
			continue
		}
		items = append(items, PersonSummary{
			Name:          name,
			CurrentBatch:  current,
			PreviousBatch: previous,
			NoChange:      previous != "" && current == previous,
			LastUpdated:   latest.CreatedAt,
			BatchTotal:    len(records),
		})
	}

	sortPeople(items, q.SortBy, q.Order)
	return PersonListResult{
		Total: len(items),
		Items: items,
	}
}

func (s *Store) ListPersonBatches(name string, fuzzy bool) PersonBatchResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := make([]PersonBatch, 0, 64)
	for i := range s.records {
		r := s.records[i]
		if !matchName(r.Name, name, fuzzy) {
			continue
		}
		items = append(items, PersonBatch{
			ID:         r.ID,
			OCRText:    r.OCRText,
			Count:      r.Count,
			Screenshot: r.ScreenshotPath,
			UpdatedAt:  r.UpdatedAt,
			CreatedAt:  r.CreatedAt,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		return items[i].CreatedAt.After(items[j].CreatedAt)
	})

	return PersonBatchResult{
		Name:  name,
		Items: items,
	}
}

func (s *Store) Update(id, name, ocrText string, count int) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.records {
		if s.records[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return Record{}, os.ErrNotExist
	}

	oldName := s.records[idx].Name
	if name != "" {
		s.records[idx].Name = name
	}
	if ocrText != "" {
		s.records[idx].OCRText = ocrText
	}
	if count >= 0 {
		s.records[idx].Count = count
	}
	s.records[idx].UpdatedAt = time.Now()

	if oldName != s.records[idx].Name {
		s.rebuildCounterLocked()
	} else if s.nameCounter[s.records[idx].Name] < s.records[idx].Count {
		s.nameCounter[s.records[idx].Name] = s.records[idx].Count
	}

	if err := s.saveLocked(); err != nil {
		return Record{}, err
	}
	return s.records[idx], nil
}

func (s *Store) DeleteBatch(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(ids) == 0 {
		return nil
	}
	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}

	next := make([]Record, 0, len(s.records))
	for i := range s.records {
		if _, ok := idSet[s.records[i].ID]; ok {
			continue
		}
		next = append(next, s.records[i])
	}
	s.records = next
	s.rebuildCounterLocked()
	return s.saveLocked()
}

func (s *Store) ResetCount(ids []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}
	now := time.Now()
	for i := range s.records {
		if len(idSet) > 0 {
			if _, ok := idSet[s.records[i].ID]; !ok {
				continue
			}
		}
		s.records[i].Count = 0
		s.records[i].UpdatedAt = now
	}
	s.rebuildCounterLocked()
	return s.saveLocked()
}

func (s *Store) ClearAll() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.records = make([]Record, 0, 128)
	s.nameCounter = make(map[string]int)
	return s.saveLocked()
}

func (s *Store) ExportCSV(ids []string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	idSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		idSet[id] = struct{}{}
	}

	var b strings.Builder
	b.WriteString("id,name,ocr_text,screenshot_path,count,created_at,updated_at\n")
	for i := range s.records {
		r := s.records[i]
		if len(idSet) > 0 {
			if _, ok := idSet[r.ID]; !ok {
				continue
			}
		}
		b.WriteString(csvEscape(r.ID))
		b.WriteByte(',')
		b.WriteString(csvEscape(r.Name))
		b.WriteByte(',')
		b.WriteString(csvEscape(r.OCRText))
		b.WriteByte(',')
		b.WriteString(csvEscape(r.ScreenshotPath))
		b.WriteByte(',')
		b.WriteString(intToString(r.Count))
		b.WriteByte(',')
		b.WriteString(csvEscape(r.CreatedAt.Format(time.RFC3339)))
		b.WriteByte(',')
		b.WriteString(csvEscape(r.UpdatedAt.Format(time.RFC3339)))
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.records, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

func (s *Store) rebuildCounterLocked() {
	s.nameCounter = make(map[string]int, len(s.records))
	for i := range s.records {
		r := s.records[i]
		if s.nameCounter[r.Name] < r.Count {
			s.nameCounter[r.Name] = r.Count
		}
	}
}

func (s *Store) isUnchangedLocked(target Record, day int) bool {
	threshold := time.Now().AddDate(0, 0, -day)
	if target.UpdatedAt.After(threshold) {
		return false
	}
	for i := range s.records {
		r := s.records[i]
		if r.Name != target.Name {
			continue
		}
		if r.UpdatedAt.After(threshold) && r.Count != target.Count {
			return false
		}
	}
	return true
}

func matchName(name, q string, fuzzy bool) bool {
	if q == "" {
		return true
	}
	if fuzzy {
		return strings.Contains(strings.ToLower(name), strings.ToLower(q))
	}
	return name == q
}

func sortRecords(items []Record, sortBy, order string) {
	asc := strings.ToLower(order) != "desc"
	switch sortBy {
	case "name":
		sort.SliceStable(items, func(i, j int) bool {
			if asc {
				return items[i].Name < items[j].Name
			}
			return items[i].Name > items[j].Name
		})
	case "ocr_text":
		sort.SliceStable(items, func(i, j int) bool {
			leftNum, leftOK := tryParseInt(items[i].OCRText)
			rightNum, rightOK := tryParseInt(items[j].OCRText)
			if leftOK && rightOK && leftNum != rightNum {
				if asc {
					return leftNum < rightNum
				}
				return leftNum > rightNum
			}
			if items[i].OCRText == items[j].OCRText {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].OCRText < items[j].OCRText
			}
			return items[i].OCRText > items[j].OCRText
		})
	case "created_at":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].CreatedAt.Equal(items[j].CreatedAt) {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].CreatedAt.Before(items[j].CreatedAt)
			}
			return items[i].CreatedAt.After(items[j].CreatedAt)
		})
	case "updated_at":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].UpdatedAt.Before(items[j].UpdatedAt)
			}
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		})
	default:
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].Count == items[j].Count {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].Count < items[j].Count
			}
			return items[i].Count > items[j].Count
		})
	}
}

func tryParseInt(s string) (int, bool) {
	val, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return val, true
}

func sortPeople(items []PersonSummary, sortBy, order string) {
	asc := strings.ToLower(order) != "desc"
	switch sortBy {
	case "name":
		sort.SliceStable(items, func(i, j int) bool {
			if asc {
				return items[i].Name < items[j].Name
			}
			return items[i].Name > items[j].Name
		})
	case "current_batch":
		sort.SliceStable(items, func(i, j int) bool {
			li, lok := tryParseInt(items[i].CurrentBatch)
			ri, rok := tryParseInt(items[j].CurrentBatch)
			if lok && rok && li != ri {
				if asc {
					return li < ri
				}
				return li > ri
			}
			if asc {
				return items[i].CurrentBatch < items[j].CurrentBatch
			}
			return items[i].CurrentBatch > items[j].CurrentBatch
		})
	case "previous_batch":
		sort.SliceStable(items, func(i, j int) bool {
			li, lok := tryParseInt(items[i].PreviousBatch)
			ri, rok := tryParseInt(items[j].PreviousBatch)
			if lok && rok && li != ri {
				if asc {
					return li < ri
				}
				return li > ri
			}
			if asc {
				return items[i].PreviousBatch < items[j].PreviousBatch
			}
			return items[i].PreviousBatch > items[j].PreviousBatch
		})
	case "last_updated":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].LastUpdated.Equal(items[j].LastUpdated) {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].LastUpdated.Before(items[j].LastUpdated)
			}
			return items[i].LastUpdated.After(items[j].LastUpdated)
		})
	case "no_change":
		sort.SliceStable(items, func(i, j int) bool {
			leftRank := personStatusRank(items[i])
			rightRank := personStatusRank(items[j])
			if leftRank == rightRank {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return leftRank < rightRank
			}
			return leftRank > rightRank
		})
	default:
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].BatchTotal == items[j].BatchTotal {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].BatchTotal < items[j].BatchTotal
			}
			return items[i].BatchTotal > items[j].BatchTotal
		})
	}
}

func calcLastChangeAt(records []Record) time.Time {
	if len(records) == 0 {
		return time.Time{}
	}
	asc := make([]Record, len(records))
	copy(asc, records)
	sort.SliceStable(asc, func(i, j int) bool {
		return asc[i].CreatedAt.Before(asc[j].CreatedAt)
	})

	lastChangeAt := asc[0].CreatedAt
	prev := strings.TrimSpace(asc[0].OCRText)
	for i := 1; i < len(asc); i++ {
		current := strings.TrimSpace(asc[i].OCRText)
		if current != prev {
			lastChangeAt = asc[i].CreatedAt
			prev = current
		}
	}
	return lastChangeAt
}

func personStatusRank(item PersonSummary) int {
	if item.PreviousBatch == "" {
		return 0
	}
	if item.NoChange {
		return 1
	}
	return 2
}
