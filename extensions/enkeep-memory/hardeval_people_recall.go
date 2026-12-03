package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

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
	return collabHubPoolAllWithV05E1Min(st, ov, f, day, budget, v05, false)
}

// collabHubPoolAllWithV05E1Min mirrors collabHubPoolAllWithV05 with an explicit E1-min switch (default false).
func collabHubPoolAllWithV05E1Min(st *store.State, ov *overview.State, f heFilter, day string, budget int, v05 heV05Options, e1Min bool) []memsrc.Entry {
	if !v05.enabled() {
		return collabHubPage1WithV05(st, ov, f, day, budget, v05)
	}
	bundle := buildHeV05DayBundle(st, ov, f, day, v05, true)
	return collabHubPoolFromBundle(bundle, budget, e1Min)
}

func collabHubPoolFromBundle(bundle heV05DayBundle, budget int, e1Min bool) []memsrc.Entry {
	var all []memsrc.Entry
	seen := map[string]bool{}
	after := ""
	for range hubRecallPagesMost {
		res, _, err := memsrc.HubPageWith(bundle.daySt, nil, bundle.extras, memsrc.Params{
			Contribution:  memorySourceID,
			Limit:         hubRecallPageLimit,
			After:         after,
			ResidentBytes: budget,
			E1Min:         e1Min,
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
	memsrc.ClearPagePoolCache() // the read is complete: the cached pool must not keep the day's state alive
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

// hubRecallSubjects normalizes and bounds e.Subjects identically to Hub memoryExtensionEntryOf
// (whitespace collapsed, each <= MaxSubject runes, deduplicated case-insensitively, capped at MaxSubjects).
func hubRecallSubjects(e memsrc.Entry) []string {
	var tags []string
	for _, s := range e.Subjects {
		s = strings.Join(strings.Fields(s), " ")
		if s == "" || utf8.RuneCountInString(s) > memsrc.MaxSubject {
			continue
		}
		low := strings.ToLower(s)
		if slices.Contains(tags, low) {
			continue
		}
		tags = append(tags, low)
		if len(tags) == memsrc.MaxSubjects {
			break
		}
	}
	return tags
}

// hubRecallScore mirrors the hub's scoreRecallEntry: subjects are the entry's tags (whitespace collapsed, at most 16,
// each at most 80 characters, as memoryExtensionEntryOf keeps them).
func hubRecallScore(e memsrc.Entry, terms []string) (matched, subjectHits, exactSubjectHits int) {
	text := strings.ToLower(e.Text)
	facet := strings.ToLower(e.Facet)
	tags := hubRecallSubjects(e)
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

// --- H5-min 1:1 per-call recall mirror and Hub mainEntityMemorySection mirror (v0.7 §2.2 & §2.3) ---

const (
	h5MinMaxItemsPerCall = 5
	h5MinMaxBytesPerCall = 1250
	h5MinLegacyMaxBytes  = 3072
	h5MinMaxC4C5PerCall  = 1
	h5MinQueryMaxBytes   = 4096
	h5MinRCtxTieEpsilon  = 1e-12
	h5MinModeTurn        = "turn"
	h5MinModeLegacy      = "legacy"

	// hubMainEntityMaxBytes mirrors Hub memoryMainEntityMax (memory_entity.go).
	hubMainEntityMaxBytes = 1536
)

var hubContextTagRe = regexp.MustCompile(`(?i)<(\s*/?\s*persona-context\b)`)

func hubContextBody(s string) string {
	if !strings.ContainsRune(s, '<') {
		return s
	}
	return hubContextTagRe.ReplaceAllString(s, "&lt;$1")
}

func hubOneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// normalizeHubMemoryLine mirrors Hub memory_entity.go normalizeMemoryLine.
func normalizeHubMemoryLine(text string) string {
	return strings.ToLower(hubOneLine(hubContextBody(text)))
}

// h5ClipUTF8Bytes truncates s to at most maxBytes UTF-8 bytes without splitting multi-byte runes.
func h5ClipUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// h5QueryFingerprint computes a stable SHA-256 fingerprint of the clipped, trimmed turn query Q so
// turnSeen rotates whenever the turn query changes.
func h5QueryFingerprint(query string) string {
	q := strings.TrimSpace(h5ClipUTF8Bytes(query, h5MinQueryMaxBytes))
	if q == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(q))
	return hex.EncodeToString(sum[:])
}

// h5Tokenize extracts the deterministic sorted unique token set for H5-min R_ctx IDF scoring (§2.2):
//   - CJK consecutive bigrams over contiguous unicode.Han rune runs (length >= 2);
//   - ASCII lowercase alphanumeric words split on any non-[A-Za-z0-9] delimiter (including _ . / -), length >= 2.
func h5Tokenize(s string) []string {
	if s == "" {
		return nil
	}
	seen := map[string]struct{}{}
	var asciiBuf []byte
	flushASCII := func() {
		if len(asciiBuf) >= 2 {
			seen[string(asciiBuf)] = struct{}{}
		}
		asciiBuf = asciiBuf[:0]
	}
	var prevHan rune
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z':
			prevHan = 0
			asciiBuf = append(asciiBuf, byte(r-'A'+'a'))
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			prevHan = 0
			asciiBuf = append(asciiBuf, byte(r))
		case unicode.Is(unicode.Han, r):
			flushASCII()
			if prevHan != 0 {
				seen[string([]rune{prevHan, r})] = struct{}{}
			}
			prevHan = r
		default:
			flushASCII()
			prevHan = 0
		}
	}
	flushASCII()
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for tok := range seen {
		out = append(out, tok)
	}
	sort.Strings(out)
	return out
}

// h5EntryTokenSet builds toks(e.Text ∪ e.Subjects), tokenizing each subject independently so adjacent
// subjects never form synthetic cross-subject CJK bigrams.
func h5EntryTokenSet(e memsrc.Entry) map[string]struct{} {
	toks := map[string]struct{}{}
	for _, w := range h5Tokenize(e.Text) {
		toks[w] = struct{}{}
	}
	for _, subj := range hubRecallSubjects(e) {
		for _, w := range h5Tokenize(subj) {
			toks[w] = struct{}{}
		}
	}
	return toks
}

// h5BatchIDF caches document count N, document frequencies df(w), and per-entry token sets over the visible
// entries of one Hub batch generation (§2.2 step 6).
type h5BatchIDF struct {
	n         int
	df        map[string]int
	entryToks []map[string]struct{}
}

func newH5BatchIDF(pool []memsrc.Entry, visible func(memsrc.Entry) bool) *h5BatchIDF {
	idx := &h5BatchIDF{
		df:        map[string]int{},
		entryToks: make([]map[string]struct{}, len(pool)),
	}
	for i, e := range pool {
		if visible != nil && !visible(e) {
			continue
		}
		idx.n++
		toks := h5EntryTokenSet(e)
		idx.entryToks[i] = toks
		for w := range toks {
			idx.df[w]++
		}
	}
	return idx
}

// rCtx computes R_ctx(e, Q) = Σ_{w ∈ toks(Q) ∩ toks(e.Text ∪ e.Subjects)} ln((N+1)/(df(w)+0.5))
// iterating sorted qToks for bit-for-bit floating-point determinism.
func (idx *h5BatchIDF) rCtx(entryIdx int, qToks []string) float64 {
	if idx == nil || idx.n == 0 || entryIdx < 0 || entryIdx >= len(idx.entryToks) || len(qToks) == 0 {
		return 0
	}
	toks := idx.entryToks[entryIdx]
	if len(toks) == 0 {
		return 0
	}
	nPlus1 := float64(idx.n + 1)
	var sum float64
	for _, w := range qToks {
		if _, ok := toks[w]; ok {
			sum += math.Log(nPlus1 / (float64(idx.df[w]) + 0.5))
		}
	}
	return sum
}

// isH5SummaryBlockID reports whether id is a portrait:* or profile:* summary block subject to Scheme 1A
// explicit fixed-Subjects gating (individual standing portrait:claim:* entries are excluded).
func isH5SummaryBlockID(id string) bool {
	return strings.HasPrefix(id, "profile:") || (strings.HasPrefix(id, "portrait:") && !strings.HasPrefix(id, "portrait:claim:"))
}

// h5HasExactSubjectMatch reports whether at least one lowercased query term matches an entry's normalized
// fixed Subjects by exact case-folded equality (ignoring Facet and body text substrings).
func h5HasExactSubjectMatch(e memsrc.Entry, terms []string) bool {
	tags := hubRecallSubjects(e)
	for _, term := range terms {
		if slices.Contains(tags, term) {
			return true
		}
	}
	return false
}

// isH5TierCC4C5 reports whether e is a Tier C C4/C5 entry ([待沉淀]) subject to the per-call <= 1 quota.
// C1 ([7日纠正]) entries are exempt from the C4+C5 quota while still counting toward K_call and B_call (§1.5, §2.2).
func isH5TierCC4C5(e memsrc.Entry) bool {
	t := strings.TrimSpace(e.Text)
	return strings.HasPrefix(t, "[待沉淀]") || strings.HasPrefix(t, "[待沉淀规矩]")
}

// standingIDsAndTextsFromPool builds standing dedup sets from e.Standing entries in pool plus optional extra IDs/texts,
// mirroring Hub memory_entity.go standingMemoryIDsAndTexts.
func standingIDsAndTextsFromPool(pool []memsrc.Entry, extraIDs, extraTexts []string) (map[string]bool, map[string]bool) {
	ids := map[string]bool{}
	texts := map[string]bool{}
	for _, e := range pool {
		if !e.Standing {
			continue
		}
		if e.ID != "" {
			ids[e.ID] = true
		}
		if norm := normalizeHubMemoryLine(e.Text); norm != "" {
			texts[norm] = true
		}
	}
	for _, id := range extraIDs {
		if id = strings.TrimSpace(id); id != "" {
			ids[id] = true
		}
	}
	for _, raw := range extraTexts {
		s := strings.TrimSpace(raw)
		s = strings.TrimPrefix(s, "- ")
		if norm := normalizeHubMemoryLine(s); norm != "" {
			texts[norm] = true
		}
	}
	return ids, texts
}

// h5RecallCallResult records the exact output and telemetry of one independent decisions_query(tag) H5-min call.
type h5RecallCallResult struct {
	Tag          string         `json:"tag"`
	Mode         string         `json:"recall_query_mode"`
	Hits         []memsrc.Entry `json:"-"`
	ReturnedIDs  []string       `json:"returned_ids"`
	Bytes        int            `json:"bytes"`
	Candidates   int            `json:"candidates"`
	C4C5Selected int            `json:"c4_c5_selected"`
}

// h5TurnSession maintains per-session turnSeen state keyed by Q's fingerprint, matching §2.2 cache rules.
type h5TurnSession struct {
	queryFP string
	seen    map[string]bool
}

func newH5TurnSession() *h5TurnSession {
	return &h5TurnSession{seen: map[string]bool{}}
}

func (s *h5TurnSession) seenForQuery(query string) map[string]bool {
	fp := h5QueryFingerprint(query)
	if fp == "" {
		return nil
	}
	if s.queryFP != fp {
		s.queryFP = fp
		s.seen = map[string]bool{}
	}
	if s.seen == nil {
		s.seen = map[string]bool{}
	}
	return s.seen
}

// h5MinRecallCall implements the authoritative §2.2 + §6 (Scheme 1A + B0) H5-min algorithm for ONE independent
// decisions_query(tag) call:
//  1. visibility gating (visible);
//  2. standing deduplication by ID and normalized text (standingIDs, standingTexts);
//  3. if Q is empty: fall back to 0.6.2 3,072 B knapsack (mode="legacy") without K_call/B_call/C4+C5/turnSeen;
//  4. turn deduplication: drop IDs already in turnSeen;
//  5. terms = uniqueQueryTerms(tag); for portrait:*/profile:* summary blocks enforce Scheme 1A explicit exact
//     fixed-Subjects match; filter to candidates matching >= 1 term;
//  6. sort descending: fullMatch -> matchedTerms -> exactSubjectHits -> R_ctx(e, Q) -> 0.6.2 score -> rank -> order;
//  7. sequential pack: skip oversized entry, stop at K_call=5 or B_call=1,250 B, enforce C4+C5 ([待沉淀]) <= 1;
//  8. record returned IDs in turnSeen; mode="turn".
func h5MinRecallCall(
	pool []memsrc.Entry,
	idf *h5BatchIDF,
	visible func(memsrc.Entry) bool,
	standingIDs, standingTexts map[string]bool,
	turnSeen map[string]bool,
	query, tag string,
) h5RecallCallResult {
	qTrim := strings.TrimSpace(h5ClipUTF8Bytes(query, h5MinQueryMaxBytes))
	terms := hubRecallTerms(tag)
	if qTrim == "" {
		res := h5RecallCallResult{Tag: tag, Mode: h5MinModeLegacy}
		if len(terms) == 0 {
			return res
		}
		type legacyScored struct {
			e            memsrc.Entry
			fullMatch    bool
			matchedTerms int
			score        int
			order        int
		}
		var cands []legacyScored
		for i, e := range pool {
			if visible != nil && !visible(e) {
				continue
			}
			if standingIDs[e.ID] {
				continue
			}
			if normText := normalizeHubMemoryLine(e.Text); normText != "" && standingTexts[normText] {
				continue
			}
			m, subj, exact := hubRecallScore(e, terms)
			if m == 0 {
				continue
			}
			cands = append(cands, legacyScored{
				e:            e,
				fullMatch:    m == len(terms),
				matchedTerms: m,
				score:        exact*40 + subj*15 + m*10 + e.Rank,
				order:        len(pool) - 1 - i,
			})
		}
		slices.SortStableFunc(cands, func(x, y legacyScored) int {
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
		res.Candidates = len(cands)
		left := h5MinLegacyMaxBytes
		for _, c := range cands {
			text := strings.TrimSpace(c.e.Text)
			if len(text) > left {
				continue
			}
			left -= len(text)
			res.Bytes += len(text)
			res.Hits = append(res.Hits, c.e)
			res.ReturnedIDs = append(res.ReturnedIDs, c.e.ID)
			if isH5TierCC4C5(c.e) {
				res.C4C5Selected++
			}
			if left == 0 {
				break
			}
		}
		return res
	}

	res := h5RecallCallResult{Tag: tag, Mode: h5MinModeTurn}
	if len(terms) == 0 {
		return res
	}
	if idf == nil {
		idf = newH5BatchIDF(pool, visible)
	}
	qToks := h5Tokenize(qTrim)

	type scored struct {
		e                memsrc.Entry
		fullMatch        bool
		matchedTerms     int
		exactSubjectHits int
		rCtx             float64
		score            int
		order            int
	}
	var cands []scored
	for i, e := range pool {
		if visible != nil && !visible(e) {
			continue
		}
		if standingIDs[e.ID] {
			continue
		}
		if normText := normalizeHubMemoryLine(e.Text); normText != "" && standingTexts[normText] {
			continue
		}
		if turnSeen != nil && turnSeen[e.ID] {
			continue
		}
		if isH5SummaryBlockID(e.ID) && !h5HasExactSubjectMatch(e, terms) {
			continue
		}
		m, subj, exact := hubRecallScore(e, terms)
		if m == 0 {
			continue
		}
		cands = append(cands, scored{
			e:                e,
			fullMatch:        m == len(terms),
			matchedTerms:     m,
			exactSubjectHits: exact,
			rCtx:             idf.rCtx(i, qToks),
			score:            exact*40 + subj*15 + m*10 + e.Rank,
			order:            len(pool) - 1 - i,
		})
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
		if c := cmp.Compare(y.exactSubjectHits, x.exactSubjectHits); c != 0 {
			return c
		}
		if math.Abs(x.rCtx-y.rCtx) > h5MinRCtxTieEpsilon {
			return cmp.Compare(y.rCtx, x.rCtx)
		}
		if c := cmp.Compare(y.score, x.score); c != 0 {
			return c
		}
		if c := cmp.Compare(y.e.Rank, x.e.Rank); c != 0 {
			return c
		}
		return cmp.Compare(y.order, x.order)
	})

	res.Candidates = len(cands)
	left := h5MinMaxBytesPerCall
	c4c5Count := 0
	for _, c := range cands {
		if len(res.Hits) >= h5MinMaxItemsPerCall || left == 0 {
			break
		}
		isC4C5 := isH5TierCC4C5(c.e)
		if isC4C5 && c4c5Count >= h5MinMaxC4C5PerCall {
			continue
		}
		text := strings.TrimSpace(c.e.Text)
		if len(text) > left {
			continue
		}
		left -= len(text)
		res.Bytes += len(text)
		res.Hits = append(res.Hits, c.e)
		res.ReturnedIDs = append(res.ReturnedIDs, c.e.ID)
		if isC4C5 {
			c4c5Count++
		}
	}
	res.C4C5Selected = c4c5Count
	if turnSeen != nil {
		for _, h := range res.Hits {
			turnSeen[h.ID] = true
		}
	}
	return res
}

// hubRecallH5MinTurn executes one independent h5MinRecallCall per frozen tag in order and concatenates results
// directly with ZERO cross-tag fusion and ZERO global truncation (1:1 online-offline isomorphism, §2.3).
func hubRecallH5MinTurn(
	pool []memsrc.Entry,
	idf *h5BatchIDF,
	visible func(memsrc.Entry) bool,
	standingIDs, standingTexts map[string]bool,
	query string,
	tags []string,
) (string, []memsrc.Entry, []h5RecallCallResult) {
	if len(tags) == 0 {
		return "", nil, nil
	}
	if idf == nil && strings.TrimSpace(query) != "" {
		idf = newH5BatchIDF(pool, visible)
	}
	sess := newH5TurnSession()
	turnSeen := sess.seenForQuery(query)
	var lines []string
	var hits []memsrc.Entry
	calls := make([]h5RecallCallResult, 0, len(tags))
	for _, rawTag := range tags {
		callRes := h5MinRecallCall(pool, idf, visible, standingIDs, standingTexts, turnSeen, query, rawTag)
		calls = append(calls, callRes)
		for _, h := range callRes.Hits {
			text := strings.TrimSpace(h.Text)
			lines = append(lines, fmt.Sprintf("- [%s] %s", h.ID, text))
			hits = append(hits, h)
		}
	}
	if len(lines) == 0 {
		return "", nil, calls
	}
	return strings.Join(lines, "\n") + "\n", hits, calls
}

// --- Hub mainEntityMemorySection mirror (<= 1,536 B, memory_entity.go) ---

// hubGenericEntityStopwords mirrors Hub memory_entity.go genericEntityStopwords 1:1.
var hubGenericEntityStopwords = map[string]bool{
	"persona": true, "assistant": true, "agent": true, "agents": true,
	"task": true, "tasks": true, "todo": true, "todos": true,
	"test": true, "tests": true, "testing": true, "doc": true, "docs": true, "document": true,
	"system": true, "model": true, "models": true, "config": true, "configuration": true,
	"tool": true, "tools": true, "plan": true, "plans": true, "report": true, "reports": true,
	"note": true, "notes": true, "project": true, "projects": true, "memory": true,
	"code": true, "deploy": true, "release": true, "issue": true, "issues": true,
	"fix": true, "bug": true, "feature": true, "data": true, "file": true, "files": true,
	"script": true, "scripts": true, "service": true, "services": true, "server": true, "client": true,
	"user": true, "users": true, "work": true, "chat": true, "message": true, "messages": true,
	"status": true, "review": true, "launch": true, "push": true, "pull": true, "merge": true,
	"build": true, "check": true, "dispatch": true, "ask": true, "reply": true,
	"workflow": true, "judgement": true, "interaction": true, "world": true, "people": true,
	"profile": true, "general": true, "global": true, "default": true, "main": true, "core": true,
	"update": true, "change": true, "list": true, "read": true, "write": true, "run": true, "start": true, "stop": true,
	"任务": true, "测试": true, "文档": true, "系统": true, "模型": true, "配置": true, "工具": true,
	"方案": true, "实验": true, "报告": true, "笔记": true, "项目": true, "助手": true, "对话": true,
	"记忆": true, "平台": true, "代码": true, "开发": true, "部署": true, "发布": true, "问题": true,
	"修复": true, "需求": true, "计划": true, "日志": true, "数据": true, "文件": true, "目录": true,
	"脚本": true, "接口": true, "服务": true, "版本": true, "用户": true, "工作": true, "沟通": true,
	"协作": true, "汇报": true, "提问": true, "派活": true, "评审": true, "验收": true, "开工": true,
	"回复": true, "排期": true, "门禁": true, "待办": true, "设置": true, "消息": true, "通知": true,
	"提醒": true, "摘要": true, "总结": true, "规则": true, "规矩": true, "原则": true, "策略": true,
	"状态": true, "进展": true, "结果": true, "决定": true, "决策": true, "背景": true, "信息": true,
	"内容": true, "方式": true, "流程": true, "时间": true, "今天": true, "明天": true, "昨天": true,
	"最近": true, "现在": true, "所有": true, "全部": true, "通用": true, "全局": true, "默认": true,
	"其他": true, "个人": true, "主要": true, "基础": true, "核心": true, "用户侧写": true,
}

func hubIsASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func hubIsASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hubHasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') {
			return true
		}
	}
	return false
}

