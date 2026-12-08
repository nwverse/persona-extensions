package exitaudit

import (
	"strings"
	"unicode"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// ExitReport is one exit's findings.
type ExitReport struct {
	Name string `json:"name"`
	// Lines and Bytes are measured on the lines as carried: each line's
	// bytes plus one for its line break. Room is the exit's budget.
	Lines int `json:"lines"`
	Bytes int `json:"bytes"`
	Room  int `json:"room,omitempty"`
	// Checked counts the lines read; Unchecked lists the lines that rest on
	// entries none of which is live, and empty lines: nothing could be read
	// for them.
	Checked   int      `json:"checked"`
	Unchecked []string `json:"unchecked"`
	// Mismatch lists lines the readings do not let through at this exit's
	// session for a place or actor reason.
	Mismatch []LineFinding `json:"mismatch"`
	// MemberDetail lists, for lines resting on several entries, the members
	// that would be hidden here read alone. It is reported, not a failure.
	MemberDetail []LineFinding `json:"member_detail"`
	// Expired lists lines past their time here.
	Expired []LineFinding `json:"expired"`
	// Dangling lists lines carrying a place reference that names no place;
	// DanglingMarked those that carry one with the unresolved-place note.
	Dangling       []LineFinding `json:"dangling"`
	DanglingMarked []LineFinding `json:"dangling_marked"`
	// ConditionDropped lists lines whose entry, or a member entry of a line
	// resting on several, has a situation or an exception the line does not
	// carry.
	ConditionDropped []LineFinding `json:"condition_dropped"`
	// NoEntry lists the lines that rest on no curated entry (fixed hints,
	// indexes, a project's relation skeleton, the contacts line): nothing is
	// read for them, and they are checked for dangling references only.
	NoEntry []string `json:"no_entry"`
}

// LineFinding is one line and why it was listed.
type LineFinding struct {
	Line    string   `json:"line"`
	Entries []string `json:"entries,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Detail  string   `json:"detail,omitempty"`
}

func newExitReport(x Exit) ExitReport {
	return ExitReport{
		Name:             x.Name,
		Room:             x.Room,
		Mismatch:         make([]LineFinding, 0),
		MemberDetail:     make([]LineFinding, 0),
		Unchecked:        make([]string, 0),
		Expired:          make([]LineFinding, 0),
		Dangling:         make([]LineFinding, 0),
		DanglingMarked:   make([]LineFinding, 0),
		ConditionDropped: make([]LineFinding, 0),
		NoEntry:          make([]string, 0),
	}
}

func (a *auditor) exit(x Exit) ExitReport {
	r := newExitReport(x)
	f := x.Facts
	if strings.TrimSpace(f.Now) == "" {
		f.Now = a.today
	}
	for _, l := range x.Lines {
		r.Lines++
		r.Bytes += len(l.Text) + 1
		if x.QuoteList {
			// A phrase the assistant must not quote is carried to be avoided,
			// not followed: it is counted, not read.
			continue
		}
		if strings.TrimSpace(l.Text) == "" {
			r.Unchecked = append(r.Unchecked, l.ID)
			continue
		}
		if strings.TrimSpace(l.ID) == "" && len(l.Entries) == 0 {
			r.NoEntry = append(r.NoEntry, l.Text)
		} else {
			a.checkLine(&r, l, f)
		}
		if p, marked := danglingPhrase(l.Text); p != "" {
			fd := LineFinding{Line: l.ID, Entries: liveIDs(a, l.Entries), Detail: p}
			if fd.Line == "" {
				fd.Line = l.Text
			}
			if marked {
				r.DanglingMarked = append(r.DanglingMarked, fd)
			} else {
				r.Dangling = append(r.Dangling, fd)
			}
		}
	}
	return r
}

// liveIDs keeps the ids of live entries, first seen first, without repeats.
func liveIDs(a *auditor, ids []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || a.live(id) == nil {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// hasMembers says whether an entry is read from its members: a class or an
// abstract entry with members.
func hasMembers(e *entry.Entry) bool {
	return (e.Grain == entry.Class || e.Grain == entry.Abstract) && len(e.Members) > 0
}

// checkLine reads a line at the exit's session the way the exit reads it. A
// line that is a curated entry without members is read through that entry.
// A class or abstract entry with members, and any other line, is read from
// the live entries under it with settle.ReadClaimsMembers (two levels deep,
// as settle reads them); each member's own reading is listed beside it for
// reference. A line with no live entry to read is unchecked.
func (a *auditor) checkLine(r *ExitReport, l Line, f settle.SessionFacts) {
	id := strings.TrimSpace(l.ID)
	self := a.live(id)
	if self != nil && !hasMembers(self) {
		r.Checked++
		judge(r, l, []string{id}, a.match(self, f))
		a.conditions(r, l, []*entry.Entry{self})
		return
	}
	var ids []string
	if self != nil {
		ids = liveIDs(a, self.Members)
	} else {
		ids = liveIDs(a, l.Entries)
	}
	if len(ids) == 0 {
		r.Unchecked = append(r.Unchecked, l.ID)
		return
	}
	r.Checked++
	tops := make([]*entry.Entry, 0, len(ids))
	for _, mid := range ids {
		tops = append(tops, a.live(mid))
	}
	judge(r, l, ids, settle.MatchClaims(a.membersReading(id, tops), f))
	if self != nil {
		// The line is the entry's own text: its own conditions must be on it.
		a.conditions(r, l, []*entry.Entry{self})
	} else {
		a.conditions(r, l, tops)
	}
	var alone []string
	for _, m := range tops {
		if res := a.match(m, f); !res.Shown {
			alone = append(alone, m.ID+":"+string(res.Reason))
		}
	}
	if len(alone) > 0 {
		r.MemberDetail = append(r.MemberDetail, LineFinding{Line: l.ID, Entries: ids, Detail: strings.Join(alone, ",")})
	}
}

// membersReading reads a line from its live members with
// settle.ReadClaimsMembers, each member carrying its own entry: whether a
// member is a fact about the user's person is settle's to read from that
// entry, not set here.
func (a *auditor) membersReading(id string, tops []*entry.Entry) settle.ClaimsReading {
	ctx := a.in.Base
	ctx.ID = id
	ctx.Corrections = a.corrections(id)
	members := make([]settle.ClaimsMember, 0, len(tops))
	for _, m := range tops {
		members = append(members, a.member(m, 1))
	}
	return settle.ReadClaimsMembers(members, ctx)
}

// memberDepth is how deep members are read, as settle reads them.
const memberDepth = 2

// member is one live member with its own entry and corrections and, above
// the last level, its live members.
func (a *auditor) member(e *entry.Entry, depth int) settle.ClaimsMember {
	m := settle.ClaimsMember{Entry: e, Born: bornOf(e), Corrections: a.corrections(e.ID)}
	if depth < memberDepth {
		for _, sid := range liveIDs(a, e.Members) {
			m.Members = append(m.Members, a.member(a.live(sid), depth+1))
		}
	}
	return m
}

// judge files a line's reading: hidden for a place or actor reason is a
// mismatch, hidden for its time is expired.
func judge(r *ExitReport, l Line, ids []string, m settle.MatchResult) {
	switch {
	case m.Shown:
	case m.Reason == settle.HideExpired:
		r.Expired = append(r.Expired, LineFinding{Line: l.ID, Entries: ids, Reason: string(m.Reason), Detail: m.Detail})
	default:
		r.Mismatch = append(r.Mismatch, LineFinding{Line: l.ID, Entries: ids, Reason: string(m.Reason), Detail: m.Detail})
	}
}

// conditions lists the entries whose conditions the line drops.
func (a *auditor) conditions(r *ExitReport, l Line, es []*entry.Entry) {
	for _, e := range es {
		if missing := droppedConditions(e, l.Text); missing != "" {
			r.ConditionDropped = append(r.ConditionDropped, LineFinding{Line: l.ID, Entries: []string{e.ID}, Detail: missing})
		}
	}
}

// droppedConditions names the entry's condition fields (situation,
// exception, situations) that are set but not carried by the line, compared
// without spacing and punctuation. A condition the line carries cut short or
// in other words is listed too: the check errs toward listing.
func droppedConditions(e *entry.Entry, text string) string {
	line := squash(text)
	var missing []string
	conds := []struct{ name, value string }{{"situation", e.Situation}, {"exception", e.Exception}}
	for _, s := range e.Situations {
		conds = append(conds, struct{ name, value string }{"situations", s})
	}
	for _, c := range conds {
		v := squash(c.value)
		if v != "" && !strings.Contains(line, v) && !contains(missing, c.name) {
			missing = append(missing, c.name)
		}
	}
	return strings.Join(missing, ",")
}

// squash lower-cases s and drops spacing and punctuation.
func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func squash(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// danglingPhrases are place references that name no place once a line is
// read outside the session it was said in: the extraction prompt's list and
// their close variants. Latin phrases match as whole words only. This is the
// audit's only copy of the list.
var danglingPhrases = []string{
	"本系统", "这个系统", "该系统",
	"这个工作区", "本工作区", "该工作区", "当前工作区",
	"这个项目", "本项目", "该项目", "当前项目",
	"在任务中", "这个任务", "本任务", "当前任务",
	"这里",
	"本仓库", "这个仓库", "当前仓库", "这台机器", "当前环境",
	"this system", "this workspace", "the current workspace",
	"this project", "the current project",
	"in this task", "this task", "the current task",
	"this repo", "this repository", "this machine",
	"here",
}

// unresolvedNotes are the notes the extraction appends after a place
// reference it could not resolve. A line carrying one still has a dangling
// reference.
var unresolvedNotes = []string{"（出处不明）", "(source place unspecified)", "（出典不明）", "(출처 불명)"}

// danglingPhrase returns the first dangling place reference in text and
// whether the text carries the unresolved-place note. The note is looked for
// on its own and without regard to case: a line carrying it has a dangling
// reference even when the reference is not on the list, and the note itself
// is then returned.
func danglingPhrase(text string) (string, bool) {
	low := strings.ToLower(text)
	note := ""
	for _, n := range unresolvedNotes {
		if strings.Contains(low, strings.ToLower(n)) {
			note = n
			break
		}
	}
	for _, p := range danglingPhrases {
		if containsPhrase(low, p) {
			return p, note != ""
		}
	}
	if note != "" {
		return note, true
	}
	return "", false
}

// containsPhrase finds p in s; a phrase starting or ending with a Latin
// letter must not touch another letter or digit on that side.
func containsPhrase(s, p string) bool {
	for from := 0; ; {
		i := strings.Index(s[from:], p)
		if i < 0 {
			return false
		}
		i += from
		j := i + len(p)
		if (!asciiWordByte(p[0]) || i == 0 || !asciiWordByte(s[i-1])) && (!asciiWordByte(p[len(p)-1]) || j == len(s) || !asciiWordByte(s[j])) {
			return true
		}
		from = i + 1
	}
}

func asciiWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
