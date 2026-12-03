package main

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	tabTopics = "topics"

	topicViewSections = "sections"
	topicViewTables   = "tables"
	topicViewDrills   = "drills"
	topicViewSources  = "sources"

	topicViewAction          = "topic-view"
	topicViewField           = "topic_view"
	topicSearchAction        = "topic-wiki-search"
	topicClearSearchAction   = "topic-wiki-clear"
	topicDrillPrevAction     = "topic-drill-prev"
	topicDrillNextAction     = "topic-drill-next"
	topicRefreshAction       = "topic-refresh-ai"
	topicDeleteAction        = "topic-delete"
	topicBuildSubmitAction   = "topic-build-submit"
	topicBuildAppIDField     = "topic_appid"
	topicBuildNameField      = "topic_name"
	openTopicPrefix          = "open-topic-"
	buildTopicPrefix         = "build-topic-"
	topicSelectSectionPrefix = "topic-section-"
	topicDrillSelectPrefix   = "topic-drill-select-"
	topicDrillAnswerPrefix   = "topic-drill-answer-"

	topicLibraryStartersLimit = 4
	maxWireTableCols          = 8
	maxWireTableRows          = 100

	mahjongTrainerModule = "mahjong_trainer"

	// Prompt IDs and texts MUST match extensions/steam/persona-extension.json
	// contributes.prompts character-for-character for Persona Core checkOpenURL compliance.
	topicBuildPromptID     = "steam-topic-build"
	topicBuildPromptText   = "请用 steam_topic_context 读取 topic_build 的游戏，结合可用的 Steam 游玩进度和可靠攻略来源，用 steam_topic_upsert 保存一个结构化专题。"
	topicRefreshPromptID   = "steam-topic-refresh"
	topicRefreshPromptText = "请用 steam_topic_context 读取 topic_refresh 的游戏。检查已有专题、近期官方更新和可用的成就进度，用 steam_topic_upsert 更新需要修订的内容。"
)

type topicShowcaseGame struct {
	appID  uint32
	enName string
	zhName string
}

var topicShowcaseGames = []topicShowcaseGame{
	{appID: 646570, enName: "Slay the Spire", zhName: "杀戮尖塔"},
	{appID: 1329410, enName: "Mahjong Soul", zhName: "雀魂麻将"},
}

var storeAppURLPattern = regexp.MustCompile(`(?i)(?:^|/)app/(\d+)(?:[/?#]|$)`)

func validTopicView(v string) bool {
	switch v {
	case topicViewSections, topicViewTables, topicViewDrills, topicViewSources:
		return true
	default:
		return false
	}
}

func normalizedTopicView(v string) string {
	if validTopicView(v) {
		return v
	}
	return topicViewSections
}

func topicComposeURL(promptID, exactText string) string {
	return "persona://compose?prompt=" + url.QueryEscape(promptID) + "&text=" + url.QueryEscape(exactText)
}

func parseTopicAppIDInput(raw string) (uint32, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, false
	}
	if id, err := strconv.ParseUint(trimmed, 10, 32); err == nil && id > 0 {
		return uint32(id), true
	}
	if m := storeAppURLPattern.FindStringSubmatch(trimmed); len(m) == 2 {
		if id, err := strconv.ParseUint(m[1], 10, 32); err == nil && id > 0 {
			return uint32(id), true
		}
	}
	return 0, false
}

func (a *app) hasTopic(appID uint32) bool {
	if a == nil || a.steamData == nil || a.stores.topics == nil || appID == 0 {
		return false
	}
	topic, err := a.stores.topics.Get(appID, "")
	return err == nil && topic != nil
}

func topicEntryButton(t *text, appID uint32, hasTopic bool) wire.Component {
	id := appIDText(appID)
	if hasTopic {
		return wire.Component{
			Type:   wire.ComponentButton,
			Key:    "open-topic-" + id,
			Title:  t.topics.openTopicBtn,
			Action: &wire.Action{ID: openTopicPrefix + id},
		}
	}
	return wire.Component{
		Type:   wire.ComponentButton,
		Key:    "build-topic-" + id,
		Title:  t.topics.buildTopicBtn,
		Action: &wire.Action{ID: buildTopicPrefix + id},
	}
}

// cachedAccountGames returns cached recent and library games without making any network calls.
func (d *steamData) cachedAccountGames() (recent, library []game) {
	if d == nil || d.keyReadIssue() != "" {
		return nil, nil
	}
	id := d.config.SteamID
	if d.config.steamIDIsVanity {
		resolved := d.vanity.peek(id, vanityTTL)
		if resolved == nil || !validSteamID(*resolved) {
			return nil, nil
		}
		id = *resolved
	}
	if profile := d.profile.peek(id, maxStaleAge); profile == nil || !profile.Public || profile.SteamID != id {
		return nil, nil
	}
	if list := d.recent.peek(id, maxStaleAge); list != nil {
		recent = list.Games
	}
	if list := d.library.peek(id, maxStaleAge); list != nil {
		library = list.Games
	}
	return recent, library
}

