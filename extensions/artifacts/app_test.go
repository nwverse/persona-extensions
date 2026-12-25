package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
	archived []hubSession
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

func (f *fakeHubSource) TodoPage(_ context.Context, limit int, cursor string) ([]hubTodo, string, error) {
	f.calls.Add(1)
	at, _ := strconv.Atoi(cursor)
	end := min(at+limit, len(f.todos))
	if end == len(f.todos) {
		return f.todos[at:], "", nil
	}
	return f.todos[at:end], strconv.Itoa(end), nil
}

func (f *fakeHubSource) Sessions(_ context.Context) ([]hubSession, error) {
	f.calls.Add(1)
	return f.sessions, nil
}

func (f *fakeHubSource) ArchivedSessions(_ context.Context) ([]hubSession, error) {
	f.calls.Add(1)
	return f.archived, nil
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

func (f *fakeHubSource) AssistantMessages(_ context.Context, convID string, limit int) ([]wire.AssistantMessage, error) {
	f.calls.Add(1)
	msgs := f.msgs[convID]
	if limit > 0 && len(msgs) > limit {
		return msgs[len(msgs)-limit:], nil
	}
	return msgs, nil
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

	stBackend := newFakeStorage()
	prefsStore := NewPrefsStore(stBackend, func() time.Time { return now })
	idxStore := NewIndexStore(stBackend)
	app := &App{
		Collector: NewCollectorWithStores(src, idxStore, prefsStore, tmp, func() time.Time { return now }),
		Store:     prefsStore,
		HomeDir:   tmp,
		Now:       func() time.Time { return now },
	}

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
	stBackend := newFakeStorage()
	store := NewPrefsStore(stBackend, func() time.Time { return now })
	app := &App{
		Collector: NewCollectorWithStores(src, NewIndexStore(stBackend), store, tmp, func() time.Time { return now }),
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

func TestPersistentIndexSurvivesScrollOutRestartEvictionMissingAndHideReappear(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	curNow := now
	clock := func() time.Time { return curNow }

	tmp := t.TempDir()
	scratchDir := filepath.Join(tmp, ".persona", "assistant", ".scratch")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	earlyFile := filepath.Join(scratchDir, "early-plan.md")
	updatableFile := filepath.Join(scratchDir, "living-budget.csv")
	if err := os.WriteFile(earlyFile, []byte("# Early Plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(updatableFile, []byte("Item,Cost\nA,10\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	storage := newFakeStorage()
	src := &fakeHubSource{
		convs: []wire.AssistantConversation{{ID: "conv-long", Title: "Six-Week Plan", Updated: now}},
		msgs: map[string][]wire.AssistantMessage{
			"conv-long": {
				{Seq: 1, At: now.Add(-48 * time.Hour), Role: "assistant", Text: "file: " + earlyFile},
				{Seq: 2, At: now.Add(-24 * time.Hour), Role: "assistant", Text: "file: " + updatableFile},
			},
		},
	}

	prefs1 := NewPrefsStore(storage, clock)
	idx1 := NewIndexStore(storage)
	col1 := NewCollectorWithStores(src, idx1, prefs1, tmp, clock)

	// 1. First run collects and persists both files.
	cat1, err := col1.Collect(context.Background(), true)
	if err != nil {
		t.Fatalf("initial Collect: %v", err)
	}
	if !cat1.Backfilled || len(cat1.Artifacts) != 2 {
		t.Fatalf("expected first-run backfill with 2 artifacts, got backfilled=%v len=%d", cat1.Backfilled, len(cat1.Artifacts))
	}

	// 2. Conversation scrolls forward by 50 new messages (earlyFile rolls past the 40-message window).
	var newMsgs []wire.AssistantMessage
	for i := 3; i <= 52; i++ {
		newMsgs = append(newMsgs, wire.AssistantMessage{
			Seq: i, At: now.Add(-time.Duration(55-i) * time.Minute), Role: "assistant",
			Text: fmt.Sprintf("status update %d", i),
		})
	}
	src.msgs["conv-long"] = newMsgs

	// 3. Simulate extension restart: brand new Collector/IndexStore/PrefsStore sharing Hub storage.
	prefs2 := NewPrefsStore(storage, clock)
	idx2 := NewIndexStore(storage)
	col2 := NewCollectorWithStores(src, idx2, prefs2, tmp, clock)
	cat2, err := col2.Collect(context.Background(), true)
	if err != nil {
		t.Fatalf("post-restart Collect: %v", err)
	}
	if cat2.Backfilled {
		t.Fatalf("expected second run to skip backfill after restart")
	}
	if len(cat2.Artifacts) != 2 {
		t.Fatalf("artifacts lost after scrolling out of 40-message window & restart: got %d, want 2", len(cat2.Artifacts))
	}

	// 4. Delete earlyFile on disk: list must still render without error and mark it Missing.
	if err := os.Remove(earlyFile); err != nil {
		t.Fatal(err)
	}
	catMissing, err := col2.Collect(context.Background(), true)
	if err != nil {
		t.Fatalf("Collect after local file removal: %v", err)
	}
	var earlyArt, updatableArt Artifact
	for _, a := range catMissing.Artifacts {
		if a.Title == "early-plan.md" {
			earlyArt = a
		}
		if a.Title == "living-budget.csv" {
			updatableArt = a
		}
	}
	if !earlyArt.Missing {
		t.Fatalf("expected deleted local file to be marked Missing=true")
	}
	app2 := &App{Collector: col2, Store: prefs2, HomeDir: tmp, Now: clock}
	missingView, err := app2.Render(context.Background(), &ext.UIRequest{
		UIParams: wire.UIParams{Contribution: uiPagePanel, Placement: wire.PlacementSidePanel, Locale: "zh-Hans"},
	})
	if err != nil {
		t.Fatalf("Render with missing local file: %v", err)
	}
	assertValidExtensionView(t, missingView)
	foundMissingLabel := false
	for _, sec := range missingView.Sections {
		for _, it := range sec.Items {
			if it.Type == wire.ComponentRow && it.Title == "early-plan.md" && strings.Contains(it.Subtitle, "原文件已移除") {
				foundMissingLabel = true
			}
		}
	}
	if !foundMissingLabel {
		t.Fatalf("expected row subtitle to note missing original file")
	}

	// 5. Remove updatableFile from list: routine re-scan at same UpdatedAt must NOT re-add it.
	if err := prefs2.Hide(context.Background(), updatableArt.ID, updatableArt.UpdatedAt); err != nil {
		t.Fatalf("Hide: %v", err)
	}
	src.msgs["conv-long"] = append(src.msgs["conv-long"], wire.AssistantMessage{
		Seq: 53, At: updatableArt.UpdatedAt, Role: "assistant", Text: "file: " + updatableFile,
	})
	catStillHidden, err := col2.Collect(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	pLoaded := prefs2.Load(context.Background())
	if !pLoaded.IsHiddenAt(updatableArt.ID, catStillHidden.ByID[updatableArt.ID].UpdatedAt) {
		t.Fatalf("removed item reappeared on routine re-scan without a newer update")
	}

	// 6. Now the file is updated in a newer turn (+2h): deduplicates to 1 entry AND reappears!
	updatedAt := now.Add(2 * time.Hour)
	curNow = updatedAt
	src.msgs["conv-long"] = append(src.msgs["conv-long"], wire.AssistantMessage{
		Seq: 54, At: updatedAt, Role: "assistant", Text: "file: " + updatableFile,
	})
	catUpdated, err := col2.Collect(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(catUpdated.Artifacts) != 2 {
		t.Fatalf("expected updated file to deduplicate into 1 entry (total 2), got %d", len(catUpdated.Artifacts))
	}
	refreshed := catUpdated.ByID[updatableArt.ID]
	if refreshed.UpdateCount < 2 || !refreshed.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("expected deduplicated updated artifact, got %+v", refreshed)
	}
	if pLoaded.IsHiddenAt(updatableArt.ID, refreshed.UpdatedAt) {
		t.Fatalf("updated artifact at newer timestamp should reappear after being hidden earlier")
	}

	// 7. Eviction policy: pinned items are NEVER evicted when exceeding cap; oldest unpinned drop.
	var many []Artifact
	for i := 0; i < 10; i++ {
		many = append(many, Artifact{
			ID:            fmt.Sprintf("art_%02d", i),
			Title:         fmt.Sprintf("doc-%02d.md", i),
			CanonicalPath: fmt.Sprintf("/Users/alex/Docs/doc-%02d.md", i),
			UpdatedAt:     now.Add(-time.Duration(i) * time.Hour),
		})
	}
	// Pin the oldest item (art_09) and enforce cap of 5.
	pinnedSet := map[string]bool{"art_09": true}
	capped := EnforceIndexCap(many, pinnedSet, 5)
	if len(capped) != 5 {
		t.Fatalf("len(capped) = %d, want 5", len(capped))
	}
	keptPinned := false
	for _, a := range capped {
		if a.ID == "art_09" {
			keptPinned = true
		}
		if a.ID == "art_08" {
			t.Fatalf("oldest unpinned art_08 should have been evicted")
		}
	}
	if !keptPinned {
		t.Fatalf("pinned oldest item art_09 was evicted")
	}
}

func TestCollectorBoundedRequestsAndCacheInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	src := &fakeHubSource{
		machines: []hubMachine{{ID: "m1", Name: "Dev Box", Kind: "local"}},
		items:    map[string][]hubSessionItem{},
		msgs:     map[string][]wire.AssistantMessage{},
	}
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

	// Test incremental cap (without backfill) <= 24 requests.
	col := NewCollector(src, func() time.Time { return now })
	cat, err := col.Collect(context.Background(), false)
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if cat.RequestCount > 24 || src.calls.Load() > 24 {
		t.Fatalf("incremental cold refresh exceeded bounded cap: catalog=%d actual=%d (max 24)", cat.RequestCount, src.calls.Load())
	}

	// Cache hit within TTL must make 0 Hub requests.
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
	src.calls.Store(0)
	if _, err := col.Collect(context.Background(), false); err != nil || src.calls.Load() == 0 {
		t.Fatalf("expected the hub to be read again after agent.finished (%d calls, %v)", src.calls.Load(), err)
	}

	// Test one-time backfill cap <= 41 requests.
	src.calls.Store(0)
	st := newFakeStorage()
	colBF := NewCollectorWithStores(src, NewIndexStore(st), NewPrefsStore(st, func() time.Time { return now }), "", func() time.Time { return now })
	catBF, err := colBF.Collect(context.Background(), true)
	if err != nil {
		t.Fatalf("backfill Collect: %v", err)
	}
	if !catBF.Backfilled || catBF.RequestCount > 41 || src.calls.Load() > 41 {
		t.Fatalf("backfill exceeded bounded cap: backfilled=%v catalog=%d actual=%d (max 41)", catBF.Backfilled, catBF.RequestCount, src.calls.Load())
	}
}

func TestLocalizationCompleteness(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	for _, locale := range []string{"zh-Hans", "en", "ja"} {
		tr := textsFor(locale)
		if tr.title == "" || tr.allConversations == "" || tr.searchPlaceholder == "" ||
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
		if doc.Name == "" || doc.Description == "" || doc.UI[uiPageAll] == "" || doc.UI[uiPagePanel] == "" {
			t.Fatalf("%s missing required manifest translation fields: %+v", langFile, doc)
		}
	}
}
