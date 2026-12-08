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
	// Checked counts the lines read; Unchecked lists the lines with no live
	// curated entry under them, which nothing could be read for. The
	// readings fit this exit only when Mismatch and Unchecked are both empty.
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
	// ConditionDropped lists one-entry lines whose entry has a situation or
	// an exception the line does not carry.
	ConditionDropped []LineFinding `json:"condition_dropped"`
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
	}
}

func (a *auditor) exit(x Exit) ExitReport {
	r := newExitReport(x)
	f := x.Facts
	if strings.TrimSpace(f.Now) == "" {
		f.Now = a.today
	}
	for _, l := range x.Lines {
		if l.Text == "" {
			continue
		}
		r.Lines++
		r.Bytes += len(l.Text) + 1
		a.checkLine(&r, l, f)
		if p, marked := danglingPhrase(l.Text); p != "" {
			fd := LineFinding{Line: l.ID, Entries: liveIDs(a, l.Entries), Detail: p}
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

// checkLine reads a line at the exit's session the way the exit reads it: a
// line that is a curated entry through that entry, any other line through
// the combined reading of the live entries it rests on
// (settle.ReadClaimsMembers). The members' own readings are listed beside
// it for reference.
func (a *auditor) checkLine(r *ExitReport, l Line, f settle.SessionFacts) {
	id := strings.TrimSpace(l.ID)
	if e := a.live(id); e != nil {
		r.Checked++
		judge(r, l, []string{id}, a.match(e, f))
		if missing := droppedConditions(e, l.Text); missing != "" {
			r.ConditionDropped = append(r.ConditionDropped, LineFinding{Line: l.ID, Entries: []string{id}, Detail: missing})
		}
		return
	}
	ids := liveIDs(a, l.Entries)
	if len(ids) == 0 {
		r.Unchecked = append(r.Unchecked, l.ID)
		return
	}
	r.Checked++
	members := make([]settle.ClaimsMember, 0, len(ids))
	for _, mid := range ids {
		e := a.live(mid)
		members = append(members, settle.ClaimsMember{Entry: e, Born: bornOf(e), Corrections: a.corrections(mid)})
	}
	ctx := a.in.Base
	ctx.ID = id
	ctx.Corrections = a.corrections(id)
	judge(r, l, ids, settle.MatchClaims(settle.ReadClaimsMembers(members, ctx), f))
	var alone []string
	for _, mid := range ids {
		if m := a.match(a.live(mid), f); !m.Shown {
			alone = append(alone, mid+":"+string(m.Reason))
		}
	}
	if len(alone) > 0 {
		r.MemberDetail = append(r.MemberDetail, LineFinding{Line: l.ID, Entries: ids, Detail: strings.Join(alone, ",")})
	}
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

// droppedConditions names the entry's condition fields (situation,
// exception) that are set but not carried by the line, compared without
// spacing and punctuation.
func droppedConditions(e *entry.Entry, text string) string {
	line := squash(text)
	var missing []string
	for _, c := range []struct{ name, value string }{{"situation", e.Situation}, {"exception", e.Exception}} {
		v := squash(c.value)
		if v != "" && !strings.Contains(line, v) {
			missing = append(missing, c.name)
		}
	}
	return strings.Join(missing, ",")
}

// squash lower-cases s and drops spacing and punctuation.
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
	"this system", "this workspace", "the current workspace",
	"this project", "the current project",
	"in this task", "this task", "the current task",
	"here",
}

// unresolvedNotes are the notes the extraction appends after a place
// reference it could not resolve. A line carrying one still has a dangling
// reference.
var unresolvedNotes = []string{"（出处不明）", "(source place unspecified)", "（出典不明）", "(출처 불명)"}

// danglingPhrase returns the first dangling place reference in text and
// whether the text carries the unresolved-place note.
func danglingPhrase(text string) (string, bool) {
	low := strings.ToLower(text)
	for _, p := range danglingPhrases {
		if !containsPhrase(low, p) {
			continue
		}
		for _, n := range unresolvedNotes {
			if strings.Contains(text, n) {
				return p, true
			}
		}
		return p, false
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
