package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type row struct{ id, title, subtitle, action string }

func rowsOf(v *wire.View) (rows []row, sections []string) {
	for _, s := range v.Sections {
		n := 0
		for _, it := range s.Items {
			if it.Type == wire.ComponentRow {
				rows, n = append(rows, row{it.Action.Values["id"], it.Title, it.Subtitle, it.Action.ID}), n+1
			}
		}
		if n > 0 {
			sections = append(sections, s.Key)
		}
	}
	return rows, sections
}

func titles(rows []row) string {
	var out []string
	for _, r := range rows {
		out = append(out, r.title)
	}
	return strings.Join(out, "|")
}

// Three or more pictures of one task are one row dated as the newest; it opens to all of them. Fewer, pinned ones and
// every other file stay rows of their own, and so do the pictures under Images and in a search.
func TestPicturesOfOneSourceFold(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	src := &fakeHubSource{items: map[string][]hubSessionItem{}}
	made := func(task string, minutesAgo int, names ...string) {
		src.todos = append(src.todos, hubTodo{ID: "todo-" + task, Title: task, Origin: "chat", Agents: []hubTodoAgent{{MachineID: "m1", SessionID: task}}})
		src.sessions = append(src.sessions, hubSession{MachineID: "m1", SessionID: task, Title: task})
		for i, name := range names {
			at := now.Add(-time.Duration(minutesAgo+i) * time.Minute).Format(time.RFC3339)
			src.items["m1/"+task] = append(src.items["m1/"+task], hubSessionItem{Role: "assistant", Kind: "text", Text: "file: /work/" + task + "/" + name, Timestamp: at})
		}
	}
	made("Posters", 10, "p1.png", "p2.png", "p3.png", "p4.png", "notes.md")
	made("Logos", 5, "logo-a.png", "logo-b.png")
	made("Later", 12, "later.md")
	storage := newFakeStorage()
	prefs := NewPrefsStore(storage, clock)
	app := &App{Collector: NewCollectorWithStores(src, NewIndexStore(storage), prefs, "/home/alex-example", clock), Store: prefs, Now: clock}
	chat := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "chat"}
	do := func(conversation *wire.UIConversation, state, action string, values map[string]string) *wire.View {
		t.Helper()
		r := &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "en", Conversation: conversation, State: state, Action: action, Values: values}}
		var v *wire.View
		var err error
		if action == "" {
			v, err = app.Render(context.Background(), r)
		} else {
			var res *ext.ActionResult
			if res, err = app.Action(context.Background(), r); err == nil {
				v = res.View
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		assertValidExtensionView(t, v)
		return v
	}

	const folded = "logo-a.png|logo-b.png|Posters · 4 images|later.md|notes.md"
	list := do(chat, "", "", nil)
	rows, _ := rowsOf(list)
	if got := titles(rows); got != folded {
		t.Fatalf("list: %s\nwant: %s", got, folded)
	}
	if rows[2].subtitle != enTexts.relativeTime(now, now.Add(-10*time.Minute)) {
		t.Errorf("the group is dated %q, want its newest picture's time", rows[2].subtitle)
	}
	all := do(chat, list.State, "filter", map[string]string{"scope": scopeAll})
	if got, _ := rowsOf(all); titles(got) != folded {
		t.Errorf("all conversations: %s", titles(got))
	}

	group := do(chat, list.State, rows[2].action, map[string]string{"id": rows[2].id})
	opened, _ := rowsOf(group)
	if got := titles(opened); got != "p1.png|p2.png|p3.png|p4.png" {
		t.Fatalf("opened group: %s", got)
	}
	picture := do(chat, group.State, "open", map[string]string{"id": opened[1].id})
	back := do(chat, picture.State, "back", nil)
	if got, _ := rowsOf(back); titles(got) != titles(opened) {
		t.Errorf("back from a picture: %s, want its group", titles(got))
	}
	if got, _ := rowsOf(do(chat, back.State, "back", nil)); titles(got) != folded {
		t.Errorf("back from the group: %s", titles(got))
	}

	if got, _ := rowsOf(do(chat, list.State, "tab", map[string]string{"tab": string(TabImage)})); titles(got) != "logo-a.png|logo-b.png|p1.png|p2.png|p3.png|p4.png" {
		t.Errorf("Images: %s", titles(got))
	}
	if got, _ := rowsOf(do(chat, list.State, "search", map[string]string{"q": "p"})); strings.Contains(titles(got), "images") || !strings.Contains(titles(got), "p3.png") {
		t.Errorf("search: %s", titles(got))
	}

	pinned, sections := rowsOf(do(chat, list.State, "pin", map[string]string{"id": opened[0].id}))
	if got := titles(pinned); got != "p1.png|logo-a.png|logo-b.png|Posters · 3 images|notes.md|later.md" && got != "p1.png|logo-a.png|logo-b.png|Posters · 3 images|later.md|notes.md" || sections[0] != "pinned" {
		t.Errorf("with one pinned: %s in %v", got, sections)
	}
	second, _ := rowsOf(do(chat, list.State, "pin", map[string]string{"id": opened[1].id}))
	if got := titles(second); strings.Contains(got, "images") || !strings.Contains(got, "p3.png") || !strings.Contains(got, "p4.png") {
		t.Errorf("two left after pinning are rows again: %s", got)
	}
}

