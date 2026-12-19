package curate

import (
	"context"
	"errors"
	"math/rand"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	kbProjectsFullReconcileAge = 7 * 24 * time.Hour
	kbProjectsInitialWorkers   = 6
	kbProjectsReducedWorkers   = 2
	kbProjectsGetTimeout       = 15 * time.Second
	kbProjectsTripErrors       = 3
	kbProjectsBackoffBase      = 200 * time.Millisecond
	kbProjectsBackoffJitter    = 100 * time.Millisecond
)

type kbProjectsRuntime struct {
	loaded  bool
	fullAt  string
	entries map[string]store.KBProjectCacheEntry
	dirty   map[string]struct{}
	// dirtyAll is set by a change event without an entity id.
	dirtyAll bool
	epoch    uint64
	stats    kbProjectsFetchStats
}

// kbProjectsFetchStats describes the most recent refresh; tests use it to observe bounded concurrency and adaptive
// degradation without timing assumptions.
type kbProjectsFetchStats struct {
	Listed     int
	Gets       int
	CacheHits  int
	Failures   int
	MaxWorkers int
	Degraded   bool
}

func (c *Curator) kbRuntimeLocked() *kbProjectsRuntime {
	if c.kb == nil {
		c.kb = &kbProjectsRuntime{entries: map[string]store.KBProjectCacheEntry{}, dirty: map[string]struct{}{}}
	}
	rt := c.kb
	if !rt.loaded {
		rt.loaded = true
		dir := ""
		if c.St != nil {
			dir = c.St.Dir
		}
		if f, err := store.LoadKBProjectsFile(dir); err != nil {
			c.logf("exits: project cache not read: %v", err)
		} else if f != nil && f.Cache != nil {
			rt.fullAt = f.Cache.FullReconciledAt
			for _, ce := range f.Cache.Entries {
				if ce.ID != "" {
					rt.entries[ce.ID] = ce
				}
			}
		}
	}
	return rt
}

// MarkKBProjectsDirty invalidates one project's cached entity metadata after a knowledge-base change event. An empty
// id invalidates every listed project. It only changes memory: no state file is written and no cache lock is held
// across hub calls.
func (c *Curator) MarkKBProjectsDirty(id string) {
	if c == nil {
		return
	}
	id = strings.TrimSpace(id)
	c.kbMu.Lock()
	rt := c.kbRuntimeLocked()
	rt.epoch++
	if id == "" {
		rt.dirtyAll = true
	} else {
		rt.dirty[id] = struct{}{}
	}
	c.kbMu.Unlock()
}

// kbProjects returns the projects used by exit compilation. A failed list read falls back to the last state list.
func (c *Curator) kbProjects(ctx context.Context) []entry.KBProject {
	out, _ := c.fetchKBProjects(ctx, false, true)
	if out == nil {
		return c.lastProjects()
	}
	return out
}

// RefreshKBProjects is the wire-index path: unlike exit compilation it refuses to replace a good partial list when
// the list or an entity read fails, matching the background refresher's all-or-nothing contract. The caller applies
// the returned projects to its own index, so this path does not invoke OnKBProjects a second time.
func (c *Curator) RefreshKBProjects(ctx context.Context) ([]entry.KBProject, error) {
	return c.fetchKBProjects(ctx, true, false)
}

type kbGetJob struct {
	idx       int
	listEntry wire.KBEntry
	listAt    string
}

type kbGetOutcome struct {
	idx      int
	meta     kbsrc.Meta
	err      error
	notFound bool
}

