package settle

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// ErrHubSystemMismatch is returned by CheckHubSystemMapping and
// FoldForWireForHub when a Hub reports a non-empty current system id that does
// not match HubSystemPersona ("persona").
var ErrHubSystemMismatch = errors.New("hub system id does not match persona")

// CheckHubSystemMapping verifies that the Hub's reported current system id
// matches HubSystemPersona. An empty hubSystemID indicates the Hub did not
// advertise a system id and passes conservatively; any non-empty mismatched id
// returns ErrHubSystemMismatch.
func CheckHubSystemMapping(hubSystemID string) error {
	s := strings.ToLower(strings.TrimSpace(hubSystemID))
	if s == "" || s == HubSystemPersona {
		return nil
	}
	return fmt.Errorf("%w: got %q, want %q", ErrHubSystemMismatch, hubSystemID, HubSystemPersona)
}

// FoldForWireForHub validates the Hub system mapping before folding r via
// FoldForWire. If CheckHubSystemMapping fails, it returns a NoSend result and
// the mismatch error so no mis-addressed wire block is ever emitted.
// hubReincluded must come from an explicit Hub capability (default false;
// callers never infer it from Hub version or build numbers).
func FoldForWireForHub(
	r ClaimsReading,
	corrections []ClaimsCorrection,
	now string,
	hubReincluded bool,
	hubSystemID string,
) (WireApplicability, error) {
	if err := CheckHubSystemMapping(hubSystemID); err != nil {
		return WireApplicability{NoSend: true}, err
	}
	return FoldForWire(r, corrections, now, hubReincluded), nil
}

