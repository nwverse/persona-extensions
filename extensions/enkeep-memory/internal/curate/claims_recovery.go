package curate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ClaimsRecoveryReport summarizes a startup rollback recovery scan of the
// event log for entries whose Entry.Claims field was stripped by an older
// binary rewriting state.json.
type ClaimsRecoveryReport struct {
	Scanned          int `json:"scanned"`
	MissingClaims    int `json:"missing_claims"`
	EventsRead       int `json:"events_read"`
	Rebuilt          int `json:"rebuilt"`
	Refrozen         int `json:"refrozen"`
	Refused          int `json:"refused"`
	ArchiveTruncated int `json:"archive_truncated"`
}

type claimsRecoveryTrack struct {
	sawClaims       bool
	hasBaseline     bool
	baselineMissing bool
	claims          *entry.Claims
	ev              []entry.Evidence
}

// NeedsClaimsRollbackRecovery reports whether st should scan the event log at
// startup for rollback-stripped Claims. Because store.Save serializes all hot
// entries through the same binary, an older binary rewriting state.json strips
// Claims from every hot entry; once at least one hot entry carries Claims,
// normal steady-state startups skip event-archive scanning with zero disk I/O.
func NeedsClaimsRollbackRecovery(s *store.State) bool {
	if s == nil || len(s.Entries) == 0 {
		return false
	}
	for _, e := range s.Entries {
		if e != nil && e.Claims != nil {
			return false
		}
	}
	return true
}

