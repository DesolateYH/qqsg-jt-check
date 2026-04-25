# 名字清洗与匹配键归一化 — 实施 Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 让 OCR 入库的玩家名字自动剥掉装饰符号 (`、《》…|・·•` + 假名) 与 1-2 个孤立 OCR 噪音字符 (`i/I/l/1/0/o/O`)，老 records.json 不动也能与新名字匹配上。

**Architecture:** 新增 `model.CleanName` 做展示清洗；`model.NormalizeName` 内部第一步调用 `CleanName` 后，老数据查询时即时清洗即可命中新名字；`Store.Load` 用当前 `normalizeName` 重算 alias 索引键，自动适配 NormalizeName 升级。

**Tech Stack:** Go 1.x，`testing`，`encoding/json`，`os`。

参考 spec: `docs/superpowers/specs/2026-04-26-name-cleaning-normalization-design.md`

---

## File Structure

| 文件 | 动作 | 责任 |
|---|---|---|
| `internal/model/name_match.go` | 修改 | 新增 `CleanName`；`NormalizeName` 在最前调 `CleanName` |
| `internal/model/name_match_test.go` | **新建** | `CleanName` 表驱动测试（含幂等）+ 4 个 NormalizeName 新案例 |
| `internal/webapp/util.go` | 修改 | `ParseOCRRecords` / `ParseOCRRecordsWithBoxes` 末尾对每条 `Name` 应用 `CleanName` |
| `internal/webapp/util_test.go` | 修改 | 加 1 个集成 case 验证 OCR 清洗 |
| `internal/webapp/store.go` | 修改 | `Load()` 的 alias 加载循环用当前 `normalizeName(alias.AliasName)` 重算 key |
| `internal/webapp/store_test.go` | 修改 | 加 1 个 `TestLoadRekeysAliases`、1 个 `TestResolveCanonical_OldNameMatchesNew` |

不改: `internal/webapp/name_match.go`（薄包装层）、`internal/webapp/handlers.go`（调用 ParseOCRRecords，自动受益于 util.go 的改动）、`internal/webapp/ocr_accuracy_test.go`（沿用现有框架，最后跑一次记录基线）

---

## Task 1: 实现 CleanName 函数

**Files:**
- Create: `internal/model/name_match_test.go`
- Modify: `internal/model/name_match.go` (在文件末尾新增 `CleanName`)

- [ ] **Step 1.1: 新建测试文件并写表驱动用例**

新建 `internal/model/name_match_test.go`:

```go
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
		{"strips_3plus_tail_no_keep_unchanged", "001琴师100", "001琴师100"},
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
	}
	for _, in := range inputs {
		once := CleanName(in)
		twice := CleanName(once)
		if once != twice {
			t.Fatalf("not idempotent: %q -> %q -> %q", in, once, twice)
		}
	}
}
```

- [ ] **Step 1.2: 跑测试确认失败**

```bash
go test ./internal/model/ -run TestCleanName -v
```

预期: `undefined: CleanName` 编译失败。

- [ ] **Step 1.3: 实现 CleanName**

在 `internal/model/name_match.go` 文件末尾追加（`MinInt` 函数之后）:

```go
// decorationRunes are characters always stripped from player names regardless
// of position — typically OCR-introduced ornaments or kaomoji punctuation.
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
```

- [ ] **Step 1.4: 跑测试确认通过**

```bash
go test ./internal/model/ -run TestCleanName -v
```

预期: `TestCleanName` 全部 20 个子用例通过；`TestCleanName_Idempotent` 通过。

- [ ] **Step 1.5: Commit**

```bash
git add internal/model/name_match.go internal/model/name_match_test.go
git commit -m "$(cat <<'EOF'
feat(model): add CleanName for stripping OCR decorations and noise tails

Strips 、《》「」『』【】〈〉…・·•～|‖※ + 形 symbols, hiragana/katakana,
and 1-2 char OCR-noise tails (i/I/l/1/0/o/O) when name contains Han.
Idempotent; falls back to original when cleaning empties the string.
EOF
)"
```

---

## Task 2: 把 CleanName 接入 NormalizeName

**Files:**
- Modify: `internal/model/name_match.go:8-38` (NormalizeName)
- Modify: `internal/model/name_match_test.go` (加新案例 + 现有用例更新)

- [ ] **Step 2.1: 加 NormalizeName 测试**

在 `internal/model/name_match_test.go` 末尾追加:

