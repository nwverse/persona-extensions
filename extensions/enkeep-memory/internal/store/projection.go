package store

import (
	"maps"
	"slices"
	"time"
	"unique"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
)

func internStr(s string) string {
	if s == "" {
		return ""
	}
	return unique.Make(s).Value()
}

// InternStrings deduplicates high-repetition read-only strings across s using Go 1.25 unique.Make
// so resident heap stays compact without changing any string values.
func (s *State) InternStrings() {
	if s == nil {
		return
	}
	for i := range s.ActiveDays {
		s.ActiveDays[i] = internStr(s.ActiveDays[i])
	}
	for _, e := range s.Entries {
		if e == nil {
			continue
		}
		e.Facet = entry.Facet(internStr(string(e.Facet)))
		e.Grain = entry.Grain(internStr(string(e.Grain)))
		e.Status = entry.Status(internStr(string(e.Status)))
		e.Origin = entry.Origin(internStr(string(e.Origin)))
		e.OriginVersion = internStr(e.OriginVersion)
		e.Type = internStr(e.Type)
		e.Domain = internStr(e.Domain)
		e.Person = internStr(e.Person)
		e.Part = internStr(e.Part)
		e.Sensitive = internStr(e.Sensitive)
		e.OriginSpace = internStr(e.OriginSpace)
		e.MemoryClass = entry.MemoryClass(internStr(string(e.MemoryClass)))
		e.Clock = entry.ClockKind(internStr(string(e.Clock)))
		e.TrustLevel = internStr(e.TrustLevel)
		e.Impact.Moment = internStr(e.Impact.Moment)
		for i := range e.Evidence {
			ev := &e.Evidence[i]
			ev.Source = internStr(ev.Source)
			ev.Ref = internStr(ev.Ref)
			ev.Day = internStr(ev.Day)
			ev.Speaker = internStr(ev.Speaker)
			ev.Who = internStr(ev.Who)
			ev.Role = internStr(ev.Role)
			ev.SessionClass = entry.SessionClass(internStr(string(ev.SessionClass)))
			ev.Authority = entry.SpeakerAuthority(internStr(string(ev.Authority)))
			ev.Workspace = internStr(ev.Workspace)
			ev.Space = internStr(ev.Space)
		}
		for i := range e.Scopes {
			e.Scopes[i].Kind = internStr(e.Scopes[i].Kind)
			e.Scopes[i].Name = internStr(e.Scopes[i].Name)
		}
		for i := range e.Categories {
			e.Categories[i].Name = internStr(e.Categories[i].Name)
			e.Categories[i].By = internStr(e.Categories[i].By)
		}
		for i := range e.Flags {
			e.Flags[i] = internStr(e.Flags[i])
		}
		for i := range e.ActiveDays {
			e.ActiveDays[i] = internStr(e.ActiveDays[i])
		}
		for i := range e.Kinds {
			e.Kinds[i] = internStr(e.Kinds[i])
		}
	}
	for _, d := range s.Digests {
		if d == nil {
			continue
		}
		d.Chat = internStr(d.Chat)
		d.Day = internStr(d.Day)
		for i := range d.Points {
			for j := range d.Points[i].Evidence {
				ev := &d.Points[i].Evidence[j]
				ev.Chat = internStr(ev.Chat)
				ev.Day = internStr(ev.Day)
				ev.Speaker = internStr(ev.Speaker)
				ev.Role = internStr(ev.Role)
			}
		}
	}
	for _, it := range s.Items {
		if it == nil {
			continue
		}
		it.Class = internStr(it.Class)
		it.Status = internStr(it.Status)
		it.Confidence = internStr(it.Confidence)
		it.Prompt = internStr(it.Prompt)
		it.Ruleset = internStr(it.Ruleset)
		for i := range it.Evidence {
			ev := &it.Evidence[i]
			ev.Chat = internStr(ev.Chat)
			ev.Day = internStr(ev.Day)
			ev.Speaker = internStr(ev.Speaker)
			ev.Role = internStr(ev.Role)
		}
	}
}

// PublishedGen returns the current Copy-on-Write snapshot generation (0 before the first ReadProjection).
// Call with the store's lock held.
func (s *Store) PublishedGen() uint64 {
	if s == nil {
		return 0
	}
	return s.publishedGen
}

// ReadProjection advances the Copy-on-Write generation and builds a lightweight read-only State projection
// sharing all *entry.Entry pointers without JSON marshaling or duplicating cold fields.
// Call with the store's lock held.
func (s *Store) ReadProjection(now time.Time) *State {
	s.publishedGen++
	return s.S.ReadProjection(now)
}

