package entry

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
)

// QuoteNormHash returns a compact 16-hex-char deterministic hash of a normalized quote string
// for cross-tier deduplication without persisting raw quote text inside MemberSummary.
func QuoteNormHash(normQ string) string {
	if normQ == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normQ))
	return hex.EncodeToString(sum[:8])
}

// MemberSummary is a compact read-only projection of a class or abstract entry's
// members (and counters), materialized on hot entries when cold tiering moves
// referenced lower-grain entries off the hot heap (v0.8 B″-min).
//
// It is persisted with omitempty (ignored by older readers; wire format unchanged)
// and cleared whenever the full corpus is loaded back into memory (AcquireCold,
// Load, Rehydrate), preserving 0-loss single-file round-trips.
type MemberSummary struct {
	// Tagging & sensitivity (memsrc.Tagged, memsrc.Tags, resident.standingForbidden).
	Resolved          int      `json:"resolved,omitempty"`
	AllTagged         bool     `json:"all_tagged,omitempty"`
	BackfillCats      []string `json:"backfill_cats,omitempty"`
	BackfillSpace     string   `json:"backfill_space,omitempty"`
	ColdSensitiveLive bool     `json:"cold_sensitive_live,omitempty"`

	// Lineage & liveness (memsrc.expandLineageIDs, overview.expandedCoveredIDs, counters).
	DeadMembers     []string `json:"dead_members,omitempty"`
	GrandLineageIDs []string `json:"grand_lineage_ids,omitempty"`
	LiveCounters    int      `json:"live_counters,omitempty"`
	DeadCounters    []string `json:"dead_counters,omitempty"`

	// Portrait quote hydration from cold members up to depth 3 (portrait.hydrateQuotesForClaim).
	PortraitQuotes []MemberPortraitQuote `json:"portrait_quotes,omitempty"`

	// People card line summary (people.lineOf; populated only for Facet==People && Grain!=Action).
	People *MemberPeopleSummary `json:"people,omitempty"`

	// Overview recount / contractHard / violations summary from cold descendants up to depth 2.
	Overview *MemberOverviewSummary `json:"overview,omitempty"`

	// Ledger provenance, hydration, and class scoring summary from cold direct members.
	Ledger *MemberLedgerSummary `json:"ledger,omitempty"`
}

