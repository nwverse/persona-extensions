package curate

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// MarkWrongLiveDelta durably records a mark_wrong tombstone in live-delta.jsonl WITHOUT acquiring
// c.runMu or c.St.Lock(), making extension local exits suppress the target and its lineage immediately
// (< 1s) even while Daily/Weekly holds runMu (v0.7 D8).
func (c *Curator) MarkWrongLiveDelta(ids []string, markedBy, reason string, lineages ...entry.LineageTombstone) (store.LiveDeltaEvent, error) {
	return c.appendTombstoneLiveDelta(store.LiveDeltaMarkWrong, ids, markedBy, reason, lineages...)
}

// RestoreLiveDelta durably records a symmetric restore event in live-delta.jsonl WITHOUT acquiring
// c.runMu or c.St.Lock(), clearing any prior mark_wrong tombstone for the same lineage (v0.7 D8).
func (c *Curator) RestoreLiveDelta(ids []string, by, reason string, lineages ...entry.LineageTombstone) (store.LiveDeltaEvent, error) {
	return c.appendTombstoneLiveDelta(store.LiveDeltaRestore, ids, by, reason, lineages...)
}

func (c *Curator) appendTombstoneLiveDelta(kind store.LiveDeltaKind, ids []string, by, reason string, lineages ...entry.LineageTombstone) (store.LiveDeltaEvent, error) {
	if c == nil || c.St == nil {
		return store.LiveDeltaEvent{}, nil
	}
	now := c.now().UTC().Format(time.RFC3339)
	day := c.now().In(c.loc()).Format("2006-01-02")
	var (
		targetIDs []string
		evIDs     []string
		ledgerRef string
		textFP    string
	)
	addTarget := func(raw string) {
		id := stripLiveDeltaPrefix(raw)
		if id != "" && !slices.Contains(targetIDs, id) {
			targetIDs = append(targetIDs, id)
		}
	}
	addEv := func(raw string) {
		id := stripLiveDeltaPrefix(raw)
		if id != "" && !slices.Contains(evIDs, id) {
			evIDs = append(evIDs, id)
		}
	}
	for _, raw := range ids {
		addTarget(raw)
	}
	for _, ts := range lineages {
		ts = ts.Canonical()
		if ledgerRef == "" && ts.LedgerRef != "" {
			ledgerRef = ts.LedgerRef
		}
		for _, eid := range ts.EvidenceIDs {
			addEv(eid)
		}
		if textFP == "" && ts.TextFingerprint != "" {
			textFP = ts.TextFingerprint
		}
	}
	// Enrich lineage lock-free from the latest published snapshot (plus any un-drained LiveDelta) when available.
	if snap := c.Live.Snapshot(); snap != nil && snap.State != nil {
		eff, _, _ := c.EffectiveState(snap.State)
		if eff != nil {
			for _, id := range targetIDs {
				if e := eff.Entries[id]; e != nil {
					addEv(e.ID)
					for _, mid := range e.Members {
						addEv(mid)
					}
					if ledgerRef == "" && strings.TrimSpace(e.LedgerRef) != "" {
						ledgerRef = strings.TrimSpace(e.LedgerRef)
					}
					if textFP == "" && strings.TrimSpace(e.Text) != "" {
						textFP = e.Text
					}
				}
			}
		}
	}
	if by = strings.TrimSpace(by); by == "" {
		if kind == store.LiveDeltaRestore {
			by = "user"
		} else {
			by = "assistant"
		}
	}
	ev := store.LiveDeltaEvent{
		Kind:            kind,
		At:              now,
		Day:             day,
		TargetIDs:       targetIDs,
		LedgerRef:       ledgerRef,
		EvidenceIDs:     entry.NormalizeLineageIDs(evIDs),
		TextFingerprint: strings.TrimSpace(textFP),
		MarkedBy:        by,
		Reason:          strings.TrimSpace(reason),
	}
	appended, _, err := c.St.LiveDelta().Append(ev)
	if err != nil {
		return store.LiveDeltaEvent{}, err
	}
	if fn := c.liveDeltaChangeHook(); fn != nil {
		fn()
	}
	return appended, nil
}

// EffectiveState overlays any un-drained LiveDelta events onto immutable snapshot base without acquiring
// c.runMu or c.St.Lock(). Returns (effectiveState, addedTombstones, restoredTombstones).
func (c *Curator) EffectiveState(base *store.State) (*store.State, []entry.LineageTombstone, []entry.LineageTombstone) {
	if c == nil || c.St == nil || base == nil {
		return base, nil, nil
	}
	return c.St.LiveDelta().OverlayState(base)
}

// isTombstonedByLiveDelta performs an O(1) lock-free check against un-drained LiveDelta tombstones
// so concurrent Daily/Weekly writes (c.Observe) never resurrect or count an entry marked wrong while running.
func (c *Curator) isTombstonedByLiveDelta(e *entry.Entry, id string) bool {
	if c == nil || c.St == nil {
		return false
	}
	snap := c.St.LiveDelta().Snapshot()
	if snap == nil || len(snap.ActiveTombstones) == 0 {
		return false
	}
	return store.IsEntrySuppressedByTombstones(e, id, snap.ActiveTombstones)
}

