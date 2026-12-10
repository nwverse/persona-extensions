package main

import (
	"container/list"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"time"
)

const (
	vanityTTL       = 7 * 24 * time.Hour
	profileTTL      = 8 * time.Hour
	libraryTTL      = 8 * time.Hour
	presenceTTL     = 10 * time.Minute
	recentTTL       = 15 * time.Minute
	wishlistTTL     = 30 * time.Minute
	achievementsTTL = 6 * time.Hour
	maxStaleAge     = 7 * 24 * time.Hour
	retryDelay      = 30 * time.Second
)

type reading[T any] struct {
	Data  *T
	Issue problem
	Stale bool
	At    time.Time
}

type cacheRecord[T any] struct {
	Scope string    `json:"scope"`
	At    time.Time `json:"at"`
	Data  *T        `json:"data"`

	staleShown bool
}

type viewReadKey struct{}

type cacheEnv struct {
	disk *cacheDisk
	work *cacheWork
	now  func() time.Time
}

// The gate coalesces refreshes. Readers can use the snapshot while another
// caller holds the gate to fetch or persist an update.
type cacheSlot[T any] struct {
	cacheEnv
	name       string
	gate       chan struct{}
	mu         sync.Mutex
	loaded     bool
	epoch      uint64
	record     cacheRecord[T]
	mergeStale func(current, previous *T) *T
	isFresh    func(*T) bool
	retryScope string
	retryAt    time.Time
	failedRead reading[T]
}

func newSlot[T any](env cacheEnv, name string) *cacheSlot[T] {
	return &cacheSlot[T]{cacheEnv: env, name: name, gate: make(chan struct{}, 1)}
}

func (s *cacheSlot[T]) read(ctx context.Context, scope string, ttl time.Duration, refresh bool, fetch func(context.Context) (*T, problem)) reading[T] {
	return s.readWith(ctx, scope, ttl, refresh, maxStaleAge, s.work != nil, fetch)
}

// Some tool reads verify account ownership or friend membership before making
// further requests. They can reuse a fresh record and wait for any refresh.
func (s *cacheSlot[T]) readThrough(ctx context.Context, scope string, ttl time.Duration, refresh bool,
	staleLimit time.Duration, fetch func(context.Context) (*T, problem)) reading[T] {
	return s.readWith(ctx, scope, ttl, refresh, staleLimit, false, fetch)
}

func (s *cacheSlot[T]) readWith(ctx context.Context, scope string, ttl time.Duration, refresh bool, staleLimit time.Duration,
	swr bool, fetch func(context.Context) (*T, problem)) reading[T] {
	viewRead := ctx.Value(viewReadKey{}) == true
	if !refresh {
		if out, epoch, ready, revalidate := s.cached(scope, ttl, staleLimit, swr, viewRead); ready {
			if out.Data != nil {
				s.disk.touch(s.name, epoch)
			}
			if revalidate {
				s.refresh(scope, ttl, epoch, fetch)
			}
			return out
		}
	}

	select {
	case s.gate <- struct{}{}:
		defer func() { <-s.gate }()
	case <-ctx.Done():
		return s.interrupted(scope, staleLimit, sanitizeError(ctx.Err()), viewRead)
	}
	if !refresh {
		if out, epoch, ready, _ := s.cached(scope, ttl, staleLimit, false, viewRead); ready {
			if out.Data != nil {
				s.disk.touch(s.name, epoch)
			}
			return out
		}
	}
	if ctx.Err() != nil {
		return s.interrupted(scope, staleLimit, sanitizeError(ctx.Err()), viewRead)
	}
	epoch := s.disk.generation()
	data, issue := fetch(ctx)
	out, _ := s.update(scope, epoch, data, issue, staleLimit, false)
	return out
}

func (s *cacheSlot[T]) refresh(scope string, ttl time.Duration, epoch uint64, fetch func(context.Context) (*T, problem)) {
	select {
	case s.gate <- struct{}{}:
	default:
		return
	}
	if !s.work.start(func(ctx context.Context) {
		defer func() { <-s.gate }()
		if _, current, _, revalidate := s.cached(scope, ttl, maxStaleAge, true, false); current != epoch || !revalidate {
			return
		}
		ctx, cancel := context.WithTimeout(ctx, readBudget)
		defer cancel()
		data, issue := fetch(ctx)
		if _, invalidate := s.update(scope, epoch, data, issue, maxStaleAge, true); invalidate {
			s.work.invalidate(invalidatePage | invalidateSummary)
		}
	}) {
		<-s.gate
	}
}