// MemberPortraitQuote holds one deduplicated quote reference from a cold descendant entry.
type MemberPortraitQuote struct {
	Tier     int    `json:"tier,omitempty"`
	Depth    int    `json:"depth,omitempty"`
	QuoteRef string `json:"qr,omitempty"`
	Quote    string `json:"quote,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Day      string `json:"day,omitempty"`
	Source   string `json:"source,omitempty"`
}

// MemberPeopleSummary captures the member-derived line counters, attribution, and tail quotes
// for a people-facet class or abstract entry when any of its members live in the cold tier.
type MemberPeopleSummary struct {
	Lines            int        `json:"lines,omitempty"`
	Reported         int        `json:"reported,omitempty"`
	AllReported      bool       `json:"all_reported,omitempty"`
	ReportedBy       []string   `json:"reported_by,omitempty"`
	FallbackSpeakers []string   `json:"fallback_speakers,omitempty"`
	TailQuotes       []Evidence `json:"tail_quotes,omitempty"`
}

// MemberOverviewSource is one deduplicated user-quoted evidence sighting under cold descendants.
type MemberOverviewSource struct {
	Day       string `json:"d"`
	Ref       string `json:"r"`
	Group     string `json:"g"`
	QuoteHash string `json:"qh"`
}

// MemberDayTag associates a project or person tag with the earliest evidence day of a cold descendant carrying it.
type MemberDayTag struct {
	Name   string `json:"n"`
	MinDay string `json:"d,omitempty"`
}

// MemberOverviewSummary captures the cold-descendant contribution to overview.count, contractHard, and violations.
type MemberOverviewSummary struct {
	Sources          []MemberOverviewSource `json:"sources,omitempty"`
	Projects         []MemberDayTag         `json:"projects,omitempty"`
	People           []MemberDayTag         `json:"people,omitempty"`
	HasUserConfirmed bool                   `json:"user_confirmed,omitempty"`
	CorrDays         []string               `json:"corr_days,omitempty"`
	CueDays          []string               `json:"cue_days,omitempty"`
	CorrRefs         []string               `json:"corr_refs,omitempty"`
}

// MemberLeafEvent captures one non-S6 user-quote event from a cold live direct leaf member of a Class entry.
type MemberLeafEvent struct {
	Day       string `json:"d"`
	Ref       string `json:"r,omitempty"`
	LeafID    string `json:"l"`
	SceneType string `json:"sc,omitempty"`
	Domain    string `json:"dm,omitempty"`
	Workspace string `json:"ws,omitempty"`
	QuoteRef  string `json:"qr,omitempty"`
	QuoteHash string `json:"qh,omitempty"`
	IsCorr    bool   `json:"corr,omitempty"`
}

// MemberDomainEvent captures one canonical quote event key and primary domain for cross-domain checks.
type MemberDomainEvent struct {
	Key    string `json:"k"`
	Domain string `json:"d"`
}

// MemberLedgerHydrate captures 1-hop cold direct-member hydration fields for an Abstract entry without own Evidence.
type MemberLedgerHydrate struct {
	Days         []string            `json:"days,omitempty"`
	Weeks        []string            `json:"weeks,omitempty"`
	Scenes       []string            `json:"scenes,omitempty"`
	Workspaces   []string            `json:"workspaces,omitempty"`
	QuoteIDs     []string            `json:"quote_ids,omitempty"`
	NonS6Quotes  int                 `json:"non_s6_quotes,omitempty"`
	HighStart    bool                `json:"high_start,omitempty"`
	DayPairs     []string            `json:"day_pairs,omitempty"`
	DomainEvents []MemberDomainEvent `json:"domain_events,omitempty"`
}

// MemberClassCand holds a cold live depth-1 Class member's scoring wording under an Abstract root.
type MemberClassCand struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// MemberLedgerSummary captures cold direct-member provenance for ledger exits.
type MemberLedgerSummary struct {
	Leaves     []MemberLeafEvent    `json:"leaves,omitempty"`
	Hydrate    *MemberLedgerHydrate `json:"hydrate,omitempty"`
	ClassCands []MemberClassCand    `json:"class_cands,omitempty"`
}

// Clone returns a deep copy of ms with no shared mutable slices or sub-structs.
func (ms *MemberSummary) Clone() *MemberSummary {
	if ms == nil {
		return nil
	}
	cp := *ms
	if ms.BackfillCats != nil {
		cp.BackfillCats = slices.Clone(ms.BackfillCats)
	}
	if ms.DeadMembers != nil {
		cp.DeadMembers = slices.Clone(ms.DeadMembers)
	}
	if ms.GrandLineageIDs != nil {
		cp.GrandLineageIDs = slices.Clone(ms.GrandLineageIDs)
	}
	if ms.DeadCounters != nil {
		cp.DeadCounters = slices.Clone(ms.DeadCounters)
	}
	if ms.PortraitQuotes != nil {
		cp.PortraitQuotes = slices.Clone(ms.PortraitQuotes)
	}
	if ms.People != nil {
		p := *ms.People
		if p.ReportedBy != nil {
			p.ReportedBy = slices.Clone(p.ReportedBy)
		}
		if p.FallbackSpeakers != nil {
			p.FallbackSpeakers = slices.Clone(p.FallbackSpeakers)
		}
		if p.TailQuotes != nil {
			p.TailQuotes = slices.Clone(p.TailQuotes)
		}
		cp.People = &p
	}
	if ms.Overview != nil {
		ov := *ms.Overview
		if ov.Sources != nil {
			ov.Sources = slices.Clone(ov.Sources)
		}
		if ov.Projects != nil {
			ov.Projects = slices.Clone(ov.Projects)
		}
		if ov.People != nil {
			ov.People = slices.Clone(ov.People)
		}
		if ov.CorrDays != nil {
			ov.CorrDays = slices.Clone(ov.CorrDays)
		}
		if ov.CueDays != nil {
			ov.CueDays = slices.Clone(ov.CueDays)
		}
		if ov.CorrRefs != nil {
			ov.CorrRefs = slices.Clone(ov.CorrRefs)
		}
		cp.Overview = &ov
	}
	if ms.Ledger != nil {
		lg := *ms.Ledger
		if lg.Leaves != nil {
			lg.Leaves = slices.Clone(lg.Leaves)
		}
		if lg.ClassCands != nil {
			lg.ClassCands = slices.Clone(lg.ClassCands)
		}
		if lg.Hydrate != nil {
			h := *lg.Hydrate
			if h.Days != nil {
				h.Days = slices.Clone(h.Days)
			}
			if h.Weeks != nil {
				h.Weeks = slices.Clone(h.Weeks)
			}
			if h.Scenes != nil {
				h.Scenes = slices.Clone(h.Scenes)
			}
			if h.Workspaces != nil {
				h.Workspaces = slices.Clone(h.Workspaces)
			}
			if h.QuoteIDs != nil {
				h.QuoteIDs = slices.Clone(h.QuoteIDs)
			}
			if h.DayPairs != nil {
				h.DayPairs = slices.Clone(h.DayPairs)
			}
			if h.DomainEvents != nil {
				h.DomainEvents = slices.Clone(h.DomainEvents)
			}
			lg.Hydrate = &h
		}
		cp.Ledger = &lg
	}
	return &cp
}

// IsEmpty reports whether ms holds no projection information.
func (ms *MemberSummary) IsEmpty() bool {
	if ms == nil {
		return true
	}
	return ms.Resolved == 0 && !ms.AllTagged && len(ms.BackfillCats) == 0 && ms.BackfillSpace == "" &&
		!ms.ColdSensitiveLive && len(ms.DeadMembers) == 0 && len(ms.GrandLineageIDs) == 0 &&
		ms.LiveCounters == 0 && len(ms.DeadCounters) == 0 && len(ms.PortraitQuotes) == 0 &&
		ms.People == nil && ms.Overview == nil && ms.Ledger == nil
}
