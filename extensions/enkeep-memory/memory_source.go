package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
)

// memorySourceID is the memory_sources contribution's id (persona-extension.json).
const memorySourceID = "memory"

// standingProfile resolves the WP-1.5 standing nucleus profile for memory.entries and ExitTrace
// compilation. The shipped manifest declares the standing_profile switch (default "legacy", enum
// legacy|core15). The in-process configuration projection lives in internal/curate/config.go, which
// the Wave 1 track-B file boundary for this package does not modify (the parallel track owns the
// shared Config surface for settle_v2); this resolver therefore follows the extension's established
// env-override convention used by ENKEEP_OVERVIEW_STANDING and ENKEEP_STANDING_AUTO_PROMOTE:
// ENKEEP_STANDING_PROFILE wins when set, otherwise the safe default "legacy". Once the curate.Config
// field is added, read a.c.Cfg.StandingProfile here with the same env precedence; the memsrc layer
// already accepts the profile explicitly through Params/ResidentOptions.
func (a *app) standingProfile() string {
	if v := strings.TrimSpace(os.Getenv(memsrc.StandingProfileEnv)); v != "" {
		return memsrc.NormalizeStandingProfile(v)
	}
	return memsrc.StandingProfileLegacy
}

// standingAllocMode maps the resolved profile onto the memsrc selection mode channel that
// compileStandingWithOptions projects into ResidentOptions (its effective-options copy carries
// AllocMode but not the newer StandingProfile field). Legacy returns "" so the default v06 allocator
// and any carrier alloc-mode A/B selection behave exactly as before.
func (a *app) standingAllocMode() string {
	if a.standingProfile() == memsrc.StandingProfileCore15 {
		return memsrc.StandingProfileCore15
	}
	return ""
}

type personPortraitsCacheKey struct {
	st           *store.State
	entriesLen   int
	contactsLen  int
	mergesLen    int
	graphMerges  int
	graphNodes   int
	k14On        bool
	k15On        bool
	today        string
	focusLimit   int
	lang         string
	dualChannel  bool
	gen          uint64
	liveDeltaGen uint64
}

type extrasCacheKey struct {
	ppKey            personPortraitsCacheKey
	asOfDay          string
	ov               *overview.State
	ovPatternsLen    int
	led              *ledger.State
	ledRulesLen      int
	ledTombstonesLen int
	ledUpdatedAt     string
	pt               *portrait.Portrait
	ptGeneratedAt    string
	ptBasisHash      string
	ptTombstonesLen  int
	rbCacheVersion   uint64
	includeAllLedger bool
	promoteMode      string // I-3 standing_auto_promote: shadow and active compile different extras
	ovStanding       string // v0.7 overview_standing: single keeps overview patterns recall-only
	liveDeltaGen     uint64 // v0.7 D8: bumps on any LiveDelta append or truncation
}

type exitTraceCacheKey struct {
	extrasKey extrasCacheKey
	room      int
	profile   string // WP-1.5 standing profile (legacy | core15)
}

// sfGroup is a lightweight stdlib-only singleflight coalescer preventing duplicate concurrent cold
// rebuilds of cachedPersonPortraits and buildExtras without introducing external dependencies.
type sfCall[V any] struct {
	wg  sync.WaitGroup
	val V
}

type sfGroup[K comparable, V any] struct {
	mu    sync.Mutex
	calls map[K]*sfCall[V]
}

func (g *sfGroup[K, V]) Do(key K, fn func() V) V {
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[K]*sfCall[V])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val
	}
	c := &sfCall[V]{}
	c.wg.Add(1)
	g.calls[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.calls, key)
		g.mu.Unlock()
		c.wg.Done()
	}()
	c.val = fn()
	return c.val
}

type (
	personPortraitsSF = sfGroup[personPortraitsCacheKey, []entry.PersonPortraitExport]
	extrasBuildSF     = sfGroup[extrasCacheKey, []memsrc.Extra]
)

