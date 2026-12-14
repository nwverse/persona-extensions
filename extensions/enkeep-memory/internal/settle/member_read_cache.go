package settle

import (
	"crypto/sha256"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

const (
	// DefaultMemberReadCacheMaxEntries bounds the total number of hot and cold
	// leaf member readings retained by one pass-scoped MemberReadCache.
	DefaultMemberReadCacheMaxEntries = 2048
	// DefaultMemberReadCacheMaxBytes bounds the estimated heap footprint of one
	// pass-scoped MemberReadCache (2 MiB). Entries that would exceed either cap
	// degrade cleanly to direct computation without growing the cache.
	DefaultMemberReadCacheMaxBytes = 2 << 20
)

type hotMemberCacheKey struct {
	entryPtr   *entry.Entry
	claimsPtr  *entry.Claims
	seedPtr    *entry.SeedInfo
	born       string
	claimsSeen string
	claimsLen  int
	evLen      int
	personFact bool
	supersede  bool
	ctxDigest  [32]byte
}

type coldMemberCacheKey struct {
	coldPtr   *entry.ColdClaimMember
	groupsLen int
	supersede bool
	ctxDigest [32]byte
}

type cachedHotMember struct {
	groups   []ClaimGroupReading
	fallback string
}

// MemberReadCache is a short-lived, pass-scoped, concurrency-safe hard-capped
// cache for pure (zero-correction) leaf entry and cold claim member readings.
// Once either the entry-count or estimated-byte cap is reached, misses compute
// directly without inserting so memory stays strictly bounded and output stays
// identical to the uncached path.
type MemberReadCache struct {
	mu         sync.RWMutex
	maxEntries int
	maxBytes   int
	curBytes   int
	hot        map[hotMemberCacheKey]cachedHotMember
	cold       map[coldMemberCacheKey][]ClaimGroupReading
}

// NewMemberReadCache creates a bounded pass-scoped MemberReadCache.
// Non-positive limits default to DefaultMemberReadCacheMaxEntries and
// DefaultMemberReadCacheMaxBytes.
func NewMemberReadCache(maxEntries, maxBytes int) *MemberReadCache {
	if maxEntries <= 0 {
		maxEntries = DefaultMemberReadCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMemberReadCacheMaxBytes
	}
	return &MemberReadCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

// Len reports the total number of cached hot and cold member entries.
func (c *MemberReadCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	n := len(c.hot) + len(c.cold)
	c.mu.RUnlock()
	return n
}

// Bytes reports the current estimated heap bytes held by c.
func (c *MemberReadCache) Bytes() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	n := c.curBytes
	c.mu.RUnlock()
	return n
}

// Clear releases all cached member readings so transient memory is reclaimed.
func (c *MemberReadCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.hot = nil
	c.cold = nil
	c.curBytes = 0
	c.mu.Unlock()
}

// MemberCacheContextDigest computes a deterministic digest over the context
// slices/maps (KnownProjects, MainSpaceNames, TodoClosed) that affect pure
// leaf applicability computation.
func MemberCacheContextDigest(knownProjects, mainSpaceNames []string, todoClosed map[string]string) [32]byte {
	var stack [512]byte
	b := stack[:0]
	appendStr := func(s string) {
		b = strconv.AppendInt(b, int64(len(s)), 10)
		b = append(b, ':')
		b = append(b, s...)
		b = append(b, ';')
	}
	b = strconv.AppendInt(b, int64(len(knownProjects)), 10)
	b = append(b, ';')
	for _, p := range knownProjects {
		appendStr(strings.TrimSpace(p))
	}
	b = strconv.AppendInt(b, int64(len(mainSpaceNames)), 10)
	b = append(b, ';')
	for _, m := range mainSpaceNames {
		appendStr(strings.TrimSpace(m))
	}
	b = strconv.AppendInt(b, int64(len(todoClosed)), 10)
	b = append(b, ';')
	if len(todoClosed) > 0 {
		keys := make([]string, 0, len(todoClosed))
		for k := range todoClosed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			appendStr(k)
			appendStr(todoClosed[k])
		}
	}
	return sha256.Sum256(b)
}

