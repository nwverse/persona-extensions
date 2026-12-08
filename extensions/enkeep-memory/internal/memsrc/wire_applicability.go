package memsrc

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Wire applicability audit thresholds and Hub memory.entries validation bounds
// mirroring nwverse/persona commit 44cdc07592
// (server/internal/assistant/memoryapp/applicability.go:17-175).
const (
	// WireClaimsGroupSoftLimit is the per-entry group count above which the
	// wire applicability audit records an over-limit warning count.
	WireClaimsGroupSoftLimit = 16

	wirePlacesMax    = 32
	wireExecutorsMax = 4
	wirePlaceNameMax = 128
	wireWhenRefMax   = 128
	wireWhenLabelMax = 128
)

// Wire degradation reason codes recorded when a folded dimension cannot pass
// Hub validation or system-id alignment and is degraded to explicit unstated.
const (
	WireDegradeExcludedOver32   = "excluded_over_32"
	WireDegradeInvalidPlaceID   = "invalid_place_id"
	WireDegradePlacesOver32     = "places_over_32"
	WireDegradeReincludedOver32 = "reincluded_over_32"
	WireDegradeWhereOtherBounds = "where_other_bounds"
	WireDegradeWhoBounds        = "who_bounds"
	WireDegradeWhenBounds       = "when_bounds"
	WireDegradeSystemMapping    = "system_mapping_mismatch"
)

var wireWhenDateRe = regexp.MustCompile(`^[0-9]{4}(-[0-9]{2})?(-[0-9]{2})?$`)

// WireApplicabilityAudit accumulates per-reason counters while folding entries
// into wire applicability blocks for Hub delivery. All counters are additive
// and readable by exit audits.
type WireApplicabilityAudit struct {
	Evaluated             int            `json:"evaluated"`
	Attached              int            `json:"attached"`
	NoSend                int            `json:"no_send"`
	NoBacking             int            `json:"no_backing,omitempty"`
	DegradedEntries       int            `json:"degraded_entries,omitempty"`
	GroupsOver16          int            `json:"groups_over_16,omitempty"`
	SystemMappingMismatch int            `json:"system_mapping_mismatch,omitempty"`
	DegradedReasons       map[string]int `json:"degraded_reasons,omitempty"`
	UnreadableClaims      map[string]int `json:"unreadable_claims,omitempty"`
	Inexact               map[string]int `json:"inexact,omitempty"`
	Violations            map[string]int `json:"violations,omitempty"`
}

func (a *WireApplicabilityAudit) addDegraded(reason string) {
	if a == nil || reason == "" {
		return
	}
	if a.DegradedReasons == nil {
		a.DegradedReasons = make(map[string]int)
	}
	a.DegradedReasons[reason]++
}

func (a *WireApplicabilityAudit) addUnreadable(reason string) {
	if a == nil || reason == "" || reason == entry.ClaimsUnreadableAbsent {
		return
	}
	if a.UnreadableClaims == nil {
		a.UnreadableClaims = make(map[string]int)
	}
	a.UnreadableClaims[reason]++
}

func (a *WireApplicabilityAudit) addInexact(reason string) {
	if a == nil || reason == "" {
		return
	}
	if a.Inexact == nil {
		a.Inexact = make(map[string]int)
	}
	a.Inexact[reason]++
}

func (a *WireApplicabilityAudit) addViolation(reason string) {
	if a == nil || reason == "" {
		return
	}
	if a.Violations == nil {
		a.Violations = make(map[string]int)
	}
	a.Violations[reason]++
}

// DegradedRatio returns DegradedEntries / Evaluated (0 when Evaluated is 0)
// so exit audits can read the degraded-entry share directly.
func (a *WireApplicabilityAudit) DegradedRatio() float64 {
	if a == nil || a.Evaluated <= 0 {
		return 0
	}
	return float64(a.DegradedEntries) / float64(a.Evaluated)
}

// TotalInexact returns the sum of all recorded fold inexactness counts.
func (a *WireApplicabilityAudit) TotalInexact() int {
	if a == nil {
		return 0
	}
	total := 0
	for _, n := range a.Inexact {
		total += n
	}
	return total
}

