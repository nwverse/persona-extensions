package history

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// DiscoverConfig tunes one RunDiscover round. The app maps curate.HistoryLaneConfig onto
// it; tests construct it directly.
type DiscoverConfig struct {
	// Now is the round clock (defaults to time.Now). It drives the rotation bucket and all
	// timestamps; tests pin it.
	Now time.Time
	// DayLoc is the calendar location used to derive the start day from meta.last_at (the
	// Hub splits day files in its own timezone). Nil means UTC.
	DayLoc *time.Location

	// MaxKBGets caps kb.get meta reads in this round (default DefaultMaxKBGetsPerRun).
	MaxKBGets int
	// BucketMod is the rotation width (default RotationBuckets=7).
	BucketMod int
	// MaxBytesPerNight / MaxDaysPerNight bound the prev-chain walk; 0 means unlimited.
	MaxBytesPerNight int
	MaxDaysPerNight  int

	// Horizon is the YYYY-MM-DD epoch boundary for era stamping (empty: all "current").
	Horizon string
	// Sources is the optional source allow-list; SourceAllowed is the resolved matcher.
	Sources       []string
	SourceAllowed SourceAllowedFunc

	// BatchID labels every queue item of this round; empty derives a timestamp batch id.
	BatchID string
	// Shadow is carried into the report so shadow runs are identifiable. history-discovery itself never
	// calls a model: discovery and enqueue are the whole shadow loop.
	Shadow bool
}

// WithDefaults returns a copy with zero values filled.
func (c DiscoverConfig) WithDefaults() DiscoverConfig {
	if c.Now.IsZero() {
		c.Now = time.Now()
	}
	if c.MaxKBGets <= 0 {
		c.MaxKBGets = DefaultMaxKBGetsPerRun
	}
	if c.BucketMod <= 0 {
		c.BucketMod = RotationBuckets
	}
	if c.BatchID == "" {
		c.BatchID = "batch-" + c.Now.UTC().Format("20060102T150405Z")
	}
	if c.SourceAllowed == nil {
		c.SourceAllowed = func(string) bool { return true }
	}
	return c
}

// Bucket returns tonight's rotation bucket for the configured clock.
func (c DiscoverConfig) Bucket() int {
	return NightBucket(c.Now, c.BucketMod)
}

// DiscoverDeps are the injected dependencies of RunDiscover.
type DiscoverDeps struct {
	KB      KBReader
	Store   *Store
	Config  DiscoverConfig
	Covered CoveredFunc
	Logf    func(format string, args ...any)
}