```go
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
		{"empty_stays_empty", "", ""},
		{"all_decoration_falls_back_then_normalizes", "、《》…", "、《》…"},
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
```

- [ ] **Step 2.2: 跑测试确认前 4 个案例失败**

```bash
go test ./internal/model/ -run TestNormalizeName_AfterCleanName -v
```

预期: 至少 `strips_jp_bracket`、`strips_letter_tail_then_lowercase`、`strips_kana_and_jp_comma` 失败 (分别期望 `嫣然`/`琴师`/`馍蘿`，但当前 `NormalizeName` 不剥这些字符)。

- [ ] **Step 2.3: 修改 NormalizeName**

`internal/model/name_match.go:8-13` 改成:

```go
func NormalizeName(name string) string {
	s := CleanName(name)
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return ""
	}
```

完整改后函数 (`internal/model/name_match.go:8-38`):

```go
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
```

- [ ] **Step 2.4: 跑测试确认全部通过**

```bash
go test ./internal/model/ -v
```

预期: `TestNormalizeName_AfterCleanName` 全 6 案例通过；之前的 `TestCleanName` / `TestCleanName_Idempotent` 仍通过。

- [ ] **Step 2.5: 跑现有 webapp 测试，确认未回归**

```bash
go test ./internal/webapp/ -run TestStore -v
```

预期: 全绿。如果 `TestStoreNameNormalizationAndMerge` 等用例失败，看具体哪条 — 大概率是 fixture 名字含装饰符导致预期 canonical 名变了，按实际行为更新 fixture（不是修 CleanName）。

- [ ] **Step 2.6: Commit**

```bash
git add internal/model/name_match.go internal/model/name_match_test.go
git commit -m "$(cat <<'EOF'
feat(model): wire CleanName into NormalizeName

NormalizeName now strips decorations and OCR-noise tails before lowercasing
and applying the digit-confusable map, so old records with bracket-style
decorations (《嫣然) match new clean names (嫣然) without storage migration.
EOF
)"
```

---

## Task 3: OCR 入库前应用 CleanName

**Files:**
- Modify: `internal/webapp/util.go` (在 `ParseOCRRecordsWithBoxes` 和 `ParseOCRRecords` 末尾应用 CleanName)
- Modify: `internal/webapp/util_test.go` (加 1 个集成 case)

- [ ] **Step 3.1: 加测试 — 验证 OCR 解析后名字已被清洗**

在 `internal/webapp/util_test.go` 末尾追加:

```go
func TestParseOCRRecordsWithBoxes_AppliesCleanName(t *testing.T) {
	items := []OCRItem{
		{Text: "《嫣然", Confidence: 0.95, Box: mkRect(50, 40, 200, 60)},
		{Text: "40", Confidence: 0.92, Box: mkRect(400, 40, 450, 60)},
		{Text: "i琴师i", Confidence: 0.88, Box: mkRect(50, 100, 200, 120)},
		{Text: "33", Confidence: 0.97, Box: mkRect(400, 100, 450, 120)},
	}
	got := ParseOCRRecordsWithBoxes(items)
	want := []struct{ Name, Count string }{
		{"嫣然", "40"},
		{"琴师", "33"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d", len(got), len(want))
	}
	for i, w := range want {
		if got[i].Name != w.Name || got[i].Count != w.Count {
			t.Errorf("row %d: got (%q,%q), want (%q,%q)", i, got[i].Name, got[i].Count, w.Name, w.Count)
		}
	}
}

func TestParseOCRRecords_AppliesCleanName(t *testing.T) {
	text := "《嫣然 40\ni琴师i 33\n"
	got := ParseOCRRecords(text)
	want := []ParsedRecord{
		{Name: "嫣然", Count: "40"},
		{Name: "琴师", Count: "33"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
```