// MutateEntry returns a writable *entry.Entry for id under the Copy-on-Write contract:
// if a snapshot has been published and the entry belongs to a published generation (e.Gen() <= publishedGen),
// the entry is deep-cloned in memory, tagged with publishedGen+1, and installed into s.S.Entries[id] before returning.
// Subsequent mutations to the same entry before the next Publish reuse the writable copy with zero extra allocation.
// Call with the store's lock held.
func (s *Store) MutateEntry(id string) *entry.Entry {
	if s == nil || s.S == nil {
		return nil
	}
	e := s.S.Entries[id]
	if e == nil {
		return nil
	}
	if s.publishedGen == 0 || e.Gen() > s.publishedGen {
		return e
	}
	cp := e.Clone()
	cp.SetGen(s.publishedGen + 1)
	s.S.Entries[id] = cp
	return cp
}

// PutNewEntry inserts a newly constructed Entry into s.S.Entries, marking it writable in the current generation.
// Call with the store's lock held.
func (s *Store) PutNewEntry(e *entry.Entry) {
	if s == nil || s.S == nil || e == nil || e.ID == "" {
		return
	}
	if s.publishedGen > 0 {
		e.SetGen(s.publishedGen + 1)
	}
	s.S.Entries[e.ID] = e
}

// CloneExits returns a deep copy of ex so exit compilation can update Exits without mutating a shared pointer.
func CloneExits(ex *entry.Exits) *entry.Exits {
	if ex == nil {
		return &entry.Exits{Files: map[string]*entry.ExitFile{}}
	}
	cp := &entry.Exits{
		Files:    make(map[string]*entry.ExitFile, len(ex.Files)),
		Adopted:  maps.Clone(ex.Adopted),
		Waiting:  maps.Clone(ex.Waiting),
		Warnings: slices.Clone(ex.Warnings),
	}
	for k, f := range ex.Files {
		if f != nil {
			fc := *f
			cp.Files[k] = &fc
		}
	}
	if len(ex.Projects) > 0 {
		cp.Projects = make([]entry.KBProject, len(ex.Projects))
		for i, p := range ex.Projects {
			p.Aliases = slices.Clone(p.Aliases)
			cp.Projects[i] = p
		}
	}
	return cp
}