// NormalizeMainSpaceNames returns the sorted, normalized main space name list
// from the same source used by ComputeApplicability and MatchClaims (["main"]
// when names is empty). Callers across packages share this single helper so
// main-conversation origin detection and wire projection never diverge.
func NormalizeMainSpaceNames(names []string) []string {
	set := mainNameSet(names)
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// KnownProjectsFromKB projects the knowledge-base projects' ids, names, and
// aliases into the flat KnownProjects list accepted by ClaimsContext and
// ApplicabilityInput. Production service paths, curate, and offline audits
// share this single helper so project scope resolution never diverges.
func KnownProjectsFromKB(projects []entry.KBProject) []string {
	if len(projects) == 0 {
		return nil
	}
	var out []string
	for _, p := range projects {
		for _, n := range append([]string{p.ID, p.Name}, p.Aliases...) {
			if n = strings.TrimSpace(n); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// EntryIsMemberContainer reports whether e is a class or abstract entry read
// through its live members rather than its own entry-level fields.
func EntryIsMemberContainer(e *entry.Entry) bool {
	return e != nil && (e.Grain == entry.Class || e.Grain == entry.Abstract) && len(e.Members) > 0
}

// BuildContractMembers constructs the two-level ClaimsMember tree for a line
// or container resting on tops, shared by exitline, exitaudit.ContractMembers,
// and curate.ReadStateEntryClaims so every reader obeys one exact contract:
//   - class/abstract entries with members are read only from their live
//     members (never from their own entry-level fields), up to two levels deep;
//   - each member carries its own corrections from corrections(id);
//   - leaf members carry Entry and Born, and persisted Claims when useClaims
//     is true.
func BuildContractMembers(
	tops []*entry.Entry,
	live func(string) *entry.Entry,
	corrections func(string) []ClaimsCorrection,
	born func(*entry.Entry) string,
	useClaims bool,
) []ClaimsMember {
	if len(tops) == 0 {
		return nil
	}
	if born == nil {
		born = entry.ClaimBirthChannel
	}
	var build func(e *entry.Entry, depth int) ClaimsMember
	build = func(e *entry.Entry, depth int) ClaimsMember {
		var mc []ClaimsCorrection
		if corrections != nil {
			mc = corrections(e.ID)
		}
		m := ClaimsMember{Corrections: mc}
		if !EntryIsMemberContainer(e) {
			m.Entry = e
			m.Born = born(e)
			if useClaims {
				m.Claims = e.Claims
			}
			return m
		}
		if depth < claimsMemberDepth && live != nil {
			seen := map[string]bool{strings.TrimSpace(e.ID): true}
			for _, sid := range e.Members {
				sid = strings.TrimSpace(sid)
				if sid == "" || seen[sid] {
					continue
				}
				seen[sid] = true
				if se := live(sid); se != nil {
					m.Members = append(m.Members, build(se, depth+1))
				}
			}
		}
		return m
	}
	out := make([]ClaimsMember, 0, len(tops))
	for _, e := range tops {
		if e != nil {
			out = append(out, build(e, 1))
		}
	}
	return out
}

// ClaimsEffectiveValidTime is the single shared per-group time-window
// derivation used by both per-group retirement (curate/thresholds.go) and
// slot settlement (curate/settle_v2.go) when claims_read is enabled.
//
// Across every candidate session where at least one live group counts
// (ignoring time), it derives the governing per-group window (honoring later
// direct sightings without a time stance that reopen the entry) and returns:
//   - vt: the conservative union valid-time interval across those windows
//     (minimum start, maximum end; nil when any counting session is open,
//     unlimited, reopened, or carries an unresolved event end without a date
//     upper bound, so slot settlement never prematurely closes an active fact);
//   - expired: true at non-empty now when every counting session is past its
//     end (date or resolved to-do close);
//   - notYetStarted: true at non-empty now when no counting session is active
//     yet and at least one is waiting for its start date.
func ClaimsEffectiveValidTime(r ClaimsReading, corrections []ClaimsCorrection, now string) (vt *entry.ValidTime, expired, notYetStarted bool) {
	now = strings.TrimSpace(now)
	if len(r.Groups) == 0 {
		return nil, false, false
	}
	live := claimLiveGroups(r)
	if len(live.Groups) == 0 {
		return nil, false, false
	}
	var windows []WireWhen
	for _, p := range claimCandidateSessions(r, corrections) {
		for _, actor := range claimCheckActors() {
			for _, f := range claimSessionsFor(p, actor, now) {
				if !claimsShownIgnoringTime(r, f) {
					continue
				}
				windows = append(windows, claimEffectiveWindowAt(r, f))
			}
		}
	}
	if len(windows) == 0 {
		return nil, false, false
	}

	vt = claimsUnionValidTime(windows)
	if now == "" {
		return vt, false, false
	}

	tp := TimePoint(now)
	anyActive := false
	anyNotStarted := false
	anyPastEnd := false
	for _, ww := range windows {
		if ww.Mode != WireModeLimited {
			anyActive = true
			continue
		}
		endDate := ""
		if ww.End != nil {
			endDate = strings.TrimSpace(ww.End.Date)
		}
		wvt := &entry.ValidTime{F: strings.TrimSpace(ww.Start), T: endDate}
		if Valid(wvt, tp) {
			anyActive = true
			continue
		}
		if wvt.F != "" && !Valid(&entry.ValidTime{F: wvt.F}, tp) {
			anyNotStarted = true
		} else {
			anyPastEnd = true
		}
	}
	if anyActive {
		return vt, false, false
	}
	if anyNotStarted {
		return vt, false, true
	}
	return vt, anyPastEnd, false
}

// ClaimsAllExpired evaluates per-group time expiry at now via the shared
// ClaimsEffectiveValidTime derivation.
func ClaimsAllExpired(r ClaimsReading, corrections []ClaimsCorrection, now string) (expired, notYetStarted bool) {
	if strings.TrimSpace(now) == "" {
		return false, false
	}
	_, expired, notYetStarted = ClaimsEffectiveValidTime(r, corrections, now)
	return expired, notYetStarted
}

func claimEffectiveWindowAt(r ClaimsReading, f SessionFacts) WireWhen {
	counts, _ := claimCounting(r, f)
	w, n := claimTimeChoose(r, sessionPlaceNode(f), counts)
	if w < 0 {
		return WireWhen{Mode: WireModeUnstated}
	}
	now := strings.TrimSpace(f.Now)
	if n >= 0 && (now == "" || Valid(&entry.ValidTime{F: r.Groups[n].Group.LastDay()}, TimePoint(now))) {
		return WireWhen{Mode: WireModeUnstated}
	}
	return wireWhenOf(r.Groups[w].App.Time)
}

func claimsUnionValidTime(ws []WireWhen) *entry.ValidTime {
	noStart := false
	noEnd := false
	minStart := ""
	maxEnd := ""
	for _, w := range ws {
		if w.Mode != WireModeLimited {
			return nil
		}
		start := strings.TrimSpace(w.Start)
		if start == "" {
			noStart = true
		} else if minStart == "" || start < minStart {
			minStart = start
		}
		endDate := ""
		if w.End != nil {
			endDate = strings.TrimSpace(w.End.Date)
		}
		if endDate == "" {
			noEnd = true
		} else if endDate > maxEnd {
			maxEnd = endDate
		}
	}
	if noStart {
		minStart = ""
	}
	if noEnd {
		maxEnd = ""
	}
	if minStart == "" && maxEnd == "" {
		return nil
	}
	return &entry.ValidTime{F: minStart, T: maxEnd}
}
