package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// troubledStorage fails reads or writes, and can let something else happen right before or after a write.
type troubledStorage struct {
	*fakeStorage
	getErr      error
	before      func() // once, before the next write
	lostReplies int    // writes that go through while their answer is lost
	done        map[string]wire.StorageTransactionResult
}

func (s *troubledStorage) StorageGet(ctx context.Context, key string) (wire.StorageEntry, error) {
	if s.getErr != nil {
		return wire.StorageEntry{}, s.getErr
	}
	return s.fakeStorage.StorageGet(ctx, key)
}

func (s *troubledStorage) StorageTransaction(ctx context.Context, p wire.StorageTransactionParams) (wire.StorageTransactionResult, error) {
	if before := s.before; before != nil {
		s.before = nil
		before()
	}
	res, again := s.done[p.RequestID] // the hub answers a repeated request as it did the first time
	if !again {
		var err error
		if res, err = s.fakeStorage.StorageTransaction(ctx, p); err != nil {
			return res, err
		}
		if s.done == nil {
			s.done = map[string]wire.StorageTransactionResult{}
		}
		s.done[p.RequestID] = res
	}
	if s.lostReplies > 0 {
		s.lostReplies--
		return wire.StorageTransactionResult{}, &ext.Error{Code: "storage_unknown", Message: "the reply was lost"}
	}
	return res, nil
}

func (f *fakeStorage) put(t *testing.T, value string) {
	t.Helper()
	data, err := ext.StorageBytes([]byte(value))
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.entries[prefsStorageKey] = wire.StorageEntry{Revision: "put_" + time.Duration(f.seq).String(), Data: data}
}

// kept is what a program that starts now finds.
func (f *fakeStorage) kept(clock func() time.Time) Prefs {
	return NewPrefsStore(f, clock).Load(context.Background())
}

