package model

import (
	"crypto/rand"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"
)

func NewID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return time.Now().Format("20060102150405.000000000") + "-" + hex.EncodeToString(b[:])
}

func MatchName(name, q string, fuzzy bool) bool {
	if q == "" {
		return true
	}
	if fuzzy {
		return strings.Contains(strings.ToLower(name), strings.ToLower(q))
	}
	return name == q
}

func TryParseInt(s string) (int, bool) {
	val, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return val, true
}

func CalcUnchangedStreak(records []Record) int {
	if len(records) == 0 {
		return 0
	}
	streak := 1
	base := strings.TrimSpace(records[0].OCRText)
	for i := 1; i < len(records); i++ {
		if strings.TrimSpace(records[i].OCRText) != base {
			break
		}
		streak++
	}
	return streak
}

func HasUnchangedRecentBatches(records []Record, required int) bool {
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

func CalcChangeCount(currentOCR, previousOCR string) int {
	if strings.TrimSpace(previousOCR) == "" {
		return 0
	}
	curr, okCurr := TryParseInt(currentOCR)
	prev, okPrev := TryParseInt(previousOCR)
	if !okCurr || !okPrev {
		return 0
	}
	if curr >= prev {
		return curr - prev
	}
	return prev - curr
}

func CalcLastChangeAt(records []Record) time.Time {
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

func PersonStatusRank(item PersonSummary) int {
	if item.PreviousBatch == "" {
		return 0
	}
	if item.NoChange {
		return 1
	}
	return 2
}

func SortRecords(items []Record, sortBy, order string) {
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
			leftNum, leftOK := TryParseInt(items[i].OCRText)
			rightNum, rightOK := TryParseInt(items[j].OCRText)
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

func SortPeople(items []PersonSummary, sortBy, order string) {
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
			li, lok := TryParseInt(items[i].CurrentBatch)
			ri, rok := TryParseInt(items[j].CurrentBatch)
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
			li, lok := TryParseInt(items[i].PreviousBatch)
			ri, rok := TryParseInt(items[j].PreviousBatch)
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
	case "unchanged_streak":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].UnchangedStreak == items[j].UnchangedStreak {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].UnchangedStreak < items[j].UnchangedStreak
			}
			return items[i].UnchangedStreak > items[j].UnchangedStreak
		})
	case "change_count":
		sort.SliceStable(items, func(i, j int) bool {
			if items[i].ChangeCount == items[j].ChangeCount {
				if asc {
					return items[i].Name < items[j].Name
				}
				return items[i].Name > items[j].Name
			}
			if asc {
				return items[i].ChangeCount < items[j].ChangeCount
			}
			return items[i].ChangeCount > items[j].ChangeCount
		})
	case "no_change":
		sort.SliceStable(items, func(i, j int) bool {
			leftRank := PersonStatusRank(items[i])
			rightRank := PersonStatusRank(items[j])

			if order == "changed_first" {
				if leftRank == 2 && rightRank != 2 {
					return true
				}
				if rightRank == 2 && leftRank != 2 {
					return false
				}
			} else if order == "unchanged_first" {
				if leftRank == 1 && rightRank != 1 {
					return true
				}
				if rightRank == 1 && leftRank != 1 {
					return false
				}
			} else if order == "first_record_first" {
				if leftRank == 0 && rightRank != 0 {
					return true
				}
				if rightRank == 0 && leftRank != 0 {
					return false
				}
			} else {
				if leftRank != rightRank {
					if asc {
						return leftRank < rightRank
					}
					return leftRank > rightRank
				}
			}

			if !items[i].LastUpdated.Equal(items[j].LastUpdated) {
				return items[i].LastUpdated.After(items[j].LastUpdated)
			}
			if asc {
				return items[i].Name < items[j].Name
			}
			return items[i].Name > items[j].Name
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
