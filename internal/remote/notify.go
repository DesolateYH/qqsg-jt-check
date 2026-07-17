package remote

import (
	"sort"
	"strings"

	"qqsg-jt-check/internal/model"
)

// unchangedPerson is one row of the group-notify message.
type unchangedPerson struct {
	Name   string
	Count  string
	Streak int
}

// UnchangedPeople returns the latest batch ID (the batch of the most recently
// created record) and the people whose latest record is in that batch with a
// count equal to their previous record's, sorted by streak desc then name asc.
func (s *Store) UnchangedPeople() (string, []unchangedPerson) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if len(s.records) == 0 {
		return "", nil
	}

	grouped := make(map[string][]model.Record, 256)
	latestBatch := s.records[0].BatchID
	latestAt := s.records[0].CreatedAt
	for i := range s.records {
		r := s.records[i]
		grouped[r.Name] = append(grouped[r.Name], r)
		if r.CreatedAt.After(latestAt) {
			latestAt = r.CreatedAt
			latestBatch = r.BatchID
		}
	}

	var people []unchangedPerson
	for name, records := range grouped {
		sort.SliceStable(records, func(i, j int) bool {
			return records[i].CreatedAt.After(records[j].CreatedAt)
		})
		latest := records[0]
		if latest.BatchID != latestBatch || len(records) < 2 {
			continue
		}
		current := strings.TrimSpace(latest.OCRText)
		previous := strings.TrimSpace(records[1].OCRText)
		if previous == "" || current != previous {
			continue
		}
		people = append(people, unchangedPerson{
			Name:   name,
			Count:  current,
			Streak: model.CalcUnchangedStreak(records),
		})
	}

	sort.SliceStable(people, func(i, j int) bool {
		if people[i].Streak != people[j].Streak {
			return people[i].Streak > people[j].Streak
		}
		return people[i].Name < people[j].Name
	})
	return latestBatch, people
}