func (d *steamData) cachedTopicStarters(limit int, saved map[uint32]bool) []game {
	recent, library := d.cachedAccountGames()
	if len(recent) == 0 && len(library) == 0 {
		return nil
	}
	seen := make(map[uint32]bool, limit)
	out := make([]game, 0, limit)
	add := func(g game) {
		if len(out) >= limit || g.AppID == 0 || seen[g.AppID] || saved[g.AppID] {
			return
		}
		seen[g.AppID] = true
		out = append(out, g)
	}
	for _, g := range recent {
		add(g)
	}
	if len(out) < limit && len(library) > 0 {
		sorted := slices.Clone(library)
		slices.SortFunc(sorted, comparePlaytime)
		for _, g := range sorted {
			add(g)
		}
	}
	return out
}

func (d *steamData) cachedOwnedDetailSource(appID uint32) string {
	recent, library := d.cachedAccountGames()
	if slices.ContainsFunc(library, func(g game) bool { return g.AppID == appID }) {
		return librarySection
	}
	if slices.ContainsFunc(recent, func(g game) bool { return g.AppID == appID }) {
		return recentSection
	}
	return ""
}

func (a *app) resolveCachedGameName(appID uint32) string {
	if a != nil && a.steamData != nil && a.stores.topics != nil {
		if topic, err := a.stores.topics.Get(appID, ""); err == nil && topic != nil && topic.GameName != "" {
			return topic.GameName
		}
	}
	if a != nil && a.steamData != nil {
		recent, library := a.steamData.cachedAccountGames()
		for _, list := range [][]game{recent, library} {
			if i := slices.IndexFunc(list, func(g game) bool { return g.AppID == appID }); i >= 0 && list[i].Name != "" {
				return list[i].Name
			}
		}
		if a.publicStore != nil {
			if known, ok := a.publicStore.lookupKnown(appID); ok && known.Name != "" {
				return known.Name
			}
		}
	}
	for _, item := range topicShowcaseGames {
		if item.appID == appID {
			return item.enName
		}
	}
	return ""
}

// latestCachedOfficialNews reads only cached official Steam news for appID with zero network calls.
func (a *app) latestCachedOfficialNews(appID uint32) *gameNewsItem {
	if a == nil || a.publicData == nil || appID == 0 {
		return nil
	}
	var latest *gameNewsItem
	for _, summary := range []bool{false, true} {
		key := fmt.Sprintf("%d/true/%t", appID, summary)
		items := a.publicData.news.peek(key, maxStaleAge)
		if items == nil {
			continue
		}
		for i := range *items {
			post := (*items)[i]
			if post.Date <= 0 {
				continue
			}
			if latest == nil || post.Date > latest.Date {
				cp := post
				latest = &cp
			}
		}
	}
	return latest
}

