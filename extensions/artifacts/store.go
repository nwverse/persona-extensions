package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const prefsStorageKey = "prefs"

// removedBefore is the date of a removal from a version that did not keep one. It is older than any other removal and
// says nothing about the file, so such a file stays removed until the user restores it.
var removedBefore = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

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
	if err := json.Unmarshal(raw.Hidden, &legacy); err != nil {
		return err
	}
	p.Hidden = make(map[string]time.Time, len(legacy))
	for _, id := range legacy {
		p.Hidden[id] = removedBefore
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
// or when the user restores it. One removed before removals had a date (removedBefore) waits for the user.
func (p Prefs) IsHiddenAt(id string, updatedAt time.Time) bool {
	hiddenAt, ok := p.Hidden[id]
	if !ok {
		return false
	}
	if !hiddenAt.Equal(removedBefore) && updatedAt.After(hiddenAt) {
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

// Load returns the current preferences, reading from Hub storage until that worked once. When it does not, they are the
// last ones known, and Known is false.
func (s *PrefsStore) Load(ctx context.Context) Prefs {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.read(ctx)
	return s.prefs.Clone()
}

// Known reports whether the preferences are what Hub storage has, as far as this program can tell.
func (s *PrefsStore) Known() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loaded
}

// read makes s.prefs and s.rev what Hub storage has, unless they are; s.mu is held. Only when the hub says that there
// are none does it start with none: what cannot be read or understood is an error, and must not be written over.
func (s *PrefsStore) read(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	var found Prefs
	var rev string
	if s.backend != nil {
		entry, err := s.backend.StorageGet(ctx, prefsStorageKey)
		switch {
		case err == nil:
			raw, err := ext.StorageValue(entry.Data)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &found); err != nil {
				return err
			}
			rev = entry.Revision
		case !hasCode(err, "not_found"):
			return err
		}
	}
	s.prefs, s.rev, s.loaded = found, rev, true
	return nil
}

func hasCode(err error, code string) bool {
	var coded *ext.Error
	return errors.As(err, &coded) && coded.Code == code
}

// TogglePin pins or unpins artifact id. Returns the new pinned state. Which of the two is settled by the preferences
// first read: when another change comes in between, the retry does the same and does not turn that change around.
func (s *PrefsStore) TogglePin(ctx context.Context, id string) (bool, error) {
	var settled, pin bool
	err := s.mutate(ctx, func(p *Prefs) {
		if !settled {
			settled, pin = true, !p.IsPinned(id)
		}
		switch {
		case !pin:
			p.Pinned = slices.DeleteFunc(p.Pinned, func(e PinnedEntry) bool { return e.ID == id })
		case !p.IsPinned(id):
			delete(p.Hidden, id)
			p.Pinned = append([]PinnedEntry{{ID: id, PinnedAt: s.now().UTC()}}, p.Pinned...)
			if len(p.Pinned) > 200 {
				p.Pinned = p.Pinned[:200]
			}
		}
	})
	return pin, err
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

// mutate changes the preferences as they are in Hub storage and keeps them there; after an error nothing here has changed.
func (s *PrefsStore) mutate(ctx context.Context, fn func(*Prefs)) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	var lastErr error
	for range 3 {
		if err := s.read(ctx); err != nil {
			return err
		}
		next := s.prefs.Clone()
		fn(&next)
		if s.backend == nil {
			s.prefs = next
			return nil
		}
		rev, err := s.put(ctx, next)
		if err == nil {
			s.prefs, s.rev, s.loaded = next, rev, rev != ""
			return nil
		}
		s.loaded = false // somebody else changed them, or nobody knows whether this went through
		if lastErr = err; !hasCode(err, "storage_conflict") {
			break
		}
	}
	return lastErr
}

// put writes p over the revision last read, or where there was none, and returns the new revision.
func (s *PrefsStore) put(ctx context.Context, p Prefs) (rev string, err error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	encoded, err := ext.StorageBytes(raw)
	if err != nil {
		return "", err
	}
	req, err := s.backend.StorageRequest(ctx)
	if err != nil {
		return "", err
	}
	params := wire.StorageTransactionParams{RequestID: req.RequestID, Operations: []wire.StorageOperation{{
		Kind: "put", Key: prefsStorageKey, Data: encoded, Revision: ext.StorageRevision(s.rev),
	}}}
	res, err := s.backend.StorageTransaction(ctx, params)
	if err != nil && !hasCode(err, "storage_conflict") { // the same request is done once, however often it is sent
		res, err = s.backend.StorageTransaction(ctx, params)
	}
	if err != nil || len(res.Items) == 0 {
		return "", err
	}
	return res.Items[0].Revision, nil
}
