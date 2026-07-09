package main

import "testing"

// Regression: rows with a recognized number are real players and must never
// be dropped by name-shape noise filters (a full run once returned 72 of 75
// people because digit-only and symbol-only names were filtered out).
func TestIsNoiseRow(t *testing.T) {
	cases := []struct {
		name, number string
		noise        bool
	}{
		// the three players that were being dropped
		{"198888802", "17", false}, // pure-digit name WITH number = real player
		{"1992", "18", false},      // year-like name WITH number = real player
		{"___", "17", false},       // symbol-only name WITH number = real player
		{"", "17", false},          // unreadable name WITH number = placeholder later
		// normal rows
		{"桔子果酱", "10", false},
		{"冷xx", "18", false},
		// noise rows (no number)
		{"", "", true},
		{"1111111", "", true}, // watermark fragment
		{"、", "", true},       // single punctuation
		{"__--", "", true},    // punctuation run
		{"电", "", true},       // single char
		// timestamp header
		{"2026-07-09", "22:56:22", true},
		{"2026-02-11", "", true},
	}
	for _, c := range cases {
		if got := isNoiseRow(c.name, c.number); got != c.noise {
			t.Errorf("isNoiseRow(%q, %q) = %v, want %v", c.name, c.number, got, c.noise)
		}
	}
}
