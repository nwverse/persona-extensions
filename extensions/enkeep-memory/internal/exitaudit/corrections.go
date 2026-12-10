package exitaudit

import (
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// LogReport is what the audit finds in the applicability correction log.
type LogReport struct {
	Events int `json:"events"`
	// Unreadable are the lines the reader skipped; Stopped is set when it
	// could not read past one of them.
	Unreadable []settle.ApplicabilityLogIssue `json:"unreadable"`
	Stopped    bool                           `json:"stopped"`
	// Grade counts.
	User     int `json:"user"`
	Reading  int `json:"reading"`
	Periodic int `json:"periodic"`
	// ReadingRevokesOfUser counts reading revokes aimed at a user event;
	// the replay ignores them.
	ReadingRevokesOfUser int `json:"reading_revokes_of_user"`
	// ImportedWholeSystemExclusions counts bare system-root place exclusions
	// written with origin="import". Omitted when zero to preserve existing JSON
	// output when no imported whole-system exclusions exist.
	ImportedWholeSystemExclusions int `json:"imported_whole_system_exclusions,omitempty"`
	// MissingGroups lists events whose group no live entry or active carrier
	// maps to.
	MissingGroups []EventRef `json:"missing_groups"`
	// UserNotMain lists user events whose basis is neither the main
	// conversation nor a phone confirmation; SupervisorRelayed lists the
	// user events a supervisor relayed. Both are reported, not failures.
	UserNotMain       []EventRef `json:"user_not_main"`
	SupervisorRelayed []EventRef `json:"supervisor_relayed"`
}

// EventRef points at one log event and its basis.
type EventRef struct {
	Event  string `json:"event"`
	Group  string `json:"group"`
	Type   string `json:"type"`
	Kind   string `json:"basis_kind,omitempty"`
	Source string `json:"basis_source,omitempty"`
	Ref    string `json:"basis_ref,omitempty"`
	Day    string `json:"basis_day,omitempty"`
}

// mainConversationSource is the evidence source of the user's chats with
// the assistant.
const mainConversationSource = entry.SrcAssistant

func eventRef(ev settle.ApplicabilityLogEvent) EventRef {
	return EventRef{
		Event:  strings.TrimSpace(ev.ID),
		Group:  strings.TrimSpace(ev.Group),
		Type:   string(ev.Type),
		Kind:   strings.TrimSpace(ev.Basis.Kind),
		Source: strings.TrimSpace(ev.Basis.Source),
		Ref:    strings.TrimSpace(ev.Basis.Ref),
		Day:    strings.TrimSpace(ev.Basis.Day),
	}
}

func (a *auditor) log() LogReport {
	r := LogReport{
		Events:            len(a.in.Log),
		Unreadable:        make([]settle.ApplicabilityLogIssue, 0, len(a.in.LogIssues)),
		MissingGroups:     make([]EventRef, 0),
		UserNotMain:       make([]EventRef, 0),
		SupervisorRelayed: make([]EventRef, 0),
	}
	for _, is := range a.in.LogIssues {
		r.Unreadable = append(r.Unreadable, is)
		if is.Stopped {
			r.Stopped = true
		}
	}
	by := gradeIndex(a.in.Log)
	for _, ev := range a.in.Log {
		switch ev.By {
		case settle.ApplicabilityByUser:
			r.User++
		case settle.ApplicabilityByReading:
			r.Reading++
			if ev.Type == settle.ApplicabilityRevoke && by[strings.TrimSpace(ev.Revokes)] == settle.ApplicabilityByUser {
				r.ReadingRevokesOfUser++
			}
		case settle.ApplicabilityByPeriodic:
			r.Periodic++
		}
		if isImportedWholeSystemExclusion(ev) {
			r.ImportedWholeSystemExclusions++
		}
		if g := strings.TrimSpace(ev.Group); len(a.groups[g]) == 0 && len(a.carriers[g]) == 0 {
			r.MissingGroups = append(r.MissingGroups, eventRef(ev))
		}
		if ev.By != settle.ApplicabilityByUser {
			continue
		}
		switch strings.TrimSpace(ev.Basis.Kind) {
		case settle.BasisPhoneConfirmed:
		case settle.BasisSupervisorRelayed:
			r.SupervisorRelayed = append(r.SupervisorRelayed, eventRef(ev))
		case settle.BasisUserSaid:
			if !strings.EqualFold(strings.TrimSpace(ev.Basis.Source), mainConversationSource) {
				r.UserNotMain = append(r.UserNotMain, eventRef(ev))
			}
		default:
			r.UserNotMain = append(r.UserNotMain, eventRef(ev))
		}
	}
	return r
}

// isImportedWholeSystemExclusion reports whether ev is an imported bare
// system-root place exclusion (origin="import", not_applicable_here, place
// naming only a system).
func isImportedWholeSystemExclusion(ev settle.ApplicabilityLogEvent) bool {
	if !strings.EqualFold(strings.TrimSpace(ev.Origin), settle.OriginImport) || ev.Type != settle.ApplicabilityNotHere || ev.Dimension != settle.CorrectionDimensionPlace || ev.Place == nil {
		return false
	}
	p := ev.Place
	return strings.TrimSpace(p.System) != "" && strings.TrimSpace(p.Space) == "" && strings.TrimSpace(p.Project) == "" && strings.TrimSpace(p.Task) == ""
}

// gradeIndex maps each event id to the grade of its first line.
func gradeIndex(evs []settle.ApplicabilityLogEvent) map[string]settle.ApplicabilityLogBy {
	by := make(map[string]settle.ApplicabilityLogBy, len(evs))
	for _, ev := range evs {
		id := strings.TrimSpace(ev.ID)
		if _, seen := by[id]; !seen && id != "" {
			by[id] = ev.By
		}
	}
	return by
}

// RegressionReport is the check of the user's past corrections: every
// correction the user made themselves, still in force, is a standard answer
// for the occasion it names, and the current reading must still give it.
type RegressionReport struct {
	// Answers is the number of standard answers checked; Probes the number
	// of (answer, entry, session) readings made.
	Answers int `json:"answers"`
	Probes  int `json:"probes"`
	// Violations are readings that no longer give the user's answer.
	Violations []RegressionFinding `json:"violations"`
	// Unverifiable are answers that cannot be checked: their group has no
	// live entry, their dimension is unknown, or they name no session.
	Unverifiable []RegressionFinding `json:"unverifiable"`
	// Expired are readings stopped by the entry's time, Undetermined those
	// stopped in the other dimension first: the answer's own dimension could
	// not be read there. Both are reported, not failures.
	Expired      []RegressionFinding `json:"expired"`
	Undetermined []RegressionFinding `json:"undetermined"`
	// Superseded counts probes skipped because a later user answer of the
	// opposite kind reaches the same session.
	Superseded int `json:"superseded"`
}

// RegressionFinding is one answer at one session.
type RegressionFinding struct {
	Event   string               `json:"event"`
	Group   string               `json:"group"`
	Entry   string               `json:"entry,omitempty"`
	Type    string               `json:"type"`
	Session *settle.SessionFacts `json:"session,omitempty"`
	Expect  string               `json:"expect"`
	Got     string               `json:"got,omitempty"`
	// Why says why an unverifiable answer could not be checked.
	Why string `json:"why,omitempty"`
}

// answer is one standard answer with the sessions it names. why is set when
// the answer cannot be checked at all.
type answer struct {
	ev     settle.ApplicabilityLogEvent
	dim    settle.CorrectionDimension
	probes []settle.SessionFacts
	why    string
}

// Reasons an answer cannot be checked.
const (
	whyGroupGone        = "no live entry in the group"
	whyUnknownDimension = "unknown dimension"
	whyNoSession        = "names no session"
)

// Synthetic coordinates for the sessions an answer implies but does not
// name: a project under a bare system, and a system other than the
// assistant's own.
const (
	probeProject = "exit-audit-probe-project"
	probeSystem  = "exit-audit-probe-system"
)

func (a *auditor) regression() RegressionReport {
	r := RegressionReport{
		Violations:   make([]RegressionFinding, 0),
		Unverifiable: make([]RegressionFinding, 0),
		Expired:      make([]RegressionFinding, 0),
		Undetermined: make([]RegressionFinding, 0),
	}
	byGroup := map[string][]int{}
	var order []string
	for i, ev := range a.in.Log {
		g := strings.TrimSpace(ev.Group)
		if g == "" || ev.By == settle.ApplicabilityByPeriodic {
			continue
		}
		if _, ok := byGroup[g]; !ok {
			order = append(order, g)
		}
		byGroup[g] = append(byGroup[g], i)
	}
	sort.Strings(order)
	by := gradeIndex(a.in.Log)
	for _, g := range order {
		answers := a.answers(byGroup[g], by)
		r.Answers += len(answers)
		ids := a.groups[g]
		carrierBacking := a.carriers[g]
		for i, an := range answers {
			base := RegressionFinding{Event: strings.TrimSpace(an.ev.ID), Group: g, Type: string(an.ev.Type), Expect: expectOf(an.ev.Type)}
			why := an.why
			if why == "" && len(ids) == 0 && len(carrierBacking) == 0 {
				why = whyGroupGone
			}
			if why != "" {
				if len(an.probes) == 0 {
					f := base
					f.Why = why
					r.Unverifiable = append(r.Unverifiable, f)
				}
				for _, p := range an.probes {
					f := base
					f.Session, f.Why = sessionCopy(p), why
					r.Unverifiable = append(r.Unverifiable, f)
				}
				continue
			}
			for _, p := range an.probes {
				if supersededAt(answers[i+1:], an, p) {
					r.Superseded++
					continue
				}
				for _, id := range ids {
					r.Probes++
					m := a.match(a.live(id), p)
					f := base
					f.Entry, f.Session, f.Got = id, sessionCopy(p), gotOf(m)
					switch verdict(an, m) {
					case verdictViolation:
						r.Violations = append(r.Violations, f)
					case verdictExpired:
						r.Expired = append(r.Expired, f)
					case verdictUndetermined:
						r.Undetermined = append(r.Undetermined, f)
					}
				}
				if len(ids) == 0 && len(carrierBacking) > 0 {
					r.Probes++
					m := settle.MatchClaims(a.membersReading(g, a.liveEntries(carrierBacking)), p)
					f := base
					f.Entry, f.Session, f.Got = g, sessionCopy(p), gotOf(m)
					switch verdict(an, m) {
					case verdictViolation:
						r.Violations = append(r.Violations, f)
					case verdictExpired:
						r.Expired = append(r.Expired, f)
					case verdictUndetermined:
						r.Undetermined = append(r.Undetermined, f)
					}
				}
			}
		}
	}
	return r
}

const (
	verdictHolds        = "holds"
	verdictViolation    = "violation"
	verdictExpired      = "expired"
	verdictUndetermined = "undetermined"
)

// verdict judges one reading against an answer in the answer's own
// dimension only. "Not applicable here" holds when that dimension stops the
// entry here; "applies here too" holds when the entry is shown with that
// dimension proven, and is undetermined when it is shown only because that
// dimension could not be read at the session. A stop for the entry's time is
// reported apart, and a stop in the other dimension leaves the answer's own
// dimension unread.
func verdict(an answer, m settle.MatchResult) string {
	if m.Shown {
		if an.ev.Type == settle.ApplicabilityNotHere {
			return verdictViolation
		}
		if an.dim == settle.CorrectionDimensionPlace && m.PlaceUnverified || an.dim == settle.CorrectionDimensionActor && m.ActorUnverified {
			return verdictUndetermined
		}
		return verdictHolds
	}
	if m.Reason == settle.HideExpired {
		return verdictExpired
	}
	if !sameDimension(an.dim, m.Reason) {
		return verdictUndetermined
	}
	if an.ev.Type == settle.ApplicabilityHereToo {
		return verdictViolation
	}
	return verdictHolds
}

func sessionCopy(p settle.SessionFacts) *settle.SessionFacts { return &p }

func expectOf(t settle.ApplicabilityCorrectionType) string {
	if t == settle.ApplicabilityNotHere {
		return "hidden"
	}
	return "shown"
}

func gotOf(m settle.MatchResult) string {
	if m.Shown {
		return "shown"
	}
	return "hidden:" + string(m.Reason)
}

// sameDimension says whether a hide reason belongs to the answer's
// dimension: an "applies here too" for a place is only contradicted by a
// place reason, one for an actor only by an actor reason.
func sameDimension(dim settle.CorrectionDimension, why settle.HideReason) bool {
	switch why {
	case settle.HidePlaceMismatch, settle.HidePlaceCorrected:
		return dim == settle.CorrectionDimensionPlace
	case settle.HideActorMismatch, settle.HideActorCorrected:
		return dim == settle.CorrectionDimensionActor
	}
	return false
}

// answers are the group's user events still in force, in file order, with
// their sessions. Revoke chains resolve as the replay resolves them
// (settle.ApplicabilityLogRevoked); a reading revoke of a user event has no
// effect. Reading events are never an answer. An answer whose dimension the
// replay would ignore, or that names no session, is kept with why set.
func (a *auditor) answers(idx []int, by map[string]settle.ApplicabilityLogBy) []answer {
	var evs []settle.ApplicabilityLogEvent
	for _, i := range idx {
		ev := a.in.Log[i]
		if ev.By == settle.ApplicabilityByReading && ev.Type == settle.ApplicabilityRevoke && by[strings.TrimSpace(ev.Revokes)] == settle.ApplicabilityByUser {
			continue
		}
		evs = append(evs, ev)
	}
	revoked := settle.ApplicabilityLogRevoked(evs)
	var places []settle.Place
	for _, ev := range evs {
		if ev.Place != nil {
			places = append(places, *ev.Place)
		}
	}
	var out []answer
	for i, ev := range evs {
		if revoked[i] || ev.By != settle.ApplicabilityByUser {
			continue
		}
		if ev.Type != settle.ApplicabilityNotHere && ev.Type != settle.ApplicabilityHereToo {
			continue
		}
		dim, ok := settle.ApplicabilityLogDimension(ev)
		if !ok {
			out = append(out, answer{ev: ev, why: whyUnknownDimension})
			continue
		}
		an := answer{ev: ev, dim: dim, probes: a.probes(ev, dim, places)}
		if len(an.probes) == 0 {
			an.why = whyNoSession
		}
		out = append(out, an)
	}
	return out
}

// knownActors are the four actor roles, in a fixed order.
var knownActors = []settle.ActorRole{settle.ActorMain, settle.ActorLeader, settle.ActorWorker, settle.ActorBackground}

// mainSession is the user's main conversation in system with the actor left
// unknown.
func (a *auditor) mainSession(system string) settle.SessionFacts {
	return settle.SessionFacts{Place: settle.Place{System: system}, MainConversation: true, Now: a.today}
}

// placeSessions are the sessions a named place stands for. A bare system is
// read as its main conversation and as a project in it (a session at a
// system alone has no place to judge by); any other place as itself.
func (a *auditor) placeSessions(p settle.Place) []settle.SessionFacts {
	if strings.TrimSpace(p.Space) == "" && strings.TrimSpace(p.Project) == "" && strings.TrimSpace(p.Task) == "" {
		sys := strings.TrimSpace(p.System)
		if sys == "" {
			return nil
		}
		return []settle.SessionFacts{
			a.mainSession(sys),
			{Place: settle.Place{System: sys, Project: probeProject}, Now: a.today},
		}
	}
	return []settle.SessionFacts{{Place: p, Now: a.today}}
}

// probes are the sessions an answer names, with the other dimension left
// unknown so that it neither stops nor lets through. A place answer names
// its place; a whole-dimension place answer names the main conversation,
// every place the group's events name and a project in another system. An
// actor answer names that actor at no known place; a whole-dimension one
// every actor.
func (a *auditor) probes(ev settle.ApplicabilityLogEvent, dim settle.CorrectionDimension, places []settle.Place) []settle.SessionFacts {
	var out []settle.SessionFacts
	seen := map[string]bool{}
	add := func(fs ...settle.SessionFacts) {
		for _, f := range fs {
			k := sessionKey(f)
			if !seen[k] {
				seen[k] = true
				out = append(out, f)
			}
		}
	}
	if dim == settle.CorrectionDimensionActor {
		if ev.All {
			for _, r := range knownActors {
				add(settle.SessionFacts{Actor: r, Now: a.today})
			}
			return out
		}
		if r := settle.ActorRole(strings.ToLower(strings.TrimSpace(string(ev.Actor)))); r != "" {
			add(settle.SessionFacts{Actor: r, Now: a.today})
		}
		return out
	}
	if ev.All {
		add(a.mainSession(settle.SystemPersona))
		for _, p := range places {
			add(a.placeSessions(p)...)
		}
		add(settle.SessionFacts{Place: settle.Place{System: probeSystem, Project: probeProject}, Now: a.today})
		return out
	}
	if ev.Place != nil {
		add(a.placeSessions(*ev.Place)...)
	}
	return out
}

func sessionKey(f settle.SessionFacts) string {
	main := ""
	if f.MainConversation {
		main = "main"
	}
	return strings.Join([]string{
		strings.ToLower(strings.TrimSpace(f.Place.System)), strings.TrimSpace(f.Place.Space),
		strings.TrimSpace(f.Place.Project), strings.TrimSpace(f.Place.Task), main, string(f.Actor),
	}, "\x1f")
}

// supersededAt says whether a later answer of the opposite kind in the same
// dimension reaches session p: the user changed their mind there. A
// whole-dimension answer reaches every session; a place answer reaches the
// places it covers on the place line (settle.PlaceCovers), and a later
// "applies here too" also reaches the main conversation of its system
// when the earlier answer excluded every place (settle.PlaceSameLine); an
// actor answer reaches its actor.
func supersededAt(later []answer, an answer, p settle.SessionFacts) bool {
	for _, l := range later {
		if l.why == whyUnknownDimension || l.dim != an.dim || l.ev.Type == an.ev.Type {
			continue
		}
		if l.ev.All {
			return true
		}
		if l.dim == settle.CorrectionDimensionActor {
			if strings.EqualFold(strings.TrimSpace(string(l.ev.Actor)), strings.TrimSpace(string(p.Actor))) {
				return true
			}
			continue
		}
		if l.ev.Place == nil {
			continue
		}
		if settle.PlaceCovers(*l.ev.Place, p.Place) {
			return true
		}
		// In the main conversation a later "applies here too" anywhere in its
		// system lifts an earlier exclusion of every place, as the match lifts
		// it there; an exclusion of a named place is lifted only where the
		// later place covers the session (above).
		if p.MainConversation && an.ev.All && l.ev.Type == settle.ApplicabilityHereToo && settle.PlaceSameLine(*l.ev.Place, p.Place) {
			return true
		}
	}
	return false
}