func (a *app) topicsTab(d *steamData, t *text, st pageState, publicOnly bool) *wire.View {
	epoch := d.cache.disk.generation()
	var topics []GameTopicSummary
	var listErr error
	var mahjongStats MahjongPracticeStats
	if d.stores.topics != nil {
		topics, listErr = d.stores.topics.List()
		mahjongStats, _ = d.stores.topics.MahjongStats()
	}

	var artworkIDs []uint32
	savedIDs := make(map[uint32]bool, len(topics))
	for _, item := range topics {
		savedIDs[item.AppID] = true
		artworkIDs = append(artworkIDs, item.AppID)
	}

	headerSection := wire.Section{
		Key: "topics-hub-intro",
		Items: []wire.Component{{
			Type:     wire.ComponentHeader,
			Key:      "topics-hub-header",
			Title:    t.topics.hubTitle,
			Subtitle: t.topics.hubSubtitle,
			Badges:   []wire.Badge{{Text: t.topics.localBadge, Tone: wire.TonePositive}},
		}},
	}

	savedSection := wire.Section{
		Title: t.topics.savedSection,
		Icon:  wire.NavIconDoc,
	}
	switch {
	case listErr != nil:
		savedSection.Items = []wire.Component{emptyWithIcon(t.topics.storeUnavailable, wire.NavIconWarning)}
	case len(topics) == 0:
		savedSection.Items = []wire.Component{{
			Type:   wire.ComponentEmpty,
			Key:    "topics-empty",
			Title:  t.topics.emptyTitle,
			Detail: t.topics.emptyDetail,
			Icon:   wire.NavIconDoc,
		}}
	default:
		for _, item := range topics {
			id := appIDText(item.AppID)
			counts := fmt.Sprintf(t.topics.countsFmt, item.Sections, item.Tables, item.Drills)
			subtitle := counts
			if item.Subtitle != "" {
				subtitle = truncateRunes(item.Subtitle, 100) + " · " + counts
			}
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       "topic-row-" + id,
				Title:     truncateRunes(t.gameName(item.AppID, item.GameName), 80),
				Subtitle:  truncateRunes(subtitle, 180),
				Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(item.AppID), Aspect: wire.ThumbnailAspectWide},
				Action:    &wire.Action{ID: openTopicPrefix + id},
			}
			if !item.UpdatedAt.IsZero() {
				row.Value = item.UpdatedAt.UTC().Format(time.DateOnly)
			}
			savedSection.Items = append(savedSection.Items, row)
		}
	}

	startersSection := wire.Section{
		Title:     t.topics.startersSection,
		Icon:      wire.NavIconBolt,
		IconColor: "blue",
		Footer:    t.topics.composeFooter,
	}

	if !publicOnly {
		cachedPicks := d.cachedTopicStarters(topicLibraryStartersLimit, savedIDs)
		if len(cachedPicks) > 0 {
			startersSection.Items = append(startersSection.Items, wire.Component{
				Type:  wire.ComponentText,
				Key:   "topics-starters-library-heading",
				Text:  t.topics.libraryStartersHeading,
				Style: "headline",
			})
			for _, g := range cachedPicks {
				id := appIDText(g.AppID)
				artworkIDs = append(artworkIDs, g.AppID)
				startersSection.Items = append(startersSection.Items, wire.Component{
					Type:      wire.ComponentRow,
					Key:       "topic-starter-lib-" + id,
					Title:     truncateRunes(t.gameName(g.AppID, g.Name), 80),
					Subtitle:  fmt.Sprintf(t.topics.starterPlaytimeFmt, t.playtime(uint64(g.PlaytimeForever))),
					Badge:     &wire.Badge{Text: t.topics.aiBadge, Color: "blue"},
					Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(g.AppID), Aspect: wire.ThumbnailAspectWide},
					Action:    &wire.Action{ID: buildTopicPrefix + id},
				})
			}
		}
	}

	startersSection.Items = append(startersSection.Items, wire.Component{
		Type:  wire.ComponentText,
		Key:   "topics-starters-showcase-heading",
		Text:  t.topics.showcaseHeading,
		Style: "headline",
	})
	for _, sc := range topicShowcaseGames {
		displayName := sc.enName
		if t.storeLanguage == "schinese" {
			displayName = sc.zhName
		}
		id := appIDText(sc.appID)
		startersSection.Items = append(startersSection.Items, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-starter-" + id,
			Title:  fmt.Sprintf(t.topics.showcaseBtnFmt, displayName, sc.appID),
			Action: &wire.Action{ID: buildTopicPrefix + id},
		})
	}

	startersSection.Items = append(startersSection.Items,
		wire.Component{Type: wire.ComponentDivider, Key: "topics-custom-divider"},
		wire.Component{
			Type:        wire.ComponentField,
			Key:         "topic-build-appid",
			Kind:        wire.FieldKindText,
			Name:        topicBuildAppIDField,
			Label:       t.topics.appIDLabel,
			Placeholder: t.topics.appIDPlaceholder,
			Detail:      t.topics.appIDDetail,
		},
		wire.Component{
			Type:        wire.ComponentField,
			Key:         "topic-build-name",
			Kind:        wire.FieldKindText,
			Name:        topicBuildNameField,
			Label:       t.topics.gameNameLabel,
			Placeholder: t.topics.gameNamePlaceholder,
		},
		wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-build-submit",
			Title:  t.topics.buildCustomBtn,
			Action: &wire.Action{ID: topicBuildSubmitAction, Submit: true},
		},
	)

	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}

	toolsSection := wire.Section{
		Key:       "topics-local-tools",
		Title:     t.mahjong.hubSectionTitle,
		Icon:      wire.NavIconExtension,
		IconColor: "indigo",
		Items:     []wire.Component{mahjongHubEntryRow(t, mahjongStats)},
	}

	st.Tab = tabTopics
	return &wire.View{
		Title:    "Steam",
		Tabs:     workspaceTabs(t, tabTopics, publicOnly),
		State:    ext.EncodeState(st),
		Sections: []wire.Section{headerSection, toolsSection, savedSection, startersSection},
	}
}

