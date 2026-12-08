package curate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
)

// prefetched answers a request it has already made with the answer it got, once; anything else goes to the model.
// The daily pass with Workers > 1 makes every admitted unit's calls concurrently up front (prefetch), then runs its
// usual sequential loop over this model: a request built the same way gets the answer made in advance, a request
// that changed in the meantime (the memory call's known entries, after an earlier unit added one) is made live.
type prefetched struct {
	next model.Model
	mu   sync.Mutex
	got  map[string][]model.Response
	hits int
}

// requestKey is a request's identity: everything the model sees and the limits it is held to.
func requestKey(r model.Request) string {
	h := sha256.New()
	for _, p := range []string{r.Step, string(r.Tier), r.System, r.User, string(r.Schema), fmt.Sprint(r.MaxTokens)} {
		fmt.Fprintf(h, "%d:%s\x00", len(p), p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (p *prefetched) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	k := requestKey(r)
	p.mu.Lock()
	if rs := p.got[k]; len(rs) > 0 {
		p.got[k] = rs[1:]
		p.hits++
		p.mu.Unlock()
		return rs[0], nil
	}
	p.mu.Unlock()
	return p.next.Complete(ctx, r)
}

// prefetch makes the digest and memory calls of every admitted unit not done before, at most c.Workers at once,
// against c.Model directly. Each answer's usage is then recorded through metered, one at a time, so a call is
// metered exactly once whether its answer is used or not; the returned model hands the answers out and meters
// only the calls it has to make live.
//
// The serial build loop first computes the lightweight Done key (line signature only) and asks the Done index;
// a key already done skips the full digestRequest — JSON serialization, ledger digest and the requestKey hash —
// entirely. Keys come from the same dailyDoneKey/digestRequest path the sequential pass uses, so a built request
// still matches the key digestWithTrack looks up.
func (c *Curator) prefetch(ctx context.Context, day string, metered *model.Metered, admitted []triage.Decision, byRef map[string]*Unit,
	b *graph.Builder, owner []string, k *known) model.Model {
	return c.prefetchWithLexicon(ctx, day, metered, admitted, byRef, b, owner, k, nil)
}

func (c *Curator) prefetchWithLexicon(ctx context.Context, day string, metered *model.Metered, admitted []triage.Decision, byRef map[string]*Unit,
	b *graph.Builder, owner []string, k *known, sharedLexicon *string) model.Model {
	return c.prefetchWithLexiconAndPrior(ctx, day, metered, admitted, byRef, b, owner, k, sharedLexicon, nil)
}

func (c *Curator) prefetchWithLexiconAndPrior(ctx context.Context, day string, metered *model.Metered, admitted []triage.Decision, byRef map[string]*Unit,
	b *graph.Builder, owner []string, k *known, sharedLexicon *string, prior *forcedDayDone) model.Model {
	var reqs []model.Request
	seen := map[string]bool{}
	add := func(r model.Request, key string) {
		// H1: point query through the byte-offset Done index; on a read error queue the
		// call anyway — the sequential digest pass re-checks and reports the error.
		// On a forced rerun (prior != nil), dailyForcedPlan already filtered intact Done keys
		// (including current prompt), so missing-raw Done records must still be prefetched.
		if prior == nil {
			if ok, err := c.St.DoneHas(key); err == nil && ok {
				return
			}
		}
		if rk := requestKey(r); !seen[rk] {
			seen[rk] = true
			reqs = append(reqs, r)
		}
	}
	var forcedLedger *string
	if prior != nil {
		forcedLedger = &prior.ledgerDigest
	}
	buildStart := time.Now()
	lastProgress := buildStart
	partsTotal, skippedDone := 0, 0
	for ui, d := range admitted {
		u := byRef[d.Chat]
		for _, p := range dailyParts(u, d) {
			for _, wp := range c.dailyForcedPlan(u, p.d, p.part, k, prior) {
				partsTotal++
				if wp.matchedKey != "" {
					skippedDone++
					continue
				}
				// Cheap key first: already-done parts pay neither request construction nor JSON.
				if prior == nil {
					key := c.dailyDoneKey(u, wp.d, k)
					if ok, err := c.St.DoneHas(key); err == nil && ok {
						skippedDone++
						continue
					}
				}
				if sharedLexicon == nil && isRecordingUnit(u) {
					lex := buildRecordingLexicon(c.state(), DefaultRecordingLexiconBytes)
					sharedLexicon = &lex
				}
				req, fullKey := c.digestRequestWithLexiconAndLedger(b, u, wp.d, owner, k, sharedLexicon, forcedLedger)
				add(req, fullKey)
			}
		}
		// Throttled, sanitized progress: counts and elapsed time only — never chat text or names.
		if (ui+1)%prefetchProgressEveryUnits == 0 || time.Since(lastProgress) >= prefetchProgressInterval {
			c.logf("daily %s prefetch-build progress units=%d/%d parts=%d built=%d skipped_done=%d elapsed=%.0fs",
				day, ui+1, len(admitted), partsTotal, len(reqs), skippedDone, time.Since(buildStart).Seconds())
			lastProgress = time.Now()
		}
	}
	buildElapsed := time.Since(buildStart)
	c.logf("daily %s prefetch-build done: units=%d parts=%d skipped_done=%d unique_calls=%d elapsed=%.1fs",
		day, len(admitted), partsTotal, skippedDone, len(reqs), buildElapsed.Seconds())
	type answer struct {
		resp model.Response
		err  error
	}
	answers := make([]answer, len(reqs))
	var down atomic.Bool
	sem := make(chan struct{}, c.Workers)
	var wg sync.WaitGroup
	callStart := time.Now()
	for i, r := range reqs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if ctx.Err() != nil || down.Load() {
				answers[i].err = errors.New("skipped")
				return
			}
			resp, err := c.Model.Complete(ctx, r)
			if errors.Is(err, model.ErrUnavailable) {
				down.Store(true) // the live call in the sequential pass will say so; no point asking the rest
			}
			answers[i] = answer{resp, err}
		}()
	}
	wg.Wait()
	callElapsed := time.Since(callStart)
	p := &prefetched{next: metered, got: map[string][]model.Response{}}
	before := metered.Calls
	for i, a := range answers {
		if a.err != nil {
			continue // asked again live
		}
		metered.Calls++
		metered.Usage.Record(metered.Day, reqs[i].Step, a.resp.InTokens, a.resp.OutTokens)
		rk := requestKey(reqs[i])
		p.got[rk] = append(p.got[rk], a.resp)
	}
	// The prefix and first three arguments are stable for the prefetch test hook and log parsers;
	// timing fields are appended.
	c.logf("prefetched %d of %d calls with %d workers in %.1fs (build %.1fs)",
		metered.Calls-before, len(reqs), c.Workers, callElapsed.Seconds(), buildElapsed.Seconds())
	return p
}

// prefetchProgressEveryUnits and prefetchProgressInterval bound the build-loop progress log:
// every 50 admitted units or at least every 15 seconds, whichever comes first at a unit boundary.
const (
	prefetchProgressEveryUnits = 50
	prefetchProgressInterval   = 15 * time.Second
)
