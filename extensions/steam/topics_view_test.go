package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestTopicComposeURLMatchesManifestPrompts(t *testing.T) {
	raw, err := os.ReadFile("persona-extension.json")
	if err != nil {
		t.Fatalf("read persona-extension.json: %v", err)
	}
	var doc struct {
		Contributes struct {
			Prompts []struct {
				ID   string `json:"id"`
				Kind string `json:"kind"`
				Text string `json:"text"`
			} `json:"prompts"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse persona-extension.json: %v", err)
	}

	byID := make(map[string]struct {
		kind string
		text string
	}, len(doc.Contributes.Prompts))
	for _, p := range doc.Contributes.Prompts {
		byID[p.ID] = struct {
			kind string
			text string
		}{kind: p.Kind, text: p.Text}
	}

	for _, tc := range []struct {
		id   string
		text string
	}{
		{gameRecommendPromptID, gameRecommendPromptText},
		{libraryRecommendPromptID, libraryRecommendPromptText},
		{topicBuildPromptID, topicBuildPromptText},
		{topicRefreshPromptID, topicRefreshPromptText},
		{mahjongReviewPromptID, mahjongReviewPromptText},
	} {
		manifestPrompt, ok := byID[tc.id]
		if !ok {
			t.Fatalf("manifest missing quick prompt %q", tc.id)
		}
		if manifestPrompt.kind != "quick" {
			t.Errorf("manifest prompt %q kind = %q, want quick", tc.id, manifestPrompt.kind)
		}
		if tc.text != manifestPrompt.text {
			t.Fatalf("prompt %q text drifted from persona-extension.json:\n got: %q\nwant: %q", tc.id, tc.text, manifestPrompt.text)
		}

		built := topicComposeURL(tc.id, tc.text)
		want := "persona://compose?prompt=" + url.QueryEscape(tc.id) + "&text=" + url.QueryEscape(manifestPrompt.text)
		if built != want {
			t.Fatalf("topicComposeURL(%q) = %q, want %q", tc.id, built, want)
		}
		parsed, err := url.Parse(built)
		if err != nil {
			t.Fatalf("url.Parse(%q): %v", built, err)
		}
		if parsed.Scheme != "persona" || parsed.Host != "compose" ||
			parsed.Query().Get("prompt") != tc.id || parsed.Query().Get("text") != manifestPrompt.text {
			t.Fatalf("parsed compose URL mismatch: %+v", parsed)
		}
	}
}

func TestTopicsI18nFormatVerbsAndSegmentedLimits(t *testing.T) {
	verbRe := regexp.MustCompile(`%[#0\-+ ]*(?:\d+|\*)?(?:\.(?:\d+|\*))?[a-zA-Z%]`)
	verbs := func(s string) []string { return verbRe.FindAllString(s, -1) }

	// Segmented choice titles must be <= 12 runes for wire.CheckView.
	for name, tt := range map[string]topicsText{"en": english.topics, "zh": chinese.topics} {
		for _, label := range []string{tt.modeSections, tt.modeTables, tt.modeDrills, tt.modeSources} {
			if n := utf8.RuneCountInString(label); n == 0 || n > 12 {
				t.Errorf("%s segmented title %q has %d runes (must be 1..12)", name, label, n)
			}
		}
	}

	// Format verb sequences must match between en and zh-CN.
	pairs := []struct {
		name   string
		en, zh string
	}{
		{"countsFmt", english.topics.countsFmt, chinese.topics.countsFmt},
		{"updatedOn", english.topics.updatedOn, chinese.topics.updatedOn},
		{"libraryTilePlaytimeFmt", english.topics.libraryTilePlaytimeFmt, chinese.topics.libraryTilePlaytimeFmt},
		{"playtimeBadgeFmt", english.topics.playtimeBadgeFmt, chinese.topics.playtimeBadgeFmt},
		{"landingPlaytimeDetailFmt", english.topics.landingPlaytimeDetailFmt, chinese.topics.landingPlaytimeDetailFmt},
		{"patchStaleDetailFmt", english.topics.patchStaleDetailFmt, chinese.topics.patchStaleDetailFmt},
		{"wikiQueryBannerFmt", english.topics.wikiQueryBannerFmt, chinese.topics.wikiQueryBannerFmt},
		{"noTableMatches", english.topics.noTableMatches, chinese.topics.noTableMatches},
		{"tableTruncatedFmt", english.topics.tableTruncatedFmt, chinese.topics.tableTruncatedFmt},
		{"tableTagsFmt", english.topics.tableTagsFmt, chinese.topics.tableTagsFmt},
		{"drillPerItemFmt", english.topics.drillPerItemFmt, chinese.topics.drillPerItemFmt},
		{"drillDifficultyFmt", english.topics.drillDifficultyFmt, chinese.topics.drillDifficultyFmt},
		{"drillWrongTitle", english.topics.drillWrongTitle, chinese.topics.drillWrongTitle},
	}
	for _, p := range pairs {
		if gotEN, gotZH := verbs(p.en), verbs(p.zh); !slices.Equal(gotEN, gotZH) {
			t.Errorf("%s format verbs differ: en=%v zh=%v", p.name, gotEN, gotZH)
		}
	}
}

func findTileByKey(v wire.View, gridKey, tileKey string) *wire.Tile {
	grid := findComponentByKey(v, gridKey)
	if grid == nil || grid.Type != wire.ComponentGrid {
		return nil
	}
	for i := range grid.Tiles {
		if grid.Tiles[i].Key == tileKey {
			return &grid.Tiles[i]
		}
	}
	return nil
}

func TestTopicsHubGalleryDeduplicationAndLandingBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	dir := t.TempDir()
	now, _ := syntheticClock()
	a := &app{}
	cfg := fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID)
	h := startCacheHost(t, a, f.http, f.key, dir, cfg, now)

	// Warm library & recent caches via Overview first, then snapshot network hits so Topics stays 100% local.
	navEN := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en-US"}
	overview := viewAnswer(t, h, navEN)
	if overview.Tabs == nil || len(overview.Tabs.Items) != 6 {
		t.Fatalf("expected 6 tabs in configured mode, got %+v", overview.Tabs)
	}

	playerHits := f.hit(playerPath)
	ownedHits := f.hit(ownedPath)
	recentHits := f.hit(recentPath)
	newsHits := f.hit(newsForAppPath)

	for _, tc := range []struct {
		locale string
		txt    *text
		spire  string
		mSoul  string
	}{
		{"en-US", &english, "Slay the Spire", "Mahjong Soul"},
		{"zh-Hans-CN", &chinese, "杀戮尖塔", "雀魂麻将"},
	} {
		t.Run("gallery_hub/"+tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			hub := act(t, h, nav, overview, tabAction, map[string]string{tabField: tabTopics})
			checkPublicStoreView(t, hub)
			assertNoPlayIconInView(t, "topics-gallery-"+tc.locale, &hub)
			if hub.Tabs == nil || hub.Tabs.Value != tabTopics || len(hub.Tabs.Items) != 6 {
				t.Fatalf("topics tab header mismatch: %+v", hub.Tabs)
			}
			// Legacy standalone tool row and plain-text showcase buttons must be removed.
			if findComponentByKey(hub, "topics-tool-mahjong") != nil ||
				findComponentByKey(hub, "topic-starter-646570") != nil ||
				findComponentByKey(hub, "topic-starter-1329410") != nil {
				t.Fatal("legacy top-level Mahjong tool row or plain-text showcase buttons should be removed")
			}
			for _, sec := range hub.Sections {
				if sec.Key == "topics-local-tools" {
					t.Fatal("legacy topics-local-tools section should be removed")
				}
			}

			// Gallery Section 1: Featured & built game hubs rendered as 16:9 cover tiles.
			featuredGrid := findComponentByKey(hub, "topics-featured-grid")
			if featuredGrid == nil || featuredGrid.Type != wire.ComponentGrid || featuredGrid.MaxColumns != 3 || len(featuredGrid.Tiles) != 2 {
				t.Fatalf("expected 3-col featured ComponentGrid with 2 tiles, got %+v", featuredGrid)
			}
			msTile := findTileByKey(hub, "topics-featured-grid", "topic-tile-1329410")
			if msTile == nil || msTile.Title != tc.mSoul || msTile.Image == nil || !strings.HasPrefix(msTile.Image.Ref, appHeaderRef(mahjongSoulAppID)) ||
				msTile.Action == nil || msTile.Action.ID != openTopicPrefix+"1329410" ||
				msTile.Badge == nil || msTile.Badge.Text != tc.txt.topics.mahjongTableBadge {
				t.Fatalf("unexpected Mahjong Soul gallery tile: %+v", msTile)
			}
			spireTile := findTileByKey(hub, "topics-featured-grid", "topic-tile-646570")
			if spireTile == nil || spireTile.Title != tc.spire || spireTile.Image == nil || !strings.HasPrefix(spireTile.Image.Ref, appHeaderRef(646570)) ||
				spireTile.Action == nil || spireTile.Action.ID != openTopicPrefix+"646570" {
				t.Fatalf("unexpected Slay the Spire gallery tile: %+v", spireTile)
			}

			// Gallery Section 2: Cached Steam library games as 16:9 cover tiles entering game landing page.
			libGrid := findComponentByKey(hub, "topics-library-grid")
			if libGrid == nil || libGrid.Type != wire.ComponentGrid || libGrid.MaxColumns != 3 {
				t.Fatalf("expected 3-col library ComponentGrid, got %+v", libGrid)
			}
			libTile := findTileByKey(hub, "topics-library-grid", "topic-lib-tile-"+appIDText(firstApp))
			if libTile == nil || libTile.Image == nil || !strings.HasPrefix(libTile.Image.Ref, appHeaderRef(firstApp)) ||
				libTile.Action == nil || libTile.Action.ID != openTopicPrefix+appIDText(firstApp) {
				t.Fatalf("expected cached library cover tile for firstApp, got %+v", libTile)
			}

			// Lightweight bottom custom AppID/URL form remains present.
			if findComponentByKey(hub, "topic-build-appid") == nil || findComponentByKey(hub, "topic-build-name") == nil ||
				findComponentByKey(hub, "topic-build-submit") == nil {
				t.Fatalf("missing custom AppID/game-name build form")
			}

			// Clicking an unbuilt featured game cover opens its immersive landing page (not an AI compose redirect).
			spireLanding := act(t, h, nav, hub, openTopicPrefix+"646570", nil)
			checkPublicStoreView(t, spireLanding)
			assertNoPlayIconInView(t, "spire-landing-"+tc.locale, &spireLanding)
			if len(spireLanding.Sections) == 0 || spireLanding.Sections[0].Link == nil || spireLanding.Sections[0].Link.Action.ID != "back" {
				t.Fatalf("unbuilt landing page missing compact Back SectionLink: %+v", spireLanding.Sections[0].Link)
			}
			if findComponentByKey(spireLanding, "topic-back") != nil {
				t.Fatal("legacy full-width topic-back button should be removed")
			}
			hero := findComponentByKey(spireLanding, "topic-hero-646570")
			if hero == nil || hero.Type != wire.ComponentImage || !hero.NoZoom || hero.Aspect != wire.ImageAspectWide ||
				hero.Src == nil || !strings.HasPrefix(hero.Src.Ref, appHeaderRef(646570)) {
				t.Fatalf("unbuilt landing missing wide NoZoom hero banner: %+v", hero)
			}
			build := findComponentByKey(spireLanding, "build-topic-646570")
			if build == nil || build.Subtitle != tc.txt.composeHint ||
				findComponentByKey(spireLanding, "topic-open-store-646570") == nil {
				t.Fatal("unbuilt landing missing AI build hint or store page action")
			}
			if findComponentByKey(spireLanding, "topic-open-game-646570") != nil {
				t.Fatal("unowned featured game landing should not show owned playtime detail row")
			}
			backHub := act(t, h, nav, spireLanding, "back", nil)
			checkPublicStoreView(t, backHub)
			if backHub.Tabs == nil || backHub.Tabs.Value != tabTopics {
				t.Fatalf("Back from unbuilt landing did not return to Topics Hub: %+v", backHub.Tabs)
			}

			// Clicking an owned cached library game cover opens its landing page WITH playtime badge & detail link.
			ownedLanding := act(t, h, nav, hub, openTopicPrefix+appIDText(firstApp), nil)
			checkPublicStoreView(t, ownedLanding)
			if findComponentByKey(ownedLanding, "topic-open-game-"+appIDText(firstApp)) == nil {
				t.Fatal("owned library game landing missing Open Playtime & Achievements action")
			}
		})
	}

	if f.hit(playerPath) != playerHits || f.hit(ownedPath) != ownedHits || f.hit(recentPath) != recentHits || f.hit(newsForAppPath) != newsHits {
		t.Fatal("Topics Hub unexpectedly triggered network calls")
	}

	// Clicking AI Build on an unbuilt game landing page persists ActiveTopicContext and opens exact compose URL.
	hubEN := act(t, h, navEN, overview, tabAction, map[string]string{tabField: tabTopics})
	spireLanding := act(t, h, navEN, hubEN, openTopicPrefix+"646570", nil)
	buildRes := actionResult(t, h, navEN, spireLanding, buildTopicPrefix+"646570", nil)
	wantBuildURL := topicComposeURL(topicBuildPromptID, topicBuildPromptText)
	if buildRes.OpenURL != wantBuildURL {
		t.Fatalf("landing build OpenURL = %q, want %q", buildRes.OpenURL, wantBuildURL)
	}
	ctxSaved, err := a.stores.topics.Context()
	if err != nil || ctxSaved == nil || ctxSaved.Kind != "topic_build" || ctxSaved.AppID != 646570 || ctxSaved.GameName != "Slay the Spire" {
		t.Fatalf("unexpected ActiveTopicContext after landing build: %+v, err=%v", ctxSaved, err)
	}

	// Custom form build supports both raw AppID and Steam Store URL + custom game name.
	customRes := actionResult(t, h, navEN, hubEN, topicBuildSubmitAction, map[string]string{
		topicBuildAppIDField: "https://store.steampowered.com/app/1329410/Mahjong_Soul/",
		topicBuildNameField:  "Mahjong Soul",
	})
	if customRes.OpenURL != wantBuildURL {
		t.Fatalf("custom build OpenURL = %q, want %q", customRes.OpenURL, wantBuildURL)
	}
	ctxSaved, err = a.stores.topics.Context()
	if err != nil || ctxSaved == nil || ctxSaved.Kind != "topic_build" || ctxSaved.AppID != 1329410 || ctxSaved.GameName != "Mahjong Soul" {
		t.Fatalf("unexpected ActiveTopicContext after custom build: %+v, err=%v", ctxSaved, err)
	}

	// Invalid AppID in custom form is cleanly rejected.
	badReq := navEN
	badReq.Action, badReq.State, badReq.Values = topicBuildSubmitAction, hubEN.State, map[string]string{topicBuildAppIDField: "not-an-appid"}
	var extErr *ext.Error
	if err := h.Call("ui.action", badReq, nil); !errors.As(err, &extErr) || extErr.Code != "invalid" {
		t.Fatalf("expected invalid error for bad AppID input, got %v", err)
	}

	// Seed a persisted topic for Slay the Spire (646570) and firstApp: verify deduplication across featured & library grids.
	spireName := "Slay the Spire"
	spireSub := "Deckbuilding roguelike reference"
	_, err = a.stores.topics.Upsert(GameTopicUpdate{
		AppID:    646570,
		GameName: &spireName,
		Subtitle: &spireSub,
		Sections: []TopicSection{{ID: "s1", Title: "Ironclad Basics", Kind: "builds", Markdown: "Focus on exhaust synergies."}},
		Tables:   []TopicTable{{ID: "t1", Title: "Boss Relics", Columns: []string{"Relic", "Effect"}, Rows: [][]string{{"Snecko Eye", "Draw 2"}}}},
		Drills:   []TopicDrill{{ID: "d1", Title: "Act 1 Pick", Prompt: "Pick a card", Choices: []string{"Pommel Strike", "Skip"}, AnswerIndex: 0}},
	}, now())
	if err != nil {
		t.Fatalf("seed spire topic: %v", err)
	}
	firstName := "Synthetic Adventure"
	_, err = a.stores.topics.Upsert(GameTopicUpdate{
		AppID:    firstApp,
		GameName: &firstName,
		Sections: []TopicSection{{ID: "s1", Title: "Start", Kind: "overview", Markdown: "Guide body."}},
	}, now().Add(time.Minute))
	if err != nil {
		t.Fatalf("seed firstApp topic: %v", err)
	}

	hubPop := act(t, h, navEN, overview, tabAction, map[string]string{tabField: tabTopics})
	checkPublicStoreView(t, hubPop)
	popFeatured := findComponentByKey(hubPop, "topics-featured-grid")
	if popFeatured == nil || len(popFeatured.Tiles) != 3 {
		t.Fatalf("expected 3 deduplicated tiles (firstApp, 646570, 1329410), got %+v", popFeatured)
	}
	savedSpireTile := findTileByKey(hubPop, "topics-featured-grid", "topic-tile-646570")
	if savedSpireTile == nil || savedSpireTile.Title != "Slay the Spire" ||
		savedSpireTile.Badge == nil || savedSpireTile.Badge.Text != english.topics.readyBadge ||
		savedSpireTile.Action == nil || savedSpireTile.Action.ID != openTopicPrefix+"646570" ||
		savedSpireTile.Value == "" {
		t.Fatalf("unexpected saved Slay the Spire tile: %+v", savedSpireTile)
	}
	contains(t, savedSpireTile.Subtitle, "1 sections · 1 tables · 1 drills")
	// firstApp is now in Featured & Built grid, so it must NOT duplicate in Library grid.
	if findTileByKey(hubPop, "topics-library-grid", "topic-lib-tile-"+appIDText(firstApp)) != nil {
		t.Fatal("saved topic firstApp should be deduplicated out of topics-library-grid")
	}

	// Public SteamID-only mode (no Web API key) exposes 4 tabs including Topics gallery with zero keyed requests.
	t.Run("public_mode_4_tabs", func(t *testing.T) {
		fPub := newFakeSteam(t, time.Second)
		pubDir := t.TempDir()
		aPub := &app{}
		hPub := startPublicSteamHost(t, fPub, aPub, pubDir, fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID))
		for _, loc := range []string{"en-US", "zh-Hans-CN"} {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: loc}
			pubOverview := viewAnswer(t, hPub, nav)
			if pubOverview.Tabs == nil || len(pubOverview.Tabs.Items) != 4 || pubOverview.Tabs.Items[3].Value != tabTopics {
				t.Fatalf("public mode should have 4 tabs ending with topics, got %+v", pubOverview.Tabs)
			}
			pubTopics := act(t, hPub, nav, pubOverview, tabAction, map[string]string{tabField: tabTopics})
			checkPublicStoreView(t, pubTopics)
			assertNoPlayIconInView(t, "public-topics-"+loc, &pubTopics)
			if findTileByKey(pubTopics, "topics-featured-grid", "topic-tile-1329410") == nil ||
				findTileByKey(pubTopics, "topics-featured-grid", "topic-tile-646570") == nil {
				t.Fatalf("public mode topics hub missing featured game cover tiles")
			}
			if findComponentByKey(pubTopics, "topics-library-grid") != nil {
				t.Fatal("public mode should not show Steam library gallery grid")
			}
		}
		for _, path := range []string{vanityPath, playerPath, ownedPath, recentPath, achievementsPath, friendListPath} {
			if fPub.hit(path) != 0 {
				t.Errorf("public mode topics unexpectedly hit keyed endpoint %s", path)
			}
		}
	})
}

