package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// The hub refuses a whole page that exceeds the view limits, so every size a real library or file can have must fit.
func TestViewsStayWithinHubLimits(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "trip")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	for _, chars := range []string{"a", "行"} {
		write("long-"+fmt.Sprint(len(chars))+".md", strings.Repeat(chars, 60000))
	}
	write("wide.csv", strings.Repeat("name,", 21)+"last\n"+strings.Repeat(strings.Repeat("1,", 21)+"2\n", 200))
	write("one-huge-cell.csv", "name\n\""+strings.Repeat("a", 60000))
	write("header-only.csv", "name,price\n")
	write("empty.md", "")
	write("empty.csv", "")
	write("blank-lines.csv", "\n\n")
	previews := len(paths)
	for i := range 150 {
		write(fmt.Sprintf("photo-%03d.png", i), string(makeSamplePNG(t)))
	}

	src := messagesNaming(now, paths...)
	msgs := src.msgs["conv"]
	src.convs, src.msgs = nil, map[string][]wire.AssistantMessage{}
	for i, m := range msgs { // 16 conversations is what the first run reads
		id := fmt.Sprintf("conv-%d", i%16)
		if src.msgs[id] == nil {
			src.convs = append(src.convs, wire.AssistantConversation{ID: id, Title: strings.Repeat("Trip ", 60), Updated: now})
		}
		src.msgs[id] = append(src.msgs[id], m)
	}
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollectorWithStores(src, NewIndexStore(newFakeStorage()), nil, dir, clock), HomeDir: dir, Now: clock}
	viewJSON(t, app, pageState{})
	if got := strings.Count(viewJSON(t, app, pageState{Tab: TabImage}), `"type":"row"`); got != 150 {
		t.Errorf("Images shows %d rows, want all 150", got)
	}
	for _, a := range app.Collector.Cached().Artifacts {
		if a.Kind != KindImage {
			t.Run(a.Title, func(t *testing.T) { viewJSON(t, app, pageState{SelectedID: a.ID}) })
			previews--
		}
	}
	if previews != 0 {
		t.Errorf("%d previews were not checked", previews)
	}
}

func TestConversationFilterStaysWithinHubLimit(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	cat := &Catalog{}
	for i := range 150 {
		id, p := fmt.Sprintf("conv-%d", i), fmt.Sprintf("/work/trip/plan-%d.md", i)
		cat.Artifacts = append(cat.Artifacts, Artifact{ID: MakeArtifactID("", p), Title: "plan.md", Path: p, Kind: KindDoc, ConversationID: id, UpdatedAt: now})
		cat.Conversations = append(cat.Conversations, ConversationGroup{ID: id, Title: id, Count: 1})
	}
	// The conversation being shown stays in the drop-down even when it is an old one.
	view := (&App{}).renderListView(enTexts, now, cat, Prefs{}, pageState{Scope: "conv-149", Tab: TabAll}, Focus{ID: "conv-new"})
	assertValidExtensionView(t, view)
	if last := view.Filter.Choices[len(view.Filter.Choices)-1]; last.Value != "conv-149" {
		t.Fatalf("the selected conversation is missing from the filter, last is %q", last.Value)
	}
}

func TestVeryLongListStaysWithinHubLimit(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	cat, idx := &Catalog{}, PersistedIndex{}
	for i := range 400 {
		p := fmt.Sprintf("/home/alex-example/.persona/assistant/.scratch/a-rather-long-folder-name/2026-12-25/plan-%d.md", i)
		cat.Artifacts = append(cat.Artifacts, Artifact{ID: MakeArtifactID("", p), Title: fmt.Sprintf("plan-%d.md", i), Path: p, CanonicalPath: p, Kind: KindDoc, Extension: ".md",
			ConversationID: "11111111-2222-3333-4444-555555555555", ConversationTitle: "Plan the summer trip with everyone", SourceTitle: "Compare the hotels near the station",
			SourceSessionMachine: "home-server", SourceSessionID: MakeArtifactID("s", p), SourceTodoID: MakeArtifactID("t", p), UpdatedAt: now.Add(-time.Duration(i) * time.Minute)})
	}
	view := (&App{}).renderListView(enTexts, now, cat, Prefs{Hidden: map[string]time.Time{cat.Artifacts[0].ID: now}}, pageState{Scope: scopeAll, Tab: TabAll}, Focus{})
	assertValidExtensionView(t, view)
	// ordinary entries fill the index by count, not by size
	idx.Artifacts = cat.Artifacts
	storage := newFakeStorage()
	if err := NewIndexStore(storage).Save(t.Context(), idx, nil); err != nil {
		t.Fatal(err)
	}
	if got := len(NewIndexStore(storage).Load(t.Context()).Artifacts); got != maxPersistedArtifacts {
		t.Errorf("the index kept %d entries, want %d", got, maxPersistedArtifacts)
	}
}