type memorySourceCache struct {
	gen              uint64
	ppKey            personPortraitsCacheKey
	ppValid          bool
	ppItems          []entry.PersonPortraitExport
	ppBuilds         uint64
	memKey           extrasCacheKey
	memValid         bool
	memExtras        []memsrc.Extra
	memExtrasGen     uint64
	memBuilds        uint64
	traceExtrasKey   extrasCacheKey
	traceExtrasValid bool
	traceExtras      []memsrc.Extra
	exitKey          exitTraceCacheKey
	exitValid        bool
	exitCands        []memsrc.Candidate
	exitTraces       []entry.ExitTraceItem
}

func (a *app) invalidateMemoryCaches() {
	if a == nil {
		return
	}
	a.memCacheMu.Lock()
	a.memCache.gen++
	a.memCache.ppKey = personPortraitsCacheKey{}
	a.memCache.ppValid = false
	a.memCache.ppItems = nil
	a.memCache.memKey = extrasCacheKey{}
	a.memCache.memValid = false
	a.memCache.memExtras = nil
	a.memCache.traceExtrasKey = extrasCacheKey{}
	a.memCache.traceExtrasValid = false
	a.memCache.traceExtras = nil
	a.memCache.exitKey = exitTraceCacheKey{}
	a.memCache.exitValid = false
	a.memCache.exitCands = nil
	a.memCache.exitTraces = nil
	a.memCacheMu.Unlock()
	if a.c != nil && a.c.St != nil {
		a.c.St.LiveDelta().ClearOverlayCache()
	}
	memsrc.ClearPagePoolCache()
}

func (a *app) liveDeltaGen() uint64 {
	if a == nil || a.c == nil || a.c.St == nil {
		return 0
	}
	return a.c.St.LiveDelta().Gen()
}

func (a *app) effectiveState(base *store.State) *store.State {
	if a == nil || a.c == nil || base == nil {
		return base
	}
	eff, _, _ := a.c.EffectiveState(base)
	return eff
}

