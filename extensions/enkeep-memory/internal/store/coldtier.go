package store

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// Cold tier (v0.7 scheme B′): a zero-dependency two-tier layout of the curated entries.
//
// The hot state.json keeps what the exits (memory.entries, the standing compile, the ledger and portrait views) can
// reach: stable and shifting entries, everything the user owns, pinned, edited, marked or tied to the ledger, the
// high-signal recent candidates, and every entry any of those (or the ledger, overview and portrait sidecars, through
// the keep hook) points at. Retired, dormant, older and low-signal candidates move with their evidence into append-only
// segment files under cold/; the bodies of the recent day digests move there too, their keys staying hot as the
// idempotency marks. cold/manifest.json names the generation and every segment with its SHA-256; a new generation is
// written in full (segments first, then the manifest by atomic rename) before state.json shrinks, so a crash at any
// point leaves either the old or the new tier readable, and an id found both in state.json and in a segment is always
// taken from state.json (hot wins).
//
// state.json keeps the 0.6.2 shape: an older binary reads it as a smaller state and starts; the segments are files it
// does not know. Curation passes that match, merge, settle or forget entries load the cold tier back (AcquireCold) and
// re-tier on release; the exits read the hot tier only.

const (
	// ColdDirName is the cold tier's directory beside state.json.
	ColdDirName = "cold"
	// ColdManifestName is the cold tier's manifest file in ColdDirName.
	ColdManifestName = "manifest.json"
	// ColdFormatVersion is the manifest and segment format version.
	ColdFormatVersion = 1
	// ColdCandidateHotDays is how long a low-signal candidate stays hot after it was last seen.
	ColdCandidateHotDays = 30
	// ColdPolicyName names the selection rule written into the manifest.
	ColdPolicyName = "b-prime-v1"
	// ColdTierMinEntries is the entry count from which a release writes the first cold generation by itself: a
	// smaller state stays a single file (the tier pays off only for large states). ENKEEP_COLD_TIER=on starts it at
	// any size; once a generation exists every release re-tiers.
	ColdTierMinEntries = 20000

	coldKindEntries  = "entries"
	coldKindEvidence = "evidence"
	coldKindDigests  = "digest_bodies"
	coldKindTemplate = "template_refs"

	coldSegMaxLine = 64 << 20
)

