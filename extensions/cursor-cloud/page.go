package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	pageStep      = 50
	maxShown      = 250
	maxPages      = 6
	maxViewItems  = 280 // below wire.ItemsMost with room for headers and buttons
	maxTextItems  = 40
	convMessages  = 12
	convItemsMost = 120
	cardRecent    = 3
)

type pageState struct {
	Mode string `json:"m,omitempty"`
	ID   string `json:"i,omitempty"`
	Show int    `json:"n,omitempty"`
}

func readState(r *ext.UIRequest) (pageState, error) {
	var st pageState
	if err := r.DecodeState(&st); err != nil || (st.ID != "" && validID(st.ID) != nil) || st.Show < 0 || st.Show > maxShown || (st.Mode != "" && st.Mode != "detail") {
		return pageState{}, errors.New("invalid page state")
	}
	if st.Mode == "detail" && st.ID == "" {
		return pageState{}, errors.New("invalid page state")
	}
	return st, nil
}

func (a *app) render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	switch r.Contribution {
	case "", pageUI:
	case cardUI:
		return a.card(ctx, r), nil
	default:
		return nil, ext.NoContribution(r.Contribution)
	}
	st, err := readState(r)
	if err != nil {
		return nil, err
	}
	return a.page(ctx, r, st)
}

func (a *app) action(ctx context.Context, r *ext.UIRequest) (*wire.ActionResult, error) {
	st, err := readState(r)
	if err != nil {
		return nil, err
	}
	t := textsFor(r.Locale)
	switch r.Action {
	case "refresh":
	case "more":
		st.Show = min(maxShown, max(st.Show, pageStep)+pageStep)
	case "detail":
		if err := validID(r.Values["id"]); err != nil {
			return nil, err
		}
		st.Mode, st.ID = "detail", r.Values["id"]
	case "back":
		st.Mode, st.ID = "", ""
	case "stop", "delete":
		if st.Mode != "detail" {
			return nil, errors.New("open an agent first")
		}
		raw, _ := json.Marshal(idArgs{ID: st.ID})
		if _, err := a.doAction(ctx, "ui-"+r.Action+":"+randomID(), "cursorcloud_"+r.Action, raw); err != nil {
			return nil, a.scrub(err)
		}
		if r.Action == "delete" {
			st.Mode, st.ID = "", ""
			v, err := a.page(ctx, r, st)
			return &wire.ActionResult{View: v, Toast: t.deleted}, err
		}
		v, err := a.page(ctx, r, st)
		return &wire.ActionResult{View: v, Toast: t.stopped}, err
	default:
		return nil, fmt.Errorf("unknown page action %q", r.Action)
	}
	v, err := a.page(ctx, r, st)
	return &wire.ActionResult{View: v}, err
}

func notice(title, text string) *wire.View {
	return &wire.View{Title: title, Sections: []wire.Section{{Items: []wire.Component{{Type: wire.ComponentEmpty, Title: clipText(text, wire.StringMost)}}}}}
}

// setupView is what the page and the card show before a key is saved: what to do, in steps, and where. The card keeps
// to the short version with the two links.
func setupView(t *texts, card bool) *wire.View {
	links := []wire.Component{
		{Type: wire.ComponentLink, Key: "dashboard", Title: t.openDashboard, URL: dashboardURL},
		{Type: wire.ComponentLink, Key: "docs", Title: t.openDocs, URL: docsURL},
	}
	head := wire.Component{Type: wire.ComponentEmpty, Key: "setup", Title: t.setupTitle, Detail: t.missingKey, Icon: "settings"}
	if card {
		return &wire.View{Title: t.title, Sections: []wire.Section{{Key: "setup", Items: append([]wire.Component{head}, links...)}}}
	}
	head.Detail = t.setupDetail
	steps := make([]wire.Component, 0, len(t.setupStep))
	for i, step := range t.setupStep {
		steps = append(steps, wire.Component{Type: wire.ComponentText, Key: fmt.Sprintf("step-%d", i+1), Text: step})
	}
	return &wire.View{Title: t.title, Sections: []wire.Section{
		{Key: "setup", Items: []wire.Component{head}},
		{Key: "steps", Title: t.setupSteps, Items: steps},
		{Key: "links", Items: links},
	}}
}