- [ ] **Step 3.2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run "TestParseOCRRecords.*_AppliesCleanName" -v
```

预期: 两个新用例失败 — 当前 ParseOCR* 函数不调 CleanName，会得到 `《嫣然` / `i琴师i` 而非 `嫣然` / `琴师`。

- [ ] **Step 3.3: 在 util.go 应用 CleanName**

`internal/webapp/util.go` 顶部 import 块加入 `qqsg-jt-check/internal/model`:

```go
import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"qqsg-jt-check/internal/model"
)
```

在 `ParseOCRRecordsWithBoxes` 末尾 `return results` 之前替换。当前代码 (`util.go:120`):

```go
		results = append(results, ParsedRecord{
			Name:            name,
			Count:           row[countIdx].text,
			NameBox:         nameBox,
			CountBox:        row[countIdx].box,
			NameConfidence:  confAvg,
			CountConfidence: row[countIdx].confidence,
		})
	}
	return results
}
```

改为先做清洗再 append:

```go
		cleanedName := model.CleanName(name)
		results = append(results, ParsedRecord{
			Name:            cleanedName,
			Count:           row[countIdx].text,
			NameBox:         nameBox,
			CountBox:        row[countIdx].box,
			NameConfidence:  confAvg,
			CountConfidence: row[countIdx].confidence,
		})
	}
	return results
}
```

在 `ParseOCRRecords` 里同理 (`util.go:198-210`):

```go
	for _, match := range matches {
		if len(match) == 3 {
			name := strings.TrimSpace(match[1])
			count := strings.TrimSpace(match[2])
			if !isValidParsedName(name) {
				continue
			}
			results = append(results, ParsedRecord{
				Name:  model.CleanName(name),
				Count: count,
			})
		}
	}
```

- [ ] **Step 3.4: 跑新测试和原有测试都通过**

```bash
go test ./internal/webapp/ -run TestParseOCR -v
```

预期: `TestParseOCRRecordsWithBoxes`、`TestParseOCRRecordsWithBoxesSkipsRowsWithoutDigit`、`TestParseOCRRecords`、`TestParseOCRRecordsWithBoxes_AppliesCleanName`、`TestParseOCRRecords_AppliesCleanName` 全绿。

如果原有用例（如 `TestParseOCRRecordsWithBoxes` 用 "李四"/"张三"）失败 — 这些纯中文名 CleanName 不动，断言不会变。如果意外失败说明 CleanName 误伤纯中文，回 Task 1 修。

- [ ] **Step 3.5: Commit**

```bash
git add internal/webapp/util.go internal/webapp/util_test.go
git commit -m "$(cat <<'EOF'
feat(webapp): clean OCR-parsed names before persistence

Both ParseOCRRecordsWithBoxes and ParseOCRRecords now run model.CleanName
on every name before returning, so records.json stores 嫣然 instead of
《嫣然 and 琴师 instead of i琴师i.
EOF
)"
```

---

## Task 4: Store.Load 自动 rekey alias 表

**Files:**
- Modify: `internal/webapp/store.go:67-73` (alias 加载循环)
- Modify: `internal/webapp/store_test.go` (新增 2 个测试)

- [ ] **Step 4.1: 加 TestLoadRekeysAliases**

在 `internal/webapp/store_test.go` 末尾追加:

```go
func TestLoadRekeysAliases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")

	// Persist a store snapshot whose aliases use a stale NormalizedName
	// (computed before CleanName was added).
	persisted := model.PersistedData{
		Records: []Record{
			{ID: "r1", Name: "《嫣然", OCRText: "40", Count: 1,
				CreatedAt: time.Now(), UpdatedAt: time.Now()},
		},
		Aliases: []NameAlias{
			{
				AliasName:      "《嫣然",
				NormalizedName: "《嫣然", // stale: pre-CleanName key
				CanonicalName:  "《嫣然",
				HitCount:       3,
				LastScore:      1.0,
				UpdatedAt:      time.Now(),
			},
		},
	}
	b, err := json.Marshal(persisted)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	freshNorm := normalizeName("《嫣然") // expect "嫣然"
	if freshNorm == "" {
		t.Fatalf("normalizeName empty")
	}
	canonical, ok := s.aliasToCanonical[freshNorm]
	if !ok {
		t.Fatalf("alias not rekeyed: aliasToCanonical[%q] missing", freshNorm)
	}
	if canonical != "《嫣然" {
		t.Fatalf("canonical = %q, want %q", canonical, "《嫣然")
	}
	// Stale key should be gone.
	if _, ok := s.aliasToCanonical["《嫣然"]; ok {
		t.Fatalf("stale alias key %q still present", "《嫣然")
	}
}

