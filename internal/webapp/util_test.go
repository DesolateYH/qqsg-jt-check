package webapp

import (
	"testing"
)

func TestCSVAndIDUtils(t *testing.T) {
	id1 := newID()
	id2 := newID()
	if id1 == id2 || id1 == "" || id2 == "" {
		t.Fatalf("id generation failed")
	}
	if got := intToString(42); got != "42" {
		t.Fatalf("intToString failed")
	}
	if got := csvEscape("a,b"); got != "\"a,b\"" {
		t.Fatalf("csvEscape failed")
	}
}
