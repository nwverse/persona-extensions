package main

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	uiPageAll   = "all"
	uiPagePanel = "panel"

	scopeAll              = "all"
	searchFilterThreshold = 8
	// The hub takes at most 100 choices in a drop-down: all conversations, the one beside the panel, these,
	// and the one being shown.
	filterConversationsMost = 97
	rowsMost                = 290
	recentWindow            = 7 * 24 * time.Hour
)

type pageState struct {
	Scope      string      `json:"scope,omitempty"`
	Query      string      `json:"q,omitempty"`
	Tab        TabCategory `json:"tab,omitempty"`
	SelectedID string      `json:"selected_id,omitempty"`
	// Group is the folded pictures of one source being shown (pictureGroup.ID).
	Group string `json:"group,omitempty"`
}

// App serves both the cross-session nav_page ("all") and the web side_panel ("panel")
// using one shared collector, preference store, and view builder.
type App struct {
	Collector *Collector
	Store     *PrefsStore
	Hub       *ext.Hub
	HomeDir   string
	Now       func() time.Time
}

func (a *App) now() time.Time {
	if a != nil && a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *App) homeDir() string {
	if a != nil && strings.TrimSpace(a.HomeDir) != "" {
		return a.HomeDir
	}
	return hubUserHome()
}

// HandleEvent reacts to subscribed hub events ("agent.finished", "todo.changed")
// by invalidating the in-memory catalog cache and notifying open clients to redraw.
func (a *App) HandleEvent(_ context.Context, method string, _ json.RawMessage) (any, error) {
	switch method {
	case "agent.finished", "todo.changed":
		if a.Collector != nil {
			a.Collector.Invalidate()
		}
		if a.Hub != nil {
			_ = a.Hub.Invalidate("")
		}
	}
	return struct{}{}, nil
}

// Render renders either the cross-session nav_page or the web side_panel.
func (a *App) Render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	var st pageState
	_ = r.DecodeState(&st)
	isPanel := r.Contribution == uiPagePanel || r.Placement == wire.PlacementSidePanel
	return a.renderView(ctx, r, st, isPanel, false), nil
}

// Action handles user interactions (search, filter, tabs, open preview, back, pin, hide, restore, refresh).
func (a *App) Action(ctx context.Context, r *ext.UIRequest) (*ext.ActionResult, error) {
	var st pageState
	_ = r.DecodeState(&st)
	isPanel := r.Contribution == uiPagePanel || r.Placement == wire.PlacementSidePanel
	t := textsFor(r.Locale)

	// Carry search box value if present in filter/tab actions.
	if q, ok := r.Values["q"]; ok && (r.Action == "search" || r.Action == "filter" || r.Action == "tab") {
		st.Query = strings.TrimSpace(q)
	}

	var toast string
	forceRefresh := false

	switch r.Action {
	case "refresh":
		forceRefresh = true
		toast = t.toastRefreshed
	case "search":
		st.Query = strings.TrimSpace(r.Values["q"])
	case "filter":
		if scope := strings.TrimSpace(r.Values["scope"]); scope != "" {
			st.Scope = scope
			st.SelectedID = ""
			st.Group = ""
		}
	case "tab":
		if tab := TabCategory(strings.TrimSpace(r.Values["tab"])); tab != "" {
			st.Tab = tab
		}
	case "open":
		if id := strings.TrimSpace(r.Values["id"]); id != "" {
			st.SelectedID = id
		}
	case "group":
		st.Group = strings.TrimSpace(r.Values["id"])
	case "back":
		if st.SelectedID != "" {
			st.SelectedID = ""
		} else {
			st.Group = ""
		}
	case "pin":
		id := strings.TrimSpace(r.Values["id"])
		if id != "" && a.Store != nil {
			pinned, err := a.Store.TogglePin(ctx, id)
			if err != nil {
				toast = t.toastSaveFailed
			} else if pinned {
				toast = t.toastPinned
				if a.Collector != nil {
					a.Collector.Remember(ctx, id)
				}
			} else {
				toast = t.toastUnpinned
			}
		}
	case "hide":
		id := strings.TrimSpace(r.Values["id"])
		if id != "" && a.Store != nil {
			var artAt time.Time
			if a.Collector != nil {
				if cat := a.Collector.Cached(); cat != nil {
					if art, ok := cat.ByID[id]; ok {
						artAt = art.UpdatedAt
					}
				}
			}
			if err := a.Store.Hide(ctx, id, artAt); err != nil {
				toast = t.toastSaveFailed
			} else {
				toast = t.toastRemoved
				if st.SelectedID == id {
					st.SelectedID = ""
				}
			}
		}
	case "restore":
		if a.Store != nil {
			if err := a.Store.RestoreAll(ctx); err != nil {
				toast = t.toastSaveFailed
			} else {
				toast = t.toastRestored
			}
		}
	}

	v := a.renderView(ctx, r, st, isPanel, forceRefresh)
	return &ext.ActionResult{View: v, Toast: toast}, nil
}

