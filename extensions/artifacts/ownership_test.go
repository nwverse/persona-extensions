package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
			{Seq: 2, Role: "assistant", Text: "The Agent wrote `/work/trip/by-worker.md` and /work/trip/draft.md."},
			{Seq: 3, Role: "assistant", Text: "Checked, see [VERIFY.md](/work/trip/VERIFY.md).\nfile: /work/trip/handed-on.md"},
			{Seq: 4, Role: "assistant", Text: "行程写到了方案.md，图在 `/work/trip/route.png`。[My notes](/work/trip/notes.md)\nfile: /work/trip/costs.xlsx"},
			{Seq: 5, Role: "assistant", Text: "The Agent's /work/trip/agent.md, `/work/trip/seen.png` and /work/trip/edited.md look right, and I sent /work/trip/asked.md back with /work/trip/REPORT.md."},
			{Seq: 6, Role: "assistant", Text: "Copies: ![theirs](/work/trip/copied.png) ![mine](/work/trip/route-final.png)"},
		},
		"old":   {{Seq: 1, Role: "assistant", Text: "file: /work/trip/long-ago.md"}},
		"empty": {{Seq: 1, Role: "assistant", Text: "Hello"}},
	}, map[string][]map[string]any{
		"chat": {
			use("Write", map[string]any{"file_path": "/work/trip/方案.md", "content": "see agent.md"}),
			use("Write", map[string]any{"file_path": "/work/trip/notes.md"}),
			use("Write", map[string]any{"file_path": "/work/trip/scratch.md"}), // never spoken of
			use("Bash", map[string]any{"command": "D=/work/trip; python3 draw.py --out $D/route.png && cp $D/route.png $D/route-final.png"}),
			use("Bash", map[string]any{"command": "cd /work/trip\npython3 - <<'EOF'\nbook.save('costs.xlsx')\nEOF"}),
			use("Read", map[string]any{"file_path": "/work/trip/agent.md"}),
			use("Edit", map[string]any{"file_path": "/work/trip/edited.md"}),
			use("Bash", map[string]any{"command": "ls -la /work/trip/seen.png; python3 check.py /work/trip/VERIFY.md | grep -c plan"}),
			use("Bash", map[string]any{"command": "echo draft > REPORT.md; cp /work/worker/copied.png /work/trip/copied.png"}), // the Agent has a REPORT.md too
			use("mcp__persona__a2a_send", map[string]any{"text": "please fix /work/trip/asked.md"}),
			use("SendUserFile", map[string]any{"files": []string{"/work/trip/handed-on.md"}}),
			say("file: /work/trip/said-in-items-only.md"),
		},
		"empty":   {use("Bash", map[string]any{"command": "date"})},
		"private": {use("Write", map[string]any{"file_path": "/work/trip/secret.md"})},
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
	all := []string{"uploaded.md", "by-worker.md", "draft.md", "handed-on.md", "VERIFY.md", "brief.md", "chart.png", "sent.xlsx", "by-alone.md", "方案.md", "notes.md", "scratch.md",
		"route.png", "costs.xlsx", "copied.png", "route-final.png", "agent.md", "edited.md", "seen.png", "asked.md", "REPORT.md", "said-in-items-only.md", "secret.md"}
	for _, step := range []struct {
		name string
		at   *wire.UIConversation
		want string
	}{
		{"the Agent sent out", agent("worker"), "by-worker.md draft.md chart.png sent.xlsx"},
		{"the Persona conversation, which also handed over what the Agent made", chat, "方案.md notes.md route.png costs.xlsx route-final.png"},
		{"an Agent of its own", agent("alone"), "by-alone.md"},
		{"a conversation that made nothing", empty, ""},
		{"no conversation", nil, ""},
		{"back to the Persona conversation", chat, "方案.md notes.md route.png costs.xlsx route-final.png"},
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
	// Without its tool calls nobody can tell what "old" made, and the panel says that instead of "nothing".
	old, _ := json.Marshal(panelBeside(t, app, &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "old"}))
	if !strings.Contains(string(old), enTexts.blindTitle) || strings.Contains(string(old), "long-ago.md") {
		t.Errorf("a conversation without its tool calls: %s", old)
	}
	// The hub says "not found" of a conversation it keeps from extensions. That is not "nothing was made".
	raw, _ := json.Marshal(panelBeside(t, app, &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "private"}))
	if !strings.Contains(string(raw), enTexts.closedTitle) || strings.Contains(string(raw), enTexts.emptyTitle) {
		t.Errorf("a conversation the extension may not read: %s", raw)
	}
	if src := app.Collector.source.(*fakeHubSource); slices.Contains(src.asked, "private") {
		t.Error("asked for the tool calls of a conversation the extension may not read")
	}
}

