package webapp

import (
	"sort"
	"strings"
)

// Name OCR drifts by a character or two every capture ("平安颂" came back as
// "平安顿" and "平安额" on consecutive days), and the per-name matcher cannot fix
// it: scoring each name independently against the roster has to pick a
// threshold, and no threshold exists. The pairs that must merge score 0.45-0.95,
// while "每月冲一万" vs "每月冲两万" - two different people - scores 0.95, the top
// of that range. That is why the auto-merge bar sits at 0.96, above the 0.95 cap
// ScoreName puts on non-identical names: fuzzy auto-merge is switched off
// entirely, and every drifted reading becomes a new person instead. Three
// captures produced 92 distinct names for a 73-person roster that way.
//
// Resolving the batch as a whole breaks the tie that scoring one name at a time
// cannot. The roster and the batch are near-identical sets, so the names are
// matched one-to-one: every name that matches the roster exactly claims its
// entry first, and only the leftovers compete for what remains. "每月冲一万" and
// "每月冲两万" both read correctly and both lock onto themselves, so neither is
// ever a candidate for the other; when one of them is misread, the other has
// already taken its own entry and the misreading can only land on the right one.
const (
	// batchAssignFloor is the similarity a leftover name needs before it may
	// claim a leftover roster entry. Observed drift pairs score 0.62 and up
	// (with a few heavily mangled outliers around 0.45 left for a human), and
	// across the 2628 pairs of genuinely different people on the 73-name roster
	// only 4 reach 0.62 at all - all of them protected by the exact-match lock,
	// since both members are read correctly and claim themselves. Dropping to
	// 0.45 would buy 3 more merges and pull 3 more real-people pairs into range,
	// which is the wrong trade: a wrong merge silently books one player's counts
	// onto another and the alias persists, while a missed one shows up as a new
	// name and is reported below.
	batchAssignFloor = 0.62
	// batchSuggestFloor is where a pair stops being worth mentioning. Pairs
	// between here and batchAssignFloor are reported, not merged, so a mangled
	// reading is flagged the day it happens instead of quietly becoming the
	// 20th phantom member.
	batchSuggestFloor = 0.40
)

// NameAssignment is one leftover OCR name paired with a leftover roster entry.
// Applied is false for a pair that scored too low to merge automatically and is
// only being reported for a human to confirm.
type NameAssignment struct {
	Raw       string
	Canonical string
	Score     float64
	Applied   bool
}

// ReconcileBatchNames resolves a whole capture's names against the roster as a
// one-to-one assignment and registers the winners as aliases, so the subsequent
// per-record writes resolve exactly and the audit trail records raw -> canonical
// with the score. Returns the assignments it made, in descending score order.
func (s *Store) ReconcileBatchNames(rawNames []string) []NameAssignment {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Names that already resolve exactly consume their roster entry up front.
	taken := make(map[string]bool, len(rawNames))
	type pending struct {
		raw  string
		norm string
	}
	leftovers := make([]pending, 0, len(rawNames))
	seen := make(map[string]bool, len(rawNames))
	for _, raw := range rawNames {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		norm := normalizeName(raw)
		if norm == "" {
			continue
		}
		if canonical, ok := s.aliasToCanonical[norm]; ok && canonical != "" {
			taken[canonical] = true
			continue
		}
		if seen[norm] {
			// The same misreading twice in one capture: one entry is all it can
			// claim, so the duplicate stays a new person.
			continue
		}
		seen[norm] = true
		leftovers = append(leftovers, pending{raw: raw, norm: norm})
	}
	if len(leftovers) == 0 {
		return nil
	}

	free := make([]string, 0, len(s.nameCounter))
	for candidate := range s.nameCounter {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || taken[candidate] {
			continue
		}
		free = append(free, candidate)
	}
	if len(free) == 0 {
		return nil
	}
	// Map iteration order is random; sort so the same input always assigns the
	// same way.
	sort.Strings(free)

	type pair struct {
		leftover int
		roster   int
		score    float64
	}
	pairs := make([]pair, 0, len(leftovers)*len(free))
	for i, l := range leftovers {
		for j, r := range free {
			if score := scoreName(l.norm, normalizeName(r)); score >= batchSuggestFloor {
				pairs = append(pairs, pair{leftover: i, roster: j, score: score})
			}
		}
	}
	sort.Slice(pairs, func(a, b int) bool {
		if pairs[a].score != pairs[b].score {
			return pairs[a].score > pairs[b].score
		}
		if pairs[a].leftover != pairs[b].leftover {
			return pairs[a].leftover < pairs[b].leftover
		}
		return pairs[a].roster < pairs[b].roster
	})

	usedLeftover := make([]bool, len(leftovers))
	usedRoster := make([]bool, len(free))
	var out []NameAssignment
	applied := 0
	for _, p := range pairs {
		if usedLeftover[p.leftover] || usedRoster[p.roster] {
			continue
		}
		// Claim both slots either way: a reported-only pair has already beaten
		// every higher-scoring option, so leaving its slots open would only let a
		// worse pair take them.
		usedLeftover[p.leftover] = true
		usedRoster[p.roster] = true
		assignment := NameAssignment{
			Raw:       leftovers[p.leftover].raw,
			Canonical: free[p.roster],
			Score:     p.score,
			Applied:   p.score >= batchAssignFloor,
		}
		if assignment.Applied {
			s.upsertAliasLocked(assignment.Raw, assignment.Canonical, p.score)
			applied++
		}
		out = append(out, assignment)
	}
	if applied > 0 {
		// The aliases are what the following AddWithBatch calls read; persist them
		// even if this capture ends up storing nothing.
		_ = s.saveLocked()
	}
	return out
}
