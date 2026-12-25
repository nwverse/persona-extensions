package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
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

	// a pin on a file the full index has no room for outlasts a restart, and the file with it
	pinning := func() *App {
		prefs := NewPrefsStore(storage, clock)
		return &App{Collector: NewCollectorWithStores(src, NewIndexStore(storage), prefs, "/home/alex-example", clock), Store: prefs, Now: clock}
	}
	app = pinning()
	app.Collector.indexStore.maxItems = 100 // the panel shows the conversation whole, the index drops its old files
	src.convs = nil
	check("before pinning", chat, "by-persona by-worker")
	id := MakeArtifactID("", "/work/trip/by-persona.md")
	panel(app, chat, "pin", map[string]string{"id": id})
	if index := NewIndexStore(storage).Load(context.Background()); !slices.ContainsFunc(index.Artifacts, func(a Artifact) bool { return a.ID == id }) {
		t.Error("the index has no pinned file")
	}
}

// slowSource answers messages only when let go, and counts how many reads run at once.
type slowSource struct {
	*fakeHubSource
	gate       chan struct{}
	now, worst atomic.Int32
}

func (s *slowSource) SessionItems(ctx context.Context, mid, sid string, turns int) ([]hubSessionItem, error) {
	for n := s.now.Add(1); ; {
		if w := s.worst.Load(); n <= w || s.worst.CompareAndSwap(w, n) {
			break
		}
	}
	defer s.now.Add(-1)
	<-s.gate
	return s.fakeHubSource.SessionItems(ctx, mid, sid, turns)
}

// What is known shows at once while the hub is read behind it, after a restart too; the page is told when there is
// more. The first reading reaches all the Agents of a busy conversation, a few at a time.
func TestPanelShowsKnownFilesWhileReading(t *testing.T) {
	clock := func() time.Time { return time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC) }
	src := &slowSource{fakeHubSource: &fakeHubSource{items: map[string][]hubSessionItem{}}, gate: make(chan struct{})}
	add := func(i int) {
		id := fmt.Sprintf("worker-%02d", i)
		src.todos = append(src.todos, hubTodo{ID: "todo-" + id, Title: id, Origin: "chat", Agents: []hubTodoAgent{{MachineID: "m1", SessionID: id}}})
		src.archived = append(src.archived, hubSession{MachineID: "m1", SessionID: id, Title: id, UpdatedAt: fmt.Sprintf("2026-12-25T10:%02d:00Z", i)})
		src.items["m1/"+id] = []hubSessionItem{{Role: "assistant", Kind: "text", Text: "file: /work/trip/" + id + ".md", Timestamp: "2026-12-25T10:00:00Z"}}
	}
	for i := range 30 {
		add(i)
	}
	storage := newFakeStorage()
	changed := make(chan struct{}, 8)
	open := func() *App {
		c := NewCollectorWithStores(src, NewIndexStore(storage), nil, "/home/alex-example", clock)
		c.changed, c.firstWait = func() { changed <- struct{}{} }, 50*time.Millisecond
		return &App{Collector: c, Now: clock}
	}
	show := func(app *App) (files int, reading, empty bool) {
		t.Helper()
		view, err := app.Render(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "en",
			Conversation: &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "chat"}}})
		if err != nil {
			t.Fatal(err)
		}
		assertValidExtensionView(t, view)
		raw, _ := json.Marshal(view)
		return strings.Count(string(raw), `"type":"row"`), strings.Contains(string(raw), enTexts.reading), strings.Contains(string(raw), enTexts.emptyHereTitle)
	}

	app := open()
	if n, reading, empty := show(app); n != 0 || !reading || empty {
		t.Fatalf("a long first reading: %d files, reading=%v, empty=%v; want it to say it is looking", n, reading, empty)
	}
	close(src.gate)
	<-changed // the recent Agents
	if n, reading, _ := show(app); n < defaultMaxSessions || reading {
		t.Fatalf("after the recent Agents: %d files, reading=%v", n, reading)
	}
	<-changed // the older ones
	if n, _, _ := show(app); n != 30 {
		t.Fatalf("found %d of 30 files", n)
	}
	if w := src.worst.Load(); w > maxConcurrentReads {
		t.Errorf("%d reads ran at once", w)
	}

	// other conversations read meanwhile push nothing out, though the index has room for less than all
	app.Collector.indexStore.maxItems = 10
	src.msgs = map[string][]wire.AssistantMessage{"other": {{Seq: 1, At: clock(), Role: "assistant", Text: "file: /work/trip/other.md"}}}
	for range 2 {
		if _, err := app.Collector.CollectFor(context.Background(), Focus{ID: "other"}, true); err != nil {
			t.Fatal(err)
		}
	}
	app.Collector.Invalidate()
	if n, _, _ := show(app); n != 30 {
		t.Fatalf("%d of 30 files after reading another conversation", n)
	}
	<-changed
	if n, _, _ := show(app); n != 30 {
		t.Fatalf("%d of 30 files after reading again", n)
	}
	app.Collector.indexStore.maxItems = maxPersistedArtifacts
	app.Collector.Invalidate()
	show(app)
	<-changed

	for _, restart := range []bool{false, true} {
		if restart {
			app = open()
		}
		src.gate = make(chan struct{})
		had := len(src.archived)
		add(had)
		app.Collector.Invalidate()
		if n, reading, _ := show(app); n != had || reading {
			t.Fatalf("restart=%v: shows %d files at once (reading=%v), want the %d known", restart, n, reading, had)
		}
		close(src.gate)
		<-changed
		if n, _, _ := show(app); n != had+1 {
			t.Fatalf("restart=%v: %d files after reading again, want %d", restart, n, had+1)
		}
		if restart {
			<-changed
		}
	}
}
