package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

type kbCacheTestSource struct {
	kbsrc.Source // the other methods are not used by project resolution

	mu        sync.Mutex
	entries   []wire.KBEntry
	meta      map[string]kbsrc.Meta
	gets      int
	current   int
	maxActive int
	delay     time.Duration
	failFirst int
}

func newKBCacheTestSource(n int) *kbCacheTestSource {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s := &kbCacheTestSource{entries: make([]wire.KBEntry, 0, n), meta: map[string]kbsrc.Meta{}, delay: time.Millisecond}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("proj-%04d", i+1)
		s.entries = append(s.entries, wire.KBEntry{Kind: "projects", ID: id, Name: "Synthetic Project " + fmt.Sprintf("%04d", i+1), Updated: base})
		s.meta[id] = kbsrc.Meta{ID: id, Name: "Synthetic Project " + fmt.Sprintf("%04d", i+1),
			Aliases: []string{"alias-" + fmt.Sprintf("%04d", i+1)}, Dirs: []string{"synthetic/" + id}}
	}
	return s
}

func (s *kbCacheTestSource) List(context.Context, string) ([]wire.KBEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]wire.KBEntry(nil), s.entries...), nil
}

func (s *kbCacheTestSource) Get(ctx context.Context, _, id string) (wire.KBDetail, error) {
	s.mu.Lock()
	s.gets++
	call := s.gets
	s.current++
	if s.current > s.maxActive {
		s.maxActive = s.current
	}
	fail := call <= s.failFirst
	delay := s.delay
	m := s.meta[id]
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.current--
		s.mu.Unlock()
	}()
	if delay > 0 && !fail {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return wire.KBDetail{}, ctx.Err()
		case <-t.C:
		}
	}
	if fail {
		return wire.KBDetail{}, errors.New("55P03: canceling statement due to lock timeout")
	}
	raw, _ := json.Marshal(m)
	return wire.KBDetail{Kind: "projects", ID: id, Meta: raw}, nil
}

func (s *kbCacheTestSource) getCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets
}

func (s *kbCacheTestSource) peak() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxActive
}

func (s *kbCacheTestSource) changeUpdated(ids []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	bump := time.Hour
	for i := range s.entries {
		for _, id := range ids {
			if s.entries[i].ID == id {
				s.entries[i].Updated = s.entries[i].Updated.Add(bump)
			}
		}
	}
}

func (s *kbCacheTestSource) remove(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.entries[:0]
	for _, e := range s.entries {
		if e.ID != id {
			out = append(out, e)
		}
	}
	s.entries = out
}

func newKBCacheTestCurator(t *testing.T, st *store.Store, src kbsrc.Source) *Curator {
	t.Helper()
	fixed := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	return &Curator{Src: src, St: st, Loc: time.UTC, Now: func() time.Time { return fixed },
		Logf: func(string, ...any) {}}
}

func kbTestStats(c *Curator) kbProjectsFetchStats {
	c.kbMu.Lock()
	defer c.kbMu.Unlock()
	return c.kb.stats
}

func TestKBProjects_IncrementalCacheAndBoundedConcurrency(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	beforeSaves := st.StateSaveCount()
	src := newKBCacheTestSource(1500)
	c := newKBCacheTestCurator(t, st, src)

	projects := c.kbProjects(context.Background())
	if len(projects) != 1500 {
		t.Fatalf("cold projects = %d, want 1500", len(projects))
	}
	if got := src.getCount(); got != 1500 {
		t.Fatalf("cold Gets = %d, want 1500", got)
	}
	if peak := src.peak(); peak != kbProjectsInitialWorkers {
		t.Fatalf("cold peak concurrency = %d, want %d", peak, kbProjectsInitialWorkers)
	}
	if stats := kbTestStats(c); stats.CacheHits != 0 || stats.Degraded {
		t.Fatalf("cold stats = %+v", stats)
	}
	cachePath := filepath.Join(st.Dir, store.LedgerKBProjectsFile)
	fi, err := os.Stat(cachePath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("cache mode = %o, want 600", fi.Mode().Perm())
	}

	// Ten explicit change events invalidate exactly those ids.
	dirtyIDs := make([]string, 0, 10)
	for i := 1; i <= 10; i++ {
		dirtyIDs = append(dirtyIDs, fmt.Sprintf("proj-%04d", i))
		c.MarkKBProjectsDirty(dirtyIDs[len(dirtyIDs)-1])
	}
	getsBefore := src.getCount()
	projects = c.kbProjects(context.Background())
	if len(projects) != 1500 {
		t.Fatalf("hot projects = %d", len(projects))
	}
	if got := src.getCount() - getsBefore; got != 10 {
		t.Fatalf("dirty hot Gets = %d, want 10", got)
	}
	if stats := kbTestStats(c); stats.CacheHits != 1490 {
		t.Fatalf("dirty hot cache hits = %d, want 1490", stats.CacheHits)
	}

	// A changed list timestamp also refreshes only the changed rows.
	changed := []string{"proj-0011", "proj-0012", "proj-0013", "proj-0014", "proj-0015",
		"proj-0016", "proj-0017", "proj-0018", "proj-0019", "proj-0020"}
	src.changeUpdated(changed)
	getsBefore = src.getCount()
	c.kbProjects(context.Background())
	if got := src.getCount() - getsBefore; got != 10 {
		t.Fatalf("list-time changed Gets = %d, want 10", got)
	}

	// A fresh curator in the same data directory loads the persisted cache and needs no Gets.
	src.mu.Lock()
	src.gets = 0
	src.maxActive = 0
	src.mu.Unlock()
	c2 := newKBCacheTestCurator(t, st, src)
	c2.kbProjects(context.Background())
	if got := src.getCount(); got != 0 {
		t.Fatalf("restarted cache Gets = %d, want 0", got)
	}

	// Rows that disappear from the list are pruned from the cache.
	src.remove("proj-1500")
	c2.kbProjects(context.Background())
	f, err := store.LoadKBProjectsFile(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if f.Cache == nil || len(f.Cache.Entries) != 1499 {
		t.Fatalf("pruned cache entries = %d, want 1499", len(f.Cache.Entries))
	}
	if st.StateSaveCount() != beforeSaves {
		t.Fatalf("state saves = %d, want 0", st.StateSaveCount()-beforeSaves)
	}

	// Three consecutive lock-timeout errors trip the adaptive limit to two for the rest of this refresh.
	adaptiveSrc := newKBCacheTestSource(12)
	adaptiveSrc.failFirst = 3
	adaptiveSrc.delay = 4 * time.Millisecond
	adaptiveSt, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	adaptive := newKBCacheTestCurator(t, adaptiveSt, adaptiveSrc)
	adaptive.kbProjects(context.Background())
	stats := kbTestStats(adaptive)
	if !stats.Degraded {
		t.Fatalf("adaptive stats = %+v, want degraded", stats)
	}
	if peak := adaptiveSrc.peak(); peak > kbProjectsInitialWorkers {
		t.Fatalf("adaptive peak = %d, exceeds %d", peak, kbProjectsInitialWorkers)
	}
}
