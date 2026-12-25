package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	prefsStorageKey       = "prefs"
	indexStorageKey       = "index"
	maxPersistedArtifacts = 280
	maxIndexJSONBytes     = 8 << 20
	maxIndexStorageBytes  = 58 << 10 // Safely under the 64 KiB Hub storage value limit.
)

// Prefs holds user organization choices persisted in the extension's own Hub storage.
// Original files on disk are never modified or deleted.
type Prefs struct {
	Pinned []PinnedEntry        `json:"pinned,omitempty"`
	Hidden map[string]time.Time `json:"hidden,omitempty"`
}

// PinnedEntry records one pinned artifact and when the user pinned it.
type PinnedEntry struct {
	ID       string    `json:"id"`
	PinnedAt time.Time `json:"pinned_at"`
}

// UnmarshalJSON accepts both the current hidden map (id -> hidden_at) and legacy []string arrays.
func (p *Prefs) UnmarshalJSON(data []byte) error {
	var raw struct {
		Pinned []PinnedEntry   `json:"pinned,omitempty"`
		Hidden json.RawMessage `json:"hidden,omitempty"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.Pinned = raw.Pinned
	p.Hidden = nil
	if len(raw.Hidden) == 0 || string(raw.Hidden) == "null" {
		return nil
	}
	var m map[string]time.Time
	if err := json.Unmarshal(raw.Hidden, &m); err == nil {
		p.Hidden = m
		return nil
	}
	var legacy []string
	if err := json.Unmarshal(raw.Hidden, &legacy); err == nil && len(legacy) > 0 {
		p.Hidden = make(map[string]time.Time, len(legacy))
		legacyAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for _, id := range legacy {
			p.Hidden[id] = legacyAt
		}
		return nil
	}
	return nil
}

func (p Prefs) IsPinned(id string) bool {
	for _, entry := range p.Pinned {
		if entry.ID == id {
			return true
		}
	}
	return false
}

func (p Prefs) PinnedSet() map[string]bool {
	out := make(map[string]bool, len(p.Pinned))
	for _, entry := range p.Pinned {
		out[entry.ID] = true
	}
	return out
}

// IsHiddenAt reports whether artifact id is currently removed from the list.
// Policy: removing an item keeps it hidden across routine re-scans; it only reappears if
// the file is genuinely updated at a strictly newer timestamp (updatedAt.After(hiddenAt)),
// or when the user chooses Restore all.
func (p Prefs) IsHiddenAt(id string, updatedAt time.Time) bool {
	hiddenAt, ok := p.Hidden[id]
	if !ok {
		return false
	}
	if !updatedAt.IsZero() && updatedAt.After(hiddenAt) {
		return false
	}
	return true
}

func (p Prefs) Clone() Prefs {
	var hiddenCopy map[string]time.Time
	if len(p.Hidden) > 0 {
		hiddenCopy = make(map[string]time.Time, len(p.Hidden))
		for k, v := range p.Hidden {
			hiddenCopy[k] = v
		}
	}
	return Prefs{
		Pinned: slices.Clone(p.Pinned),
		Hidden: hiddenCopy,
	}
}

// storageBackend abstracts Hub extension storage RPCs for deterministic tests.
type storageBackend interface {
	StorageGet(ctx context.Context, key string) (wire.StorageEntry, error)
	StorageRequest(ctx context.Context) (wire.StorageRequestResult, error)
	StorageTransaction(ctx context.Context, p wire.StorageTransactionParams) (wire.StorageTransactionResult, error)
}

// PrefsStore manages pinned and hidden artifact IDs in Hub extension storage,
// keeping a local in-memory cache synchronized via CAS transactions.
type PrefsStore struct {
	backend storageBackend
	now     func() time.Time

	mu     sync.Mutex
	loaded bool
	rev    string
	prefs  Prefs
}

func NewPrefsStore(backend storageBackend, now func() time.Time) *PrefsStore {
	if now == nil {
		now = time.Now
	}
	return &PrefsStore{backend: backend, now: now}
}

// Load returns the current preferences, reading from Hub storage on first access.
func (s *PrefsStore) Load(ctx context.Context) Prefs {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return s.prefs.Clone()
	}
	if s.backend != nil {
		if entry, err := s.backend.StorageGet(ctx, prefsStorageKey); err == nil {
			s.rev = entry.Revision
			if raw, decErr := ext.StorageValue(entry.Data); decErr == nil && len(raw) > 0 {
				var p Prefs
				if json.Unmarshal(raw, &p) == nil {
					s.prefs = p
				}
			}
		}
	}
	s.loaded = true
	return s.prefs.Clone()
}

// TogglePin pins or unpins artifact id. Returns the new pinned state.
func (s *PrefsStore) TogglePin(ctx context.Context, id string) (bool, error) {
	var nowPinned bool
	err := s.mutate(ctx, func(p *Prefs) {
		if p.IsPinned(id) {
			p.Pinned = slices.DeleteFunc(p.Pinned, func(e PinnedEntry) bool { return e.ID == id })
			nowPinned = false
			return
		}
		delete(p.Hidden, id)
		p.Pinned = append([]PinnedEntry{{ID: id, PinnedAt: s.now().UTC()}}, p.Pinned...)
		if len(p.Pinned) > 200 {
			p.Pinned = p.Pinned[:200]
		}
		nowPinned = true
	})
	return nowPinned, err
}

// Hide removes artifact id from the list at max(now, artUpdatedAt) without touching the original file.
func (s *PrefsStore) Hide(ctx context.Context, id string, artUpdatedAt time.Time) error {
	return s.mutate(ctx, func(p *Prefs) {
		p.Pinned = slices.DeleteFunc(p.Pinned, func(e PinnedEntry) bool { return e.ID == id })
		if p.Hidden == nil {
			p.Hidden = make(map[string]time.Time)
		}
		hiddenAt := s.now().UTC()
		if artUpdatedAt.After(hiddenAt) {
			hiddenAt = artUpdatedAt.UTC()
		}
		p.Hidden[id] = hiddenAt
		trimHiddenMap(p.Hidden, 400)
	})
}

// RestoreAll clears all hidden artifact IDs so removed items appear again.
func (s *PrefsStore) RestoreAll(ctx context.Context) error {
	return s.mutate(ctx, func(p *Prefs) {
		p.Hidden = nil
	})
}

func trimHiddenMap(m map[string]time.Time, limit int) {
	if len(m) <= limit {
		return
	}
	type kv struct {
		id string
		at time.Time
	}
	items := make([]kv, 0, len(m))
	for id, at := range m {
		items = append(items, kv{id: id, at: at})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].at.After(items[j].at) })
	for _, drop := range items[limit:] {
		delete(m, drop.id)
	}
}

func (s *PrefsStore) mutate(ctx context.Context, fn func(*Prefs)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.backend == nil {
		s.loaded = true
		next := s.prefs.Clone()
		fn(&next)
		s.prefs = next
		return nil
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if !s.loaded || attempt > 0 {
			entry, err := s.backend.StorageGet(ctx, prefsStorageKey)
			if err == nil {
				s.rev = entry.Revision
				s.prefs = Prefs{}
				if raw, decErr := ext.StorageValue(entry.Data); decErr == nil && len(raw) > 0 {
					_ = json.Unmarshal(raw, &s.prefs)
				}
			} else {
				s.rev = ""
			}
			s.loaded = true
		}

		next := s.prefs.Clone()
		fn(&next)
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		encoded, err := ext.StorageBytes(raw)
		if err != nil {
			return err
		}
		req, err := s.backend.StorageRequest(ctx)
		if err != nil {
			return err
		}
		op := wire.StorageOperation{
			Kind: "put",
			Key:  prefsStorageKey,
			Data: encoded,
		}
		if s.rev != "" {
			op.Revision = ext.StorageRevision(s.rev)
		}
		res, err := s.backend.StorageTransaction(ctx, wire.StorageTransactionParams{
			RequestID:  req.RequestID,
			Operations: []wire.StorageOperation{op},
		})
		if err != nil {
			lastErr = err
			continue
		}
		s.prefs = next
		if len(res.Items) > 0 && res.Items[0].Revision != "" {
			s.rev = res.Items[0].Revision
		}
		return nil
	}
	return lastErr
}

// PersistedIndex stores incremental artifact metadata (never file contents) in Hub storage
// so older deliverables survive session turnover and extension restarts.
type PersistedIndex struct {
	Version      int       `json:"v"`
	BackfilledAt time.Time `json:"backfilled_at,omitzero"`
	UpdatedAt    time.Time `json:"updated_at,omitzero"`
	// Home and RealHome are the home's two spellings as an unsandboxed run resolved them.
	Home      string     `json:"home,omitempty"`
	RealHome  string     `json:"real_home,omitempty"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

// IndexStore persists and loads PersistedIndex under the declared "index" Hub storage key.
type IndexStore struct {
	backend     storageBackend
	maxItems    int
	maxRawBytes int

	mu     sync.Mutex
	loaded bool
	rev    string
	index  PersistedIndex
}

func NewIndexStore(backend storageBackend) *IndexStore {
	return &IndexStore{
		backend:     backend,
		maxItems:    maxPersistedArtifacts,
		maxRawBytes: maxIndexStorageBytes,
	}
}

// Load returns the persisted artifact metadata index, reading from Hub storage on first call.
func (s *IndexStore) Load(ctx context.Context) PersistedIndex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return cloneIndex(s.index)
	}
	if s.backend != nil {
		if entry, err := s.backend.StorageGet(ctx, indexStorageKey); err == nil {
			s.rev = entry.Revision
			if raw, decErr := ext.StorageValue(entry.Data); decErr == nil && len(raw) > 0 {
				if idx, err := unpackIndex(raw); err == nil {
					s.index = idx
				}
			}
		}
	}
	if s.index.Version == 0 {
		s.index.Version = 1
	}
	s.loaded = true
	return cloneIndex(s.index)
}