func (a *app) topicDetailPage(d *steamData, t *text, st pageState) *wire.View {
	id := appIDText(st.TopicAppID)
	if a.images != nil && st.TopicAppID != 0 {
		a.images.prewarmArtwork([]uint32{st.TopicAppID}, d.cache.disk.generation())
	}

	var topic *GameTopic
	var getErr error
	if d.stores.topics != nil {
		topic, getErr = d.stores.topics.Get(st.TopicAppID, "")
	}
	if getErr != nil {
		return &wire.View{
			Title: t.gameName(st.TopicAppID, ""),
			State: ext.EncodeState(st),
			Sections: []wire.Section{{
				Items: []wire.Component{
					emptyWithIcon(t.topics.storeUnavailable, wire.NavIconWarning),
					button(t.back, "back"),
				},
			}},
		}
	}
	if topic == nil {
		return &wire.View{
			Title: t.gameName(st.TopicAppID, ""),
			State: ext.EncodeState(st),
			Sections: []wire.Section{{
				Items: []wire.Component{
					emptyWithIcon(t.topics.topicNotFound, wire.NavIconDoc),
					topicEntryButton(t, st.TopicAppID, false),
					button(t.back, "back"),
				},
			}},
		}
	}

	subView := normalizedTopicView(st.TopicView)
	st.TopicView = subView
	title := t.gameName(topic.AppID, topic.GameName)

	subtitle := topic.Subtitle
	if subtitle == "" && !topic.UpdatedAt.IsZero() {
		subtitle = fmt.Sprintf(t.topics.updatedOn, topic.UpdatedAt.UTC().Format(time.DateOnly))
	}

	overviewItems := []wire.Component{
		{
			Type:   wire.ComponentImage,
			Key:    "topic-hero-" + id,
			Src:    &wire.ImageSource{Ref: appHeaderRef(topic.AppID), Width: 460, Height: 215},
			Alt:    truncateRunes(title, 200),
			Aspect: wire.ImageAspectAuto,
			Fit:    wire.ImageFitFill,
		},
		{
			Type:     wire.ComponentHeader,
			Key:      "topic-header-" + id,
			Title:    truncateRunes(title, 120),
			Subtitle: truncateRunes(subtitle, 240),
			Badges:   []wire.Badge{{Text: t.topics.localBadge, Tone: wire.TonePositive}},
		},
	}

	if topic.LastSyncedNewsAt > 0 {
		if latest := a.latestCachedOfficialNews(topic.AppID); latest != nil && latest.Date > topic.LastSyncedNewsAt {
			overviewItems = append(overviewItems, wire.Component{
				Type:      wire.ComponentRow,
				Key:       "topic-patch-stale-" + id,
				Title:     t.topics.patchStaleTitle,
				Subtitle:  fmt.Sprintf(t.topics.patchStaleDetailFmt, truncateRunes(latest.Title, 80), time.Unix(latest.Date, 0).UTC().Format(time.DateOnly), time.Unix(topic.LastSyncedNewsAt, 0).UTC().Format(time.DateOnly)),
				Icon:      wire.NavIconWarning,
				IconColor: "amber",
				Badge:     &wire.Badge{Text: t.topics.patchStaleBadge, Tone: wire.ToneCaution},
				Action:    &wire.Action{ID: topicRefreshAction},
			})
		}
	}

	if slices.Contains(topic.Modules, mahjongTrainerModule) || topic.AppID == mahjongSoulAppID {
		overviewItems = append(overviewItems, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "topic-module-mahjong-" + id,
			Title:     t.topics.mahjongHookTitle,
			Subtitle:  t.topics.mahjongHookDetail,
			Icon:      wire.NavIconExtension,
			IconColor: "indigo",
			Badge:     &wire.Badge{Text: t.topics.localBadge, Tone: wire.TonePositive},
			Action:    &wire.Action{ID: openMahjongAction},
		})
	}

	overviewItems = append(overviewItems,
		wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-refresh-ai",
			Title:  t.topics.refreshWithAI,
			Action: &wire.Action{ID: topicRefreshAction},
		},
		wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-back",
			Title:  t.back,
			Action: &wire.Action{ID: "back"},
		},
		wire.Component{
			Type:   wire.ComponentSegmented,
			Key:    "topic-subview",
			Name:   topicViewField,
			Value:  subView,
			Action: &wire.Action{ID: topicViewAction},
			Choices: []wire.Choice{
				{Value: topicViewSections, Title: t.topics.modeSections},
				{Value: topicViewTables, Title: t.topics.modeTables},
				{Value: topicViewDrills, Title: t.topics.modeDrills},
				{Value: topicViewSources, Title: t.topics.modeSources},
			},
		},
	)

	sections := []wire.Section{{
		Key:   "topic-overview",
		Items: overviewItems,
	}}

	view := &wire.View{Title: truncateRunes(title, 120)}

	switch subView {
	case topicViewTables:
		view.Search = &wire.Search{
			Placeholder: t.topics.wikiSearchPlaceholder,
			Value:       st.TopicQuery,
			Action:      wire.Action{ID: topicSearchAction},
		}
		tables := topic.Tables
		if st.TopicQuery != "" && d.stores.topics != nil {
			if filtered, err := d.stores.topics.Get(st.TopicAppID, st.TopicQuery); err == nil && filtered != nil {
				tables = filtered.Tables
			}
		}
		sections = append(sections, topicTablesSections(t, tables, st.TopicQuery)...)
	case topicViewDrills:
		sections = append(sections, topicDrillsSections(t, topic, &st)...)
	case topicViewSources:
		sections = append(sections, a.topicSourcesSections(d, t, topic)...)
	default:
		sections = append(sections, topicGuideSections(t, topic, &st)...)
	}

	view.State = ext.EncodeState(st)
	view.Sections = sections
	return view
}

