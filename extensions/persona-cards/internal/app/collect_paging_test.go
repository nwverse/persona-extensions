package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/persona-cards/internal/i18n"
	"github.com/nwverse/persona/sdk/go/wire"
)

// These tests reproduce the ranking crowding reported for the owner's history: a knowledge base whose ranked
// "chats" head is full of tracker entries (neither dm nor group) ahead of the real dm/group chats. Every entry,
// name and line here is invented synthetic data; nothing refers to a real chat or person.

type pagingListCall struct {
	kind   string
	limit  int
	offset int
	since  string
}

// pagingHub is a fake hub whose kb.list answers paginate the one ordered chat list, exactly like the wire contract
// (limit/offset, next_offset). It also answers kb.day for the chats the scan reads.
type pagingHub struct {
	t           *testing.T
	chats       []wire.KBEntry
	days        map[string]map[string]wire.KBDayResult
	listCalls   []pagingListCall
	dayCalls    []string
	foreverJunk bool
}

func newPagingHub(t *testing.T, chats []wire.KBEntry) *pagingHub {
	return &pagingHub{t: t, chats: chats, days: map[string]map[string]wire.KBDayResult{}}
}

func (h *pagingHub) Call(_ context.Context, method string, params, out any) error {
	switch method {
	case "kb.list":
		p, ok := params.(wire.KBListParams)
		if !ok {
			return fmt.Errorf("kb.list params type %T", params)
		}
		h.listCalls = append(h.listCalls, pagingListCall{kind: p.Kind, limit: p.Limit, offset: p.Offset, since: p.Since})
		res := out.(*wire.KBListResult)
		if p.Kind != "chats" {
			*res = wire.KBListResult{Items: []wire.KBEntry{}, Total: 0}
			return nil
		}
		if h.foreverJunk {
			// A hub that never reaches the end: every page is full of tracker entries and offset advances.
			limit := p.Limit
			if limit <= 0 {
				limit = pageKB
			}
			items := make([]wire.KBEntry, limit)
			for i := range items {
				items[i] = pagingJunkEntry(p.Offset + i)
			}
			next := p.Offset + len(items)
			*res = wire.KBListResult{Items: items, Total: -1, NextOffset: &next}
			return nil
		}
		start := p.Offset
		if start < 0 {
			start = 0
		}
		if start > len(h.chats) {
			start = len(h.chats)
		}
		end := start + p.Limit
		if p.Limit <= 0 || end > len(h.chats) {
			end = len(h.chats)
		}
		items := h.chats[start:end]
		*res = wire.KBListResult{Items: items, Total: len(h.chats)}
		if end < len(h.chats) {
			next := end
			res.NextOffset = &next
		}
		return nil
	case "kb.day":
		p, ok := params.(wire.KBDayParams)
		if !ok {
			return fmt.Errorf("kb.day params type %T", params)
		}
		h.dayCalls = append(h.dayCalls, p.ID)
		res := out.(*wire.KBDayResult)
		if d, ok := h.days[p.ID][p.Day]; ok {
			*res = d
			return nil
		}
		*res = wire.KBDayResult{Day: p.Day, Messages: []wire.KBDayMessage{}, SentOrigin: "available"}
		return nil
	case "kb.owner":
		*out.(*wire.KBOwner) = wire.KBOwner{Name: "Synth Owner"}
		return nil
	default:
		return fmt.Errorf("unexpected hub method %s", method)
	}
}

// pagingJunkEntry is a tracker-style chat entry chatKind rejects (an issue/PR archive).
func pagingJunkEntry(i int) wire.KBEntry {
	return wire.KBEntry{
		Kind:       "chats",
		ID:         fmt.Sprintf("synth-issue-%04d", i),
		Name:       fmt.Sprintf("Synth Tracker %04d", i),
		Extra:      "issue",
		Source:     "github",
		Importance: "P1",
		Relevance:  90,
		Updated:    at("2026-12-01", 0),
	}
}

func pagingRealChat(i int, kind string) (wire.KBEntry, string) {
	id := fmt.Sprintf("synth-%s-%02d", kind, i)
	day := "2026-12-05"
	c := wire.KBEntry{
		Kind: "chats", ID: id, Name: fmt.Sprintf("Synth %s chat %02d", kind, i),
		Extra: kind, Source: "lark", Updated: at(day, 10), Relevance: 40,
	}
	return c, day
}

