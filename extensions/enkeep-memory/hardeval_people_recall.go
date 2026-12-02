package main

import (
	"cmp"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// The hub reads a memory_sources contribution completely (every memory.entries page, 200 entries a page, at most 250
// pages) into its cache before decisions_query recall scores over it. A simulation that only looks at page 1 hides
// every entry ranked below the first MaxLimit entries; on a large state that is where person:fact:<id> (rank 860)
// lands behind portraits (890) and ledger/portrait points, so it reported 0 objective person hits that the hub would
// have delivered.
const (
	hubRecallPageLimit = 200
	hubRecallPagesMost = 250
)

// collabHubPoolAllWithV05 reads every page of memory.entries the way the hub's complete read does (HubPageWith with the
// after cursor until has_more is false or the page bound is reached), with the same time-clean v0.5 extras as
// collabHubPage1WithV05. Without v0.5 extras it falls back to page 1 (the legacy collab path is unchanged).
// The answer is in the hub's batch order: entries that are not active are dropped, ids seen before are dropped (the
// first counts), then standing first and higher ranks first, stable among equals.
func collabHubPoolAllWithV05(st *store.State, ov *overview.State, f heFilter, day string, budget int, v05 heV05Options) []memsrc.Entry {
	if !v05.enabled() {
		return collabHubPage1WithV05(st, ov, f, day, budget, v05)
	}
	bundle := buildHeV05DayBundle(st, ov, f, day, v05, true)
	var all []memsrc.Entry
	seen := map[string]bool{}
	after := ""
	for range hubRecallPagesMost {
		res, _, err := memsrc.HubPageWith(bundle.daySt, nil, bundle.extras, memsrc.Params{
			Contribution:  memorySourceID,
			Limit:         hubRecallPageLimit,
			After:         after,
			ResidentBytes: budget,
		})
		if err != nil {
			break
		}
		for _, e := range res.Entries {
			if seen[e.ID] || e.Status != "active" || strings.TrimSpace(e.Text) == "" {
				continue
			}
			seen[e.ID] = true
			all = append(all, e)
		}
		if !res.HasMore || res.After == "" || res.After == after {
			break
		}
		after = res.After
	}
	slices.SortStableFunc(all, func(x, y memsrc.Entry) int {
		if x.Standing != y.Standing {
			if x.Standing {
				return -1
			}
			return 1
		}
		return cmp.Compare(y.Rank, x.Rank)
	})
	return all
}

// hubRecallScoped simulates the hub's decisions_query recall over the extension's cached entries
// (memory_extension_source.go recallExtensionMemory) with strict scene-level category gating:
//   - visibility first: an entry carrying any category outside allowedCategories is never scored;
//   - an entry is a candidate when at least one query term occurs in its subjects (tags), facet, text or categories;
//   - candidates order: all terms matched first, more matched terms, then score (exact subject hits*40 + subject
//     hits*15 + matched terms*10 + rank), then rank, then the hub's assembled order (most important first);
//   - a byte budget of maxBytes over the entries' texts, skipping one that does not fit.
//
// Each tag is one decisions_query call; hits across tags are merged without repeats.
func hubRecallScoped(pool []memsrc.Entry, tags, allowedCategories []string, maxBytes int) (string, []memsrc.Entry) {
	allowed := map[string]bool{}
	for _, c := range allowedCategories {
		if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
			allowed[c] = true
		}
	}
	return hubRecall(pool, tags, func(e memsrc.Entry) bool { return hubEntryCategoriesAllowed(e, allowed) }, maxBytes)
}

// hubRecallAll is hubRecallScoped without a scene category gate, for the collab decisions-query-sim arm: its pool
// (collabHubPoolAllWithV05) already drops sensitive entries, and the arm runs in the owner's own assistant
// conversation, as its page-1 predecessor did.
func hubRecallAll(pool []memsrc.Entry, tags []string, maxBytes int) (string, []memsrc.Entry) {
	return hubRecall(pool, tags, nil, maxBytes)
}