func estimateMemberGroupsBytes(groups []ClaimGroupReading) int {
	n := 128
	for i := range groups {
		g := &groups[i]
		n += 384 + len(g.Group.ID) + len(g.Group.Sit) + len(g.Group.Exc)
		n += len(g.Input.Scopes)*40 + len(g.Input.Evidence)*128 + len(g.Input.AddressedActors)*16
		n += len(g.App.Citations) * 96
		n += (len(g.App.Place.LimitedTo) + len(g.App.Place.UsedAt) + len(g.App.Place.NotApplicableAt) + len(g.App.Place.WidenedTo)) * 96
		n += len(g.App.Place.Basis) * 24
	}
	return n
}

func cloneMemberGroupsWithID(src []ClaimGroupReading, ctxID string) []ClaimGroupReading {
	if len(src) == 0 {
		return nil
	}
	out := make([]ClaimGroupReading, len(src))
	copy(out, src)
	for i := range out {
		id := ctxID + out[i].Input.ID
		out[i].Input.ID = id
		out[i].App.ID = strings.TrimSpace(id)
	}
	return out
}

func detachMemberGroupsForCache(src []ClaimGroupReading, origCtxID string) ([]ClaimGroupReading, bool) {
	if len(src) == 0 {
		return nil, true
	}
	out := make([]ClaimGroupReading, len(src))
	copy(out, src)
	for i := range out {
		inID := out[i].Input.ID
		switch {
		case inID == origCtxID:
			out[i].Input.ID = ""
		case len(inID) > len(origCtxID) && strings.HasPrefix(inID, origCtxID) && inID[len(origCtxID)] == '#':
			out[i].Input.ID = inID[len(origCtxID):]
		default:
			return nil, false
		}
		out[i].App.ID = ""
	}
	return out, true
}

func (c *MemberReadCache) getHot(key hotMemberCacheKey, ctxID string) ([]ClaimGroupReading, string, bool) {
	c.mu.RLock()
	v, ok := c.hot[key]
	c.mu.RUnlock()
	if !ok {
		return nil, "", false
	}
	return cloneMemberGroupsWithID(v.groups, ctxID), v.fallback, true
}

func (c *MemberReadCache) putHot(key hotMemberCacheKey, groups []ClaimGroupReading, fallback string, origCtxID string) {
	detached, ok := detachMemberGroupsForCache(groups, origCtxID)
	if !ok {
		return
	}
	est := estimateMemberGroupsBytes(detached) + len(fallback) + 128
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.hot[key]; exists {
		return
	}
	if len(c.hot)+len(c.cold) >= c.maxEntries || c.curBytes+est > c.maxBytes {
		return
	}
	if c.hot == nil {
		c.hot = make(map[hotMemberCacheKey]cachedHotMember, min(c.maxEntries, 64))
	}
	c.hot[key] = cachedHotMember{
		groups:   detached,
		fallback: fallback,
	}
	c.curBytes += est
}

func (c *MemberReadCache) getCold(key coldMemberCacheKey, ctxID string) ([]ClaimGroupReading, bool) {
	c.mu.RLock()
	groups, ok := c.cold[key]
	c.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return cloneMemberGroupsWithID(groups, ctxID), true
}

func (c *MemberReadCache) putCold(key coldMemberCacheKey, groups []ClaimGroupReading, origCtxID string) {
	detached, ok := detachMemberGroupsForCache(groups, origCtxID)
	if !ok {
		return
	}
	est := estimateMemberGroupsBytes(detached) + 96
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.cold[key]; exists {
		return
	}
	if len(c.hot)+len(c.cold) >= c.maxEntries || c.curBytes+est > c.maxBytes {
		return
	}
	if c.cold == nil {
		c.cold = make(map[coldMemberCacheKey][]ClaimGroupReading, min(c.maxEntries, 64))
	}
	c.cold[key] = detached
	c.curBytes += est
}
