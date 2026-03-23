package webapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Store struct {
	mu               sync.RWMutex
	filePath         string
	records          []Record
	nameCounter      map[string]int
	aliasToCanonical map[string]string
	aliases          map[string]NameAlias
	mergeAudits      []MergeAudit
}

type persistedStore struct {
	Records     []Record     `json:"records"`
	Aliases     []NameAlias  `json:"aliases,omitempty"`
	MergeAudits []MergeAudit `json:"merge_audits,omitempty"`
}

func NewStore(filePath string) *Store {
	return &Store{
		filePath:         filePath,
		records:          make([]Record, 0, 128),
		nameCounter:      make(map[string]int),
		aliasToCanonical: make(map[string]string),
		aliases:          make(map[string]NameAlias),
		mergeAudits:      make([]MergeAudit, 0, 128),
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

	storeData := persistedStore{
		Records:     make([]Record, 0, 128),
		Aliases:     make([]NameAlias, 0, 128),
		MergeAudits: make([]MergeAudit, 0, 128),
	}
	if len(strings.TrimSpace(string(b))) > 0 {
		if err := json.Unmarshal(b, &storeData); err != nil {
			var records []Record
			if fallbackErr := json.Unmarshal(b, &records); fallbackErr != nil {
				return err
			}
			storeData.Records = records
		}
	}

	s.records = storeData.Records
	s.aliasToCanonical = make(map[string]string, len(storeData.Aliases))
	s.aliases = make(map[string]NameAlias, len(storeData.Aliases))
	for i := range storeData.Aliases {
		alias := storeData.Aliases[i]
		if alias.NormalizedName == "" {
			continue
		}
		s.aliasToCanonical[alias.NormalizedName] = alias.CanonicalName
		s.aliases[alias.NormalizedName] = alias
	}
	s.mergeAudits = storeData.MergeAudits
	s.rebuildCounterLocked()
	s.ensureSelfAliasesLocked()
	return nil
}

func (s *Store) Reload() error {
	return s.Load()
}

func (s *Store) Add(name, ocrText, screenshotPath string, customTime ...time.Time) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	rawName := strings.TrimSpace(name)
	now := time.Now()
	if len(customTime) > 0 && !customTime[0].IsZero() {
		now = customTime[0]
	}
	canonical, decision, score, matchedName, reason := s.resolveCanonicalNameLocked(rawName)
	if canonical != "" {
		name = canonical
	} else {
		name = rawName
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
	if reason == "" {
		reason = "new_name"
	}
	s.appendAuditLocked(MergeAudit{
		ID:             newID(),
		CandidateName:  rawName,
		NormalizedName: normalizeName(rawName),
		MatchedName:    matchedName,
		Score:          score,
		Decision:       decision,
		Reason:         reason,
		CreatedAt:      now,
	})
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
		if q.UnchangedDay > 0 && !hasUnchangedRecentBatches(records, q.UnchangedDay) {
			continue
		}
		items = append(items, PersonSummary{
			Name:          name,
			CurrentBatch:  current,
			PreviousBatch: previous,
			NoChange:      previous != "" && current == previous,
			LastUpdated:   latest.UpdatedAt,
			BatchTotal:    len(records),
		})
	}

	sortPeople(items, q.SortBy, q.Order)
	return PersonListResult{
		Total: len(items),
		Items: items,
	}
}

func hasUnchangedRecentBatches(records []Record, required int) bool {
	if required <= 0 {
		return true
	}
	if len(records) < required {
		return false
	}
	base := strings.TrimSpace(records[0].OCRText)
	for i := 1; i < required; i++ {
		if strings.TrimSpace(records[i].OCRText) != base {
			return false
		}
	}
	return true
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
		s.records[idx].Name = strings.TrimSpace(name)
		s.upsertAliasLocked(s.records[idx].Name, s.records[idx].Name, 1)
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
	s.aliasToCanonical = make(map[string]string)
	s.aliases = make(map[string]NameAlias)
	s.mergeAudits = make([]MergeAudit, 0, 128)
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

func (s *Store) ListAliases(name string, fuzzy bool, limit int) []NameAlias {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items := make([]NameAlias, 0, len(s.aliases))
	for _, alias := range s.aliases {
		target := alias.CanonicalName
		if target == "" {
			target = alias.AliasName
		}
		if !matchName(target, name, fuzzy) {
			continue
		}
		items = append(items, alias)
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].HitCount == items[j].HitCount {
			if items[i].UpdatedAt.Equal(items[j].UpdatedAt) {
				return items[i].NormalizedName < items[j].NormalizedName
			}
			return items[i].UpdatedAt.After(items[j].UpdatedAt)
		}
		return items[i].HitCount > items[j].HitCount
	})
	if limit > 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