// TotalViolations returns the sum of all recorded fold violation counts.
func (a *WireApplicabilityAudit) TotalViolations() int {
	if a == nil {
		return 0
	}
	total := 0
	for _, n := range a.Violations {
		total += n
	}
	return total
}

// TotalUnreadable returns the sum of all recorded unreadable persisted-claims
// counts (version mismatch, seen digest mismatch, rejected key, corrupt groups).
func (a *WireApplicabilityAudit) TotalUnreadable() int {
	if a == nil {
		return 0
	}
	total := 0
	for _, n := range a.UnreadableClaims {
		total += n
	}
	return total
}

// Clone returns a deep copy of the audit counters.
func (a *WireApplicabilityAudit) Clone() WireApplicabilityAudit {
	if a == nil {
		return WireApplicabilityAudit{}
	}
	out := *a
	if len(a.DegradedReasons) > 0 {
		out.DegradedReasons = make(map[string]int, len(a.DegradedReasons))
		for k, v := range a.DegradedReasons {
			out.DegradedReasons[k] = v
		}
	}
	if len(a.UnreadableClaims) > 0 {
		out.UnreadableClaims = make(map[string]int, len(a.UnreadableClaims))
		for k, v := range a.UnreadableClaims {
			out.UnreadableClaims[k] = v
		}
	}
	if len(a.Inexact) > 0 {
		out.Inexact = make(map[string]int, len(a.Inexact))
		for k, v := range a.Inexact {
			out.Inexact[k] = v
		}
	}
	if len(a.Violations) > 0 {
		out.Violations = make(map[string]int, len(a.Violations))
		for k, v := range a.Violations {
			out.Violations[k] = v
		}
	}
	return out
}

// Merge adds all counters from other into a.
func (a *WireApplicabilityAudit) Merge(other *WireApplicabilityAudit) {
	if a == nil || other == nil {
		return
	}
	a.Evaluated += other.Evaluated
	a.Attached += other.Attached
	a.NoSend += other.NoSend
	a.NoBacking += other.NoBacking
	a.DegradedEntries += other.DegradedEntries
	a.GroupsOver16 += other.GroupsOver16
	a.SystemMappingMismatch += other.SystemMappingMismatch
	for k, v := range other.DegradedReasons {
		if a.DegradedReasons == nil {
			a.DegradedReasons = make(map[string]int)
		}
		a.DegradedReasons[k] += v
	}
	for k, v := range other.UnreadableClaims {
		if a.UnreadableClaims == nil {
			a.UnreadableClaims = make(map[string]int)
		}
		a.UnreadableClaims[k] += v
	}
	for k, v := range other.Inexact {
		if a.Inexact == nil {
			a.Inexact = make(map[string]int)
		}
		a.Inexact[k] += v
	}
	for k, v := range other.Violations {
		if a.Violations == nil {
			a.Violations = make(map[string]int)
		}
		a.Violations[k] += v
	}
}

// WireFoldOptions configures how entries are folded into the Hub's optional
// where/who/when blocks via settle.FoldForWire.
type WireFoldOptions struct {
	// Now is the evaluation day (YYYY-MM-DD) passed to settle.FoldForWire.
	Now string
	// HubReincluded mirrors settle.FoldForWire's hubReincluded parameter.
	// False by default until enabled for a Hub build that supports where.reincluded.
	HubReincluded bool
	// ExpectedHubSystemID, when non-empty, is compared against settle.HubSystemPersona.
	// A mismatch is counted under SystemMappingMismatch and degrades where to unstated
	// so entries fail open rather than being blocked by an unknown system id.
	ExpectedHubSystemID string
	// BaseContext supplies shared reading context (KnownProjects, MainSpaceNames, TodoClosed, Corrections).
	BaseContext settle.ClaimsContext
}

// WireFoldResult is the output of folding one entry or reading for wire delivery.
type WireFoldResult struct {
	Where    *settle.WireWhere
	Who      *settle.WireWho
	When     *settle.WireWhen
	NoSend   bool
	Degraded bool
	Raw      settle.WireApplicability
}

