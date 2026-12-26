package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// slowSource answers a page of messages only when let go.
type slowSource struct {
	*fakeHubSource
	gate chan struct{}
}

func (s *slowSource) AssistantMessages(ctx context.Context, id string, after int) (wire.AssistantMessagesResult, error) {
	<-s.gate
	return s.fakeHubSource.AssistantMessages(ctx, id, after)
}

// A conversation is read to its end, past the first page; then only what is new is read, what is known shows at once,
// and the page is told when there is more.
func TestConversationIsReadToItsEndThenOnlyOn(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	src := &slowSource{fakeHubSource: &fakeHubSource{pageSize: 10, wroteAll: "hub", msgs: map[string][]wire.AssistantMessage{}}, gate: make(chan struct{}, 99)}
	add := func(n int) {
		for range n {
			i := len(src.msgs["conv"]) + 1
			src.msgs["conv"] = append(src.msgs["conv"], wire.AssistantMessage{Seq: i, At: now, Role: "assistant", Text: fmt.Sprintf("file: /work/trip/%02d.md", i)})
		}
	}
	add(35)
	changed := make(chan struct{}, 9)
	c := NewCollector(src, "/home/alex-example", func() time.Time { return now })
	c.firstWait, c.changed = 20*time.Millisecond, func() { changed <- struct{}{} }
	app := &App{Collector: c, Now: func() time.Time { return now }}
	show := func() (int, bool) {
		raw, _ := json.Marshal(panel(t, app, tripChat, pageState{}, "", nil))
		return strings.Count(string(raw), `"type":"row"`), strings.Contains(string(raw), enTexts.reading)
	}

	if n, reading := show(); n != 0 || !reading {
		t.Fatalf("before the hub answers: %d files, reading=%v; want it to say it is looking", n, reading)
	}
	for range 4 {
		src.gate <- struct{}{}
	}
	<-changed
	if n, reading := show(); n != 35 || reading {
		t.Fatalf("read to the end: %d files, reading=%v, want 35", n, reading)
	}
	src.calls.Store(0)
	add(1)
	now = now.Add(time.Minute)
	if n, reading := show(); n != 35 || reading {
		t.Fatalf("while reading on: %d files, reading=%v, want the 35 known", n, reading)
	}
	src.gate <- struct{}{}
	<-changed
	if n, _ := show(); n != 36 || src.calls.Load() != 2 {
		t.Fatalf("read on: %d files in %d requests, want 36 in 2 (words, tool calls)", n, src.calls.Load())
	}
	show()
	if src.calls.Load() != 2 {
		t.Errorf("a conversation just read is read again")
	}

	// a refresh reads anew, so what was taken back goes
	src.msgs["conv"] = src.msgs["conv"][:5]
	close(src.gate)
	if got := strings.Fields(rowTitles(panel(t, app, tripChat, pageState{}, "refresh", nil))); len(got) != 5 {
		t.Errorf("after a refresh: %v", got)
	}
}

// An unreachable computer is an error, not an empty conversation; an ended session is read again; another history of
// the same session starts over.
func TestAgentSessionErrorsEventsAndNewHistory(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	item := func(seq int, name string) hubSessionItem {
		return hubSessionItem{Seq: seq, TS: now, Kind: "text", Role: "assistant", Text: "file: /work/trip/" + name}
	}
	src := &fakeHubSource{failure: errors.New("offline"), history: "a", machines: []hubMachine{{ID: "m2", Name: "Studio Laptop"}},
		items: map[string][]hubSessionItem{"m2/s": {item(1, "one.md")}}}
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollector(src, "/home/alex-example", clock), Now: clock}
	session := &wire.UIConversation{Kind: wire.UIConversationKindAgent, ID: "s", MachineID: "m2"}
	show := func() string {
		raw, _ := json.Marshal(panel(t, app, session, pageState{}, "", nil))
		return string(raw)
	}
	if got := show(); !strings.Contains(got, enTexts.errorTitle) {
		t.Errorf("offline: %s", got)
	}
	ended := func(id string) {
		if _, err := app.HandleEvent(context.Background(), "agent.finished", json.RawMessage(`{"machine_id":"m2","session_id":"`+id+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	src.failure = nil
	ended("s")
	if got := show(); !strings.Contains(got, "one.md") || !strings.Contains(got, "Studio Laptop") {
		t.Errorf("after it ended: %s", got)
	}
	src.calls.Store(0)
	ended("another")
	show()
	if src.calls.Load() != 0 {
		t.Error("another session's end reads this one again")
	}
	src.history, src.items["m2/s"] = "b", []hubSessionItem{item(1, "two.md")}
	ended("s")
	show()
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
		if got := show(); strings.Contains(got, "two.md") && !strings.Contains(got, "one.md") {
			return
		}
	}
	t.Errorf("another history: %s", show())
}

// The hub keeps a conversation back for a moment after a turn, until it knows what the turn was about: the panel hides
// what it had, and shows it again by itself.
func TestConversationKeptBackForAMoment(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	src := messagesNaming(now, "/work/trip/plan.md")
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollector(src, "/home/alex-example", clock), Now: clock}
	show := func(action string) *wire.View { return panel(t, app, tripChat, pageState{}, action, nil) }
	if got := rowTitles(show("")); got != "plan.md" {
		t.Fatalf("lists %q", got)
	}
	src.failure = errGone
	if v := show("refresh"); rowTitles(v) != "" || v.RefreshAfter == 0 || v.RefreshAfter > 60 {
		t.Errorf("kept back: lists %q, looks again after %d s", rowTitles(v), v.RefreshAfter)
	}
	src.failure = nil
	now = now.Add(15 * time.Second)
	show("")
	for until := time.Now().Add(5 * time.Second); time.Now().Before(until) && rowTitles(show("")) != "plan.md"; time.Sleep(5 * time.Millisecond) {
	}
	if got := rowTitles(show("")); got != "plan.md" {
		t.Errorf("given again: lists %q", got)
	}
}
