package main

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const prefsStorageKey = "prefs"

// Prefs holds user organization choices persisted in the extension's own Hub storage.
// Original files on disk are never modified or deleted.
type Prefs struct {
	Pinned []PinnedEntry `json:"pinned,omitempty"`
	Hidden []string      `json:"hidden,omitempty"`
}

// PinnedEntry records one pinned artifact and when the user pinned it.
type PinnedEntry struct {
	ID       string    `json:"id"`
	PinnedAt time.Time `json:"pinned_at"`
}

func (p Prefs) IsPinned(id string) bool {
	for _, entry := range p.Pinned {
		if entry.ID == id {
			return true
		}
	}
	return false
}

func (p Prefs) IsHidden(id string) bool {
	return slices.Contains(p.Hidden, id)
}

func (p Prefs) Clone() Prefs {
	return Prefs{
		Pinned: slices.Clone(p.Pinned),
		Hidden: slices.Clone(p.Hidden),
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
		// Un-hide if previously hidden.
		p.Hidden = slices.DeleteFunc(p.Hidden, func(h string) bool { return h == id })
		p.Pinned = append([]PinnedEntry{{ID: id, PinnedAt: s.now().UTC()}}, p.Pinned...)
		// Bound stored preferences cleanly inside the 64 KiB storage value limit.
		if len(p.Pinned) > 200 {
			p.Pinned = p.Pinned[:200]
		}
		nowPinned = true
	})
	return nowPinned, err
}

// Hide removes artifact id from the extension's list without touching the original file.
func (s *PrefsStore) Hide(ctx context.Context, id string) error {
	return s.mutate(ctx, func(p *Prefs) {
		p.Pinned = slices.DeleteFunc(p.Pinned, func(e PinnedEntry) bool { return e.ID == id })
		if !slices.Contains(p.Hidden, id) {
			p.Hidden = append(p.Hidden, id)
		}
		if len(p.Hidden) > 500 {
			p.Hidden = p.Hidden[len(p.Hidden)-500:]
		}
	})
}

// RestoreAll clears all hidden artifact IDs so removed items appear again.
func (s *PrefsStore) RestoreAll(ctx context.Context) error {
	return s.mutate(ctx, func(p *Prefs) {
		p.Hidden = nil
	})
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
				// Treat missing key as empty initial state; rev "" requires absence on first write.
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