func (s *Store) ListMergeAudits(name, decision string, fuzzy bool, limit int) []MergeAudit {
	s.mu.RLock()
	defer s.mu.RUnlock()

	decision = strings.TrimSpace(strings.ToLower(decision))
	items := make([]MergeAudit, 0, len(s.mergeAudits))
	for i := len(s.mergeAudits) - 1; i >= 0; i-- {
		audit := s.mergeAudits[i]
		if decision != "" && strings.ToLower(strings.TrimSpace(audit.Decision)) != decision {
			continue
		}
		if name != "" {
			if !matchName(audit.CandidateName, name, fuzzy) && !matchName(audit.MatchedName, name, fuzzy) {
				continue
			}
		}
		items = append(items, audit)
		if limit > 0 && len(items) >= limit {
			break
		}
	}
	return items
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o755); err != nil {
		return err
	}
	aliases := make([]NameAlias, 0, len(s.aliases))
	for _, alias := range s.aliases {
		aliases = append(aliases, alias)
	}
	sort.SliceStable(aliases, func(i, j int) bool {
		return aliases[i].NormalizedName < aliases[j].NormalizedName
	})
	data := persistedStore{
		Records:     s.records,
		Aliases:     aliases,
		MergeAudits: s.mergeAudits,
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

func (s *Store) rebuildCounterLocked() {
	s.nameCounter = make(map[string]int, len(s.records))
	s.aliasToCanonical = make(map[string]string, len(s.records))
	if s.aliases == nil {
		s.aliases = make(map[string]NameAlias, len(s.records))
	}
	for i := range s.records {
		r := s.records[i]
		if s.nameCounter[r.Name] < r.Count {
			s.nameCounter[r.Name] = r.Count
		}
		s.upsertAliasLocked(r.Name, r.Name, 1)
	}
}

func (s *Store) ensureSelfAliasesLocked() {
	for i := range s.records {
		name := strings.TrimSpace(s.records[i].Name)
		if name == "" {
			continue
		}
		s.upsertAliasLocked(name, name, 1)
	}
}

func (s *Store) resolveCanonicalNameLocked(rawName string) (string, string, float64, string, string) {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return "unknown", "new_person", 0, "", "empty_name"
	}
	norm := normalizeName(name)
	if norm == "" {
		return name, "new_person", 0, "", "normalize_empty"
	}
	if canonical, ok := s.aliasToCanonical[norm]; ok && canonical != "" {
		s.upsertAliasLocked(name, canonical, 1)
		return canonical, "auto_merge", 1, canonical, "alias_exact"
	}

	bestName := ""
	bestScore := 0.0
	for candidate := range s.nameCounter {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		score := scoreName(norm, normalizeName(candidate))
		if score > bestScore {
			bestScore = score
			bestName = candidate
		}
	}

	if bestScore >= 0.90 && bestName != "" {
		s.upsertAliasLocked(name, bestName, bestScore)
		return bestName, "auto_merge", bestScore, bestName, "score_high"
	}
	if bestScore >= 0.78 && bestName != "" {
		s.upsertAliasLocked(name, name, bestScore)
		return name, "manual_pending", bestScore, bestName, "score_mid"
	}
	s.upsertAliasLocked(name, name, bestScore)
	return name, "new_person", bestScore, "", "score_low"
}

func (s *Store) upsertAliasLocked(aliasName, canonicalName string, score float64) {
	aliasName = strings.TrimSpace(aliasName)
	canonicalName = strings.TrimSpace(canonicalName)
	if aliasName == "" || canonicalName == "" {
		return
	}
	norm := normalizeName(aliasName)
	if norm == "" {
		return
	}
	now := time.Now()
	existing, ok := s.aliases[norm]
	if ok {
		existing.HitCount++
		existing.AliasName = aliasName
		existing.CanonicalName = canonicalName
		existing.LastScore = score
		existing.UpdatedAt = now
		s.aliases[norm] = existing
	} else {
		s.aliases[norm] = NameAlias{
			AliasName:      aliasName,
			NormalizedName: norm,
			CanonicalName:  canonicalName,
			HitCount:       1,
			LastScore:      score,
			UpdatedAt:      now,
		}
	}
	s.aliasToCanonical[norm] = canonicalName
}

func (s *Store) appendAuditLocked(audit MergeAudit) {
	s.mergeAudits = append(s.mergeAudits, audit)
	if len(s.mergeAudits) > 5000 {
		s.mergeAudits = s.mergeAudits[len(s.mergeAudits)-5000:]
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
				if !items[i].LastUpdated.Equal(items[j].LastUpdated) {
					return items[i].LastUpdated.After(items[j].LastUpdated)
				}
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
		return asc[i].UpdatedAt.Before(asc[j].UpdatedAt)
	})

	lastChangeAt := asc[0].UpdatedAt
	prev := strings.TrimSpace(asc[0].OCRText)
	for i := 1; i < len(asc); i++ {
		current := strings.TrimSpace(asc[i].OCRText)
		if current != prev {
			lastChangeAt = asc[i].UpdatedAt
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