// ReadProjection returns a lightweight read-only snapshot projection of s:
//   - Entries shares immutable *entry.Entry pointers via a shallow map copy (protected by Store.MutateEntry CoW);
//   - Cold historical domains (Done, Digests, Rejections, Digs, LegacyMemory, Admitted, Triage, Cursors, FastSeen)
//     are omitted (empty/nil);
//   - Remaining UI/tool metadata is cloned in pure memory without JSON serialization.
//
// Call with the store's lock held.
func (s *State) ReadProjection(now time.Time) *State {
	out := &State{
		Version:         s.Version,
		Installed:       s.Installed,
		SeedsHash:       s.SeedsHash,
		NextPattern:     s.NextPattern,
		NextTrait:       s.NextTrait,
		NextProp:        s.NextProp,
		NextApplied:     s.NextApplied,
		RulesMerged:     s.RulesMerged,
		Reruns:          slices.Clone(s.Reruns),
		RerunQueue:      slices.Clone(s.RerunQueue),
		ForceReruns:     slices.Clone(s.ForceReruns),
		SeedImports:     cloneSeedImports(s.SeedImports),
		Entries:         maps.Clone(s.Entries),
		Tombstones:      slices.Clone(s.Tombstones),
		ActiveDays:      slices.Clone(s.ActiveDays),
		Switches:        maps.Clone(s.Switches),
		DirtyRecordings: maps.Clone(s.DirtyRecordings),
		Readings:        slices.Clone(s.Readings),
		Exits:           CloneExits(s.Exits),
	}
	if s.SourceClean != nil {
		sc := *s.SourceClean
		sc.Removed = maps.Clone(sc.Removed)
		out.SourceClean = &sc
	}
	if s.RerunBase != nil {
		rb := *s.RerunBase
		rb.Usable = slices.Clone(rb.Usable)
		out.RerunBase = &rb
	}
	if s.Backfill != nil {
		bf := *s.Backfill
		out.Backfill = &bf
	}
	if s.ModelPause != nil {
		mp := *s.ModelPause
		out.ModelPause = &mp
	}
	if s.Onboarding != nil {
		ob := *s.Onboarding
		ob.Musts = slices.Clone(ob.Musts)
		ob.Focus = slices.Clone(ob.Focus)
		out.Onboarding = &ob
	}
	if len(s.Types) > 0 {
		out.Types = make(map[entry.Facet][]entry.TypeDef, len(s.Types))
		for f, defs := range s.Types {
			out.Types[f] = slices.Clone(defs)
		}
	}
	if len(s.Contacts) > 0 {
		out.Contacts = make(map[string]*entry.Contact, len(s.Contacts))
		for k, ct := range s.Contacts {
			if ct != nil {
				cc := *ct
				cc.Ties = maps.Clone(ct.Ties)
				cc.Aliases = slices.Clone(ct.Aliases)
				out.Contacts[k] = &cc
			}
		}
	}
	if len(s.PersonMerges) > 0 {
		out.PersonMerges = make([]entry.PersonMerge, len(s.PersonMerges))
		for i, pm := range s.PersonMerges {
			pm.Persons = slices.Clone(pm.Persons)
			out.PersonMerges[i] = pm
		}
	}
	if len(s.Rhythm) > 0 {
		out.Rhythm = make(map[string]*people.Rhythm, len(s.Rhythm))
		for k, r := range s.Rhythm {
			if r != nil {
				rc := *r
				rc.TheirGaps = slices.Clone(r.TheirGaps)
				rc.UserGaps = slices.Clone(r.UserGaps)
				out.Rhythm[k] = &rc
			}
		}
	}
	if len(s.Sources) > 0 {
		out.Sources = make(map[string]*entry.SourceStatus, len(s.Sources))
		for k, src := range s.Sources {
			if src != nil {
				sc := *src
				out.Sources[k] = &sc
			}
		}
	}
	if len(s.Corrections) > 0 {
		out.Corrections = make([]entry.Correction, len(s.Corrections))
		for i, corr := range s.Corrections {
			corr.Verdicts = slices.Clone(corr.Verdicts)
			out.Corrections[i] = corr
		}
	}
	if len(s.SpeakerChecks) > 0 {
		out.SpeakerChecks = make([]entry.SpeakerCheck, len(s.SpeakerChecks))
		for i, chk := range s.SpeakerChecks {
			if chk.Verdict != nil {
				vc := *chk.Verdict
				chk.Verdict = &vc
			}
			out.SpeakerChecks[i] = chk
		}
	}
	if len(s.SeenSessions) > 0 {
		out.SeenSessions = make(map[string]*SeenSession, len(s.SeenSessions))
		for k, ss := range s.SeenSessions {
			if ss != nil {
				sc := *ss
				out.SeenSessions[k] = &sc
			}
		}
	}
	if len(s.SessionHistory) > 0 {
		out.SessionHistory = make(map[string]*HistoryRead, len(s.SessionHistory))
		for k, hr := range s.SessionHistory {
			if hr != nil {
				hc := *hr
				hc.Gaps = slices.Clone(hr.Gaps)
				out.SessionHistory[k] = &hc
			}
		}
	}
	if len(s.Proposals) > 0 {
		out.Proposals = make([]*Proposal, len(s.Proposals))
		for i, p := range s.Proposals {
			if p != nil {
				pc := *p
				pc.Change = slices.Clone(p.Change)
				pc.Items = slices.Clone(p.Items)
				pc.Evidence = slices.Clone(p.Evidence)
				out.Proposals[i] = &pc
			}
		}
	}
	if len(s.Applied) > 0 {
		out.Applied = make([]*Applied, len(s.Applied))
		for i, ap := range s.Applied {
			if ap != nil {
				ac := *ap
				ac.Before = slices.Clone(ap.Before)
				ac.After = slices.Clone(ap.After)
				ac.Update = slices.Clone(ap.Update)
				ac.Free = slices.Clone(ap.Free)
				out.Applied[i] = &ac
			}
		}
	}
	if len(s.Runs) > 0 {
		out.Runs = make([]*Run, len(s.Runs))
		inlineFrom := max(0, len(s.Runs)-HotRunReportsKeep)
		for i, r := range s.Runs {
			if r != nil {
				rc := *r
				rc.Counts = maps.Clone(r.Counts)
				rc.Notes = slices.Clone(r.Notes)
				rc.Refusals = slices.Clone(r.Refusals)
				if i < inlineFrom {
					rc.Report = ""
				}
				out.Runs[i] = &rc
			}
		}
	}
	if len(s.Usage) > 0 {
		out.Usage = make([]*Usage, len(s.Usage))
		for i, u := range s.Usage {
			if u != nil {
				uc := *u
				out.Usage[i] = &uc
			}
		}
	}
	if len(s.Funnel) > 0 {
		out.Funnel = make(map[string]Funnel, len(s.Funnel))
		for day, f := range s.Funnel {
			out.Funnel[day] = Funnel{
				Chats:      maps.Clone(f.Chats),
				Tokens:     maps.Clone(f.Tokens),
				Admitted:   f.Admitted,
				Sources:    maps.Clone(f.Sources),
				Tiers:      maps.Clone(f.Tiers),
				TierTokens: maps.Clone(f.TierTokens),
			}
		}
	}
	if len(s.Samples) > 0 {
		out.Samples = make(map[string][]string, len(s.Samples))
		for k, v := range s.Samples {
			out.Samples[k] = slices.Clone(v)
		}
	}
	if len(s.Items) > 0 {
		out.Items = make(map[string]*Item, len(s.Items))
		for k, it := range s.Items {
			if it != nil {
				ic := *it
				ic.Evidence = slices.Clone(it.Evidence)
				ic.Flags = slices.Clone(it.Flags)
				ic.Days = slices.Clone(it.Days)
				ic.Weeks = slices.Clone(it.Weeks)
				out.Items[k] = &ic
			}
		}
	}
	if s.Graph != nil {
		out.Graph = cloneGraph(s.Graph)
	}
	if len(s.Judgements) > 0 {
		out.Judgements = make(map[string]*Judgement, len(s.Judgements))
		for k, j := range s.Judgements {
			if j != nil {
				jc := *j
				jc.Evidence = slices.Clone(j.Evidence)
				jc.Flags = slices.Clone(j.Flags)
				out.Judgements[k] = &jc
			}
		}
	}
	if len(s.Rules) > 0 {
		out.Rules = make(map[string]*Rule, len(s.Rules))
		for k, r := range s.Rules {
			if r != nil {
				rc := *r
				rc.Evidence = slices.Clone(r.Evidence)
				rc.Days = slices.Clone(r.Days)
				rc.Flags = slices.Clone(r.Flags)
				out.Rules[k] = &rc
			}
		}
	}
	if len(s.Patterns) > 0 {
		out.Patterns = make(map[string]*Pattern, len(s.Patterns))
		for k, p := range s.Patterns {
			if p != nil {
				pc := *p
				pc.Members = slices.Clone(p.Members)
				pc.Days = slices.Clone(p.Days)
				pc.Weeks = slices.Clone(p.Weeks)
				pc.Chats = slices.Clone(p.Chats)
				pc.Counters = slices.Clone(p.Counters)
				pc.Prior = slices.Clone(p.Prior)
				out.Patterns[k] = &pc
			}
		}
	}
	if len(s.Traits) > 0 {
		out.Traits = make(map[string]*Trait, len(s.Traits))
		for k, tr := range s.Traits {
			if tr != nil {
				tc := *tr
				tc.Patterns = slices.Clone(tr.Patterns)
				tc.Open = slices.Clone(tr.Open)
				out.Traits[k] = &tc
			}
		}
	}
	out.init(now)
	return out
}

