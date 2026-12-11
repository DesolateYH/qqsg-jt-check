package webapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"qqsg-jt-check/internal/model"
)

type Store struct {
	mu               sync.RWMutex
	filePath         string
	records          []Record
	nameCounter      map[string]int
	aliasToCanonical map[string]string
	aliases          map[string]NameAlias
	mergeAudits      []MergeAudit
	leaves           []Leave
}

func NewStore(filePath string) *Store {
	return &Store{
		filePath:         filePath,
		records:          make([]Record, 0, 128),
		nameCounter:      make(map[string]int),
		aliasToCanonical: make(map[string]string),
		aliases:          make(map[string]NameAlias),
		mergeAudits:      make([]MergeAudit, 0, 128),
		leaves:           make([]Leave, 0),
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

	storeData := model.PersistedData{
		Records:     make([]Record, 0, 128),
		Aliases:     make([]NameAlias, 0, 128),
		MergeAudits: make([]MergeAudit, 0, 128),
		Leaves:      make([]Leave, 0),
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
	s.mergeAudits = storeData.MergeAudits
	s.leaves = storeData.Leaves
	if s.leaves == nil {
		s.leaves = make([]Leave, 0)
	}
	// Reset s.aliases here so a Reload() after record deletion drops orphan
	// entries from the previous load. rebuildCounterLocked only resets
	// aliasToCanonical and nameCounter; its internal callers (Update,
	// DeleteBatch, etc.) intentionally preserve s.aliases so we can't move
	// the reset into that helper.
	s.aliases = make(map[string]NameAlias, len(storeData.Aliases)+len(storeData.Records))
	// Rebuild nameCounter and the alias index from records first so the
	// persisted alias loop below can layer orphan aliases on top without
	// being wiped by rebuildCounterLocked.
	s.rebuildCounterLocked()
	// Re-key persisted aliases using the current normalizeName so the
	// in-memory index survives CleanName / NormalizeName upgrades.
	// Orphan aliases (CanonicalName has no backing record) are preserved here
	// because rebuildCounterLocked has already run and won't wipe them again.
	for i := range storeData.Aliases {
		alias := storeData.Aliases[i]
		freshNorm := normalizeName(alias.AliasName)
		if freshNorm == "" {
			continue
		}
		alias.NormalizedName = freshNorm
		// Last write wins. For record-backed aliases this gets overwritten
		// by ensureSelfAliasesLocked below anyway; for orphan aliases we
		// keep the persisted HitCount/LastScore as canonical state.
		s.aliasToCanonical[freshNorm] = alias.CanonicalName
		s.aliases[freshNorm] = alias
	}
	s.ensureSelfAliasesLocked()
	if s.backfillBatchIDsLocked() {
		return s.saveLocked()
	}
	return nil
}

// backfillBatchIDsLocked assigns BatchIDs to legacy records that predate the
// batch concept. Records are grouped into capture runs by heuristic: same-day
// records less than 10 minutes apart belong to the same run. Returns true when
// anything was assigned.
func (s *Store) backfillBatchIDsLocked() bool {
	missing := make([]int, 0)
	daySeq := make(map[string]int)
	for i := range s.records {
		if s.records[i].BatchID == "" {
			missing = append(missing, i)
			continue
		}
		day, seq := splitBatchID(s.records[i].BatchID)
		if day != "" && seq > daySeq[day] {
			daySeq[day] = seq
		}
	}
	if len(missing) == 0 {
		return false
	}

	sort.SliceStable(missing, func(a, b int) bool {
		return s.records[missing[a]].CreatedAt.Before(s.records[missing[b]].CreatedAt)
	})

	lastDay := ""
	var lastTime time.Time
	for _, idx := range missing {
		created := s.records[idx].CreatedAt
		day := created.Format("20060102")
		if day != lastDay || created.Sub(lastTime) > 10*time.Minute {
			daySeq[day]++
		}
		lastDay = day
		lastTime = created
		s.records[idx].BatchID = day + intToString(daySeq[day])
	}
	return true
}

// splitBatchID splits "202607093" into ("20260709", 3).
// Returns ("", 0) for malformed IDs.
func splitBatchID(id string) (string, int) {
	if len(id) < 9 {
		return "", 0
	}
	day := id[:8]
	seq, ok := model.TryParseInt(id[8:])
	if !ok {
		return "", 0
	}
	return day, seq
}

// NewBatchID returns the batch ID for a capture run starting at t: the date
// plus the next unused run sequence number for that date.
func (s *Store) NewBatchID(t time.Time) string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	day := t.Format("20060102")
	maxSeq := 0
	for i := range s.records {
		d, seq := splitBatchID(s.records[i].BatchID)
		if d == day && seq > maxSeq {
			maxSeq = seq
		}
	}
	return day + intToString(maxSeq+1)
}

func (s *Store) Reload() error {
	return s.Load()
}

func (s *Store) Add(name, ocrText, screenshotPath string, customTime ...time.Time) (Record, error) {
	return s.AddWithBatch("", name, ocrText, screenshotPath, customTime...)
}

// AddWithBatch inserts a record tagged with the capture run's batch ID. All
// rows recognized by one click are expected to share the same batchID (see
// NewBatchID); an empty batchID gets backfilled heuristically on next Load.
func (s *Store) AddWithBatch(batchID, name, ocrText, screenshotPath string, customTime ...time.Time) (Record, error) {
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
		ID:             model.NewID(),
		Name:           name,
		OCRText:        ocrText,
		ScreenshotPath: screenshotPath,
		Count:          current,
		BatchID:        batchID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	s.records = append(s.records, record)
	if reason == "" {
		reason = "new_name"
	}
	s.appendAuditLocked(MergeAudit{
		ID:             model.NewID(),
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

// AddWithBatchExact stores a record using the verbatim trimmed name without
// running historical fuzzy resolution. Used when the baseline roster template
// has already resolved (or flagged as out-of-template) the row, so dirty
// historical records never pull template names off-target and out-of-template
// noise never pollutes the alias table.
func (s *Store) AddWithBatchExact(batchID, name, ocrText, screenshotPath string, customTime ...time.Time) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = strings.TrimSpace(name)
	if name == "" {
		name = "unknown"
	}
	now := time.Now()
	if len(customTime) > 0 && !customTime[0].IsZero() {
		now = customTime[0]
	}
	current := s.nameCounter[name]
	current++
	s.nameCounter[name] = current

	record := Record{
		ID:             model.NewID(),
		Name:           name,
		OCRText:        ocrText,
		ScreenshotPath: screenshotPath,
		Count:          current,
		BatchID:        batchID,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	s.records = append(s.records, record)
	s.appendAuditLocked(MergeAudit{
		ID:             model.NewID(),
		CandidateName:  name,
		NormalizedName: normalizeName(name),
		MatchedName:    name,
		Score:          1,
		Decision:       "template_resolved",
		Reason:         "template_exact",
		CreatedAt:      now,
	})
	if err := s.saveLocked(); err != nil {
		return Record{}, err
	}
	return record, nil
}

// Get returns the record with the given ID.
func (s *Store) Get(id string) (Record, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for i := range s.records {
		if s.records[i].ID == id {
			return s.records[i], true
		}
	}
	return Record{}, false
}

func (s *Store) List(q ListQuery) ListResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	filtered := make([]Record, 0, len(s.records))
	for i := range s.records {
		r := s.records[i]
		if !model.MatchName(r.Name, q.Name, q.Fuzzy) {
			continue
		}
		if q.UnchangedDay > 0 && !s.isUnchangedLocked(r, q.UnchangedDay) {
			continue
		}
		filtered = append(filtered, r)
	}

	model.SortRecords(filtered, q.SortBy, q.Order)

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
		if model.MatchName(r.Name, name, fuzzy) {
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
		if !model.MatchName(r.Name, q.Name, q.Fuzzy) {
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
		if q.UnchangedDay > 0 && !model.HasUnchangedRecentBatches(records, q.UnchangedDay) {
			continue
		}
		items = append(items, PersonSummary{
			Name:            name,
			CurrentBatch:    current,
			PreviousBatch:   previous,
			NoChange:        previous != "" && current == previous,
			UnchangedStreak: model.CalcUnchangedStreak(records),
			ChangeCount:     model.CalcChangeCount(current, previous),
			LastUpdated:     latest.UpdatedAt,
			BatchTotal:      len(records),
		})
	}

	model.SortPeople(items, q.SortBy, q.Order)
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
		if !model.MatchName(r.Name, name, fuzzy) {
			continue
		}
		items = append(items, PersonBatch{
			ID:         r.ID,
			OCRText:    r.OCRText,
			Count:      r.Count,
			BatchID:    r.BatchID,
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

// DeleteByBatchID removes every record captured in one run.
func (s *Store) DeleteByBatchID(batchID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := make([]Record, 0, len(s.records))
	deleted := 0
	for i := range s.records {
		if s.records[i].BatchID == batchID {
			deleted++
			continue
		}
		next = append(next, s.records[i])
	}
	s.records = next
	s.rebuildCounterLocked()
	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return deleted, nil
}

// MatchKnownName returns a canonical name from the existing roster if a fuzzy
// match scores >= minScore; otherwise returns the input unchanged. Used as a
// pre-pass before Store.Add to snap OCR results with character-level errors
// onto names we've already seen. minScore should be set conservatively
// (recommended 0.85) to avoid merging distinct players with similar IDs.
func (s *Store) MatchKnownName(name string, minScore float64) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return name
	}
	norm := normalizeName(trimmed)
	if norm == "" {
		return name
	}
	// Exact normalized match via the alias map is always the best hit.
	if canonical, ok := s.aliasToCanonical[norm]; ok && canonical != "" {
		return canonical
	}
	bestName := ""
	bestScore := 0.0
	for candidate := range s.nameCounter {
		c := strings.TrimSpace(candidate)
		if c == "" {
			continue
		}
		score := scoreName(norm, normalizeName(c))
		if score > bestScore {
			bestScore = score
			bestName = c
		}
	}
	if bestScore >= minScore && bestName != "" {
		return bestName
	}
	return name
}

// RosterSnapshot captures the current roster - the known names and a shallow
// copy of the alias table - for the capture sidecar. Replaying a capture later
// reconstructs exactly the roster the online recognizer matched against.
func (s *Store) RosterSnapshot() rosterSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()

	names := make([]string, 0, len(s.nameCounter))
	for name := range s.nameCounter {
		if strings.TrimSpace(name) == "" {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)

	aliases := make(map[string]NameAlias, len(s.aliases))
	for k, v := range s.aliases {
		aliases[k] = v
	}
	return rosterSnapshot{Names: names, Aliases: aliases}
}

// RecordsByBatchID returns every record captured in one batch, in insertion
// order.
func (s *Store) RecordsByBatchID(batchID string) []Record {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]Record, 0, 8)
	for i := range s.records {
		if s.records[i].BatchID == batchID {
			out = append(out, s.records[i])
		}
	}
	return out
}

// DistinctBatchIDs returns all distinct batch IDs, newest first.
func (s *Store) DistinctBatchIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()

	seen := make(map[string]struct{}, 32)
	for i := range s.records {
		if id := s.records[i].BatchID; id != "" {
			seen[id] = struct{}{}
		}
	}
	ids := make([]string, 0, len(seen))
	for id := range seen {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool {
		dayA, seqA := splitBatchID(ids[a])
		dayB, seqB := splitBatchID(ids[b])
		if dayA != dayB {
			return dayA > dayB
		}
		return seqA > seqB
	})
	return ids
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
		if !model.MatchName(target, name, fuzzy) {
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
			if !model.MatchName(audit.CandidateName, name, fuzzy) && !model.MatchName(audit.MatchedName, name, fuzzy) {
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

func (s *Store) ExportPersistedData() model.PersistedData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	aliases := make([]NameAlias, 0, len(s.aliases))
	for _, a := range s.aliases {
		aliases = append(aliases, a)
	}
	return model.PersistedData{
		Records:     append([]Record(nil), s.records...),
		Aliases:     aliases,
		MergeAudits: append([]MergeAudit(nil), s.mergeAudits...),
		Leaves:      append([]Leave(nil), s.leaves...),
	}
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
	data := model.PersistedData{
		Records:     s.records,
		Aliases:     aliases,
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

	if bestScore >= 0.96 && bestName != "" {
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
	s.upsertAliasWithSourceLocked(aliasName, canonicalName, score, "")
}

// upsertAliasWithSourceLocked is upsertAliasLocked plus a provenance tag. The
// source is only recorded when non-empty so the existing auto-merge callers
// (which pass "") do not clobber a source stamped by the reflow path.
func (s *Store) upsertAliasWithSourceLocked(aliasName, canonicalName string, score float64, source string) {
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
		if source != "" {
			existing.Source = source
		}
		s.aliases[norm] = existing
	} else {
		s.aliases[norm] = NameAlias{
			AliasName:      aliasName,
			NormalizedName: norm,
			CanonicalName:  canonicalName,
			HitCount:       1,
			LastScore:      score,
			Source:         source,
			UpdatedAt:      now,
		}
	}
	s.aliasToCanonical[norm] = canonicalName
}

// AddAlias upserts an explicitly-learned alias and persists it immediately so
// the next recognition run consumes it. source tags the alias (e.g.
// "manual_correction") for later rollback by the offline CLI.
func (s *Store) AddAlias(aliasName, canonicalName, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.upsertAliasWithSourceLocked(aliasName, canonicalName, 1, source)
	return s.saveLocked()
}

// HasNormalizedMember reports whether any roster member's name normalizes to
// norm. Used by the conservative reflow guard to avoid downgrading a real
// person into an alias.
func (s *Store) HasNormalizedMember(norm string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if norm == "" {
		return false
	}
	for candidate := range s.nameCounter {
		if normalizeName(candidate) == norm {
			return true
		}
	}
	return false
}

// DeleteAliasesBySource removes every alias tagged with source (e.g.
// "manual_correction") and persists the roster. The alias map is keyed by the
// normalized alias name, which is also the key into aliasToCanonical, so both
// indexes are dropped together. It returns how many aliases were removed so
// the offline CLI can report a rollback; zero removals skip the write.
func (s *Store) DeleteAliasesBySource(source string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0
	for norm, alias := range s.aliases {
		if alias.Source != source {
			continue
		}
		delete(s.aliases, norm)
		delete(s.aliasToCanonical, norm)
		n++
	}
	if n == 0 {
		return 0, nil
	}
	return n, s.saveLocked()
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

// RenameMember rewrites every stored record whose Name matches oldName to
// newName, renumbers occurrence counts, re-points existing aliases, and
// optionally records oldName as an alias of newName.
func (s *Store) RenameMember(oldName, newName string, keepOldAsAlias bool) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldName = strings.TrimSpace(oldName)
	newName = strings.TrimSpace(newName)
	if oldName == "" || newName == "" || oldName == newName {
		return 0, nil
	}

	updated := 0
	for i := range s.records {
		if strings.TrimSpace(s.records[i].Name) == oldName {
			s.records[i].Name = newName
			s.records[i].UpdatedAt = time.Now()
			updated++
		}
	}

	if updated > 0 {
		s.renumberCountsLocked()
		s.rebuildCounterLocked()
	}

	for norm, alias := range s.aliases {
		if strings.TrimSpace(alias.CanonicalName) == oldName {
			alias.CanonicalName = newName
			alias.UpdatedAt = time.Now()
			s.aliases[norm] = alias
			s.aliasToCanonical[norm] = newName
		}
	}
	if keepOldAsAlias {
		s.upsertAliasWithSourceLocked(oldName, newName, 1, "template_rename")
	}

	if err := s.saveLocked(); err != nil {
		return 0, err
	}
	return updated, nil
}

// LatestBatchWelfare returns a map of member Name -> parsed welfare count from
// the chronologically newest batch in the store. Blank or non-numeric welfare
// entries are omitted.
func (s *Store) LatestBatchWelfare() map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	newest := ""
	var at time.Time
	for i := range s.records {
		if s.records[i].BatchID == "" {
			continue
		}
		if newest == "" || s.records[i].CreatedAt.After(at) {
			newest = s.records[i].BatchID
			at = s.records[i].CreatedAt
		}
	}
	if newest == "" {
		return nil
	}
	out := make(map[string]int)
	for i := range s.records {
		if s.records[i].BatchID != newest {
			continue
		}
		name := strings.TrimSpace(s.records[i].Name)
		if name == "" {
			continue
		}
		n, ok := model.TryParseInt(strings.TrimSpace(s.records[i].OCRText))
		if !ok || n < 0 {
			continue
		}
		out[name] = n
	}
	return out
}