func topicGuideSections(t *text, topic *GameTopic, st *pageState) []wire.Section {
	if len(topic.Sections) == 0 {
		return []wire.Section{{
			Title: t.topics.modeSections,
			Icon:  wire.NavIconDoc,
			Items: []wire.Component{{
				Type:  wire.ComponentEmpty,
				Key:   "topic-sections-empty",
				Title: t.topics.noSections,
				Icon:  wire.NavIconDoc,
			}},
		}}
	}

	selectedIdx := 0
	if st.TopicSection != "" {
		if i := slices.IndexFunc(topic.Sections, func(s TopicSection) bool { return s.ID == st.TopicSection }); i >= 0 {
			selectedIdx = i
		}
	}
	selected := topic.Sections[selectedIdx]
	st.TopicSection = selected.ID

	var out []wire.Section
	if len(topic.Sections) > 1 {
		pickerItems := make([]wire.Component, 0, len(topic.Sections))
		for i, sec := range topic.Sections {
			kindLabel := t.topics.sectionKinds[sec.Kind]
			if kindLabel == "" {
				kindLabel = sec.Kind
			}
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       fmt.Sprintf("topic-sec-pick-%d", i),
				Title:     truncateRunes(sec.Title, 120),
				Value:     kindLabel,
				Icon:      wire.NavIconDoc,
				IconColor: "blue",
				Action:    &wire.Action{ID: fmt.Sprintf("%s%d", topicSelectSectionPrefix, i)},
			}
			if i == selectedIdx {
				row.Badge = &wire.Badge{Text: t.topics.activeSection, Tone: wire.TonePositive}
			}
			pickerItems = append(pickerItems, row)
		}
		out = append(out, wire.Section{
			Title: t.topics.sectionsListTitle,
			Icon:  wire.NavIconList,
			Items: pickerItems,
		})
	}

	kindLabel := t.topics.sectionKinds[selected.Kind]
	if kindLabel == "" {
		kindLabel = selected.Kind
	}
	footer := kindLabel
	if !selected.UpdatedAt.IsZero() {
		footer = joinText(footer, "· "+fmt.Sprintf(t.topics.updatedOn, selected.UpdatedAt.UTC().Format(time.DateOnly)))
	}
	out = append(out, wire.Section{
		Title:  truncateRunes(selected.Title, 120),
		Icon:   wire.NavIconDoc,
		Footer: footer,
		Items: []wire.Component{
			safeStoreMarkdown("topic-section-md-"+appIDText(topic.AppID), selected.Markdown),
		},
	})
	return out
}

func topicTablesSections(t *text, tables []TopicTable, query string) []wire.Section {
	var out []wire.Section
	if query != "" {
		out = append(out, wire.Section{
			Key: "topic-wiki-query",
			Items: []wire.Component{
				{
					Type:  wire.ComponentText,
					Key:   "topic-wiki-query-banner",
					Text:  fmt.Sprintf(t.topics.wikiQueryBannerFmt, truncateRunes(query, 40)),
					Style: "secondary",
				},
				{
					Type:   wire.ComponentButton,
					Key:    "topic-wiki-clear",
					Title:  t.topics.wikiClearSearch,
					Action: &wire.Action{ID: topicClearSearchAction},
				},
			},
		})
	}

	if len(tables) == 0 {
		msg := t.topics.noTables
		icon := wire.NavIconList
		if query != "" {
			msg = fmt.Sprintf(t.topics.noTableMatches, truncateRunes(query, 40))
			icon = wire.NavIconSearch
		}
		out = append(out, wire.Section{
			Title: t.topics.modeTables,
			Icon:  icon,
			Items: []wire.Component{{
				Type:  wire.ComponentEmpty,
				Key:   "topic-tables-empty",
				Title: msg,
				Icon:  icon,
			}},
		})
		return out
	}

	for idx, tbl := range tables {
		colCount := min(len(tbl.Columns), maxWireTableCols)
		if colCount == 0 {
			continue
		}
		cols := make([]wire.TableColumn, colCount)
		for c := 0; c < colCount; c++ {
			cols[c] = wire.TableColumn{
				Title: truncateRunes(tbl.Columns[c], 200),
				Align: wire.TableAlignStart,
			}
		}
		rowCount := min(len(tbl.Rows), maxWireTableRows)
		rows := make([][]string, rowCount)
		for r := 0; r < rowCount; r++ {
			row := make([]string, colCount)
			for c := 0; c < colCount; c++ {
				if c < len(tbl.Rows[r]) {
					row[c] = truncateRunes(tbl.Rows[r][c], wire.StringMost)
				}
			}
			rows[r] = row
		}

		var footer string
		if len(tbl.Columns) > maxWireTableCols || len(tbl.Rows) > maxWireTableRows {
			footer = fmt.Sprintf(t.topics.tableTruncatedFmt, colCount, len(tbl.Columns), rowCount, len(tbl.Rows))
		}
		if len(tbl.Tags) > 0 {
			footer = joinText(footer, fmt.Sprintf(t.topics.tableTagsFmt, truncateRunes(strings.Join(tbl.Tags, ", "), 200)))
		}
		out = append(out, wire.Section{
			Title:  truncateRunes(tbl.Title, 120),
			Icon:   wire.NavIconList,
			Footer: footer,
			Items: []wire.Component{{
				Type:    wire.ComponentTable,
				Key:     fmt.Sprintf("topic-table-%d", idx),
				Columns: cols,
				Rows:    rows,
			}},
		})
	}
	return out
}