// Save trims unpinned entries to fit maxItems and maxRawBytes (never evicting pinned artifacts)
// and persists the index via a CAS storage transaction.
func (s *IndexStore) Save(ctx context.Context, idx PersistedIndex, pinned map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx.Version = 1
	idx.Artifacts = EnforceIndexCap(idx.Artifacts, pinned, s.maxItems)

	raw, trimmed, err := marshalBoundedIndex(idx, pinned, s.maxRawBytes)
	if err != nil {
		return err
	}
	idx.Artifacts = trimmed

	if s.backend == nil {
		s.loaded = true
		s.index = cloneIndex(idx)
		return nil
	}

	encoded, err := ext.StorageBytes(raw)
	if err != nil {
		return err
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if !s.loaded || attempt > 0 {
			if entry, getErr := s.backend.StorageGet(ctx, indexStorageKey); getErr == nil {
				s.rev = entry.Revision
			} else {
				s.rev = ""
			}
			s.loaded = true
		}
		req, err := s.backend.StorageRequest(ctx)
		if err != nil {
			return err
		}
		op := wire.StorageOperation{
			Kind: "put",
			Key:  indexStorageKey,
			Data: encoded,
		}
		if s.rev != "" {
			op.Revision = ext.StorageRevision(s.rev)
		}
		res, err := s.backend.StorageTransaction(ctx, wire.StorageTransactionParams{
			RequestID:  req.RequestID,
			Operations: []wire.StorageOperation{op},
		})
		if err != nil {
			lastErr = err
			continue
		}
		s.index = cloneIndex(idx)
		if len(res.Items) > 0 && res.Items[0].Revision != "" {
			s.rev = res.Items[0].Revision
		}
		return nil
	}
	return lastErr
}

