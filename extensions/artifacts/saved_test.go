package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// keptSource notes from which line on each session was read, and can hold back the answer whether one may be read.
type keptSource struct {
	*fakeHubSource
	mu      sync.Mutex
	gone    atomic.Bool // the hub does not give the conversation any more
	from    []int
	gate    chan struct{}
	breakAt int // a page after this line fails
}

func (s *keptSource) MayRead(ctx context.Context, id string, after int) error {
	if s.gate != nil {
		<-s.gate
	}
	if s.gone.Load() {
		return errGone
	}
	return s.fakeHubSource.MayRead(ctx, id, after)
}

func (s *keptSource) SessionItems(ctx context.Context, mid, sid string, after int) (itemsPage, error) {
	s.mu.Lock()
	s.from = append(s.from, after)
	s.mu.Unlock()
	if s.breakAt > 0 && after >= s.breakAt {
		return itemsPage{}, errors.New("offline")
	}
	return s.fakeHubSource.SessionItems(ctx, mid, sid, after)
}

func (s *keptSource) readFrom() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.from
	s.from = nil
	return from
}

// After a restart a conversation shows the list it had and reads only what is new. What is kept never shows another
// conversation's files, nor one's own before the hub gives the conversation again with the same history, and it finds
// what reading from the start finds.
func TestListIsKeptOverARestart(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	wrote := func(seq int, name string) hubSessionItem {
		return hubSessionItem{Seq: seq, TS: now, Kind: "tool_use", ToolName: "Write", ToolInput: json.RawMessage(`{"file_path":"/work/trip/` + name + `"}`)}
	}
	said := func(seq int, text string) hubSessionItem {
		return hubSessionItem{Seq: seq, TS: now, Kind: "text", Role: "assistant", Text: text}
	}
	persona, agent := Focus{ID: "chat"}, Focus{MachineID: "m1", ID: "worker"}
	type world struct {
		*keptSource
		dir string
		now time.Time
	}
	setup := func(t *testing.T) *world {
		w := &world{dir: filepath.Join(t.TempDir(), "cache", savedFolder), now: now}
		w.keptSource = &keptSource{fakeHubSource: &fakeHubSource{history: "a", pageSize: 2, cwd: "/work", machines: []hubMachine{{ID: "m1", Kind: "local"}},
			msgs: map[string][]wire.AssistantMessage{"chat": {}, "other": {}},
			items: map[string][]hubSessionItem{
				"m1/chat":   {wrote(1, "plan.md"), wrote(2, "later.md"), said(3, "A private word. See /work/trip/plan.md")},
				"m1/other":  {wrote(1, "other.md"), said(2, "file: /work/trip/other.md"), said(3, "Done")},
				"m1/worker": {wrote(1, "draft.md"), said(2, "file: /work/trip/draft.md"), said(3, "Done")},
			}}}
		return w
	}
	start := func(w *world) *Collector {
		c := NewCollector(w.keptSource, "/home/alex-example", func() time.Time { return w.now })
		c.saved.dir = w.dir
		return c
	}
	list := func(c *Collector, focus Focus) string {
		files, _, _ := c.Show(context.Background(), focus, false)
		var names []string
		for _, art := range files {
			names = append(names, art.Title)
		}
		return strings.Join(names, " ")
	}
	expect := func(t *testing.T, what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: lists %q, want %q", what, got, want)
		}
	}

	t.Run("reads only what is new, and misses nothing", func(t *testing.T) {
		w := setup(t)
		first := start(w)
		expect(t, "first", list(first, persona), "plan.md")
		expect(t, "first", list(first, agent), "draft.md")
		w.items["m1/chat"] = append(w.items["m1/chat"], said(4, "and /work/trip/later.md"), wrote(5, "new.md"), said(6, "file: /work/trip/new.md"))
		w.readFrom()
		again := start(w)
		expect(t, "restarted", list(again, persona), "later.md new.md plan.md")
		for _, from := range w.readFrom() {
			if from < 3 {
				t.Errorf("read again from line %d", from)
			}
		}
		expect(t, "restarted", list(again, agent), "draft.md")
		expect(t, "another conversation", list(again, Focus{ID: "other"}), "other.md")
		w.dir = ""
		expect(t, "from the start", list(start(w), persona), "later.md new.md plan.md")
	})
	t.Run("shows nothing before the hub gives it again", func(t *testing.T) {
		w := setup(t)
		list(start(w), persona)
		w.gate = make(chan struct{})
		c := start(w)
		c.firstWait = 50*time.Millisecond - savedWaitMore
		expect(t, "not answered yet", list(c, persona), "")
		w.gone.Store(true)
		close(w.gate)
		c.firstWait = time.Second
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Millisecond) {
			if _, _, err := c.Show(context.Background(), persona, false); errors.Is(err, errGone) {
				break
			}
		}
		expect(t, "deleted", list(c, persona), "")
	})
	t.Run("an Agent session that is gone", func(t *testing.T) {
		w := setup(t)
		list(start(w), agent)
		delete(w.items, "m1/worker")
		c := start(w)
		expect(t, "gone", list(c, agent), "")
		if left, _ := os.ReadDir(w.dir); len(left) != 0 {
			t.Errorf("%d files are kept of it", len(left))
		}
	})
	t.Run("one that goes while it is open", func(t *testing.T) {
		w := setup(t)
		c := start(w)
		expect(t, "open", list(c, agent), "draft.md")
		delete(w.items, "m1/worker")
		w.now = w.now.Add(time.Hour)
		list(c, agent)
		for until := time.Now().Add(5 * time.Second); time.Now().Before(until) && list(c, agent) != ""; time.Sleep(5 * time.Millisecond) {
		}
		expect(t, "gone", list(c, agent), "")
	})
	t.Run("cleared", func(t *testing.T) {
		w := setup(t)
		list(start(w), persona)
		w.history, w.items["m1/chat"] = "b", []hubSessionItem{said(9, "Hello"), wrote(10, "fresh.md"), said(11, "file: /work/trip/fresh.md")}
		expect(t, "cleared", list(start(w), persona), "fresh.md")
		w.history, w.items["m1/chat"] = "c", nil
		expect(t, "empty", list(start(w), persona), "")
	})
	t.Run("archived", func(t *testing.T) {
		w := setup(t)
		list(start(w), persona)
		w.archived = true
		w.readFrom()
		expect(t, "archived", list(start(w), persona), "plan.md")
		if from := w.readFrom(); from[0] != 0 {
			t.Errorf("an archived conversation is read on from line %d", from[0])
		}
		if left, _ := os.ReadDir(w.dir); len(left) != 0 {
			t.Error("an archived conversation is kept")
		}
	})
	t.Run("a reading that broke off is not kept", func(t *testing.T) {
		w := setup(t)
		w.breakAt = 2
		list(start(w), persona)
		w.breakAt = 0
		w.readFrom()
		expect(t, "after it", list(start(w), persona), "plan.md")
		if from := w.readFrom(); from[0] != 0 {
			t.Errorf("read on from line %d", from[0])
		}
	})
	t.Run("what cannot be trusted is not used", func(t *testing.T) {
		w := setup(t)
		c := start(w)
		list(c, persona)
		file := c.saved.file(persona)
		good, err := os.ReadFile(file)
		if err != nil || strings.Contains(string(good), "private word") {
			t.Fatalf("kept: %v\n%s", err, good)
		}
		for name, raw := range map[string]string{
			"cut off":              string(good[:len(good)/2]),
			"other rules":          strings.Replace(string(good), fmt.Sprintf(`"rules":%d`, savedRules), `"rules":99`, 1),
			"another's":            strings.Replace(string(good), `"id":"chat"`, `"id":"other"`, 1),
			"ahead of the session": strings.Replace(string(good), `"after":3`, `"after":300`, 1),
		} {
			if err := os.WriteFile(file, []byte(strings.ReplaceAll(raw, "plan.md", "wrong.md")), 0o600); err != nil {
				t.Fatal(err)
			}
			expect(t, name, list(start(w), persona), "plan.md")
		}
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(good), "/work/trip/plan.md", "/home/alex-example/.ssh/plan.md")), 0o600); err != nil {
			t.Fatal(err)
		}
		expect(t, "a path the policy keeps out", list(start(w), persona), "")
	})
	t.Run("only the latest are kept", func(t *testing.T) {
		w := setup(t)
		store := savedStore{dir: w.dir, now: time.Now}
		for i := range savedMost + 9 {
			store.save(&savedConversation{Rules: savedRules, Focus: Focus{ID: fmt.Sprint(i)}, After: 1, History: "a"})
		}
		left, _ := os.ReadDir(w.dir)
		if len(left) != savedMost || store.load(Focus{ID: fmt.Sprint(savedMost + 8)}) == nil {
			t.Errorf("%d conversations are kept", len(left))
		}
	})
}

