package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type fakeStorage struct {
	mu      sync.Mutex
	entries map[string]wire.StorageEntry
	seq     int
}

func newFakeStorage() *fakeStorage {
	return &fakeStorage{entries: map[string]wire.StorageEntry{}}
}

func (f *fakeStorage) StorageGet(_ context.Context, key string) (wire.StorageEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[key]
	if !ok {
		return wire.StorageEntry{}, &ext.Error{Code: "not_found", Message: "no such key"}
	}
	return e, nil
}

func (f *fakeStorage) StorageRequest(_ context.Context) (wire.StorageRequestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	return wire.StorageRequestResult{RequestID: fmt.Sprintf("req_%d", f.seq)}, nil
}

func (f *fakeStorage) StorageTransaction(_ context.Context, p wire.StorageTransactionParams) (wire.StorageTransactionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var items []wire.StorageMutationItem
	for _, op := range p.Operations {
		if op.Kind == "put" {
			if op.Revision != nil && f.entries[op.Key].Revision != *op.Revision { // "" asks that there is none
				return wire.StorageTransactionResult{}, &ext.Error{Code: "storage_conflict", Message: "revision conflict"}
			}
			f.seq++
			rev := fmt.Sprintf("rev_%d", f.seq)
			f.entries[op.Key] = wire.StorageEntry{Revision: rev, Data: op.Data}
			items = append(items, wire.StorageMutationItem{Key: op.Key, Revision: rev})
		}
	}
	return wire.StorageTransactionResult{Items: items}, nil
}

// fakeHubSource answers like the hub: pages after a line, oldest first, pageSize lines each (0: all at once).
type fakeHubSource struct {
	machines []hubMachine
	items    map[string][]hubSessionItem // by machine/session
	history  string
	cwd      string
	archived bool
	msgs     map[string][]wire.AssistantMessage
	pageSize int
	failure  error
	wroteAll string // the computer where every file a Persona conversation hands over was written by it
	mu       sync.Mutex
	asked    []string // sessions whose lines were given
	calls    atomic.Int32
}

func pageAfter[T any](all []T, after, size int, seq func(T) int) (page []T, more bool) {
	for _, one := range all {
		if seq(one) <= after {
			continue
		}
		if size > 0 && len(page) >= size && seq(page[len(page)-1]) != seq(one) { // the hub never splits a line
			return page, true
		}
		page = append(page, one)
	}
	return page, false
}

func (f *fakeHubSource) Machines(context.Context) ([]hubMachine, error) {
	if f.wroteAll != "" {
		return []hubMachine{{ID: f.wroteAll, Kind: "local"}}, f.failure
	}
	return f.machines, f.failure
}

func (f *fakeHubSource) SessionInfo(context.Context, string, string) (sessionInfo, error) {
	return sessionInfo{Cwd: f.cwd, Archived: f.archived}, f.failure
}

func (f *fakeHubSource) SessionItems(_ context.Context, mid, sid string, after int) (itemsPage, error) {
	f.calls.Add(1)
	if f.failure != nil {
		return itemsPage{}, f.failure
	}
	lines, ok := f.items[mid+"/"+sid]
	if !ok && mid == f.wroteAll {
		for _, msg := range f.msgs[sid] {
			for _, m := range reFileLine.FindAllStringSubmatch(msg.Text, -1) {
				input, _ := json.Marshal(map[string]string{"file_path": m[1]})
				lines, ok = append(lines, hubSessionItem{Seq: msg.Seq, TS: msg.At, Kind: "tool_use", ToolName: "Write", ToolInput: input}), true
			}
		}
	}
	if !ok {
		return itemsPage{}, errGone
	}
	for _, msg := range f.msgs[sid] { // the session behind a Persona conversation has its words too
		lines = append(slices.Clip(lines), hubSessionItem{Seq: msg.Seq, TS: msg.At, Kind: "text", Role: string(msg.Role), Text: msg.Text})
	}
	slices.SortStableFunc(lines, func(a, b hubSessionItem) int { return cmp.Compare(a.Seq, b.Seq) })
	f.mu.Lock()
	f.asked = append(f.asked, sid)
	f.mu.Unlock()
	items, more := pageAfter(lines, after, f.pageSize, func(it hubSessionItem) int { return it.Seq })
	return itemsPage{Items: items, MoreAfter: more, History: f.history}, nil
}

