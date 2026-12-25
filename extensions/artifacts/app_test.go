package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
		return wire.StorageEntry{}, os.ErrNotExist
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
			if op.Revision != nil && *op.Revision != "" && f.entries[op.Key].Revision != *op.Revision {
				return wire.StorageTransactionResult{}, fmt.Errorf("revision conflict")
			}
			f.seq++
			rev := fmt.Sprintf("rev_%d", f.seq)
			f.entries[op.Key] = wire.StorageEntry{Revision: rev, Data: op.Data}
			items = append(items, wire.StorageMutationItem{Key: op.Key, Revision: rev})
		}
	}
	return wire.StorageTransactionResult{Items: items}, nil
}

type fakeHubSource struct {
	machines []hubMachine
	todos    []hubTodo
	sessions []hubSession
	items    map[string][]hubSessionItem
	convs    []wire.AssistantConversation
	msgs     map[string][]wire.AssistantMessage
	calls    atomic.Int32
}

func (f *fakeHubSource) Machines(_ context.Context) ([]hubMachine, error) {
	f.calls.Add(1)
	return f.machines, nil
}

func (f *fakeHubSource) Todos(_ context.Context, limit, closedLimit int) ([]hubTodo, error) {
	f.calls.Add(1)
	maxOut := limit + closedLimit
	if maxOut > 0 && len(f.todos) > maxOut {
		return f.todos[:maxOut], nil
	}
	return f.todos, nil
}

func (f *fakeHubSource) Sessions(_ context.Context) ([]hubSession, error) {
	f.calls.Add(1)
	return f.sessions, nil
}

func (f *fakeHubSource) SessionItems(_ context.Context, mid, sid string, _ int) ([]hubSessionItem, error) {
	f.calls.Add(1)
	return f.items[mid+"/"+sid], nil
}

func (f *fakeHubSource) AssistantConversations(_ context.Context, limit int) ([]wire.AssistantConversation, error) {
	f.calls.Add(1)
	if limit > 0 && len(f.convs) > limit {
		return f.convs[:limit], nil
	}
	return f.convs, nil
}

func (f *fakeHubSource) AssistantMessages(_ context.Context, convID string, _ int) ([]wire.AssistantMessage, error) {
	f.calls.Add(1)
	return f.msgs[convID], nil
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
	if dropped := wire.StripAssistantFieldsForExtensionPage(&decoded, "artifacts"); len(dropped) > 0 {
		t.Fatalf("extension view had disallowed fields dropped: %v", dropped)
	}
	if err := wire.CheckView(&decoded); err != nil {
		t.Fatalf("wire.CheckView failed: %v\nview JSON: %s", err, string(raw))
	}
}