// hubRecall is the hub's ranked decisions_query recall over pool; visible (nil: every entry) is applied before scoring.
func hubRecall(pool []memsrc.Entry, tags []string, visible func(memsrc.Entry) bool, maxBytes int) (string, []memsrc.Entry) {
	if len(tags) == 0 || maxBytes <= 0 {
		return "", nil
	}
	type scored struct {
		e            memsrc.Entry
		fullMatch    bool
		matchedTerms int
		score        int
		order        int
	}
	matched := map[string]bool{}
	var lines []string
	var hits []memsrc.Entry
	for _, rawTag := range tags {
		terms := hubRecallTerms(rawTag)
		if len(terms) == 0 {
			continue
		}
		var cands []scored
		// The hub's assembled batch is the extension's order reversed (most important last); a later index wins ties.
		for i, e := range pool {
			if visible != nil && !visible(e) {
				continue
			}
			m, subj, exact := hubRecallScore(e, terms)
			if m == 0 {
				continue
			}
			cands = append(cands, scored{e: e, fullMatch: m == len(terms), matchedTerms: m,
				score: exact*40 + subj*15 + m*10 + e.Rank, order: len(pool) - 1 - i})
		}
		slices.SortStableFunc(cands, func(x, y scored) int {
			if x.fullMatch != y.fullMatch {
				if x.fullMatch {
					return -1
				}
				return 1
			}
			if c := cmp.Compare(y.matchedTerms, x.matchedTerms); c != 0 {
				return c
			}
			if c := cmp.Compare(y.score, x.score); c != 0 {
				return c
			}
			if c := cmp.Compare(y.e.Rank, x.e.Rank); c != 0 {
				return c
			}
			return cmp.Compare(y.order, x.order)
		})
		left := maxBytes
		for _, c := range cands {
			text := strings.TrimSpace(c.e.Text)
			if len(text) > left {
				continue
			}
			left -= len(text)
			if !matched[c.e.ID] {
				matched[c.e.ID] = true
				lines = append(lines, fmt.Sprintf("- [%s] %s", c.e.ID, text))
				hits = append(hits, c.e)
			}
			if left == 0 {
				break
			}
		}
	}
	if len(lines) == 0 {
		return "", nil
	}
	return strings.Join(lines, "\n") + "\n", hits
}

func hubRecallTerms(tag string) []string {
	var out []string
	for _, t := range strings.Fields(strings.ToLower(tag)) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// hubRecallScore mirrors the hub's scoreRecallEntry: subjects are the entry's tags (whitespace collapsed, at most 16,
// each at most 80 characters, as memoryExtensionEntryOf keeps them).
func hubRecallScore(e memsrc.Entry, terms []string) (matched, subjectHits, exactSubjectHits int) {
	text := strings.ToLower(e.Text)
	facet := strings.ToLower(e.Facet)
	var tags []string
	for _, s := range e.Subjects {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || len([]rune(s)) > memsrc.MaxSubject || slices.Contains(tags, strings.ToLower(s)) {
			continue
		}
		if tags = append(tags, strings.ToLower(s)); len(tags) == memsrc.MaxSubjects {
			break
		}
	}
	cats := make([]string, len(e.Categories))
	for i, c := range e.Categories {
		cats[i] = strings.ToLower(c)
	}
	for _, term := range terms {
		inTag, exactTag := false, false
		for _, v := range tags {
			if strings.Contains(v, term) {
				inTag = true
				if v == term {
					exactTag = true
				}
			}
		}
		inFacet := facet != "" && strings.Contains(facet, term)
		inCat := false
		for _, v := range cats {
			if strings.Contains(v, term) {
				inCat = true
				break
			}
		}
		if inTag || inFacet || strings.Contains(text, term) || inCat {
			matched++
			if inTag || inFacet {
				subjectHits++
			}
			if exactTag || facet == term {
				exactSubjectHits++
			}
		}
	}
	return matched, subjectHits, exactSubjectHits
}

// dqPoolCache keeps the decisions-query-sim arm's complete hub read for one (budget, day) at a time: a day's pool is
// built once and reused for all of that day's incidents and repeats, and dropped when the run moves to the next day,
// so a long run never holds more than one complete read (a W48-sized pool is tens of MB). Each build is logged with
// its duration, entry count and heap in use, so a slow or memory-heavy day shows up in the run's stderr.
type dqPoolCache struct {
	log    io.Writer
	key    string
	pool   []memsrc.Entry
	builds int
}

func newDQPoolCache(log io.Writer) *dqPoolCache { return &dqPoolCache{log: log} }

func (c *dqPoolCache) get(key string, build func() []memsrc.Entry) []memsrc.Entry {
	if c.builds > 0 && c.key == key {
		return c.pool
	}
	c.key, c.pool = "", nil // release the previous day's pool before building the next one
	start := time.Now()
	pool := build()
	c.key, c.pool = key, pool
	c.builds++
	if c.log != nil {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		fmt.Fprintf(c.log, "[collab] decisions-query-sim pool %s: %d entries, built in %s, heap in use %d MiB\n",
			key, len(pool), time.Since(start).Round(time.Millisecond), ms.HeapInuse>>20)
	}
	return pool
}