func cloneSeedImports(in []SeedImport) []SeedImport {
	if len(in) == 0 {
		return nil
	}
	out := make([]SeedImport, len(in))
	for i, si := range in {
		si.Skipped = maps.Clone(si.Skipped)
		out[i] = si
	}
	return out
}

func cloneGraph(g *Graph) *Graph {
	if g == nil {
		return &Graph{Nodes: map[string]*Node{}, Assertions: map[string]*Assertion{}}
	}
	out := &Graph{
		Nodes:      make(map[string]*Node, len(g.Nodes)),
		Assertions: make(map[string]*Assertion, len(g.Assertions)),
		NextNode:   g.NextNode,
	}
	for k, n := range g.Nodes {
		if n != nil {
			nc := *n
			nc.Refs = slices.Clone(n.Refs)
			nc.Attrs = maps.Clone(n.Attrs)
			if len(n.Aliases) > 0 {
				nc.Aliases = make([]Alias, len(n.Aliases))
				for i, al := range n.Aliases {
					if al.Evidence != nil {
						ec := *al.Evidence
						al.Evidence = &ec
					}
					nc.Aliases[i] = al
				}
			}
			out.Nodes[k] = &nc
		}
	}
	for k, a := range g.Assertions {
		if a != nil {
			ac := *a
			ac.Attrs = maps.Clone(a.Attrs)
			ac.Evidence = slices.Clone(a.Evidence)
			ac.Flags = slices.Clone(a.Flags)
			out.Assertions[k] = &ac
		}
	}
	if len(g.Merges) > 0 {
		out.Merges = make([]*MergeRec, len(g.Merges))
		for i, m := range g.Merges {
			if m != nil {
				mc := *m
				out.Merges[i] = &mc
			}
		}
	}
	return out
}