func topicDrillsSections(t *text, topic *GameTopic, st *pageState) []wire.Section {
	if len(topic.Drills) == 0 {
		return []wire.Section{{
			Title: t.topics.modeDrills,
			Icon:  wire.NavIconStar,
			Items: []wire.Component{{
				Type:  wire.ComponentEmpty,
				Key:   "topic-drills-empty",
				Title: t.topics.noDrills,
				Icon:  wire.NavIconStar,
			}},
		}}
	}

	idx := min(max(st.TopicDrillIdx, 0), len(topic.Drills)-1)
	st.TopicDrillIdx = idx
	drill := topic.Drills[idx]
	if st.TopicDrillPick > len(drill.Choices) {
		st.TopicDrillPick = 0
	}

	var totalAttempts, totalCorrect int
	for _, d := range topic.Drills {
		if prog, ok := topic.DrillStats[d.ID]; ok {
			totalAttempts += prog.Attempts
			totalCorrect += prog.Correct
		}
	}
	accuracyStat := wire.Stat{Label: t.topics.drillAccuracyLabel, Value: "—"}
	if totalAttempts > 0 {
		pct := float64(totalCorrect) * 100 / float64(totalAttempts)
		accuracyStat.Value = fmt.Sprintf("%.0f%%", pct)
		accuracyStat.Detail = fmt.Sprintf("%d / %d", totalCorrect, totalAttempts)
		if pct >= 70 {
			accuracyStat.Tone = wire.TonePositive
		} else {
			accuracyStat.Tone = wire.ToneCaution
		}
	}

	summarySection := wire.Section{
		Key: "topic-drills-summary",
		Items: []wire.Component{{
			Type: wire.ComponentStatGrid,
			Key:  "topic-drills-stats",
			Stats: []wire.Stat{
				{Label: t.topics.drillQuestionLabel, Value: fmt.Sprintf("%d / %d", idx+1, len(topic.Drills))},
				{Label: t.topics.drillAttemptsLabel, Value: strconv.Itoa(totalAttempts)},
				accuracyStat,
			},
		}},
	}

	drillItems := make([]wire.Component, 0, len(drill.Choices)+6)
	var metaParts []string
	if drill.Difficulty != "" {
		metaParts = append(metaParts, fmt.Sprintf(t.topics.drillDifficultyFmt, drill.Difficulty))
	}
	if prog, ok := topic.DrillStats[drill.ID]; ok && prog.Attempts > 0 {
		metaParts = append(metaParts, fmt.Sprintf(t.topics.drillPerItemFmt, prog.Correct, prog.Attempts))
	}
	if len(metaParts) > 0 {
		drillItems = append(drillItems, wire.Component{
			Type:  wire.ComponentText,
			Key:   "topic-drill-meta",
			Text:  strings.Join(metaParts, " · "),
			Style: "secondary",
		})
	}
	drillItems = append(drillItems, safeStoreMarkdown("topic-drill-prompt-"+appIDText(topic.AppID), drill.Prompt))

	answered := st.TopicDrillPick > 0
	picked := st.TopicDrillPick - 1
	for ci, choice := range drill.Choices {
		letter := choiceLabel(ci)
		row := wire.Component{
			Type:      wire.ComponentRow,
			Key:       fmt.Sprintf("topic-drill-choice-%d", ci),
			Title:     truncateRunes(fmt.Sprintf("%s. %s", letter, choice), 400),
			Icon:      wire.NavIconList,
			IconColor: "blue",
			Action:    &wire.Action{ID: fmt.Sprintf("%s%d", topicDrillAnswerPrefix, ci)},
		}
		if answered {
			switch {
			case ci == drill.AnswerIndex:
				row.Icon = wire.NavIconCheck
				row.IconColor = "green"
				row.Badge = &wire.Badge{Text: t.topics.drillCorrectBadge, Tone: wire.TonePositive}
			case ci == picked:
				row.Icon = wire.NavIconWarning
				row.IconColor = "red"
				row.Badge = &wire.Badge{Text: t.topics.drillYourPickBadge, Tone: wire.ToneDanger}
			default:
				row.IconColor = "gray"
			}
		}
		drillItems = append(drillItems, row)
	}

	if answered {
		feedback := wire.Component{
			Type: wire.ComponentRow,
			Key:  "topic-drill-feedback",
		}
		if picked == drill.AnswerIndex {
			feedback.Title = t.topics.drillCorrectTitle
			feedback.Icon = wire.NavIconCheck
			feedback.IconColor = "green"
			feedback.Badge = &wire.Badge{Text: t.topics.drillCorrectBadge, Tone: wire.TonePositive}
		} else {
			feedback.Title = fmt.Sprintf(t.topics.drillWrongTitle, choiceLabel(drill.AnswerIndex))
			feedback.Icon = wire.NavIconWarning
			feedback.IconColor = "red"
			feedback.Badge = &wire.Badge{Text: t.topics.drillYourPickBadge, Tone: wire.ToneDanger}
		}
		drillItems = append(drillItems, feedback)
		if strings.TrimSpace(drill.Explanation) != "" {
			drillItems = append(drillItems, safeStoreMarkdown("topic-drill-explanation-"+appIDText(topic.AppID), drill.Explanation))
		}
	}

	if idx > 0 {
		drillItems = append(drillItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-drill-prev",
			Title:  t.topics.drillPrevBtn,
			Action: &wire.Action{ID: topicDrillPrevAction},
		})
	}
	if idx < len(topic.Drills)-1 {
		drillItems = append(drillItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-drill-next",
			Title:  t.topics.drillNextBtn,
			Action: &wire.Action{ID: topicDrillNextAction},
		})
	}

	activeSection := wire.Section{
		Title: truncateRunes(drill.Title, 120),
		Icon:  wire.NavIconStar,
		Items: drillItems,
	}

	out := []wire.Section{summarySection, activeSection}
	if len(topic.Drills) > 1 {
		listItems := make([]wire.Component, 0, len(topic.Drills))
		for di, item := range topic.Drills {
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       fmt.Sprintf("topic-drill-list-%d", di),
				Title:     truncateRunes(fmt.Sprintf("%d. %s", di+1, item.Title), 120),
				Icon:      wire.NavIconStar,
				IconColor: "amber",
				Action:    &wire.Action{ID: fmt.Sprintf("%s%d", topicDrillSelectPrefix, di)},
			}
			if prog, ok := topic.DrillStats[item.ID]; ok && prog.Attempts > 0 {
				row.Value = fmt.Sprintf("%d/%d", prog.Correct, prog.Attempts)
			}
			if di == idx {
				row.Badge = &wire.Badge{Text: t.topics.drillActiveBadge, Tone: wire.TonePositive}
			}
			listItems = append(listItems, row)
		}
		out = append(out, wire.Section{
			Title: t.topics.drillsListTitle,
			Icon:  wire.NavIconList,
			Items: listItems,
		})
	}
	return out
}