func (s *cacheSlot[T]) loadLocked() {
	epoch := s.disk.generation()
	if s.loaded && s.epoch == epoch {
		return
	}
	s.record = cacheRecord[T]{}
	s.retryScope, s.retryAt, s.failedRead = "", time.Time{}, reading[T]{}
	if raw := s.disk.read(s.name, epoch); raw != nil {
		var record cacheRecord[T]
		if json.Unmarshal(raw, &record) == nil {
			s.record = record
		}
	}
	s.loaded, s.epoch = true, epoch
}

func (s *cacheSlot[T]) cached(scope string, ttl, staleLimit time.Duration, swr, viewRead bool) (out reading[T], epoch uint64, ready, revalidate bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	now := s.now()
	if s.retryScope == scope && !s.retryAt.IsZero() {
		if now.Before(s.retryAt) {
			out = s.failedRead
			if out.Issue.temporary() {
				out = s.withStaleLocked(scope, staleLimit, out, viewRead)
			}
			return out, s.epoch, true, false
		}
	} else if age := now.Sub(s.record.At); s.record.Scope == scope && s.record.Data != nil &&
		age >= 0 && age < ttl && (s.isFresh == nil || s.isFresh(s.record.Data)) {
		return reading[T]{Data: s.record.Data, At: s.record.At}, s.epoch, true, false
	}
	if swr {
		out = s.withStaleLocked(scope, staleLimit, s.failedForScope(scope), viewRead)
		if out.Stale {
			return out, s.epoch, true, true
		}
	}
	return reading[T]{}, s.epoch, false, false
}

func (s *cacheSlot[T]) failedForScope(scope string) reading[T] {
	if s.retryScope == scope && s.failedRead.Issue.temporary() {
		// Reuse a prior error to label the snapshot while retrying.
		return reading[T]{Issue: s.failedRead.Issue}
	}
	return reading[T]{}
}

func (s *cacheSlot[T]) interruptedRead(scope string, issue problem) reading[T] {
	return s.interrupted(scope, maxStaleAge, issue, false)
}