func (c *Curator) nextEpochLocked(stateEpoch uint64) uint64 {
	if c == nil {
		return stateEpoch + 1
	}
	c.forgetMu.Lock()
	next := max(c.forgetEpoch, stateEpoch) + 1
	c.forgetEpoch = next
	c.forgetMu.Unlock()
	return next
}

func (c *Curator) recordForgetSourcesInMemory(prefixes []string, stateEpoch uint64) uint64 {
	if c == nil {
		return stateEpoch
	}
	c.forgetMu.Lock()
	defer c.forgetMu.Unlock()
	next := max(c.forgetEpoch, stateEpoch) + 1
	c.forgetEpoch = next
	if c.forgottenEpoch == nil {
		c.forgottenEpoch = map[string]uint64{}
	}
	for _, src := range prefixes {
		if src != "" {
			c.forgottenEpoch[src] = next
		}
	}
	return next
}

func (c *Curator) recordAuthoritativeReadEpochLocked(unit, day string, roundEpoch uint64) (epoch, prevPersisted, prevMem uint64) {
	if c == nil || c.St == nil || c.St.S == nil {
		return roundEpoch, 0, 0
	}
	unit = strings.TrimSpace(unit)
	day = claimRereadDay(day)
	if unit == "" || !claimRereadValidDay(day) {
		return roundEpoch, 0, 0
	}
	if roundEpoch == 0 {
		roundEpoch = c.nextEpochLocked(c.St.S.ForgetEpoch)
	}
	tok := claimRereadToken(unit, day)
	prevPersisted = c.St.S.AuthoritativeReadEpochs[tok]
	if roundEpoch > c.St.S.ForgetEpoch {
		c.St.S.ForgetEpoch = roundEpoch
	}
	if c.St.S.AuthoritativeReadEpochs == nil {
		c.St.S.AuthoritativeReadEpochs = map[string]uint64{}
	}
	if roundEpoch > c.St.S.AuthoritativeReadEpochs[tok] {
		c.St.S.AuthoritativeReadEpochs[tok] = roundEpoch
	}
	c.forgetMu.Lock()
	prevMem = c.authReadEpoch[tok]
	if roundEpoch > c.forgetEpoch {
		c.forgetEpoch = roundEpoch
	}
	if c.authReadEpoch == nil {
		c.authReadEpoch = map[string]uint64{}
	}
	if roundEpoch > c.authReadEpoch[tok] {
		c.authReadEpoch[tok] = roundEpoch
	}
	c.forgetMu.Unlock()
	return roundEpoch, prevPersisted, prevMem
}

// restoreAuthoritativeReadEpochLocked rolls back a token's authoritative-read
// epoch to the value it held before the current round touched it (deleting the
// token only when it was absent prior to this round) so an aborted re-read
// never wipes a prior round's epoch needed to block older in-flight events.
func (c *Curator) restoreAuthoritativeReadEpochLocked(unit, day string, prevPersisted, prevMem uint64) {
	if c == nil || c.St == nil || c.St.S == nil {
		return
	}
	unit = strings.TrimSpace(unit)
	day = claimRereadDay(day)
	if unit == "" || !claimRereadValidDay(day) {
		return
	}
	tok := claimRereadToken(unit, day)
	if prevPersisted > 0 {
		if c.St.S.AuthoritativeReadEpochs == nil {
			c.St.S.AuthoritativeReadEpochs = map[string]uint64{}
		}
		c.St.S.AuthoritativeReadEpochs[tok] = prevPersisted
	} else if len(c.St.S.AuthoritativeReadEpochs) > 0 {
		delete(c.St.S.AuthoritativeReadEpochs, tok)
		if len(c.St.S.AuthoritativeReadEpochs) == 0 {
			c.St.S.AuthoritativeReadEpochs = nil
		}
	}
	c.forgetMu.Lock()
	if prevMem > 0 {
		if c.authReadEpoch == nil {
			c.authReadEpoch = map[string]uint64{}
		}
		c.authReadEpoch[tok] = prevMem
	} else if len(c.authReadEpoch) > 0 {
		delete(c.authReadEpoch, tok)
		if len(c.authReadEpoch) == 0 {
			c.authReadEpoch = nil
		}
	}
	c.forgetMu.Unlock()
}

func (c *Curator) effectiveForgottenSourcesLocked() map[string]uint64 {
	if c == nil {
		return nil
	}
	var out map[string]uint64
	if c.St != nil && c.St.S != nil && len(c.St.S.ForgottenSources) > 0 {
		out = maps.Clone(c.St.S.ForgottenSources)
	}
	c.forgetMu.Lock()
	if len(c.forgottenEpoch) > 0 {
		if out == nil {
			out = maps.Clone(c.forgottenEpoch)
		} else {
			for k, v := range c.forgottenEpoch {
				if v > out[k] {
					out[k] = v
				}
			}
		}
	}
	c.forgetMu.Unlock()
	return out
}