// EnforceIndexCap keeps all pinned artifacts without eviction and retains the most recently
// updated unpinned artifacts up to limit.
func EnforceIndexCap(items []Artifact, pinned map[string]bool, limit int) []Artifact {
	if limit <= 0 || len(items) <= limit {
		return slices.Clone(items)
	}
	var keptPinned, unpinned []Artifact
	for _, a := range items {
		if pinned[a.ID] {
			keptPinned = append(keptPinned, a)
		} else {
			unpinned = append(unpinned, a)
		}
	}
	rem := limit - len(keptPinned)
	if rem < 0 {
		rem = 0
	}
	if len(unpinned) > rem {
		unpinned = unpinned[:rem]
	}
	out := make([]Artifact, 0, len(keptPinned)+len(unpinned))
	out = append(out, keptPinned...)
	out = append(out, unpinned...)
	// Keep deterministic newest-first order.
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// packIndex writes the index compressed: paths and titles repeat, and the value has to stay under the hub's limit.
func packIndex(idx PersistedIndex) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if err := json.NewEncoder(w).Encode(idx); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// unpackIndex reads an index, also one saved before it was compressed.
func unpackIndex(raw []byte) (idx PersistedIndex, err error) {
	var r io.Reader = bytes.NewReader(raw)
	if bytes.HasPrefix(raw, []byte{0x1f, 0x8b}) {
		if r, err = gzip.NewReader(r); err != nil {
			return idx, err
		}
	}
	err = json.NewDecoder(io.LimitReader(r, maxIndexJSONBytes)).Decode(&idx)
	return idx, err
}

func marshalBoundedIndex(idx PersistedIndex, pinned map[string]bool, maxBytes int) ([]byte, []Artifact, error) {
	if maxBytes <= 0 {
		maxBytes = maxIndexStorageBytes
	}
	cur := idx
	for {
		raw, err := packIndex(cur)
		if err != nil {
			return nil, nil, err
		}
		if len(raw) <= maxBytes {
			return raw, cur.Artifacts, nil
		}
		// Evict oldest unpinned item first.
		dropIdx := -1
		for i := len(cur.Artifacts) - 1; i >= 0; i-- {
			if !pinned[cur.Artifacts[i].ID] {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			// Every remaining entry is pinned; stop trimming unpinned and fail cleanly if still > 64 KiB.
			return raw, cur.Artifacts, nil
		}
		cur.Artifacts = append(cur.Artifacts[:dropIdx], cur.Artifacts[dropIdx+1:]...)
	}
}

func cloneIndex(idx PersistedIndex) PersistedIndex {
	idx.Artifacts = slices.Clone(idx.Artifacts)
	return idx
}
