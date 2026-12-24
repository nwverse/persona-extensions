package curate

import (
	"context"
	"errors"
	"maps"
	"math/rand"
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

// dryRunContext marks a pass that must not write even performance caches outside the store transaction.
type dryRunContextKey struct{}

func withDryRunContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, dryRunContextKey{}, true)
}

func isDryRunContext(ctx context.Context) bool {
	dry, _ := ctx.Value(dryRunContextKey{}).(bool)
	return dry
}

const (
	kbProjectsFullReconcileAge = 7 * 24 * time.Hour
	kbProjectsInitialWorkers   = 6
	kbProjectsReducedWorkers   = 2
	kbProjectsTargetedMax      = 8
	kbProjectsGetTimeout       = 15 * time.Second
	kbProjectsTripErrors       = 3
	kbProjectsBackoffBase      = 200 * time.Millisecond
	kbProjectsBackoffJitter    = 100 * time.Millisecond
)

type kbProjectsRuntime struct {
	// dir is the data directory whose ledger/kb-projects.json backs this runtime. It is fixed by the first
	// curator that can supply one, so isolated staging curators never mistake their empty Dir for "no cache".
	dir     string
	loaded  bool
	fullAt  string
	entries map[string]store.KBProjectCacheEntry
	dirty   map[string]struct{}
	// dirtyAll is set by a change event without an entity id.
	dirtyAll bool
	epoch    uint64
	stats    kbProjectsFetchStats
}

// kbEnsure initializes the lazily shared cache lock and runtime. It is safe for concurrent use.
func (c *Curator) kbEnsure() {
	c.kbOnce.Do(func() {
		if c.kbMu == nil {
			c.kbMu = &sync.Mutex{}
		}
		if c.kb == nil {
			c.kb = &kbProjectsRuntime{entries: map[string]store.KBProjectCacheEntry{}, dirty: map[string]struct{}{}}
		}
	})
}

// shareKBProjects makes an isolated curator use the parent's in-memory project cache and dirty set. The parent's
// data directory is recorded before sharing so the first load still reads the persisted cache even when the
// isolated store has no Dir.
func (c *Curator) shareKBProjects(clone *Curator) {
	if c == nil || clone == nil {
		return
	}
	c.kbEnsure()
	c.kbMu.Lock()
	if c.kb.dir == "" && c.St != nil {
		c.kb.dir = c.St.Dir
	}
	clone.kbMu = c.kbMu
	clone.kb = c.kb
	c.kbMu.Unlock()
	clone.kbEnsure()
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
		dir := rt.dir
		if dir == "" && c.St != nil {
			dir = c.St.Dir
			rt.dir = dir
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
	c.kbEnsure()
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
	out, _ := c.fetchKBProjects(ctx, false, true, "exits")
	if out == nil {
		if last := c.lastProjects(); len(last) > 0 {
			return last // preserve the authoritative exit snapshot used before the cache existed
		}
		if cached := c.cachedKBProjects(); len(cached) > 0 {
			return cached
		}
		return nil
	}
	return out
}

// cachedKBProjects returns the active entries already resolved in memory. It is used only when a list/read
// attempt failed and the authoritative exit-project snapshot is empty (for example in an isolated fast-pass
// store), so a transient hub error never discards the project names and aliases already cached.
func (c *Curator) cachedKBProjects() []entry.KBProject {
	c.kbEnsure()
	c.kbMu.Lock()
	defer c.kbMu.Unlock()
	rt := c.kb
	ids := make([]string, 0, len(rt.entries))
	for id := range rt.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]entry.KBProject, 0, len(ids))
	for _, id := range ids {
		ce := rt.entries[id]
		if ce.MergedInto != "" || ce.Name == "" {
			continue
		}
		out = append(out, kbProjectFromCache(id, ce.Name, ce))
	}
	return out
}

// kbProjectsCacheSnapshot returns a detached copy of the in-memory project cache for a checkpoint that must
// survive an interrupted daily transaction.
func (c *Curator) kbProjectsCacheSnapshot() *store.KBProjectsCache {
	c.kbEnsure()
	c.kbMu.Lock()
	defer c.kbMu.Unlock()
	return kbCacheValue(c.kb.fullAt, c.kb.entries)
}