func (c *Curator) effectiveAuthoritativeReadEpochsLocked() map[string]uint64 {
	if c == nil {
		return nil
	}
	var out map[string]uint64
	if c.St != nil && c.St.S != nil && len(c.St.S.AuthoritativeReadEpochs) > 0 {
		out = maps.Clone(c.St.S.AuthoritativeReadEpochs)
	}
	c.forgetMu.Lock()
	if len(c.authReadEpoch) > 0 {
		if out == nil {
			out = maps.Clone(c.authReadEpoch)
		} else {
			for k, v := range c.authReadEpoch {
				if v > out[k] {
					out[k] = v
				}
			}
		}
	}
	c.forgetMu.Unlock()
	return out
}

type commitEpochsGuard struct {
	c                *Curator
	lockedFast       bool
	clearedPersisted bool
	prevForgotten    map[string]uint64
	prevAuth         map[string]uint64
	prevMemForgotten map[string]uint64
	prevMemAuth      map[string]uint64
}

// prepareEpochsForCommitLocked clears ForgottenSources and AuthoritativeReadEpochs
// right before Save() + Publish() whenever no RunFast pass is in flight and no
// live-delta event newer than drainedMaxSeq is pending. It uses non-blocking
// fastMu.TryLock() (avoiding any lock-order inversion against RunFast's
// fastMu -> St.mu) and keeps fastMu held through Publish() so no newly starting
// RunFast can snapshot the pre-Publish view after the tables are cleared.
// Callers MUST invoke finish() strictly after Publish() on success, or
// rollback() if Save() fails.
func (c *Curator) prepareEpochsForCommitLocked(drainedMaxSeq uint64) *commitEpochsGuard {
	g := &commitEpochsGuard{c: c}
	if c == nil || c.St == nil || c.St.S == nil {
		return g
	}
	c.forgetMu.Lock()
	hasMem := len(c.forgottenEpoch) > 0 || len(c.authReadEpoch) > 0
	c.forgetMu.Unlock()
	if !hasMem && len(c.St.S.ForgottenSources) == 0 && len(c.St.S.AuthoritativeReadEpochs) == 0 {
		return g
	}
	if !c.fastMu.TryLock() {
		return g
	}
	if ld := c.St.LiveDelta(); ld != nil {
		if _, latestSeq := ld.PendingUpTo(); latestSeq > drainedMaxSeq {
			c.fastMu.Unlock()
			return g
		}
	}
	g.lockedFast = true
	g.prevForgotten = c.St.S.ForgottenSources
	g.prevAuth = c.St.S.AuthoritativeReadEpochs
	if len(g.prevForgotten) > 0 || len(g.prevAuth) > 0 {
		g.clearedPersisted = true
	}
	c.St.S.ForgottenSources = nil
	c.St.S.AuthoritativeReadEpochs = nil
	c.forgetMu.Lock()
	g.prevMemForgotten = c.forgottenEpoch
	g.prevMemAuth = c.authReadEpoch
	c.forgottenEpoch = nil
	c.authReadEpoch = nil
	c.forgetMu.Unlock()
	return g
}

func (g *commitEpochsGuard) finish() {
	if g == nil || !g.lockedFast {
		return
	}
	g.lockedFast = false
	g.c.fastMu.Unlock()
}

func (g *commitEpochsGuard) rollback() {
	if g == nil || !g.lockedFast {
		return
	}
	g.c.St.S.ForgottenSources = g.prevForgotten
	g.c.St.S.AuthoritativeReadEpochs = g.prevAuth
	g.c.forgetMu.Lock()
	g.c.forgottenEpoch = g.prevMemForgotten
	g.c.authReadEpoch = g.prevMemAuth
	g.c.forgetMu.Unlock()
	g.lockedFast = false
	g.c.fastMu.Unlock()
}

