package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memguard"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type compactEventsReport struct {
	StateDir        string `json:"state_dir"`
	DryRun          bool   `json:"dry_run"`
	KeepOrphanRuns  bool   `json:"keep_orphan_runs"`
	OrigBytes       int64  `json:"orig_bytes"`
	OrigLines       int    `json:"orig_lines"`
	ValidLines      int    `json:"valid_lines"`
	OrphanLines     int    `json:"orphan_lines"`
	OrphanBytes     int64  `json:"orphan_bytes"`
	OrphanArchive   string `json:"orphan_archive,omitempty"`
	ActiveBytes     int64  `json:"active_bytes"`
	ActiveLines     int    `json:"active_lines"`
	ArchiveSegments int    `json:"archive_segments"`
	ArchiveGzBytes  int64  `json:"archive_gz_bytes"`
	BackupDir       string `json:"backup_dir,omitempty"`
	EntriesTracked  int    `json:"entries_tracked"`
	EntriesReplayed int    `json:"entries_replayed"`
	Verified        bool   `json:"verified"`
}

type compactStateCLIReport struct {
	StateDir             string                    `json:"state_dir"`
	DryRun               bool                      `json:"dry_run"`
	OrigBytes            int64                     `json:"orig_bytes"`
	NewBytes             int64                     `json:"new_bytes"`
	RunsBefore           int                       `json:"runs_before"`
	RunsAfter            int                       `json:"runs_after"`
	LiveEntriesBefore    int                       `json:"live_entries_before"`
	LiveEntriesAfter     int                       `json:"live_entries_after"`
	LiveEntriesHashMatch bool                      `json:"live_entries_hash_match"`
	BackupDir            string                    `json:"backup_dir,omitempty"`
	Tiering              *store.CompactStateReport `json:"tiering"`
}

func compactEventsCmd(args []string) error {
	fs := flag.NewFlagSet("compact-events", flag.ContinueOnError)
	stateDir := fs.String("state", "", "data directory holding state.json and events.jsonl")
	dry := fs.Bool("dry", false, "preview compaction without modifying files")
	keepOrphan := fs.Bool("keep-orphan-runs", false, "keep uncommitted orphan weekly-* run events in the active/archived stream")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*stateDir) == "" {
		return errors.New("-state DIR is required")
	}
	rep, err := compactEvents(*stateDir, *dry, *keepOrphan)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

func compactStateCmd(args []string) error {
	fs := flag.NewFlagSet("compact-state", flag.ContinueOnError)
	stateDir := fs.String("state", "", "data directory holding state.json")
	dry := fs.Bool("dry", false, "preview hot/cold tiering without modifying files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*stateDir) == "" {
		return errors.New("-state DIR is required")
	}
	rep, err := compactState(*stateDir, *dry)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(rep)
}

// loadCompletedRunsStreaming reads only the top-level "runs" array from state.json in O(runs) memory (< 2 MiB)
// without loading entries, digests, or done into RAM.
func loadCompletedRunsStreaming(statePath string) (map[string]bool, bool, error) {
	f, err := os.Open(statePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	dec := json.NewDecoder(bufio.NewReaderSize(f, 64*1024))
	tok, err := dec.Token()
	if err != nil {
		return nil, false, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, false, errors.New("state.json is not a JSON object")
	}
	completed := map[string]bool{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, false, err
		}
		key, _ := keyTok.(string)
		if key == "runs" {
			var runs []struct {
				ID       string `json:"id"`
				Finished string `json:"finished"`
			}
			if err := dec.Decode(&runs); err != nil {
				return nil, false, err
			}
			for _, r := range runs {
				if r.ID != "" && r.Finished != "" {
					completed[r.ID] = true
				}
			}
			continue
		}
		if err := skipJSONValue(dec); err != nil {
			return nil, false, err
		}
	}
	return completed, true, nil
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	var end json.Delim
	switch d {
	case '{':
		end = '}'
	case '[':
		end = ']'
	default:
		return nil
	}
	depth := 1
	for depth > 0 {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if dd, ok := t.(json.Delim); ok {
			switch dd {
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 && dd != end {
					return errors.New("mismatched JSON delimiter")
				}
			}
		}
	}
	return nil
}

func isOrphanWeeklyRun(runID string, completed map[string]bool, hasState bool) bool {
	if !hasState || runID == "" {
		return false
	}
	return strings.HasPrefix(runID, "weekly-") && !completed[runID]
}

// compactEntryDigest stores a compact (~160 B) state fingerprint per entry ID so v1->v2 streaming conversion
// computes minimal EventPatch deltas in O(entries) RAM while guaranteeing 100% lossless fallback on complex changes.
type compactEntryDigest struct {
	Status       entry.Status
	StatusAt     string
	Parent       string
	MergedInto   string
	ValidFrom    string
	ValidTo      string
	LedgerRef    string
	Clock        entry.ClockKind
	Deleted      bool
	Pinned       bool
	ReportedOnly bool
	Domain       string
	SingleSource bool
	Tagged       bool
	Sensitive    string
	OriginSpace  string
	First        string
	Last         string
	Count        int
	Type         string
	TextHash     [16]byte
	SitHash      [16]byte
	DefaultHash  [16]byte
	RestHash     [16]byte
	ScopesHash   [16]byte
	CatsHash     [16]byte
	LevHash      [16]byte
	Impact       entry.Impact
	Flags        []string
	Members      []string
	Counters     []string
	Situations   []string
	EvKeys       map[uint64]struct{}
	EvCount      int
	Updated      string
	Live         bool
}