func (c *Curator) fetchKBProjects(ctx context.Context, strict, notify bool) ([]entry.KBProject, error) {
	if c.Src == nil {
		if strict {
			return nil, nil
		}
		return c.lastProjects(), nil
	}
	src := c.src(ctx)
	es, err := src.List(ctx, "projects")
	if err != nil {
		c.logf("exits: knowledge-base projects not read: %v", err)
		if strict {
			return nil, err
		}
		return c.lastProjects(), nil
	}
	if cerr := ctx.Err(); cerr != nil {
		if strict {
			return nil, cerr
		}
		return c.lastProjects(), nil
	}

	now := c.now().UTC()
	nowText := now.Format(time.RFC3339Nano)
	c.kbMu.Lock()
	rt := c.kbRuntimeLocked()
	snapshot := make(map[string]store.KBProjectCacheEntry, len(rt.entries))
	for id, ce := range rt.entries {
		snapshot[id] = ce
	}
	dirty := make(map[string]struct{}, len(rt.dirty))
	for id := range rt.dirty {
		dirty[id] = struct{}{}
	}
	dirtyAll := rt.dirtyAll
	epoch := rt.epoch
	fullDue := kbFullReconcileDue(rt.fullAt, now)
	c.kbMu.Unlock()

	out := make([]entry.KBProject, len(es))
	omit := make([]bool, len(es))
	jobs := make([]kbGetJob, 0, len(es))
	hits := 0
	for i, le := range es {
		at := kbListUpdatedAt(le)
		ce, cached := snapshot[le.ID]
		_, dirtyID := dirty[le.ID]
		fresh := cached && ce.FetchedAt != "" && !dirtyID && !dirtyAll && !fullDue &&
			ce.Name == le.Name && ce.ListUpdatedAt == at
		if fresh {
			hits++
			if ce.MergedInto != "" {
				omit[i] = true
				continue
			}
			out[i] = kbProjectFromCache(le.ID, le.Name, ce)
			continue
		}
		jobs = append(jobs, kbGetJob{idx: i, listEntry: le, listAt: at})
	}

	stats := kbProjectsFetchStats{Listed: len(es), CacheHits: hits, Gets: len(jobs)}
	outcomes := c.getKBProjectDetails(ctx, src, jobs, &stats)
	if cerr := ctx.Err(); cerr != nil {
		if strict {
			return nil, cerr
		}
		return c.lastProjects(), nil
	}

	byIdx := make(map[int]kbGetOutcome, len(outcomes))
	for _, oc := range outcomes {
		byIdx[oc.idx] = oc
	}
	updates := make(map[string]store.KBProjectCacheEntry, len(outcomes))
	succeeded := make(map[string]bool, len(outcomes))
	failures := 0
	var firstErr error
	for _, job := range jobs {
		oc, ok := byIdx[job.idx]
		if !ok {
			continue
		}
		le := job.listEntry
		if oc.err == nil {
			succeeded[le.ID] = true
			ce := store.KBProjectCacheEntry{
				ID:            le.ID,
				Name:          le.Name,
				Aliases:       slices.Clone(oc.meta.Aliases),
				Dirs:          slices.Clone(oc.meta.Dirs),
				MergedInto:    oc.meta.MergedInto,
				ListUpdatedAt: job.listAt,
				FetchedAt:     nowText,
			}
			updates[le.ID] = ce
			if oc.meta.MergedInto != "" {
				omit[job.idx] = true
				continue
			}
			out[job.idx] = kbProjectFromCache(le.ID, le.Name, ce)
			continue
		}
		if oc.notFound {
			succeeded[le.ID] = true // confirmed absent from the entity store; the list still names it.
			if strict {
				omit[job.idx] = true
				continue
			}
			out[job.idx] = entry.KBProject{ID: le.ID, Name: le.Name}
			continue
		}
		failures++
		if firstErr == nil {
			firstErr = oc.err
		}
		if ce, ok := snapshot[le.ID]; ok {
			if ce.MergedInto != "" {
				omit[job.idx] = true
				continue
			}
			out[job.idx] = kbProjectFromCache(le.ID, le.Name, ce)
			continue
		}
		out[job.idx] = entry.KBProject{ID: le.ID, Name: le.Name}
	}
	stats.Failures = failures

	// Prune entries that disappeared from the list and merge only successful refreshes into the newest in-memory
	// generation. A change event that arrived during the fetch leaves its ids dirty for the next pass.
	c.kbMu.Lock()
	rt = c.kbRuntimeLocked()
	next := make(map[string]store.KBProjectCacheEntry, len(es))
	for _, le := range es {
		if ce, ok := rt.entries[le.ID]; ok {
			next[le.ID] = ce
		}
	}
	for id, ce := range updates {
		next[id] = ce
	}
	rt.entries = next
	if fullDue && failures == 0 {
		rt.fullAt = nowText
	}
	if rt.epoch == epoch {
		if dirtyAll {
			rt.dirtyAll = false
			rt.dirty = map[string]struct{}{}
		} else {
			for id := range succeeded {
				delete(rt.dirty, id)
			}
		}
	}
	rt.stats = stats
	cache := kbCacheValue(rt.fullAt, next)
	c.kbMu.Unlock()

	if c.St != nil && c.St.Dir != "" {
		projects := make([]entry.KBProject, 0, len(es))
		for i := range out {
			if !omit[i] && out[i].ID != "" {
				projects = append(projects, out[i])
			}
		}
		c.persistKBProjects(ctx, projects, cache)
	}

	projects := make([]entry.KBProject, 0, len(es))
	for i := range out {
		if !omit[i] && out[i].ID != "" {
			projects = append(projects, out[i])
		}
	}
	if notify && failures == 0 && c.OnKBProjects != nil && ctx.Err() == nil {
		c.OnKBProjects(cloneKBProjectList(projects))
	}
	if strict && firstErr != nil {
		return nil, firstErr
	}
	return projects, nil
}

