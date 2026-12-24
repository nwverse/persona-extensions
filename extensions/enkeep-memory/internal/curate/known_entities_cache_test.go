package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

func newKnownEntitiesTestCurator(st *store.Store, src kbsrc.Source) *Curator {
	fixed := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	c := &Curator{Src: src, St: st, Loc: time.UTC, Now: func() time.Time { return fixed },
		Logf: func(string, ...any) {}}
	// Avoid the owner RPC: the owner cache is fresh for this process.
	w := c.whoC()
	w.ownerAt = time.Now()
	return c
}

func TestKnownEntitiesUsePersistentProjectCacheAndDirtyRefresh(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const projectCount = 240
	src := newKBCacheTestSource(projectCount)
	c := newKnownEntitiesTestCurator(st, src)

	first := c.fetchKnownEntities(context.Background(), false, false, nil)
	if len(first.projects) != projectCount {
		t.Fatalf("projects = %d, want %d", len(first.projects), projectCount)
	}
	if got := src.getCount(); got != projectCount {
		t.Fatalf("cold project Gets = %d, want %d", got, projectCount)
	}
	if refs := first.byName[norm.Q("alias-0007")]; len(refs) == 0 {
		t.Fatal("cached project alias was not indexed")
	}

	second := c.fetchKnownEntities(context.Background(), false, false, nil)
	if len(second.projects) != projectCount {
		t.Fatalf("warm projects = %d, want %d", len(second.projects), projectCount)
	}
	if got := src.getCount(); got != projectCount {
		t.Fatalf("warm pass issued %d additional Gets, want 0", got-projectCount)
	}

	// A new curator simulates a process restart and must load ledger/kb-projects.json before listing.
	c2 := newKnownEntitiesTestCurator(st, src)
	afterRestart := c2.fetchKnownEntities(context.Background(), false, false, nil)
	if len(afterRestart.projects) != projectCount {
		t.Fatalf("restart projects = %d, want %d", len(afterRestart.projects), projectCount)
	}
	if got := src.getCount(); got != projectCount {
		t.Fatalf("restart issued %d additional Gets, want 0", got-projectCount)
	}

	const dirtyID = "proj-0007"
	c2.MarkKBProjectsDirty(dirtyID)
	afterDirty := c2.fetchKnownEntities(context.Background(), false, false, nil)
	if len(afterDirty.projects) != projectCount {
		t.Fatalf("dirty-refresh projects = %d, want %d", len(afterDirty.projects), projectCount)
	}
	if got := src.getCount(); got != projectCount+1 {
		t.Fatalf("targeted dirty refresh Gets = %d, want exactly 1", got-projectCount)
	}
}

func TestResumeKBProjectSnapshotWarmsANewCheckpointAttempt(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := newKBCacheTestSource(120)
	c := newKnownEntitiesTestCurator(st, src)
	c.fetchKnownEntities(context.Background(), false, false, nil)
	snapshot := c.kbProjectsCacheSnapshot()

	// The resumed process has a different store/runtime whose ledger has no cache: the first pass's transaction
	// never committed its staged project-cache write.
	st2, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c2 := newKnownEntitiesTestCurator(st2, src)
	c2.adoptResumeKBProjects(snapshot)
	before := src.getCount()
	resumed := c2.fetchKnownEntities(context.Background(), false, false, nil)
	if len(resumed.projects) != 120 {
		t.Fatalf("resumed projects = %d, want 120", len(resumed.projects))
	}
	if got := src.getCount() - before; got != 0 {
		t.Fatalf("resume snapshot caused %d project Gets, want 0", got)
	}
}

type resumeProjectSource struct {
	kbsrc.Source
	entries []wire.KBEntry
	details map[string]wire.KBDetail
	mu      sync.Mutex
	gets    int
}

func newResumeProjectSource(inner kbsrc.Source, n int) *resumeProjectSource {
	base := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	s := &resumeProjectSource{Source: inner, details: map[string]wire.KBDetail{}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("library-project-%03d", i)
		name := fmt.Sprintf("Synthetic Library Project %03d", i)
		s.entries = append(s.entries, wire.KBEntry{Kind: "projects", ID: id, Name: name, Updated: base})
		raw, _ := json.Marshal(kbsrc.Meta{ID: id, Name: name, Aliases: []string{fmt.Sprintf("library-alias-%03d", i)}})
		s.details[id] = wire.KBDetail{Kind: "projects", ID: id, Meta: raw}
	}
	return s
}

func (s *resumeProjectSource) List(ctx context.Context, kind string) ([]wire.KBEntry, error) {
	if kind == "projects" {
		return append([]wire.KBEntry(nil), s.entries...), nil
	}
	return s.Source.List(ctx, kind)
}

func (s *resumeProjectSource) Get(ctx context.Context, kind, id string) (wire.KBDetail, error) {
	if kind == "projects" {
		s.mu.Lock()
		s.gets++
		d, ok := s.details[id]
		s.mu.Unlock()
		if !ok {
			return wire.KBDetail{}, kbsrc.ErrNotFound
		}
		return d, nil
	}
	return s.Source.Get(ctx, kind, id)
}

func (s *resumeProjectSource) projectGets() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets
}

func TestDailyCheckpointResumeDoesNotRefetchProjects(t *testing.T) {
	dir := t.TempDir()
	clock := ckptClock()
	firstModel := newCkptStepModel(clock)
	first := openCkptCurator(t, dir, firstModel, clock, true)
	firstProjects := newResumeProjectSource(first.Src, 40)
	first.Src = firstProjects
	ctx, cancel := context.WithCancel(context.Background())
	first.DailyStageHook = func(stage string) {
		if stage == DailyStageS1 {
			cancel()
		}
	}
	if _, err := first.RunDaily(ctx, ckptDay, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted daily error = %v, want context.Canceled", err)
	}
	if got := firstProjects.projectGets(); got != 40 {
		t.Fatalf("first pass project Gets = %d, want 40", got)
	}

	secondModel := newCkptStepModel(clock)
	second := openCkptCurator(t, dir, secondModel, clock, false)
	secondProjects := newResumeProjectSource(second.Src, 40)
	second.Src = secondProjects
	if _, err := second.RunDaily(context.Background(), ckptDay, false); err != nil {
		t.Fatalf("resumed daily: %v", err)
	}
	if got := secondProjects.projectGets(); got != 0 {
		t.Fatalf("resumed pass issued %d project Gets, want 0", got)
	}
}

type cancelProjectGetSource struct {
	*kbCacheTestSource
	cancel context.CancelFunc
	once   sync.Once
}

func (s *cancelProjectGetSource) Get(ctx context.Context, kind, id string) (wire.KBDetail, error) {
	if kind == "projects" {
		s.once.Do(s.cancel)
	}
	return s.kbCacheTestSource.Get(ctx, kind, id)
}

func TestKnownEntitiesCancelStopsProjectFanoutEarly(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base := newKBCacheTestSource(300)
	base.delay = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	src := &cancelProjectGetSource{kbCacheTestSource: base, cancel: cancel}
	c := newKnownEntitiesTestCurator(st, src)

	done := make(chan *known, 1)
	go func() { done <- c.fetchKnownEntities(ctx, false, false, nil) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("known-entity fetch did not stop after cancellation")
	}
	if got := src.getCount(); got >= 100 {
		t.Fatalf("cancelled fetch attempted %d project Gets, want prompt early stop", got)
	}
}