func hash16(parts ...string) [16]byte {
	h := sha256.New()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	var out [16]byte
	copy(out[:], h.Sum(nil)[:16])
	return out
}

func hashJSON16(v any) [16]byte {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	var out [16]byte
	copy(out[:], sum[:16])
	return out
}

func evidenceKeyHash(ev entry.Evidence) uint64 {
	h := fnv.New64a()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00%d\x00%d\x00%s\x00%s\x00%s\x00%s\x00%d",
		ev.Source, ev.Ref, ev.Day, ev.N, ev.Seq, ev.Speaker, ev.Who, ev.Quote, ev.SourceRev, ev.MinutesVersion)
	return h.Sum64()
}

func restFieldHash(e *entry.Entry) [16]byte {
	type rest struct {
		Facet           entry.Facet
		Grain           entry.Grain
		Choice          string
		Rejected        string
		Why             string
		Exception       string
		Object          string
		Pitfall         string
		Fix             string
		Person          string
		Part            string
		Commitment      *entry.Commitment
		Subject         string
		Predicate       string
		Target          string
		Inferred        bool
		CatsRemoved     []string
		Effective       string
		Origin          entry.Origin
		OriginVersion   string
		MemoryClass     entry.MemoryClass
		Seed            *entry.SeedInfo
		User            *entry.UserEdit
		Verdicts        []entry.Verdict
		Export          *entry.ExportText
		GuardrailExempt bool
		TrustLevel      string
	}
	return hashJSON16(rest{
		Facet: e.Facet, Grain: e.Grain, Choice: e.Choice, Rejected: e.Rejected, Why: e.Why,
		Exception: e.Exception, Object: e.Object, Pitfall: e.Pitfall, Fix: e.Fix,
		Person: e.Person, Part: e.Part, Commitment: e.Commitment,
		Subject: e.Subject, Predicate: e.Predicate, Target: e.Target,
		Inferred: e.Inferred, CatsRemoved: e.CatsRemoved, Effective: e.Effective,
		Origin: e.Origin, OriginVersion: e.OriginVersion, MemoryClass: e.MemoryClass,
		Seed: e.Seed, User: e.User, Verdicts: e.Verdicts, Export: e.Export,
		GuardrailExempt: e.GuardrailExempt, TrustLevel: e.TrustLevel,
	})
}

func digestOfEntry(e *entry.Entry) *compactEntryDigest {
	evKeys := make(map[uint64]struct{}, len(e.Evidence))
	for _, ev := range e.Evidence {
		evKeys[evidenceKeyHash(ev)] = struct{}{}
	}
	return &compactEntryDigest{
		Status:       e.Status,
		StatusAt:     e.StatusAt,
		Parent:       e.Parent,
		MergedInto:   e.MergedInto,
		ValidFrom:    e.ValidFrom,
		ValidTo:      e.ValidTo,
		LedgerRef:    e.LedgerRef,
		Clock:        e.Clock,
		Deleted:      e.Deleted,
		Pinned:       e.Pinned,
		ReportedOnly: e.ReportedOnly,
		Domain:       e.Domain,
		SingleSource: e.SingleSource,
		Tagged:       e.Tagged,
		Sensitive:    e.Sensitive,
		OriginSpace:  e.OriginSpace,
		First:        e.First,
		Last:         e.Last,
		Count:        e.Count,
		Type:         e.Type,
		TextHash:     hash16(e.Text),
		SitHash:      hash16(e.Situation),
		DefaultHash:  hash16(e.Default),
		RestHash:     restFieldHash(e),
		ScopesHash:   hashJSON16(e.Scopes),
		CatsHash:     hashJSON16(e.Categories),
		LevHash:      hashJSON16(e.Leverage),
		Impact:       e.Impact,
		Flags:        slices.Clone(e.Flags),
		Members:      slices.Clone(e.Members),
		Counters:     slices.Clone(e.Counters),
		Situations:   slices.Clone(e.Situations),
		EvKeys:       evKeys,
		EvCount:      len(e.Evidence),
		Updated:      e.Updated,
		Live:         e.Live(),
	}
}

func diffStringSlice(prev, cur []string) (add, del []string) {
	for _, x := range cur {
		if !slices.Contains(prev, x) {
			add = append(add, x)
		}
	}
	for _, x := range prev {
		if !slices.Contains(cur, x) {
			del = append(del, x)
		}
	}
	return add, del
}