// DiscoverReport is the structured outcome of one reconciliation round. Every counter is
// deterministic and safe to assert in tests and to surface in the H5 status page.
type DiscoverReport struct {
	StartedAt  string `json:"started_at"`
	FinishedAt string `json:"finished_at,omitempty"`
	Batch      string `json:"batch"`
	Shadow     bool   `json:"shadow"`

	// ListedChats is the number of chats returned by the single full kb.list pass.
	ListedChats int `json:"listed_chats"`
	// RotationBucket is tonight's 0..6 bucket; RotationChats is how many listed chats hash
	// into it.
	RotationBucket int `json:"rotation_bucket"`
	RotationChats  int `json:"rotation_chats"`

	// DirtyIDs is the number of merged dirty chat ids loaded from dirty.jsonl.
	DirtyIDs int `json:"dirty_ids"`
	// DirtyHits is the subset of dirty ids present in the kb.list chats; DirtyNotListed is
	// the remainder (still checked via direct kb.get when the get budget allows).
	DirtyHits      int `json:"dirty_hits"`
	DirtyNotListed int `json:"dirty_not_listed"`

	// Candidates is the planned check set after list-level source filtering and before the
	// kb.get cap; KBGets is the meta reads actually performed; DeferredGetBudget is the
	// number of candidates left for next round because the MaxKBGets cap was reached.
	Candidates        int `json:"candidates"`
	KBGets            int `json:"kb_gets"`
	MaxKBGets         int `json:"max_kb_gets"`
	DeferredGetBudget int `json:"deferred_get_budget"`

	// SourceSkipped counts chats outside the configured source allow-list, whether filtered
	// from the list source (zero kb.get) or from authoritative meta after kb.get.
	SourceSkipped int `json:"source_skipped"`
	// ChatsChecked is successful meta reads that passed the source filter and entered
	// reconciliation.
	ChatsChecked int `json:"chats_checked"`
	// ChatsUnchanged is chats whose meta matched the watermark (no chain walk needed).
	ChatsUnchanged int `json:"chats_unchanged"`
	// ChatsLocated is chats that entered the prev-chain locator.
	ChatsLocated int `json:"chats_located"`
	// ChatsTruncated / ChatsStartMissing / ChatsChainGap count incomplete locator outcomes
	// (those chats keep their watermark resume state and dirty hint).
	ChatsTruncated    int `json:"chats_truncated"`
	ChatsStartMissing int `json:"chats_start_missing"`
	ChatsChainGap     int `json:"chats_chain_gap"`
	// ChatErrors counts per-chat reconciliation errors (the round continues; the chat is
	// not consumed). Error strings are capped in Errors.
	ChatErrors int      `json:"chat_errors"`
	Errors     []string `json:"errors,omitempty"`

	// Day-level findings across all located chats.
	NewDays          int `json:"new_days"`
	AppendedDays     int `json:"appended_days"`
	UnchangedDays    int `json:"unchanged_days"`
	BootstrapSkipped int `json:"bootstrap_skipped"`
	Enqueued         int `json:"enqueued"`
	// SupersededDays counts older pending (chat, day) fingerprints terminated by a newer
	// fingerprint for the same day.
	SupersededDays int `json:"superseded_days"`

	// Read accounting and budget state.
	BytesRead       int  `json:"bytes_read"`
	DaysProcessed   int  `json:"days_processed"`
	BudgetTruncated bool `json:"budget_truncated"`

	// Sidecar maintenance outcomes.
	RepairedDirtyTail bool `json:"repaired_dirty_tail"`
	RepairedQueueTail bool `json:"repaired_queue_tail"`
	// DayFPRepaired is the number of monthly dayfp logs whose torn tail was repaired on
	// first load this round.
	DayFPRepaired  int `json:"dayfp_repaired_months"`
	DirtyCompacted int `json:"dirty_compacted"`
	DirtyRemaining int `json:"dirty_remaining"`
	QueuePending   int `json:"queue_pending"`
}

const maxReportErrors = 20

// plannedChat is one candidate after reconciliation planning. Priority orders the bounded
// meta-read pass: 0 dirty hints / resumable chats first, then first-seen/last-at-changed
// chats, then rotation-only chats; ties break by chat id for a deterministic round.
type plannedChat struct {
	id       string
	priority int
}