type offlineSource struct {
	*fakeHubSource
	offline string
}

func (s *offlineSource) SessionItems(ctx context.Context, mid, sid string, turns int) ([]hubSessionItem, error) {
	if sid == s.offline {
		return nil, errors.New("computer offline")
	}
	return s.fakeHubSource.SessionItems(ctx, mid, sid, turns)
}

// Every Agent a conversation dispatched is read, however many there are and however long ago, also one the session
// lists dropped; until then, or when one cannot be read, the panel says files may be missing.
func TestPanelReadsEveryAgent(t *testing.T) {
	clock := func() time.Time { return time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC) }
	src := &offlineSource{fakeHubSource: &fakeHubSource{items: map[string][]hubSessionItem{}}}
	for i := range 450 { // newer tasks of other conversations
		src.todos = append(src.todos, hubTodo{ID: fmt.Sprintf("other-%d", i), Title: "Other", Origin: "elsewhere"})
	}
	for i := range 95 {
		id := fmt.Sprintf("worker-%02d", i)
		src.todos = append(src.todos, hubTodo{ID: "todo-" + id, Title: id, Origin: "chat", Agents: []hubTodoAgent{{MachineID: "m1", SessionID: id}}})
		if i%10 != 0 {
			src.archived = append(src.archived, hubSession{MachineID: "m1", SessionID: id, Title: id})
		}
		src.items["m1/"+id] = []hubSessionItem{{Role: "assistant", Kind: "text", Text: "file: /work/trip/" + id + ".md", Timestamp: "2026-12-25T10:00:00Z"}}
	}
	for _, offline := range []string{"", "worker-07"} {
		src.offline = offline
		want := 95
		if offline != "" {
			want--
		}
		changed := make(chan struct{}, 32)
		c := NewCollectorWithStores(src, NewIndexStore(newFakeStorage()), nil, "/home/alex-example", clock)
		c.changed = func() { changed <- struct{}{} }
		app := &App{Collector: c, Now: clock}
		files, said := 0, false
		for deadline := time.After(10 * time.Second); files < want || said != (offline != ""); {
			v, err := app.Render(context.Background(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "en",
				Conversation: &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "chat"}}})
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(v)
			rows, _ := rowsOf(v)
			files, said = len(rows), strings.Contains(string(raw), "may be missing here")
			if files < want && !said && files > 0 {
				t.Fatalf("offline=%q: %d of %d files and no word that some are missing", offline, files, want)
			}
			select {
			case <-changed:
			case <-time.After(20 * time.Millisecond):
			case <-deadline:
				t.Fatalf("offline=%q: read %d of %d files, said so: %v", offline, files, want, said)
			}
		}
	}
}