// Image serves local raster image bytes referenced by preview cards or thumbnails.
func (a *App) Image(ctx context.Context, r *ext.ImageRequest) (*wire.UIImage, error) {
	if a.Collector == nil {
		return nil, &ext.Error{Code: "not_found", Message: "artifact catalog unavailable"}
	}
	cat := a.Collector.Cached()
	if cat == nil {
		var err error
		cat, err = a.Collector.Collect(ctx, false)
		if err != nil || cat == nil {
			return nil, &ext.Error{Code: "not_found", Message: "artifact catalog unavailable"}
		}
	}
	data, mime, err := ReadArtifactImageBytes(cat.ByID, r.Ref, a.homeDir())
	if err != nil {
		return nil, &ext.Error{Code: "not_found", Message: "image not available"}
	}
	return ext.Image(mime, data, 300), nil
}

func (a *App) renderView(ctx context.Context, r *ext.UIRequest, st pageState, isPanel, forceRefresh bool) *wire.View {
	t := textsFor(r.Locale)
	now := a.now()
	if r != nil && r.TZ != "" {
		if loc, err := time.LoadLocation(r.TZ); err == nil {
			now = now.In(loc)
		}
	}

	if a.Collector == nil {
		return a.emptyErrorView(t, st)
	}
	// Beside a conversation the panel opens on it. Another scope, or the page, reads every recent conversation.
	focus := Focus{}
	if c := r.Conversation; c != nil && isPanel {
		focus = Focus{MachineID: c.MachineID.String(), ID: c.ID.String()}
	}
	if st.Scope == "" {
		st.Scope = focus.Scope()
	}
	read := focus
	if st.Scope != focus.Scope() {
		read = Focus{}
	}
	cat, done, err := a.Collector.Show(ctx, read, forceRefresh)
	if err != nil || cat == nil {
		return a.emptyErrorView(t, st)
	}

	var prefs Prefs
	if a.Store != nil {
		prefs = a.Store.Load(ctx)
	}

	// Resolve default scope:
	// - side_panel defaults to the most recent conversation with artifacts.
	// - nav_page defaults to "all" (cross-session library).
	if st.Scope == "" {
		if isPanel && len(cat.Conversations) > 0 {
			st.Scope = cat.Conversations[0].ID
		} else {
			st.Scope = scopeAll
		}
	}
	if st.Scope != scopeAll && st.Scope != focus.Scope() {
		found := false
		for _, g := range cat.Conversations {
			if g.ID == st.Scope {
				found = true
				break
			}
		}
		if !found {
			if isPanel && len(cat.Conversations) > 0 {
				st.Scope = cat.Conversations[0].ID
			} else {
				st.Scope = scopeAll
			}
		}
	}
	if st.Tab == "" {
		st.Tab = TabAll
	}

	// Detail preview mode.
	if st.SelectedID != "" {
		if art, ok := cat.ByID[st.SelectedID]; ok && !prefs.IsHiddenAt(art.ID, art.UpdatedAt) {
			return a.renderDetailView(t, now, cat, prefs, st, art)
		}
		st.SelectedID = ""
	}

	v := a.renderListView(t, now, cat, prefs, st, focus)
	if st.Scope == focus.Scope() && !a.Collector.ReadWhole(focus) && st.Group == "" {
		v.Sections = append(v.Sections, wire.Section{Key: "not_whole", Items: []wire.Component{{Type: wire.ComponentText, Text: t.notWhole, Style: "caption"}}})
	}
	if !done {
		// Files already found stay; an empty list says it is still looking.
		loading := wire.Section{Key: "reading", Items: []wire.Component{{Type: wire.ComponentLoading, Text: t.reading}}}
		if len(v.Sections) > 0 && len(v.Sections[0].Items) == 1 && v.Sections[0].Items[0].Type == wire.ComponentEmpty {
			v.Sections[0] = loading
		} else {
			v.Sections = append([]wire.Section{loading}, v.Sections...)
		}
	}
	return v
}