// RunDiscover runs one history-discovery discovery/reconciliation round:
//
//  1. self-heal torn sidecar tails and load the merged dirty set + watermarks;
//  2. one full kb.list kind=chats pass; list-source allow-list filtering happens here with
//  zero kb.get (check starvation fix), and candidates are planned from dirty hits,
//     watermark changes, resume checkpoints and the stable 1/7 rotation bucket;
//  3. bounded kb.get meta reads (≤ MaxKBGets) with strict authoritative source filtering
//     and lightweight skip watermarks for out-of-scope sources;
//  4. for growth/first-seen/resume chats, LocateChat walks the prev chain with the
//     byte/day budget and a run-scoped monthly fingerprint cache, writing fingerprints and
//     typed queue items with resume checkpoints on truncation;
//  5. persist watermarks (advanced only for fully scanned chats), compact consumed dirty ids
//     under the scan-start SeenAt snapshot, report.
//
// Fatal setup/list/watermark errors return a non-nil error (the report may be partial);
// per-chat errors are counted in the report and do not abort the round.
func RunDiscover(ctx context.Context, deps DiscoverDeps) (*DiscoverReport, error) {
	if deps.KB == nil {
		return nil, errors.New("history: RunDiscover requires a KBReader")
	}
	if deps.Store == nil {
		return nil, errors.New("history: RunDiscover requires a Store")
	}
	cfg := deps.Config.WithDefaults()
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	now := cfg.Now
	nowRFC := now.UTC().Format(time.RFC3339Nano)
	rep := &DiscoverReport{
		StartedAt: nowRFC,
		Batch:     cfg.BatchID,
		Shadow:    cfg.Shadow,
		MaxKBGets: cfg.MaxKBGets,
	}
	addError := func(format string, args ...any) {
		rep.ChatErrors++
		if len(rep.Errors) < maxReportErrors {
			rep.Errors = append(rep.Errors, fmt.Sprintf(format, args...))
		}
		logf(format, args...)
	}

	// Singleton sidecars from the Store so the event path and this run share locks/caches.
	dirty := deps.Store.DirtySet()
	queue := deps.Store.TypedQueue()
	fpCache := NewDayFPCache(deps.Store)

	// 1. Torn-tail self-heal before any streaming read.
	if repaired, err := dirty.RepairTornTail(); err != nil {
		return rep, fmt.Errorf("repair dirty log: %w", err)
	} else {
		rep.RepairedDirtyTail = repaired
	}
	if repaired, err := queue.RepairTornTail(); err != nil {
		return rep, fmt.Errorf("repair queue log: %w", err)
	} else {
		rep.RepairedQueueTail = repaired
	}

	dirtyMap, err := dirty.Merged()
	if err != nil {
		return rep, fmt.Errorf("load dirty set: %w", err)
	}
	rep.DirtyIDs = len(dirtyMap)

	wms, err := deps.Store.Watermarks().Load()
	if err != nil {
		return rep, fmt.Errorf("load watermarks: %w", err)
	}

	// 2. One full chats listing (the adapter pages with limit 200 internally).
	chats, err := deps.KB.ListChats(ctx)
	if err != nil {
		return rep, fmt.Errorf("kb.list chats: %w", err)
	}
	rep.ListedChats = len(chats)
	listed := make(map[string]KBChat, len(chats))
	for _, c := range chats {
		listed[c.ID] = c
	}

	bucket := cfg.Bucket()
	rep.RotationBucket = bucket
	planned := map[string]*plannedChat{}
	// consumed collects chat ids the round reconciled or resolved as out-of-scope/gone;
	// their dirty hints are compacted against the scan-start SeenAt snapshot. Declared
	// before planning so list-level source skips can mark consumption too.
	consumed := map[string]bool{}
	addPlanned := func(id string, priority int) {
		id = strings.TrimSpace(id)
		if id == "" {
			return
		}
		p, ok := planned[id]
		if !ok {
			p = &plannedChat{id: id, priority: priority}
			planned[id] = p
		}
		if priority < p.priority {
			p.priority = priority
		}
	}
	// markSourceSkip records a lightweight watermark for an out-of-scope source: only
	// Source+CheckedAt, Scanned stays false so opening the allow-list later re-admits it.
	markSourceSkip := func(id, source string) {
		rep.SourceSkipped++
		wms[id] = ChatWatermark{Source: source, CheckedAt: nowRFC}
	}
	// sourceFiltered ids must not be re-added by the dirty-id planning loop below: a dirty
	// hint for an out-of-scope chat still has to respect the source allow-list.
	sourceFiltered := map[string]bool{}

	for _, c := range chats {
		inBucket := StableBucket(c.ID, cfg.BucketMod) == bucket
		if inBucket {
			rep.RotationChats++
		}
		// check ①: filter on the list-projected source before spending any kb.get. This is
		// what prevents a deployment with sources=["openwechat"] from burning the 400-get
		// cap on the hundreds of github/lark/mail chats every night.
		if c.Source != "" && !cfg.SourceAllowed(c.Source) {
			markSourceSkip(c.ID, c.Source)
			sourceFiltered[c.ID] = true
			consumed[c.ID] = true
			continue
		}
		// Compatibility for list rows without a source (older Hub / Fixture): a prior
		// meta-stage source filter left a lightweight skip marker; honor it without a get.
		if wm, hasWM := wms[c.ID]; hasWM && !wm.Scanned && wm.Source != "" && !cfg.SourceAllowed(wm.Source) {
			markSourceSkip(c.ID, wm.Source)
			sourceFiltered[c.ID] = true
			consumed[c.ID] = true
			continue
		}
		if inBucket {
			addPlanned(c.ID, 2)
		}
		wm, hasWM := wms[c.ID]
		if hasWM && !wm.Scanned && wm.ResumeDay == "" {
			// A lightweight source-skip marker whose source is now allowed (or an empty
			// source under an allow-all matcher): re-admit for a meta read so opening the
			// allow-list automatically brings the chat back (check ③).
			addPlanned(c.ID, 1)
		}
		if wm.ResumeDay != "" {
			// A budget-truncated chain must resume even if meta looks unchanged.
			addPlanned(c.ID, 0)
		}
		switch {
		case !hasWM:
			addPlanned(c.ID, 1)
		case listLastAtChanged(c.Updated, wm.LastAt):
			addPlanned(c.ID, 1)
		}
		if _, isDirty := dirtyMap[c.ID]; isDirty {
			addPlanned(c.ID, 0)
		}
	}
	for id := range dirtyMap {
		if _, ok := listed[id]; ok {
			rep.DirtyHits++
		} else {
			rep.DirtyNotListed++
		}
		// Every dirty id is a priority-0 candidate unless planning already filtered it by
		// source; dirty ids absent from the listing are still meta-read directly (and
		// resolved as not-found or source-filtered after kb.get).
		if sourceFiltered[id] {
			continue
		}
		addPlanned(id, 0)
	}

	ordered := make([]*plannedChat, 0, len(planned))
	for _, p := range planned {
		ordered = append(ordered, p)
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].priority != ordered[j].priority {
			return ordered[i].priority < ordered[j].priority
		}
		return ordered[i].id < ordered[j].id
	})
	rep.Candidates = len(ordered)
	if len(ordered) > cfg.MaxKBGets {
		rep.DeferredGetBudget = len(ordered) - cfg.MaxKBGets
		ordered = ordered[:cfg.MaxKBGets]
	}

	// 3+4. Meta reads and location.
	budget := &RunBudget{MaxBytes: cfg.MaxBytesPerNight, MaxDays: cfg.MaxDaysPerNight}
	for _, p := range ordered {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		meta, gerr := deps.KB.GetChatMeta(ctx, p.id)
		rep.KBGets++
		if gerr != nil {
			if errors.Is(gerr, ErrKBChatNotFound) {
				// The chat vanished from KB: nothing to reconcile; drop its hint.
				consumed[p.id] = true
				continue
			}
			addError("kb.get chat %q: %v", p.id, gerr)
			continue
		}
		if meta.ID == "" {
			meta.ID = p.id
		}
		// check ②: authoritative source filter with no empty-source bypass. The matcher is
		// the configured allow-list (an empty list or "*" allows every source).
		if !cfg.SourceAllowed(meta.Source) {
			markSourceSkip(p.id, meta.Source)
			consumed[p.id] = true
			logf("history: skip chat %q source %q outside allow-list", p.id, meta.Source)
			continue
		}
		rep.ChatsChecked++
		wm, hasWM := wms[p.id]
		// P0 (round 2): any non-scanned record must go through location; a Scanned=false
		// lightweight marker or checkpoint must never be mistaken for an unchanged chat.
		lastChanged := !meta.LastAt.IsZero() && !SameInstant(meta.LastAt, wm.LastAt)
		needsLocate := !hasWM || !wm.Scanned || wm.ResumeDay != "" || meta.Messages != wm.Messages || lastChanged
		if !needsLocate {
			rep.ChatsUnchanged++
			wms[p.id] = ChatWatermark{
				Source:    meta.Source,
				Messages:  meta.Messages,
				LastAt:    formatInstant(meta.LastAt),
				CheckedAt: nowRFC,
				Scanned:   true,
			}
			consumed[p.id] = true
			continue
		}

		rep.ChatsLocated++
		res, lerr := LocateChat(ctx, deps.KB, queue, cfg, meta, wm, deps.Covered, budget, fpCache, cfg.BatchID, now)
		if lerr != nil {
			addError("locate chat %q: %v", p.id, lerr)
			continue
		}
		rep.NewDays += res.NewDays
		rep.AppendedDays += res.AppendedDays
		rep.UnchangedDays += res.UnchangedDays
		rep.BootstrapSkipped += res.BootstrapSkip
		rep.Enqueued += res.Enqueued
		rep.SupersededDays += res.Superseded
		if res.Truncated {
			rep.ChatsTruncated++
			rep.BudgetTruncated = true
		}
		if res.StartMissing {
			rep.ChatsStartMissing++
		}
		if res.ChainGap {
			rep.ChatsChainGap++
		}
		// Persist the locator's watermark transition (advanced record, resume checkpoint or
		// unchanged prior record).
		wms[p.id] = res.WM
		if res.Complete && !res.StartMissing && !res.ChainGap {
			// Red line: the watermark is advanced only after the whole prev chain was
			// scanned and every fingerprint/queue write is durable (LocateChat fsyncs).
			consumed[p.id] = true
		}
		if res.Truncated {
			// Budget exhausted mid-chain: stop the round; the resume checkpoint in wms and
			// the retained dirty hint drive convergence next round.
			break
		}
	}
	// Budget counters are run-global and authoritative (LocateChat adds each processed day).
	rep.BytesRead = budget.Bytes
	rep.DaysProcessed = budget.Days
	rep.BudgetTruncated = rep.BudgetTruncated || budget.Truncated
	rep.DayFPRepaired = fpCache.RepairCount()

	// 5. Persist watermarks (advanced/resume/skip entries all live in the map).
	if err := deps.Store.Watermarks().Save(wms); err != nil {
		return rep, fmt.Errorf("save watermarks: %w", err)
	}

	// Compact the dirty set against the scan-start SeenAt snapshot so a hint that arrived
	// during this round for an already-consumed chat is preserved (check ②).
	consumedSnapshot := make(map[string]string, len(consumed))
	for id := range consumed {
		consumedSnapshot[id] = dirtyMap[id].SeenAt
	}
	kept, removed, err := dirty.Compact(consumedSnapshot)
	if err != nil {
		return rep, fmt.Errorf("compact dirty set: %w", err)
	}
	rep.DirtyRemaining = kept
	rep.DirtyCompacted = removed

	pending, err := queue.PendingCount()
	if err != nil {
		return rep, fmt.Errorf("count queue pending: %w", err)
	}
	rep.QueuePending = pending
	rep.FinishedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return rep, nil
}

// listLastAtChanged compares a kb.list chat entry's Updated (last_at projection) with the
// watermark's stamped last_at. A missing stamp means "unknown" and is treated as changed so
// the meta read decides; a zero list time never forces a check by itself.
func listLastAtChanged(listUpdated time.Time, stampedLastAt string) bool {
	if listUpdated.IsZero() {
		return false
	}
	if strings.TrimSpace(stampedLastAt) == "" {
		return true
	}
	return !SameInstant(listUpdated, stampedLastAt)
}