func (a *app) page(ctx context.Context, r *ext.UIRequest, st pageState) (*wire.View, error) {
	t := textsFor(r.Locale)
	c, _ := a.api()
	if c.err != nil {
		return notice(t.title, c.redact(c.err.Error())), nil
	}
	if c.key == "" {
		return setupView(t, false), nil
	}
	if st.Mode == "detail" {
		return a.detail(ctx, r, st)
	}
	if st.Show == 0 {
		st.Show = pageStep
	}
	agents, more, err := a.recent(ctx, c, st.Show)
	if err != nil {
		return nil, a.scrub(err)
	}
	return listView(t, st, agents, more), nil
}

// recent reads up to n agents, newest first, following nextCursor; more reports whether Cursor has further pages.
func (a *app) recent(ctx context.Context, c *client, n int) ([]agent, bool, error) {
	var out []agent
	seen := map[string]bool{}
	cursor := ""
	for page := 0; page < maxPages && len(out) < n; page++ {
		res, err := c.list(ctx, min(100, n-len(out)), cursor, "")
		a.record(err)
		if err != nil {
			return nil, false, err
		}
		for _, ag := range res.Agents {
			if ag.ID == "" || seen[ag.ID] || len(out) == n {
				continue
			}
			seen[ag.ID] = true
			out = append(out, ag)
		}
		next := res.NextCursor
		if next == "" || next == cursor || validCursor(next) != nil || len(res.Agents) == 0 {
			return out, false, nil
		}
		cursor = next
	}
	return out, true, nil
}

func statusTone(status string) string {
	switch statusGroup(status) {
	case "running":
		return wire.ToneCaution
	case "finished":
		return wire.TonePositive
	case "attention":
		return wire.ToneDanger
	}
	return wire.ToneNeutral
}

func agentName(t *texts, ag agent) string {
	if name := clipText(oneLine(ag.Name), 200); name != "" {
		return name
	}
	if ag.ID != "" {
		return clipText(ag.ID, 200)
	}
	return t.unnamed
}

// repoLabel shortens https://github.com/owner/repo to owner/repo.
func repoLabel(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		if p := strings.Trim(u.Path, "/"); p != "" {
			return strings.TrimSuffix(p, ".git")
		}
	}
	return raw
}

func agentRow(t *texts, ag agent) wire.Component {
	var parts []string
	if ag.Source.Repository != "" {
		parts = append(parts, repoLabel(ag.Source.Repository))
	} else if ag.Source.PRURL != "" {
		parts = append(parts, repoLabel(ag.Source.PRURL))
	}
	if ag.Target.BranchName != "" {
		parts = append(parts, ag.Target.BranchName)
	}
	if ag.Target.PRURL != "" {
		parts = append(parts, "PR")
	}
	status := ag.Status
	if status == "" {
		status = "UNKNOWN"
	}
	return wire.Component{Type: wire.ComponentRow, Key: boundedKey("agent-", ag.ID), Title: agentName(t, ag),
		Subtitle: clipText(oneLine(strings.Join(parts, " · ")), 500),
		Badge:    &wire.Badge{Text: clipText(status, 40), Tone: statusTone(ag.Status)},
		Action:   &wire.Action{ID: "detail", Values: map[string]string{"id": ag.ID}}}
}