// prepareZeroHitForgetCommitLocked decides whether a zero-hit ForgetSources
// pass (removed == 0 && !stateChanged) may skip persisting ForgetEpoch and
// ForgottenSources. Skipping persistence is safe ONLY when fastMu.TryLock()
// succeeds AND no live-delta event newer than drainSeq is pending; otherwise an
// in-flight RunFast or undrained event could survive a crash/restart and
// resurrect the forgotten source if ForgottenSources existed only in memory.
func (c *Curator) prepareZeroHitForgetCommitLocked(clean []string, nextForgetEpoch, drainSeq uint64) (guard *commitEpochsGuard, didCommit bool) {
	if c == nil || c.St == nil || c.St.S == nil {
		return &commitEpochsGuard{c: c}, false
	}
	if c.fastMu.TryLock() {
		var latestSeq uint64
		if ld := c.St.LiveDelta(); ld != nil {
			_, latestSeq = ld.PendingUpTo()
		}
		if latestSeq <= drainSeq {
			c.forgetMu.Lock()
			prevMemForgotten := maps.Clone(c.forgottenEpoch)
			prevMemAuth := maps.Clone(c.authReadEpoch)
			for _, src := range clean {
				if c.St.S.ForgottenSources[src] == 0 {
					delete(c.forgottenEpoch, src)
				}
			}
			if len(c.forgottenEpoch) == 0 {
				c.forgottenEpoch = nil
			}
			c.forgetMu.Unlock()
			if drainSeq > 0 {
				return &commitEpochsGuard{
					c:                c,
					lockedFast:       true,
					prevForgotten:    c.St.S.ForgottenSources,
					prevAuth:         c.St.S.AuthoritativeReadEpochs,
					prevMemForgotten: prevMemForgotten,
					prevMemAuth:      prevMemAuth,
				}, true
			}
			c.fastMu.Unlock()
			return &commitEpochsGuard{c: c}, false
		}
		c.fastMu.Unlock()
	}
	// Contended (in-flight RunFast or newer pending event): persist ForgottenSources
	// so a crash/restart before that event drains cannot resurrect the forgotten source.
	c.St.S.ForgetEpoch = nextForgetEpoch
	if c.St.S.ForgottenSources == nil {
		c.St.S.ForgottenSources = map[string]uint64{}
	}
	for _, src := range clean {
		c.St.S.ForgottenSources[src] = nextForgetEpoch
	}
	return &commitEpochsGuard{c: c}, true
}

// clearEpochsIfQuiescentLocked drops published ForgottenSources and
// AuthoritativeReadEpochs entries once no RunFast pass is in flight and no
// pending live-delta events newer than drainedMaxSeq remain. Acquiring fastMu
// before checking PendingUpTo prevents a concurrent RunFast from appending an
// older-snapshot event and releasing fastMu between the emptiness check and
// TryLock. ForgetEpoch stays intact to remain strictly monotonic.
func (c *Curator) clearEpochsIfQuiescentLocked(drainedMaxSeq uint64) bool {
	if c == nil || c.St == nil || c.St.S == nil {
		return false
	}
	c.forgetMu.Lock()
	hasMem := len(c.forgottenEpoch) > 0 || len(c.authReadEpoch) > 0
	c.forgetMu.Unlock()
	if !hasMem && len(c.St.S.ForgottenSources) == 0 && len(c.St.S.AuthoritativeReadEpochs) == 0 {
		return false
	}
	if !c.fastMu.TryLock() {
		return false
	}
	defer c.fastMu.Unlock()
	if ld := c.St.LiveDelta(); ld != nil {
		if _, latestSeq := ld.PendingUpTo(); latestSeq > drainedMaxSeq {
			return false
		}
	}
	pubEpoch := c.St.S.ForgetEpoch
	if c.Live != nil {
		if snap := c.Live.Snapshot(); snap != nil && snap.State != nil {
			pubEpoch = snap.State.ForgetEpoch
		}
	}
	clearedPersisted := false
	if len(c.St.S.ForgottenSources) > 0 {
		for k, ep := range c.St.S.ForgottenSources {
			if ep <= pubEpoch {
				delete(c.St.S.ForgottenSources, k)
				clearedPersisted = true
			}
		}
		if len(c.St.S.ForgottenSources) == 0 {
			c.St.S.ForgottenSources = nil
		}
	}
	if len(c.St.S.AuthoritativeReadEpochs) > 0 {
		for k, ep := range c.St.S.AuthoritativeReadEpochs {
			if ep <= pubEpoch {
				delete(c.St.S.AuthoritativeReadEpochs, k)
				clearedPersisted = true
			}
		}
		if len(c.St.S.AuthoritativeReadEpochs) == 0 {
			c.St.S.AuthoritativeReadEpochs = nil
		}
	}
	c.forgetMu.Lock()
	if len(c.forgottenEpoch) > 0 {
		for k := range c.forgottenEpoch {
			if c.St.S.ForgottenSources[k] == 0 {
				delete(c.forgottenEpoch, k)
			}
		}
		if len(c.forgottenEpoch) == 0 {
			c.forgottenEpoch = nil
		}
	}
	if len(c.authReadEpoch) > 0 {
		for k := range c.authReadEpoch {
			if c.St.S.AuthoritativeReadEpochs[k] == 0 {
				delete(c.authReadEpoch, k)
			}
		}
		if len(c.authReadEpoch) == 0 {
			c.authReadEpoch = nil
		}
	}
	c.forgetMu.Unlock()
	return clearedPersisted
}

// drainLiveDeltaLocked drains all pending LiveDelta events (up to maxSeq) into primary state c.St.S
// in strict sequence order, checking EventID idempotency (c.St.S.AppliedLiveDelta) and tombstones so
// already-applied events are skipped with 0 duplicate counts and wrong-marked entries can never resurrect.
//
// Caller MUST hold c.runMu AND c.St.Lock().
// Caller MUST NOT truncate LiveDelta before calling c.St.Save() and c.Publish(); call
// truncateLiveDeltaAfterPublish(drainSeq) strictly AFTER Publish().
func (c *Curator) drainLiveDeltaLocked() (drainSeq uint64, applied int, err error) {
	return c.drainLiveDeltaWithOptionsLocked(true)
}

