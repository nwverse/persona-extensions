package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	uiPagePanel = "panel"

	searchFilterThreshold = 8
	rowsMost              = 290
	recentWindow          = 7 * 24 * time.Hour
)

type pageState struct {
	Query      string `json:"q,omitempty"`
	SelectedID string `json:"selected_id,omitempty"`
}

// App draws the panel beside a conversation: the files that conversation made.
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

// HandleEvent redraws an open panel when an Agent whose files were looked at finishes.
func (a *App) HandleEvent(_ context.Context, method string, params json.RawMessage) (any, error) {
	var ended struct {
		MachineID string `json:"machine_id"`
		SessionID string `json:"session_id"`
	}
	if method == "agent.finished" && json.Unmarshal(params, &ended) == nil && a.Collector != nil &&
		a.Collector.Invalidate(Focus{MachineID: ended.MachineID, ID: ended.SessionID}) && a.Hub != nil {
		_ = a.Hub.Invalidate("")
	}
	return struct{}{}, nil
}

// focusOf is the conversation the page is shown beside; its zero value is none.
func focusOf(r *ext.UIRequest) Focus {
	if r.Conversation == nil {
		return Focus{}
	}
	return Focus{MachineID: r.Conversation.MachineID.String(), ID: r.Conversation.ID.String()}
}

// Render draws the panel.
func (a *App) Render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	var st pageState
	_ = r.DecodeState(&st)
	return a.renderView(ctx, r, st, false), nil
}

// Action handles what the user does in the panel. It only reaches files of the conversation beside it.
func (a *App) Action(ctx context.Context, r *ext.UIRequest) (*ext.ActionResult, error) {
	var st pageState
	_ = r.DecodeState(&st)
	t := textsFor(r.Locale)
	id := strings.TrimSpace(r.Values["id"])
	toast, forceRefresh := "", false

	switch r.Action {
	case "refresh":
		forceRefresh = true
		toast = t.toastRefreshed
	case "search":
		st.Query = strings.TrimSpace(r.Values["q"])
	case "open":
		st.SelectedID = id
	case "back":
		st.SelectedID = ""
	case "pin", "hide", "restore":
		toast = a.organize(ctx, t, r.Action, id, a.files(ctx, focusOf(r)))
		if r.Action == "hide" && st.SelectedID == id {
			st.SelectedID = ""
		}
	}
	return &ext.ActionResult{View: a.renderView(ctx, r, st, forceRefresh), Toast: toast}, nil
}

func (a *App) files(ctx context.Context, focus Focus) []Artifact {
	if a.Collector == nil || focus.ID == "" {
		return nil
	}
	files, _, _ := a.Collector.Show(ctx, focus, false)
	return files
}

// organize pins, removes or restores among files and returns what to tell the user.
func (a *App) organize(ctx context.Context, t *texts, action, id string, files []Artifact) string {
	if a.Store == nil {
		return ""
	}
	if action == "restore" {
		ids := make([]string, 0, len(files))
		for _, art := range files {
			ids = append(ids, art.ID)
		}
		if a.Store.Restore(ctx, ids) != nil {
			return t.toastSaveFailed
		}
		return t.toastRestored
	}
	i := slices.IndexFunc(files, func(art Artifact) bool { return art.ID == id })
	if i < 0 {
		return t.toastNotFound
	}
	if action == "hide" {
		if a.Store.Hide(ctx, id, files[i].UpdatedAt) != nil {
			return t.toastSaveFailed
		}
		return t.toastRemoved
	}
	switch pinned, err := a.Store.TogglePin(ctx, id); {
	case err != nil:
		return t.toastSaveFailed
	case pinned:
		return t.toastPinned
	default:
		return t.toastUnpinned
	}
}

// Image serves the bytes of a picture some looked-at conversation made.
func (a *App) Image(_ context.Context, r *ext.ImageRequest) (*wire.UIImage, error) {
	if a.Collector == nil {
		return nil, &ext.Error{Code: "not_found", Message: "image not available"}
	}
	known := map[string]Artifact{}
	if art, ok := a.Collector.Lookup(strings.TrimPrefix(r.Ref, "artifact:")); ok {
		known[art.ID] = art
	}
	data, mime, err := ReadArtifactImageBytes(known, r.Ref, a.homeDir())
	if err != nil {
		return nil, &ext.Error{Code: "not_found", Message: "image not available"}
	}
	return ext.Image(mime, data, 300), nil
}