// adoptResumeKBProjects merges a snapshot saved by the interrupted pass without letting older metadata overwrite
// a newer ledger or wire-refresh value. Dirty IDs and the current epoch are left untouched.
func (c *Curator) adoptResumeKBProjects(cache *store.KBProjectsCache) {
	if cache == nil || len(cache.Entries) == 0 {
		return
	}
	c.kbEnsure()
	c.kbMu.Lock()
	defer c.kbMu.Unlock()
	rt := c.kbRuntimeLocked()
	// Copy-on-write: a concurrent targeted refresh builds its result from the detached, sorted cache value, never
	// from rt.entries after releasing kbMu. Mutating the old map in place would race with that reader.
	var next map[string]store.KBProjectCacheEntry
	for _, ce := range cache.Entries {
		if ce.ID == "" {
			continue
		}
		cur, ok := rt.entries[ce.ID]
		if !ok || kbCacheEntryFetchedAfter(ce, cur) {
			if next == nil {
				next = maps.Clone(rt.entries)
			}
			ce.Aliases = slices.Clone(ce.Aliases)
			ce.Dirs = slices.Clone(ce.Dirs)
			next[ce.ID] = ce
		}
	}
	if next != nil {
		rt.entries = next
	}
	if kbCacheTimestampAfter(cache.FullReconciledAt, rt.fullAt) {
		rt.fullAt = cache.FullReconciledAt
	}
}

func kbCacheTimestampAfter(candidate, current string) bool {
	if candidate == "" {
		return false
	}
	ct, err := time.Parse(time.RFC3339Nano, candidate)
	if err != nil {
		return false
	}
	if current == "" {
		return true
	}
	rt, err := time.Parse(time.RFC3339Nano, current)
	if err != nil {
		return true
	}
	return ct.After(rt)
}

func kbCacheEntryFetchedAfter(candidate, current store.KBProjectCacheEntry) bool {
	return kbCacheTimestampAfter(candidate.FetchedAt, current.FetchedAt)
}

// RefreshKBProjects is the wire-index path: unlike exit compilation it refuses to replace a good partial list when
// the list or an entity read fails, matching the background refresher's all-or-nothing contract. The caller applies
// the returned projects to its own index, so this path does not invoke OnKBProjects a second time.
func (c *Curator) RefreshKBProjects(ctx context.Context) ([]entry.KBProject, error) {
	return c.fetchKBProjects(ctx, true, false, "wire_places")
}

func kbCacheFullDue(fullAt string, now time.Time) bool {
	if fullAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, fullAt)
	if err != nil {
		return true
	}
	return !now.Before(t.Add(kbProjectsFullReconcileAge))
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

