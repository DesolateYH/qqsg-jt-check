package model

import "testing"

func TestCalcChangeCount(t *testing.T) {
	tests := []struct {
		name     string
		current  string
		previous string
		want     int
	}{
		{"no previous", "5", "", 0},
		{"equal", "5", "5", 0},
		{"increase", "7", "5", 2},
		{"decrease", "5", "8", 3},
		{"whitespace tolerated", " 7 ", " 5 ", 2},
		{"unparseable current", "abc", "5", 0},
		{"unparseable previous", "5", "abc", 0},
		{"both zero", "0", "0", 0},
		{"negative diff direction", "10", "3", 7},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CalcChangeCount(tc.current, tc.previous)
			if got != tc.want {
				t.Fatalf("CalcChangeCount(%q, %q) = %d, want %d",
					tc.current, tc.previous, got, tc.want)
			}
		})
	}
}