func (a *App) renderView(ctx context.Context, r *ext.UIRequest, st pageState, forceRefresh bool) *wire.View {
	t := textsFor(r.Locale)
	now := a.now()
	if r.TZ != "" {
		if loc, err := time.LoadLocation(r.TZ); err == nil {
			now = now.In(loc)
		}
	}
	focus := focusOf(r)
	if focus.ID == "" {
		// Never another conversation's files instead.
		return &wire.View{Title: t.title, State: ext.EncodeState(pageState{}), Sections: []wire.Section{{Items: []wire.Component{{
			Type: wire.ComponentEmpty, Icon: "chat", Title: t.emptyNowhereTitle, Detail: t.emptyNowhereDetail,
		}}}}}
	}
	if a.Collector == nil {
		return a.emptyErrorView(t, st)
	}
	files, done, err := a.Collector.Show(ctx, focus, forceRefresh)
	if errors.Is(err, errGone) && focus.MachineID == "" {
		v := noticeView(t, st, "lock", t.closedTitle, t.closedDetail)
		v.RefreshAfter = 15
		return v
	}
	if a.Collector.Blind(focus) {
		return noticeView(t, st, "info", t.blindTitle, t.blindDetail)
	}
	if err != nil && len(files) == 0 {
		return a.emptyErrorView(t, st)
	}
	var prefs Prefs
	if a.Store != nil {
		prefs = a.Store.Load(ctx)
	}

	if st.SelectedID != "" {
		for _, art := range files {
			if art.ID == st.SelectedID && !prefs.IsHiddenAt(art.ID, art.UpdatedAt) {
				return a.renderDetailView(t, now, prefs, st, art)
			}
		}
		st.SelectedID = ""
	}

	v := a.renderListView(t, now, files, a.Collector.Host(focus), prefs, st)
	if a.Store != nil && !a.Store.Known() { // pins and removals are missing: ask again soon
		v.RefreshAfter = 5
	}
	if !done {
		// Files already found stay; an empty list says it is still looking.
		loading := wire.Section{Key: "reading", Items: []wire.Component{readingRow(t, a.Collector.Seen(focus))}}
		if len(files) == 0 {
			v.Sections = []wire.Section{loading}
		} else {
			v.Sections = append([]wire.Section{loading}, v.Sections...)
		}
	}
	return v
}

// readingRow says that a conversation is being read for the first time, and how far that is once anything was read.
func readingRow(t *texts, seen float64) wire.Component {
	percent := int(seen * 100)
	if percent < 1 {
		return wire.Component{Type: wire.ComponentLoading, Text: t.reading}
	}
	seen = float64(percent) / 100
	return wire.Component{Type: wire.ComponentProgress, Key: "reading", Label: t.reading, Detail: fmt.Sprintf("%d%%", percent), Ratio: &seen}
}

func (a *App) emptyErrorView(t *texts, st pageState) *wire.View {
	v := noticeView(t, st, "warning", t.errorTitle, t.errorDetail)
	v.RefreshAfter = 30
	return v
}

// noticeView says why there is no list, with a button to try again.
func noticeView(t *texts, st pageState, icon, title, detail string) *wire.View {
	return &wire.View{
		Title: t.title,
		State: ext.EncodeState(st),
		Sections: []wire.Section{{
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Icon:   icon,
				Title:  title,
				Detail: detail,
				Button: &wire.EmptyButton{
					Title:  t.refresh,
					Action: wire.Action{ID: "refresh"},
				},
			}},
		}},
	}
}