// memory answers the hub's memory_sources calls (memory.entries, 0.2.0-beta.42): one page of the curated entries,
// read from the last published snapshot, never from the live state (a run holds the store's lock for its whole pass,
// and the call has 5 seconds). Read-only. Before the first snapshot it answers not_ready.
func (a *app) memory(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "entries" {
		return nil, ext.UnknownMethod("memory." + method)
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	var p memsrc.Params
	if err := strictDecode(raw, &p); err != nil {
		return nil, &ext.Error{Code: "invalid", Message: "invalid memory.entries parameters: " + err.Error()}
	}
	if p.Contribution != memorySourceID {
		return nil, ext.NoContribution(p.Contribution)
	}
	if p.Limit < 1 || p.Limit > memsrc.MaxLimit || len(p.After) > memsrc.MaxAfter {
		return nil, &ext.Error{Code: "invalid", Message: fmt.Sprintf("limit is 1 to %d, after at most %d bytes", memsrc.MaxLimit, memsrc.MaxAfter)}
	}
	res, _, err := a.memoryPageCtx(ctx, p)
	if errors.Is(err, memsrc.ErrBadAfter) {
		return nil, &ext.Error{Code: "invalid", Message: err.Error()}
	}
	return res, err
}

// exportPersonPortraitsFromState builds Focus Roster dual-channel exports purely from a read-only state snapshot.
// When dualChannel is false, private Channel 2 fields (PortraitSummary, Inferred, UserEvals, ReportedMentions)
// are stripped so memsrc emits only objective Channel 1 (person:fact:<id>) items.
func exportPersonPortraitsFromState(st *store.State, today string, focusLimit int, lang string, dualChannel bool) []entry.PersonPortraitExport {
	if st == nil || len(st.Contacts) == 0 || !entry.On(st.Switches, entry.K14People) {
		return nil
	}
	in := people.Input{
		Entries:     st.Entries,
		Contacts:    st.Contacts,
		Merges:      st.PersonMerges,
		GraphMerges: graph.PersonMergesFromGraph(st),
		Switches:    st.Switches,
		Rhythm:      st.Rhythm,
		QuoteOf:     st.QuoteOf,
		Today:       today,
	}
	items := exportPersonPortraitsWithIndex(people.NewCardIndex(in), focusLimit, lang, dualChannel)
	return memsrc.AttachDerivedAliases(st, items)
}

func exportPersonPortraitsWithIndex(idx *people.CardIndex, focusLimit int, lang string, dualChannel bool) []entry.PersonPortraitExport {
	items := people.ExportPersonPortraitsWithIndex(idx, focusLimit, lang)
	if !dualChannel {
		for i := range items {
			items[i].PortraitSummary = ""
			items[i].Inferred = nil
			items[i].UserEvals = nil
			items[i].ReportedMentions = nil
		}
	}
	return items
}

func (a *app) personPortraitsKey(st *store.State, gen uint64, asOfDay string) personPortraitsCacheKey {
	if st == nil {
		return personPortraitsCacheKey{gen: gen}
	}
	today := asOfDay
	if today == "" {
		today = latestActiveDay(st)
	}
	if today == "" && a.c != nil {
		today = a.localDay()
	}
	focusLimit := people.DefaultFocusLimit
	dualChannel := true
	if a.c != nil {
		focusLimit = a.c.Cfg.FocusLimit()
		dualChannel = a.c.Cfg.PeoplePortraitDualChannel
	}
	graphMerges := 0
	graphNodes := 0
	if st.Graph != nil {
		graphMerges = len(st.Graph.Merges)
		graphNodes = len(st.Graph.Nodes)
	}
	return personPortraitsCacheKey{
		st:           st,
		entriesLen:   len(st.Entries),
		contactsLen:  len(st.Contacts),
		mergesLen:    len(st.PersonMerges),
		graphMerges:  graphMerges,
		graphNodes:   graphNodes,
		k14On:        entry.On(st.Switches, entry.K14People),
		k15On:        entry.On(st.Switches, entry.K15Inferred),
		today:        today,
		focusLimit:   focusLimit,
		lang:         a.prefLang(),
		dualChannel:  dualChannel,
		gen:          gen,
		liveDeltaGen: a.liveDeltaGen(),
	}
}

func (a *app) cachedPersonPortraits(st *store.State, key personPortraitsCacheKey) []entry.PersonPortraitExport {
	if st == nil || len(st.Contacts) == 0 || !key.k14On {
		return nil
	}
	a.memCacheMu.RLock()
	if a.memCache.ppValid && a.memCache.ppKey == key {
		items := a.memCache.ppItems
		a.memCacheMu.RUnlock()
		return items
	}
	a.memCacheMu.RUnlock()

	return a.ppSF.Do(key, func() []entry.PersonPortraitExport {
		a.memCacheMu.RLock()
		if a.memCache.ppValid && a.memCache.ppKey == key {
			items := a.memCache.ppItems
			a.memCacheMu.RUnlock()
			return items
		}
		a.memCacheMu.RUnlock()

		items := exportPersonPortraitsFromState(st, key.today, key.focusLimit, key.lang, key.dualChannel)

		a.memCacheMu.Lock()
		// Store only if no invalidation occurred while building.
		if a.memCache.gen == key.gen {
			a.memCache.ppKey = key
			a.memCache.ppItems = items
			a.memCache.ppValid = true
			a.memCache.ppBuilds++
		}
		a.memCacheMu.Unlock()
		return items
	})
}

// rulebookCacheVersion reads the monotonic version of the in-memory Hub rulebook cache without
// initializing any Hub client or performing network/disk I/O.
func (a *app) rulebookCacheVersion() uint64 {
	if a == nil {
		return 0
	}
	a.rbMu.Lock()
	svc := a.rb
	a.rbMu.Unlock()
	if svc == nil {
		return 0
	}
	return svc.CacheVersion()
}

// cachedRulebookDedupRules projects active Hub managed rulebook entries purely from the existing
// in-memory rulebook.Cache snapshot (zero local SSOT copy, zero Hub RPCs) for pre-compile standing dedup.
func (a *app) cachedRulebookDedupRules() []memsrc.RulebookRule {
	if a == nil {
		return nil
	}
	a.rbMu.Lock()
	svc := a.rb
	a.rbMu.Unlock()
	if svc == nil {
		return nil
	}
	snaps, _ := svc.CachedActiveSnapshot()
	if len(snaps) == 0 {
		return nil
	}
	out := make([]memsrc.RulebookRule, 0, len(snaps))
	for _, s := range snaps {
		out = append(out, memsrc.RulebookRule{
			ID:          s.ID,
			Rulebook:    s.Rulebook,
			Key:         s.Key,
			Group:       s.Group,
			Text:        s.Text,
			CompactText: s.CompactText,
			ExtID:       s.ExtID,
			Tags:        s.Tags,
		})
	}
	return out
}

func (a *app) buildExtrasKey(st *store.State, includeAllLedger bool, asOfDay string) (extrasCacheKey, *overview.State, *ledger.State, *portrait.Portrait) {
	a.memCacheMu.RLock()
	gen := a.memCache.gen
	a.memCacheMu.RUnlock()

	ppKey := a.personPortraitsKey(st, gen, asOfDay)
	var ov *overview.State
	ovLen := 0
	if a.ov != nil {
		ov = a.ov.Snapshot()
		if ov != nil {
			ovLen = len(ov.Patterns)
		}
	}
	led := a.ledgerSnapshot()
	ledLen := 0
	ledTombLen := 0
	ledUpdated := ""
	if led != nil {
		ledLen = len(led.Rules)
		ledTombLen = len(led.RejectedLineages)
		ledUpdated = led.UpdatedAt
	}
	pt := a.portraitLoadedSnapshot()
	ptGen := ""
	ptBasis := ""
	ptTombLen := 0
	if pt != nil {
		ptGen = pt.GeneratedAt
		ptBasis = pt.BasisHash
		ptTombLen = len(pt.RejectedLineages)
	}
	key := extrasCacheKey{
		ppKey:            ppKey,
		asOfDay:          asOfDay,
		ov:               ov,
		ovPatternsLen:    ovLen,
		led:              led,
		ledRulesLen:      ledLen,
		ledTombstonesLen: ledTombLen,
		ledUpdatedAt:     ledUpdated,
		pt:               pt,
		ptGeneratedAt:    ptGen,
		ptBasisHash:      ptBasis,
		ptTombstonesLen:  ptTombLen,
		rbCacheVersion:   a.rulebookCacheVersion(),
		includeAllLedger: includeAllLedger,
		promoteMode:      a.standingPromoteMode(),
		ovStanding:       a.overviewStandingMode(),
		liveDeltaGen:     a.liveDeltaGen(),
	}
	return key, ov, led, pt
}

// buildExtras assembles the overview L1 extras plus the v0.5 carrier Extra (ledger rules, 10-dim portrait,
// and Focus people dual-channel exports) and v0.6 read-only Hub rulebook.Cache dedup & tombstone carrier Extras,
// cached by immutable snapshot pointers so multi-page memory.entries reads and UI subpages avoid redundant O(N) rebuilds.
// asOfDay is passed explicitly all the way through ledger, Focus people, and memsrc compilation (P0-11 / D4).
func (a *app) buildExtras(st *store.State, includeAllLedger bool, asOfDay string) []memsrc.Extra {
	key, ov, led, pt := a.buildExtrasKey(st, includeAllLedger, asOfDay)

	a.memCacheMu.RLock()
	if includeAllLedger {
		if a.memCache.traceExtrasValid && a.memCache.traceExtrasKey == key {
			cached := a.memCache.traceExtras
			a.memCacheMu.RUnlock()
			return cached
		}
	} else {
		if a.memCache.memValid && a.memCache.memKey == key {
			cached := a.memCache.memExtras
			a.memCacheMu.RUnlock()
			return cached
		}
	}
	a.memCacheMu.RUnlock()

	return a.extrasSF.Do(key, func() []memsrc.Extra {
		a.memCacheMu.RLock()
		if includeAllLedger {
			if a.memCache.traceExtrasValid && a.memCache.traceExtrasKey == key {
				cached := a.memCache.traceExtras
				a.memCacheMu.RUnlock()
				return cached
			}
		} else {
			if a.memCache.memValid && a.memCache.memKey == key {
				cached := a.memCache.memExtras
				a.memCacheMu.RUnlock()
				return cached
			}
		}
		a.memCacheMu.RUnlock()

		var extras []memsrc.Extra
		if ov != nil {
			if key.ovStanding == curate.OverviewStandingSingle {
				// v0.7 single source: the overview's patterns stay in recall; they stand only through the ledger and
				// the portrait they were handed to (migrate-v07).
				extras = overview.ExitsRecallOnly(nil, ov)
			} else {
				extras = overview.Exits(ov)
			}
		}
		tombstones := a.sharedRejectedLineages()
		var carrier memsrc.Extra
		if led != nil {
			pol := a.ledgerPolicy()
			if includeAllLedger {
				carrier.LedgerItems = led.ExportAllWithPolicy(st, asOfDay, pol)
			} else {
				carrier.LedgerItems = led.ExportResidentWithPolicy(st, asOfDay, pol)
			}
			if len(tombstones) > 0 && len(carrier.LedgerItems) > 0 {
				carrier.LedgerItems = filterLedgerItemsByTombstones(carrier.LedgerItems, tombstones)
			}
		}
		if pt != nil {
			pv := pt.ExportView()
			if len(tombstones) > 0 && len(pv.Claims) > 0 {
				pv.Claims = filterPortraitClaimsByTombstones(pv.Claims, tombstones)
			}
			if pv.BioOverview != "" || len(pv.Claims) > 0 {
				carrier.Portrait = &pv
			}
		}
		if st != nil && len(st.Contacts) > 0 {
			carrier.PersonPortraits = a.cachedPersonPortraits(st, key.ppKey)
		}
		if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil || len(carrier.PersonPortraits) > 0 {
			extras = append(extras, carrier)
		}
		if rbRules := a.cachedRulebookDedupRules(); len(rbRules) > 0 {
			extras = append(extras, memsrc.RulebookDedupExtras(rbRules)...)
		}
		if len(tombstones) > 0 {
			extras = append(extras, memsrc.LineageTombstoneExtras(tombstones)...)
		}

		a.memCacheMu.Lock()
		if a.memCache.gen == key.ppKey.gen {
			if includeAllLedger {
				a.memCache.traceExtrasKey = key
				a.memCache.traceExtras = extras
				a.memCache.traceExtrasValid = true
			} else {
				a.memCache.memKey = key
				a.memCache.memExtras = extras
				a.memCache.memValid = true
				a.memCache.memBuilds++
				a.memCache.memExtrasGen++
			}
		}
		a.memCacheMu.Unlock()
		return extras
	})
}

// memoryExtras returns the extras passed into memsrc.HubPageWith for live memory.entries RPCs.
func (a *app) memoryExtras(st *store.State, asOfDay string) []memsrc.Extra {
	return a.buildExtras(st, false, asOfDay)
}

// memoryExtrasWithGen returns the cached immutable extras slice along with its monotonic generation
// so memsrc.HubPageWithContext can take the O(1) pointer/gen fast path even on page 1.
func (a *app) memoryExtrasWithGen(st *store.State, asOfDay string) ([]memsrc.Extra, uint64) {
	extras := a.buildExtras(st, false, asOfDay)
	a.memCacheMu.RLock()
	var gen uint64
	if a.memCache.memValid && len(a.memCache.memExtras) == len(extras) && (len(extras) == 0 || &a.memCache.memExtras[0] == &extras[0]) {
		gen = a.memCache.memExtrasGen
	}
	a.memCacheMu.RUnlock()
	return extras, gen
}

func matchesAnyLineageTombstone(ledgerRef string, evIDs []string, texts []string, tombstones []entry.LineageTombstone) bool {
	if len(tombstones) == 0 {
		return false
	}
	for _, ts := range tombstones {
		if ts.MatchesLineage(ledgerRef, evIDs) {
			return true
		}
		if fp := norm.Q(ts.TextFingerprint); fp != "" {
			for _, txt := range texts {
				if tq := norm.Q(txt); tq != "" && tq == fp {
					return true
				}
			}
		}
	}
	return false
}

func filterLedgerItemsByTombstones(items []entry.ResidentLedgerItem, tombstones []entry.LineageTombstone) []entry.ResidentLedgerItem {
	out := make([]entry.ResidentLedgerItem, 0, len(items))
	for _, it := range items {
		evIDs := append([]string{it.ID}, it.CoveredIDs...)
		if matchesAnyLineageTombstone(it.ID, evIDs, []string{it.Text, it.CompactText}, tombstones) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func filterPortraitClaimsByTombstones(claims []entry.PortraitExportClaim, tombstones []entry.LineageTombstone) []entry.PortraitExportClaim {
	out := make([]entry.PortraitExportClaim, 0, len(claims))
	for _, cl := range claims {
		ledgerRef := ""
		for _, eid := range cl.EvidenceIDs {
			if isLedgerRuleIDStr(eid) {
				ledgerRef = eid
				break
			}
		}
		evIDs := append([]string{cl.ID}, cl.EvidenceIDs...)
		if matchesAnyLineageTombstone(ledgerRef, evIDs, []string{cl.Text}, tombstones) {
			continue
		}
		out = append(out, cl)
	}
	return out
}

// traceExtras returns the extras passed into memsrc.CompileResident / memsrc.TraceExits for ExitTrace audits.
func (a *app) traceExtras(st *store.State) []memsrc.Extra {
	return a.buildExtras(st, true, a.serviceAsOfDay())
}

// exitTraces compiles the current standing set and deterministic ExitTrace without taking the store lock,
// cached per immutable snapshot + resident budget so ledgerPage / ledgerRulePage return rapidly.
func (a *app) exitTraces(st *store.State) ([]memsrc.Candidate, []entry.ExitTraceItem) {
	if st == nil {
		return nil, nil
	}
	eff := a.effectiveState(st)
	room := memsrc.ResidentBytes
	if a.c != nil && a.c.Cfg.ResidentBytes > 0 {
		room = a.c.Cfg.ResidentBytes
	}
	asOfDay := a.serviceAsOfDay()
	profile := a.standingProfile()
	extrasKey, _, _, _ := a.buildExtrasKey(eff, true, asOfDay)
	ek := exitTraceCacheKey{extrasKey: extrasKey, room: room, profile: profile}

	a.memCacheMu.RLock()
	if a.memCache.exitValid && a.memCache.exitKey == ek {
		cands, traces := a.memCache.exitCands, a.memCache.exitTraces
		a.memCacheMu.RUnlock()
		return cands, traces
	}
	a.memCacheMu.RUnlock()

	cands, traces := memsrc.CompileResidentWithOptions(eff, a.buildExtras(eff, true, asOfDay), room, memsrc.CompileOptions{AsOfDay: asOfDay, AllocMode: a.standingAllocMode()})

	a.memCacheMu.Lock()
	if a.memCache.gen == extrasKey.ppKey.gen {
		a.memCache.exitKey = ek
		a.memCache.exitCands = cands
		a.memCache.exitTraces = traces
		a.memCache.exitValid = true
	}
	a.memCacheMu.Unlock()
	return cands, traces
}

// memoryPage is one page from the snapshot, with the pool's counts; not_ready before the first snapshot. It is the hub's
// read (memsrc.HubPageWith, 0.4.3 / 0.5.1): only the entries the hub uses, at most memsrc.HubPoolMost, so a complete read
// never passes the hub's page bound.
func (a *app) memoryPage(p memsrc.Params) (memsrc.Result, memsrc.Counts, error) {
	return a.memoryPageCtx(context.Background(), p)
}

func (a *app) memoryPageCtx(ctx context.Context, p memsrc.Params) (memsrc.Result, memsrc.Counts, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return memsrc.Result{}, memsrc.Counts{}, err
		}
	}
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State == nil {
		return memsrc.Result{}, memsrc.Counts{}, &ext.Error{Code: "not_ready", Message: "enkeep memory has not loaded its entries yet"}
	}
	if p.ResidentBytes == 0 && a.c != nil {
		p.ResidentBytes = a.c.Cfg.ResidentBytes
	}
	eff := a.effectiveState(snap.State)
	asOfDay := p.AsOfDay
	if asOfDay == "" {
		asOfDay = a.serviceAsOfDay()
	}
	p.AsOfDay = asOfDay
	p.StandingProfile = a.standingProfile()
	extras, extrasGen := a.memoryExtrasWithGen(eff, asOfDay)
	p.ExtrasGen = extrasGen
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return memsrc.Result{}, memsrc.Counts{}, err
		}
	}
	return memsrc.HubPageWithContext(ctx, eff, snap.Profile, extras, p)
}

