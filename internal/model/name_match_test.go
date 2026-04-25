package model

import "testing"

func TestCleanName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"strips_brackets_and_jp_comma", "《、嫣然", "嫣然"},
		{"strips_kana_and_jp_comma", "メ馍、蘿へ", "馍蘿"},
		{"strips_leading_and_trailing_i", "i琴师i", "琴师"},
		{"strips_double_digit_tail", "七眠11", "七眠"},
		{"strips_single_digit_tail", "枕酒为后1", "枕酒为后"},
		{"strips_single_letter_tail", "北海怪兽i", "北海怪兽"},
		{"strips_zero_tail", "指尖谈柔情0", "指尖谈柔情"},
		{"strips_ellipsis_and_pipe", "…茉婚|", "茉婚"},
		{"strips_trailing_jp_comma", "自由大徒、", "自由大徒"},
		{"keeps_4digit_id", "伟伟4188", "伟伟4188"},
		{"keeps_long_latin_prefix", "AlwAys小艾", "AlwAys小艾"},
		{"keeps_pure_latin_name", "Mumahaha", "Mumahaha"},
		{"keeps_inner_latin", "三国high爷", "三国high爷"},
		{"keeps_pure_chinese", "每月冲一万", "每月冲一万"},
		{"empty_input_stays_empty", "", ""},
		{"all_decoration_falls_back", "、《》…", "、《》…"},
		{"all_kana_falls_back", "メへ", "メへ"},
		{"trims_leading_underscore", "_琴师_", "琴师"},
		{"keeps_3plus_tail_unchanged", "001琴师100", "001琴师100"},
		{"strips_only_one_side_when_other_is_long", "001琴师i", "001琴师"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := CleanName(c.in)
			if got != c.want {
				t.Fatalf("CleanName(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestCleanName_Idempotent(t *testing.T) {
	inputs := []string{
		"《、嫣然", "メ馍、蘿へ", "i琴师i", "七眠11", "枕酒为后1",
		"北海怪兽i", "指尖谈柔情0", "…茉婚|", "自由大徒、",
		"伟伟4188", "AlwAys小艾", "Mumahaha", "三国high爷",
		"每月冲一万", "", "、《》…", "メへ", "001琴师i",
		"_琴师_", "001琴师100",
	}
	for _, in := range inputs {
		once := CleanName(in)
		twice := CleanName(once)
		if once != twice {
			t.Fatalf("not idempotent: %q -> %q -> %q", in, once, twice)
		}
	}
}

func TestNormalizeName_AfterCleanName(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"strips_jp_bracket", "《嫣然", "嫣然"},
		{"strips_letter_tail_then_lowercase", "i琴师I", "琴师"},
		{"keeps_4digit_id_with_confusable_map", "伟伟4188", "伟伟4lbb"},
		{"strips_kana_and_jp_comma", "メ馍、蘿へ", "馍蘿"},
		{"mixed_case_latin_lowercased_after_clean", "AlwAys小艾", "always小艾"},
		{"empty_stays_empty", "", ""},
		{"all_decoration_stays_unchanged", "、《》…", "、《》…"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := NormalizeName(c.in)
			if got != c.want {
				t.Fatalf("NormalizeName(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