func (a *App) renderListView(t *texts, now time.Time, files []Artifact, host string, prefs Prefs, st pageState) *wire.View {
	var listed []Artifact
	hiddenCount := 0
	for _, art := range files {
		if prefs.IsHiddenAt(art.ID, art.UpdatedAt) {
			hiddenCount++
			continue
		}
		listed = append(listed, art)
	}

	v := &wire.View{
		Title:        t.title,
		State:        ext.EncodeState(st),
		RefreshAfter: 60,
	}
	if len(listed) > searchFilterThreshold || st.Query != "" {
		v.Search = &wire.Search{
			Placeholder: t.searchPlaceholder,
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		}
	}

	visible := listed
	if q := strings.ToLower(strings.TrimSpace(st.Query)); q != "" {
		visible = slices.DeleteFunc(slices.Clone(listed), func(art Artifact) bool {
			return !strings.Contains(strings.ToLower(art.Title), q)
		})
	}
	if len(visible) == 0 {
		emptyTitle, emptyDetail := t.emptyTitle, t.emptyDetail
		icon := "doc"
		if len(listed) > 0 {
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
	folders := foldersOfNamesakes(listed)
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
	// The hub takes at most 300 items on a page; the rest are found by searching.
	cut := false
	if room := max(rowsMost-len(pinned), 0); len(unpinned) > room {
		unpinned, cut = unpinned[:room], true
	}

	var sections []wire.Section
	if len(pinned) > 0 {
		items := make([]wire.Component, 0, len(pinned))
		for _, art := range pinned {
			items = append(items, a.artifactRow(t, now, art, folders[art.ID], host, true))
		}
		sections = append(sections, wire.Section{
			Key:   "pinned",
			Title: t.sectionPinned,
			Icon:  "star",
			Items: items,
		})
	}

	foldEarlier := len(listed) > searchFilterThreshold
	cutoff := now.Add(-recentWindow)

	var recent []Artifact
	type monthBucket struct {
		key   string
		title string
		items []Artifact
	}
	var buckets []*monthBucket
	bucketMap := make(map[string]*monthBucket)

	for _, art := range unpinned {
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
		for _, art := range recent {
			items = append(items, a.artifactRow(t, now, art, folders[art.ID], host, false))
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
		for _, art := range b.items {
			items = append(items, a.artifactRow(t, now, art, folders[art.ID], host, false))
		}
		sections = append(sections, wire.Section{
			Key:         "earlier_" + b.key,
			Title:       fmt.Sprintf("%s (%d)", b.title, len(b.items)),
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

// foldersOfNamesakes tells files of one name apart by as much of the end of their folders as it takes; a file whose name
// is the only one of its kind has none.
func foldersOfNamesakes(files []Artifact) map[string]string {
	byTitle := map[string][]Artifact{}
	for _, art := range files {
		byTitle[art.Title] = append(byTitle[art.Title], art)
	}
	folders := map[string]string{}
	for _, same := range byTitle {
		for depth := 1; len(same) > 1 && depth <= 4; depth++ {
			seen := map[string]bool{}
			for _, art := range same {
				parts := strings.Split(strings.Trim(path.Dir(art.CanonicalPath), "/"), "/")
				folder := strings.Join(parts[max(len(parts)-depth, 0):], "/")
				folders[art.ID], seen[folder] = folder, true
			}
			if len(seen) == len(same) {
				break
			}
		}
	}
	return folders
}

func (a *App) artifactRow(t *texts, now time.Time, art Artifact, folder, host string, pinned bool) wire.Component {
	var parts []string
	if folder != "" {
		parts = append(parts, truncateMiddle(folder, 40))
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

	row.Action.Open = a.openTarget(art, host)
	if art.IsLocal && !art.Missing && !art.Unreadable && !art.Heavy && isPreviewableRasterExt(art.Extension) {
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

func (a *App) renderDetailView(t *texts, now time.Time, prefs Prefs, st pageState, art Artifact) *wire.View {
	preview, _ := ReadArtifactPreview(map[string]Artifact{art.ID: art}, art.ID, a.homeDir())
	pinned := prefs.IsPinned(art.ID)

	computerVal := t.previewThisHost
	if !art.IsLocal && strings.TrimSpace(art.MachineName) != "" {
		computerVal = art.MachineName
	}

	facts := []wire.Fact{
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
		bodyItems = append(bodyItems, markdownBody(preview.Markdown)...)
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

// openTarget is the link that shows a file in the app's own viewer, in the same panel: a web page, a PDF, an Office file,
// or any file on another computer. It is "" for one the panel previews itself, and for one it may not: the app reads
// the file for the user, but only what is listed here, after the same path policy.
func (a *App) openTarget(art Artifact, host string) string {
	if host == "" || art.Missing {
		return ""
	}
	if art.IsLocal && !art.Unreadable {
		if isPreviewableRasterExt(art.Extension) && !art.Heavy || slices.Contains([]string{".md", ".markdown", ".txt", ".csv", ".tsv"}, strings.ToLower(art.Extension)) {
			return ""
		}
		if _, _, err := ValidateLocalArtifactPath(art.Path, a.homeDir()); err != nil {
			return ""
		}
	}
	target := "persona://file/" + url.PathEscape(host) + "/" + url.PathEscape(art.Path)
	if wire.CheckAssistantOpen(target) != nil {
		return ""
	}
	return target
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

// truncateMiddle keeps both ends of a folder: what tells two apart may be in either.
func truncateMiddle(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen/2-1]) + "…" + string(r[len(r)-maxLen/2:])
}

func truncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= maxLen || maxLen <= 1 {
		return string(r)
	}
	return string(r[:maxLen-1]) + "…"
}