// Pins and removals the user has are never written over because they could not be read, or changed meanwhile.
func TestPrefsAreNotLostWhenTheyCannotBeRead(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	const had = `{"pinned":[{"id":"art_pin","pinned_at":"2026-12-20T00:00:00Z"}],"hidden":{"art_gone":"2026-12-20T00:00:00Z"}}`
	hasBoth := func(p Prefs) bool { return p.IsPinned("art_pin") && p.IsHiddenAt("art_gone", time.Time{}) }
	setup := func(t *testing.T) (*troubledStorage, *PrefsStore) {
		s := &troubledStorage{fakeStorage: newFakeStorage()}
		s.put(t, had)
		return s, NewPrefsStore(s, clock)
	}
	unreadable := errors.New("the hub is away")

	for name, change := range map[string]func(*PrefsStore) error{
		"pin":     func(p *PrefsStore) error { _, err := p.TogglePin(ctx, "art_new"); return err },
		"remove":  func(p *PrefsStore) error { return p.Hide(ctx, "art_new", now) },
		"restore": func(p *PrefsStore) error { return p.Restore(ctx, []string{"art_new"}) },
	} {
		for _, listed := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				s, prefs := setup(t)
				s.getErr = unreadable
				was := maps.Clone(s.entries)
				if listed {
					prefs.Load(ctx)
				}
				if err := change(prefs); err == nil {
					t.Error("a change that could not be kept is said to be saved")
				}
				if !maps.Equal(was, s.entries) {
					t.Error("written without knowing what was there")
				}
				s.getErr = nil
				if !hasBoth(prefs.Load(ctx)) {
					t.Error("not read again once the hub is back")
				}
				if err := change(prefs); err != nil {
					t.Errorf("once the hub is back: %v", err)
				}
				if !hasBoth(s.kept(clock)) {
					t.Error("the pin or the removal from before is lost")
				}
			})
		}
	}
	t.Run("the panel says it is not saved", func(t *testing.T) {
		s, prefs := setup(t)
		s.getErr = unreadable
		app := &App{Store: prefs, Now: clock}
		files := []Artifact{{ID: "art_new", UpdatedAt: now}}
		for _, action := range []string{"pin", "hide", "restore"} {
			if got := app.organize(ctx, enTexts, action, "art_new", files); got != enTexts.toastSaveFailed {
				t.Errorf("%s: says %q", action, got)
			}
		}
	})
	t.Run("what cannot be understood is left alone", func(t *testing.T) {
		for _, value := range []string{`{"pinned":`, `{"hidden":7}`} {
			s, prefs := setup(t)
			s.put(t, value)
			was := maps.Clone(s.entries)
			if _, err := prefs.TogglePin(ctx, "art_new"); err == nil || !maps.Equal(was, s.entries) {
				t.Errorf("%s: err %v, written over: %v", value, err, !maps.Equal(was, s.entries))
			}
		}
	})
	t.Run("another change comes first", func(t *testing.T) {
		s, prefs := setup(t)
		prefs.Load(ctx)
		s.before = func() { _ = NewPrefsStore(s.fakeStorage, clock).Hide(ctx, "art_other", now) }
		if pinned, err := prefs.TogglePin(ctx, "art_new"); err != nil || !pinned {
			t.Fatal(pinned, err)
		}
		if got := s.kept(clock); !hasBoth(got) || !got.IsPinned("art_new") || !got.IsHiddenAt("art_other", now) {
			t.Errorf("one of the changes is lost: %+v", got)
		}
	})
	t.Run("the same file is pinned elsewhere first", func(t *testing.T) {
		s, prefs := setup(t)
		prefs.Load(ctx)
		s.before = func() { _, _ = NewPrefsStore(s.fakeStorage, clock).TogglePin(ctx, "art_new") }
		pinned, err := prefs.TogglePin(ctx, "art_new")
		if got := s.kept(clock); err != nil || !pinned || !got.IsPinned("art_new") || len(got.Pinned) != 2 || !hasBoth(got) {
			t.Errorf("pinning it: pinned %v, err %v, kept %+v", pinned, err, got)
		}
	})
	t.Run("the same file is unpinned elsewhere first", func(t *testing.T) {
		s, prefs := setup(t)
		prefs.Load(ctx)
		s.before = func() { _, _ = NewPrefsStore(s.fakeStorage, clock).TogglePin(ctx, "art_pin") }
		pinned, err := prefs.TogglePin(ctx, "art_pin")
		if got := s.kept(clock); err != nil || pinned || len(got.Pinned) != 0 || !got.IsHiddenAt("art_gone", time.Time{}) {
			t.Errorf("unpinning it: pinned %v, err %v, kept %+v", pinned, err, got)
		}
	})
	t.Run("nothing was kept yet", func(t *testing.T) {
		s := &troubledStorage{fakeStorage: newFakeStorage()}
		if _, err := NewPrefsStore(s, clock).TogglePin(ctx, "art_new"); err != nil || !s.kept(clock).IsPinned("art_new") {
			t.Errorf("the first pin is not kept: %v", err)
		}
		s = &troubledStorage{fakeStorage: newFakeStorage()}
		s.before = func() { s.put(t, had) }
		if _, err := NewPrefsStore(s, clock).TogglePin(ctx, "art_new"); err != nil {
			t.Fatal(err)
		}
		if got := s.kept(clock); !hasBoth(got) || !got.IsPinned("art_new") {
			t.Errorf("the first pin wrote over what came just before: %+v", got)
		}
	})
	t.Run("a lost answer does not undo a pin", func(t *testing.T) {
		s, prefs := setup(t)
		s.lostReplies = 1
		if pinned, err := prefs.TogglePin(ctx, "art_new"); err != nil || !pinned || !s.kept(clock).IsPinned("art_new") {
			t.Errorf("pinned %v, err %v, kept %v", pinned, err, s.kept(clock).IsPinned("art_new"))
		}
	})
}

// A file removed in a version that did not say when stays removed, also after the first save under this one and when
// an earlier version already gave it a date. One removed since comes back when it is handed over again later.
func TestRemovalsFromBeforeStayRemoved(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	for name, value := range map[string]string{
		"a list":              `{"hidden":["art_old"]}`,
		"dated by an upgrade": `{"hidden":{"art_old":"2026-01-01T00:00:00Z"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newFakeStorage()
			s.put(t, value)
			for _, step := range []string{"as found", "after a save"} {
				p := s.kept(clock)
				for _, at := range []time.Time{{}, now.AddDate(-1, 0, 0), now, now.AddDate(1, 0, 0)} {
					if !p.IsHiddenAt("art_old", at) {
						t.Errorf("%s: a file written %s is back", step, at)
					}
				}
				if err := NewPrefsStore(s, clock).Hide(ctx, "art_new", now); err != nil {
					t.Fatal(err)
				}
			}
			if p := s.kept(clock); !p.IsHiddenAt("art_new", now) || p.IsHiddenAt("art_new", now.Add(time.Second)) {
				t.Error("a file removed now does not follow the rule")
			}
			if err := NewPrefsStore(s, clock).Restore(ctx, []string{"art_old"}); err != nil || s.kept(clock).IsHiddenAt("art_old", now) {
				t.Errorf("it cannot be restored: %v", err)
			}
		})
	}
	raw, _ := json.Marshal(Prefs{Hidden: map[string]time.Time{"art_new": now}})
	if string(raw) != `{"hidden":{"art_new":"2026-12-25T14:00:00Z"}}` {
		t.Errorf("kept in another form: %s", raw)
	}
}