func (a *App) emptyErrorView(t *texts, st pageState) *wire.View {
	return &wire.View{
		Title: t.title,
		State: ext.EncodeState(st),
		Sections: []wire.Section{{
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Icon:   "warning",
				Title:  t.errorTitle,
				Detail: t.errorDetail,
				Button: &wire.EmptyButton{
					Title:  t.refresh,
					Action: wire.Action{ID: "refresh"},
				},
			}},
		}},
	}
}

func (a *App) renderListView(t *texts, now time.Time, cat *Catalog, prefs Prefs, st pageState, focus Focus) *wire.View {
	// Filter to selected scope and exclude hidden items.
	var scoped []Artifact
	hiddenCount := 0
	for _, art := range cat.Artifacts {
		if st.Scope != scopeAll && art.ConversationID != st.Scope && (st.Scope != focus.Scope() || !focus.Holds(art)) {
			continue
		}
		if prefs.IsHiddenAt(art.ID, art.UpdatedAt) {
			hiddenCount++
			continue
		}
		scoped = append(scoped, art)
	}

	v := &wire.View{
		Title:        t.title,
		State:        ext.EncodeState(st),
		RefreshAfter: 60,
	}

	// Session switcher dropdown when at least one conversation group exists.
	if len(cat.Conversations) > 0 || focus.ID != "" {
		choices := make([]wire.Choice, 0, len(cat.Conversations)+2)
		if focus.ID != "" {
			choices = append(choices, wire.Choice{Value: focus.Scope(), Title: t.thisConversation})
		}
		choices = append(choices, wire.Choice{
			Value: scopeAll,
			Title: t.allConversations,
		})
		for i, g := range cat.Conversations {
			if g.ID == focus.Scope() {
				continue
			}
			// Keep the most recent ones, and always the one being shown.
			if i >= filterConversationsMost && g.ID != st.Scope {
				continue
			}
			title := truncateRunes(g.Title, 32)
			choices = append(choices, wire.Choice{
				Value: g.ID,
				Title: fmt.Sprintf("%s (%d)", title, g.Count),
			})
		}
		v.Filter = &wire.Filter{
			Name:    "scope",
			Title:   t.sessionFilter,
			Choices: choices,
			Value:   st.Scope,
			Action:  wire.Action{ID: "filter"},
		}
	}

	// Progressive disclosure: show search and type tabs only when there are more than 8 artifacts
	// (or when a search/tab filter is already active).
	showControls := len(scoped) > searchFilterThreshold || st.Query != "" || st.Tab != TabAll
	if showControls {
		v.Search = &wire.Search{
			Placeholder: t.searchPlaceholder,
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		}
		v.Tabs = &wire.Tabs{
			Name:   "tab",
			Value:  string(st.Tab),
			Action: wire.Action{ID: "tab"},
			Items: []wire.Tab{
				{Value: string(TabAll), Title: t.tabAll},
				{Value: string(TabDoc), Title: t.tabDoc},
				{Value: string(TabSheet), Title: t.tabSheet},
				{Value: string(TabImage), Title: t.tabImage},
				{Value: string(TabWeb), Title: t.tabWeb},
				{Value: string(TabOther), Title: t.tabOther},
			},
		}
	}

	// Apply search and category filter.
	qLower := strings.ToLower(strings.TrimSpace(st.Query))
	var visible []Artifact
	for _, art := range scoped {
		if st.Group != "" && (art.Kind != KindImage || pictureSource(art) != st.Group || prefs.IsPinned(art.ID)) {
			continue
		}
		if st.Tab != TabAll && TabOf(art.Kind) != st.Tab {
			continue
		}
		if qLower != "" && !matchesQuery(art, qLower) {
			continue
		}
		visible = append(visible, art)
	}

	if st.Group != "" && len(visible) == 0 {
		// Its last picture was pinned, removed or restored elsewhere: back to the whole list.
		st.Group = ""
		return a.renderListView(t, now, cat, prefs, st, focus)
	}
	if st.Group != "" {
		return a.renderGroupView(t, now, visible, st)
	}
	if len(visible) == 0 {
		emptyTitle, emptyDetail := t.emptyTitle, t.emptyDetail
		if focus.ID != "" && st.Scope == focus.Scope() {
			emptyTitle, emptyDetail = t.emptyHereTitle, t.emptyHereDetail
		}
		icon := "doc"
		if len(scoped) > 0 {
			emptyTitle, emptyDetail = t.emptyFilterTitle, t.emptyFilterDetail
			icon = "search"
		}
		v.Sections = []wire.Section{{
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Icon:   icon,
				Title:  emptyTitle,
				Detail: emptyDetail,
				Button: &wire.EmptyButton{
					Title:  t.refresh,
					Action: wire.Action{ID: "refresh"},
				},
			}},
		}}
		if hiddenCount > 0 {
			v.Sections = append(v.Sections, hiddenRestoreSection(t, hiddenCount))
		}
		return v
	}

	// Split into Pinned, Recent, and Earlier (collapsed by month on long lists).
	pinnedByID := make(map[string]int, len(prefs.Pinned))
	for i, pe := range prefs.Pinned {
		pinnedByID[pe.ID] = i
	}

	var pinned, unpinned []Artifact
	for _, art := range visible {
		if _, ok := pinnedByID[art.ID]; ok {
			pinned = append(pinned, art)
		} else {
			unpinned = append(unpinned, art)
		}
	}

	pinned = pinned[:min(len(pinned), rowsMost)]
	// Several pictures of one source are one row; a search and the type tabs list each.
	entries := make([]listEntry, 0, len(unpinned))
	if st.Tab == TabAll && qLower == "" {
		entries = foldPictures(unpinned)
	} else {
		for _, art := range unpinned {
			entries = append(entries, listEntry{Artifact: art})
		}
	}
	// The hub takes at most 300 items on a page; the rest are found by searching or by type.
	cut := false
	if room := max(rowsMost-len(pinned), 0); len(entries) > room {
		entries, cut = entries[:room], true
	}

	var sections []wire.Section
	if len(pinned) > 0 {
		items := make([]wire.Component, 0, len(pinned))
		for _, art := range pinned {
			items = append(items, a.artifactRow(t, now, art, true))
		}
		sections = append(sections, wire.Section{
			Key:   "pinned",
			Title: t.sectionPinned,
			Icon:  "star",
			Items: items,
		})
	}

	foldEarlier := len(scoped) > searchFilterThreshold
	cutoff := now.Add(-recentWindow)

	var recent []listEntry
	type monthBucket struct {
		key   string
		title string
		items []listEntry
	}
	var buckets []*monthBucket
	bucketMap := make(map[string]*monthBucket)

	for _, art := range entries {
		if !foldEarlier || art.UpdatedAt.IsZero() || !art.UpdatedAt.Before(cutoff) {
			recent = append(recent, art)
			continue
		}
		localTime := art.UpdatedAt.In(now.Location())
		mKey := localTime.Format("2006-01")
		b, ok := bucketMap[mKey]
		if !ok {
			b = &monthBucket{
				key:   mKey,
				title: fmt.Sprintf("%s · %s", t.sectionEarlier, t.monthLabel(localTime)),
			}
			bucketMap[mKey] = b
			buckets = append(buckets, b)
		}
		b.items = append(b.items, art)
	}

	if len(recent) > 0 {
		items := make([]wire.Component, 0, len(recent))
		for _, entry := range recent {
			items = append(items, a.entryRow(t, now, entry))
		}
		secTitle := ""
		if len(pinned) > 0 || len(buckets) > 0 {
			secTitle = t.sectionRecent
		}
		sections = append(sections, wire.Section{
			Key:   "recent",
			Title: secTitle,
			Items: items,
		})
	}

	for _, b := range buckets {
		items := make([]wire.Component, 0, len(b.items))
		files := 0
		for _, entry := range b.items {
			items = append(items, a.entryRow(t, now, entry))
			files += max(len(entry.Pictures), 1)
		}
		sections = append(sections, wire.Section{
			Key:         "earlier_" + b.key,
			Title:       fmt.Sprintf("%s (%d)", b.title, files),
			Collapsible: wire.SectionFoldFlagTrue,
			Collapsed:   wire.SectionFoldFlagTrue,
			Items:       items,
		})
	}

	if cut {
		sections = append(sections, wire.Section{Key: "cut", Items: []wire.Component{{Type: wire.ComponentText, Text: fmt.Sprintf(t.listCut, rowsMost), Style: "caption"}}})
	}
	if hiddenCount > 0 {
		sections = append(sections, hiddenRestoreSection(t, hiddenCount))
	}

	fitRowLimits(sections)
	v.Sections = sections
	return v
}

