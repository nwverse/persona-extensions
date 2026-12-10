package ui

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/pluginkit/spaces/kernel"
)

// soonDays is how many days ahead a date counts as due soon: today and the next seven days.
const soonDays = 7

// attentionRows is the most entities the attention section of the overview lists.
const attentionRows = 5

// concern is an entry still open whose date needs attention: past (overdue) or within soonDays (due soon). The
// date is the entry's next date (see nextDate); prop names it.
type concern struct {
	sp   *kernel.Space
	e    *kernel.Entity
	t    *kernel.Type
	prop kernel.Prop
	day  string // the date, time.DateOnly
	left int    // days from today to day: negative when overdue
}

func (c concern) overdue() bool { return c.left < 0 }

// concernsIn are the entries (entities) of the space that need attention, the most urgent first: those whose status
// is in phase todo or doing and whose next date (see nextDate) is before today or at most soonDays after it. Today is
// the day of now in loc. Entities without a flow, done or dropped ones, and those with no date set never need
// attention. The rule is derived from the schema alone: nothing is stored, so every space and template has it.
func concernsIn(sp *kernel.Space, w *kernel.World, now time.Time, loc *time.Location) []concern {
	local := now.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	var out []concern
	for _, t := range sp.Types {
		if t == nil || len(t.Flow) == 0 {
			continue
		}
		var dates []kernel.Prop
		for _, p := range t.Props {
			if p.Kind == kernel.KindDate {
				dates = append(dates, p)
			}
		}
		if len(dates) == 0 {
			continue
		}
		for _, e := range sp.Entities {
			if e == nil || e.Type != t.Key {
				continue
			}
			if ph := phaseOf(w, e); ph != string(kernel.Todo) && ph != string(kernel.Doing) {
				continue
			}
			best, found := nextDate(w, e, dates, today)
			if found && best.left <= soonDays {
				best.sp, best.e, best.t = sp, e, t
				out = append(out, best)
			}
		}
	}
	sortConcerns(out)
	return out
}

// nextDate is the date of the entity that matters now, among its date properties that are set: the earliest that is
// today or later, or, when every one has passed, the latest. A start date that has passed thus gives way to the end
// or due date still ahead (a trip under way is not late), and an entry is overdue only when all its dates are behind
// it, by the last of them. The concern it gives has only prop, day and left set.
func nextDate(w *kernel.World, e *kernel.Entity, dates []kernel.Prop, today time.Time) (concern, bool) {
	var ahead, past concern
	var hasAhead, hasPast bool
	for _, p := range dates {
		s, _ := w.Value(e, p.Key).(string)
		d, err := time.Parse(time.DateOnly, s)
		if err != nil {
			continue
		}
		cn := concern{prop: p, day: s, left: int(d.Sub(today).Hours() / 24)}
		switch {
		case cn.left >= 0 && (!hasAhead || cn.left < ahead.left):
			ahead, hasAhead = cn, true
		case cn.left < 0 && (!hasPast || cn.left > past.left):
			past, hasPast = cn, true
		}
	}
	if hasAhead {
		return ahead, true
	}
	return past, hasPast
}

// sortConcerns orders concerns by their date, the earliest first; on the same day the one changed last comes first,
// then by id, so the order never depends on map or slice accidents.
func sortConcerns(set []concern) {
	slices.SortStableFunc(set, func(a, b concern) int {
		if n := cmp.Compare(a.left, b.left); n != 0 {
			return n
		}
		if n := b.e.Updated.Compare(a.e.Updated); n != 0 {
			return n
		}
		return cmp.Compare(a.e.ID, b.e.ID)
	})
}

// dueText says in everyday words how far a concern's date is: past by n days, today, tomorrow, or n days away.
func dueText(left int) string {
	switch {
	case left < 0:
		return fmt.Sprintf("已过 %d 天", -left)
	case left == 0:
		return "今天到期"
	case left == 1:
		return "明天到期"
	}
	return fmt.Sprintf("还有 %d 天", left)
}

// dueBadge is the badge of a concern: danger when overdue, caution when due soon. A badge takes a tone, never a
// color, so it reads the same on every client.
func dueBadge(cn concern) *wire.Badge {
	tone := wire.ToneCaution
	if cn.overdue() {
		tone = wire.ToneDanger
	}
	return &wire.Badge{Text: dueText(cn.left), Tone: tone}
}

// concernRow is the row of a concern: the entry's title, where it is (the prefix: the space on the card, nothing on
// the overview), its category, status and the date field, the due badge, and the page that opens the entry.
func concernRow(cn concern, prefix string) wire.Component {
	sub := cn.t.Name
	if prefix != "" {
		sub = prefix + " · " + sub
	}
	if cn.e.Status != "" {
		sub += " · " + cn.e.Status
	}
	sub += " · " + cn.prop.Name + " " + cn.day
	return wire.Component{
		Type: wire.ComponentRow, Icon: iconName(cn.t.Icon), Title: cut(cn.e.Title, maxTitle), Subtitle: cut(sub, maxText),
		Badge:  dueBadge(cn),
		Action: ext.Open("open:"+cn.e.ID, PageUI, state{S: cn.sp.ID, E: cn.e.ID}, cn.e.Title),
	}
}

// attention is the overview's section of the entries that need attention, the most urgent attentionRows of them,
// with a footer that counts them all; false when none does, so the overview shows no placeholder.
func (c *ctx) attention() (wire.Section, bool) {
	set := concernsIn(c.sp, c.w, c.now, c.loc)
	if len(set) == 0 {
		return wire.Section{}, false
	}
	footer := attentionFooter(set)
	if len(set) > attentionRows {
		set = set[:attentionRows]
	}
	items := []wire.Component{}
	for _, cn := range set {
		items = append(items, concernRow(cn, ""))
	}
	return wire.Section{Title: "需要关注", Items: items, Footer: footer}, true
}

// attentionFooter counts the concerns: how many are past their date and how many fall within the next soonDays days.
func attentionFooter(set []concern) string {
	overdue := 0
	for _, cn := range set {
		if cn.overdue() {
			overdue++
		}
	}
	soon := len(set) - overdue
	switch {
	case overdue == 0:
		return fmt.Sprintf("接下来 %d 天内到期 %d 条。", soonDays, soon)
	case soon == 0:
		return fmt.Sprintf("已过期 %d 条，排在最前面。", overdue)
	}
	return fmt.Sprintf("已过期 %d 条排在前面，接下来 %d 天内到期 %d 条。", overdue, soonDays, soon)
}