func TestAppNavPageSidePanelProgressiveDisclosureAndDetailPreview(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	tmp := t.TempDir()
	docsDir := filepath.Join(tmp, "Documents")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	selfMD := filepath.Join(docsDir, "packing-list.md")
	if err := os.WriteFile(selfMD, []byte("# Packing List\n- Passport\n- Umbrella\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentCSV := filepath.Join(docsDir, "hotel-budget.csv")
	if err := os.WriteFile(agentCSV, []byte("Hotel,Nightly\nRyokan A,180\nHotel B,140\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	src := &fakeHubSource{
		machines: []hubMachine{
			{ID: "hub-local", Name: "Home Server", Kind: "local", Online: true},
			{ID: "laptop-2", Name: "Studio Laptop", Online: true},
		},
		convs: []wire.AssistantConversation{
			{ID: "conv-trip", Title: "Autumn Kyoto Trip", Updated: now.Add(-10 * time.Minute)},
			{ID: "conv-home", Title: "Home Renovation", Updated: now.Add(-2 * time.Hour)},
		},
		msgs: map[string][]wire.AssistantMessage{
			"conv-trip": {
				{Seq: 1, At: now.Add(-15 * time.Minute), Role: "assistant", Text: "I prepared the packing list:\nfile: " + selfMD},
			},
			"conv-home": {
				{Seq: 1, At: now.Add(-3 * time.Hour), Role: "assistant", Text: "Saved layout:\nfile: /Users/alex/Design/floorplan.pdf"},
			},
		},
		todos: []hubTodo{
			{
				ID:        "todo-budget",
				Title:     "Compare hotels & budget",
				Origin:    "conv-trip",
				UpdatedAt: now.Add(-5 * time.Minute),
				Agents: []hubTodoAgent{
					{MachineID: "hub-local", SessionID: "sess-budget", Title: "Budget agent"},
				},
				GoalReview: &struct {
					Artifacts []hubTodoArtifact `json:"artifacts"`
				}{
					Artifacts: []hubTodoArtifact{
						{Kind: "file", MachineID: "hub-local", Path: agentCSV, ObservedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)},
					},
				},
			},
			{
				ID:        "todo-remote",
				Title:     "Export slide deck",
				Origin:    "conv-trip",
				UpdatedAt: now.Add(-20 * time.Minute),
				Agents: []hubTodoAgent{
					{MachineID: "laptop-2", SessionID: "sess-slides", Title: "Slides agent"},
				},
				GoalReview: &struct {
					Artifacts []hubTodoArtifact `json:"artifacts"`
				}{
					Artifacts: []hubTodoArtifact{
						{Kind: "file", MachineID: "laptop-2", Path: "/Users/alex/Slides/kyoto-brief.pdf", ObservedAt: now.Add(-20 * time.Minute).Format(time.RFC3339)},
					},
				},
			},
		},
	}

	app := &App{
		Collector: NewCollector(src, func() time.Time { return now }),
		Store:     NewPrefsStore(newFakeStorage(), func() time.Time { return now }),
		HomeDir:   tmp,
		Now:       func() time.Time { return now },
	}

	// 1. nav_page defaults to all conversations (4 items <= 8 -> no search/tabs).
	navView, err := app.Render(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{Contribution: uiPageAll, Placement: wire.PlacementNavPage, Locale: "zh-Hans"},
	})
	if err != nil {
		t.Fatalf("nav Render: %v", err)
	}
	assertValidExtensionView(t, navView)
	if navView.Search != nil || navView.Tabs != nil {
		t.Fatalf("expected no search/tabs for <= 8 items, got search=%v tabs=%v", navView.Search != nil, navView.Tabs != nil)
	}
	if navView.Filter == nil || navView.Filter.Value != scopeAll {
		t.Fatalf("nav_page default scope = %+v, want %q", navView.Filter, scopeAll)
	}

	// 2. side_panel defaults to the most recent conversation with artifacts ("conv-trip").
	panelView, err := app.Render(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "zh-Hans"},
	})
	if err != nil {
		t.Fatalf("panel Render: %v", err)
	}
	assertValidExtensionView(t, panelView)
	if panelView.Filter == nil || panelView.Filter.Value != "conv-trip" {
		t.Fatalf("side_panel default scope = %+v, want conv-trip", panelView.Filter)
	}

	// Check Persona self-produced item has NO "来自：" while dispatched Agent item has "来自：Compare hotels & budget".
	var selfID, remoteID string
	for _, sec := range panelView.Sections {
		for _, item := range sec.Items {
			if item.Type != wire.ComponentRow {
				continue
			}
			if item.Title == "packing-list.md" {
				selfID = item.Key
				if strings.Contains(item.Subtitle, "来自：") {
					t.Errorf("Persona self-produced item should not have source prefix, got %q", item.Subtitle)
				}
			}
			if item.Title == "hotel-budget.csv" && !strings.Contains(item.Subtitle, "来自：Compare hotels & budget") {
				t.Errorf("dispatched Agent item missing quiet source subtitle, got %q", item.Subtitle)
			}
			if item.Title == "kyoto-brief.pdf" {
				remoteID = item.Key
				if !strings.Contains(item.Subtitle, "Studio Laptop") {
					t.Errorf("remote item missing friendly computer name, got %q", item.Subtitle)
				}
			}
		}
	}
	if selfID == "" || remoteID == "" {
		t.Fatalf("expected selfID and remoteID in side panel, got self=%q remote=%q", selfID, remoteID)
	}

	// 3. Open local markdown detail preview and verify MarkdownComponent + valid wire View.
	openSelf, err := app.Action(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{
			Contribution: uiPagePanel,
			Placement:    wire.PlacementSidePanel,
			Locale:       "zh-Hans",
			State:        panelView.State,
			Action:       "open",
			Values:       map[string]string{"id": selfID},
		},
	})
	if err != nil || openSelf.View == nil {
		t.Fatalf("open local md: (%+v, %v)", openSelf, err)
	}
	assertValidExtensionView(t, openSelf.View)
	hasMarkdown := false
	for _, sec := range openSelf.View.Sections {
		for _, item := range sec.Items {
			if item.Type == wire.ComponentMarkdown && strings.Contains(item.Text, "Passport") {
				hasMarkdown = true
			}
		}
	}
	if !hasMarkdown {
		t.Fatalf("expected inline Markdown preview for local packing-list.md")
	}

	// 4. Open remote PDF detail preview and verify location + CopyAction + persona://session open link.
	openRemote, err := app.Action(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{
			Contribution: uiPagePanel,
			Placement:    wire.PlacementSidePanel,
			Locale:       "zh-Hans",
			State:        panelView.State,
			Action:       "open",
			Values:       map[string]string{"id": remoteID},
		},
	})
	if err != nil || openRemote.View == nil {
		t.Fatalf("open remote pdf: (%+v, %v)", openRemote, err)
	}
	assertValidExtensionView(t, openRemote.View)
	hasCopy, hasSessionOpen := false, false
	for _, sec := range openRemote.View.Sections {
		for _, item := range sec.Items {
			if item.Type == wire.ComponentButton && item.Action != nil {
				if item.Action.Copy != nil && item.Action.Copy.Text == "/Users/alex/Slides/kyoto-brief.pdf" {
					hasCopy = true
				}
				if item.Action.Open == "persona://session/laptop-2/sess-slides" {
					hasSessionOpen = true
				}
			}
		}
	}
	if !hasCopy || !hasSessionOpen {
		t.Fatalf("remote detail missing expected actions: hasCopy=%v hasSessionOpen=%v", hasCopy, hasSessionOpen)
	}
}