// CheckWireSystemMapping reports whether expectedHubSystemID matches the
// extension's folded Hub system identifier (settle.HubSystemPersona). An empty
// expectedHubSystemID means no external check was requested and returns true.
func CheckWireSystemMapping(expectedHubSystemID string) bool {
	want := strings.TrimSpace(expectedHubSystemID)
	if want == "" {
		return true
	}
	return strings.EqualFold(want, settle.HubSystemPersona)
}

// wireApplicabilityCacheKey returns "" when wire applicability is disabled so
// off-mode pool cache keys stay identical to the legacy path.
func wireApplicabilityCacheKey(enabled, hubReincluded bool, expectedSystemID string) string {
	if !enabled {
		return ""
	}
	sys := strings.ToLower(strings.TrimSpace(expectedSystemID))
	if hubReincluded {
		return "1|r|" + sys
	}
	return "1|0|" + sys
}

// FoldReadingForWire folds a precomputed settle.ClaimsReading into the Hub's
// optional where/who/when blocks by delegating strictly to settle.FoldForWire.
// When the folded result marks NoSend, no blocks are returned and NoSend is set
// so callers omit the entry from wire delivery.
//
// Each dimension (where, who, when) is validated independently against the Hub's
// memory.entries schema rules via ValidateWireTripleForHub. Any dimension that
// fails Hub validation is degraded whole to explicit mode "unstated" and counted
// by reason, preventing silent entry drops on the Hub without altering valid
// sibling dimensions or silently removing individual place nodes.
func FoldReadingForWire(r settle.ClaimsReading, corrections []settle.ClaimsCorrection, opts WireFoldOptions, audit *WireApplicabilityAudit) WireFoldResult {
	return foldReadingForWire(r, corrections, opts, audit, true)
}

func foldReadingForWire(r settle.ClaimsReading, corrections []settle.ClaimsCorrection, opts WireFoldOptions, audit *WireApplicabilityAudit, recordReadingFallback bool) WireFoldResult {
	if audit != nil {
		audit.Evaluated++
		if recordReadingFallback && r.Fallback != "" && r.Fallback != entry.ClaimsUnreadableAbsent {
			audit.addUnreadable(r.Fallback)
		}
	}
	w := settle.FoldForWire(r, corrections, opts.Now, opts.HubReincluded)
	if audit != nil {
		for _, reason := range w.Inexact {
			audit.addInexact(reason)
		}
		for _, violation := range w.Violations {
			audit.addViolation(violation)
		}
	}
	if w.NoSend {
		if audit != nil {
			audit.NoSend++
		}
		return WireFoldResult{
			NoSend: true,
			Raw:    w,
		}
	}

	where := cloneWireWhere(w.Where)
	who := cloneWireWho(w.Who)
	when := cloneWireWhen(w.When)

	degraded := false
	if !CheckWireSystemMapping(opts.ExpectedHubSystemID) {
		degraded = true
		if audit != nil {
			audit.SystemMappingMismatch++
			audit.addDegraded(WireDegradeSystemMapping)
		}
		where = &settle.WireWhere{Mode: settle.WireModeUnstated}
	}

	whereReasons, whoReasons, whenReasons := ValidateWireTripleForHub(where, who, when)
	if len(whereReasons) > 0 {
		degraded = true
		if audit != nil {
			for _, reason := range whereReasons {
				audit.addDegraded(reason)
			}
		}
		where = &settle.WireWhere{Mode: settle.WireModeUnstated}
	}
	if len(whoReasons) > 0 {
		degraded = true
		if audit != nil {
			for _, reason := range whoReasons {
				audit.addDegraded(reason)
			}
		}
		who = &settle.WireWho{Mode: settle.WireModeUnstated}
	}
	if len(whenReasons) > 0 {
		degraded = true
		if audit != nil {
			for _, reason := range whenReasons {
				audit.addDegraded(reason)
			}
		}
		when = &settle.WireWhen{Mode: settle.WireModeUnstated}
	}

	if degraded && audit != nil {
		audit.DegradedEntries++
	}
	if audit != nil {
		audit.Attached++
	}
	return WireFoldResult{
		Where:    where,
		Who:      who,
		When:     when,
		Degraded: degraded,
		Raw:      w,
	}
}