// fitRowLimits keeps a long list within what the hub accepts on one page: rows past the picture limit show the image
// icon, and rows past the row-action limit are still opened by a tap, where the same actions are.
func fitRowLimits(sections []wire.Section) {
	pictures, withActions := 0, 0
	for _, s := range sections {
		for i := range s.Items {
			row := &s.Items[i]
			if row.Thumbnail != nil {
				if pictures++; pictures > wire.ImagesMost {
					row.Thumbnail = nil
					row.Icon, row.IconColor = kindIcon(KindImage), kindColor(KindImage)
				}
			}
			if len(row.Actions) > 0 {
				if withActions++; withActions > wire.RowsWithActionsMost {
					row.Actions = nil
				}
			}
		}
	}
}

// listEntry is one row of the list: a file, or the pictures of one source folded into one, dated as the newest.
type listEntry struct {
	Artifact
	Pictures []Artifact
}

// foldFrom is how many pictures of one source fold into a row.
const foldFrom = 3

// pictureSource names what made a picture: the task, else the Agent session, else the conversation. It is opaque, as
// an artifact's ID is.
func pictureSource(art Artifact) string {
	source := "chat\x00" + art.ConversationID
	switch {
	case art.SourceTodoID != "":
		source = "task\x00" + art.SourceTodoID
	case art.SourceSessionID != "":
		source = "session\x00" + art.SourceSessionMachine + "\x00" + art.SourceSessionID
	}
	return MakeArtifactID("pictures", source)
}