func TestResolveCanonical_OldNameMatchesNew(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")
	s := NewStore(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	// Step 1: insert a record under the OLD bracketed name.
	if _, err := s.AddRecord("《嫣然", "40", "/tmp/a.png"); err != nil {
		t.Fatalf("add 1: %v", err)
	}
	// Step 2: insert what OCR would now produce — the cleaned name.
	added, err := s.AddRecord("嫣然", "41", "/tmp/b.png")
	if err != nil {
		t.Fatalf("add 2: %v", err)
	}
	// AddRecord should have routed the new name through alias-merge to the
	// existing canonical.
	if added.Name != "《嫣然" {
		t.Fatalf("new record canonical = %q, want %q (auto-merge to old canonical)", added.Name, "《嫣然")
	}
}
```

如果 `internal/webapp/store_test.go` 顶部 import 块没有 `"encoding/json"` / `"os"` / `"path/filepath"` / `"time"` / `"qqsg-jt-check/internal/model"`，先加上。检查方法:

```bash
head -20 internal/webapp/store_test.go
```

按需加 import。

`AddRecord` 函数签名核对:

```bash
grep -n "func (s \*Store) AddRecord" internal/webapp/store.go
```

如果签名与 `(name, ocrText, screenshotPath string) (Record, error)` 不同，按实际签名调整测试代码。

- [ ] **Step 4.2: 跑测试确认失败**

```bash
go test ./internal/webapp/ -run "TestLoadRekeysAliases|TestResolveCanonical_OldNameMatchesNew" -v
```

预期:
- `TestLoadRekeysAliases` 失败 — 当前 Load 直接信任 `alias.NormalizedName="《嫣然"`，而新 normalizeName(`《嫣然`) = `嫣然`，所以 `aliasToCanonical[嫣然]` miss。
- `TestResolveCanonical_OldNameMatchesNew` 可能已通过 (因为 Task 2 之后 NormalizeName 已经会对 "《嫣然" 和 "嫣然" 输出同样的 norm，alias 表里 `ensureSelfAliasesLocked` 又会用新 norm 补一份 self-alias)。但这个测试是回归保护，确认行为继续正确。

- [ ] **Step 4.3: 修改 Load 的 alias 加载循环**

`internal/webapp/store.go:65-74` 替换:

```go
	s.aliasToCanonical = make(map[string]string, len(storeData.Aliases))
	s.aliases = make(map[string]NameAlias, len(storeData.Aliases))
	for i := range storeData.Aliases {
		alias := storeData.Aliases[i]
		if alias.NormalizedName == "" {
			continue
		}
		s.aliasToCanonical[alias.NormalizedName] = alias.CanonicalName
		s.aliases[alias.NormalizedName] = alias
	}
```

改为 (用当前 normalizeName 重算 key):

```go
	s.aliasToCanonical = make(map[string]string, len(storeData.Aliases))
	s.aliases = make(map[string]NameAlias, len(storeData.Aliases))
	for i := range storeData.Aliases {
		alias := storeData.Aliases[i]
		// Recompute key with current NormalizeName so the in-memory index
		// survives CleanName / NormalizeName upgrades. The persisted
		// NormalizedName field is treated as a stale cache.
		freshNorm := normalizeName(alias.AliasName)
		if freshNorm == "" {
			continue
		}
		alias.NormalizedName = freshNorm
		s.aliasToCanonical[freshNorm] = alias.CanonicalName
		s.aliases[freshNorm] = alias
	}
```

- [ ] **Step 4.4: 跑测试确认全部通过**

```bash
go test ./internal/webapp/ -v
```

预期: 全绿。重点确认:
- 新增的 `TestLoadRekeysAliases` / `TestResolveCanonical_OldNameMatchesNew` 通过
- `TestStoreNameNormalizationAndMerge` / `TestStoreDifferentSurnameNotAutoMerge` 仍通过

- [ ] **Step 4.5: Commit**

```bash
git add internal/webapp/store.go internal/webapp/store_test.go
git commit -m "$(cat <<'EOF'
fix(store): rekey aliases on Load using current NormalizeName

Persisted alias.NormalizedName is now treated as a stale cache; on every
Load we recompute the key via normalizeName(alias.AliasName) so the
in-memory index automatically migrates after CleanName upgrades. No
schema bump or manual migration command needed.
EOF
)"
```

---

## Task 5: 全套测试 + OCR 准确率基线对照

**Files:** (无代码改动，仅验证)

- [ ] **Step 5.1: 跑全仓库测试**

```bash
go test ./... -v
```

预期: 全绿。如果 `TestOCRAccuracy` 子用例报某个 truth 行 mismatch，那是因为新 CleanName 改变了名字主体 — 阅读输出，要么调真值 CSV 要么调 CleanName 规则。

- [ ] **Step 5.2: 跑 OCR accuracy 测试单独看指标**

```bash
go test ./internal/webapp/ -run TestOCRAccuracy -v 2>&1 | tail -40
```

把输出里 `name_exact_rate` / `name_norm_rate` / `count_exact_rate` / `row_recall` 4 个数字记下来。

- [ ] **Step 5.3: 把基线 B 填到 plan 文档**

打开 `plan/ocr_accuracy_next_steps.md`，找到末尾 "基线 B" 区块，填入:

```markdown
### 基线 B：CleanName + 自动 alias rekey 上线后 (2026-04-26)

