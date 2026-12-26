package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Each conversation lists only what it made itself. "chat" is a Persona conversation that sent out the Agent "worker";
// both are written the way the hub answers.
func TestEachConversationListsOnlyItsOwnFiles(t *testing.T) {
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	say := func(text string) map[string]any {
		return map[string]any{"kind": "text", "role": "assistant", "text": text}
	}
	use := func(tool string, input any) map[string]any {
		return map[string]any{"kind": "tool_use", "role": "assistant", "tool_name": tool, "tool_input": input}
	}
	app := ownershipApp(t, at, map[string][]wire.AssistantMessage{
		"chat": {
			{Seq: 1, Role: "user", Text: "file: /work/trip/uploaded.md"},
			{Seq: 2, Role: "assistant", Text: "file: /work/trip/by-persona.md"},
			{Seq: 3, Role: "assistant", Text: "The Agent wrote `/work/trip/by-worker.md` and /work/trip/draft.md."},
			{Seq: 4, Role: "assistant", Text: "Here is the plan:\nfile: /work/trip/handed-on.md"},
			{Seq: 5, Role: "assistant", Text: "See [the table](/work/trip/linked.csv) and ![map](/work/trip/map%20v2.png)"},
		},
		"empty": {{Seq: 1, Role: "assistant", Text: "Hello"}},
	}, map[string][]map[string]any{
		"worker": {
			use("Read", map[string]any{"file_path": "/work/trip/brief.md"}),
			use("Write", map[string]any{"file_path": "/work/trip/draft.md"}),
			use("Write", map[string]any{"file_path": "/work/trip/handed-on.md"}),
			use("Bash", map[string]any{"command": "cd /work/trip\npython3 plot.py --out chart.png"}),
			use("SendUserFile", map[string]any{"files": []string{"/work/trip/sent.xlsx"}}),
			say("I read `/work/trip/brief.md`, wrote `/work/trip/draft.md` and drew `/work/trip/chart.png`."),
			say("file: /work/trip/by-worker.md"),
		},
		"alone": {say("file: /work/trip/by-alone.md")},
	})
	chat := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "chat"}
	empty := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "empty"}
	agent := func(id string) *wire.UIConversation {
		return &wire.UIConversation{Kind: wire.UIConversationKindAgent, ID: wire.UIConversationID(id), MachineID: "m1"}
	}
	all := []string{"uploaded.md", "by-persona.md", "by-worker.md", "draft.md", "handed-on.md", "linked.csv", "map v2.png", "brief.md", "chart.png", "sent.xlsx", "by-alone.md"}
	for _, step := range []struct {
		name string
		at   *wire.UIConversation
		want string
	}{
		{"the Agent sent out", agent("worker"), "by-worker.md draft.md chart.png sent.xlsx"},
		{"the Persona conversation, with a file the Agent made and Persona handed over", chat, "by-persona.md handed-on.md linked.csv map v2.png"},
		{"an Agent of its own", agent("alone"), "by-alone.md"},
		{"a conversation that made nothing", empty, ""},
		{"no conversation", nil, ""},
		{"back to the Persona conversation", chat, "by-persona.md handed-on.md linked.csv map v2.png"},
		{"back to the Agent", agent("worker"), "by-worker.md draft.md chart.png sent.xlsx"},
	} {
		view := panelBeside(t, app, step.at)
		raw, _ := json.Marshal(view.Sections)
		var got []string
		for _, name := range all {
			if strings.Contains(string(raw), `"title":"`+name+`"`) {
				got = append(got, name)
			}
		}
		if strings.Join(got, " ") != step.want {
			t.Errorf("%s: lists %q, want %q", step.name, strings.Join(got, " "), step.want)
		}
		if step.want == "" && !strings.Contains(string(raw), `"type":"empty"`) {
			t.Errorf("%s: no empty state: %s", step.name, raw)
		}
	}
	// The hub says "not found" of a conversation it keeps from extensions. That is not "nothing was made".
	raw, _ := json.Marshal(panelBeside(t, app, &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "private"}))
	if !strings.Contains(string(raw), enTexts.closedTitle) || strings.Contains(string(raw), enTexts.emptyTitle) {
		t.Errorf("a conversation the extension may not read: %s", raw)
	}
}

func panelBeside(t *testing.T, app *App, c *wire.UIConversation) *wire.View {
	return panel(t, app, c, pageState{}, "", nil)
}

func ownershipApp(t *testing.T, at time.Time, msgs map[string][]wire.AssistantMessage, items map[string][]map[string]any) *App {
	src := &fakeHubSource{machines: []hubMachine{{ID: "m1", Kind: "local"}}, msgs: msgs, items: hubItems(t, at, items)}
	for _, list := range msgs {
		for i := range list {
			list[i].At = at
		}
	}
	return &App{Collector: NewCollector(src, "/home/alex-example", nil)}
}

// hubItems decodes items as the hub sends them.
func hubItems(t *testing.T, at time.Time, sessions map[string][]map[string]any) map[string][]hubSessionItem {
	t.Helper()
	out := map[string][]hubSessionItem{}
	for id, items := range sessions {
		for i, item := range items {
			item["seq"], item["ts"], item["id"] = i+1, at.Add(-time.Duration(i)*time.Minute), fmt.Sprint(i)
			var it hubSessionItem
			raw, _ := json.Marshal(item)
			if err := json.Unmarshal(raw, &it); err != nil {
				t.Fatal(err)
			}
			out["m1/"+id] = append(out["m1/"+id], it)
		}
	}
	return out
}