func (c *Curator) fetchKBProjects(ctx context.Context, strict, notify bool, logPrefix string) ([]entry.KBProject, error) {
	if logPrefix == "" {
		logPrefix = "exits"
	}
	if c.Src == nil {
		if strict {
			return nil, nil
		}
		return c.lastProjects(), nil
	}
	src := c.src(ctx)
	now := c.now().UTC()
	nowText := now.Format(time.RFC3339Nano)

	c.kbEnsure()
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
	fullAt := rt.fullAt
	epoch := rt.epoch
	c.kbMu.Unlock()

	// Targeted fast path: when the cache is warm (within the 7-day full reconcile window) and only a small set
	// of explicit project ids changed, fetch those ids directly via kb.get without issuing a full kb.list("projects").
	if !dirtyAll && len(dirty) > 0 && len(dirty) <= kbProjectsTargetedMax && len(snapshot) > 0 && !kbCacheFullDue(fullAt, now) {
		if projects, handled, err := c.fetchKBProjectsTargeted(ctx, src, nowText, snapshot, dirty, epoch, strict, notify, logPrefix); handled {
			return projects, err
		}
	}

	es, err := src.List(ctx, "projects")
	if err != nil {
		if !strict {
			c.logf("%s: knowledge-base projects not read: %v", logPrefix, err)
			return c.lastProjects(), nil
		}
		return nil, err
	}
	if cerr := ctx.Err(); cerr != nil {
		if !strict {
			c.logf("%s: knowledge-base projects not read: %v", logPrefix, cerr)
			return c.lastProjects(), nil
		}
		return nil, cerr
	}

	// Re-snapshot cache state after List in case concurrent MarkKBProjectsDirty calls arrived.
	c.kbMu.Lock()
	rt = c.kbRuntimeLocked()
	snapshot = make(map[string]store.KBProjectCacheEntry, len(rt.entries))
	for id, ce := range rt.entries {
		snapshot[id] = ce
	}
	dirty = make(map[string]struct{}, len(rt.dirty))
	for id := range rt.dirty {
		dirty[id] = struct{}{}
	}
	dirtyAll = rt.dirtyAll
	epoch = rt.epoch
	c.kbMu.Unlock()

	out := make([]entry.KBProject, len(es))
	omit := make([]bool, len(es))
	jobs := make([]kbGetJob, 0, len(es))
	hits := 0
	for i, le := range es {
		at := kbListUpdatedAt(le)
		ce, cached := snapshot[le.ID]
		_, dirtyID := dirty[le.ID]
		fresh := cached && !kbCacheEntryDue(ce, now) && !dirtyID && !dirtyAll &&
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
		if !strict {
			c.logf("%s: knowledge-base projects not read: %v", logPrefix, cerr)
			return c.lastProjects(), nil
		}
		return nil, cerr
	}

	byIdx := make(map[int]kbGetOutcome, len(outcomes))
	for _, oc := range outcomes {
		byIdx[oc.idx] = oc
	}
	updates := make(map[string]store.KBProjectCacheEntry, len(outcomes))
	succeeded := make(map[string]bool, len(outcomes))
	missing := make(map[string]bool)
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
			succeeded[le.ID] = true // confirmed absent from the entity store; drop any stale cached metadata.
			missing[le.ID] = true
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
	for id := range missing {
		delete(next, id)
	}
	rt.entries = next
	if failures == 0 {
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

	projects := make([]entry.KBProject, 0, len(es))
	for i := range out {
		if !omit[i] && out[i].ID != "" {
			projects = append(projects, out[i])
		}
	}
	if c.St != nil && c.St.Dir != "" {
		c.persistKBProjects(ctx, cache)
	}
	if notify && failures == 0 && c.OnKBProjects != nil && ctx.Err() == nil {
		c.OnKBProjects(cloneKBProjectList(projects))
	}
	if strict && firstErr != nil {
		return nil, firstErr
	}
	return projects, nil
}

// fetchKBProjectsTargeted refreshes only the small set of dirty project ids via direct kb.get calls,
// avoiding a full kb.list("projects") scan when the cache is warm. It returns handled=false only if a
// brand-new project returned no name in its metadata and requires a list pass to resolve its name.
func (c *Curator) fetchKBProjectsTargeted(
	ctx context.Context,
	src kbsrc.Source,
	nowText string,
	snapshot map[string]store.KBProjectCacheEntry,
	dirty map[string]struct{},
	epoch uint64,
	strict, notify bool,
	logPrefix string,
) ([]entry.KBProject, bool, error) {
	dirtyIDs := make([]string, 0, len(dirty))
	for id := range dirty {
		dirtyIDs = append(dirtyIDs, id)
	}
	sort.Strings(dirtyIDs)

	jobs := make([]kbGetJob, 0, len(dirtyIDs))
	hits := len(snapshot)
	for i, id := range dirtyIDs {
		ce, existed := snapshot[id]
		if existed && hits > 0 {
			hits--
		}
		jobs = append(jobs, kbGetJob{
			idx:       i,
			listEntry: wire.KBEntry{Kind: "projects", ID: id, Name: ce.Name},
			listAt:    ce.ListUpdatedAt,
		})
	}
	stats := kbProjectsFetchStats{Listed: 0, CacheHits: hits, Gets: len(jobs)}
	outcomes := c.getKBProjectDetails(ctx, src, jobs, &stats)
	if cerr := ctx.Err(); cerr != nil {
		if !strict {
			c.logf("%s: knowledge-base projects not read: %v", logPrefix, cerr)
			return c.lastProjects(), true, nil
		}
		return nil, true, cerr
	}

	byIdx := make(map[int]kbGetOutcome, len(outcomes))
	for _, oc := range outcomes {
		byIdx[oc.idx] = oc
	}
	updates := make(map[string]store.KBProjectCacheEntry, len(outcomes))
	succeeded := make(map[string]bool, len(outcomes))
	missing := make(map[string]bool)
	failures := 0
	var firstErr error
	for _, job := range jobs {
		oc, ok := byIdx[job.idx]
		if !ok {
			continue
		}
		id := job.listEntry.ID
		if oc.err == nil {
			name := strings.TrimSpace(oc.meta.Name)
			if name == "" {
				name = job.listEntry.Name
			}
			if name == "" {
				// New project without name in metadata: fall back to a full List pass.
				return nil, false, nil
			}
			succeeded[id] = true
			updates[id] = store.KBProjectCacheEntry{
				ID:            id,
				Name:          name,
				Aliases:       slices.Clone(oc.meta.Aliases),
				Dirs:          slices.Clone(oc.meta.Dirs),
				MergedInto:    oc.meta.MergedInto,
				ListUpdatedAt: job.listAt,
				FetchedAt:     nowText,
			}
			continue
		}
		if oc.notFound {
			succeeded[id] = true
			missing[id] = true
			continue
		}
		failures++
		if firstErr == nil {
			firstErr = oc.err
		}
	}
	stats.Failures = failures

	c.kbMu.Lock()
	rt := c.kbRuntimeLocked()
	next := make(map[string]store.KBProjectCacheEntry, len(rt.entries)+len(updates))
	for id, ce := range rt.entries {
		next[id] = ce
	}
	for id, ce := range updates {
		next[id] = ce
	}
	for id := range missing {
		delete(next, id)
	}
	rt.entries = next
	if rt.epoch == epoch {
		for id := range succeeded {
			delete(rt.dirty, id)
		}
	}
	rt.stats = stats
	cache := kbCacheValue(rt.fullAt, next)
	c.kbMu.Unlock()

	// cache.Entries is a deep-copied, ID-sorted snapshot made under kbMu; do not read next or rt.entries here.
	projects := make([]entry.KBProject, 0, len(cache.Entries))
	for _, ce := range cache.Entries {
		if ce.MergedInto != "" || ce.ID == "" {
			continue
		}
		projects = append(projects, kbProjectFromCache(ce.ID, ce.Name, ce))
	}
	if c.St != nil && c.St.Dir != "" {
		c.persistKBProjects(ctx, cache)
	}
	if notify && failures == 0 && c.OnKBProjects != nil && ctx.Err() == nil {
		c.OnKBProjects(cloneKBProjectList(projects))
	}
	if strict && firstErr != nil {
		return nil, true, firstErr
	}
	return projects, true, nil
}

// persistKBProjects updates only the performance cache. Outside a transaction it preserves the ledger's
// authoritative Projects and synchronizes the split manifest; during a daily pass it stages the cache for the
// Stage 5 sidecar write, and Begin/Abort/Reload discard it if the pass does not commit.
func (c *Curator) persistKBProjects(ctx context.Context, cache *store.KBProjectsCache) {
	if c.St == nil || c.St.Dir == "" || cache == nil || isDryRunContext(ctx) {
		return
	}
	if c.St.TxnActive() {
		c.St.StageKBProjectsCache(cache)
		return
	}
	if _, err := c.St.UpdateKBProjectsFile(nil, cache); err != nil {
		if errors.Is(err, store.ErrTxnActive) {
			c.St.StageKBProjectsCache(cache) // a transaction began between the check and the write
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
						lim.note(err)
						lim.release()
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

func kbCacheEntryDue(ce store.KBProjectCacheEntry, now time.Time) bool {
	if strings.TrimSpace(ce.FetchedAt) == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, ce.FetchedAt)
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