- 改了什么：新增 model.CleanName，NormalizeName 内部接入；ParseOCRRecords*
  入库前清洗；Store.Load 自动 rekey alias 表
- 测试时间：(填入 Step 5.2 跑的时间)
- `20260418.png`：name_exact=____, name_norm=____, count_exact=____, row_recall=____
- `20260417.png`：name_exact=____, name_norm=____, count_exact=____, row_recall=____
```

填入 Step 5.2 的实际数字，把基线 A (如有) 与基线 B 对比，`name_norm_rate` 应该明显上升。

- [ ] **Step 5.4: Commit**

```bash
git add plan/ocr_accuracy_next_steps.md
git commit -m "$(cat <<'EOF'
docs(plan): record OCR accuracy baseline B after CleanName landing

CleanName + alias auto-rekey expected to lift name_norm_rate by reducing
per-screenshot variance in decorated names (《嫣然 / メ馍蘿へ / i琴师i).
EOF
)"
```

- [ ] **Step 5.5: (可选) Push**

```bash
git push origin master
```

如果 push 因 SSH key 缺失失败，让用户从 Windows 终端 push。

---

## Self-Review

**Spec 覆盖检查 (对照 `2026-04-26-name-cleaning-normalization-design.md`):**

- ✅ §"CleanName 规则定义" → Task 1 完整实现 6 个步骤 + 17 个验证表用例 + 幂等性
- ✅ §"NormalizeName 改动" → Task 2，CleanName 作为第一步
- ✅ §"OCR 入库前的清洗调用点" → Task 3，util.go 两个 Parse 函数
- ✅ §"Alias 表自动 rekey" → Task 4，Load 循环重算 key
- ✅ §"测试覆盖" → Task 1/2 (CleanName + Idempotent + NormalizeName)、Task 3 (Parse* 集成)、Task 4 (LoadRekeysAliases + ResolveCanonical_OldNameMatchesNew)
- ✅ §"性能" → Task 5 全测试通过即视为不引入回归 (CleanName O(n) 上限几十字符)
- ✅ §"日志" — **gap**: spec 提到"`CleanName(in) != in` 时 INFO 日志"和 "alias index rebuilt: %d entries" 末尾日志，plan 中未实现
  - **修复**: spec 的日志主要是排障工具，可以选择性实现。鉴于 `ParsedRecord` 流经 `handlers.go:139-145` 不在 util.go 直接打日志的位置，且 webapp 已用 `AddUILog` 而非 `log.Printf`，强行加日志反而打破现有约定。**决定不在本 plan 里做日志，留给后续按需添加**。如果 reviewer 坚持要日志，就在 Task 3 Step 3.3 的 cleanedName 分支前后加 `if cleanedName != name { log.Printf(...) }` 即可。

**Placeholder 扫描:**
- 无 "TBD" / "TODO" / "filll in details" / "implement later"
- 无 "similar to Task N" 不复制代码的引用 — 每个 Task 的代码块都是完整可粘贴的
- 无未定义的类型/函数 — `CleanName` 在 Task 1 定义后，Task 2/3 才使用；`NameAlias` / `Record` / `Store` / `model.PersistedData` 都是仓库现有类型

**Type 一致性检查:**
- `CleanName` 签名 `func CleanName(name string) string` 在 Task 1/2/3 一致
- `normalizeName` (小写包装层) vs `NormalizeName` (model 包内函数) — Task 4 测试用 `normalizeName` (webapp 包，对应 `internal/webapp/name_match.go:58`)，正确
- `ParsedRecord` 字段在 Task 3 测试中用 `{Name, Count}` 字面量 — `internal/webapp/util.go:11` struct 定义有这两个字段加 `NameBox/CountBox/...Confidence`，零值 OK
- `NameAlias` 字段在 Task 4 测试中用 `AliasName/NormalizedName/CanonicalName/HitCount/LastScore/UpdatedAt` — 与 `internal/model/model.go:90-97` 一致

**Scope 检查:** 5 个 Task 单一主题 (名字清洗 + alias 重建)，没有混入无关重构。