// addOwnerDay gives one real chat a single provable owner line carrying a unique synthetic marker.
func (h *pagingHub) addOwnerDay(c wire.KBEntry, day, marker string) {
	h.days[c.ID] = map[string]wire.KBDayResult{
		day: {
			Day: day, Prev: "", SentOrigin: "available",
			Messages: []wire.KBDayMessage{{N: 1, Text: fmt.Sprintf("10:00 我: 合成测试短句 %s 请查收", marker)}},
		},
	}
}

func pagingState(h *pagingHub, maxChats int) state {
	return state{
		hub:     h,
		cfg:     Config{MaxChats: maxChats},
		lang:    i18n.ZhHans,
		tz:      time.UTC,
		granted: map[string]bool{"kb.read": true, "sent.read": true},
	}
}

// TestCollectAsOwnerPagesPastCrowdingEntries reproduces the regression: 120 tracker entries sort ahead of the
// dm/group chats and cross a page boundary. The owner lines in the later chats must still be collected, the
// skipped entries are counted, and paging uses the wire offsets.
func TestCollectAsOwnerPagesPastCrowdingEntries(t *testing.T) {
	h := newPagingHub(t, nil)
	const junkN, realN = 120, 8
	chats := make([]wire.KBEntry, 0, junkN+realN)
	for i := 0; i < junkN; i++ {
		chats = append(chats, pagingJunkEntry(i))
	}
	markers := make([]string, realN)
	for i := 0; i < realN; i++ {
		kind := "dm"
		if i%2 == 1 {
			kind = "group"
		}
		c, day := pagingRealChat(i, kind)
		marker := fmt.Sprintf("marker%02dalpha", i)
		markers[i] = marker
		h.addOwnerDay(c, day, marker)
		chats = append(chats, c)
	}
	h.chats = chats

	s := pagingState(h, 40)
	wm := &watermarks{Chats: map[string]string{}}
	rep := &scanReport{Counts: map[string]int{}}
	lines, err := collectAsOwner(context.Background(), s, at("2026-06-01", 0), wm, false, rep)
	if err != nil {
		t.Fatalf("collectAsOwner: %v", err)
	}
	joined := ""
	for _, l := range lines {
		joined += l.Text + "\n"
	}
	for _, m := range markers {
		if !strings.Contains(joined, m) {
			t.Errorf("owner line from a later chat missing %q; got %d lines", m, len(lines))
		}
	}
	if len(lines) != realN {
		t.Errorf("collected %d owner lines, want %d (one per real chat)", len(lines), realN)
	}
	if got := rep.Counts["chats_skipped_kind"]; got != junkN {
		t.Errorf("chats_skipped_kind = %d, want %d", got, junkN)
	}
	if len(h.listCalls) != 2 {
		t.Fatalf("kb.list calls = %d, want 2 pages: %+v", len(h.listCalls), h.listCalls)
	}
	if h.listCalls[0].offset != 0 || h.listCalls[0].limit != pageKB {
		t.Errorf("first page = %+v, want offset 0 limit %d", h.listCalls[0], pageKB)
	}
	if h.listCalls[1].offset != pageKB {
		t.Errorf("second page offset = %d, want %d (the first full page)", h.listCalls[1].offset, pageKB)
	}
	if len(h.dayCalls) != realN {
		t.Errorf("kb.day chats read = %d, want %d", len(h.dayCalls), realN)
	}
	if h.listCalls[0].since == "" {
		t.Error("the months window since must be passed to kb.list")
	}
}

// TestSkippedEntriesDoNotConsumeMaxChats keeps MaxChats on the dm/group chats only: with 45 tracker entries
// ahead and MaxChats 5, exactly the first five real chats are read.
func TestSkippedEntriesDoNotConsumeMaxChats(t *testing.T) {
	h := newPagingHub(t, nil)
	const junkN, realN, maxChats = 45, 8, 5
	chats := make([]wire.KBEntry, 0, junkN+realN)
	for i := 0; i < junkN; i++ {
		chats = append(chats, pagingJunkEntry(i))
	}
	for i := 0; i < realN; i++ {
		kind := "dm"
		if i%2 == 1 {
			kind = "group"
		}
		c, day := pagingRealChat(i, kind)
		h.addOwnerDay(c, day, fmt.Sprintf("quota%02d", i))
		chats = append(chats, c)
	}
	h.chats = chats

	s := pagingState(h, maxChats)
	wm := &watermarks{Chats: map[string]string{}}
	rep := &scanReport{Counts: map[string]int{}}
	lines, err := collectAsOwner(context.Background(), s, at("2026-06-01", 0), wm, false, rep)
	if err != nil {
		t.Fatalf("collectAsOwner: %v", err)
	}
	if len(lines) != maxChats {
		t.Fatalf("kept %d lines, want %d: skipped entries must not consume MaxChats", len(lines), maxChats)
	}
	for i := 0; i < maxChats; i++ {
		if !strings.Contains(lines[i].Text, fmt.Sprintf("quota%02d", i)) {
			t.Errorf("line %d = %q, want quota%02d (the first %d real chats in rank order)", i, lines[i].Text, i, maxChats)
		}
	}
	for i := maxChats; i < realN; i++ {
		for _, l := range lines {
			if strings.Contains(l.Text, fmt.Sprintf("quota%02d", i)) {
				t.Errorf("chat %d beyond MaxChats was read", i)
			}
		}
	}
	if got := rep.Counts["chats_skipped_kind"]; got != junkN {
		t.Errorf("chats_skipped_kind = %d, want %d", got, junkN)
	}
	if len(h.dayCalls) != maxChats {
		t.Errorf("kb.day calls = %d, want %d", len(h.dayCalls), maxChats)
	}
}