// persistKBProjects writes the cache outside a daily transaction, or stages it with the pass's other side files so
// a stop before Stage 5 leaves no project-cache write behind. A background wire refresh never stages into a pass it
// does not own; its in-memory cache still advances and the next pass persists it.
func (c *Curator) persistKBProjects(ctx context.Context, projects []entry.KBProject, cache *store.KBProjectsCache) {
	if c.St == nil || c.St.Dir == "" {
		return
	}
	stage := func() {
		b, err := store.EncodeKBProjectsFile(projects, cache)
		if err != nil {
			c.logf("exits: project cache not encoded: %v", err)
			return
		}
		path := filepath.Join(c.St.Dir, filepath.FromSlash(store.LedgerKBProjectsFile))
		c.txf.put(txnFileOp{path: path, data: b})
	}
	if c.St.TxnActive() {
		if storeIOOf(ctx) != nil {
			stage()
		}
		return
	}
	if _, err := c.St.UpdateKBProjectsFile(projects, cache); err != nil {
		if errors.Is(err, store.ErrTxnActive) {
			// A transaction began between the check and the write. Only the pass owner stages the file; a background
			// wire refresh keeps its in-memory cache and leaves persistence to the next pass.
			if storeIOOf(ctx) != nil {
				stage()
			}
			return
		}
		c.logf("exits: project cache not saved: %v", err)
	}
}

// getKBProjectDetails runs the entity Gets with at most six in flight. Three consecutive timeout or lock errors
// lower the limit to two and add a small randomized wait before later calls. The whole fan-out runs with the store
// lock released on the daily lock-holder goroutine; worker goroutines never manipulate store state.
func (c *Curator) getKBProjectDetails(ctx context.Context, src kbsrc.Source, jobs []kbGetJob, stats *kbProjectsFetchStats) []kbGetOutcome {
	if len(jobs) == 0 {
		return nil
	}
	lim := newKBAdaptiveLimiter()
	results := make(chan kbGetOutcome, len(jobs))
	jobsCh := make(chan kbGetJob, len(jobs))
	for _, job := range jobs {
		jobsCh <- job
	}
	close(jobsCh)
	workers := min(kbProjectsInitialWorkers, len(jobs))
	var wg sync.WaitGroup
	run := func() {
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case job, ok := <-jobsCh:
						if !ok {
							return
						}
						if err := lim.acquire(ctx); err != nil {
							return
						}
						if lim.degraded() {
							if !kbSleepContext(ctx, kbProjectsBackoffBase+time.Duration(rand.Int63n(int64(kbProjectsBackoffJitter)))) {
								lim.release()
								return
							}
						}
						gctx, cancel := context.WithTimeout(ctx, kbProjectsGetTimeout)
						d, err := src.Get(gctx, "projects", job.listEntry.ID)
						cancel()
						lim.release()
						lim.note(err)
						oc := kbGetOutcome{idx: job.idx, err: err}
						if err == nil {
							oc.meta = kbsrc.DecodeMeta(d)
						} else if errors.Is(err, kbsrc.ErrNotFound) {
							oc.notFound = true
						}
						results <- oc
					}
				}
			}()
		}
		wg.Wait()
		close(results)
	}
	if io := storeIOOf(ctx); io != nil {
		io.do(run)
	} else {
		run()
	}
	out := make([]kbGetOutcome, 0, len(jobs))
	for oc := range results {
		out = append(out, oc)
	}
	stats.MaxWorkers = lim.maxActive()
	stats.Degraded = lim.isDegraded()
	return out
}