func (f *fakeHubSource) SessionEnd(_ context.Context, mid, sid string) (last int, err error) {
	lines, ok := f.items[mid+"/"+sid]
	if !ok && mid != f.wroteAll && f.failure == nil {
		return 0, errGone
	}
	for _, it := range lines {
		last = max(last, it.Seq)
	}
	for _, msg := range f.msgs[sid] {
		last = max(last, msg.Seq)
	}
	return last, f.failure
}

func (f *fakeHubSource) MayRead(_ context.Context, id string, _ int) error {
	f.calls.Add(1)
	if _, ok := f.msgs[id]; !ok && f.failure == nil {
		return errGone
	}
	return f.failure
}

var tripChat = &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "conv"}

// panel draws the panel beside c, or acts in it, and checks the hub would take the page.
func panel(t *testing.T, app *App, c *wire.UIConversation, st pageState, action string, values map[string]string) *wire.View {
	t.Helper()
	r := &ext.UIRequest{UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "en",
		Conversation: c, State: ext.EncodeState(st), Action: action, Values: values}}
	view, err := app.Render(context.Background(), r)
	if action != "" {
		var res *ext.ActionResult
		if res, err = app.Action(context.Background(), r); err == nil {
			view = res.View
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	assertValidExtensionView(t, view)
	return view
}

// rowTitles are the listed files, in order.
func rowTitles(v *wire.View) string {
	var out []string
	for _, s := range v.Sections {
		for _, item := range s.Items {
			if item.Type == wire.ComponentRow {
				out = append(out, item.Title)
			}
		}
	}
	return strings.Join(out, " ")
}

func assertValidExtensionView(t *testing.T, v *wire.View) {
	t.Helper()
	if v == nil {
		t.Fatal("rendered nil view")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	var decoded wire.View
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal view: %v", err)
	}
	for _, a := range wire.Actions(&decoded) { // a file opens beside a conversation (nwverse/persona#41716); the SDK here is older
		if strings.HasPrefix(a.Open, "persona://file/") && wire.CheckAssistantOpen(a.Open) == nil {
			a.Open = ""
		}
	}
	if dropped := wire.StripAssistantFieldsForExtensionPage(&decoded, "artifacts"); len(dropped) > 0 {
		t.Fatalf("extension view had disallowed fields dropped: %v", dropped)
	}
	if err := wire.CheckView(&decoded); err != nil {
		t.Fatalf("wire.CheckView failed: %v\nview JSON: %s", err, string(raw))
	}
}

// A long list folds by month, searches, pins, and removes and restores only what this conversation holds.
func TestLongListFoldsSearchesPinsAndRestores(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	disk := filepath.Join(dir, "report-0.md")
	if err := os.WriteFile(disk, []byte("# Keep me untouched"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := messagesNaming(now.Add(-time.Hour), disk)
	for i, at := range []time.Time{now.Add(-6 * time.Hour), now.AddDate(0, -1, 0), now.AddDate(0, -2, 0)} {
		for j := range 4 {
			src.msgs["conv"] = append(src.msgs["conv"], wire.AssistantMessage{Seq: 10*(i+1) + j, At: at, Role: "assistant", Text: fmt.Sprintf("file: /Users/alex/Docs/m%d-%d.pdf", i, j)})
		}
	}
	src.msgs["other"] = []wire.AssistantMessage{{Seq: 1, At: now.Add(-time.Hour), Role: "assistant", Text: "file: /Users/alex/Docs/other.md"}}
	storage := newFakeStorage()
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollector(src, dir, clock), Store: NewPrefsStore(storage, clock), HomeDir: dir, Now: clock}
	other := &wire.UIConversation{Kind: wire.UIConversationKindAssistant, ID: "other"}

	v := panel(t, app, tripChat, pageState{}, "", nil)
	folded := 0
	for _, s := range v.Sections {
		if s.Collapsed == wire.SectionFoldFlagTrue {
			folded++
		}
	}
	if v.Search == nil || folded != 2 {
		t.Errorf("13 files: search=%v, %d months folded, want search and 2", v.Search != nil, folded)
	}
	if v.Tabs != nil || v.Filter != nil {
		t.Errorf("the panel has type tabs or a conversation drop-down")
	}
	if got := rowTitles(panel(t, app, tripChat, pageState{}, "search", map[string]string{"q": "M1-2"})); got != "m1-2.pdf" {
		t.Errorf("search finds %q", got)
	}

	old := MakeArtifactID("", "/Users/alex/Docs/m2-3.pdf")
	if v = panel(t, app, tripChat, pageState{}, "pin", map[string]string{"id": old}); v.Sections[0].Key != "pinned" || !strings.HasPrefix(rowTitles(v), "m2-3.pdf ") {
		t.Errorf("a pinned file is not on top: %s", rowTitles(v))
	}
	// Pins outlast a restart, and show only beside the conversation that made the file.
	app = &App{Collector: NewCollector(src, dir, clock), Store: NewPrefsStore(storage, clock), HomeDir: dir, Now: clock}
	if v = panel(t, app, tripChat, pageState{}, "", nil); v.Sections[0].Key != "pinned" {
		t.Error("the pin did not outlast a restart")
	}
	if got := rowTitles(panel(t, app, other, pageState{}, "", nil)); got != "other.md" {
		t.Errorf("another conversation shows %q", got)
	}

	id, otherID := MakeArtifactID("", disk), MakeArtifactID("", "/Users/alex/Docs/other.md")
	if got := rowTitles(panel(t, app, tripChat, pageState{}, "hide", map[string]string{"id": id})); strings.Contains(got, "report-0") {
		t.Errorf("a removed file is listed: %s", got)
	}
	panel(t, app, tripChat, pageState{}, "hide", map[string]string{"id": otherID}) // not a file of this conversation
	if got := rowTitles(panel(t, app, other, pageState{}, "", nil)); got != "other.md" {
		t.Errorf("a file was removed from beside another conversation: %q", got)
	}
	panel(t, app, other, pageState{}, "hide", map[string]string{"id": otherID})
	if got := rowTitles(panel(t, app, tripChat, pageState{}, "restore", nil)); !strings.Contains(got, "report-0") {
		t.Errorf("restore did not bring the file back: %s", got)
	}
	if got := rowTitles(panel(t, app, other, pageState{}, "", nil)); got != "" {
		t.Errorf("restore reached another conversation: %q", got)
	}
	if raw, err := os.ReadFile(disk); err != nil || string(raw) != "# Keep me untouched" {
		t.Errorf("the file was changed: %q %v", raw, err)
	}
}

func TestLocalizationCompleteness(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	for _, locale := range []string{"zh-Hans", "en", "ja"} {
		tr := textsFor(locale)
		if tr.title == "" || tr.emptyNowhereTitle == "" || tr.searchPlaceholder == "" ||
			tr.actionPin == "" || tr.actionCopyPath == "" || tr.actionRemove == "" ||
			tr.missingTag == "" || tr.previewRemoteNote == "" || tr.previewBlocked == "" {
			t.Errorf("locale %q has empty required text fields", locale)
		}
		if tr.relativeTime(now, now.Add(-5*time.Minute)) == "" || tr.monthLabel(now) == "" {
			t.Errorf("locale %q returned empty time formatting", locale)
		}
	}
	for _, langFile := range []string{"l10n/en.json", "l10n/ja.json"} {
		raw, err := os.ReadFile(langFile)
		if err != nil {
			t.Fatalf("read %s: %v", langFile, err)
		}
		var doc struct {
			Name        string            `json:"name"`
			Description string            `json:"description"`
			UI          map[string]string `json:"ui"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("parse %s: %v", langFile, err)
		}
		if doc.Name == "" || doc.Description == "" || doc.UI[uiPagePanel] == "" {
			t.Fatalf("%s missing required manifest translation fields: %+v", langFile, doc)
		}
	}
}

// Files of one name show the folder that tells them apart; the others stay plain.
func TestNamesakesShowTheirFolder(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	src := messagesNaming(now, "/work/one/REPORT.md", "/work/two/REPORT.md", "/work/a/out/map.png", "/work/b/out/map.png", "/work/one/plan.md")
	app := &App{Collector: NewCollector(src, "/home/alex-example", clock), Now: clock}
	got := map[string]bool{}
	for _, row := range panel(t, app, tripChat, pageState{}, "", nil).Sections[0].Items {
		folder, _, _ := strings.Cut(row.Subtitle, " · ")
		got[row.Title+" in "+folder] = true
	}
	for _, want := range []string{"REPORT.md in one", "REPORT.md in two", "map.png in a/out", "map.png in b/out", "plan.md in Just now"} {
		if !got[want] {
			t.Errorf("no row %q: %v", want, got)
		}
	}
}
