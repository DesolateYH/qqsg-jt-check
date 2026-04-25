package webapp

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"qqsg-jt-check/internal/model"
)

func BenchmarkFilter100K(b *testing.B) {
	store := NewStore(filepath.Join(b.TempDir(), "records.json"))
	if err := store.Load(); err != nil {
		b.Fatalf("load failed: %v", err)
	}

	now := time.Now()
	store.mu.Lock()
	for i := 0; i < 100000; i++ {
		name := "user_" + strconv.Itoa(i%2000)
		count := store.nameCounter[name] + 1
		store.nameCounter[name] = count
		store.records = append(store.records, Record{
			ID:             model.NewID(),
			Name:           name,
			OCRText:        "ocr text",
			ScreenshotPath: "shot.png",
			Count:          count,
			CreatedAt:      now,
			UpdatedAt:      now,
		})
	}
	store.mu.Unlock()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = store.List(ListQuery{
			Page:     1,
			PageSize: 20,
			SortBy:   "count",
			Order:    "desc",
			Name:     "user_100",
			Fuzzy:    true,
		})
	}
}
