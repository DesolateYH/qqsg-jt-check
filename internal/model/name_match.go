package model

import (
	"strings"
	"unicode/utf8"
)

func NormalizeName(name string) string {
	s := CleanName(name)
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == 12288:
			continue
		case r >= 65281 && r <= 65374:
			r = r - 65248
		}
		if ShouldDropRune(r) {
			continue
		}
		switch r {
		case '0':
			r = 'o'
		case '1':
			r = 'l'
		case '5':
			r = 's'
		case '8':
			r = 'b'
		}
		b.WriteRune(r)
	}
	return b.String()
}

func ShouldDropRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\r', '-', '_', '.', ',', '，', '。', '·', '•', '/', '\\', '\'', '"', '\u2018', '\u2019', '\u201c', '\u201d', '(', ')', '\uff08', '\uff09':
		return true
	default:
		return false
	}
}

func ScoreName(left, right string) float64 {
	if left == "" || right == "" {
		return 0
	}
	if left == right {
		return 1
	}
	lr := []rune(left)
	rr := []rune(right)
	maxLen := len(lr)
	if len(rr) > maxLen {
		maxLen = len(rr)
	}
	if maxLen == 0 {
		return 0
	}
	dist := LevenshteinRunes(lr, rr)
	score := 1 - float64(dist)/float64(maxLen)
	if len(lr) > 0 && len(rr) > 0 && lr[0] == rr[0] {
		score += 0.08
	}
	if len(lr) > 0 && len(rr) > 0 && lr[len(lr)-1] == rr[len(rr)-1] {
		score += 0.12
	}
	if utf8.RuneCountInString(left) == utf8.RuneCountInString(right) {
		score += 0.05
	}
	// Cap non-identical pairs below 1.0: only left==right (handled above)
	// returns a perfect score. This prevents same-length names that differ by
	// a single middle character (e.g. "每月冲一万" vs "每月冲两万") from
	// collecting enough position/length bonuses to reach 1.0 and being treated
	// as the same person.
	if score > 0.95 {
		return 0.95
	}
	if score < 0 {
		return 0
	}
	return score
}

func LevenshteinRunes(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			curr[j] = MinInt(del, ins, sub)
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}

func MinInt(a, b, c int) int {
	if a <= b && a <= c {
		return a
	}
	if b <= a && b <= c {
		return b
	}
	return c
}

// decorationRunes are characters always stripped from player names regardless
// of position — typically OCR-introduced ornaments or kaomoji punctuation.
// Note: '·' (U+00B7) and '•' (U+2022) are intentionally duplicated here
// and in ShouldDropRune so CleanName callers that bypass NormalizeName still
// strip them.
var decorationRunes = map[rune]bool{
	'、': true, '《': true, '》': true, '「': true, '」': true,
	'『': true, '』': true, '【': true, '】': true, '〈': true, '〉': true,
	'…': true, '・': true, '·': true, '•': true, '～': true, '~': true,
	'|': true, '‖': true, '※': true,
	'★': true, '☆': true, '◇': true, '◆': true, '○': true, '●': true,
	'□': true, '■': true, '△': true, '▲': true, '▽': true, '▼': true,
}

// ocrTailRunes are characters that PaddleOCR commonly mis-reads from noise
// pixels at the start/end of a name. Stripped only at the boundaries when the
// name contains Han ideographs.
var ocrTailRunes = map[rune]bool{
	'i': true, 'I': true, 'l': true, '1': true, '0': true, 'o': true, 'O': true,
}

func isHiraganaOrKatakana(r rune) bool {
	return (r >= 0x3040 && r <= 0x309F) || (r >= 0x30A0 && r <= 0x30FF)
}

func hasHan(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF {
			return true
		}
	}
	return false
}

// CleanName strips decorative symbols, kana, and short OCR-noise tails from a
// player name. Idempotent. Returns the trimmed input unchanged when cleaning
// would produce an empty string (e.g. names made entirely of decoration).
func CleanName(name string) string {
	// Step 1: full-width → half-width.
	var fw strings.Builder
	fw.Grow(len(name))
	for _, r := range name {
		switch {
		case r == 0x3000:
			fw.WriteRune(' ')
		case r >= 0xFF01 && r <= 0xFF5E:
			fw.WriteRune(r - 0xFEE0)
		default:
			fw.WriteRune(r)
		}
	}
	s := strings.TrimSpace(fw.String()) // Step 2
	if s == "" {
		return ""
	}
	preserved := s

	// Step 3: strip decoration runes + kana anywhere.
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if decorationRunes[r] || isHiraganaOrKatakana(r) {
			continue
		}
		sb.WriteRune(r)
	}
	s = sb.String()

	// Step 4: trim space + trim leading/trailing _ -.
	s = strings.TrimSpace(s)
	s = strings.TrimFunc(s, func(r rune) bool { return r == '_' || r == '-' })

	// Step 5: OCR short-tail stripping when the string contains Han.
	if hasHan(s) {
		runes := []rune(s)
		// Leading run.
		lead := 0
		for lead < len(runes) && ocrTailRunes[runes[lead]] {
			lead++
		}
		if lead >= 1 && lead <= 2 {
			runes = runes[lead:]
		}
		// Trailing run, computed against the (possibly already trimmed) prefix.
		tail := 0
		for tail < len(runes) && ocrTailRunes[runes[len(runes)-1-tail]] {
			tail++
		}
		if tail >= 1 && tail <= 2 {
			runes = runes[:len(runes)-tail]
		}
		s = string(runes)
	}

	// Step 6: fallback when cleaning nuked all content.
	if s == "" {
		return preserved
	}
	return s
}
