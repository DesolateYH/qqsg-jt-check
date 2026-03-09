package webapp

import "testing"

func TestNormalizeText(t *testing.T) {
	in := "\n 张三  \n\nabc 123 \n"
	got := normalizeText(in)
	want := "张三\nabc 123"
	if got != want {
		t.Fatalf("normalize mismatch: %q != %q", got, want)
	}
}

func TestExtractName(t *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"玩家A 100\n", "玩家A"},
		{"hello_01 test", "hello_01"},
		{"   ", "unknown"},
	}
	for _, c := range cases {
		if got := extractName(c.text); got != c.want {
			t.Fatalf("extract failed: %q => %q, want %q", c.text, got, c.want)
		}
	}
}