// foldPictures keeps the order of items, newest first: a group stands where its newest picture was.
func foldPictures(items []Artifact) []listEntry {
	groups := map[string][]Artifact{}
	for _, art := range items {
		if art.Kind == KindImage {
			source := pictureSource(art)
			groups[source] = append(groups[source], art)
		}
	}
	out := make([]listEntry, 0, len(items))
	for _, art := range items {
		if art.Kind != KindImage {
			out = append(out, listEntry{Artifact: art})
			continue
		}
		switch group := groups[pictureSource(art)]; {
		case len(group) < foldFrom:
			out = append(out, listEntry{Artifact: art})
		case group[0].ID == art.ID:
			out = append(out, listEntry{Artifact: art, Pictures: group})
		}
	}
	return out
}

func (t *texts) pictureGroupName(art Artifact) string {
	name := cmp.Or(strings.TrimSpace(art.SourceTitle), strings.TrimSpace(art.ConversationTitle), t.previewSelf)
	return truncateRunes(name, 44)
}

func (a *App) entryRow(t *texts, now time.Time, entry listEntry) wire.Component {
	if len(entry.Pictures) == 0 {
		return a.artifactRow(t, now, entry.Artifact, false)
	}
	source := pictureSource(entry.Artifact)
	row := wire.Component{
		Type:     wire.ComponentRow,
		Key:      source,
		Title:    fmt.Sprintf(t.pictureGroup, t.pictureGroupName(entry.Artifact), len(entry.Pictures)),
		Subtitle: t.relativeTime(now, entry.UpdatedAt),
		// The badge keeps the count in sight where a phone cuts the title.
		Badge:  &wire.Badge{Text: fmt.Sprintf(t.pictureCount, len(entry.Pictures)), Color: kindColor(KindImage)},
		Action: &wire.Action{ID: "group", Values: map[string]string{"id": source}},
		Icon:   kindIcon(KindImage), IconColor: kindColor(KindImage),
	}
	for _, art := range entry.Pictures {
		if art.IsLocal && !art.Missing && !art.Unreadable && isPreviewableRasterExt(art.Extension) {
			row.Thumbnail, row.Icon, row.IconColor = &wire.Thumbnail{Ref: "artifact:" + art.ID, Aspect: wire.ThumbnailAspectSquare}, "", ""
			break
		}
	}
	return row
}