// TestKbListChatsStaysBounded proves a hub whose chat list is an endless stream of tracker entries cannot make the
// scan page forever: it stops at maxChatEntriesScanned and a fixed number of full pages.
func TestKbListChatsStaysBounded(t *testing.T) {
	h := newPagingHub(t, nil)
	h.foreverJunk = true
	chats, skipped, err := kbListChats(context.Background(), h, time.Time{}, 40)
	if err != nil {
		t.Fatalf("kbListChats: %v", err)
	}
	if len(chats) != 0 {
		t.Errorf("chats = %d, want none", len(chats))
	}
	if skipped != maxChatEntriesScanned {
		t.Errorf("skipped = %d, want the bound %d", skipped, maxChatEntriesScanned)
	}
	wantCalls := maxChatEntriesScanned / pageKB
	if len(h.listCalls) != wantCalls {
		t.Errorf("kb.list calls = %d, want exactly %d (the scan cap / page size)", len(h.listCalls), wantCalls)
	}
	for i, c := range h.listCalls {
		if c.limit != pageKB {
			t.Errorf("call %d limit = %d, want %d", i, c.limit, pageKB)
		}
		if c.offset != i*pageKB {
			t.Errorf("call %d offset = %d, want %d", i, c.offset, i*pageKB)
		}
	}
}

// TestScrubberForSeesDmNamesPastCrowding checks the scrubber's chat list uses the same paging fix: the dm chat's
// name reaches the people scrubber and a group name the groups scrubber even when tracker entries lead the list,
// while tracker entries are not added as group names.
func TestScrubberForSeesDmNamesPastCrowding(t *testing.T) {
	h := newPagingHub(t, nil)
	// More tracker entries than the scrubber's old total cap of maxPeopleForScrubber: the old single capped list
	// would stop before reaching the dm/group chats.
	const junkN = maxPeopleForScrubber + 20
	chats := make([]wire.KBEntry, 0, junkN+3)
	for i := 0; i < junkN; i++ {
		chats = append(chats, pagingJunkEntry(i))
	}
	// An alpha-only tracker name isolates name registration from the generic number scrubber: if tracker entries
	// were wrongly added as group names it would be replaced, but chatKind rejects it so it stays verbatim.
	alphaJunk := wire.KBEntry{Kind: "chats", ID: "synth-issue-zulu", Name: "SynthTrackerZulu", Extra: "issue", Source: "github", Updated: at("2026-12-01", 0)}
	chats = append(chats, alphaJunk)
	dm := wire.KBEntry{Kind: "chats", ID: "synth-dm-00", Name: "Synth Contact Dana", Extra: "dm", Source: "lark", Updated: at("2026-12-05", 10)}
	group := wire.KBEntry{Kind: "chats", ID: "synth-group-00", Name: "Synth Team Group", Extra: "group", Source: "lark", Updated: at("2026-12-05", 10)}
	chats = append(chats, dm, group)
	h.chats = chats

	s := pagingState(h, 40)
	scrub := scrubberFor(context.Background(), s)
	out := scrub.Text("ask Synth Contact Dana in Synth Team Group now")
	for _, secret := range []string{"Synth Contact Dana", "Synth Team Group"} {
		if strings.Contains(out, secret) {
			t.Errorf("scrubber left the chat name %q in %q", secret, out)
		}
	}
	junkOut := scrub.Text("see SynthTrackerZulu here")
	if !strings.Contains(junkOut, "SynthTrackerZulu") {
		t.Errorf("tracker entry should not be registered as a group name, got %q", junkOut)
	}
}