func TestTopicDetailGuideWikiDrillsPatchAndDeleteBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	dir := t.TempDir()
	now, advance := syntheticClock()
	a := &app{}
	cfg := fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID)
	h := startCacheHost(t, a, f.http, f.key, dir, cfg, now)

	// Populate cached library/recent via initial overview so "Open Game Detail" is detected from cache.
	navEN := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en-US"}
	overview := viewAnswer(t, h, navEN)

	// Build a wide+tall table exceeding SDK limits (10 cols > 8, 105 rows > 100) to test graceful clamping & hint.
	wideCols := []string{"C1", "C2", "C3", "C4", "C5", "C6", "C7", "C8", "C9", "C10"}
	tallRows := make([][]string, 105)
	for i := range tallRows {
		tallRows[i] = []string{fmt.Sprintf("Item-%03d", i+1), "V2", "V3", "V4", "V5", "V6", "V7", "V8", "V9", "V10"}
	}
	tallRows[5][0] = "Snecko Eye Special"

	gameName := "Synthetic Adventure"
	subtitle := "Complete guide, searchable Wiki & drills"
	syncedAt := int64(1700000000)
	_, err := a.stores.topics.Upsert(GameTopicUpdate{
		AppID:            firstApp,
		GameName:         &gameName,
		Subtitle:         &subtitle,
		Tags:             []string{"roguelike", "deckbuilder"},
		LastSyncedNewsAt: &syncedAt,
		Modules:          []string{mahjongTrainerModule},
		Sections: []TopicSection{
			{ID: "intro", Title: "Core Mechanics", Kind: "overview", Markdown: "## Basics\n\nManage energy and draw order carefully."},
			{ID: "bosses", Title: "Boss Matchups", Kind: "tips", Markdown: "### Act 1\n\n- **Slime Boss**: split safely.\n- **Hexaghost**: scale fast."},
		},
		Tables: []TopicTable{
			{
				ID:      "relics",
				Title:   "Key Relics",
				Columns: []string{"Relic", "Rarity", "Note"},
				Rows: [][]string{
					{"Runic Pyramid", "Boss", "Retain hand each turn"},
					{"Bag of Prep", "Common", "Draw 2 turn 1"},
				},
				Tags: []string{"relics", "boss"},
			},
			{
				ID:      "wide-tall",
				Title:   "Full Card Index",
				Columns: wideCols,
				Rows:    tallRows,
			},
		},
		Drills: []TopicDrill{
			{
				ID:          "drill-1",
				Title:       "Act 1 Boss Relic",
				Prompt:      "Your deck has 0-cost attacks and a 3-cost finisher. What do you take?",
				Choices:     []string{"Runic Pyramid", "Snecko Eye", "Skip"},
				AnswerIndex: 0,
				Explanation: "Runic Pyramid holds combo pieces without randomizing 0-cost cards.",
				Difficulty:  "medium",
			},
			{
				ID:          "drill-2",
				Title:       "Pathing Decision",
				Prompt:      "You are at 18 HP before an Act 1 elite with a campfire next door.",
				Choices:     []string{"Upgrade Strike", "Rest at campfire"},
				AnswerIndex: 1,
				Explanation: "Surviving the elite fight preserves your run and secures a relic.",
				Difficulty:  "easy",
			},
		},
		Sources: []TopicSource{
			{Title: "Official Patch Notes", URL: "https://store.steampowered.com/news/app/100", Note: "Verified v2.3 balance changes"},
		},
	}, now())
	if err != nil {
		t.Fatalf("seed rich topic: %v", err)
	}

	// Seed local cached official news newer than topic.LastSyncedNewsAt (zero network fetch).
	newerNews := []gameNewsItem{{
		AppID: firstApp,
		GID:   "9001",
		Title: "Patch 2.4 Balance Update",
		Date:  syncedAt + 86400*10,
		URL:   "https://store.steampowered.com/news/app/100/view/9001",
	}}
	a.publicData.news.read(context.Background(), fmt.Sprintf("%d/true/false", firstApp), newsTTL, false, func(context.Context) (*[]gameNewsItem, problem) {
		return &newerNews, ""
	})

	newsHitsBefore := f.hit(newsForAppPath)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans-CN", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			hub := act(t, h, nav, overview, tabAction, map[string]string{tabField: tabTopics})
			detail := act(t, h, nav, hub, openTopicPrefix+appIDText(firstApp), nil)
			checkPublicStoreView(t, detail)
			assertNoPlayIconInView(t, "topic-detail-"+tc.locale, &detail)
			if len(detail.State) >= 2048 {
				t.Fatalf("topic detail state too large: %d", len(detail.State))
			}

			// Verify wide NoZoom hero, compact Back SectionLink, Patch Staleness Hint banner, and embedded Mahjong Showcase section.
			if len(detail.Sections) == 0 || detail.Sections[0].Link == nil || detail.Sections[0].Link.Action.ID != "back" {
				t.Fatalf("topic detail missing compact Back SectionLink: %+v", detail.Sections[0].Link)
			}
			if findComponentByKey(detail, "topic-back") != nil {
				t.Fatal("legacy full-width topic-back button should be removed")
			}
			hero := findComponentByKey(detail, "topic-hero-"+appIDText(firstApp))
			if hero == nil || hero.Type != wire.ComponentImage || !hero.NoZoom || hero.Aspect != wire.ImageAspectWide {
				t.Fatalf("topic detail missing wide NoZoom hero banner: %+v", hero)
			}
			staleRow := findComponentByKey(detail, "topic-patch-stale-"+appIDText(firstApp))
			if staleRow == nil || staleRow.Title != tc.txt.topics.patchStaleTitle || staleRow.Action == nil || staleRow.Action.ID != topicRefreshAction {
				t.Fatalf("missing patch staleness hint banner: %+v", staleRow)
			}
			contains(t, staleRow.Subtitle, "Patch 2.4 Balance Update")
			if refresh := findComponentByKey(detail, topicRefreshAction); refresh == nil || refresh.Subtitle != tc.txt.composeHint {
				t.Fatalf("missing AI refresh hint: %+v", refresh)
			}
			if findComponentByKey(detail, "topic-module-mahjong-"+appIDText(firstApp)) != nil {
				t.Fatal("legacy plain-text topic-module-mahjong row should be replaced by Mahjong showcase")
			}
			preview := findComponentByKey(detail, "topic-mahjong-preview")
			if preview == nil || preview.Type != wire.ComponentImage || !preview.NoZoom ||
				preview.Src == nil || !strings.HasPrefix(preview.Src.Ref, refMahjongBoard+":p:") {
				t.Fatalf("missing embedded Mahjong table preview image: %+v", preview)
			}
			if findComponentByKey(detail, "topic-mahjong-open-trainer") == nil ||
				findComponentByKey(detail, "topic-mahjong-open-analyzer") == nil {
				t.Fatal("missing Mahjong trainer / WWYD analyzer buttons in showcase section")
			}

			// 1. Guide/Sections mode: switch from section 0 to section 1.
			md0 := findComponentByKey(detail, "topic-section-md-"+appIDText(firstApp))
			if md0 == nil || md0.Type != wire.ComponentMarkdown || !strings.Contains(md0.Text, "Manage energy") {
				t.Fatalf("expected first section markdown, got %+v", md0)
			}
			sec1View := act(t, h, nav, detail, topicSelectSectionPrefix+"1", nil)
			checkPublicStoreView(t, sec1View)
			md1 := findComponentByKey(sec1View, "topic-section-md-"+appIDText(firstApp))
			if md1 == nil || !strings.Contains(md1.Text, "Slime Boss") {
				t.Fatalf("expected second section markdown after picker click, got %+v", md1)
			}

			// 2. Wiki Tables mode: verify SDK clamping (<=8 cols, <=100 rows) + truncation hint + keyword search via GameTopicStore.Get.
			tablesView := act(t, h, nav, sec1View, topicViewAction, map[string]string{topicViewField: topicViewTables})
			checkPublicStoreView(t, tablesView)
			if tablesView.Search == nil || tablesView.Search.Action.ID != topicSearchAction {
				t.Fatalf("wiki tables mode missing search bar: %+v", tablesView.Search)
			}
			wideTable := findComponentByKey(tablesView, "topic-table-1")
			if wideTable == nil || len(wideTable.Columns) != maxWireTableCols || len(wideTable.Rows) != maxWireTableRows {
				t.Fatalf("expected wide+tall table clamped to %dx%d, got %+v", maxWireTableCols, maxWireTableRows, wideTable)
			}
			tablesRaw, _ := json.Marshal(tablesView)
			contains(t, string(tablesRaw), fmt.Sprintf(tc.txt.topics.tableTruncatedFmt, 8, 10, 100, 105))

			// Search for "Snecko Eye" -> matches only the matching row in table 2!
			searched := act(t, h, nav, tablesView, topicSearchAction, map[string]string{"q": "Snecko Eye"})
			checkPublicStoreView(t, searched)
			matchedTable := findComponentByKey(searched, "topic-table-0")
			if matchedTable == nil || len(matchedTable.Rows) != 1 || matchedTable.Rows[0][0] != "Snecko Eye Special" {
				t.Fatalf("keyword search did not filter Wiki rows via GameTopicStore.Get: %+v", matchedTable)
			}
			if findComponentByKey(searched, "topic-wiki-clear") == nil {
				t.Fatal("missing clear search button on filtered Wiki tables")
			}

			// Search with no matches -> empty state.
			noMatch := act(t, h, nav, searched, topicSearchAction, map[string]string{"q": "zzz-nonexistent"})
			checkPublicStoreView(t, noMatch)
			if emptyComp := findComponentByKey(noMatch, "topic-tables-empty"); emptyComp == nil || !strings.Contains(emptyComp.Title, "zzz-nonexistent") {
				t.Fatalf("expected no-match empty state, got %+v", emptyComp)
			}

			// Clear search restores both tables.
			cleared := act(t, h, nav, noMatch, topicClearSearchAction, nil)
			checkPublicStoreView(t, cleared)
			if findComponentByKey(cleared, "topic-table-1") == nil {
				t.Fatal("clear search did not restore all Wiki tables")
			}

			// 3. Sources & Management mode: verify links, metadata, Open Store Page, Open Game Detail, and Delete button.
			sourcesView := act(t, h, nav, cleared, topicViewAction, map[string]string{topicViewField: topicViewSources})
			checkPublicStoreView(t, sourcesView)
			if !hasLink(sourcesView, "https://store.steampowered.com/news/app/100") {
				t.Fatal("sources mode missing reference HTTPS link")
			}
			if !hasActionButton(sourcesView, openStorePagePrefix+appIDText(firstApp)) ||
				!hasActionButton(sourcesView, librarySection+"-game-"+appIDText(firstApp)) ||
				!hasActionButton(sourcesView, topicDeleteAction) {
				t.Fatal("sources mode missing Open Store Page, Open Game Detail, or Delete Topic button")
			}
			srcRaw, _ := json.Marshal(sourcesView)
			contains(t, string(srcRaw), "roguelike · deckbuilder", mahjongTrainerModule, "Verified v2.3 balance changes")
		})
	}

	if f.hit(newsForAppPath) != newsHitsBefore {
		t.Fatal("patch staleness detection triggered unexpected network news fetch")
	}

	// Verify Interactive Drills answering, immediate feedback, Explanation, and persistence via RecordDrillAttempt.
	hub := act(t, h, navEN, overview, tabAction, map[string]string{tabField: tabTopics})
	detail := act(t, h, navEN, hub, openTopicPrefix+appIDText(firstApp), nil)
	drillsView := act(t, h, navEN, detail, topicViewAction, map[string]string{topicViewField: topicViewDrills})
	checkPublicStoreView(t, drillsView)

	// Answer Q1 wrongly (choice 1 instead of 0).
	advance(time.Minute)
	wrongRes := actionResult(t, h, navEN, drillsView, topicDrillAnswerPrefix+"1", nil)
	if wrongRes.View == nil || wrongRes.Toast != english.topics.drillWrongToast {
		t.Fatalf("unexpected wrong drill result: %+v", wrongRes)
	}
	checkPublicStoreView(t, *wrongRes.View)
	fbWrong := findComponentByKey(*wrongRes.View, "topic-drill-feedback")
	if fbWrong == nil || fbWrong.Title != fmt.Sprintf(english.topics.drillWrongTitle, "A") {
		t.Fatalf("wrong answer feedback mismatch: %+v", fbWrong)
	}
	expl1 := findComponentByKey(*wrongRes.View, "topic-drill-explanation-"+appIDText(firstApp))
	if expl1 == nil || !strings.Contains(expl1.Text, "randomizing 0-cost") {
		t.Fatalf("missing explanation after wrong answer: %+v", expl1)
	}
	stats1 := findComponentByKey(*wrongRes.View, "topic-drills-stats")
	if stats1 == nil || stats1.Stats[1].Value != "1" || stats1.Stats[2].Value != "0%" {
		t.Fatalf("unexpected drill stats after 1 wrong attempt: %+v", stats1)
	}

	// Advance to Q2 via Next button and answer correctly (choice 1).
	q2View := act(t, h, navEN, *wrongRes.View, topicDrillNextAction, nil)
	checkPublicStoreView(t, q2View)
	if findComponentByKey(q2View, "topic-drill-feedback") != nil {
		t.Fatal("advancing to Q2 should clear previous feedback")
	}
	advance(time.Minute)
	rightRes := actionResult(t, h, navEN, q2View, topicDrillAnswerPrefix+"1", nil)
	if rightRes.View == nil || rightRes.Toast != english.topics.drillCorrectToast {
		t.Fatalf("unexpected correct drill result: %+v", rightRes)
	}
	checkPublicStoreView(t, *rightRes.View)
	fbRight := findComponentByKey(*rightRes.View, "topic-drill-feedback")
	if fbRight == nil || fbRight.Title != english.topics.drillCorrectTitle {
		t.Fatalf("correct answer feedback mismatch: %+v", fbRight)
	}
	stats2 := findComponentByKey(*rightRes.View, "topic-drills-stats")
	if stats2 == nil || stats2.Stats[0].Value != "2 / 2" || stats2.Stats[1].Value != "2" || stats2.Stats[2].Value != "50%" {
		t.Fatalf("unexpected aggregate drill stats: %+v", stats2)
	}

	// Verify persistence in GameTopicStore.
	persisted, err := a.stores.topics.Get(firstApp, "")
	if err != nil || persisted == nil ||
		persisted.DrillStats["drill-1"].Attempts != 1 || persisted.DrillStats["drill-1"].Correct != 0 ||
		persisted.DrillStats["drill-2"].Attempts != 1 || persisted.DrillStats["drill-2"].Correct != 1 {
		t.Fatalf("drill stats not persisted as expected: %+v (err=%v)", persisted.DrillStats, err)
	}

	// Test Prev button and Refresh with AI loop (writes ActiveTopicContext with patch note and opens exact refresh URL).
	backQ1 := act(t, h, navEN, *rightRes.View, topicDrillPrevAction, nil)
	if s := findComponentByKey(backQ1, "topic-drills-stats"); s == nil || s.Stats[0].Value != "1 / 2" {
		t.Fatalf("prev drill did not return to Q1: %+v", s)
	}
	refreshRes := actionResult(t, h, navEN, backQ1, topicRefreshAction, nil)
	wantRefreshURL := topicComposeURL(topicRefreshPromptID, topicRefreshPromptText)
	if refreshRes.OpenURL != wantRefreshURL {
		t.Fatalf("refresh OpenURL = %q, want %q", refreshRes.OpenURL, wantRefreshURL)
	}
	refreshCtx, err := a.stores.topics.Context()
	if err != nil || refreshCtx == nil || refreshCtx.Kind != "topic_refresh" || refreshCtx.AppID != firstApp ||
		!strings.Contains(refreshCtx.Notes, "Patch 2.4 Balance Update") {
		t.Fatalf("unexpected topic_refresh ActiveTopicContext: %+v (err=%v)", refreshCtx, err)
	}

	// When LastSyncedNewsAt is already up to date with cached official news, the staleness banner must stay hidden.
	upToDateAt := syncedAt + 86400*10
	if _, err := a.stores.topics.Upsert(GameTopicUpdate{
		AppID:            firstApp,
		LastSyncedNewsAt: &upToDateAt,
	}, now()); err != nil {
		t.Fatalf("update LastSyncedNewsAt: %v", err)
	}
	freshDetail := act(t, h, navEN, hub, openTopicPrefix+appIDText(firstApp), nil)
	if findComponentByKey(freshDetail, "topic-patch-stale-"+appIDText(firstApp)) != nil {
		t.Fatal("patch staleness banner should not appear when LastSyncedNewsAt matches latest cached news")
	}

	// Test Delete Topic flow: removes topic from disk and returns to Topics Hub.
	sourcesView := act(t, h, navEN, backQ1, topicViewAction, map[string]string{topicViewField: topicViewSources})
	delRes := actionResult(t, h, navEN, sourcesView, topicDeleteAction, nil)
	if delRes.View == nil || delRes.Toast != english.topics.deletedToast {
		t.Fatalf("unexpected delete topic result: %+v", delRes)
	}
	checkPublicStoreView(t, *delRes.View)
	if delRes.View.Tabs == nil || delRes.View.Tabs.Value != tabTopics {
		t.Fatalf("delete topic did not return to Topics Hub: %+v", delRes.View.Tabs)
	}
	if findTileByKey(*delRes.View, "topics-featured-grid", "topic-tile-"+appIDText(firstApp)) != nil {
		t.Fatal("deleted topic firstApp should no longer appear in Featured & Built gallery")
	}
	if findTileByKey(*delRes.View, "topics-featured-grid", "topic-tile-1329410") == nil {
		t.Fatal("Topics Hub should still display built-in featured game cover tiles after delete")
	}
	afterDel, err := a.stores.topics.Get(firstApp, "")
	if err != nil || afterDel != nil {
		t.Fatalf("topic still exists after delete: %+v (err=%v)", afterDel, err)
	}
}