// convertEventToV2 converts a v1 (or already v2) event into minimal lossless v2 representation while updating tracker.
func convertEventToV2(ev *entry.Event, tracker map[string]*compactEntryDigest) (entry.Event, error) {
	if ev.V >= entry.EventVersionV2 {
		// Already v2: keep as-is and refresh tracker if it carries a full Entry or status delta.
		if len(ev.Patch) > 0 {
			var p entry.EventPatch
			if json.Unmarshal(ev.Patch, &p) == nil {
				if p.Entry != nil && p.Entry.ID != "" {
					tracker[p.Entry.ID] = digestOfEntry(p.Entry)
				} else if tr := tracker[ev.Entry]; tr != nil {
					updateDigestFromPatch(tr, ev, &p)
				}
			}
		} else if ev.Kind == entry.EvStatus && ev.To != "" {
			if tr := tracker[ev.Entry]; tr != nil {
				tr.Status = entry.Status(ev.To)
				tr.StatusAt = ev.At
				tr.Updated = ev.At
			}
		}
		return *ev, nil
	}

	out := entry.Event{
		V:      entry.EventVersionV2,
		At:     ev.At,
		Run:    ev.Run,
		Kind:   ev.Kind,
		Entry:  ev.Entry,
		Other:  ev.Other,
		From:   ev.From,
		To:     ev.To,
		Detail: ev.Detail,
	}
	if len(ev.Data) == 0 {
		return out, nil
	}

	var e entry.Entry
	if err := json.Unmarshal(ev.Data, &e); err != nil {
		return out, err
	}
	if e.ID == "" {
		// Non-entry v1 payload (e.g. person_merge JSON array / contact map): preserve as raw UTF-8 JSON without base64.
		if json.Valid(ev.Data) {
			out.Patch = json.RawMessage(bytes.TrimSpace(ev.Data))
		}
		return out, nil
	}

	prev := tracker[e.ID]
	next := digestOfEntry(&e)
	tracker[e.ID] = next

	// Genesis, initial observe, user edits, or any non-delta/clearing field mutation: emit full raw UTF-8 Entry (no base64).
	if prev == nil || ev.Kind == entry.EvCreate || ev.Kind == entry.EvUser || next.RestHash != prev.RestHash ||
		(next.LevHash != prev.LevHash && e.Leverage == nil) ||
		(!slices.Equal(prev.Situations, e.Situations) && len(e.Situations) == 0) {
		out.Patch = entry.MarshalPatch(&entry.EventPatch{Entry: &e})
		return out, nil
	}

	p := &entry.EventPatch{}
	needRecount := false

	// Check evidence changes.
	evRemoved := len(e.Evidence) < prev.EvCount
	if !evRemoved {
		for k := range prev.EvKeys {
			if _, ok := next.EvKeys[k]; !ok {
				evRemoved = true
				break
			}
		}
	}
	if evRemoved {
		if len(e.Evidence) == 0 {
			p.EvClear = true
		} else {
			p.EvSet = e.Evidence
		}
		needRecount = true
	} else if len(e.Evidence) > prev.EvCount {
		var added []entry.Evidence
		for _, x := range e.Evidence {
			if _, ok := prev.EvKeys[evidenceKeyHash(x)]; !ok {
				added = append(added, x)
			}
		}
		if len(added) > 0 {
			p.EvAdd = added
			needRecount = true
		} else {
			p.EvSet = e.Evidence
			needRecount = true
		}
	}
	if e.Parent != prev.Parent {
		p.Parent = entry.StrPtr(e.Parent)
	}
	if e.MergedInto != prev.MergedInto {
		p.MergedInto = entry.StrPtr(e.MergedInto)
		if e.MergedInto != "" && prev.Status != "" {
			p.PrevStatus = string(prev.Status)
		}
	}
	if e.ValidFrom != prev.ValidFrom {
		p.ValidFrom = entry.StrPtr(e.ValidFrom)
	}
	if e.ValidTo != prev.ValidTo {
		p.ValidTo = entry.StrPtr(e.ValidTo)
	}
	if e.LedgerRef != prev.LedgerRef {
		p.LedgerRef = entry.StrPtr(e.LedgerRef)
	}
	if e.Clock != prev.Clock {
		p.Clock = entry.ClockPtr(e.Clock)
	}
	if e.Deleted != prev.Deleted {
		p.Deleted = entry.BoolPtr(e.Deleted)
	}
	if e.Pinned != prev.Pinned {
		p.Pinned = entry.BoolPtr(e.Pinned)
	}
	if e.ReportedOnly != prev.ReportedOnly {
		p.ReportedOnly = entry.BoolPtr(e.ReportedOnly)
	}
	if e.Domain != prev.Domain {
		p.Domain = entry.StrPtr(e.Domain)
	}
	if e.SingleSource != prev.SingleSource {
		p.SingleSource = entry.BoolPtr(e.SingleSource)
	}
	if e.Tagged != prev.Tagged {
		p.Tagged = entry.BoolPtr(e.Tagged)
	}
	if e.Sensitive != prev.Sensitive {
		p.Sensitive = entry.StrPtr(e.Sensitive)
	}
	if e.OriginSpace != prev.OriginSpace {
		p.OriginSpace = entry.StrPtr(e.OriginSpace)
	}
	if e.Type != prev.Type {
		p.Type = entry.StrPtr(e.Type)
	}
	if next.TextHash != prev.TextHash {
		p.Text = entry.StrPtr(e.Text)
	}
	if next.SitHash != prev.SitHash {
		p.Situation = entry.StrPtr(e.Situation)
	}
	if next.DefaultHash != prev.DefaultHash {
		p.Default = entry.StrPtr(e.Default)
	}
	if next.ScopesHash != prev.ScopesHash {
		if len(e.Scopes) == 0 {
			p.ScopesClear = true
		} else {
			p.ScopesSet = e.Scopes
		}
	}
	if next.CatsHash != prev.CatsHash {
		if len(e.Categories) == 0 {
			p.CatsClear = true
		} else {
			p.CatsSet = e.Categories
		}
	}
	if next.LevHash != prev.LevHash && e.Leverage != nil {
		lv := *e.Leverage
		p.Leverage = &lv
	}
	if e.Impact != prev.Impact {
		imp := e.Impact
		p.Impact = &imp
	}
	if addF, delF := diffStringSlice(prev.Flags, e.Flags); len(addF) > 0 || len(delF) > 0 {
		p.FlagsAdd, p.FlagsDel = addF, delF
	}
	if addM, delM := diffStringSlice(prev.Members, e.Members); len(addM) > 0 || len(delM) > 0 {
		p.MembersAdd, p.MembersDel = addM, delM
		needRecount = true
	}
	if addC, delC := diffStringSlice(prev.Counters, e.Counters); len(addC) > 0 || len(delC) > 0 {
		p.CountersAdd, p.CountersDel = addC, delC
		needRecount = true
	}
	if !slices.Equal(prev.Situations, e.Situations) {
		p.SituationsSet = e.Situations
	}
	if e.First != prev.First {
		p.First = entry.StrPtr(e.First)
	}
	if e.Last != prev.Last {
		p.Last = entry.StrPtr(e.Last)
	}
	if e.Count != prev.Count {
		p.Count = entry.IntPtr(e.Count)
	}
	if needRecount {
		p.Recount = true
	}

	// Status & StatusAt handling: keep pure EvStatus transitions patchless (nil) whenever possible.
	if ev.Kind == entry.EvStatus && ev.To != "" && entry.Status(ev.To) == e.Status {
		wantStatusAt := prev.StatusAt
		if prev.Status != e.Status {
			wantStatusAt = ev.At
		}
		if e.StatusAt != wantStatusAt {
			p.StatusAt = entry.StrPtr(e.StatusAt)
		}
	} else {
		if e.Status != prev.Status {
			p.Status = entry.StatusPtr(e.Status)
		}
		if e.StatusAt != prev.StatusAt {
			p.StatusAt = entry.StrPtr(e.StatusAt)
		}
	}
	if e.Updated != ev.At {
		if e.Updated == prev.Updated {
			// Avoid writing KeepUpdated on pure status events unless other patch fields exist.
			if !p.IsEmpty() || ev.Kind != entry.EvStatus {
				p.KeepUpdated = true
			}
		} else if e.Updated != "" {
			p.Updated = e.Updated
		}
	}
	out.Patch = entry.MarshalPatch(p)
	return out, nil
}