func choiceLabel(idx int) string {
	if idx >= 0 && idx < 26 {
		return string(rune('A' + idx))
	}
	return strconv.Itoa(idx + 1)
}

func (a *app) topicSourcesSections(d *steamData, t *text, topic *GameTopic) []wire.Section {
	id := appIDText(topic.AppID)
	srcSection := wire.Section{
		Title: t.topics.sourcesTitle,
		Icon:  wire.NavIconLink,
	}
	if len(topic.Sources) == 0 {
		srcSection.Items = []wire.Component{{
			Type:  wire.ComponentEmpty,
			Key:   "topic-sources-empty",
			Title: t.topics.noSources,
			Icon:  wire.NavIconLink,
		}}
	} else {
		for i, src := range topic.Sources {
			if wire.CheckHTTPS(src.URL, "link") == nil {
				srcSection.Items = append(srcSection.Items, wire.Component{
					Type:  wire.ComponentLink,
					Key:   fmt.Sprintf("topic-source-%d", i),
					Title: truncateRunes(src.Title, 160),
					URL:   src.URL,
				})
			} else {
				srcSection.Items = append(srcSection.Items, wire.Component{
					Type:     wire.ComponentRow,
					Key:      fmt.Sprintf("topic-source-%d", i),
					Title:    truncateRunes(src.Title, 160),
					Subtitle: truncateRunes(src.URL, 200),
					Icon:     wire.NavIconLink,
				})
			}
			if strings.TrimSpace(src.Note) != "" {
				srcSection.Items = append(srcSection.Items, wire.Component{
					Type:  wire.ComponentText,
					Key:   fmt.Sprintf("topic-source-note-%d", i),
					Text:  truncateRunes(src.Note, 512),
					Style: "secondary",
				})
			}
		}
	}

	manageItems := []wire.Component{
		{
			Type:  wire.ComponentRow,
			Key:   "topic-meta-appid-" + id,
			Title: t.topics.metaAppID,
			Value: id,
			Icon:  wire.NavIconInfo,
		},
	}
	if !topic.UpdatedAt.IsZero() {
		manageItems = append(manageItems, wire.Component{
			Type:  wire.ComponentRow,
			Key:   "topic-meta-updated-" + id,
			Title: t.topics.metaUpdated,
			Value: topic.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC"),
			Icon:  wire.NavIconClock,
		})
	}
	if topic.LastSyncedNewsAt > 0 {
		manageItems = append(manageItems, wire.Component{
			Type:  wire.ComponentRow,
			Key:   "topic-meta-synced-" + id,
			Title: t.topics.metaSyncedNews,
			Value: time.Unix(topic.LastSyncedNewsAt, 0).UTC().Format(time.DateOnly),
			Icon:  wire.NavIconDoc,
		})
	}
	if len(topic.Tags) > 0 {
		manageItems = append(manageItems, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "topic-meta-tags-" + id,
			Title:    t.topics.metaTags,
			Subtitle: truncateRunes(strings.Join(topic.Tags, " · "), 300),
			Icon:     wire.NavIconTag,
		})
	}
	if len(topic.Modules) > 0 {
		manageItems = append(manageItems, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "topic-meta-modules-" + id,
			Title:    t.topics.metaModules,
			Subtitle: truncateRunes(strings.Join(topic.Modules, " · "), 300),
			Icon:     wire.NavIconExtension,
		})
	}

	manageItems = append(manageItems, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "topic-open-store-" + id,
		Title:  t.storeUI.openStorePageBtn,
		Action: &wire.Action{ID: openStorePagePrefix + id},
	})
	if detailFrom := d.cachedOwnedDetailSource(topic.AppID); detailFrom != "" {
		manageItems = append(manageItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-open-game-" + id,
			Title:  t.topics.openGameDetailBtn,
			Action: &wire.Action{ID: detailFrom + "-game-" + id},
		})
	}
	manageItems = append(manageItems,
		wire.Component{
			Type:   wire.ComponentButton,
			Key:    "topic-manage-refresh-" + id,
			Title:  t.topics.refreshWithAI,
			Action: &wire.Action{ID: topicRefreshAction},
		},
		wire.Component{
			Type:  wire.ComponentButton,
			Key:   "topic-delete-" + id,
			Title: t.topics.deleteTopicBtn,
			Role:  wire.ButtonRoleDestructive,
			Action: &wire.Action{
				ID:      topicDeleteAction,
				Confirm: t.topics.confirmDeleteTopic,
			},
		},
	)

	manageSection := wire.Section{
		Title: t.topics.manageTitle,
		Icon:  wire.NavIconInfo,
		Items: manageItems,
	}
	return []wire.Section{srcSection, manageSection}
}