func TestTopicEntryPointsInGameDetailAndStoreDetailBilingual(t *testing.T) {
	mockStoreDetail := func(f *fakeSteam) {
		f.handle(appDetailsPath, func(w http.ResponseWriter, r *http.Request) {
			app := r.URL.Query().Get("appids")
			_ = json.NewEncoder(w).Encode(map[string]any{
				app: map[string]any{
					"success": true,
					"data": map[string]any{
						"steam_appid":       firstApp,
						"name":              "Synthetic Adventure",
						"short_description": "Fixture game detail for topic entry test.",
						"release_date":      map[string]any{"coming_soon": false, "date": "2026-01-10"},
						"platforms":         map[string]any{"windows": true},
						"price_overview":    map[string]any{"currency": "USD", "initial": 699, "final": 399, "discount_percent": 40, "final_formatted": "$3.99"},
					},
				},
			})
		})
	}
	f := newFakeSteam(t, time.Second)
	mockStoreDetail(f)
	dir := t.TempDir()
	now, _ := syntheticClock()
	a := &app{}
	cfg := fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID)
	h := startCacheHost(t, a, f.http, f.key, dir, cfg, now)

	id := appIDText(firstApp)
	wantBuildURL := topicComposeURL(topicBuildPromptID, topicBuildPromptText)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans-CN", &chinese},
	} {
		t.Run("before_topic_exists/"+tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)

			// 1. gameDetail has NoZoom hero and enters the immersive game hub landing page (open-topic-<id>), with Back returning to gameDetail.
			gd := act(t, h, nav, overview, recentSection+"-game-"+id, nil)
			checkPublicStoreView(t, gd)
			gdHero := findComponentByKey(gd, "hero-"+id)
			if gdHero == nil || !gdHero.NoZoom {
				t.Fatalf("gameDetail hero banner should have NoZoom=true: %+v", gdHero)
			}
			hubBtn := findComponentByKey(gd, "open-topic-"+id)
			if hubBtn == nil || hubBtn.Title != tc.txt.topics.openGameHubBtn || hubBtn.Action.ID != openTopicPrefix+id {
				t.Fatalf("gameDetail missing Open Game Topic Hub button: %+v", hubBtn)
			}
			landing := act(t, h, nav, gd, hubBtn.Action.ID, nil)
			checkPublicStoreView(t, landing)
			if findComponentByKey(landing, "topic-hero-"+id) == nil || findComponentByKey(landing, "build-topic-"+id) == nil {
				t.Fatal("gameDetail -> open-topic did not render immersive unbuilt landing page")
			}
			res := actionResult(t, h, nav, landing, buildTopicPrefix+id, nil)
			if res.OpenURL != wantBuildURL {
				t.Fatalf("landing build OpenURL = %q, want %q", res.OpenURL, wantBuildURL)
			}
			backGD := act(t, h, nav, landing, "back", nil)
			checkPublicStoreView(t, backGD)
			if findComponentByKey(backGD, "open-topic-"+id) == nil || findComponentByKey(backGD, "open-store-page-"+id) == nil {
				t.Fatal("Back from unbuilt landing did not return to gameDetail")
			}

			// 2. publicStoreGameDetailView has NoZoom hero and enters the immersive game hub landing page, with Back returning to store detail.
			sd := act(t, h, nav, gd, openStorePagePrefix+id, nil)
			checkPublicStoreView(t, sd)
			sdHero := findComponentByKey(sd, "store-hero-"+id)
			if sdHero == nil || !sdHero.NoZoom {
				t.Fatalf("store detail hero banner should have NoZoom=true: %+v", sdHero)
			}
			storeHubBtn := findComponentByKey(sd, "open-topic-"+id)
			if storeHubBtn == nil || storeHubBtn.Title != tc.txt.topics.openGameHubBtn || storeHubBtn.Action.ID != openTopicPrefix+id {
				t.Fatalf("store detail missing Open Game Topic Hub button: %+v", storeHubBtn)
			}
			landing2 := act(t, h, nav, sd, storeHubBtn.Action.ID, nil)
			checkPublicStoreView(t, landing2)
			res2 := actionResult(t, h, nav, landing2, buildTopicPrefix+id, nil)
			if res2.OpenURL != wantBuildURL {
				t.Fatalf("store detail landing build OpenURL = %q, want %q", res2.OpenURL, wantBuildURL)
			}
			backSD := act(t, h, nav, landing2, "back", nil)
			checkPublicStoreView(t, backSD)
			if findComponentByKey(backSD, "store-hero-"+id) == nil || findComponentByKey(backSD, "open-topic-"+id) == nil {
				t.Fatal("Back from unbuilt landing did not return to publicStoreGameDetailView")
			}
		})
	}

	// Save a topic for firstApp and verify both detail pages switch to "Open Topic" with clean Back navigation!
	name := "Synthetic Adventure"
	_, err := a.stores.topics.Upsert(GameTopicUpdate{
		AppID:    firstApp,
		GameName: &name,
		Sections: []TopicSection{{ID: "s1", Title: "Overview", Kind: "overview", Markdown: "Saved guide body."}},
	}, now())
	if err != nil {
		t.Fatalf("seed topic: %v", err)
	}

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans-CN", &chinese},
	} {
		t.Run("after_topic_exists/"+tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)

			// 1. gameDetail -> Open Topic -> Back returns to gameDetail.
			gd := act(t, h, nav, overview, recentSection+"-game-"+id, nil)
			openBtn := findComponentByKey(gd, "open-topic-"+id)
			if openBtn == nil || openBtn.Title != tc.txt.topics.openTopicBtn || openBtn.Action.ID != openTopicPrefix+id {
				t.Fatalf("gameDetail missing Open Topic button: %+v", openBtn)
			}
			td := act(t, h, nav, gd, openBtn.Action.ID, nil)
			checkPublicStoreView(t, td)
			if findComponentByKey(td, "topic-section-md-"+id) == nil {
				t.Fatal("Open Topic from gameDetail did not render topic content")
			}
			backGD := act(t, h, nav, td, "back", nil)
			checkPublicStoreView(t, backGD)
			if findComponentByKey(backGD, "open-topic-"+id) == nil || findComponentByKey(backGD, "open-store-page-"+id) == nil {
				t.Fatal("Back from Topic Detail did not return to gameDetail")
			}

			// 2. publicStoreGameDetailView -> Open Topic -> Back returns to publicStoreGameDetailView.
			sd := act(t, h, nav, gd, openStorePagePrefix+id, nil)
			storeOpenBtn := findComponentByKey(sd, "open-topic-"+id)
			if storeOpenBtn == nil || storeOpenBtn.Title != tc.txt.topics.openTopicBtn || storeOpenBtn.Action.ID != openTopicPrefix+id {
				t.Fatalf("store detail missing Open Topic button: %+v", storeOpenBtn)
			}
			td2 := act(t, h, nav, sd, storeOpenBtn.Action.ID, nil)
			checkPublicStoreView(t, td2)
			backSD := act(t, h, nav, td2, "back", nil)
			checkPublicStoreView(t, backSD)
			if findComponentByKey(backSD, "store-hero-"+id) == nil || findComponentByKey(backSD, "open-topic-"+id) == nil {
				t.Fatal("Back from Topic Detail did not return to publicStoreGameDetailView")
			}
		})
	}

	// Zero-account unconfigured public Store mode can also open saved topics from Store detail.
	t.Run("unconfigured_store_detail_open_topic", func(t *testing.T) {
		fZero := newFakeSteam(t, time.Second)
		mockStoreDetail(fZero)
		zDir := t.TempDir()
		aZero := &app{}
		hZero := startPublicSteamHost(t, fZero, aZero, zDir, `{}`)
		nm := "Synthetic Adventure"
		if _, err := aZero.stores.topics.Upsert(GameTopicUpdate{
			AppID:    firstApp,
			GameName: &nm,
			Sections: []TopicSection{{ID: "s1", Title: "Start", Kind: "overview", Markdown: "Zero-account guide."}},
		}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en-US"}
		home := viewAnswer(t, hZero, nav)
		sd := act(t, hZero, nav, home, storeSection+"-game-"+id, nil)
		td := act(t, hZero, nav, sd, openTopicPrefix+id, nil)
		checkPublicStoreView(t, td)
		if md := findComponentByKey(td, "topic-section-md-"+id); md == nil || !strings.Contains(md.Text, "Zero-account guide.") {
			t.Fatalf("zero-account store detail did not open topic detail: %+v", md)
		}
		backSD := act(t, hZero, nav, td, "back", nil)
		if findComponentByKey(backSD, "store-hero-"+id) == nil {
			t.Fatal("back from zero-account topic detail did not return to store detail")
		}
	})
}
