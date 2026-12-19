package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// KBProjectCacheEntry is one project's resolved metadata plus the list observation it came from. It is
// performance data only: Projects remains the authoritative exit-project list and is what state snapshots hash.
type KBProjectCacheEntry struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Aliases       []string `json:"aliases,omitempty"`
	Dirs          []string `json:"dirs,omitempty"`
	MergedInto    string   `json:"merged_into,omitempty"`
	ListUpdatedAt string   `json:"list_updated_at,omitempty"`
	FetchedAt     string   `json:"fetched_at,omitempty"`
}

// KBProjectsCache is the persistent incremental project resolution cache. FullReconciledAt is the last complete
// refresh: until it ages out, an unchanged list row needs no entity Get.
type KBProjectsCache struct {
	FullReconciledAt string                `json:"full_reconciled_at,omitempty"`
	Entries          []KBProjectCacheEntry `json:"entries,omitempty"`
}

// KBProjectsFile is ledger/kb-projects.json. The split store owns Projects; Cache is maintained by the source
// refresh path and preserved across ordinary state saves.
type KBProjectsFile struct {
	Projects []entry.KBProject `json:"projects"`
	Cache    *KBProjectsCache  `json:"cache,omitempty"`
}

// LoadKBProjectsFile reads the project ledger file. A missing or empty file is an empty value.
func LoadKBProjectsFile(dir string) (*KBProjectsFile, error) {
	f := &KBProjectsFile{}
	if dir == "" {
		return f, nil
	}
	b, err := os.ReadFile(splitPath(dir, LedgerKBProjectsFile))
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return f, nil
	}
	if err := json.Unmarshal(b, f); err != nil {
		return nil, err
	}
	return f, nil
}

// UpdateKBProjectsFile atomically replaces the project ledger's contents. A nil projects or cache leaves that part
// unchanged. It writes neither state.json nor the split manifest and is serialized with ledger sidecar writes by
// saveMu, so a concurrent snapshot cannot interleave a partial file. It reports whether the bytes changed.
func (s *Store) UpdateKBProjectsFile(projects []entry.KBProject, cache *KBProjectsCache) (bool, error) {
	if s == nil || s.Dir == "" {
		return false, nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if s.txnActive.Load() {
		return false, ErrTxnActive
	}
	return updateKBProjectsFileLocked(s.Dir, projects, cache)
}

// EncodeKBProjectsFile encodes a complete project ledger file in the store's canonical compact form.
func EncodeKBProjectsFile(projects []entry.KBProject, cache *KBProjectsCache) ([]byte, error) {
	return encodeJSONValue(&KBProjectsFile{Projects: projects, Cache: cache})
}

func updateKBProjectsFileLocked(dir string, projects []entry.KBProject, cache *KBProjectsCache) (bool, error) {
	path := splitPath(dir, LedgerKBProjectsFile)
	f := &KBProjectsFile{}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if uerr := json.Unmarshal(raw, f); uerr != nil {
			// Atomic replacement makes a torn file unlikely; a malformed one is rebuilt from the next good read.
			f = &KBProjectsFile{}
		}
	}
	if projects != nil {
		f.Projects = projects
	}
	if cache != nil {
		f.Cache = cache
	}
	b, err := encodeJSONValue(f)
	if err != nil {
		return false, err
	}
	if bytes.Equal(bytes.TrimSpace(raw), bytes.TrimSpace(b)) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	if err := writeJSONAtomic(path, f); err != nil {
		return false, err
	}
	return true, nil
}

// preserveKBProjectsCacheOnSave keeps the separately maintained cache when a state save rewrites Projects.
// Cache data never participates in state fingerprints or rehydration equality.
func preserveKBProjectsCacheOnSave(dir string, b []byte) []byte {
	old, err := LoadKBProjectsFile(dir)
	if err != nil || old == nil || old.Cache == nil {
		return b
	}
	var f KBProjectsFile
	if err := json.Unmarshal(b, &f); err != nil {
		return b
	}
	f.Cache = old.Cache
	nb, err := encodeJSONValue(&f)
	if err != nil {
		return b
	}
	return nb
}
