package history

import (
	"context"
	"errors"
	"time"
)

// DayClassification is the result of comparing a scanned day's fingerprint with the latest
// record in history/dayfp/YYYY-MM.jsonl.
type DayClassification string

const (
	// DayUnchanged: the day was seen before with the same line count and text hash.
	DayUnchanged DayClassification = "unchanged"
	// DayNew: no prior fingerprint record for (chat, day) (first sight, including bootstrap).
	DayNew DayClassification = "new_day"
	// DayAppended: a prior fingerprint exists but the content hash/lines changed.
	DayAppended DayClassification = "appended"
)

// CoveredFunc reports whether a (chat, day) was already digested by the existing pipeline
// (the app wires it to Store.RangeDone matching Done.Chat/Done.Day, i.e. completed daily
// runs and Done keys). Bootstrap days that are already covered get a fingerprint record but
// are not enqueued, so first enablement never re-queues the recent period the daily lane
// already processed.
type CoveredFunc func(chatRef, day string) (bool, error)

// ChatLocateResult is the per-chat outcome of the prev-chain walk.
type ChatLocateResult struct {
	Chat      string
	StartDay  string
	DaysScan  int
	BytesRead int

	NewDays       int
	AppendedDays  int
	UnchangedDays int
	BootstrapSkip int
	Enqueued      int

	// Complete is true only when the whole prev chain was walked to its end and every
	// fingerprint/queue write for the chat is durable. RunDiscover advances the chat
	// watermark only when Complete is true.
	Complete bool
	// Truncated is true when the run budget stopped the walk with chain remaining.
	Truncated bool
	// StartMissing is true when the resolved start day has no KB day file.
	StartMissing bool
	// ChainGap is true when a prev link points at a day that cannot be read; the chain
	// cannot be proven fully scanned, so the watermark must not advance.
	ChainGap bool
}

// LocateChat walks one chat's day chain from its last-at day along kb.day prev links,
// fingerprints every day, classifies against the monthly DayFP log, applies first-boot
// coverage bootstrap and enqueues new/changed (chat, day) pairs. It stops gracefully at the
// run budget; a truncated or gapped result leaves Complete=false so the caller keeps the old
// watermark and the dirty hint for a later round.
//
// Write ordering per changed day: the queue envelope is made durable first (idempotent
// EnqueueIfNew), then the new fingerprint record is appended. A crash between the two is
// self-healing on retry: a missing fingerprint makes the day look new again and the
// idempotent enqueue suppresses the duplicate; a present fingerprint means the enqueue already
// happened. Both writes complete before the caller advances the chat watermark.
func LocateChat(
	ctx context.Context,
	reader KBReader,
	store *Store,
	queue *TypedQueue,
	cfg DiscoverConfig,
	meta KBMeta,
	covered CoveredFunc,
	budget *RunBudget,
	batchID string,
	now time.Time,
) (*ChatLocateResult, error) {
	res := &ChatLocateResult{Chat: meta.ID}
	loc := cfg.DayLoc
	if loc == nil {
		loc = time.UTC
	}
	start := meta.LastAt.In(loc)
	if start.IsZero() {
		start = cfg.Now.In(loc)
		if start.IsZero() {
			start = now.In(loc)
		}
	}
	startDay := start.Format(DayLayout)
	res.StartDay = startDay
	if !ValidDay(startDay) {
		return res, errors.New("history: invalid start day " + startDay)
	}

	visited := map[string]bool{}
	day := startDay
	for day != "" {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if !ValidDay(day) {
			res.ChainGap = true
			return res, nil
		}
		if visited[day] {
			// Defensive: a malformed prev chain must not loop forever.
			res.ChainGap = true
			return res, nil
		}
		visited[day] = true

		if !budget.DayAllowed() {
			res.Truncated = true
			budget.Truncated = true
			return res, nil
		}

		page, err := reader.ReadDay(ctx, meta.ID, day)
		if err != nil {
			if errors.Is(err, ErrDayNotFound) {
				if res.DaysScan == 0 {
					res.StartMissing = true
					return res, nil
				}
				res.ChainGap = true
				return res, nil
			}
			return res, err
		}

		lines := CanonicalDayLines(page.Messages)
		fp := FingerprintDay(meta.ID, day, lines, now)
		budget.Days++
		budget.Bytes += fp.Bytes
		res.DaysScan++
		res.BytesRead += fp.Bytes

		fpLog, err := store.DayFPLog(day[:7])
		if err != nil {
			return res, err
		}
		prev, hadPrev, err := LatestDayFingerprint(fpLog, meta.ID, day)
		if err != nil {
			return res, err
		}

		class := DayNew
		if hadPrev {
			if prev.Fingerprint == fp.Fingerprint && prev.Lines == fp.Lines {
				class = DayUnchanged
			} else {
				class = DayAppended
			}
		}

		switch class {
		case DayUnchanged:
			res.UnchangedDays++
		case DayNew:
			res.NewDays++
			coveredDay := false
			if covered != nil {
				coveredDay, err = covered(meta.ID, day)
				if err != nil {
					return res, err
				}
			}
			if coveredDay {
				// First fingerprint for an already-digested day: record the fingerprint so
				// future scans compare, but do not queue it (bootstrap self-heal).
				res.BootstrapSkip++
				if err := fpLog.AppendJSON(fp); err != nil {
					return res, err
				}
				break
			}
			added, err := enqueueDay(queue, meta, day, fp, cfg, batchID, now)
			if err != nil {
				return res, err
			}
			if err := fpLog.AppendJSON(fp); err != nil {
				return res, err
			}
			if added {
				res.Enqueued++
			}
		case DayAppended:
			res.AppendedDays++
			// Changed content on a previously seen day always re-enters the queue; the H3
			// Done-key cache makes unchanged units zero-model anyway.
			added, err := enqueueDay(queue, meta, day, fp, cfg, batchID, now)
			if err != nil {
				return res, err
			}
			if err := fpLog.AppendJSON(fp); err != nil {
				return res, err
			}
			if added {
				res.Enqueued++
			}
		}

		if page.Prev == "" {
			res.Complete = true
			return res, nil
		}
		day = page.Prev
	}
	res.Complete = true
	return res, nil
}

// enqueueDay builds the typed envelope and performs the idempotent pending dedup. It
// reports whether a new queue event was appended (false when an identical item is already
// pending, e.g. a crash-heal retry after the queue write but before the fingerprint append).
func enqueueDay(queue *TypedQueue, meta KBMeta, day string, fp DayFingerprint, cfg DiscoverConfig, batchID string, now time.Time) (bool, error) {
	item := QueueItem{
		Chat:        meta.ID,
		Day:         day,
		Fingerprint: fp.Fingerprint,
		Era:         eraForDay(day, cfg.Horizon),
		Source:      meta.Source,
		EnqueuedAt:  now.UTC().Format(time.RFC3339Nano),
		Batch:       batchID,
		Kind:        QueueKindEnqueued,
	}
	return queue.EnqueueIfNew(item)
}

// eraForDay classifies a day against the configured horizon; see IsHistoryDay.
func eraForDay(day, horizon string) string {
	if IsHistoryDay(day, horizon) {
		return EraHistory
	}
	return EraCurrent
}
