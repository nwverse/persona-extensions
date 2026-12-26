package main

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const prefsStorageKey = "prefs"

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

// IsHiddenAt reports whether artifact id is currently removed from the list.
// Policy: removing an item keeps it hidden across routine re-scans; it only reappears if
// the file is genuinely updated at a strictly newer timestamp (updatedAt.After(hiddenAt)),
// or when the user restores it.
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

// Restore puts the removed files with these IDs back; those removed in other conversations stay removed.
func (s *PrefsStore) Restore(ctx context.Context, ids []string) error {
	return s.mutate(ctx, func(p *Prefs) {
		for _, id := range ids {
			delete(p.Hidden, id)
		}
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