// renderGroupView is a folded row opened: every picture of the source, with the usual rows.
func (a *App) renderGroupView(t *texts, now time.Time, pictures []Artifact, st pageState) *wire.View {
	name, count := t.pictureGroupName(pictures[0]), len(pictures)
	items := make([]wire.Component, 0, len(pictures))
	for _, art := range pictures[:min(count, rowsMost)] {
		items = append(items, a.artifactRow(t, now, art, false))
	}
	sections := []wire.Section{
		{Key: "nav", Items: []wire.Component{{Type: wire.ComponentButton, Title: t.back, Action: &wire.Action{ID: "back"}}}},
		{Key: "pictures", Title: fmt.Sprintf(t.pictureGroup, name, count), Items: items},
	}
	fitRowLimits(sections)
	return &wire.View{Title: name, State: ext.EncodeState(st), RefreshAfter: 60, Sections: sections}
}

func (a *App) artifactRow(t *texts, now time.Time, art Artifact, pinned bool) wire.Component {
	var parts []string
	if strings.TrimSpace(art.SourceTitle) != "" {
		parts = append(parts, fmt.Sprintf(t.fromSource, truncateRunes(art.SourceTitle, 28)))
	}
	if !art.IsLocal && strings.TrimSpace(art.MachineName) != "" {
		parts = append(parts, fmt.Sprintf(t.onComputer, art.MachineName))
	}
	if rel := t.relativeTime(now, art.UpdatedAt); rel != "" {
		parts = append(parts, rel)
	}
	if art.UpdateCount > 1 {
		parts = append(parts, t.updatedTag)
	}
	if art.Missing {
		parts = append(parts, t.missingTag)
	}

	pinTitle := t.actionPin
	if pinned {
		pinTitle = t.actionUnpin
	}
	actions := []wire.RowAction{
		{
			Title:  pinTitle,
			Icon:   "star",
			Action: wire.Action{ID: "pin", Values: map[string]string{"id": art.ID}},
		},
		{
			Title: t.actionCopyPath,
			Icon:  "doc",
			Action: wire.Action{
				ID: "copy_" + art.ID,
				Copy: &wire.CopyAction{
					Text:  art.Path,
					Label: t.actionCopyPath,
					Toast: t.toastCopied,
				},
			},
		},
	}
	if openTarget, openLabel := sourceOpenAction(t, art); openTarget != "" {
		actions = append(actions, wire.RowAction{
			Title:  openLabel,
			Icon:   "chat",
			Action: wire.Action{ID: "open_src_" + art.ID, Open: openTarget},
		})
	}
	actions = append(actions, wire.RowAction{
		Title:  t.actionRemove,
		Role:   "destructive",
		Action: wire.Action{ID: "hide", Confirm: t.actionRemoveAsk, Values: map[string]string{"id": art.ID}},
	})

	row := wire.Component{
		Type:     wire.ComponentRow,
		Key:      art.ID,
		Title:    truncateRunes(art.Title, 64),
		Subtitle: strings.Join(parts, " · "),
		Badge:    &wire.Badge{Text: t.kindLabel(art.Kind), Color: kindColor(art.Kind)},
		Action:   &wire.Action{ID: "open", Values: map[string]string{"id": art.ID}},
		Actions:  actions,
	}

	if art.IsLocal && !art.Missing && !art.Unreadable && isPreviewableRasterExt(art.Extension) {
		row.Thumbnail = &wire.Thumbnail{
			Ref:    "artifact:" + art.ID,
			Aspect: wire.ThumbnailAspectSquare,
		}
	} else {
		row.Icon = kindIcon(art.Kind)
		row.IconColor = kindColor(art.Kind)
	}
	return row
}