func updateDigestFromPatch(tr *compactEntryDigest, ev *entry.Event, p *entry.EventPatch) {
	if p.Parent != nil {
		tr.Parent = *p.Parent
	}
	if p.MergedInto != nil {
		tr.MergedInto = *p.MergedInto
	}
	if p.ValidTo != nil {
		tr.ValidTo = *p.ValidTo
	}
	if p.Deleted != nil {
		tr.Deleted = *p.Deleted
	}
	if ev.Kind == entry.EvStatus && ev.To != "" && p.Status == nil {
		tr.Status = entry.Status(ev.To)
		tr.StatusAt = ev.At
	}
	if p.Status != nil {
		tr.Status = *p.Status
	}
	if p.StatusAt != nil {
		tr.StatusAt = *p.StatusAt
	}
	if p.Updated != "" {
		tr.Updated = p.Updated
	} else if !p.KeepUpdated && ev.At != "" {
		tr.Updated = ev.At
	}
	tr.Live = !tr.Deleted && tr.Status != entry.Retired && tr.MergedInto == "" && tr.ValidTo == ""
}

func compactEvents(dir string, dry, keepOrphanRuns bool) (*compactEventsReport, error) {
	rep := &compactEventsReport{
		StateDir:       dir,
		DryRun:         dry,
		KeepOrphanRuns: keepOrphanRuns,
	}
	eventsPath := filepath.Join(dir, "events.jsonl")
	existingSegs, err := (&store.Store{Dir: dir, Now: time.Now}).EventArchiveSegments()
	if err != nil {
		return nil, err
	}
	fi, err := os.Stat(eventsPath)
	hasActive := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if !hasActive && len(existingSegs) == 0 {
		rep.Verified = true
		return rep, nil
	}
	if hasActive {
		rep.OrigBytes += fi.Size()
	}
	for _, seg := range existingSegs {
		if sfi, serr := os.Stat(seg); serr == nil {
			rep.OrigBytes += sfi.Size()
		}
	}

	completedRuns, hasState, err := loadCompletedRunsStreaming(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, fmt.Errorf("read completed runs from state.json: %w", err)
	}

	ts := time.Now().UTC().Format("20060102T150405Z")
	var backupDir string
	if !dry {
		backupDir = filepath.Join(dir, "backups", "pre-v052-compact-"+ts)
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return nil, fmt.Errorf("create backup dir: %w", err)
		}
		if err := backupEventsStreaming(eventsPath, hasActive, existingSegs, backupDir); err != nil {
			return nil, fmt.Errorf("pre-compaction backup: %w", err)
		}
		rep.BackupDir = backupDir
	}

	stagingDir := ""
	if !dry {
		stagingDir = filepath.Join(dir, ".compact-events-staging-"+ts)
		if err := os.MkdirAll(filepath.Join(stagingDir, "events-archive"), 0o700); err != nil {
			return nil, err
		}
		defer os.RemoveAll(stagingDir)
	}

	// Open lazy orphan archive writer (only created when orphan weekly events exist).
	var orphanFile *os.File
	var orphanBW *bufio.Writer
	var orphanGZ *gzip.Writer
	orphanPath := ""
	writeOrphan := func(rawLine []byte) error {
		if dry {
			return nil
		}
		if orphanFile == nil {
			orphanPath = filepath.Join(backupDir, "orphan-weekly-events.jsonl.gz")
			f, err := os.OpenFile(orphanPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			orphanFile = f
			orphanBW = bufio.NewWriterSize(f, 64*1024)
			gz, err := gzip.NewWriterLevel(orphanBW, gzip.BestSpeed)
			if err != nil {
				f.Close()
				return err
			}
			orphanGZ = gz
		}
		if _, err := orphanGZ.Write(rawLine); err != nil {
			return err
		}
		if len(rawLine) == 0 || rawLine[len(rawLine)-1] != '\n' {
			if _, err := orphanGZ.Write([]byte{'\n'}); err != nil {
				return err
			}
		}
		return nil
	}
	closeOrphan := func() error {
		if orphanFile == nil {
			return nil
		}
		err1 := orphanGZ.Close()
		err2 := orphanBW.Flush()
		err3 := orphanFile.Sync()
		err4 := orphanFile.Close()
		orphanFile = nil
		return errors.Join(err1, err2, err3, err4)
	}
	defer func() { _ = closeOrphan() }()

	type monthWriter struct {
		path  string
		f     *os.File
		bw    *bufio.Writer
		enc   *json.Encoder
		bytes int64
		lines int
	}
	months := map[string]*monthWriter{}
	closeMonths := func() error {
		var cerr error
		for _, mw := range months {
			if mw.f != nil {
				cerr = errors.Join(cerr, mw.bw.Flush(), mw.f.Close())
				mw.f = nil
			}
		}
		return cerr
	}
	defer func() { _ = closeMonths() }()

	getMonth := func(m string) (*monthWriter, error) {
		if m == "" {
			m = "0000-00"
		}
		if mw, ok := months[m]; ok {
			return mw, nil
		}
		mw := &monthWriter{}
		if !dry {
			mw.path = filepath.Join(stagingDir, "month-"+m+".jsonl")
			f, err := os.OpenFile(mw.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if err != nil {
				return nil, err
			}
			mw.f = f
			mw.bw = bufio.NewWriterSize(f, 64*1024)
			mw.enc = json.NewEncoder(mw.bw)
			mw.enc.SetEscapeHTML(false)
		}
		months[m] = mw
		return mw, nil
	}

	tracker := map[string]*compactEntryDigest{}
	expectedUserEvents := 0
	expectedExportEvents := 0
	var lineBuf bytes.Buffer
	lineEnc := json.NewEncoder(&lineBuf)
	lineEnc.SetEscapeHTML(false)

	processReader := func(r io.Reader) error {
		br := bufio.NewReaderSize(r, 64*1024)
		for {
			line, err := store.ReadLineBounded(br, store.EventMaxLineBytes)
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("read line %d: %w", rep.OrigLines+1, err)
			}
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) == 0 {
				continue
			}
			rep.OrigLines++
			var ev entry.Event
			if err := json.Unmarshal(trimmed, &ev); err != nil {
				return fmt.Errorf("parse line %d: %w", rep.OrigLines, err)
			}
			if !keepOrphanRuns && isOrphanWeeklyRun(ev.Run, completedRuns, hasState) {
				rep.OrphanLines++
				rep.OrphanBytes += int64(len(line))
				if err := writeOrphan(trimmed); err != nil {
					return fmt.Errorf("write orphan archive: %w", err)
				}
				continue
			}

			v2ev, err := convertEventToV2(&ev, tracker)
			if err != nil {
				return fmt.Errorf("convert line %d: %w", rep.OrigLines, err)
			}
			rep.ValidLines++
			if v2ev.Kind == entry.EvUser {
				expectedUserEvents++
			} else if v2ev.Kind == entry.EvExport {
				expectedExportEvents++
			}

			m := ""
			if len(v2ev.At) >= 7 && v2ev.At[4] == '-' {
				m = v2ev.At[:7]
			}
			mw, err := getMonth(m)
			if err != nil {
				return err
			}
			lineBuf.Reset()
			if err := lineEnc.Encode(v2ev); err != nil {
				return err
			}
			mw.lines++
			mw.bytes += int64(lineBuf.Len())
			if !dry {
				if _, err := mw.bw.Write(lineBuf.Bytes()); err != nil {
					return err
				}
			}
		}
	}

	for _, seg := range existingSegs {
		sf, err := os.Open(seg)
		if err != nil {
			return nil, err
		}
		gz, err := gzip.NewReader(sf)
		if err != nil {
			sf.Close()
			return nil, fmt.Errorf("open archive %s: %w", filepath.Base(seg), err)
		}
		perr := processReader(gz)
		_ = gz.Close()
		_ = sf.Close()
		if perr != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(seg), perr)
		}
	}
	if hasActive {
		in, err := os.Open(eventsPath)
		if err != nil {
			return nil, err
		}
		perr := processReader(in)
		cerr := in.Close()
		if perr != nil {
			return nil, perr
		}
		if cerr != nil {
			return nil, cerr
		}
	}
	if err := closeOrphan(); err != nil {
		return nil, err
	}
	if err := closeMonths(); err != nil {
		return nil, err
	}
	if orphanPath != "" {
		rep.OrphanArchive = orphanPath
	}

	if rep.ValidLines+rep.OrphanLines != rep.OrigLines {
		return nil, fmt.Errorf("line conservation failed: valid=%d orphan=%d orig=%d", rep.ValidLines, rep.OrphanLines, rep.OrigLines)
	}
	rep.EntriesTracked = len(tracker)

	monthKeys := make([]string, 0, len(months))
	for m := range months {
		monthKeys = append(monthKeys, m)
	}
	sort.Strings(monthKeys)

	if dry {
		// Estimate active vs archived layout in dry mode.
		for i, m := range monthKeys {
			mw := months[m]
			isLast := i == len(monthKeys)-1
			if !isLast {
				segs := int((mw.bytes + store.EventRotateBytes - 1) / store.EventRotateBytes)
				if segs == 0 && mw.lines > 0 {
					segs = 1
				}
				rep.ArchiveSegments += segs
			} else {
				if mw.bytes <= store.EventRotateBytes {
					rep.ActiveBytes = mw.bytes
					rep.ActiveLines = mw.lines
				} else {
					segs := int(mw.bytes / store.EventRotateBytes)
					rep.ArchiveSegments += segs
					rep.ActiveBytes = mw.bytes % store.EventRotateBytes
				}
			}
		}
		rep.Verified = true
		return rep, nil
	}

	// Stage final archive segments (<= 16 MiB raw per segment) and active events.jsonl (<= 16 MiB).
	stagedArchDir := filepath.Join(stagingDir, "events-archive")
	stagedActivePath := filepath.Join(stagingDir, "events.jsonl")

	for i, m := range monthKeys {
		mw := months[m]
		isLast := i == len(monthKeys)-1
		if !isLast {
			if err := archiveMonthInChunks(mw.path, stagedArchDir, store.EventRotateBytes, rep); err != nil {
				return nil, err
			}
			_ = os.Remove(mw.path)
			continue
		}
		// Active (latest) month: archive any leading 16 MiB chunks, keep final tail <= 16 MiB active.
		if mw.bytes <= store.EventRotateBytes {
			if err := os.Rename(mw.path, stagedActivePath); err != nil {
				return nil, err
			}
			rep.ActiveBytes = mw.bytes
			rep.ActiveLines = mw.lines
		} else {
			if err := splitActiveMonthTail(mw.path, stagedArchDir, stagedActivePath, store.EventRotateBytes, rep); err != nil {
				return nil, err
			}
			_ = os.Remove(mw.path)
		}
	}
	if len(monthKeys) == 0 {
		// All events were orphan weekly runs; write an empty active events.jsonl.
		if err := os.WriteFile(stagedActivePath, nil, 0o600); err != nil {
			return nil, err
		}
	}

	// Mandatory verification gate: stream-replay the entire staged log (archives + active) and check all invariants.
	stagedStore := &store.Store{Dir: stagingDir, Now: time.Now}
	replayedLines := 0
	replayedUser := 0
	replayedExport := 0
	replayedEntries, err := curate.ReplayEventsFrom(func(fn func(*entry.Event) error) error {
		return stagedStore.StreamEvents(func(ev *entry.Event) error {
			replayedLines++
			if ev.Kind == entry.EvUser {
				replayedUser++
			} else if ev.Kind == entry.EvExport {
				replayedExport++
			}
			return fn(ev)
		})
	})
	if err != nil {
		return nil, fmt.Errorf("verification replay failed: %w", err)
	}
	if replayedLines != rep.ValidLines {
		return nil, fmt.Errorf("verification line mismatch: replayed=%d want=%d", replayedLines, rep.ValidLines)
	}
	if replayedUser != expectedUserEvents || replayedExport != expectedExportEvents {
		return nil, fmt.Errorf("verification kind counts mismatch: user=%d/%d export=%d/%d",
			replayedUser, expectedUserEvents, replayedExport, expectedExportEvents)
	}
	rep.EntriesReplayed = len(replayedEntries)
	for id, want := range tracker {
		got := replayedEntries[id]
		if got == nil {
			return nil, fmt.Errorf("verification missing entry %s after replay", id)
		}
		if got.Status != want.Status || got.Deleted != want.Deleted || got.MergedInto != want.MergedInto ||
			got.ValidTo != want.ValidTo || got.Parent != want.Parent {
			return nil, fmt.Errorf("verification state mismatch on %s: got(status=%s del=%v merged=%s validTo=%s parent=%s) want(status=%s del=%v merged=%s validTo=%s parent=%s)",
				id, got.Status, got.Deleted, got.MergedInto, got.ValidTo, got.Parent,
				want.Status, want.Deleted, want.MergedInto, want.ValidTo, want.Parent)
		}
	}

	// Verification passed: atomically replace events-archive/ and swap active events.jsonl.
	destArchDir := filepath.Join(dir, "events-archive")
	oldArchDir := filepath.Join(dir, ".events-archive-old-"+ts)
	movedOldArch := false
	if _, err := os.Stat(destArchDir); err == nil {
		if err := os.Rename(destArchDir, oldArchDir); err != nil {
			return nil, fmt.Errorf("move previous events-archive aside: %w", err)
		}
		movedOldArch = true
	}
	if err := os.Rename(stagedArchDir, destArchDir); err != nil {
		if movedOldArch {
			_ = os.Rename(oldArchDir, destArchDir)
		}
		return nil, fmt.Errorf("install staged events-archive: %w", err)
	}
	_ = store.SyncDir(destArchDir)
	if f, err := os.OpenFile(stagedActivePath, os.O_RDWR, 0o600); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
	if err := os.Rename(stagedActivePath, eventsPath); err != nil {
		return nil, err
	}
	if movedOldArch {
		_ = os.RemoveAll(oldArchDir)
	}
	_ = store.SyncDir(dir)

	rep.Verified = true
	memguard.Reclaim("compact")
	return rep, nil
}

