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
		wroteAll: "hub", msgs: map[string][]wire.AssistantMessage{"conv": msgs},
	}
}

func filesOf(t *testing.T, c *Collector) []Artifact {
	t.Helper()
	files, done, err := c.Show(context.Background(), Focus{ID: "conv"}, false)
	if err != nil || !done {
		t.Fatalf("reading: done=%v, %v", done, err)
	}
	return files
}

func viewJSON(t *testing.T, app *App, state pageState) string {
	t.Helper()
	view := panel(t, app, tripChat, state, "", nil)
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
		app := &App{Collector: NewCollector(src, "", clock), Now: clock}
		files := filesOf(t, app.Collector)
		if len(files) != 3 {
			t.Fatalf("listed %d artifacts, want all 3: %+v", len(files), files)
		}
		ids := map[string]string{}
		for _, a := range files {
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
	files := filesOf(t, NewCollector(src, "", func() time.Time { return now }))
	var got []string
	for _, a := range files {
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
	open := func(paths ...string) ([]Artifact, *PrefsStore) {
		prefs := NewPrefsStore(storage, clock)
		return filesOf(t, NewCollector(messagesNaming(now, paths...), "", clock)), prefs
	}
	viaLink, viaReal := filepath.Join(link, "trip", "plan.md"), filepath.Join(disk, "trip", "plan.md")

	enterSandbox(t, link)
	files, prefs := open(viaLink)
	if len(files) != 1 {
		t.Fatalf("sandboxed first run: %+v", files)
	}
	id := files[0].ID
	if _, err := prefs.TogglePin(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name  string
		enter func(*testing.T, string)
		paths []string
	}{{"sandbox off", leaveSandbox, []string{viaReal, viaLink}}, {"sandbox on again", enterSandbox, []string{viaLink}}} {
		step.enter(t, link)
		files, prefs = open(step.paths...)
		if len(files) != 1 || files[0].ID != id {
			t.Fatalf("%s: want the same single entry %s, got %+v", step.name, id, files)
		}
		if !prefs.Load(context.Background()).IsPinned(files[0].ID) {
			t.Fatalf("%s: the pin was lost", step.name)
		}
	}
}