func hubHighDiscriminabilitySubject(raw string) (norm string, ascii bool, ok bool) {
	norm = strings.ToLower(strings.Join(strings.Fields(raw), " "))
	if norm == "" || hubGenericEntityStopwords[norm] {
		return "", false, false
	}
	if hubIsASCIIString(norm) {
		if len(norm) < 3 || !hubHasASCIILetter(norm) {
			return "", true, false
		}
		return norm, true, true
	}
	if utf8.RuneCountInString(norm) < 2 {
		return "", false, false
	}
	return norm, false, true
}

func hubMatchASCIIWholeWord(textLower, termLower string) bool {
	if termLower == "" || len(termLower) > len(textLower) {
		return false
	}
	start := 0
	for {
		idx := strings.Index(textLower[start:], termLower)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(termLower)
		leftOK := pos == 0 || !hubIsASCIIAlnum(textLower[pos-1])
		rightOK := end == len(textLower) || !hubIsASCIIAlnum(textLower[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func hubMatchEntityInQuery(queryLower, subject string) (int, bool) {
	norm, ascii, ok := hubHighDiscriminabilitySubject(subject)
	if !ok {
		return 0, false
	}
	if ascii {
		if hubMatchASCIIWholeWord(queryLower, norm) {
			return len(norm), true
		}
		if slash := strings.LastIndexByte(norm, '/'); slash >= 0 && slash+1 < len(norm) {
			if repo, repoASCII, repoOK := hubHighDiscriminabilitySubject(norm[slash+1:]); repoOK && repoASCII && hubMatchASCIIWholeWord(queryLower, repo) {
				return len(repo), true
			}
		}
		return 0, false
	}
	if strings.Contains(queryLower, norm) {
		return utf8.RuneCountInString(norm), true
	}
	return 0, false
}

// hubMainEntityMemorySection mirrors Hub memory_entity.go mainEntityMemorySection (<= 1,536 B, non-sensitive only,
// standing-deduped, ordered by hitCount -> longestHit -> Rank -> Hub order). Used in both Arm-0 and Arm-R2 (§2.1, P0-3).
func hubMainEntityMemorySection(
	pool []memsrc.Entry,
	visible func(memsrc.Entry) bool,
	standingIDs, standingTexts map[string]bool,
	query string,
	maxBytes int,
) (string, []memsrc.Entry, int) {
	qTrim := strings.TrimSpace(h5ClipUTF8Bytes(query, h5MinQueryMaxBytes))
	if qTrim == "" {
		return "", nil, 0
	}
	if maxBytes <= 0 {
		maxBytes = hubMainEntityMaxBytes
	}
	queryLower := strings.ToLower(qTrim)
	type matchedEntry struct {
		entry      memsrc.Entry
		hitCount   int
		longestHit int
		order      int
	}
	var matches []matchedEntry
	for idx, e := range pool {
		if visible != nil && !visible(e) {
			continue
		}
		// Hub nonSensitiveExtensionEntries strictly excludes entries carrying any sensitive category or space.
		if len(e.Categories) > 0 || strings.TrimSpace(e.OriginSpace) != "" {
			continue
		}
		if standingIDs[e.ID] {
			continue
		}
		normText := normalizeHubMemoryLine(e.Text)
		if normText == "" || standingTexts[normText] {
			continue
		}
		hits, longest := 0, 0
		seenSubjects := map[string]bool{}
		for _, subj := range hubRecallSubjects(e) {
			if n, ok := hubMatchEntityInQuery(queryLower, subj); ok {
				if !seenSubjects[subj] {
					seenSubjects[subj] = true
					hits++
				}
				if n > longest {
					longest = n
				}
			}
		}
		if hits == 0 {
			continue
		}
		// Hub b.Entries is reversed relative to extension pool order (most important last); later index wins ties.
		matches = append(matches, matchedEntry{
			entry:      e,
			hitCount:   hits,
			longestHit: longest,
			order:      len(pool) - 1 - idx,
		})
	}
	if len(matches) == 0 {
		return "", nil, 0
	}
	slices.SortStableFunc(matches, func(x, y matchedEntry) int {
		if c := cmp.Compare(y.hitCount, x.hitCount); c != 0 {
			return c
		}
		if c := cmp.Compare(y.longestHit, x.longestHit); c != 0 {
			return c
		}
		if c := cmp.Compare(y.entry.Rank, x.entry.Rank); c != 0 {
			return c
		}
		return cmp.Compare(y.order, x.order)
	})
	left := maxBytes
	used := 0
	seenNorm := map[string]bool{}
	var lines []string
	var selected []memsrc.Entry
	for _, m := range matches {
		line := hubOneLine(hubContextBody(m.entry.Text))
		if line == "" {
			continue
		}
		norm := normalizeHubMemoryLine(line)
		if seenNorm[norm] {
			continue
		}
		if len(line) > left {
			continue
		}
		seenNorm[norm] = true
		left -= len(line)
		used += len(line)
		lines = append(lines, "  - "+line)
		selected = append(selected, m.entry)
		if left == 0 {
			break
		}
	}
	if len(lines) == 0 {
		return "", nil, 0
	}
	section := "- 本轮提及实体的相关记忆（自动带出的非敏感局部规矩与事实；本轮用得上时才用，不要转告别人）：\n" + strings.Join(lines, "\n") + "\n"
	return section, selected, used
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