func panelBeside(t *testing.T, app *App, c *wire.UIConversation) *wire.View {
	return panel(t, app, c, pageState{}, "", nil)
}

func ownershipApp(t *testing.T, at time.Time, msgs map[string][]wire.AssistantMessage, items map[string][]map[string]any) *App {
	src := &fakeHubSource{cwd: "/home/alex-example/chat", machines: []hubMachine{{ID: "m1", Kind: "local"}}, msgs: msgs, items: hubItems(t, at, items)}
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

// A command that does not say which folder a file is in made it only if the file was written while it ran: an Agent's
// file of the same name was not.
func TestPersonaFilesNamedWithoutAFolder(t *testing.T) {
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	write := func(name string, when time.Time) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
		return p
	}
	files := []string{
		write("mine/REPORT.md", at.Add(20*time.Second)), write("agent/REPORT.md", at.Add(-time.Hour)), write("later/REPORT.md", at.Add(time.Hour)),
		write("mine/book.xlsx", at.Add(25*time.Second)), write("agent/VERIFY.md", at.Add(-time.Hour)), write("mine/copied.png", at.Add(20*time.Second)),
		write("mine/added.md", at.Add(time.Hour)), write("agent/untouched.md", at.Add(-time.Hour)), write("mine/revised.md", at.Add(time.Hour)),
	}
	step := func(seq int, kind, extra string) hubSessionItem {
		var it hubSessionItem
		ts := at.Add(30 * time.Second).Format(time.RFC3339)
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"seq":%d,"ts":%q,"kind":%q,"tool_use_id":"c%d",%s}`, seq, ts, kind, seq/2, extra)), &it); err != nil {
			t.Fatal(err)
		}
		return it
	}
	src := &fakeHubSource{cwd: "/home/alex-example/chat", machines: []hubMachine{{ID: "hub", Kind: "local"}},
		msgs: map[string][]wire.AssistantMessage{"conv": {{Seq: 9, At: at, Role: "assistant", Text: "file: " + strings.Join(files, "\nfile: ")}}},
		items: map[string][]hubSessionItem{"hub/conv": {
			step(2, "tool_use", `"tool_name":"Bash","tool_input":{"command":"echo a > REPORT.md; node make.js book.xlsx; cp /x/copied.png copied.png; cat VERIFY.md; python3 fix.py -o `+files[7]+` -out `+files[8]+`"}`),
			step(3, "tool_result", `"outcome":{"duration_ms":20000}`),
			step(4, "tool_use", `"tool_name":"Edit","tool_input":{"change":"add","file_path":"`+files[6]+`"}`),
		}}}
	app := &App{Collector: NewCollector(src, "/home/alex-example", nil), HomeDir: dir}
	var got []string
	for _, art := range filesOf(t, app.Collector) {
		got = append(got, strings.TrimPrefix(art.Path, dir+"/"))
	}
	slices.Sort(got)
	if want := []string{"mine/REPORT.md", "mine/added.md", "mine/book.xlsx", "mine/revised.md"}; !slices.Equal(got, want) {
		t.Errorf("lists %q, want %q", got, want)
	}
}