// warmMemoryPoolForSnapshot builds the sorted memory.entries pool synchronously for snap if snap is still
// the active published snapshot and the app is not closing. Called by the singleflight async workers.
func (a *app) warmMemoryPoolForSnapshot(st *store.State) {
	if a == nil || st == nil || a.c == nil || a.c.Live == nil || a.isClosed() {
		return
	}
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State != st {
		return
	}
	residentBytes := a.c.Cfg.ResidentBytes
	eff := a.effectiveState(snap.State)
	asOfDay := a.serviceAsOfDay()
	extras, extrasGen := a.memoryExtrasWithGen(eff, asOfDay)
	if a.isClosed() || a.c.Live.Snapshot() != snap {
		return
	}
	_, _, _ = memsrc.HubPageWith(eff, snap.Profile, extras, memsrc.Params{
		Contribution:    memorySourceID,
		Limit:           1,
		ResidentBytes:   residentBytes,
		AsOfDay:         asOfDay,
		ExtrasGen:       extrasGen,
		StandingProfile: a.standingProfile(),
	})
}

// warmMemoryPoolAsync schedules a singleflight background warm of the sorted memory.entries pool for the
// current snapshot so concurrent UI/portrait updates never pile up parallel pool rebuilds or leak goroutines.
func (a *app) warmMemoryPoolAsync() {
	if a == nil || a.c == nil || a.c.Live == nil {
		return
	}
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State == nil {
		return
	}
	a.pubMu.Lock()
	if a.pubClosed {
		a.pubMu.Unlock()
		return
	}
	a.warmPending = snap.State
	if a.warmRunning {
		a.pubMu.Unlock()
		return
	}
	a.warmRunning = true
	a.warmWG.Add(1)
	a.pubMu.Unlock()
	go a.runWarmMemoryPoolWorker()
}

