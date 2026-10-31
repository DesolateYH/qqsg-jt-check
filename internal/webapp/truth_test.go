package webapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadTruthCSVReadsRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "truth.csv")
	if err := os.WriteFile(path, []byte("name,count\n张三,33\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := loadTruthCSV(path)
	if err != nil {
		t.Fatalf("loadTruthCSV: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows=%d, want 1", len(rows))
	}
	if rows[0].Name != "张三" || rows[0].Count != "33" {
		t.Fatalf("row=%+v", rows[0])
	}
}

func TestLoadFixturesManifest(t *testing.T) {
	truthDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(truthDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(truthDir, "20261101.csv"), []byte("name,count\n张三,33\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(truthDir, "assets", "202611011.png"), []byte("png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveManifest(truthDir, truthManifest{Entries: []truthManifestEntry{
		{Name: "20261101", Image: "assets/202611011.png", BatchID: "202611011", Source: "verified"},
	}}); err != nil {
		t.Fatal(err)
	}

	fx := loadFixtures(truthDir, t.TempDir())
	if len(fx) != 1 {
		t.Fatalf("fixtures=%d, want 1", len(fx))
	}
	if !strings.HasSuffix(fx[0].CSV, "20261101.csv") || !strings.HasSuffix(fx[0].Image, "202611011.png") {
		t.Fatalf("fixture paths wrong: %+v", fx[0])
	}
}