func (a *App) renderDetailView(t *texts, now time.Time, cat *Catalog, prefs Prefs, st pageState, art Artifact) *wire.View {
	preview, _ := ReadArtifactPreview(cat.ByID, art.ID, a.homeDir())
	pinned := prefs.IsPinned(art.ID)

	sourceVal := art.SourceTitle
	if strings.TrimSpace(sourceVal) == "" {
		sourceVal = t.previewSelf
	}
	computerVal := t.previewThisHost
	if !art.IsLocal && strings.TrimSpace(art.MachineName) != "" {
		computerVal = art.MachineName
	}

	facts := []wire.Fact{
		{Label: t.previewSource, Value: truncateRunes(sourceVal, 60), Icon: "chat"},
		{Label: t.previewComputer, Value: computerVal, Icon: "folder"},
	}
	if !art.UpdatedAt.IsZero() {
		facts = append(facts, wire.Fact{
			Label: t.previewUpdated,
			Value: art.UpdatedAt.In(now.Location()).Format("2006-01-02 15:04"),
			Icon:  "clock",
		})
	}
	if preview.SizeBytes > 0 {
		facts = append(facts, wire.Fact{
			Label: t.previewSize,
			Value: formatByteSize(preview.SizeBytes),
			Icon:  "file",
		})
	}

	badges := []wire.Badge{{Text: t.kindLabel(art.Kind), Color: kindColor(art.Kind)}}
	if pinned {
		badges = append(badges, wire.Badge{Text: t.pinnedBadge, Color: "amber"})
	}

	sections := []wire.Section{
		{
			Key: "nav",
			Items: []wire.Component{
				{
					Type:   wire.ComponentButton,
					Title:  t.back,
					Action: &wire.Action{ID: "back"},
				},
				{
					Type:   wire.ComponentHeader,
					Title:  truncateRunes(art.Title, 80),
					Badges: badges,
					Facts:  facts,
				},
			},
		},
	}

	// Main preview body.
	var bodyItems []wire.Component
	switch preview.Kind {
	case PreviewMarkdown:
		bodyItems = append(bodyItems, wire.Component{
			Type: wire.ComponentMarkdown,
			Text: preview.Markdown,
		})
		if preview.Truncated {
			bodyItems = append(bodyItems, wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewTruncated,
				Style: "caption",
			})
		}
	case PreviewTable:
		cols := make([]wire.TableColumn, len(preview.Columns))
		for i, c := range preview.Columns {
			cols[i] = wire.TableColumn{Title: c}
		}
		bodyItems = append(bodyItems, wire.Component{
			Type:     wire.ComponentTable,
			Columns:  cols,
			Rows:     preview.Rows,
			Sortable: true,
		})
		if preview.Truncated {
			bodyItems = append(bodyItems, wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewTruncated,
				Style: "caption",
			})
		}
	case PreviewImage:
		bodyItems = append(bodyItems, wire.Component{
			Type:   wire.ComponentImage,
			Src:    &wire.ImageSource{Ref: preview.ImageRef},
			Alt:    art.Title,
			Aspect: wire.ImageAspectAuto,
			Fit:    wire.ImageFitFit,
		})
	case PreviewRemote:
		bodyItems = append(bodyItems,
			wire.Component{
				Type:  wire.ComponentText,
				Text:  fmt.Sprintf(t.previewRemoteNote, computerVal),
				Style: "secondary",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewLocation,
				Style: "caption",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  art.Path,
				Style: "code",
			},
		)
	case PreviewBlocked:
		bodyItems = append(bodyItems, wire.Component{
			Type:  wire.ComponentText,
			Text:  t.previewBlocked,
			Style: "secondary",
		})
	case PreviewMissing:
		bodyItems = append(bodyItems,
			wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewMissing,
				Style: "secondary",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  art.Path,
				Style: "code",
			},
		)
	case PreviewEmpty:
		bodyItems = append(bodyItems, wire.Component{
			Type:  wire.ComponentText,
			Text:  t.previewEmpty,
			Style: "secondary",
		})
	case PreviewNoAccess:
		bodyItems = append(bodyItems,
			wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewNoAccess,
				Style: "secondary",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  sandboxOffCommand,
				Style: "code",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewLocation,
				Style: "caption",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  art.Path,
				Style: "code",
			},
		)
	default:
		bodyItems = append(bodyItems,
			wire.Component{
				Type:  wire.ComponentText,
				Text:  fmt.Sprintf(t.previewFormatNote, t.kindLabel(art.Kind)),
				Style: "secondary",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  t.previewLocation,
				Style: "caption",
			},
			wire.Component{
				Type:  wire.ComponentText,
				Text:  art.Path,
				Style: "code",
			},
		)
	}
	sections = append(sections, wire.Section{
		Key:   "preview",
		Items: bodyItems,
	})

	// Detail actions (only working actions; zero dead buttons).
	var actionItems []wire.Component
	actionItems = append(actionItems, wire.Component{
		Type:  wire.ComponentButton,
		Title: t.actionCopyPath,
		Action: &wire.Action{
			ID: "copy_detail_" + art.ID,
			Copy: &wire.CopyAction{
				Text:  art.Path,
				Label: t.actionCopyPath,
				Toast: t.toastCopied,
			},
		},
	})
	if openTarget, openLabel := sourceOpenAction(t, art); openTarget != "" {
		actionItems = append(actionItems, wire.Component{
			Type:   wire.ComponentButton,
			Title:  openLabel,
			Action: &wire.Action{ID: "open_detail_src_" + art.ID, Open: openTarget},
		})
	}
	pinTitle := t.actionPin
	if pinned {
		pinTitle = t.actionUnpin
	}
	actionItems = append(actionItems,
		wire.Component{
			Type:   wire.ComponentButton,
			Title:  pinTitle,
			Action: &wire.Action{ID: "pin", Values: map[string]string{"id": art.ID}},
		},
		wire.Component{
			Type:   wire.ComponentButton,
			Title:  t.actionRemove,
			Role:   "destructive",
			Action: &wire.Action{ID: "hide", Confirm: t.actionRemoveAsk, Values: map[string]string{"id": art.ID}},
		},
	)
	sections = append(sections, wire.Section{
		Key:   "actions",
		Items: actionItems,
	})

	return &wire.View{
		Title:    truncateRunes(art.Title, 40),
		State:    ext.EncodeState(st),
		Sections: sections,
	}
}