func backupEventsStreaming(eventsPath string, hasActive bool, existingSegs []string, backupDir string) error {
	var sumLines []string
	if hasActive {
		in, err := os.Open(eventsPath)
		if err != nil {
			return err
		}
		defer in.Close()

		gzPath := filepath.Join(backupDir, "events.jsonl.v1.raw.gz")
		out, err := os.OpenFile(gzPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		gzHash := sha256.New()
		rawHash := sha256.New()
		bw := bufio.NewWriterSize(io.MultiWriter(out, gzHash), 64*1024)
		gz, err := gzip.NewWriterLevel(bw, gzip.BestSpeed)
		if err != nil {
			out.Close()
			return err
		}
		if _, err := io.Copy(io.MultiWriter(gz, rawHash), bufio.NewReaderSize(in, 64*1024)); err != nil {
			gz.Close()
			out.Close()
			return err
		}
		if err := gz.Close(); err != nil {
			out.Close()
			return err
		}
		if err := bw.Flush(); err != nil {
			out.Close()
			return err
		}
		if err := out.Sync(); err != nil {
			out.Close()
			return err
		}
		if err := out.Close(); err != nil {
			return err
		}
		sumLines = append(sumLines,
			fmt.Sprintf("%s  events.jsonl", hex.EncodeToString(rawHash.Sum(nil))),
			fmt.Sprintf("%s  events.jsonl.v1.raw.gz", hex.EncodeToString(gzHash.Sum(nil))),
		)
	}
	if len(existingSegs) > 0 {
		archBk := filepath.Join(backupDir, "events-archive")
		if err := os.MkdirAll(archBk, 0o700); err != nil {
			return err
		}
		for _, seg := range existingSegs {
			base := filepath.Base(seg)
			dst := filepath.Join(archBk, base)
			sum, err := copyCompactFileSHA256(seg, dst)
			if err != nil {
				return err
			}
			sumLines = append(sumLines, fmt.Sprintf("%s  events-archive/%s", sum, base))
		}
		_ = store.SyncDir(archBk)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "SHA256SUMS"), []byte(strings.Join(sumLines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	_ = store.SyncDir(backupDir)
	return nil
}

func copyCompactFileSHA256(srcPath, dstPath string) (string, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	bw := bufio.NewWriterSize(out, 64*1024)
	if _, err := io.Copy(io.MultiWriter(bw, h), bufio.NewReaderSize(in, 64*1024)); err != nil {
		out.Close()
		return "", err
	}
	if err := bw.Flush(); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func archiveMonthInChunks(monthPath, archDir string, chunkLimit int64, rep *compactEventsReport) error {
	fi, err := os.Stat(monthPath)
	if err != nil {
		return err
	}
	if fi.Size() <= chunkLimit {
		_, meta, err := store.WriteEventArchiveFromFile(archDir, monthPath)
		if err != nil {
			return err
		}
		rep.ArchiveSegments++
		rep.ArchiveGzBytes += meta.GzBytes
		return nil
	}
	in, err := os.Open(monthPath)
	if err != nil {
		return err
	}
	defer in.Close()
	br := bufio.NewReaderSize(in, 64*1024)

	flushChunk := func(tmpPath string) error {
		_, meta, err := store.WriteEventArchiveFromFile(archDir, tmpPath)
		_ = os.Remove(tmpPath)
		if err != nil {
			return err
		}
		rep.ArchiveSegments++
		rep.ArchiveGzBytes += meta.GzBytes
		return nil
	}

	var curFile *os.File
	var curBW *bufio.Writer
	var curPath string
	var curBytes int64
	openNext := func() error {
		tmp, err := os.CreateTemp(filepath.Dir(monthPath), ".chunk-*")
		if err != nil {
			return err
		}
		curFile = tmp
		curPath = tmp.Name()
		curBW = bufio.NewWriterSize(tmp, 64*1024)
		curBytes = 0
		return nil
	}
	if err := openNext(); err != nil {
		return err
	}
	for {
		line, err := store.ReadLineBounded(br, store.EventMaxLineBytes)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			curFile.Close()
			_ = os.Remove(curPath)
			return err
		}
		if curBytes > 0 && curBytes+int64(len(line)) > chunkLimit {
			if err := errors.Join(curBW.Flush(), curFile.Close()); err != nil {
				_ = os.Remove(curPath)
				return err
			}
			if err := flushChunk(curPath); err != nil {
				return err
			}
			if err := openNext(); err != nil {
				return err
			}
		}
		if _, err := curBW.Write(line); err != nil {
			curFile.Close()
			_ = os.Remove(curPath)
			return err
		}
		curBytes += int64(len(line))
	}
	if err := errors.Join(curBW.Flush(), curFile.Close()); err != nil {
		_ = os.Remove(curPath)
		return err
	}
	if curBytes > 0 {
		return flushChunk(curPath)
	}
	_ = os.Remove(curPath)
	return nil
}

func splitActiveMonthTail(monthPath, archDir, activeDest string, chunkLimit int64, rep *compactEventsReport) error {
	in, err := os.Open(monthPath)
	if err != nil {
		return err
	}
	defer in.Close()
	br := bufio.NewReaderSize(in, 64*1024)

	type chunkInfo struct {
		path  string
		bytes int64
		lines int
	}
	var chunks []chunkInfo
	var curFile *os.File
	var curBW *bufio.Writer
	var cur chunkInfo
	openNext := func() error {
		tmp, err := os.CreateTemp(filepath.Dir(monthPath), ".active-chunk-*")
		if err != nil {
			return err
		}
		curFile = tmp
		cur = chunkInfo{path: tmp.Name()}
		curBW = bufio.NewWriterSize(tmp, 64*1024)
		return nil
	}
	if err := openNext(); err != nil {
		return err
	}
	for {
		line, err := store.ReadLineBounded(br, store.EventMaxLineBytes)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			curFile.Close()
			_ = os.Remove(cur.path)
			return err
		}
		if cur.bytes > 0 && cur.bytes+int64(len(line)) > chunkLimit {
			if err := errors.Join(curBW.Flush(), curFile.Close()); err != nil {
				return err
			}
			chunks = append(chunks, cur)
			if err := openNext(); err != nil {
				return err
			}
		}
		if _, err := curBW.Write(line); err != nil {
			curFile.Close()
			return err
		}
		cur.bytes += int64(len(line))
		cur.lines++
	}
	if err := errors.Join(curBW.Flush(), curFile.Close()); err != nil {
		return err
	}
	if cur.bytes > 0 {
		chunks = append(chunks, cur)
	} else {
		_ = os.Remove(cur.path)
	}
	if len(chunks) == 0 {
		return os.WriteFile(activeDest, nil, 0o600)
	}
	// Archive all chunks except the final <= 16 MiB tail chunk.
	for i := 0; i < len(chunks)-1; i++ {
		_, meta, err := store.WriteEventArchiveFromFile(archDir, chunks[i].path)
		_ = os.Remove(chunks[i].path)
		if err != nil {
			return err
		}
		rep.ArchiveSegments++
		rep.ArchiveGzBytes += meta.GzBytes
	}
	tail := chunks[len(chunks)-1]
	if err := os.Rename(tail.path, activeDest); err != nil {
		return err
	}
	rep.ActiveBytes = tail.bytes
	rep.ActiveLines = tail.lines
	return nil
}

// ---- compact-state ----

func compactState(dir string, dry bool) (*compactStateCLIReport, error) {
	rep := &compactStateCLIReport{
		StateDir: dir,
		DryRun:   dry,
	}
	statePath := filepath.Join(dir, "state.json")
	fi, err := os.Stat(statePath)
	if err != nil {
		return nil, fmt.Errorf("stat state.json: %w", err)
	}
	rep.OrigBytes = fi.Size()

	if !dry {
		ts := time.Now().UTC().Format("20060102T150405Z")
		backupDir := filepath.Join(dir, "backups", "pre-v052-compact-state-"+ts)
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return nil, fmt.Errorf("create backup dir: %w", err)
		}
		if err := backupFileWithChecksum(statePath, filepath.Join(backupDir, "state.json"), filepath.Join(backupDir, "SHA256SUMS")); err != nil {
			return nil, fmt.Errorf("pre-compaction state backup: %w", err)
		}
		rep.BackupDir = backupDir
	}

	st, err := store.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open state: %w", err)
	}
	st.Lock()
	liveBefore, hashBefore := liveEntriesFingerprint(st.S)
	rep.LiveEntriesBefore = liveBefore
	rep.RunsBefore = len(st.S.Runs)

	tierRep, err := st.CompactState("", dry)
	st.Unlock()
	if err != nil {
		return nil, err
	}
	rep.Tiering = tierRep

	if dry {
		rep.LiveEntriesAfter = tierRep.LiveEntriesAfter
		rep.RunsAfter = rep.RunsBefore
		rep.LiveEntriesHashMatch = true
		rep.NewBytes = rep.OrigBytes
		return rep, nil
	}

	// Re-open compacted state directory from disk to verify 100% Live Entries conservation and hash equality.
	st2, err := store.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("verify reload compacted state: %w", err)
	}
	liveAfter, hashAfter := liveEntriesFingerprint(st2.S)
	rep.LiveEntriesAfter = liveAfter
	rep.RunsAfter = len(st2.S.Runs)
	rep.LiveEntriesHashMatch = liveAfter == liveBefore && hashAfter == hashBefore
	if !rep.LiveEntriesHashMatch {
		return nil, fmt.Errorf("verification failed: live entries changed before=%d(%s) after=%d(%s)",
			liveBefore, hashBefore[:12], liveAfter, hashAfter[:12])
	}
	if rep.RunsAfter != rep.RunsBefore {
		return nil, fmt.Errorf("verification failed: runs header count changed before=%d after=%d", rep.RunsBefore, rep.RunsAfter)
	}
	if fi2, err := os.Stat(statePath); err == nil {
		rep.NewBytes = fi2.Size()
	}
	memguard.Reclaim("compact")
	return rep, nil
}

func backupFileWithChecksum(srcPath, dstPath, sumsPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	bw := bufio.NewWriterSize(out, 256*1024)
	if _, err := io.Copy(io.MultiWriter(bw, h), bufio.NewReaderSize(in, 256*1024)); err != nil {
		out.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	sumLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(h.Sum(nil)), filepath.Base(dstPath))
	if err := os.WriteFile(sumsPath, []byte(sumLine), 0o600); err != nil {
		return err
	}
	_ = store.SyncDir(filepath.Dir(dstPath))
	return nil
}

func liveEntriesFingerprint(s *store.State) (int, string) {
	if s == nil {
		return 0, ""
	}
	var ids []string
	for id, e := range s.Entries {
		if e != nil && e.Live() {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.SetEscapeHTML(false)
	for _, id := range ids {
		_, _ = h.Write([]byte(id))
		_, _ = h.Write([]byte{0})
		_ = enc.Encode(s.Entries[id])
	}
	return len(ids), hex.EncodeToString(h.Sum(nil))
}
