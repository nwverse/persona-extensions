package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// ChatWatermark is the per-chat reconciliation watermark (design §5.2): the KB meta
// message count at last check, the chat's last message time and when the check ran.
// Count growth is the cheap signal that a chat has new days to locate.
type ChatWatermark struct {
	Messages  int64  `json:"messages"`
	LastAt    string `json:"last_at,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`
}

// WatermarkStore is the atomic JSON sidecar history/watermark.json mapping chat id to
// its watermark. Reads are plain file reads; Update serializes read-modify-write.
type WatermarkStore struct {
	path string
	mu   sync.Mutex
}

// NewWatermarkStore roots the store at path (typically <history>/watermark.json).
func NewWatermarkStore(path string) *WatermarkStore {
	return &WatermarkStore{path: path}
}

// Path returns the sidecar path.
func (w *WatermarkStore) Path() string { return w.path }

// Load returns the full watermark map. A missing or empty file yields an empty map; a
// corrupt file is returned as an error so the caller can rebuild from a KB listing.
func (w *WatermarkStore) Load() (map[string]ChatWatermark, error) {
	b, err := os.ReadFile(w.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]ChatWatermark{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]ChatWatermark{}
	if len(bytes.TrimSpace(b)) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]ChatWatermark{}
	}
	return out, nil
}

// Save atomically replaces the whole watermark map.
func (w *WatermarkStore) Save(m map[string]ChatWatermark) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if m == nil {
		m = map[string]ChatWatermark{}
	}
	return writeJSONAtomic(w.path, m)
}

// Update applies fn to the current watermark of chatID and atomically persists the map.
// If fn returns the zero value the entry is deleted.
func (w *WatermarkStore) Update(chatID string, fn func(ChatWatermark) ChatWatermark) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	m, err := w.loadLocked()
	if err != nil {
		return err
	}
	wm := fn(m[chatID])
	if wm == (ChatWatermark{}) {
		delete(m, chatID)
	} else {
		m[chatID] = wm
	}
	return writeJSONAtomic(w.path, m)
}

// Get returns one chat's watermark.
func (w *WatermarkStore) Get(chatID string) (ChatWatermark, bool, error) {
	m, err := w.Load()
	if err != nil {
		return ChatWatermark{}, false, err
	}
	wm, ok := m[chatID]
	return wm, ok, nil
}

func (w *WatermarkStore) loadLocked() (map[string]ChatWatermark, error) {
	b, err := os.ReadFile(w.path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]ChatWatermark{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]ChatWatermark{}
	if len(bytes.TrimSpace(b)) == 0 {
		return out, nil
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]ChatWatermark{}
	}
	return out, nil
}

// EnsureDir creates the parent directory.
func (w *WatermarkStore) EnsureDir() error {
	return os.MkdirAll(filepath.Dir(w.path), 0o700)
}