func hiddenRestoreSection(t *texts, hiddenCount int) wire.Section {
	return wire.Section{
		Key:         "hidden",
		Title:       t.sectionHidden,
		Collapsible: wire.SectionFoldFlagTrue,
		Collapsed:   wire.SectionFoldFlagTrue,
		Items: []wire.Component{
			{
				Type:  wire.ComponentText,
				Text:  fmt.Sprintf(t.hiddenSummary, hiddenCount),
				Style: "caption",
			},
			{
				Type:   wire.ComponentButton,
				Title:  t.actionRestoreAll,
				Action: &wire.Action{ID: "restore"},
			},
		},
	}
}

func sourceOpenAction(t *texts, art Artifact) (string, string) {
	if art.SourceSessionMachine != "" && art.SourceSessionID != "" {
		target := "persona://session/" + url.PathEscape(art.SourceSessionMachine) + "/" + url.PathEscape(art.SourceSessionID)
		if wire.CheckExtensionOpen(target) == nil {
			return target, t.actionOpenSession
		}
	}
	if art.SourceTodoID != "" {
		target := "persona://task/" + url.PathEscape(art.SourceTodoID)
		if wire.CheckExtensionOpen(target) == nil {
			return target, t.actionOpenTask
		}
	}
	return "", ""
}

func matchesQuery(art Artifact, qLower string) bool {
	return strings.Contains(strings.ToLower(art.Title), qLower) ||
		strings.Contains(strings.ToLower(art.SourceTitle), qLower) ||
		strings.Contains(strings.ToLower(art.ConversationTitle), qLower) ||
		strings.Contains(strings.ToLower(art.MachineName), qLower)
}

func isPreviewableRasterExt(extName string) bool {
	switch strings.ToLower(extName) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func kindIcon(k ArtifactKind) string {
	switch k {
	case KindPDF, KindDoc, KindSlide:
		return "doc"
	case KindSheet:
		return "chart"
	case KindImage:
		return "camera"
	case KindWeb:
		return "link"
	case KindMedia:
		return "video"
	case KindArchive:
		return "folder"
	default:
		return "file"
	}
}

func kindColor(k ArtifactKind) string {
	switch k {
	case KindPDF:
		return "red"
	case KindDoc:
		return "blue"
	case KindSheet:
		return "green"
	case KindSlide:
		return "orange"
	case KindImage:
		return "purple"
	case KindWeb:
		return "teal"
	case KindMedia:
		return "pink"
	case KindArchive:
		return "amber"
	default:
		return "gray"
	}
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen || maxLen <= 1 {
		return string(r)
	}
	return string(r[:maxLen-1]) + "…"
}