// FoldEntriesForWire inspects backing entries' persisted-claims health for
// audit reporting, reads their applicability through the single shared reader
// exitline.ReadingFromEntries, and folds the result through settle.FoldForWire.
// When no live backing entries exist, it leaves the wire blocks nil without
// marking NoSend so purely synthetic entries stay unaffected.
func FoldEntriesForWire(id string, entries []*entry.Entry, opts WireFoldOptions, audit *WireApplicabilityAudit) WireFoldResult {
	var live []*entry.Entry
	for _, e := range entries {
		if e != nil && e.Live() {
			live = append(live, e)
		}
	}
	if len(live) == 0 {
		if audit != nil {
			audit.NoBacking++
		}
		return WireFoldResult{}
	}

	inspectedClaims := inspectEntriesClaimsHealth(live, audit)

	ctx := opts.BaseContext
	ctx.ID = id
	reading := exitline.ReadingFromEntries(id, live, ctx)
	return foldReadingForWire(reading, ctx.Corrections, opts, audit, !inspectedClaims)
}

// attachWireApplicability folds the backing entries for one emitted wire Entry
// when wire applicability is enabled, populating Where/Who/When or returning
// keep=false when settle.FoldForWire marks NoSend.
func attachWireApplicability(st *store.State, ent Entry, direct *entry.Entry, backingIDs []string, opts WireFoldOptions, audit *WireApplicabilityAudit) (Entry, bool) {
	var backing []*entry.Entry
	if direct != nil {
		backing = []*entry.Entry{direct}
	} else if len(backingIDs) > 0 {
		backing = backingEntriesOf(st, backingIDs)
	}
	if len(backing) == 0 {
		if audit != nil {
			audit.NoBacking++
		}
		return ent, true
	}
	res := FoldEntriesForWire(ent.ID, backing, opts, audit)
	if res.NoSend {
		return Entry{}, false
	}
	ent.Where = res.Where
	ent.Who = res.Who
	ent.When = res.When
	return ent, true
}

// inspectEntriesClaimsHealth checks persisted Entry.Claims on live backing
// entries for audit counters (group count above WireClaimsGroupSoftLimit and
// unreadable version/seen/rejected/corrupt states). It returns true if any
// backing entry carried a non-nil Claims store.
func inspectEntriesClaimsHealth(entries []*entry.Entry, audit *WireApplicabilityAudit) bool {
	if audit == nil {
		return false
	}
	anyClaims := false
	over16 := false
	seenUnreadable := map[string]bool{}
	for _, e := range entries {
		if e == nil || e.Claims == nil {
			continue
		}
		anyClaims = true
		if len(e.Claims.G) > WireClaimsGroupSoftLimit {
			over16 = true
		}
		if ok, reason := e.Claims.ReadableFor(e.Evidence); !ok && reason != entry.ClaimsUnreadableAbsent {
			seenUnreadable[reason] = true
		}
	}
	if over16 {
		audit.GroupsOver16++
	}
	for reason := range seenUnreadable {
		audit.addUnreadable(reason)
	}
	return anyClaims
}

func cloneWireWhere(in settle.WireWhere) *settle.WireWhere {
	out := &settle.WireWhere{
		Mode: in.Mode,
	}
	if len(in.Places) > 0 {
		out.Places = slices.Clone(in.Places)
	}
	if len(in.Excluded) > 0 {
		out.Excluded = slices.Clone(in.Excluded)
	}
	if len(in.Reincluded) > 0 {
		out.Reincluded = slices.Clone(in.Reincluded)
	}
	return out
}

func cloneWireWho(in settle.WireWho) *settle.WireWho {
	out := &settle.WireWho{
		Mode: in.Mode,
	}
	if len(in.Executors) > 0 {
		out.Executors = slices.Clone(in.Executors)
	}
	return out
}