func TestAppLongListFoldingSearchTabsPinAndHide(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	tmp := t.TempDir()
	docsDir := filepath.Join(tmp, "Documents")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	diskFile := filepath.Join(docsDir, "report-0.md")
	if err := os.WriteFile(diskFile, []byte("# Keep me untouched"), 0o600); err != nil {
		t.Fatal(err)
	}

	var msgs []wire.AssistantMessage
	// 5 recent items + 7 older items across Nov and Oct = 12 items (> 8 threshold).
	msgs = append(msgs, wire.AssistantMessage{
		Seq: 1, At: now.Add(-1 * time.Hour), Role: "assistant",
		Text: "file: " + diskFile,
	})
	for i := 1; i <= 4; i++ {
		msgs = append(msgs, wire.AssistantMessage{
			Seq: i + 1, At: now.Add(-time.Duration(i*6) * time.Hour), Role: "assistant",
			Text: fmt.Sprintf("file: /Users/alex/Docs/recent-%d.csv", i),
		})
	}
	for i := 1; i <= 4; i++ {
		msgs = append(msgs, wire.AssistantMessage{
			Seq: 10 + i, At: time.Date(2026, 11, 20-i, 10, 0, 0, 0, time.UTC), Role: "assistant",
			Text: fmt.Sprintf("file: /Users/alex/Docs/nov-%d.pdf", i),
		})
	}
	for i := 1; i <= 3; i++ {
		msgs = append(msgs, wire.AssistantMessage{
			Seq: 20 + i, At: time.Date(2026, 10, 15-i, 10, 0, 0, 0, time.UTC), Role: "assistant",
			Text: fmt.Sprintf("file: /Users/alex/Docs/oct-%d.html", i),
		})
	}

	src := &fakeHubSource{
		convs: []wire.AssistantConversation{{ID: "conv-long", Title: "Long Running Project", Updated: now}},
		msgs:  map[string][]wire.AssistantMessage{"conv-long": msgs},
	}
	store := NewPrefsStore(newFakeStorage(), func() time.Time { return now })
	app := &App{
		Collector: NewCollector(src, func() time.Time { return now }),
		Store:     store,
		HomeDir:   tmp,
		Now:       func() time.Time { return now },
	}

	v, err := app.Render(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{Contribution: uiPageAll, Placement: wire.PlacementNavPage, Locale: "en"},
	})
	if err != nil {
		t.Fatalf("long list Render: %v", err)
	}
	assertValidExtensionView(t, v)
	if v.Search == nil || v.Tabs == nil {
		t.Fatalf("expected search and tabs for 12 items (> 8)")
	}

	collapsedSections := 0
	var firstID string
	for _, sec := range v.Sections {
		if sec.Collapsible == wire.SectionFoldFlagTrue && sec.Collapsed == wire.SectionFoldFlagTrue {
			collapsedSections++
		}
		if firstID == "" && len(sec.Items) > 0 && sec.Items[0].Type == wire.ComponentRow {
			firstID = sec.Items[0].Key
		}
	}
	if collapsedSections != 2 {
		t.Fatalf("collapsed earlier month sections = %d, want 2 (Nov and Oct)", collapsedSections)
	}

	// Pin the first artifact and verify pinned section appears first.
	pinRes, err := app.Action(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{
			Contribution: uiPageAll, Placement: wire.PlacementNavPage, Locale: "en",
			State: v.State, Action: "pin", Values: map[string]string{"id": firstID},
		},
	})
	if err != nil || pinRes.View == nil {
		t.Fatalf("pin action: (%+v, %v)", pinRes, err)
	}
	assertValidExtensionView(t, pinRes.View)
	if len(pinRes.View.Sections) == 0 || pinRes.View.Sections[0].Key != "pinned" {
		t.Fatalf("expected first section to be pinned, got %+v", pinRes.View.Sections[0].Key)
	}

	// Hide the item on disk and verify: removed from list, hidden restore section appears, original file untouched!
	hideRes, err := app.Action(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{
			Contribution: uiPageAll, Placement: wire.PlacementNavPage, Locale: "en",
			State: pinRes.View.State, Action: "hide", Values: map[string]string{"id": firstID},
		},
	})
	if err != nil || hideRes.View == nil {
		t.Fatalf("hide action: (%+v, %v)", hideRes, err)
	}
	assertValidExtensionView(t, hideRes.View)
	hasHiddenSection := false
	for _, sec := range hideRes.View.Sections {
		if sec.Key == "hidden" {
			hasHiddenSection = true
		}
		for _, item := range sec.Items {
			if item.Type == wire.ComponentRow && item.Key == firstID {
				t.Fatalf("hidden artifact %q still shown in list", firstID)
			}
		}
	}
	if !hasHiddenSection {
		t.Fatalf("expected collapsed hidden restore section after removing an item")
	}
	rawDisk, err := os.ReadFile(diskFile)
	if err != nil || string(rawDisk) != "# Keep me untouched" {
		t.Fatalf("original file was modified or deleted: content=%q err=%v", string(rawDisk), err)
	}

	// Restore hidden items.
	restRes, err := app.Action(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{
			Contribution: uiPageAll, Placement: wire.PlacementNavPage, Locale: "en",
			State: hideRes.View.State, Action: "restore",
		},
	})
	if err != nil || restRes.View == nil {
		t.Fatalf("restore action: (%+v, %v)", restRes, err)
	}
	assertValidExtensionView(t, restRes.View)
	for _, sec := range restRes.View.Sections {
		if sec.Key == "hidden" {
			t.Fatalf("hidden section should disappear after restore")
		}
	}
}

func TestCollectorBoundedRequestsAndCacheInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	src := &fakeHubSource{
		machines: []hubMachine{{ID: "m1", Name: "Dev Box", Kind: "local"}},
		items:    map[string][]hubSessionItem{},
		msgs:     map[string][]wire.AssistantMessage{},
	}
	// Seed 20 conversations and 25 sessions (far more than scan caps).
	for i := 0; i < 20; i++ {
		cid := fmt.Sprintf("conv-%02d", i)
		src.convs = append(src.convs, wire.AssistantConversation{
			ID: cid, Title: fmt.Sprintf("Chat %d", i), Updated: now.Add(-time.Duration(i) * time.Minute),
		})
		src.msgs[cid] = []wire.AssistantMessage{{
			Seq: 1, At: now.Add(-time.Duration(i) * time.Minute), Role: "assistant",
			Text: fmt.Sprintf("file: /Users/alex/Docs/doc-%02d.md", i),
		}}
	}
	for i := 0; i < 25; i++ {
		sid := fmt.Sprintf("sess-%02d", i)
		src.sessions = append(src.sessions, hubSession{
			MachineID: "m1", SessionID: sid, Title: fmt.Sprintf("Session %d", i),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute).Format(time.RFC3339),
		})
		src.items["m1/"+sid] = []hubSessionItem{{
			ID: "it1", Role: "assistant", Kind: "text",
			Text: fmt.Sprintf("file: /Users/alex/Docs/out-%02d.pdf", i),
		}}
	}

	col := NewCollector(src, func() time.Time { return now })
	cat, err := col.Collect(context.Background(), false)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	// Max budget: 4 base calls + 8 conv message scans + 12 session item scans = 24 requests.
	if cat.RequestCount > 24 || src.calls.Load() > 24 {
		t.Fatalf("cold refresh exceeded bounded cap: catalog=%d actual=%d (max 24)", cat.RequestCount, src.calls.Load())
	}

	// Second call within TTL must hit cache with 0 Hub requests.
	before := src.calls.Load()
	if _, err := col.Collect(context.Background(), false); err != nil {
		t.Fatalf("cached Collect: %v", err)
	}
	if src.calls.Load() != before {
		t.Fatalf("expected 0 requests on cache hit, got %d", src.calls.Load()-before)
	}

	// Event invalidation clears cache so next refresh runs again.
	app := &App{Collector: col}
	if _, err := app.HandleEvent(context.Background(), "agent.finished", nil); err != nil {
		t.Fatalf("HandleEvent: %v", err)
	}
	if col.Cached() != nil {
		t.Fatalf("expected cache invalidated after agent.finished")
	}
}

func TestLocalizationCompleteness(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	for _, locale := range []string{"zh-Hans", "en", "ja"} {
		tr := textsFor(locale)
		if tr.title == "" || tr.allConversations == "" || tr.searchPlaceholder == "" ||
			tr.actionPin == "" || tr.actionCopyPath == "" || tr.actionRemove == "" ||
			tr.previewRemoteNote == "" || tr.previewBlocked == "" {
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
		if doc.Name == "" || doc.Description == "" || doc.UI[uiPageAll] == "" || doc.UI[uiPagePanel] == "" {
			t.Fatalf("%s missing required manifest translation fields: %+v", langFile, doc)
		}
	}
}
