package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// enterSandbox gives the process the environment the hub's sandbox gives it: HOME is the extension's data directory.
func enterSandbox(t *testing.T, home string) {
	t.Helper()
	t.Setenv("PERSONA_EXTENSION_SANDBOXED", "1")
	t.Setenv("HOME", filepath.Join(home, ".persona", "extensions", "data", "artifacts"))
}

func leaveSandbox(t *testing.T, home string) {
	t.Helper()
	t.Setenv("PERSONA_EXTENSION_SANDBOXED", "")
	t.Setenv("HOME", home)
}

func messagesNaming(at time.Time, paths ...string) *fakeHubSource {
	msgs := make([]wire.AssistantMessage, 0, len(paths))
	for i, p := range paths {
		msgs = append(msgs, wire.AssistantMessage{Seq: i + 1, At: at, Role: "assistant", Text: "file: " + p})
	}
	return &fakeHubSource{
		convs: []wire.AssistantConversation{{ID: "conv", Title: "Trip", Updated: at}},
		msgs:  map[string][]wire.AssistantMessage{"conv": msgs},
	}
}

func viewJSON(t *testing.T, app *App, state pageState) string {
	t.Helper()
	view, err := app.Render(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{Contribution: uiPageAll, Locale: "en", State: ext.EncodeState(state)},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertValidExtensionView(t, view)
	out, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestManifestStartsForEvents(t *testing.T) {
	var m struct {
		Activation  []string `json:"activation_events"`
		Contributes struct {
			Events []json.RawMessage `json:"events"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatal(err)
	}
	if len(m.Contributes.Events) > 0 && !slices.Contains(m.Activation, "on_startup") {
		t.Fatalf("the hub refuses contributes.events without activation_events on_startup, got %v", m.Activation)
	}
}

func TestSandboxedFilesAreUnreadableNotMissing(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	home := filepath.Join(t.TempDir(), "home", "alex")
	scratch := filepath.Join(home, ".persona", "assistant", ".scratch")
	src := messagesNaming(now.Add(-time.Hour),
		filepath.Join(scratch, "plan.md"), filepath.Join(scratch, "map.png"), filepath.Join(scratch, "ticket.pdf"))
	open := func() (*App, map[string]string) {
		clock := func() time.Time { return now }
		app := &App{Collector: NewCollectorWithStores(src, nil, nil, "", clock), Now: clock}
		cat, err := app.Collector.Collect(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		if len(cat.Artifacts) != 3 {
			t.Fatalf("listed %d artifacts, want all 3: %+v", len(cat.Artifacts), cat.Artifacts)
		}
		ids := map[string]string{}
		for _, a := range cat.Artifacts {
			ids[a.Title] = a.ID
		}
		return app, ids
	}
	const command = "personad extension sandbox artifacts off"

	enterSandbox(t, home)
	app, ids := open()
	list := viewJSON(t, app, pageState{})
	if strings.Contains(list, enTexts.missingTag) {
		t.Errorf("sandboxed list claims files were removed: %s", list)
	}
	if strings.Contains(list, `"thumbnail"`) {
		t.Errorf("sandboxed list asks for a thumbnail it cannot read: %s", list)
	}
	for _, name := range []string{"plan.md", "map.png"} {
		detail := viewJSON(t, app, pageState{SelectedID: ids[name]})
		if !strings.Contains(detail, command) || strings.Contains(detail, enTexts.previewMissing) {
			t.Errorf("%s: detail must explain the sandbox, not a lost file: %s", name, detail)
		}
	}
	// Turning the sandbox off would not preview a PDF, so it must not be offered as the fix.
	if detail := viewJSON(t, app, pageState{SelectedID: ids["ticket.pdf"]}); strings.Contains(detail, command) ||
		strings.Contains(detail, enTexts.previewMissing) {
		t.Errorf("ticket.pdf: want the unsupported-format note: %s", detail)
	}

	leaveSandbox(t, home)
	app, ids = open()
	if list := viewJSON(t, app, pageState{}); !strings.Contains(list, enTexts.missingTag) {
		t.Errorf("unsandboxed list must still mark a deleted file: %s", list)
	}
	if detail := viewJSON(t, app, pageState{SelectedID: ids["plan.md"]}); !strings.Contains(detail, enTexts.previewMissing) ||
		strings.Contains(detail, command) {
		t.Errorf("unsandboxed detail must say the file is gone: %s", detail)
	}
}

func TestSandboxFoldsHomeSpellingsItCannotResolve(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	enterSandbox(t, "/home/alex-example")
	src := messagesNaming(now,
		"/home/alex-example/.persona/assistant/.scratch/plan.md",
		"/data00/home/alex-example/.persona/assistant/.scratch/plan.md",
		"~/.persona/assistant/.scratch/plan.md",
		"/data00/home/someone-else/trip/plan.md")
	cat, err := NewCollector(src, func() time.Time { return now }).Collect(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range cat.Artifacts {
		got = append(got, a.Path)
	}
	slices.Sort(got)
	want := []string{"/data00/home/someone-else/trip/plan.md", "/home/alex-example/.persona/assistant/.scratch/plan.md"}
	if !slices.Equal(got, want) {
		t.Fatalf("want one entry per file %q, got %q", want, got)
	}
}

func TestSandboxToggleKeepsOneEntryAndItsPin(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	root := t.TempDir()
	disk, link := filepath.Join(root, "disk1", "alex"), filepath.Join(root, "home", "alex")
	for _, dir := range []string{filepath.Join(disk, "trip"), filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(disk, link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(disk, "trip", "plan.md"), []byte("# Plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	storage := newFakeStorage()
	open := func(paths ...string) (*Catalog, *PrefsStore) {
		prefs := NewPrefsStore(storage, clock)
		cat, err := NewCollectorWithStores(messagesNaming(now, paths...), NewIndexStore(storage), prefs, "", clock).Collect(context.Background(), true)
		if err != nil {
			t.Fatal(err)
		}
		return cat, prefs
	}
	viaLink, viaReal := filepath.Join(link, "trip", "plan.md"), filepath.Join(disk, "trip", "plan.md")

	enterSandbox(t, link)
	cat, prefs := open(viaLink)
	if len(cat.Artifacts) != 1 {
		t.Fatalf("sandboxed first run: %+v", cat.Artifacts)
	}
	id := cat.Artifacts[0].ID
	if _, err := prefs.TogglePin(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name  string
		enter func(*testing.T, string)
	}{{"sandbox off", leaveSandbox}, {"sandbox on again", enterSandbox}} {
		step.enter(t, link)
		cat, prefs = open(viaReal, viaLink)
		if len(cat.Artifacts) != 1 || cat.Artifacts[0].ID != id {
			t.Fatalf("%s: want the same single entry %s, got %+v", step.name, id, cat.Artifacts)
		}
		if !prefs.Load(context.Background()).IsPinned(cat.Artifacts[0].ID) {
			t.Fatalf("%s: the pin was lost", step.name)
		}
	}
}