type kbAdaptiveLimiter struct {
	mu          sync.Mutex
	active      int
	limit       int
	peak        int
	consecutive int
	tripped     bool
	waiters     []chan struct{}
}

func newKBAdaptiveLimiter() *kbAdaptiveLimiter {
	return &kbAdaptiveLimiter{limit: kbProjectsInitialWorkers}
}

func (l *kbAdaptiveLimiter) acquire(ctx context.Context) error {
	for {
		l.mu.Lock()
		if l.active < l.limit {
			l.active++
			if l.active > l.peak {
				l.peak = l.active
			}
			l.mu.Unlock()
			return nil
		}
		ch := make(chan struct{}, 1)
		l.waiters = append(l.waiters, ch)
		l.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			l.mu.Lock()
			for i, w := range l.waiters {
				if w == ch {
					l.waiters = append(l.waiters[:i], l.waiters[i+1:]...)
					break
				}
			}
			l.mu.Unlock()
			return ctx.Err()
		}
	}
}

func (l *kbAdaptiveLimiter) release() {
	l.mu.Lock()
	if l.active > 0 {
		l.active--
	}
	if len(l.waiters) > 0 {
		ch := l.waiters[0]
		l.waiters = l.waiters[1:]
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	l.mu.Unlock()
}

func (l *kbAdaptiveLimiter) note(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if kbTransientGetError(err) {
		l.consecutive++
		if l.consecutive >= kbProjectsTripErrors && !l.tripped {
			l.tripped = true
			l.limit = kbProjectsReducedWorkers
		}
	} else {
		l.consecutive = 0
	}
}

func (l *kbAdaptiveLimiter) degraded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tripped
}

func (l *kbAdaptiveLimiter) maxActive() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.peak
}

func (l *kbAdaptiveLimiter) isDegraded() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.tripped
}

func kbTransientGetError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, kbsrc.ErrNotFound) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "55p03") || strings.Contains(msg, "lock timeout") ||
		strings.Contains(msg, "could not obtain lock") || strings.Contains(msg, "deadlock detected")
}

func kbSleepContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func kbFullReconcileDue(at string, now time.Time) bool {
	at = strings.TrimSpace(at)
	if at == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return true
	}
	return now.Sub(t) >= kbProjectsFullReconcileAge
}

func kbListUpdatedAt(e wire.KBEntry) string {
	t := e.Updated
	if t.IsZero() {
		t = e.ModifiedAt
	}
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func kbProjectFromCache(id, name string, ce store.KBProjectCacheEntry) entry.KBProject {
	return entry.KBProject{ID: id, Name: name, Aliases: slices.Clone(ce.Aliases), Dirs: slices.Clone(ce.Dirs)}
}

func kbCacheValue(fullAt string, entries map[string]store.KBProjectCacheEntry) *store.KBProjectsCache {
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	list := make([]store.KBProjectCacheEntry, 0, len(ids))
	for _, id := range ids {
		ce := entries[id]
		ce.ID = id
		ce.Aliases = slices.Clone(ce.Aliases)
		ce.Dirs = slices.Clone(ce.Dirs)
		list = append(list, ce)
	}
	return &store.KBProjectsCache{FullReconciledAt: fullAt, Entries: list}
}

func cloneKBProjectList(in []entry.KBProject) []entry.KBProject {
	out := make([]entry.KBProject, len(in))
	for i, p := range in {
		out[i] = p
		out[i].Aliases = slices.Clone(p.Aliases)
		out[i].Dirs = slices.Clone(p.Dirs)
	}
	return out
}