func listView(t *texts, st pageState, agents []agent, more bool) *wire.View {
	groups := map[string][]wire.Component{}
	for _, ag := range agents {
		if validID(ag.ID) != nil {
			continue
		}
		g := statusGroup(ag.Status)
		groups[g] = append(groups[g], agentRow(t, ag))
	}
	v := &wire.View{Title: t.title, State: ext.EncodeState(st)}
	v.Sections = append(v.Sections, wire.Section{Key: "actions", Items: []wire.Component{{Type: wire.ComponentButton, Title: t.refresh, Action: &wire.Action{ID: "refresh"}}}})
	for _, g := range []struct{ key, title string }{{"running", t.running}, {"attention", t.attention}, {"finished", t.finished}, {"other", t.other}} {
		if rows := groups[g.key]; len(rows) > 0 {
			v.Sections = append(v.Sections, wire.Section{Key: g.key, Title: fmt.Sprintf("%s (%d)", g.title, len(rows)), Items: rows})
		}
	}
	if len(v.Sections) == 1 {
		v.Sections[0].Items = append(v.Sections[0].Items, wire.Component{Type: wire.ComponentEmpty, Title: t.noAgents})
	}
	if more && st.Show < maxShown {
		last := &v.Sections[len(v.Sections)-1]
		last.More = &wire.More{Title: t.more, Action: wire.Action{ID: "more"}}
	}
	return v
}

func (a *app) detail(ctx context.Context, r *ext.UIRequest, st pageState) (*wire.View, error) {
	t := textsFor(r.Locale)
	c, _ := a.api()
	ag, err := c.agent(ctx, st.ID)
	a.record(err)
	if err != nil {
		return nil, a.scrub(err)
	}
	msgs, convErr := c.conversation(ctx, st.ID)
	if convErr != nil && !errors.Is(convErr, errNotFound) {
		a.record(convErr)
	}
	return detailView(t, st, ag, msgs, convErr), nil
}

func detailView(t *texts, st pageState, ag agent, msgs []message, convErr error) *wire.View {
	items := []wire.Component{
		{Type: wire.ComponentText, Text: clipText(t.status+": "+oneLine(ag.Status), wire.StringMost)},
	}
	if ag.Source.Repository != "" {
		line := t.repository + ": " + ag.Source.Repository
		if ag.Source.Ref != "" {
			line += " @ " + ag.Source.Ref
		}
		items = append(items, wire.Component{Type: wire.ComponentText, Text: clipText(oneLine(line), wire.StringMost)})
	}
	if ag.Target.BranchName != "" {
		items = append(items, wire.Component{Type: wire.ComponentText, Text: clipText(oneLine(t.branch+": "+ag.Target.BranchName), wire.StringMost)})
	}
	if ag.CreatedAt != "" {
		items = append(items, wire.Component{Type: wire.ComponentText, Text: clipText(oneLine(t.created+": "+ag.CreatedAt), wire.StringMost), Style: wire.TextStyleSecondary})
	}
	if link := safeLink(ag.Target.PRURL); link != "" {
		items = append(items, wire.Component{Type: wire.ComponentLink, Title: t.openPR, URL: link})
	}
	if link := safeLink(ag.Target.URL); link != "" {
		items = append(items, wire.Component{Type: wire.ComponentLink, Title: t.openCursor, URL: link})
	}
	items = append(items, wire.Component{Type: wire.ComponentButton, Title: t.refresh, Action: &wire.Action{ID: "refresh"}})
	if active(ag.Status) {
		items = append(items, wire.Component{Type: wire.ComponentButton, Title: t.stop, Action: &wire.Action{ID: "stop", Confirm: t.stopConfirm}})
	}
	items = append(items,
		wire.Component{Type: wire.ComponentButton, Title: t.delete, Action: &wire.Action{ID: "delete", Confirm: t.deleteConfirm}},
		wire.Component{Type: wire.ComponentButton, Title: t.back, Action: &wire.Action{ID: "back"}})
	v := &wire.View{Title: agentName(t, ag), State: ext.EncodeState(st), Sections: []wire.Section{{Key: "agent", Items: items}}}
	used := len(items)
	if strings.TrimSpace(ag.Summary) != "" {
		s := capComponents(textComponents(ag.Summary), maxTextItems)
		used += len(s)
		v.Sections = append(v.Sections, wire.Section{Key: "summary", Title: t.summary, Items: s})
	}
	conv := wire.Section{Key: "conversation", Title: t.conversation}
	limit := min(convItemsMost, maxViewItems-used)
	switch {
	case convErr != nil:
		conv.Items = []wire.Component{{Type: wire.ComponentText, Text: t.conversationError, Style: wire.TextStyleSecondary}}
	case len(msgs) == 0:
		conv.Items = []wire.Component{{Type: wire.ComponentEmpty, Title: t.noMessage}}
	default:
		for _, m := range msgs[max(0, len(msgs)-convMessages):] {
			who := t.agent
			if m.Type == "user_message" {
				who = t.you
			}
			conv.Items = append(conv.Items, wire.Component{Type: wire.ComponentText, Text: who, Style: wire.TextStyleSecondary})
			conv.Items = append(conv.Items, capComponents(textComponents(clipText(m.Text, 6000)), 12)...)
		}
		if len(conv.Items) > limit {
			conv.Items = conv.Items[len(conv.Items)-limit:]
		}
	}
	if len(conv.Items) > 0 && limit > 0 {
		v.Sections = append(v.Sections, conv)
	}
	return v
}