func (a *app) runWarmMemoryPoolWorker() {
	defer a.warmWG.Done()
	for {
		a.pubMu.Lock()
		st := a.warmPending
		a.warmPending = nil
		if a.pubClosed || st == nil {
			a.warmRunning = false
			a.pubMu.Unlock()
			return
		}
		a.pubMu.Unlock()

		a.warmMemoryPoolForSnapshot(st)
	}
}

// memoryReading reads every page as the hub would (200 a page, at most 5 pages) and says what came back, for
// enkeep_rerun_status: entries, active, standing, tagged, and how long it took.
func (a *app) memoryReading() string {
	t0 := time.Now()
	p := memsrc.Params{Contribution: memorySourceID, Limit: 200}
	var got, active, standing, pages int
	tagged := true
	var n memsrc.Counts
	for pages < 5 {
		res, c, err := a.memoryPage(p)
		if err != nil {
			return "memory.entries: " + err.Error()
		}
		n = c
		pages++
		tagged = tagged && res.Tagged
		for _, e := range res.Entries {
			got++
			if e.Status == "active" {
				active++
			}
			if e.Standing {
				standing++
			}
		}
		if !res.HasMore || res.After == "" {
			break
		}
		p.After = res.After
	}
	return fmt.Sprintf("memory.entries: %d entr(ies) in %d page(s) of %d in the pool (%d active, %d standing), tagged %t "+
		"(%d of the pool read before the 0.2.0-beta.40 tagging rules, tagged by them on reading), in %d ms; "+
		"left out for the hub: %d candidate or dormant (the hub takes active entries only), %d past the %d-entry bound",
		got, pages, n.Entries, active, standing, tagged, n.Backfilled, time.Since(t0).Milliseconds(),
		n.Withheld, n.Capped, memsrc.HubPoolMost)
}
