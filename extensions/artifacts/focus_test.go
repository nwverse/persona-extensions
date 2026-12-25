package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// A panel beside a conversation shows that conversation and the Agents it dispatched, however far it has fallen out of
// the recent sweep, says so when there is nothing, and still reaches every conversation.
func TestPanelBesideConversation(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	old := now.Add(-60 * 24 * time.Hour)
	item := func(name string) []hubSessionItem {
		return []hubSessionItem{{Role: "assistant", Kind: "text", Text: "file: /work/trip/" + name, Timestamp: old.Format(time.RFC3339)}}
	}
	src := &fakeHubSource{
		msgs: map[string][]wire.AssistantMessage{
			"old-chat": {{Seq: 1, At: old, Role: "assistant", Text: "file: /work/trip/by-persona.md"}},
		},
		todos:    []hubTodo{{ID: "todo-1", Title: "Book the hotel", Origin: "old-chat", UpdatedAt: old, Agents: []hubTodoAgent{{MachineID: "m1", SessionID: "worker"}}}},
		archived: []hubSession{{MachineID: "m1", SessionID: "worker", Title: "Worker"}, {MachineID: "m1", SessionID: "alone", Title: "Alone"}},
		items:    map[string][]hubSessionItem{"m1/worker": item("by-worker.md"), "m1/alone": item("by-alone.md")},
	}
	for i := range 40 { // far more recent conversations than the sweep reads, each with files, to fill the index too
		id := fmt.Sprintf("chat-%d", i)
		src.convs = append(src.convs, wire.AssistantConversation{ID: id, Title: id, Updated: now})
		var paths []string
		for j := range 15 {
			paths = append(paths, fmt.Sprintf("file: /work/trip/%s-%d.md", id, j))
		}
		src.msgs[id] = []wire.AssistantMessage{{Seq: 1, At: now, Role: "assistant", Text: strings.Join(paths, "\n")}}
	}
	storage := newFakeStorage()
	newApp := func() *App {
		return &App{Collector: NewCollectorWithStores(src, NewIndexStore(storage), nil, "/home/alex-example", clock), Now: clock}
	}
	panel := func(app *App, c *wire.UIConversation, action string, values map[string]string) *wire.View {
		t.Helper()
		r := &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "en", Conversation: c, Action: action, Values: values}}
		view, err := app.Render(context.Background(), r)
		if action != "" {
			var res *ext.ActionResult
			res, err = app.Action(context.Background(), r)
			view = res.View
		}
		if err != nil {
			t.Fatal(err)
		}
		assertValidExtensionView(t, view)
		return view
	}
	names := func(v *wire.View) string {
		raw, _ := json.Marshal(v.Sections)
		var out []string
		for _, n := range []string{"by-persona", "by-worker", "by-alone", "chat-0-0"} {
			if strings.Contains(string(raw), n+".md") {
				out = append(out, n)
			}
		}
		return strings.Join(out, " ")
	}
	chat := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "old-chat"}
	worker := &wire.UIConversation{Kind: wire.UIConversationKindAgent, ID: "worker", MachineID: "m1"}
	alone := &wire.UIConversation{Kind: wire.UIConversationKindAgent, ID: "alone", MachineID: "m1"}
	empty := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "new-chat"}

	app := newApp()
	check := func(when string, c *wire.UIConversation, want string) {
		t.Helper()
		if got := names(panel(app, c, "", nil)); got != want {
			t.Errorf("%s: shows %q, want %q", when, got, want)
		}
	}
	src.calls.Store(0)
	check("the worker's session first", worker, "by-worker")
	check("a session of its own", alone, "by-alone")
	check("the Persona conversation", chat, "by-persona by-worker")
	if calls := src.calls.Load(); calls > 3*(5+defaultMaxSessions) {
		t.Errorf("three conversations took %d requests", calls)
	}
	src.calls.Store(0)
	check("again at once", chat, "by-persona by-worker")
	if calls := src.calls.Load(); calls != 0 {
		t.Errorf("a conversation just read took %d requests", calls)
	}

	v := panel(app, empty, "", nil)
	if raw, _ := json.Marshal(v); names(v) != "" || !strings.Contains(string(raw), enTexts.emptyHereTitle) || v.Filter == nil || v.Filter.Value != "new-chat" {
		t.Errorf("an empty conversation: %s", raw)
	}
	if got := names(panel(app, empty, "filter", map[string]string{"scope": scopeAll})); !strings.Contains(got, "chat-0-0") {
		t.Errorf("all conversations from the panel: %q", got)
	}
	// the index is now full of newer files; the old conversation is still shown whole, after a restart too
	app = newApp()
	check("after a full index and a restart", chat, "by-persona by-worker")
	check("without a conversation (an older hub)", nil, "chat-0-0")
}