// A web page and what is on another computer open in the app's own viewer; the panel previews the rest itself, and
// nothing the path policy keeps out is opened.
func TestRowsOpenInTheAppsViewer(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	home := t.TempDir()
	dir := filepath.Join(home, "trip")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, name := range []string{"route map.html", "tickets.pdf", "plan.md", "costs.csv", "photo.png"} {
		paths = append(paths, filepath.Join(dir, name))
		if err := os.WriteFile(paths[len(paths)-1], makeSamplePNG(t), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(home, ".ssh", "id_rsa.html")
	if err := os.MkdirAll(filepath.Dir(secret), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "linked.html")); err != nil {
		t.Fatal(err)
	}
	paths = append(paths, filepath.Join(dir, "linked.html"), filepath.Join(dir, "gone.html"))
	clock := func() time.Time { return now }
	src := messagesNaming(now, paths...)
	app := &App{Collector: NewCollector(src, home, clock), HomeDir: home, Now: clock}
	opens := func(c *wire.UIConversation) map[string]string {
		out := map[string]string{}
		for _, s := range panel(t, app, c, pageState{}, "", nil).Sections {
			for _, row := range s.Items {
				if row.Type == wire.ComponentRow {
					out[row.Title] = row.Action.Open
				}
			}
		}
		return out
	}
	got := opens(tripChat)
	for name, want := range map[string]bool{"route map.html": true, "tickets.pdf": true, "plan.md": false, "costs.csv": false, "photo.png": false, "linked.html": false, "gone.html": false} {
		open, listed := got[name]
		if target := "persona://file/hub/" + url.PathEscape(filepath.Join(dir, name)); !listed || (open == target) != want || !want && open != "" {
			t.Errorf("%s: listed=%v opens %q", name, listed, open)
		}
	}
	src.machines, src.wroteAll = []hubMachine{{ID: "m2", Name: "Studio Laptop"}}, ""
	src.items = map[string][]hubSessionItem{"m2/s": {{Seq: 1, TS: now, Kind: "text", Role: "assistant", Text: "file: /work/trip/far.md"}}}
	if got := opens(&wire.UIConversation{Kind: wire.UIConversationKindAgent, ID: "s", MachineID: "m2"}); got["far.md"] != "persona://file/m2/%2Fwork%2Ftrip%2Ffar.md" {
		t.Errorf("on another computer: %q", got)
	}
}
