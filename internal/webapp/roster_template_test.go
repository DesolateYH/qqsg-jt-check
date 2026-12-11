package webapp

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func drawGlyphPattern(bg color.RGBA, fg color.RGBA, w, h int, bars [][4]int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, bg)
		}
	}
	for _, r := range bars {
		for y := r[1]; y < r[3] && y < h; y++ {
			for x := r[0]; x < r[2] && x < w; x++ {
				if x >= 0 && y >= 0 {
					img.Set(x, y, fg)
				}
			}
		}
	}
	return img
}

func TestRosterTemplate_BuildFromBatchAndPreserveOnClearAll(t *testing.T) {
	dir := t.TempDir()
	dp := filepath.Join(dir, "records.json")
	store := NewStore(dp)
	if err := store.Load(); err != nil {
		t.Fatalf("load store: %v", err)
	}

	batchID := "202612091"
	r1, err := store.AddWithBatch(batchID, "指尖谈柔情", "15", "shot.png")
	if err != nil {
		t.Fatalf("add r1: %v", err)
	}
	r2, err := store.AddWithBatch(batchID, "宁采臣", "18", "shot.png")
	if err != nil {
		t.Fatalf("add r2: %v", err)
	}
	// Duplicate entry in same batch should deduplicate when building template.
	if _, err := store.AddWithBatch(batchID, "宁采臣", "18", "shot.png"); err != nil {
		t.Fatalf("add dup: %v", err)
	}
	if err := store.AddAlias("指尖谈桑情", "指尖谈柔情", "manual_correction"); err != nil {
		t.Fatalf("add alias: %v", err)
	}

	// Write capture sidecar & PNG asset so BuildFromBatch extracts crops.
	darkBg := color.RGBA{R: 7, G: 36, B: 49, A: 255}
	fg := color.RGBA{R: 235, G: 235, B: 235, A: 255}
	img := drawGlyphPattern(darkBg, fg, 160, 80, [][4]int{
		{10, 12, 60, 24},
		{10, 42, 50, 56},
	})
	cf := captureFile{
		BatchID: batchID,
		Engine:  engineTencent,
		Rows: []captureRow{
			{RecordID: r1.ID, FinalName: "指尖谈柔情", NameBox: mkRect(8, 10, 62, 26)},
			{RecordID: r2.ID, FinalName: "宁采臣", NameBox: mkRect(8, 40, 52, 58)},
		},
	}
	if err := writeCapture(dp, cf, img); err != nil {
		t.Fatalf("write capture: %v", err)
	}

	ts := NewTemplateStore(dp)
	tpl, err := ts.BuildFromBatch(batchID, store, dp)
	if err != nil {
		t.Fatalf("BuildFromBatch: %v", err)
	}
	if tpl.SourceBatchID != batchID {
		t.Fatalf("SourceBatchID=%q, want %q", tpl.SourceBatchID, batchID)
	}
	if len(tpl.Members) != 2 {
		t.Fatalf("members=%d, want 2", len(tpl.Members))
	}
	if tpl.Members[0].CanonicalName != "指尖谈柔情" {
		t.Fatalf("member[0]=%q, want 指尖谈柔情", tpl.Members[0].CanonicalName)
	}
	if len(tpl.Members[0].Aliases) != 1 || tpl.Members[0].Aliases[0] != "指尖谈桑情" {
		t.Fatalf("aliases=%v, want [指尖谈桑情]", tpl.Members[0].Aliases)
	}
	if tpl.Members[0].CropFile == "" {
		t.Fatalf("expected non-empty crop_file for member 0")
	}
	if _, err := os.Stat(filepath.Join(ts.CropsDir(), tpl.Members[0].CropFile)); err != nil {
		t.Fatalf("crop file missing: %v", err)
	}

	// Reload from disk.
	ts2 := NewTemplateStore(dp)
	if err := ts2.Load(); err != nil {
		t.Fatalf("reload template: %v", err)
	}
	if len(ts2.Get().Members) != 2 {
		t.Fatalf("reloaded members=%d, want 2", len(ts2.Get().Members))
	}

	// Store.ClearAll must NOT delete the template.
	if err := store.ClearAll(); err != nil {
		t.Fatalf("ClearAll: %v", err)
	}
	if !ts2.HasTemplate() || len(ts2.Get().Members) != 2 {
		t.Fatalf("template was lost after Store.ClearAll()")
	}
}

