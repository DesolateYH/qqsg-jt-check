package webapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// Settings is the on-disk page-configured state. The file lives outside git
// (data/settings.json, gitignored) because it holds cloud credentials.
type Settings struct {
	Engine           string `json:"engine,omitempty"`
	TencentSecretID  string `json:"tencent_secret_id,omitempty"`
	TencentSecretKey string `json:"tencent_secret_key,omitempty"`
	TencentRegion    string `json:"tencent_region,omitempty"`
}

type SettingsStore struct {
	mu   sync.Mutex
	path string
}

func NewSettingsStore(path string) *SettingsStore {
	return &SettingsStore{path: path}
}

// Load returns the zero value (no error) when the file does not exist yet.
func (s *SettingsStore) Load() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg Settings
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Settings{}, fmt.Errorf("parse settings: %w", err)
	}
	return cfg, nil
}

// Save writes atomically (temp file + rename) with 0600 perms.
func (s *SettingsStore) Save(cfg Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
