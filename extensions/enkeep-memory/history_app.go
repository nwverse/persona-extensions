package main

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

// historyStore lazily opens the History Lane sidecar root (<dataDir>/history). In production
// dataDir is the init DataDir (same directory store.Open uses); tests that build the app
// directly without init fall back to the opened store's directory. The store is cached for
// the process lifetime; every primitive opens its own files per operation.
func (a *app) historyStore() (*history.Store, error) {
	a.histMu.Lock()
	defer a.histMu.Unlock()
	if a.histStore != nil {
		return a.histStore, nil
	}
	dir := strings.TrimSpace(a.dataDir)
	if dir == "" && a.c != nil && a.c.St != nil {
		dir = a.c.St.Dir
	}
	if dir == "" {
		return nil, errors.New("history: no data directory available")
	}
	hs, err := history.Open(dir)
	if err != nil {
		return nil, err
	}
	a.histStore = hs
	return hs, nil
}

// noteHistoryDirty persists a kb.changed chats message-change hint into
// history/dirty.jsonl (H2 scope item 1). The gate is exact:
//
//   - history_lane.enabled must be true (default false -> this method returns before any
//     sidecar open or disk write, so existing installs have zero behaviour change);
//   - the event must target the chats kind and a message-oriented what (empty what is
//     accepted conservatively for older hubs; metadata/summary/log events are ignored);
//   - when the event carries a source id it must pass HistoryLane.SourceAllowed; an absent
//     source is recorded anyway and filtered again from KB metadata during discovery, so a
//     valid source is never silently dropped.
//
// The append is a single fsynced JSONL write (the event SDK already dispatches each event
// in its own goroutine). Failures are logged and never propagate into the existing
// kb.changed / fast / dirty paths: the watermark-and-fingerprint reconciliation is the
// authoritative mechanism and the hint is only an acceleration.
func (a *app) noteHistoryDirty(e wire.KBChangedEvent, sourceHint string) {
	if a.readOnly || a.c == nil {
		return
	}
	a.mu.Lock()
	hl := a.c.Cfg.HistoryLane
	enabled := hl.Enabled
	a.mu.Unlock()
	if !enabled {
		return
	}
	id := strings.TrimSpace(e.ID)
	if id == "" {
		return
	}
	kind := strings.ToLower(strings.TrimSpace(e.Kind))
	if kind != "chats" && kind != "chat" {
		return
	}
	what := strings.ToLower(strings.TrimSpace(e.What))
	if what != "" && what != "messages" {
		return
	}
	src := strings.TrimSpace(sourceHint)
	if src != "" && !hl.SourceAllowed(src) {
		return
	}
	hs, err := a.historyStore()
	if err != nil {
		log.Printf("enkeep-memory history: open sidecar for dirty hint: %v", err)
		return
	}
	rec := history.DirtyRecord{
		Chat:   id,
		Source: src,
		What:   what,
		SeenAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := hs.DirtySet().Append(rec); err != nil {
		log.Printf("enkeep-memory history: append dirty hint %q: %v", id, err)
	}
}

// RunHistoryDiscover wires the H2 top-level RunDiscover to the running app: the KB reader
// is the curator's source (the Hub RPC adapter in production, the synthetic Fixture in
// tests/dry runs), the alreadyCovered callback streams the effective Done set and matches
// the daily Done records' Chat ref ("chats/<id>" as written by curator.unit) and Day, and
// the H0 config block maps onto the discovery budgets/horizon/source filter.
//
// It performs zero model calls and zero writes to state.json; in shadow mode (the H0
// default) its output is exactly the discovered + queued (chat, day) backlog for the
// 1-2 night shadow reconciliation before H3 execution is enabled. The scheduled trigger,
// execution windows, main-lane yielding and the status surface are H3/H5 scope and are
// not wired here.
func (a *app) RunHistoryDiscover(ctx context.Context) (*history.DiscoverReport, error) {
	if a.c == nil || a.c.St == nil {
		return nil, errors.New("enkeep-memory: history discover requires an initialized app")
	}
	a.mu.Lock()
	hl := a.c.Cfg.HistoryLane
	a.mu.Unlock()

	hs, err := a.historyStore()
	if err != nil {
		return nil, err
	}
	loc := a.hubLoc
	if loc == nil {
		loc = time.UTC
	}

	// alreadyCovered: a completed daily Done record for the exact (chat, day). Done.Chat is
	// the unit Ref "chats/<kb-id>" for chat units; accept the raw id too for records written
	// by other paths. RangeDone streams the indexed effective set in O(1) memory and stops
	// early on match.
	covered := func(chatRef, day string) (bool, error) {
		found := false
		err := a.c.St.RangeDone(func(d *store.Done) error {
			if d == nil || d.Day != day {
				return nil
			}
			if d.Chat == chatRef || d.Chat == "chats/"+chatRef {
				found = true
				return store.ErrStopStream
			}
			return nil
		})
		return found, err
	}

	cfg := history.DiscoverConfig{
		Now:              time.Now(),
		DayLoc:           loc,
		MaxBytesPerNight: hl.MaxBytesPerNight,
		MaxDaysPerNight:  hl.MaxDaysPerNight,
		Horizon:          hl.HistoryHorizon,
		Sources:          hl.Sources,
		SourceAllowed:    hl.SourceAllowed,
		Shadow:           hl.Shadow,
	}
	return history.RunDiscover(ctx, history.DiscoverDeps{
		KB:      history.NewKBSourceAdapter(a.c.Src),
		Store:   hs,
		Config:  cfg,
		Covered: covered,
		Logf: func(format string, args ...any) {
			log.Printf("enkeep-memory history: "+format, args...)
		},
	})
}