func (c *Curator) drainLiveDeltaKeepEpochsLocked() (drainSeq uint64, applied int, err error) {
	return c.drainLiveDeltaWithOptionsLocked(false)
}

func (c *Curator) drainLiveDeltaWithOptionsLocked(allowClearEpochs bool) (drainSeq uint64, applied int, err error) {
	if c == nil || c.St == nil || c.St.S == nil {
		return 0, 0, nil
	}
	ld := c.St.LiveDelta()
	events, maxSeq := ld.PendingUpTo()
	if len(events) == 0 {
		if allowClearEpochs {
			c.clearEpochsIfQuiescentLocked(0)
		}
		return 0, 0, nil
	}
	if c.St.S.AppliedLiveDelta == nil {
		c.St.S.AppliedLiveDelta = map[string]string{}
	}
	if err := c.liveDeltaColdLocked(events); err != nil {
		return 0, 0, err
	}

	// Track active tombstones dynamically in exact sequence order within this drain batch so
	// mark_wrong followed by fast_observe never resurrects, while mark_wrong followed by restore allows it.
	var activeTS []entry.LineageTombstone
	for _, ev := range events {
		if c.St.S.AppliedLiveDelta[ev.EventID] != "" {
			// Already drained and persisted to state.json before a crash: skip idempotently!
			continue
		}
		switch ev.Kind {
		case store.LiveDeltaMarkWrong:
			ts := ev.LineageTombstone()
			if !ts.Empty() {
				activeTS = append(activeTS, ts)
			}
			c.applyLiveDeltaMarkWrongLocked(ev)
			applied++

		case store.LiveDeltaRestore:
			ts := ev.LineageTombstone()
			if !ts.Empty() {
				activeTS = slices.DeleteFunc(activeTS, func(existing entry.LineageTombstone) bool {
					return existing.MatchesLineage(ts.LedgerRef, ts.EvidenceIDs) ||
						(ts.TextFingerprint != "" && existing.TextFingerprint != "" && norm.Q(existing.TextFingerprint) == norm.Q(ts.TextFingerprint))
				})
			}
			c.applyLiveDeltaRestoreLocked(ev)
			applied++

		case store.LiveDeltaFastObserve:
			if c.applyLiveDeltaFastObserveLocked(ev, activeTS) {
				applied++
			} else {
				// Still count as processed so its EventID is recorded and won't be retried forever.
				applied++
			}

		case store.LiveDeltaFastSeen:
			if len(ev.FastSeen) > 0 {
				if c.St.S.FastSeen == nil {
					c.St.S.FastSeen = map[string]int{}
				}
				if ev.Day != "" {
					for k := range c.St.S.FastSeen {
						if !strings.HasSuffix(k, "@"+ev.Day) && strings.Contains(k, "@") {
							delete(c.St.S.FastSeen, k)
						}
					}
				}
				for k, v := range ev.FastSeen {
					if v > c.St.S.FastSeen[k] {
						c.St.S.FastSeen[k] = v
					}
				}
				applied++
			}

		case store.LiveDeltaFastCueStat:
			if ev.CueDay != "" {
				c.St.S.FastCueTelemetry = store.RecordFastCueDayStats(
					c.St.S.FastCueTelemetry,
					ev.CueDay,
					ev.CueHits,
					ev.ObsKept,
					ev.ExpandedCueHits,
					ev.ExpandedObsKept,
				)
				store.PruneFastCueTelemetry(c.St.S.FastCueTelemetry, ev.CueDay)
				applied++
			}
		}

		at := ev.At
		if at == "" {
			at = c.now().UTC().Format(time.RFC3339)
		}
		c.St.S.AppliedLiveDelta[ev.EventID] = at
	}
	store.PruneAppliedLiveDelta(c.St.S.AppliedLiveDelta)
	if allowClearEpochs {
		c.clearEpochsIfQuiescentLocked(maxSeq)
	}
	return maxSeq, applied, nil
}