// ColdSegment is one segment file of a cold generation.
type ColdSegment struct {
	Kind    string `json:"kind"`
	File    string `json:"file"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Records int    `json:"records"`
}

// ColdCounts summarizes what a cold generation holds.
type ColdCounts struct {
	Entries      int            `json:"entries"`
	ByStatus     map[string]int `json:"by_status,omitempty"`
	Evidence     int            `json:"evidence"`
	DigestBodies int            `json:"digest_bodies"`
	TemplateKeys int            `json:"template_keys"`
	// Pageable counts the cold entries memory.entries would have listed and the hub left out (live candidate and
	// dormant entries): what the hub read's "withheld" figure reports beside the hot ones.
	Pageable int `json:"pageable"`
}

// ColdManifest names one complete cold generation.
type ColdManifest struct {
	Version    int           `json:"version"`
	Generation uint64        `json:"generation"`
	Policy     string        `json:"policy"`
	AsOf       string        `json:"as_of"`
	WrittenAt  string        `json:"written_at"`
	Segments   []ColdSegment `json:"segments"`
	Counts     ColdCounts    `json:"counts"`
}

func (m *ColdManifest) segment(kind string) *ColdSegment {
	if m == nil {
		return nil
	}
	for i := range m.Segments {
		if m.Segments[i].Kind == kind {
			return &m.Segments[i]
		}
	}
	return nil
}

// EntryView reads curated entries whatever their tier: the hot ones from memory, the cold ones from their segments
// on demand (without keeping them).
type EntryView interface {
	// Entry returns the entry with id, hot first and then cold; a cold entry comes with its evidence.
	Entry(id string) (*entry.Entry, bool, error)
	// HotLen is the number of entries in memory.
	HotLen() int
	// ColdLen is the number of entries in the committed cold generation.
	ColdLen() int
	// RangeAll calls fn with every hot entry and then every cold entry not shadowed by a hot one.
	RangeAll(fn func(e *entry.Entry) error) error
}

// ColdStore is the cold tier's storage: one committed generation of segment files.
type ColdStore interface {
	Manifest() *ColdManifest
	LookupEntry(id string) (*entry.Entry, bool, error)
	StreamEntries(fn func(e *entry.Entry) error) error
	StreamDigestBodies(fn func(key string, points []Point, items []string) error) error
}

type coldEvidenceRec struct {
	ID       string           `json:"id"`
	Evidence []entry.Evidence `json:"evidence"`
}

type coldDigestRec struct {
	K      string   `json:"k"`
	Points []Point  `json:"points"`
	Items  []string `json:"items"`
}

type coldTemplateRec struct {
	K    string   `json:"k"`
	Refs []string `json:"refs"`
}

// segColdStore is the segment-file ColdStore.
type segColdStore struct {
	dir string
	man *ColdManifest
}

var _ ColdStore = (*segColdStore)(nil)

func (c *segColdStore) Manifest() *ColdManifest {
	if c == nil {
		return nil
	}
	return c.man
}

func (c *segColdStore) path(seg *ColdSegment) string { return filepath.Join(c.dir, seg.File) }

// streamSegment reads seg line by line, checks its SHA-256 and size against the manifest when verify is set, and
// calls fn with each line. A mismatch is reported after fn has seen every line: callers apply lines only on success.
func (c *segColdStore) streamSegment(kind string, verify bool, fn func(line []byte) error) error {
	if c == nil || c.man == nil {
		return nil
	}
	seg := c.man.segment(kind)
	if seg == nil {
		return nil
	}
	f, err := os.Open(c.path(seg))
	if err != nil {
		return fmt.Errorf("cold tier: open %s: %w", seg.File, err)
	}
	defer f.Close()
	var h hash.Hash
	var r io.Reader = f
	if verify {
		h = sha256.New()
		r = io.TeeReader(f, h)
	}
	br := bufio.NewReaderSize(r, 256*1024)
	var n int64
	stopped := false
	for {
		line, rerr := ReadLineBounded(br, coldSegMaxLine)
		n += int64(len(line))
		if len(bytes.TrimSpace(line)) > 0 && !stopped {
			if err := fn(line); err != nil {
				if !errors.Is(err, ErrStopStream) {
					return err
				}
				if !verify {
					return nil
				}
				stopped = true
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return fmt.Errorf("cold tier: read %s: %w", seg.File, rerr)
		}
	}
	if verify {
		if n != seg.Bytes || hex.EncodeToString(h.Sum(nil)) != seg.SHA256 {
			return fmt.Errorf("cold tier: segment %s does not match the manifest (size or sha256)", seg.File)
		}
	}
	return nil
}

func (c *segColdStore) LookupEntry(id string) (*entry.Entry, bool, error) {
	if c == nil || id == "" {
		return nil, false, nil
	}
	prefix := []byte(`{"id":` + jsonString(id) + `,`)
	var found *entry.Entry
	err := c.streamSegment(coldKindEntries, false, func(line []byte) error {
		if !bytes.HasPrefix(line, prefix) {
			return nil
		}
		var e entry.Entry
		if err := json.Unmarshal(line, &e); err != nil {
			return err
		}
		if e.ID == id {
			found = &e
			return ErrStopStream
		}
		return nil
	})
	if err != nil || found == nil {
		return nil, false, err
	}
	evPrefix := prefix
	err = c.streamSegment(coldKindEvidence, false, func(line []byte) error {
		if !bytes.HasPrefix(line, evPrefix) {
			return nil
		}
		var rec coldEvidenceRec
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		if rec.ID == id {
			found.Evidence = rec.Evidence
			return ErrStopStream
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return found, true, nil
}

// StreamEntries calls fn with every cold entry, its evidence attached, in id order. Evidence records are read side
// by side with the entries (both segments are sorted by id), so memory stays at one entry at a time.
func (c *segColdStore) StreamEntries(fn func(e *entry.Entry) error) error {
	if c == nil || c.man == nil {
		return nil
	}
	evSeg := c.man.segment(coldKindEvidence)
	var evBR *bufio.Reader
	if evSeg != nil {
		f, err := os.Open(c.path(evSeg))
		if err != nil {
			return fmt.Errorf("cold tier: open %s: %w", evSeg.File, err)
		}
		defer f.Close()
		evBR = bufio.NewReaderSize(f, 256*1024)
	}
	var pending *coldEvidenceRec
	nextEv := func() (*coldEvidenceRec, error) {
		for evBR != nil {
			line, rerr := ReadLineBounded(evBR, coldSegMaxLine)
			if len(bytes.TrimSpace(line)) > 0 {
				var rec coldEvidenceRec
				if err := json.Unmarshal(line, &rec); err != nil {
					return nil, err
				}
				return &rec, nil
			}
			if errors.Is(rerr, io.EOF) {
				evBR = nil
				break
			}
			if rerr != nil {
				return nil, rerr
			}
		}
		return nil, nil
	}
	return c.streamSegment(coldKindEntries, false, func(line []byte) error {
		e := &entry.Entry{}
		if err := json.Unmarshal(line, e); err != nil {
			return err
		}
		for {
			if pending == nil {
				rec, err := nextEv()
				if err != nil {
					return err
				}
				if rec == nil {
					break
				}
				pending = rec
			}
			if pending.ID < e.ID {
				pending = nil
				continue
			}
			if pending.ID == e.ID {
				e.Evidence = pending.Evidence
				pending = nil
			}
			break
		}
		return fn(e)
	})
}

func (c *segColdStore) StreamDigestBodies(fn func(key string, points []Point, items []string) error) error {
	return c.streamSegment(coldKindDigests, false, func(line []byte) error {
		var rec coldDigestRec
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		return fn(rec.K, rec.Points, rec.Items)
	})
}

func (s *Store) coldDir() string { return filepath.Join(s.Dir, ColdDirName) }

// openColdTier reads cold/manifest.json (if any) and the small template-reference segment. Entries stay on disk.
func (s *Store) openColdTier() error {
	if s == nil || s.Dir == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(s.coldDir(), ColdManifestName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var man ColdManifest
	if err := json.Unmarshal(b, &man); err != nil {
		return fmt.Errorf("cold tier: manifest: %w", err)
	}
	if man.Version != ColdFormatVersion {
		return fmt.Errorf("cold tier: manifest version %d is not %d", man.Version, ColdFormatVersion)
	}
	cs := &segColdStore{dir: s.coldDir(), man: &man}
	tpl := map[string][]string{}
	if err := cs.streamSegment(coldKindTemplate, true, func(line []byte) error {
		var rec coldTemplateRec
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		refs := compactSlice(rec.Refs)
		for i := range refs {
			refs[i] = internStr(refs[i])
		}
		tpl[rec.K] = refs
		return nil
	}); err != nil {
		return err
	}
	s.cold = cs
	if s.S != nil {
		s.S.coldTpl = tpl
		s.S.coldPageable = man.Counts.Pageable
	}
	return nil
}

// ColdManifest returns the committed cold generation's manifest (nil when there is no cold tier).
func (s *Store) ColdManifest() *ColdManifest {
	if s == nil || s.cold == nil {
		return nil
	}
	m := *s.cold.man
	m.Segments = slices.Clone(m.Segments)
	return &m
}

// ColdStore returns the committed cold generation (nil when there is none).
func (s *Store) ColdStore() ColdStore {
	if s == nil || s.cold == nil {
		return nil
	}
	return s.cold
}

// ColdLoaded reports whether the cold tier is in memory (a curation pass holds it, or a write faulted it in).
func (s *Store) ColdLoaded() bool { return s != nil && s.coldLoaded }

// HasColdTier reports whether a committed cold generation exists on disk.
func (s *Store) HasColdTier() bool { return s != nil && s.cold != nil }

// AcquireCold loads the cold tier into s.S.Entries (and the digest bodies into s.S.Digests) for a pass that needs every
// entry, and returns the release function. The outermost release re-tiers: it writes a new cold generation of what
// is cold now, drops it from memory and saves the smaller state.json. Call both with the store's lock held.
func (s *Store) AcquireCold() (func(), error) {
	if s == nil || s.S == nil {
		return func() {}, nil
	}
	if !s.coldLoaded {
		if err := s.loadColdLocked(); err != nil {
			return func() {}, err
		}
	}
	s.coldRefs++
	released := false
	return func() {
		if released {
			return
		}
		released = true
		s.coldRefs--
		if s.coldRefs == 0 {
			if err := s.retierLocked(""); err != nil {
				s.coldErr = err
			}
		}
	}, nil
}

// ColdErr returns (and clears) the last error a release's re-tiering met. The entries stay in memory then: nothing
// is lost, the next release tries again.
func (s *Store) ColdErr() error {
	if s == nil {
		return nil
	}
	err := s.coldErr
	s.coldErr = nil
	return err
}

// ensureColdLoaded loads the cold tier for a write that could otherwise shadow or duplicate a cold entry (a new
// entry under an id the cold tier holds). It stays loaded until the next re-tiering. Call with the lock held.
func (s *Store) ensureColdLoaded() {
	if s == nil || s.coldLoaded || s.cold == nil {
		return
	}
	if err := s.loadColdLocked(); err != nil {
		s.coldErr = err
	}
}

func (s *Store) loadColdLocked() error {
	if s.cold == nil {
		s.coldLoaded = true
		return nil
	}
	gen := uint64(0)
	if s.publishedGen > 0 {
		gen = s.publishedGen + 1
	}
	loaded := map[string]*entry.Entry{}
	err := s.cold.streamSegment(coldKindEntries, true, func(line []byte) error {
		e := &entry.Entry{}
		if err := json.Unmarshal(line, e); err != nil {
			return err
		}
		if e.ID == "" || s.S.Entries[e.ID] != nil || loaded[e.ID] != nil {
			return nil // hot wins
		}
		loaded[e.ID] = e
		return nil
	})
	if err == nil {
		err = s.cold.streamSegment(coldKindEvidence, true, func(line []byte) error {
			var rec coldEvidenceRec
			if err := json.Unmarshal(line, &rec); err != nil {
				return err
			}
			if e := loaded[rec.ID]; e != nil {
				e.Evidence = rec.Evidence
			}
			return nil
		})
	}
	bodies := map[string]*coldDigestRec{}
	if err == nil {
		err = s.cold.streamSegment(coldKindDigests, true, func(line []byte) error {
			var rec coldDigestRec
			if err := json.Unmarshal(line, &rec); err != nil {
				return err
			}
			bodies[rec.K] = &rec
			return nil
		})
	}
	if err != nil {
		return err
	}
	for id, e := range loaded {
		InternEntry(e)
		e.SetGen(gen)
		s.S.Entries[id] = e
	}
	for k, rec := range bodies {
		d := s.S.Digests[k]
		if d == nil || d.Points != nil || d.Items != nil {
			continue // forgotten since, or written again in full: the hot copy wins
		}
		cp := *d
		cp.Points = compactNonNilSlice(rec.Points) // null and [] come back as they were written
		for i := range cp.Points {
			cp.Points[i].Evidence = internStoreEvidence(cp.Points[i].Evidence)
		}
		cp.Items = compactNonNilSlice(rec.Items)
		s.S.Digests[k] = &cp
	}
	// Every cold entry is in memory now: the hot map alone is the whole corpus until the next re-tiering.
	s.S.coldTpl = nil
	s.S.coldPageable = 0
	s.coldLoaded = true
	return nil
}

// ColdWithheld decides which cold entries the hub read's withheld figure counts (memsrc sets it: an entry the pool
// would list that the hub leaves out). Unset, the live candidate and dormant entries count.
var ColdWithheld func(st *State, e *entry.Entry) bool

func coldWithheld(st *State, e *entry.Entry) bool {
	if ColdWithheld != nil {
		return ColdWithheld(st, e)
	}
	return e.Live() && (e.Status == entry.Candidate || e.Status == entry.Dormant)
}

// ColdKeepFunc names entry ids that must stay hot beside the store's own rule: what the exits' sidecars (ledger
// rules, overview patterns, portrait claims) point at. It is called with the full entry set in memory.
type ColdKeepFunc func(st *State) map[string]bool

// ColdOff reports whether the cold tier is switched off (ENKEEP_COLD_TIER=off): re-tiering then writes every entry
// back into state.json and removes the cold tier.
func ColdOff() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENKEEP_COLD_TIER"))) {
	case "off", "0", "false", "no":
		return true
	}
	return false
}

// ColdForced reports whether ENKEEP_COLD_TIER=on starts the cold tier whatever the state's size.
func ColdForced() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("ENKEEP_COLD_TIER"))) {
	case "on", "1", "true", "yes", "force":
		return true
	}
	return false
}

// ColdHighSignal reports whether a recent candidate carries a signal that keeps it hot inside ColdCandidateHotDays:
// a durable wording, a correction signal, a fast-path hot mark, a direct self-correction seen twice or more, or a
// self-stated fact. Any other recent candidate is low-signal and may go cold (it comes back on demand).
func ColdHighSignal(e *entry.Entry) bool {
	if e == nil {
		return false
	}
	correction := strings.EqualFold(e.Type, "correction")
	for _, f := range e.Flags {
		switch {
		case f == "durable", f == "signal:correction", strings.HasPrefix(f, entry.FlagFastHot):
			return true
		}
	}
	if e.Count >= 2 && (correction || strings.TrimSpace(e.Rejected) != "") {
		return true
	}
	return entry.SelfFact(e)
}

// ColdEligible says whether e may leave the hot tier on asOf by the store's own rule (references are checked
// apart). Anything the user owns, marked, edited, pinned or deleted, anything tied to the ledger or that went into an
// exit, stable and shifting entries, people cards and hard or non-behaviour candidates stay hot.
func ColdEligible(e *entry.Entry, asOf string) bool { return ColdHotReason(e, asOf) == "" }

// ColdHotReason is why ColdEligible keeps e hot ("" when it may go cold).
func ColdHotReason(e *entry.Entry, asOf string) string {
	switch {
	case e == nil || e.ID == "":
		return "invalid"
	case e.Deleted:
		return "deleted"
	case e.Pinned:
		return "pinned"
	case len(e.Verdicts) > 0:
		return "marked"
	case e.User != nil || entry.IsTrueUserOwned(e) || (e.Export != nil && strings.TrimSpace(e.Export.User) != ""):
		return "user"
	case strings.TrimSpace(e.LedgerRef) != "":
		return "ledger"
	case e.Seed != nil:
		return "seed"
	case e.GuardrailExempt || entry.IsGuardrailExempt(e):
		return "guardrail"
	case e.Origin != "" && e.Origin != entry.Behavior:
		return "origin"
	case e.Facet == entry.People:
		return "people"
	case !e.Live():
		return ""
	}
	switch e.Status {
	case entry.Dormant:
		return ""
	case entry.Candidate:
		if entry.Hard(e) {
			return "hard"
		}
		cut := addDaysStr(asOf, -ColdCandidateHotDays)
		if e.Last != "" && e.Last < cut {
			return ""
		}
		if ColdHighSignal(e) {
			return "high_signal"
		}
		return ""
	}
	return "status_" + string(e.Status)
}

// ColdSelection is the outcome of applying the cold rule to the full entry set.
type ColdSelection struct {
	Cold     []string       // ids that go cold, sorted
	ByReason map[string]int // retired, dormant, candidate_old, candidate_low_signal
	Kept     map[string]int // why eligible entries stayed hot: referenced, sidecar
	HotWhy   map[string]int // why entries other than stable and shifting ones are not eligible
}

// SelectCold applies ColdEligible on asOf and keeps hot every entry a hot entry points at (parent, members,
// counters, the entry covering it, the one it merged into), every id keep names, and closes over those references.
func SelectCold(st *State, asOf string, keep map[string]bool) ColdSelection {
	sel := ColdSelection{ByReason: map[string]int{}, Kept: map[string]int{}, HotWhy: map[string]int{}}
	if st == nil {
		return sel
	}
	hot := make(map[string]bool, len(st.Entries))
	var queue []string
	mark := func(id string) {
		if id == "" || hot[id] || st.Entries[id] == nil {
			return
		}
		hot[id] = true
		queue = append(queue, id)
	}
	for id, e := range st.Entries {
		if e == nil {
			continue
		}
		if why := ColdHotReason(e, asOf); why != "" {
			mark(id)
			if !strings.HasPrefix(why, "status_") {
				sel.HotWhy[why]++
			}
		}
	}
	for id := range keep {
		if e := st.Entries[id]; e != nil && !hot[id] && ColdEligible(e, asOf) {
			sel.Kept["sidecar"]++
		}
		mark(id)
	}
	for len(queue) > 0 {
		id := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		e := st.Entries[id]
		refs := make([]string, 0, 4+len(e.Members)+len(e.Counters))
		refs = append(refs, e.Parent, e.MergedInto, entry.CoveredBy(e))
		refs = append(refs, e.Members...)
		refs = append(refs, e.Counters...)
		for _, r := range refs {
			if r != "" && !hot[r] && st.Entries[r] != nil {
				sel.Kept["referenced"]++
				mark(r)
			}
		}
	}
	for id, e := range st.Entries {
		if e == nil || hot[id] {
			continue
		}
		sel.Cold = append(sel.Cold, id)
		switch {
		case !e.Live():
			sel.ByReason["retired"]++
		case e.Status == entry.Dormant:
			sel.ByReason["dormant"]++
		case e.Last != "" && e.Last < addDaysStr(asOf, -ColdCandidateHotDays):
			sel.ByReason["candidate_old"]++
		default:
			sel.ByReason["candidate_low_signal"]++
		}
	}
	sort.Strings(sel.Cold)
	return sel
}

// SetColdKeep installs the hook naming sidecar-referenced ids that must stay hot.
func (s *Store) SetColdKeep(fn ColdKeepFunc) {
	if s != nil {
		s.coldKeep = fn
	}
}

// Retier writes the cold tier of asOf now ("" for the state's latest active day): it loads any committed cold
// generation, selects again, commits the new generation and saves the smaller state.json. Call with the lock held.
func (s *Store) Retier(asOf string) error {
	if s == nil || s.S == nil {
		return nil
	}
	if !s.coldLoaded {
		if err := s.loadColdLocked(); err != nil {
			return err
		}
	}
	if s.coldRefs > 0 {
		return nil // a pass still holds the cold tier: it re-tiers on its release
	}
	s.coldStart = true
	defer func() { s.coldStart = false }()
	return s.retierLocked(asOf)
}

// RetierHeld re-tiers now although a pass holds the cold tier (a forget must not leave the old segments behind
// its own save): the tier is unloaded and the pass's release finds nothing left to do. Call with the lock held.
func (s *Store) RetierHeld() error {
	if s == nil || s.S == nil {
		return nil
	}
	if !s.coldLoaded {
		if err := s.loadColdLocked(); err != nil {
			return err
		}
	}
	if s.Dir == "" || s.NoEvents {
		return s.Save()
	}
	if err := s.retierLocked(""); err != nil {
		return err
	}
	if s.coldLoaded {
		return s.Save() // stayed a single file (small state, or the tier switched off)
	}
	return nil
}

// RetierIfLoaded re-tiers when a write faulted the cold tier in outside a pass. Call with the lock held.
func (s *Store) RetierIfLoaded() error {
	if s == nil || !s.coldLoaded || s.coldRefs > 0 {
		return nil
	}
	return s.retierLocked("")
}

// Rehydrate moves every cold entry and digest body back into state.json and removes the cold tier: the way back to
// a single-file state (for a full rollback, or with ENKEEP_COLD_TIER=off). Call with the lock held.
func (s *Store) Rehydrate() error {
	if s == nil || s.S == nil {
		return nil
	}
	if !s.coldLoaded {
		if err := s.loadColdLocked(); err != nil {
			return err
		}
	}
	if s.coldRefs > 0 {
		return errors.New("cold tier: a pass holds the cold tier")
	}
	return s.dropColdTierLocked()
}

func (s *Store) dropColdTierLocked() error {
	// Everything is in memory: this save writes it all to state.json, it must not re-tier it.
	s.coldSaving = true
	err := s.Save()
	s.coldSaving = false
	if err != nil {
		return err
	}
	old := s.cold
	s.cold = nil
	s.S.coldTpl = nil
	s.S.coldPageable = 0
	s.coldLoaded = true
	if old != nil {
		if err := os.Remove(filepath.Join(old.dir, ColdManifestName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = SyncDir(old.dir)
		for _, seg := range old.man.Segments {
			_ = os.Remove(old.path(&seg))
		}
	}
	return nil
}

// ColdRetierReport is what one re-tiering did.
type ColdRetierReport struct {
	AsOf         string         `json:"as_of"`
	Generation   uint64         `json:"generation"`
	HotEntries   int            `json:"hot_entries"`
	ColdEntries  int            `json:"cold_entries"`
	ByReason     map[string]int `json:"by_reason,omitempty"`
	Kept         map[string]int `json:"kept_hot,omitempty"`
	HotWhy       map[string]int `json:"hot_why,omitempty"`
	DigestBodies int            `json:"digest_bodies"`
	TemplateKeys int            `json:"template_keys"`
	Rewritten    []string       `json:"rewritten_segments,omitempty"`
	Unchanged    bool           `json:"unchanged,omitempty"`
}

// LastRetier returns the report of the last re-tiering in this process (nil before any).
func (s *Store) LastRetier() *ColdRetierReport {
	if s == nil {
		return nil
	}
	return s.lastRetier
}

func (s *Store) retierLocked(asOf string) error {
	if s == nil || s.S == nil || !s.coldLoaded {
		return nil
	}
	if s.Dir == "" || s.NoEvents {
		return nil // a dry copy keeps what it loaded and writes nothing
	}
	if ColdOff() {
		if s.cold == nil {
			s.coldLoaded = true
			return nil
		}
		return s.dropColdTierLocked()
	}
	if s.cold == nil && !s.coldStart && !ColdForced() && len(s.S.Entries) < ColdTierMinEntries {
		return nil // small state: stays a single file
	}
	if strings.TrimSpace(asOf) == "" {
		asOf = s.referenceDay()
	}
	var keep map[string]bool
	if s.coldKeep != nil {
		keep = s.coldKeep(s.S)
	}
	sel := SelectCold(s.S, asOf, keep)
	rep := &ColdRetierReport{AsOf: asOf, ByReason: sel.ByReason, Kept: sel.Kept, HotWhy: sel.HotWhy}

	if err := os.MkdirAll(s.coldDir(), 0o700); err != nil {
		return err
	}
	var oldMan *ColdManifest
	if s.cold != nil {
		oldMan = s.cold.man
	}
	gen := uint64(1)
	if oldMan != nil {
		gen = oldMan.Generation + 1
	}
	man := &ColdManifest{
		Version:    ColdFormatVersion,
		Generation: gen,
		Policy:     fmt.Sprintf("%s:candidate_hot_days=%d", ColdPolicyName, ColdCandidateHotDays),
		AsOf:       asOf,
		WrittenAt:  time.Now().UTC().Format(time.RFC3339),
		Counts:     ColdCounts{ByStatus: map[string]int{}},
	}

	coldEntries := make([]*entry.Entry, 0, len(sel.Cold))
	for _, id := range sel.Cold {
		e := s.S.Entries[id]
		coldEntries = append(coldEntries, e)
		man.Counts.Entries++
		man.Counts.ByStatus[string(e.Status)]++
		man.Counts.Evidence += len(e.Evidence)
		if coldWithheld(s.S, e) {
			man.Counts.Pageable++
		}
	}
	digestKeys := make([]string, 0, len(s.S.Digests))
	for k, d := range s.S.Digests {
		if d != nil && (len(d.Points) > 0 || len(d.Items) > 0) {
			digestKeys = append(digestKeys, k)
		}
	}
	sort.Strings(digestKeys)
	man.Counts.DigestBodies = len(digestKeys)
	tplRefs := coldTemplateRefs(coldEntries, s.S.QuoteOf)
	tplKeys := make([]string, 0, len(tplRefs))
	for k := range tplRefs {
		tplKeys = append(tplKeys, k)
	}
	sort.Strings(tplKeys)
	man.Counts.TemplateKeys = len(tplKeys)

	writers := []struct {
		kind  string
		n     int
		write func(w io.Writer) error
	}{
		{coldKindEntries, len(coldEntries), func(w io.Writer) error {
			for _, e := range coldEntries {
				cp := *e
				if len(cp.Evidence) > 0 {
					cp.Evidence = nil // in the evidence segment; an absent or empty list stays as it was
				}
				if err := writeColdLine(w, &cp); err != nil {
					return err
				}
			}
			return nil
		}},
		{coldKindEvidence, 0, func(w io.Writer) error {
			for _, e := range coldEntries {
				if len(e.Evidence) == 0 {
					continue
				}
				if err := writeColdLine(w, coldEvidenceRec{ID: e.ID, Evidence: e.Evidence}); err != nil {
					return err
				}
			}
			return nil
		}},
		{coldKindDigests, len(digestKeys), func(w io.Writer) error {
			for _, k := range digestKeys {
				d := s.S.Digests[k]
				if err := writeColdLine(w, coldDigestRec{K: k, Points: d.Points, Items: d.Items}); err != nil {
					return err
				}
			}
			return nil
		}},
		{coldKindTemplate, len(tplKeys), func(w io.Writer) error {
			for _, k := range tplKeys {
				if err := writeColdLine(w, coldTemplateRec{K: k, Refs: tplRefs[k]}); err != nil {
					return err
				}
			}
			return nil
		}},
	}
	evRecords := 0
	for _, e := range coldEntries {
		if len(e.Evidence) > 0 {
			evRecords++
		}
	}
	writers[1].n = evRecords

	var created []string
	cleanup := func() {
		for _, p := range created {
			_ = os.Remove(p)
		}
	}
	for _, w := range writers {
		seg, fresh, err := s.writeColdSegment(w.kind, gen, w.n, oldMan.segment(w.kind), w.write)
		if err != nil {
			cleanup()
			return err
		}
		if fresh {
			created = append(created, filepath.Join(s.coldDir(), seg.File))
			rep.Rewritten = append(rep.Rewritten, w.kind)
		}
		man.Segments = append(man.Segments, seg)
	}

	unchanged := oldMan != nil && len(rep.Rewritten) == 0
	if unchanged {
		man = oldMan
		rep.Unchanged = true
	} else {
		mb, err := json.MarshalIndent(man, "", "  ")
		if err != nil {
			cleanup()
			return err
		}
		if err := writeAtomic(filepath.Join(s.coldDir(), ColdManifestName), append(mb, '\n')); err != nil {
			cleanup()
			return err
		}
	}

	// The new generation is committed: drop what it holds from memory, then shrink state.json.
	for _, id := range sel.Cold {
		delete(s.S.Entries, id)
	}
	for _, k := range digestKeys {
		d := s.S.Digests[k]
		s.S.Digests[k] = &Digest{Chat: d.Chat, Day: d.Day, Key: d.Key}
	}
	tpl := make(map[string][]string, len(tplRefs))
	for k, refs := range tplRefs {
		tpl[k] = refs
	}
	s.cold = &segColdStore{dir: s.coldDir(), man: man}
	s.S.coldTpl = tpl
	s.S.coldPageable = man.Counts.Pageable
	s.coldLoaded = false
	rep.Generation = man.Generation
	rep.HotEntries = len(s.S.Entries)
	rep.ColdEntries = man.Counts.Entries
	rep.DigestBodies = man.Counts.DigestBodies
	rep.TemplateKeys = man.Counts.TemplateKeys
	s.lastRetier = rep
	if err := s.Save(); err != nil {
		return err
	}
	if !unchanged && oldMan != nil {
		keepFiles := map[string]bool{}
		for _, seg := range man.Segments {
			keepFiles[seg.File] = true
		}
		for _, seg := range oldMan.Segments {
			if !keepFiles[seg.File] {
				_ = os.Remove(filepath.Join(s.coldDir(), seg.File))
			}
		}
	}
	return nil
}

func writeColdLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}

// writeColdSegment writes one segment to a temporary file; when its bytes equal the previous generation's segment of
// the same kind, the previous file is kept (fresh false) and the temporary removed.
func (s *Store) writeColdSegment(kind string, gen uint64, records int, prev *ColdSegment, write func(w io.Writer) error) (ColdSegment, bool, error) {
	dir := s.coldDir()
	tmp, err := os.CreateTemp(dir, ".tmp-cold-*")
	if err != nil {
		return ColdSegment{}, false, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	cw := &countingWriter{w: io.MultiWriter(tmp, h)}
	bw := bufio.NewWriterSize(cw, 256*1024)
	if err := write(bw); err != nil {
		tmp.Close()
		return ColdSegment{}, false, err
	}
	if err := bw.Flush(); err != nil {
		tmp.Close()
		return ColdSegment{}, false, err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if prev != nil && prev.SHA256 == sum && prev.Bytes == cw.n {
		if _, err := os.Stat(filepath.Join(dir, prev.File)); err == nil {
			tmp.Close()
			p := *prev
			p.Records = records
			return p, false, nil
		}
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return ColdSegment{}, false, err
	}
	if err := tmp.Close(); err != nil {
		return ColdSegment{}, false, err
	}
	name := fmt.Sprintf("%s-v%d-g%06d.seg", kind, ColdFormatVersion, gen)
	if err := os.Rename(tmpName, filepath.Join(dir, name)); err != nil {
		return ColdSegment{}, false, err
	}
	_ = SyncDir(dir)
	return ColdSegment{Kind: kind, File: name, SHA256: sum, Bytes: cw.n, Records: records}, true, nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// coldTemplateRefs is the cold entries' share of entry.TemplateQuotesWith: per template key, the units its self
// lines came from (the hot entries add theirs when the exits count).
func coldTemplateRefs(cold []*entry.Entry, quoteOf func(entry.Evidence) string) map[string][]string {
	m := map[string]map[string]bool{}
	for _, e := range cold {
		for k, refs := range entry.TemplateRefs(e, quoteOf) {
			if m[k] == nil {
				m[k] = map[string]bool{}
			}
			for _, r := range refs {
				m[k][r] = true
			}
		}
	}
	out := make(map[string][]string, len(m))
	for k, set := range m {
		refs := make([]string, 0, len(set))
		for r := range set {
			refs = append(refs, r)
		}
		sort.Strings(refs)
		out[k] = refs
	}
	return out
}

// TemplateQuotes is entry.TemplateQuotesWith over every entry, hot and cold: the hot entries are counted from
// memory and the cold tier adds the units its entries' self lines came from.
func (s *State) TemplateQuotes() map[string]bool {
	if s == nil {
		return map[string]bool{}
	}
	return entry.TemplateQuotesMerged(s.Entries, s.QuoteOf, s.coldTpl)
}

// ColdPageable is the number of cold entries memory.entries would have listed (live candidate and dormant ones).
func (s *State) ColdPageable() int {
	if s == nil {
		return 0
	}
	return s.coldPageable
}

// storeEntryView is the Store's EntryView.
type storeEntryView struct{ s *Store }

// Entries returns the store's EntryView. Call its methods with the store's lock held.
func (s *Store) Entries() EntryView { return storeEntryView{s: s} }

func (v storeEntryView) Entry(id string) (*entry.Entry, bool, error) {
	if v.s == nil || v.s.S == nil {
		return nil, false, nil
	}
	if e := v.s.S.Entries[id]; e != nil {
		return e, true, nil
	}
	if v.s.coldLoaded || v.s.cold == nil {
		return nil, false, nil
	}
	return v.s.cold.LookupEntry(id)
}

func (v storeEntryView) HotLen() int {
	if v.s == nil || v.s.S == nil {
		return 0
	}
	return len(v.s.S.Entries)
}

func (v storeEntryView) ColdLen() int {
	if v.s == nil || v.s.cold == nil || v.s.coldLoaded {
		return 0
	}
	return v.s.cold.man.Counts.Entries
}

func (v storeEntryView) RangeAll(fn func(e *entry.Entry) error) error {
	if v.s == nil || v.s.S == nil {
		return nil
	}
	for _, e := range v.s.S.Entries {
		if e == nil {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	if v.s.coldLoaded || v.s.cold == nil {
		return nil
	}
	return v.s.cold.StreamEntries(func(e *entry.Entry) error {
		if v.s.S.Entries[e.ID] != nil {
			return nil
		}
		return fn(e)
	})
}

// EnsureColdFor loads the whole cold tier when one of ids is not hot and a cold generation exists: an action the user
// (or a proposal) names an entry by id, and that entry, or the ones it points at, may be cold. The tier stays loaded
// until the next pass re-tiers. Call with the lock held.
func (s *Store) EnsureColdFor(ids ...string) error {
	if s == nil || s.S == nil || s.coldLoaded || s.cold == nil {
		return nil
	}
	need := len(ids) == 0
	for _, id := range ids {
		if id != "" && s.S.Entries[id] == nil {
			need = true
			break
		}
	}
	if !need {
		return nil
	}
	return s.loadColdLocked()
}

// FaultIn moves one cold entry into the hot tier (a mark, an edit or a restore on an entry the user named). The cold
// segment keeps its copy until the next re-tiering, which the hot copy shadows. Call with the lock held.
func (s *Store) FaultIn(id string) (*entry.Entry, error) {
	if s == nil || s.S == nil || id == "" {
		return nil, nil
	}
	if e := s.S.Entries[id]; e != nil {
		return e, nil
	}
	if s.coldLoaded || s.cold == nil {
		return nil, nil
	}
	e, ok, err := s.cold.LookupEntry(id)
	if err != nil || !ok {
		return nil, err
	}
	InternEntry(e)
	s.PutNewEntry(e)
	return e, nil
}

// jsonString is s as the segments encode it (no HTML escaping).
func jsonString(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

// Load decodes a state.json for an offline reader (an evaluation, an export over a copy): streamed rather than read
// whole, its strings interned, and the cold tier beside it, if any, merged back (hot wins) so the reader sees every
// entry and digest body. It writes nothing, replays no events and attaches no sidecar: the state is the file's.
func Load(path string) (*State, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st := &State{}
	decErr := decodeStateStream(bufio.NewReaderSize(f, stateStreamBufSize), st)
	closeErr := f.Close()
	if decErr != nil {
		return nil, decErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	st.InternStrings()
	qPath := filepath.Join(filepath.Dir(path), QuotesSidecarFile)
	if _, err := os.Stat(qPath); err == nil {
		st.AttachQuoteSidecar(qPath)
	}
	if st.Entries == nil {
		return st, nil
	}
	s := &Store{Dir: filepath.Dir(path), S: st, NoEvents: true}
	if err := s.openColdTier(); err != nil {
		return nil, err
	}
	if s.cold == nil {
		return st, nil
	}
	if st.Digests == nil {
		st.Digests = map[string]*Digest{}
	}
	if err := s.loadColdLocked(); err != nil {
		return nil, err
	}
	return st, nil
}