func cloneWireWhen(in settle.WireWhen) *settle.WireWhen {
	out := &settle.WireWhen{
		Mode:  in.Mode,
		Start: in.Start,
	}
	if in.End != nil {
		cp := *in.End
		out.End = &cp
	}
	return out
}

// ValidateWireTripleForHub is the single Hub memory.entries applicability
// validator in this module, mirroring nwverse/persona commit 44cdc07592
// (server/internal/assistant/memoryapp/applicability.go:17-175).
//
// Each dimension is validated independently and returns deduplicated
// WireDegrade* reason codes when any Hub rule fails; empty slices indicate the
// dimension satisfies every Hub entry-validation rule.
func ValidateWireTripleForHub(where *settle.WireWhere, who *settle.WireWho, when *settle.WireWhen) (whereReasons, whoReasons, whenReasons []string) {
	appendUnique := func(dst []string, reason string) []string {
		if slices.Contains(dst, reason) {
			return dst
		}
		return append(dst, reason)
	}
	if where != nil {
		if !validWireMode(where.Mode) {
			whereReasons = appendUnique(whereReasons, WireDegradeWhereOtherBounds)
		}
		if len(where.Places) > wirePlacesMax {
			whereReasons = appendUnique(whereReasons, WireDegradePlacesOver32)
		}
		if len(where.Excluded) > wirePlacesMax {
			whereReasons = appendUnique(whereReasons, WireDegradeExcludedOver32)
		}
		if len(where.Reincluded) > wirePlacesMax {
			whereReasons = appendUnique(whereReasons, WireDegradeReincludedOver32)
		}
		for _, places := range [][]settle.WirePlace{where.Places, where.Excluded, where.Reincluded} {
			for _, p := range places {
				if !validWirePlaceKind(p.Kind) || utf8.RuneCountInString(p.Name) > wirePlaceNameMax {
					whereReasons = appendUnique(whereReasons, WireDegradeWhereOtherBounds)
				}
				if !idRe.MatchString(p.ID) {
					whereReasons = appendUnique(whereReasons, WireDegradeInvalidPlaceID)
				}
			}
		}
	}
	if who != nil {
		if !validWireMode(who.Mode) || len(who.Executors) > wireExecutorsMax {
			whoReasons = appendUnique(whoReasons, WireDegradeWhoBounds)
		}
		for _, role := range who.Executors {
			if !validWireExecutor(role) {
				whoReasons = appendUnique(whoReasons, WireDegradeWhoBounds)
			}
		}
	}
	if when != nil {
		if !validWireMode(when.Mode) || !validWireDate(when.Start) {
			whenReasons = appendUnique(whenReasons, WireDegradeWhenBounds)
		}
		if when.End != nil {
			end := when.End
			if !validWireDate(end.Date) ||
				utf8.RuneCountInString(end.Ref) > wireWhenRefMax ||
				utf8.RuneCountInString(end.Label) > wireWhenLabelMax ||
				(end.Date == "" && end.Event == "") ||
				(end.Event != "" && end.Event != "todo_closed") {
				whenReasons = appendUnique(whenReasons, WireDegradeWhenBounds)
			}
		}
	}
	return whereReasons, whoReasons, whenReasons
}

func validWireMode(m string) bool {
	switch m {
	case settle.WireModeLimited, settle.WireModeAny, settle.WireModeUnstated:
		return true
	default:
		return false
	}
}

func validWirePlaceKind(k string) bool {
	switch k {
	case settle.WirePlaceSystem, settle.WirePlaceSpace, settle.WirePlaceProject, settle.WirePlaceTask:
		return true
	default:
		return false
	}
}

func validWireExecutor(role string) bool {
	switch role {
	case "main", "leader", "worker", "background":
		return true
	default:
		return false
	}
}

func validWireDate(s string) bool {
	if s == "" {
		return true
	}
	if !wireWhenDateRe.MatchString(s) {
		return false
	}
	for _, layout := range []string{"2006-01-02", "2006-01", "2006"} {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}