// card is the Overview card: counts by status over the latest agents and the most recent few with quick links.
func (a *app) card(ctx context.Context, r *ext.UIRequest) *wire.View {
	t := textsFor(r.Locale)
	c, _ := a.api()
	if c.err != nil {
		return notice(t.title, c.redact(c.err.Error()))
	}
	if c.key == "" {
		return setupView(t, true)
	}
	res, err := c.list(ctx, 100, "", "")
	a.record(err)
	if err != nil {
		return notice(t.title, clipText(c.redact(err.Error()), 500))
	}
	counts := map[string]int{}
	for _, ag := range res.Agents {
		counts[statusGroup(ag.Status)]++
	}
	stats := []wire.Stat{
		{Label: t.runningStat, Value: fmt.Sprint(counts["running"]), Tone: wire.ToneCaution},
		{Label: t.finishedStat, Value: fmt.Sprint(counts["finished"]), Tone: wire.TonePositive},
		{Label: t.attentionStat, Value: fmt.Sprint(counts["attention"]), Tone: wire.ToneDanger},
	}
	if counts["running"] == 0 {
		stats[0].Tone = wire.ToneNeutral
	}
	if counts["attention"] == 0 {
		stats[2].Tone = wire.ToneNeutral
	}
	items := []wire.Component{{Type: wire.ComponentStatGrid, Stats: stats}}
	if len(res.Agents) == 0 {
		items = append(items, wire.Component{Type: wire.ComponentEmpty, Title: t.noAgents})
	}
	for i, ag := range res.Agents {
		if i == cardRecent {
			break
		}
		row := agentRow(t, ag)
		row.Action = nil
		if link := safeLink(ag.Target.PRURL); link != "" {
			row.Action = &wire.Action{ID: "open", Open: link}
		} else if link := safeLink(ag.Target.URL); link != "" {
			row.Action = &wire.Action{ID: "open", Open: link}
		}
		items = append(items, row)
	}
	return &wire.View{Title: t.title, Sections: []wire.Section{{Title: fmt.Sprintf(t.latest, len(res.Agents)), Items: items}}}
}

func capComponents(items []wire.Component, n int) []wire.Component {
	if n <= 0 {
		return nil
	}
	if len(items) <= n {
		return items
	}
	items = items[:n]
	items[n-1].Text = clipText(items[n-1].Text, 1900) + " […]"
	return items
}

// textComponents splits text into text components of at most wire.StringMost characters, skipping blank lines.
func textComponents(text string) []wire.Component {
	var out []wire.Component
	for _, line := range strings.Split(text, "\n") {
		r := []rune(strings.TrimRight(line, "\r"))
		if strings.TrimSpace(string(r)) == "" {
			continue
		}
		for len(r) > 0 {
			n := min(len(r), wire.StringMost)
			out = append(out, wire.Component{Type: wire.ComponentText, Text: string(r[:n])})
			r = r[n:]
		}
	}
	return out
}

func boundedKey(prefix, id string) string {
	key := prefix + id
	if len(key) <= 128 {
		return key
	}
	sum := sha256.Sum256([]byte(id))
	return prefix + hex.EncodeToString(sum[:16])
}

func randomID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