func TestRosterTemplate_CRUD(t *testing.T) {
	dir := t.TempDir()
	dp := filepath.Join(dir, "records.json")
	ts := NewTemplateStore(dp)
	if err := ts.Load(); err != nil {
		t.Fatalf("load: %v", err)
	}

	m1, err := ts.AddMember("玩家甲", []string{"玩家中"}, nil)
	if err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	if _, err := ts.AddMember("玩家甲", nil, nil); err == nil {
		t.Fatalf("expected duplicate error")
	}

	oldName, updated, err := ts.UpdateMember(m1.ID, "玩家乙", []string{"玩家丙"}, true)
	if err != nil {
		t.Fatalf("UpdateMember: %v", err)
	}
	if oldName != "玩家甲" || updated.CanonicalName != "玩家乙" {
		t.Fatalf("unexpected rename result: old=%q new=%q", oldName, updated.CanonicalName)
	}
	if m, ok := ts.LookupByNorm(normalizeName("玩家甲")); !ok || m.CanonicalName != "玩家乙" {
		t.Fatalf("expected old name kept as alias, lookup=(%v,%v)", m, ok)
	}

	if err := ts.DeleteMember(m1.ID); err != nil {
		t.Fatalf("DeleteMember: %v", err)
	}
	if ts.HasTemplate() {
		t.Fatalf("expected empty template after delete")
	}
}

func TestVisualMatch_GlyphSignatureColorsAndSeparation(t *testing.T) {
	darkBg := color.RGBA{R: 7, G: 36, B: 49, A: 255}
	tealBg := color.RGBA{R: 65, G: 137, B: 130, A: 255}
	whiteInk := color.RGBA{R: 240, G: 240, B: 240, A: 255}
	goldInk := color.RGBA{R: 202, G: 183, B: 142, A: 255}

	// Glyph A: two vertical pillars + middle bridge (width ~48, height ~14).
	barsA := [][4]int{
		{4, 2, 10, 14},
		{10, 6, 38, 10},
		{38, 2, 44, 14},
		{20, 2, 26, 14},
	}
	// Glyph B: much shorter horizontal bar (different aspect & structure).
	barsB := [][4]int{
		{4, 2, 22, 6},
		{4, 10, 22, 14},
	}

	tplA := drawGlyphPattern(darkBg, whiteInk, 56, 18, barsA)
	tplB := drawGlyphPattern(darkBg, whiteInk, 56, 18, barsB)
	queryAOnTeal := drawGlyphPattern(tealBg, goldInk, 56, 18, barsA)

	sigA, okA := buildGlyphSignature(tplA)
	sigB, okB := buildGlyphSignature(tplB)
	sigQ, okQ := buildGlyphSignature(queryAOnTeal)
	if !okA || !okB || !okQ {
		t.Fatalf("signature build failed: okA=%v okB=%v okQ=%v", okA, okB, okQ)
	}

	sigs := map[string]glyphSignature{
		"玩家A": sigA,
		"玩家B": sigB,
	}
	matched, score := matchVisualSignature(sigQ, sigs, map[string]bool{})
	if matched != "玩家A" {
		t.Fatalf("matched=%q (score=%.3f), want 玩家A", matched, score)
	}

	// If 玩家A is already used, 玩家B must NOT false-match queryA.
	matched2, score2 := matchVisualSignature(sigQ, sigs, map[string]bool{"玩家A": true})
	if matched2 != "" {
		t.Fatalf("expected no false match for 玩家B, got %q (score=%.3f)", matched2, score2)
	}
}