// liveDeltaColdLocked faults in ONLY the specific cold entries referenced by pending LiveDelta events
// (never loading the whole cold tier). Observe handles cold exact-id hits via LookupColdOnly as well.
func (c *Curator) liveDeltaColdLocked(events []store.LiveDeltaEvent) error {
	if !c.St.HasColdTier() || c.St.ColdLoaded() {
		return nil
	}
	ids := map[string]bool{}
	for _, ev := range events {
		if c.St.S.AppliedLiveDelta[ev.EventID] != "" {
			continue
		}
		switch ev.Kind {
		case store.LiveDeltaFastObserve:
			if ev.Entry != nil {
				id := ev.Entry.ID
				if id == "" {
					g := ev.Entry.Grain
					if g == "" {
						g = entry.Action
					}
					id = EntryID(ev.Entry.Facet, g, ev.Entry.Text, ev.Entry.Person)
				}
				if id != "" && c.St.S.Entries[id] == nil {
					ids[id] = true
				}
			}
		case store.LiveDeltaMarkWrong, store.LiveDeltaRestore:
			for _, id := range append(slices.Clone(ev.TargetIDs), ev.EvidenceIDs...) {
				if id = stripLiveDeltaPrefix(id); id != "" && c.St.S.Entries[id] == nil {
					ids[id] = true
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := c.St.FaultInBatch(ids)
	return err
}

func (c *Curator) applyLiveDeltaMarkWrongLocked(ev store.LiveDeltaEvent) {
	by := strings.TrimSpace(ev.MarkedBy)
	if by == "" {
		by = "assistant"
	}
	seenIDs := map[string]bool{}
	markEntry := func(id string) {
		id = stripLiveDeltaPrefix(id)
		if id == "" || seenIDs[id] {
			return
		}
		seenIDs[id] = true
		if c.St.S.Entries[id] != nil {
			_, _ = c.MarkWrongBy(id, by, ev.Reason)
		}
	}
	for _, rawID := range ev.TargetIDs {
		markEntry(rawID)
	}
	for _, rawID := range ev.EvidenceIDs {
		markEntry(rawID)
	}
	if ref := strings.TrimSpace(ev.LedgerRef); ref != "" {
		for id, e := range c.St.S.Entries {
			if e != nil && strings.TrimSpace(e.LedgerRef) == ref {
				markEntry(id)
			}
		}
	}
	if fn := c.liveDeltaTombstoneHook(); fn != nil {
		fn(ev)
	} else if c.St.Dir != "" && !c.St.NoEvents {
		// Standalone curator (without app wrapper): still persist shared lineage tombstone to ledger-state.json.
		ts := ev.LineageTombstone()
		if !ts.Empty() {
			ls := c.loadLedger()
			day := ev.Day
			if day == "" {
				day = c.today()
			}
			ls.RetireByLineage(ts.LedgerRef, ts.EvidenceIDs, ev.TextFingerprint, by, day, ev.Reason)
			c.saveLedger(ls, false)
		}
	}
}

func (c *Curator) applyLiveDeltaRestoreLocked(ev store.LiveDeltaEvent) {
	by := strings.TrimSpace(ev.MarkedBy)
	if by == "" {
		by = "user"
	}
	now := ev.At
	if now == "" {
		now = c.stamp()
	}
	seenIDs := map[string]bool{}
	restoreEntry := func(id string) {
		id = stripLiveDeltaPrefix(id)
		if id == "" || seenIDs[id] {
			return
		}
		seenIDs[id] = true
		e := c.St.S.Entries[id]
		if e == nil {
			return
		}
		changed := false
		if e.Deleted {
			e = c.mutateEntry(id)
			e.Deleted = false
			key := tombKey(e.Person, e.Text)
			c.St.S.Tombstones = slices.DeleteFunc(c.St.S.Tombstones, func(t entry.Tombstone) bool {
				return t.Facet == e.Facet && t.Key == key
			})
			changed = true
		}
		if n := len(e.Verdicts); n > 0 && e.Verdicts[n-1].Mark == ActWrong {
			e = c.mutateEntry(id)
			e.Verdicts = append(e.Verdicts, entry.Verdict{Mark: ActRight, At: now, By: by, Note: ev.Reason})
			changed = true
		}
		if changed {
			e.Updated = now
			c.commitFullAt(entry.EvUser, e, "", ActRestore+" by "+by, "", now)
		}
	}
	for _, rawID := range ev.TargetIDs {
		restoreEntry(rawID)
	}
	for _, rawID := range ev.EvidenceIDs {
		restoreEntry(rawID)
	}
	if ref := strings.TrimSpace(ev.LedgerRef); ref != "" {
		for id, e := range c.St.S.Entries {
			if e != nil && strings.TrimSpace(e.LedgerRef) == ref {
				restoreEntry(id)
			}
		}
	}
	if fn := c.liveDeltaRestoreHook(); fn != nil {
		fn(ev)
	} else if c.St.Dir != "" && !c.St.NoEvents {
		ts := ev.LineageTombstone()
		if !ts.Empty() {
			ls := c.loadLedger()
			if ls.RemoveLineageTombstone(ts.LedgerRef, ts.EvidenceIDs) > 0 {
				c.saveLedger(ls, false)
			}
		}
	}
}

func (c *Curator) applyLiveDeltaFastObserveLocked(ev store.LiveDeltaEvent, activeTS []entry.LineageTombstone) bool {
	if ev.Entry == nil {
		return false
	}
	cand := ev.Entry.Clone()
	id := cand.ID
	if id == "" {
		id = EntryID(cand.Facet, cand.Grain, cand.Text, cand.Person)
		cand.ID = id
	}
	// Strictly check tombstones before writing so a marked-wrong or deleted entry NEVER resurrects.
	if store.IsEntrySuppressedByTombstones(cand, id, activeTS) {
		return false
	}
	if tombstoned(c.St.S, cand.Facet, cand.Text, cand.Person) {
		return false
	}
	if existing := c.St.S.Entries[id]; existing != nil && (existing.Deleted || (!existing.Live() && !isExpiredRetired(existing))) {
		return false
	}
	forgotten := c.effectiveForgottenSourcesLocked()
	origEvLen := len(cand.Evidence)
	origObsLen := len(ev.ClaimObs)
	filteredObs := store.FilterClaimObsForForgotten(ev.ClaimObs, forgotten, ev.BaseForgetEpoch)
	if len(forgotten) > 0 {
		cand.Evidence = store.FilterEvidenceForForgotten(cand.Evidence, forgotten, ev.BaseForgetEpoch)
		if (origObsLen > 0 && len(filteredObs) == 0) || (origEvLen > 0 && len(cand.Evidence) == 0 && len(filteredObs) == 0) {
			return false
		}
	}
	authEpochs := c.effectiveAuthoritativeReadEpochsLocked()
	authFilteredObs := store.FilterClaimObsForAuthoritativeRead(filteredObs, authEpochs, ev.BaseForgetEpoch)
	// Never union stale staging Entry.Claims onto primary state; only propagate a
	// sticky key-rejection mark and insert strictly this sighting's observations.
	if cand.Claims != nil && cand.Claims.Rejected() {
		rej := entry.NewClaims()
		rej.Reject()
		cand.Claims = rej
	} else {
		cand.Claims = nil
	}
	// Temporarily call observePrimaryWithClaimsLocked bypassing live-delta tombstone re-check ONLY for events
	// already ordered ahead of a later mark_wrong in this drain; any active tombstone from earlier events was checked above.
	obsID := c.observePrimaryWithClaimsLocked(cand, ev.RunID, false, claimObserveOpts{
		explicitObs:     authFilteredObs,
		hasExplicitObs:  origObsLen > 0,
		deltaOnly:       true,
		authEpochs:      authEpochs,
		baseForgetEpoch: ev.BaseForgetEpoch,
	})
	if obsID == "" {
		return false
	}
	merged := c.St.S.Entries[obsID]
	if merged == nil || merged.Deleted || !merged.Live() {
		return false
	}
	// Propagate durable flag and Band 0 fast_hot marker (strictly re-checking Band 0 secondary gate).
	needMut := false
	if entry.IsDurableEntry(cand) && !entry.IsDurableEntry(merged) {
		needMut = true
	}
	wantHot := ev.FastHot && ev.Day != "" && entry.KindOf(merged) == entry.KindRules
	if needMut || wantHot {
		merged = c.mutateEntry(obsID)
		if entry.IsDurableEntry(cand) && !entry.IsDurableEntry(merged) {
			merged.Flags = append(merged.Flags, flagDurable)
		}
		if wantHot && entry.PassesBand0SecondaryGate(merged) {
			entry.SetFastHot(merged, ev.Day)
		}
	}
	return true
}

// truncateLiveDeltaAfterPublish atomically truncates live-delta.jsonl through drainSeq strictly AFTER
// primary state Save() and Publish(). Honors LiveDeltaBeforeTruncateHook for crash-replay testing.
func (c *Curator) truncateLiveDeltaAfterPublish(drainSeq uint64) error {
	if c == nil || c.St == nil || drainSeq == 0 {
		return nil
	}
	if c.LiveDeltaBeforeTruncateHook != nil {
		if err := c.LiveDeltaBeforeTruncateHook(drainSeq); err != nil {
			return err
		}
	}
	_, err := c.St.LiveDelta().TruncateThrough(drainSeq)
	if err == nil {
		if fn := c.liveDeltaChangeHook(); fn != nil {
			fn()
		}
	}
	return err
}

// DrainLiveDeltaLocked exposes drainLiveDeltaLocked for callers already holding c.runMu and c.St.Lock().
func (c *Curator) DrainLiveDeltaLocked() (drainSeq uint64, applied int, err error) {
	return c.drainLiveDeltaLocked()
}

// TruncateLiveDeltaAfterPublish exposes truncateLiveDeltaAfterPublish for callers strictly after Save()+Publish().
func (c *Curator) TruncateLiveDeltaAfterPublish(drainSeq uint64) error {
	return c.truncateLiveDeltaAfterPublish(drainSeq)
}

// DrainAndCommitLiveDeltaLocked runs the strict v0.7 D8 commit sequence while holding c.runMu and c.St.Lock():
// 1) Drain LiveDelta -> 2) Clear quiescent epoch tables under fastMu -> 3) Save primary state ->
// 4) Publish snapshot -> 5) Release fastMu -> 6) Truncate LiveDelta through drainSeq.
func (c *Curator) DrainAndCommitLiveDeltaLocked(priorDrainSeq uint64) error {
	endSeq, _, err := c.drainLiveDeltaKeepEpochsLocked()
	if err != nil {
		return err
	}
	drainSeq := max(priorDrainSeq, endSeq)
	commitEpochs := c.prepareEpochsForCommitLocked(drainSeq)
	if err := c.St.Save(); err != nil {
		commitEpochs.rollback()
		return err
	}
	c.Publish()
	commitEpochs.finish()
	return c.truncateLiveDeltaAfterPublish(drainSeq)
}

// ReplayLiveDelta drains any pending (or crash-leftover) events in live-delta.jsonl under c.runMu + c.St.Lock(),
// executing the strict D8 commit order: Drain -> Save -> Publish -> Truncate.
// Safe to call at startup and after simulated crashes: already-applied EventIDs are 100% idempotent no-ops.
func (c *Curator) ReplayLiveDelta(ctx context.Context) (int, error) {
	if c == nil || c.St == nil {
		return 0, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	c.runMu.Lock()
	defer c.runMu.Unlock()
	c.St.Lock()
	defer c.St.Unlock()
	c.St.BeginEventBatch()
	defer func() { _ = c.St.EndEventBatch() }()

	drainSeq, applied, err := c.drainLiveDeltaKeepEpochsLocked()
	if err != nil {
		return 0, err
	}
	commitEpochs := c.prepareEpochsForCommitLocked(drainSeq)
	if drainSeq == 0 && !commitEpochs.clearedPersisted {
		commitEpochs.finish()
		return 0, nil
	}
	if err := c.St.Save(); err != nil {
		commitEpochs.rollback()
		return applied, err
	}
	c.Publish()
	commitEpochs.finish()
	if drainSeq > 0 {
		if err := c.truncateLiveDeltaAfterPublish(drainSeq); err != nil {
			return applied, err
		}
	}
	return applied, nil
}

// TryDrainLiveDelta attempts a non-blocking drain + commit of live-delta.jsonl if neither c.runMu nor c.St.Lock()
// is held. Returns (false, nil) immediately if a background pass holds runMu or Store.Lock().
func (c *Curator) TryDrainLiveDelta() (bool, error) {
	if c == nil || c.St == nil {
		return false, nil
	}
	if !c.runMu.TryLock() {
		return false, nil
	}
	defer c.runMu.Unlock()
	if !c.St.TryLock() {
		return false, nil
	}
	defer c.St.Unlock()
	c.St.BeginEventBatch()
	defer func() { _ = c.St.EndEventBatch() }()

	drainSeq, _, err := c.drainLiveDeltaKeepEpochsLocked()
	if err != nil {
		return false, err
	}
	commitEpochs := c.prepareEpochsForCommitLocked(drainSeq)
	if drainSeq == 0 && !commitEpochs.clearedPersisted {
		commitEpochs.finish()
		return false, nil
	}
	if err := c.St.Save(); err != nil {
		commitEpochs.rollback()
		return false, err
	}
	c.Publish()
	commitEpochs.finish()
	if drainSeq > 0 {
		if err := c.truncateLiveDeltaAfterPublish(drainSeq); err != nil {
			return true, err
		}
	}
	return true, nil
}

// TryLockPrimary non-blockingly acquires both c.runMu and c.St.Lock() in strict lock order (runMu -> St.mu).
// If either lock is contended, any acquired lock is released immediately and (nil, false) is returned.
func (c *Curator) TryLockPrimary() (unlock func(), ok bool) {
	if c == nil || c.St == nil {
		return nil, false
	}
	if !c.runMu.TryLock() {
		return nil, false
	}
	if !c.St.TryLock() {
		c.runMu.Unlock()
		return nil, false
	}
	return func() {
		c.St.Unlock()
		c.runMu.Unlock()
	}, true
}

// LockPrimary acquires c.runMu then c.St.Lock() in strict global lock order and returns an unlock closure.
func (c *Curator) LockPrimary() (unlock func()) {
	c.runMu.Lock()
	c.St.Lock()
	return func() {
		c.St.Unlock()
		c.runMu.Unlock()
	}
}

// FastCuePrecisionReport computes the trailing 7-day rolling fast_cue_hits -> obs_kept precision report as of day
// (using LiveDelta-overlaid and fast-seen.json sidecar telemetry when available).
func (c *Curator) FastCuePrecisionReport(day string) store.FastCuePrecisionReport {
	if c == nil || c.St == nil {
		return store.FastCuePrecisionReport{AsOfDay: day, WindowDays: store.FastCueRollingWindowDays}
	}
	if day == "" {
		day = c.today()
	}
	st, _, done := c.Read()
	defer done()
	_, fsCue := c.St.FastSeenOverlay()
	return store.EvaluateFastCuePrecision(mergeFastCueTelemetry(st.FastCueTelemetry, fsCue), day)
}

func stripLiveDeltaPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	for _, pre := range []string{"memory-extension:", "id:", "ledger:", "portrait:"} {
		s = strings.TrimPrefix(s, pre)
	}
	return strings.TrimSpace(s)
}
