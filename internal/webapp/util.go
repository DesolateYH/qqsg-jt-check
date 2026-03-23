package webapp

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type ParsedRecord struct {
	Name  string
	Count string
}

func ParseOCRRecords(text string) []ParsedRecord {
	var results []ParsedRecord

	// Normalize spaces
	text = strings.ReplaceAll(text, "\r", "\n")

	// Regex to find Name followed by Number
	// Assuming Name doesn't start with digits, but can contain them?
	// Common format: "Name 123" or "Name 123 Name 456"
	// Let's try to match (Name) (Space) (Number)
	// Name can be anything except pure digits.
	// Number is digits.

	// A more robust regex:
	// ([^\d\s]+[\p{Han}\w\p{P}]*)\s+(\d+)
	// Or simply split by whitespace and look for number tokens.
	// If a token is a number, the previous token(s) might be the name.

	// Strategy: Tokenize by whitespace.
	// Iterate tokens. If token is number, previous token is name.
	// If multiple names before number? e.g. "My Name 123" -> Name="My Name"?
	// This is risky.
	// Let's assume names don't contain spaces for now, or use the regex approach.
	// The user input example: "《嫣然 23 _青柠味 22"
	// "《嫣然" is name, "23" is count.
	// "_青柠味" is name, "22" is count.
	// So (Name) (Number) seems consistent.

	// Updated regex to capture names with punctuation and more characters
	// The pattern matches:
	// 1. One or more non-whitespace, non-digit characters (for the name)
	// 2. One or more whitespace characters
	// 3. One or more digits (for the count)
	// This assumes the name ends before the whitespace that precedes the number.
	re := regexp.MustCompile(`([^\s]+)\s+(\d+)`)
	matches := re.FindAllStringSubmatch(text, -1)

	// Regex to identify timestamps to exclude
	// e.g., 2026-03-10 23:14:18
	timeRe := regexp.MustCompile(`\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}`)

	for _, match := range matches {
		if len(match) == 3 {
			name := strings.TrimSpace(match[1])
			count := strings.TrimSpace(match[2])

			// Filter out if name is part of a timestamp
			if timeRe.MatchString(name) || strings.Contains(name, ":") {
				// Timestamps often contain colons, names usually don't (unless weird names)
				// If name looks like a time part "23:14:18", skip it.
				if strings.Count(name, ":") >= 1 {
					continue
				}
				// If name is date part "2026-03-10", skip it.
				if regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(name) {
					continue
				}
			}

			// Filter out common noise
			// We relax the filter to allow more names

			// Format name: keep only valid characters (Chinese, alphanumeric, common punctuation)
			// Prefer Chinese characters for name

			// Strategy:
			// 1. Extract all Chinese characters
			// 2. If Chinese exists, use it as the primary name
			// 3. If no Chinese, use the original name (fallback)

			var chineseBuilder strings.Builder
			for _, r := range name {
				if r >= 0x4e00 && r <= 0x9fff {
					chineseBuilder.WriteRune(r)
				}
			}
			chineseName := chineseBuilder.String()

			if chineseName != "" {
				name = chineseName
			} else {
				// Fallback to original logic if no Chinese found
				if len(name) < 2 {
					// Check if it contains at least one non-punctuation char
					hasContent := false
					for _, r := range name {
						if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r > 127 {
							hasContent = true
							break
						}
					}
					if !hasContent {
						continue
					}
				}
			}

			// Remove trailing digits from name if it looks like a merged number?
			// No, users might have numbers in names.

			results = append(results, ParsedRecord{
				Name:  name,
				Count: count,
			})
		}
	}
	return results
}

func isChinese(str string) bool {
	for _, r := range str {
		if r >= 0x4e00 && r <= 0x9fff {
			return true
		}
	}
	return false
}

func newID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return time.Now().Format("20060102150405.000000000") + "-" + hex.EncodeToString(b[:])
}

func intToString(v int) string {
	return strconv.Itoa(v)
}

func csvEscape(s string) string {
	if strings.ContainsAny(s, "\",\n\r") {
		return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
	}
	return s
}
