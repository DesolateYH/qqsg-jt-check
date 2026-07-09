package webapp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSettingsStoreRoundtrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := NewSettingsStore(path)

	cfg, err := s.Load()
	if err != nil {
		t.Fatalf("load missing file: %v", err)
	}
	if cfg != (Settings{}) {
		t.Fatalf("missing file must load zero value, got %+v", cfg)
	}

	want := Settings{Engine: "tencent", TencentSecretID: "AKIDxxxxyyyy", TencentSecretKey: "sk", TencentRegion: "ap-shanghai"}
	if err := s.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got != want {
		t.Fatalf("roundtrip: %+v != %+v", got, want)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("settings file must be 0600, got %o", perm)
		}
	}
}

func TestSettingsStoreCorruptFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSettingsStore(path).Load(); err == nil {
		t.Fatal("corrupt file must return error")
	}
}
