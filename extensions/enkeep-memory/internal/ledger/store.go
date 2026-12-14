package ledger

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Holder manages the in-memory snapshot and atomic persistence of ledger-state.json.
// Snapshot reads never block on writes: mutations operate on a clone, persist atomically, and swap in.
type Holder struct {
	mu     sync.Mutex
	dir    string
	diskFP store.FileFingerprint
	hasFP  bool
	snap   struct {
		sync.RWMutex
		s *State
	}
}

func parseStateBytes(raw []byte) (*State, error) {
	s := NewState()
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, s); err != nil {
			return nil, err
		}
	}
	s.init()
	return s, nil
}

// Open loads ledger-state.json from dir. A missing file initializes an empty State without error.
func Open(dir string) (*Holder, error) {
	h := &Holder{dir: dir}
	if dir == "" {
		h.snap.s = NewState()
		return h, nil
	}
	raw, fp, err := store.ReadFileWithFingerprint(filepath.Join(dir, File))
	if err != nil {
		return nil, err
	}
	s, err := parseStateBytes(raw)
	if err != nil {
		return nil, err
	}
	h.diskFP = fp
	h.hasFP = true
	h.snap.s = s
	return h, nil
}

// Dir returns the data directory holding ledger-state.json.
func (h *Holder) Dir() string {
	if h == nil {
		return ""
	}
	return h.dir
}

// Snapshot returns the current read-only State snapshot; callers must not mutate it.
func (h *Holder) Snapshot() *State {
	if h == nil {
		return NewState()
	}
	h.snap.RLock()
	defer h.snap.RUnlock()
	if h.snap.s == nil {
		return NewState()
	}
	return h.snap.s
}

// Reload refreshes the holder's in-memory snapshot from ledger-state.json on disk.
// When the file on disk has not changed since the last load or write, the existing
// immutable *State pointer is preserved without re-parsing JSON or allocating a new state.
// A missing file refreshes cleanly to an empty State without error.
func (h *Holder) Reload() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dir == "" {
		h.snap.Lock()
		if h.snap.s == nil {
			h.snap.s = NewState()
		}
		h.snap.Unlock()
		return nil
	}
	path := filepath.Join(h.dir, File)
	if h.hasFP {
		changed, raw, nextFP, err := store.CheckFileChanged(path, h.diskFP)
		if err != nil {
			return err
		}
		if !changed {
			h.diskFP = nextFP
			return nil
		}
		s, err := parseStateBytes(raw)
		if err != nil {
			return err
		}
		h.diskFP = nextFP
		h.snap.Lock()
		h.snap.s = s
		h.snap.Unlock()
		return nil
	}
	raw, fp, err := store.ReadFileWithFingerprint(path)
	if err != nil {
		return err
	}
	s, err := parseStateBytes(raw)
	if err != nil {
		return err
	}
	h.diskFP = fp
	h.hasFP = true
	h.snap.Lock()
	h.snap.s = s
	h.snap.Unlock()
	return nil
}

// Digest returns the compact rule digest from the holder's current snapshot.
func (h *Holder) Digest(maxRules int) string {
	return h.Snapshot().Digest(maxRules)
}

// Update clones the current state, calls f, and when changed==true atomically persists and publishes the new state.
func (h *Holder) Update(f func(s *State) (bool, error)) error {
	if h == nil {
		return errors.New("ledger holder is nil")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	next := h.Snapshot().Clone()
	changed, err := f(next)
	if err != nil || !changed {
		return err
	}
	b, err := saveStateBytes(h.dir, next)
	if err != nil {
		return err
	}
	fp := store.StatFingerprintWithHash(filepath.Join(h.dir, File), b)
	h.diskFP = fp
	h.hasFP = fp.Exists
	h.snap.Lock()
	h.snap.s = next
	h.snap.Unlock()
	return nil
}

// LoadState reads ledger-state.json from dir, smoothly returning an empty initialized State if the file is absent.
func LoadState(dir string) (*State, error) {
	if dir == "" {
		return NewState(), nil
	}
	path := filepath.Join(dir, File)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return NewState(), nil
	}
	if err != nil {
		return nil, err
	}
	return parseStateBytes(raw)
}

// SaveState atomically persists s to ledger-state.json in dir using a temp file, fsync, 0600 mode, and rename.
func SaveState(dir string, s *State) error {
	_, err := saveStateBytes(dir, s)
	return err
}

func saveStateBytes(dir string, s *State) ([]byte, error) {
	if dir == "" {
		return nil, errors.New("ledger state dir is empty")
	}
	if s == nil {
		s = NewState()
	}
	s.init()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := writeAtomic(filepath.Join(dir, File), b); err != nil {
		return nil, err
	}
	return b, nil
}

func writeAtomic(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