func (s *cacheSlot[T]) interrupted(scope string, staleLimit time.Duration, issue problem, viewRead bool) reading[T] {
	out := reading[T]{Issue: issue}
	if !issue.temporary() {
		return out
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.withStaleLocked(scope, staleLimit, out, viewRead)
}

func (s *cacheSlot[T]) withStaleLocked(scope string, staleLimit time.Duration, out reading[T], viewRead bool) reading[T] {
	age := s.now().Sub(s.record.At)
	if staleLimit <= 0 || s.record.Scope != scope || s.record.Data == nil || age < 0 || age > staleLimit {
		return out
	}
	snapshot := s.record.Data
	if out.Data != nil {
		if s.mergeStale == nil {
			return out
		}
		snapshot = s.mergeStale(out.Data, snapshot)
		if snapshot == nil {
			return out
		}
	}
	if viewRead {
		s.record.staleShown = true
	}
	return reading[T]{Data: snapshot, Issue: out.Issue, Stale: true, At: s.record.At}
}

func (s *cacheSlot[T]) update(scope string, epoch uint64, data *T, issue problem, staleLimit time.Duration, background bool) (reading[T], bool) {
	s.mu.Lock()
	s.loadLocked()
	if issue == "" && data == nil {
		issue = problemResponse
	}
	out := reading[T]{Data: data, Issue: issue}
	if s.epoch != epoch || issue == problemCanceled {
		s.mu.Unlock()
		return out, false
	}
	if issue == "" {
		prior := s.record
		recovered := s.retryScope == scope && s.failedRead.Issue != ""
		record := cacheRecord[T]{Scope: scope, At: s.now(), Data: data}
		s.record = record
		s.retryAt, s.failedRead = time.Time{}, reading[T]{}
		s.mu.Unlock()
		if raw, err := json.Marshal(record); err == nil {
			s.disk.write(s.name, epoch, raw)
		}
		clearLabel := prior.staleShown && (s.isFresh == nil || s.isFresh(data))
		invalidate := background && (clearLabel || recovered || prior.Scope != scope || !reflect.DeepEqual(prior.Data, data))
		return reading[T]{Data: data, At: record.At}, invalidate && epoch == s.disk.generation()
	}
	s.retryScope, s.retryAt, s.failedRead = scope, s.now().Add(retryDelay), out
	if issue.temporary() {
		out = s.withStaleLocked(scope, staleLimit, out, false)
		s.mu.Unlock()
		return out, false
	}

	// Discard hidden or invalid data. Wishlist visibility applies across languages.
	remove := s.record.Scope == scope || issue == problemWishlist
	changed := remove && s.record.Data != nil
	if remove {
		s.record = cacheRecord[T]{}
	}
	s.mu.Unlock()
	if remove {
		s.disk.remove(s.name, epoch)
	}
	return out, background && changed && epoch == s.disk.generation()
}

// peek supplies previously observed values without starting network work.
func (s *cacheSlot[T]) peek(scope string, maxAge time.Duration) *T {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	age := s.now().Sub(s.record.At)
	if s.record.Scope == scope && age >= 0 && age <= maxAge {
		return s.record.Data
	}
	return nil
}

func (s *cacheSlot[T]) snapshot() cacheRecord[T] {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return s.record
}

// keyedCache bounds the in-memory slots independently of the shared disk LRU.
// Active reads stay pinned so per-key refreshes cannot be duplicated by eviction.
type keyedCache[T any] struct {
	cacheEnv
	kind  string
	mu    sync.Mutex
	slots map[string]*list.Element
	lru   list.List
}

type keyedSlot[T any] struct {
	key   string
	slot  *cacheSlot[T]
	users int
}

func newKeyedCache[T any](env cacheEnv, kind string) keyedCache[T] {
	return keyedCache[T]{cacheEnv: env, kind: kind, slots: make(map[string]*list.Element)}
}

func (c *keyedCache[T]) peek(key string, maxAge time.Duration) *T {
	c.mu.Lock()
	element := c.slots[key]
	c.mu.Unlock()
	if element != nil {
		return element.Value.(*keyedSlot[T]).slot.peek(key, maxAge)
	}
	return newSlot[T](c.cacheEnv, keyedCacheName(c.kind, key)).peek(key, maxAge)
}

func (c *keyedCache[T]) read(ctx context.Context, key string, ttl time.Duration, refresh bool,
	fetch func(context.Context) (*T, problem)) reading[T] {
	c.mu.Lock()
	element := c.slots[key]
	if element == nil {
		entry := &keyedSlot[T]{key: key, slot: newSlot[T](c.cacheEnv, keyedCacheName(c.kind, key))}
		element = c.lru.PushBack(entry)
		c.slots[key] = element
	}
	c.lru.MoveToBack(element)
	entry := element.Value.(*keyedSlot[T])
	entry.users++
	c.trim()
	c.mu.Unlock()

	out := entry.slot.read(ctx, key, ttl, refresh, fetch)
	c.mu.Lock()
	entry.users--
	c.trim()
	c.mu.Unlock()
	return out
}

func (c *keyedCache[T]) trim() {
	for item := c.lru.Front(); item != nil && len(c.slots) > cacheKinds[c.kind].files; {
		next := item.Next()
		entry := item.Value.(*keyedSlot[T])
		if entry.users == 0 && len(entry.slot.gate) == 0 {
			delete(c.slots, entry.key)
			c.lru.Remove(item)
		}
		item = next
	}
}

// visitSnapshots reads existing records of this kind across cache keys. It
// starts no refreshes and does not add slots or promote a disk scan in the LRU.
func (c *keyedCache[T]) visitSnapshots(prefix string, visit func(string, cacheRecord[T])) {
	now, epoch := c.now(), c.disk.generation()
	use := func(record cacheRecord[T]) {
		age := now.Sub(record.At)
		if key, ok := strings.CutPrefix(record.Scope, prefix); ok && record.Data != nil && age >= 0 && age <= maxStaleAge {
			visit(key, record)
		}
	}
	c.mu.Lock()
	slots := make(map[string]*cacheSlot[T], len(c.slots))
	for key, item := range c.slots {
		if strings.HasPrefix(key, prefix) {
			slot := item.Value.(*keyedSlot[T]).slot
			slots[slot.name] = slot
		}
	}
	c.mu.Unlock()
	for _, slot := range slots {
		use(slot.snapshot())
	}
	for _, name := range c.disk.names(c.kind) {
		if slots[name] != nil {
			continue
		}
		var record cacheRecord[T]
		if raw := c.disk.readFile(name, epoch, false); raw != nil && json.Unmarshal(raw, &record) == nil {
			use(record)
		}
	}
}