// RecoverClaimsFromEvents inspects archived and active event logs when any
// entry in st.S.Entries lacks Claims. Entries that never recorded claims in
// the event log are left untouched (Claims=nil). Entries whose events carry
// claims records (full Entry.Claims or cl_obs/cl_forget/cl_set patches) are
// rebuilt by replaying from their latest baseline and verified via
// ReadableFor(e.Evidence). When the baseline was pruned by archive rotation
// or an older binary modified evidence rows (causing seen_mismatch), recovery
// falls back to entry.LegacyClaims (refrozen) or leaves Claims=nil (refused
// when legacy dates are outside the key domain).
//
// Call with st.Lock() held. The caller persists st.Save() when Rebuilt > 0 or
// Refrozen > 0.
func RecoverClaimsFromEvents(st *store.Store) (ClaimsRecoveryReport, error) {
	var rep ClaimsRecoveryReport
	if st == nil || st.S == nil || st.Dir == "" || len(st.S.Entries) == 0 {
		return rep, nil
	}
	missing := map[string]bool{}
	for id, e := range st.S.Entries {
		rep.Scanned++
		if e != nil && e.Claims == nil {
			missing[id] = true
		}
	}
	rep.MissingClaims = len(missing)
	if len(missing) == 0 {
		return rep, nil
	}

	// Fast exit when neither active events.jsonl nor archived event segments exist.
	segs, err := st.EventArchiveSegments()
	if err != nil {
		return rep, err
	}
	_, statErr := os.Stat(filepath.Join(st.Dir, "events.jsonl"))
	if len(segs) == 0 && os.IsNotExist(statErr) {
		return rep, nil
	}

	tracks := map[string]*claimsRecoveryTrack{}
	trackOf := func(id string) *claimsRecoveryTrack {
		tr := tracks[id]
		if tr == nil {
			tr = &claimsRecoveryTrack{}
			tracks[id] = tr
		}
		return tr
	}

	err = st.StreamEvents(func(ev *entry.Event) error {
		rep.EventsRead++
		if ev == nil || ev.Kind == entry.EvExport {
			return nil
		}
		if ev.V < entry.EventVersionV2 {
			if len(ev.Data) == 0 || !missing[ev.Entry] {
				return nil
			}
			var e entry.Entry
			if json.Unmarshal(ev.Data, &e) != nil || e.ID == "" || !missing[e.ID] {
				return nil
			}
			tr := trackOf(e.ID)
			tr.ev = slices.Clone(e.Evidence)
			if e.Claims != nil {
				tr.sawClaims = true
				tr.hasBaseline = true
				tr.baselineMissing = false
				tr.claims = e.Claims.Clone()
			}
			return nil
		}

		if len(ev.Patch) == 0 {
			return nil
		}
		// Quick skip: if ev.Entry is non-empty and not in missing, ignore without decoding Patch.
		if ev.Entry != "" && !missing[ev.Entry] {
			return nil
		}
		var p entry.EventPatch
		if json.Unmarshal(ev.Patch, &p) != nil {
			return nil
		}
		if p.Entry != nil {
			if p.Entry.ID == "" || !missing[p.Entry.ID] {
				return nil
			}
			tr := trackOf(p.Entry.ID)
			tr.ev = slices.Clone(p.Entry.Evidence)
			if p.Entry.Claims != nil {
				tr.sawClaims = true
				tr.hasBaseline = true
				tr.baselineMissing = false
				tr.claims = p.Entry.Claims.Clone()
			}
			return nil
		}
		if !missing[ev.Entry] {
			return nil
		}
		tr := trackOf(ev.Entry)
		if p.EvClear {
			tr.ev = nil
		} else if len(p.EvSet) > 0 {
			tr.ev = slices.Clone(p.EvSet)
		} else if len(p.EvAdd) > 0 {
			tr.ev = trimEvidence(append(tr.ev, p.EvAdd...))
		}
		if p.ClSet != nil {
			tr.sawClaims = true
			tr.hasBaseline = true
			tr.baselineMissing = false
			tr.claims = p.ClSet.Clone()
		}
		if len(p.ClForget) > 0 {
			tr.sawClaims = true
			if tr.claims != nil && tr.claims.V >= 1 && tr.claims.V <= entry.ClaimsVersion {
				for _, fg := range p.ClForget {
					switch {
					case fg.Era != "":
						_, _ = tr.claims.ForgetEra(fg.Era)
					case fg.R != "" && fg.Day != "":
						_, _ = tr.claims.ForgetDay(fg.R, fg.Day)
					case fg.R != "":
						_, _ = tr.claims.ForgetUnit(fg.R)
					}
				}
			} else if !tr.hasBaseline {
				tr.baselineMissing = true
			}
		}
		if len(p.ClObs) > 0 {
			tr.sawClaims = true
			if tr.hasBaseline && tr.claims != nil && tr.claims.V >= 1 && tr.claims.V <= entry.ClaimsVersion {
				for _, obs := range p.ClObs {
					_ = tr.claims.Apply(obs)
				}
			} else if !tr.hasBaseline {
				tr.baselineMissing = true
			}
		}
		if (len(p.ClForget) > 0 || len(p.ClObs) > 0) && tr.claims != nil && tr.claims.V >= 1 && tr.claims.V <= entry.ClaimsVersion {
			tr.claims.SetSeen(tr.ev)
		}
		return nil
	})
	if err != nil {
		return rep, err
	}

	for _, id := range sortedKeys(tracks) {
		tr := tracks[id]
		if !tr.sawClaims {
			continue
		}
		e := st.S.Entries[id]
		if e == nil || e.Claims != nil {
			continue
		}
		if tr.hasBaseline && !tr.baselineMissing && tr.claims != nil {
			if ok, _ := tr.claims.ReadableFor(e.Evidence); ok {
				e = st.MutateEntry(id)
				e.Claims = tr.claims
				store.InternEntry(e)
				rep.Rebuilt++
				continue
			}
		} else {
			rep.ArchiveTruncated++
		}
		// Fallback: re-freeze legacy group from current entry-level fields.
		lc, lerr := entry.LegacyClaims(e, entry.ClaimBirthChannel(e))
		if lerr != nil {
			rep.Refused++
			continue
		}
		e = st.MutateEntry(id)
		e.Claims = lc
		store.InternEntry(e)
		rep.Refrozen++
	}
	return rep, nil
}
