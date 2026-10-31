package webapp

import (
	"sort"
	"strings"
	"time"
)

// ReconcileBatchNames stops a capture from inventing a new person out of a
// drifted reading, but it can only act on names arriving in that capture. A
// variant that drifted in before it existed is already a roster entry, and a
// roster entry is never a candidate for reassignment - so it stays a separate
// person forever, frozen at whatever it last read.
//
// On 2026-09-07 that was 31 of 106 names for a 75-person roster, and it was
// visible: the welfare count accumulates over a cycle and resets (max climbed
// 43 -> 69 between 08-18 and 09-01, then restarted at 3), so every abandoned
// variant still carries a previous cycle's number. "十梦九你e" - the same person
// as "十梦九你", whose trailing ᗒ reads as "e" about a third of the time - sits
// at 59 from 2026-09-01, and the roster view sorts it straight to the top where
// the current cycle only reaches 12.
//
// Similarity alone cannot decide these. "混沌铁斧王"/"混沌铁芹王" (one person) and
// "每月冲一万"/"每月冲两万" (two people) both score 0.95; see batchAssignFloor.
// Co-occurrence can, and cleanly: two people who are both on the roster appear
// in the same capture every time (31-32 of 32 batches for every look-alike pair
// checked), while a name and its own misreading are mutually exclusive by
// construction - the row is read one way or the other, never both. Across all
// 31 stale names the co-occurrence count with their best match was 0.
const (
	// consolidateFloor is the similarity a stale name still needs before a zero
	// co-occurrence count is taken as proof it is a misreading. Real drift on
	// this roster bottoms out at 0.45 ("壤壤呦余辖" -> "壞壞呦余著"); below that sit
	// the members who genuinely left, whose best match is nonsense at 0.00-0.25.
	consolidateFloor = 0.45
)

// NameConsolidation is one abandoned name folded into the current name it was a
// misreading of.
type NameConsolidation struct {
	From, To string
	Score    float64
	// Cooccurrences is how many batches held both names; only 0 is folded, and
	// it is carried so the log can show why the pair was accepted.
	Cooccurrences int
	// Records is how many stored records moved.
	Records int
}

// PlanNameConsolidation reports the folds ConsolidateStaleNames would perform,
// highest score first, without writing anything.
func (s *Store) PlanNameConsolidation() []NameConsolidation {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.planNameConsolidationLocked()
}

// ConsolidateStaleNames folds every name absent from the newest batch into the
// current name it is a misreading of, and returns what it did, highest score
// first.
//
// A name qualifies only when it never shared a batch with its target and scores
// at least consolidateFloor against it. Many variants may fold into one person
// ("平安额" and "平安顿" are both "平安颂"); nothing folds into a name that is
// itself stale, so departed members are left as they are rather than collapsed
// into each other.
func (s *Store) ConsolidateStaleNames() []NameConsolidation {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := s.planNameConsolidationLocked()
	if len(out) == 0 {
		return nil
	}
	rename := make(map[string]string, len(out))
	for _, c := range out {
		rename[c.From] = c.To
	}
	for i := range s.records {
		if to, ok := rename[strings.TrimSpace(s.records[i].Name)]; ok {
			s.records[i].Name = to
		}
	}
	// Count is "this person's Nth record", so the two merged runs of 1..N have to
	// be renumbered into one before rebuildCounterLocked reads the maximum back.
	s.renumberCountsLocked()
	s.rebuildCounterLocked()
	// rebuildCounterLocked only maps each surviving name to itself; register the
	// folded names too so a future capture reading "十梦九你e" resolves directly.
	for _, c := range out {
		s.upsertAliasLocked(c.From, c.To, c.Score)
	}
	_ = s.saveLocked()
	return out
}

func (s *Store) planNameConsolidationLocked() []NameConsolidation {
	current := s.newestBatchNamesLocked()
	if len(current) == 0 {
		return nil
	}

	// batches[name] is every batch the name appears in, for the co-occurrence
	// test, and stale is every name the newest batch does not mention.
	batches := make(map[string]map[string]bool, len(s.records))
	for i := range s.records {
		name := strings.TrimSpace(s.records[i].Name)
		if name == "" {
			continue
		}
		if batches[name] == nil {
			batches[name] = map[string]bool{}
		}
		batches[name][s.records[i].BatchID] = true
	}
	stale := make([]string, 0, len(batches))
	for name := range batches {
		if !current[name] {
			stale = append(stale, name)
		}
	}
	targets := make([]string, 0, len(current))
	for name := range current {
		targets = append(targets, name)
	}
	// Map order is random; sort both so the same store always yields the same plan.
	sort.Strings(stale)
	sort.Strings(targets)

	var out []NameConsolidation
	for _, from := range stale {
		best, bestScore := "", 0.0
		for _, to := range targets {
			if cooccurrences(batches[from], batches[to]) > 0 {
				continue
			}
			if score := scoreName(normalizeName(from), normalizeName(to)); score > bestScore {
				best, bestScore = to, score
			}
		}
		if best == "" || bestScore < consolidateFloor {
			continue
		}
		out = append(out, NameConsolidation{From: from, To: best, Score: bestScore})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].From < out[j].From
	})

	for i := range out {
		for j := range s.records {
			if strings.TrimSpace(s.records[j].Name) == out[i].From {
				out[i].Records++
			}
		}
	}
	return out
}

// newestBatchNamesLocked returns the names in the batch holding the most recent
// record, i.e. the roster as it currently stands.
func (s *Store) newestBatchNamesLocked() map[string]bool {
	newest, at := "", time.Time{}
	for i := range s.records {
		if s.records[i].BatchID == "" {
			continue
		}
		if newest == "" || s.records[i].CreatedAt.After(at) {
			newest, at = s.records[i].BatchID, s.records[i].CreatedAt
		}
	}
	if newest == "" {
		return nil
	}
	out := map[string]bool{}
	for i := range s.records {
		if s.records[i].BatchID != newest {
			continue
		}
		if name := strings.TrimSpace(s.records[i].Name); name != "" {
			out[name] = true
		}
	}
	return out
}

// renumberCountsLocked rewrites every record's Count so each name's records are
// numbered 1..N in chronological order.
func (s *Store) renumberCountsLocked() {
	order := make([]int, len(s.records))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return s.records[order[a]].CreatedAt.Before(s.records[order[b]].CreatedAt)
	})
	seen := make(map[string]int, len(s.records))
	for _, i := range order {
		name := strings.TrimSpace(s.records[i].Name)
		seen[name]++
		s.records[i].Count = seen[name]
	}
}

// cooccurrences counts the batches both names appear in.
func cooccurrences(a, b map[string]bool) int {
	if len(a) > len(b) {
		a, b = b, a
	}
	n := 0
	for batch := range a {
		if b[batch] {
			n++
		}
	}
	return n
}