func (a *app) triggerTopicCompose(t *text, kind string, appID uint32, gameName, notes string) (*wire.ActionResult, error) {
	if a.stores.topics == nil {
		return nil, &ext.Error{Code: "internal", Message: t.topics.contextSaveFailed}
	}
	gameName = cleanText(cmp.Or(strings.TrimSpace(gameName), a.resolveCachedGameName(appID)), maxTopicTitleRunes)
	notes = cleanText(strings.TrimSpace(notes), 1000)
	if err := a.stores.topics.SetContext(ActiveTopicContext{
		Kind:     kind,
		AppID:    appID,
		GameName: gameName,
		Notes:    notes,
	}, a.clock()); err != nil {
		return nil, &ext.Error{Code: "internal", Message: t.topics.contextSaveFailed}
	}
	if kind == "topic_refresh" {
		return &wire.ActionResult{OpenURL: topicComposeURL(topicRefreshPromptID, topicRefreshPromptText)}, nil
	}
	return &wire.ActionResult{OpenURL: topicComposeURL(topicBuildPromptID, topicBuildPromptText)}, nil
}

func (a *app) topicRefreshComposeAction(t *text, st pageState) (*wire.ActionResult, error) {
	if st.TopicAppID == 0 {
		return nil, invalid(t.invalidAction)
	}
	var gameName, notes string
	if a.stores.topics != nil {
		if topic, err := a.stores.topics.Get(st.TopicAppID, ""); err == nil && topic != nil {
			gameName = topic.GameName
			if topic.LastSyncedNewsAt > 0 {
				if latest := a.latestCachedOfficialNews(topic.AppID); latest != nil && latest.Date > topic.LastSyncedNewsAt {
					notes = fmt.Sprintf("Newer official update detected: %s (%s)",
						truncateRunes(latest.Title, 120),
						time.Unix(latest.Date, 0).UTC().Format(time.DateOnly))
				}
			}
		}
	}
	return a.triggerTopicCompose(t, "topic_refresh", st.TopicAppID, gameName, notes)
}

func (a *app) topicBuildSubmitComposeAction(r *ext.UIRequest, t *text) (*wire.ActionResult, error) {
	appID, ok := parseTopicAppIDInput(r.Values[topicBuildAppIDField])
	if !ok {
		return nil, invalid(t.topics.invalidAppID)
	}
	gameName := cleanText(r.Values[topicBuildNameField], maxTopicTitleRunes)
	return a.triggerTopicCompose(t, "topic_build", appID, gameName, "")
}

func (a *app) topicDrillAnswerAction(t *text, st pageState, choiceIdx int) (*wire.ActionResult, error) {
	if st.TopicAppID == 0 || a.stores.topics == nil {
		return nil, invalid(t.invalidAction)
	}
	topic, err := a.stores.topics.Get(st.TopicAppID, "")
	if err != nil || topic == nil || len(topic.Drills) == 0 {
		return nil, invalid(t.invalidAction)
	}
	idx := min(max(st.TopicDrillIdx, 0), len(topic.Drills)-1)
	drill := topic.Drills[idx]
	if choiceIdx < 0 || choiceIdx >= len(drill.Choices) {
		return nil, invalid(t.invalidAction)
	}
	if _, err := a.stores.topics.RecordDrillAttempt(st.TopicAppID, drill.ID, choiceIdx, a.clock()); err != nil {
		return nil, &ext.Error{Code: "internal", Message: t.topics.drillAttemptFailed}
	}
	st.TopicView = topicViewDrills
	st.TopicDrillIdx = idx
	st.TopicDrillPick = choiceIdx + 1
	toast := t.topics.drillWrongToast
	if choiceIdx == drill.AnswerIndex {
		toast = t.topics.drillCorrectToast
	}
	return &wire.ActionResult{
		View:  a.topicDetailPage(a.steamData, t, st),
		Toast: toast,
	}, nil
}

func (a *app) topicDeleteConfirmAction(ctx context.Context, t *text, st pageState) (*wire.ActionResult, error) {
	if st.TopicAppID == 0 || a.stores.topics == nil {
		return nil, invalid(t.invalidAction)
	}
	if _, err := a.stores.topics.Delete(st.TopicAppID, "", "", a.clock()); err != nil {
		return nil, &ext.Error{Code: "internal", Message: t.topics.deleteFailed}
	}
	st.clearSubViews()
	st.Tab = tabTopics
	if a.steamData.setup == problemSetup {
		ctx, cancel := context.WithTimeout(ctx, readBudget)
		defer cancel()
		return &wire.ActionResult{
			View:  a.publicStoreHomeView(ctx, a.steamData, t, st, false),
			Toast: t.topics.deletedToast,
		}, nil
	}
	publicOnly := !a.steamData.hasKey()
	return &wire.ActionResult{
		View:  a.topicsTab(a.steamData, t, st, publicOnly),
		Toast: t.topics.deletedToast,
	}, nil
}
