// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// writeFileAtomic writes via a temp file + fsync + rename so a crash never
// leaves a half-written file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	ok = true
	return nil
}

// Store persists config.json and the TX presets in the data directory.
type Store struct {
	dir string
	mu  sync.Mutex
}

// NewStore creates the directory if needed.
func NewStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }

// Config returns config.json ("{}" when absent).
func (s *Store) Config() (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path("config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return json.RawMessage("{}"), nil
	}
	return b, err
}

// PutConfig replaces config.json with a JSON object.
func (s *Store) PutConfig(b []byte) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		return fmt.Errorf("config must be a JSON object: %w", err)
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, b, "", "  "); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return writeFileAtomic(s.path("config.json"), buf.Bytes(), 0o644)
}

// TxPreset is a stored TX audio preset. TX holds a (partial) TxSettings
// object as sent by the UI (EQ, CFC, compressor, CESSB, ...).
type TxPreset struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Mode  string          `json:"mode,omitempty"`
	Band  string          `json:"band,omitempty"`
	Drive *float64        `json:"drive,omitempty"`
	TX    json.RawMessage `json:"tx"`
}

// Presets lists the TX presets.
func (s *Store) Presets() ([]TxPreset, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.presetsLocked()
}

func (s *Store) presetsLocked() ([]TxPreset, error) {
	b, err := os.ReadFile(s.path("presets_tx.json"))
	if errors.Is(err, os.ErrNotExist) {
		return []TxPreset{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []TxPreset
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SavePreset inserts or replaces (by id) a preset; a missing id is
// generated.
func (s *Store) SavePreset(p TxPreset) (TxPreset, error) {
	if p.Name == "" {
		return p, errors.New("preset name required")
	}
	if len(p.TX) == 0 {
		p.TX = json.RawMessage("{}")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(p.TX, &obj); err != nil {
		return p, fmt.Errorf("preset tx must be an object: %w", err)
	}
	if p.ID == "" {
		var r [6]byte
		_, _ = rand.Read(r[:])
		p.ID = hex.EncodeToString(r[:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.presetsLocked()
	if err != nil {
		return p, err
	}
	replaced := false
	for i := range list {
		if list[i].ID == p.ID {
			list[i], replaced = p, true
		}
	}
	if !replaced {
		list = append(list, p)
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	return p, writeFileAtomic(s.path("presets_tx.json"), b, 0o644)
}

// DeletePreset removes a preset; false if it did not exist.
func (s *Store) DeletePreset(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.presetsLocked()
	if err != nil {
		return false, err
	}
	out := list[:0]
	for _, p := range list {
		if p.ID != id {
			out = append(out, p)
		}
	}
	if len(out) == len(list) {
		return false, nil
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return true, writeFileAtomic(s.path("presets_tx.json"), b, 0o644)
}
