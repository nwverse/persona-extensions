package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestWorkspaceFiveTabsAndPublicTierBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	dir := t.TempDir()
	// Pre-seed a met target on firstApp ($3.99 <= $5.00) and a playing backlog status so Overview stats & spotlight shine.
	requireStoreOK(t, NewWishlistTargetStore(dir).Set(fixtureID, WishlistTarget{
		AppID: firstApp, Currency: "USD", MaxUnits: 500, UpdatedAt: time.Now().UTC(),
	}))
	requireStoreOK(t, NewBacklogStore(dir).Set(fixtureID, firstApp, BacklogEntry{Status: BacklogPlaying}))

	h := startTestHost(t, f, fixtureID, "US", dir)

	for _, tc := range []struct {
		locale   string
		txt      *text
		wantTabs []string
	}{
		{"en-US", &english, []string{"Overview", "Library", "Wishlist", "Store", "Insights"}},
		{"zh-Hans-CN", &chinese, []string{"总览", "游戏库", "愿望单", "商店", "洞察"}},
	} {
		t.Run("configured/"+tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)
			assertNoPlayIconInView(t, "overview-"+tc.locale, &overview)
			if len(overview.State) >= 2048 {
				t.Fatalf("pageState too large: %d bytes", len(overview.State))
			}

			// Verify 5-tab segmented workspace bar.
			navSeg := overview.Sections[0].Items[0]
			if navSeg.Type != wire.ComponentSegmented || navSeg.Name != tabField || navSeg.Value != tabOverview || len(navSeg.Choices) != 5 {
				t.Fatalf("expected 5-tab segmented bar on overview, got %+v", navSeg)
			}
			for i, want := range tc.wantTabs {
				if navSeg.Choices[i].Title != want {
					t.Errorf("tab[%d] title = %q, want %q", i, navSeg.Choices[i].Title, want)
				}
			}

			// Verify 4 key stats on Overview (Recent 2w, Owned, Wishlist discounted, Playing) and Quick Actions strip.
			profileStats := overview.Sections[1].Items[1].Stats
			if len(profileStats) != 4 || profileStats[1].Value != "3" || profileStats[3].Value != "2" {
				t.Fatalf("unexpected overview 4-stat grid: %+v", profileStats)
			}
			for _, actionID := range []string{tonightAction, gameNewsAction, "refresh", storageAction} {
				if !hasActionButton(overview, actionID) {
					t.Errorf("overview missing quick action button %q", actionID)
				}
			}

			// Verify Wishlist Deals Spotlight strip + "View all wishlist" button switching to Wishlist tab.
			spotlight := overview.Sections[2]
			if spotlight.Title != tc.txt.overviewUI.dealsSpotlight || !hasActionButton(overview, openWishlistAction) {
				t.Fatalf("overview missing deals spotlight or view-all-wishlist button: %+v", spotlight)
			}
			fromSpotlight := act(t, h, nav, overview, openWishlistAction, nil)
			if fromSpotlight.Sections[0].Items[0].Value != tabWishlist {
				t.Fatalf("view-all-wishlist did not switch to wishlist tab: %+v", fromSpotlight.Sections[0].Items[0])
			}

			// Visit every one of the 5 tabs and validate wire conformance & no play icon.
			for _, tab := range []string{tabOverview, tabLibrary, tabWishlist, tabStore, tabInsights} {
				v := act(t, h, nav, overview, tabAction, map[string]string{tabField: tab})
				raw, _ := json.Marshal(v)
				if err := exttest.CheckView(raw, false); err != nil {
					t.Fatalf("tab %s failed exttest.CheckView: %v", tab, err)
				}
				assertNoPlayIconInView(t, "tab-"+tab+"-"+tc.locale, &v)
				if v.Sections[0].Items[0].Value != tab {
					t.Fatalf("tab switch to %s rendered active value %q", tab, v.Sections[0].Items[0].Value)
				}
				if len(v.State) >= 2048 {
					t.Fatalf("tab %s state exceeds 2048 bytes: %d", tab, len(v.State))
				}
			}

			// Invalid tab action is rejected cleanly.
			bad := nav
			bad.Action, bad.State, bad.Values = tabAction, overview.State, map[string]string{tabField: "bogus"}
			var extErr *ext.Error
			if err := h.Call("ui.action", bad, nil); !errors.As(err, &extErr) || extErr.Code != "invalid" {
				t.Fatalf("invalid tab action was accepted: %v", err)
			}
		})
	}

	// Public SteamID-only mode: 3-tab switcher (Overview / Wishlist / Store) with On Wishlist badges on Store tab.
	t.Run("public_steamid_only_3_tabs", func(t *testing.T) {
		fPub := newFakeSteam(t, time.Second)
		hPub := startPublicSteamHost(t, fPub, &app{}, t.TempDir(), fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID))
		for _, tc := range []struct {
			locale string
			txt    *text
		}{
			{"en-US", &english},
			{"zh-Hans-CN", &chinese},
		} {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			pubOverview := viewAnswer(t, hPub, nav)
			navSeg := pubOverview.Sections[0].Items[0]
			if navSeg.Type != wire.ComponentSegmented || len(navSeg.Choices) != 3 ||
				navSeg.Choices[0].Value != tabOverview || navSeg.Choices[1].Value != tabWishlist || navSeg.Choices[2].Value != tabStore {
				t.Fatalf("public mode should show 3 tabs (overview/wishlist/store), got %+v", navSeg)
			}
			pubStore := act(t, hPub, nav, pubOverview, tabAction, map[string]string{tabField: tabStore})
			raw, _ := json.Marshal(pubStore)
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("public store tab failed exttest.CheckView: %v", err)
			}
			contains(t, string(raw), tc.txt.storeUI.onWishlistBadge, "Synthetic Adventure")
			assertHidden(t, string(raw), tc.txt.storeUI.inLibraryBadge)
		}
		for _, path := range []string{vanityPath, playerPath, ownedPath, recentPath, achievementsPath, friendListPath} {
			if fPub.hit(path) != 0 {
				t.Errorf("public mode unexpectedly hit keyed endpoint %s", path)
			}
		}
	})
}

func TestLibraryMultiDimensionFiltersBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	games := []game{
		{AppID: 501, Name: "Playing Hero", PlaytimeForever: 300},
		{AppID: 502, Name: "Completed Classic", PlaytimeForever: 1200},
		{AppID: 503, Name: "Paused Tactics", PlaytimeForever: 180},
		{AppID: 504, Name: "Dropped Grind", PlaytimeForever: 90},
		{AppID: 505, Name: "Want Queued", PlaytimeForever: 0},
		{AppID: 506, Name: "Unmarked Gem", PlaytimeForever: 45},
	}
	payload, _ := json.Marshal(map[string]any{"response": map[string]any{"game_count": len(games), "games": games}})
	f.reply(ownedPath, http.StatusOK, string(payload))
	f.reply(recentPath, http.StatusOK, `{"response":{"total_count":0}}`)
	f.reply(wishlistPath, http.StatusOK, `{"response":{"items":[]}}`)

	dir := t.TempDir()
	store := NewBacklogStore(dir)
	requireStoreOK(t, store.Set(fixtureID, 501, BacklogEntry{Status: BacklogPlaying, Rating: 5, Tags: []string{"co-op", "rpg"}}))
	requireStoreOK(t, store.Set(fixtureID, 502, BacklogEntry{Status: BacklogCompleted, Rating: 4, Tags: []string{"rpg"}}))
	requireStoreOK(t, store.Set(fixtureID, 503, BacklogEntry{Status: BacklogPaused, Rating: 3, Tags: []string{"solo"}}))
	requireStoreOK(t, store.Set(fixtureID, 504, BacklogEntry{Status: BacklogDropped, Rating: 2}))
	requireStoreOK(t, store.Set(fixtureID, 505, BacklogEntry{Status: BacklogQueued}))
	// 506 is unmarked, unrated, no tags.

	h := startTestHost(t, f, fixtureID, "US", dir)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)
			lib := act(t, h, nav, overview, tabAction, map[string]string{tabField: tabLibrary})

			rowTitles := func(v wire.View) []string {
				rows := componentRows(v.Sections[1])
				titles := make([]string, len(rows))
				for i, r := range rows {
					titles[i] = r.Title
				}
				return titles
			}

			if len(rowTitles(lib)) != 6 {
				t.Fatalf("expected all 6 games initially, got %v", rowTitles(lib))
			}

			// Verify Rating filter segmented control: Rated (4 games) and 4★+ (2 games).
			rated := act(t, h, nav, lib, ratingFilterAction, map[string]string{ratingFilterField: ratingFilterRated})
			if len(rowTitles(rated)) != 4 {
				t.Fatalf("rated filter = %v, want 4 games", rowTitles(rated))
			}
			fourPlus := act(t, h, nav, rated, ratingFilterAction, map[string]string{ratingFilterField: ratingFilter4Plus})
			if got := rowTitles(fourPlus); !slices.Equal(got, []string{"Completed Classic", "Playing Hero"}) {
				t.Fatalf("4★+ filter = %v, want [Completed Classic, Playing Hero]", got)
			}

			// Backlog status filters via form submit (libraryFilterAction).
			for _, bf := range []struct {
				filter string
				want   []string
			}{
				{backlogFilterPlaying, []string{"Playing Hero"}},
				{backlogFilterCompleted, []string{"Completed Classic"}},
				{backlogFilterPaused, []string{"Paused Tactics", "Dropped Grind"}},
				{backlogFilterWant, []string{"Want Queued"}},
				{backlogFilterUnmarked, []string{"Unmarked Gem"}},
			} {
				filtered := act(t, h, nav, lib, libraryFilterAction, map[string]string{backlogFilterField: bf.filter})
				if got := rowTitles(filtered); !slices.Equal(got, bf.want) {
					t.Errorf("backlog_filter=%s got %v, want %v", bf.filter, got, bf.want)
				}
			}

			// Tag filter (combined with rating filter).
			byTag := act(t, h, nav, lib, libraryFilterAction, map[string]string{backlogFilterField: backlogFilterAll, tagFilterField: "rpg"})
			if got := rowTitles(byTag); !slices.Equal(got, []string{"Completed Classic", "Playing Hero"}) {
				t.Fatalf("tag=rpg got %v, want [Completed Classic, Playing Hero]", got)
			}
			byTagAndStatus := act(t, h, nav, byTag, libraryFilterAction, map[string]string{backlogFilterField: backlogFilterPlaying, tagFilterField: "rpg"})
			if got := rowTitles(byTagAndStatus); !slices.Equal(got, []string{"Playing Hero"}) {
				t.Fatalf("tag=rpg + playing got %v, want [Playing Hero]", got)
			}

			// Reset filters button restores all 6 games.
			reset := act(t, h, nav, byTagAndStatus, libraryFilterClear, nil)
			if len(rowTitles(reset)) != 6 {
				t.Fatalf("reset filters did not restore all 6 games: %v", rowTitles(reset))
			}

			// Reject invalid rating and backlog filter values.
			for _, badCall := range []struct {
				action string
				values map[string]string
			}{
				{ratingFilterAction, map[string]string{ratingFilterField: "5only"}},
				{backlogFilterAction, map[string]string{backlogFilterField: "unknown"}},
			} {
				req := nav
				req.Action, req.State, req.Values = badCall.action, lib.State, badCall.values
				var extErr *ext.Error
				if err := h.Call("ui.action", req, nil); !errors.As(err, &extErr) || extErr.Code != "invalid" {
					t.Errorf("expected invalid error for %s %v, got %v", badCall.action, badCall.values, err)
				}
			}
		})
	}

	// Verify tag choice field is omitted when user has no tags on any library game.
	t.Run("tag_filter_hidden_without_tags", func(t *testing.T) {
		hNoTags := startTestHost(t, f, fixtureID, "US", t.TempDir())
		nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en"}
		lib := act(t, hNoTags, nav, viewAnswer(t, hNoTags, nav), tabAction, map[string]string{tabField: tabLibrary})
		raw, _ := json.Marshal(lib.Sections[1])
		assertHidden(t, string(raw), `"name":"tag_filter"`)
	})
}

func TestTonightPickInteractiveSubViewBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	games := []game{
		{AppID: 601, Name: "Active Campaign", PlaytimeForever: 400, Playtime2Weeks: 90},
		{AppID: 602, Name: "Queued Backlog", PlaytimeForever: 0},
		{AppID: 603, Name: "Quick Arcade", PlaytimeForever: 25},
		{AppID: 604, Name: "Hidden Gem", PlaytimeForever: 55},
	}
	payload, _ := json.Marshal(map[string]any{"response": map[string]any{"game_count": len(games), "games": games}})
	f.reply(ownedPath, http.StatusOK, string(payload))
	f.reply(recentPath, http.StatusOK, `{"response":{"total_count":1,"games":[{"appid":601,"name":"Active Campaign","playtime_2weeks":90,"playtime_forever":400}]}}`)
	f.reply(wishlistPath, http.StatusOK, `{"response":{"items":[]}}`)

	dir := t.TempDir()
	store := NewBacklogStore(dir)
	requireStoreOK(t, store.Set(fixtureID, 601, BacklogEntry{Status: BacklogPlaying}))
	requireStoreOK(t, store.Set(fixtureID, 602, BacklogEntry{Status: BacklogQueued}))

	h := startTestHost(t, f, fixtureID, "US", dir)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)

			// Also verify Library tab exposes Tonight's Pick entry.
			lib := act(t, h, nav, overview, tabAction, map[string]string{tabField: tabLibrary})
			if lib.Sections[1].Link == nil || lib.Sections[1].Link.Action.ID != tonightAction {
				t.Fatalf("library tab missing Tonight's Pick link: %+v", lib.Sections[1].Link)
			}

			// Open Tonight's Pick from Overview.
			tp := act(t, h, nav, overview, tonightAction, nil)
			raw, _ := json.Marshal(tp)
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("tonight view failed exttest.CheckView: %v", err)
			}
			assertNoPlayIconInView(t, "tonight-"+tc.locale, &tp)
			if tp.Title != tc.txt.tonight.title {
				t.Fatalf("tonight title = %q, want %q", tp.Title, tc.txt.tonight.title)
			}

			// Default mood (continue) should rank Active Campaign #1.
			picks := componentRows(tp.Sections[1])
			if len(picks) != 3 || !strings.Contains(picks[0].Title, "Active Campaign") || picks[0].Thumbnail == nil {
				t.Fatalf("continue mood did not rank Active Campaign #1 with thumbnail: %+v", picks)
			}

			// Switch mood to Backlog -> Queued Backlog ranks #1.
			tp = act(t, h, nav, tp, tonightMoodAction, map[string]string{tonightMoodField: tonightMoodBacklog})
			picks = componentRows(tp.Sections[1])
			if len(picks) == 0 || !strings.Contains(picks[0].Title, "Queued Backlog") {
				t.Fatalf("backlog mood did not rank Queued Backlog #1: %+v", picks)
			}

			// Switch time budget to 30m and mood to Short -> Quick Arcade (25m <= 30m) ranks #1.
			tp = act(t, h, nav, tp, tonightBudgetAction, map[string]string{tonightBudgetField: tonightBudget30m})
			tp = act(t, h, nav, tp, tonightMoodAction, map[string]string{tonightMoodField: tonightMoodShort})
			picks = componentRows(tp.Sections[1])
			if len(picks) == 0 || !strings.Contains(picks[0].Title, "Quick Arcade") {
				t.Fatalf("30m + short mood did not rank Quick Arcade #1: %+v", picks)
			}

			// Switch time budget to 3h+ and mood to Fresh -> Hidden Gem (alphabetically before Quick Arcade, both tried < 2h and fitting budget) ranks #1.
			tp = act(t, h, nav, tp, tonightBudgetAction, map[string]string{tonightBudgetField: tonightBudget3h})
			tp = act(t, h, nav, tp, tonightMoodAction, map[string]string{tonightMoodField: tonightMoodFresh})
			picks = componentRows(tp.Sections[1])
			if len(picks) == 0 || !strings.Contains(picks[0].Title, "Hidden Gem") {
				t.Fatalf("fresh mood did not rank Hidden Gem #1: %+v", picks)
			}

			// Click top pick -> opens Game Detail -> Back returns to Tonight's Pick preserving 3h+ + Fresh!
			detail := act(t, h, nav, tp, picks[0].Action.ID, nil)
			if detail.Title != "Hidden Gem" {
				t.Fatalf("pick click opened %q, want Hidden Gem", detail.Title)
			}
			backToTonight := act(t, h, nav, detail, "back", nil)
			if backToTonight.Title != tc.txt.tonight.title ||
				backToTonight.Sections[0].Items[2].Value != tonightBudget3h ||
				backToTonight.Sections[0].Items[3].Value != tonightMoodFresh {
				t.Fatalf("back from game detail did not restore Tonight's Pick controls: %+v", backToTonight.Sections[0])
			}

			// Back again returns to Overview.
			backToOverview := act(t, h, nav, backToTonight, "back", nil)
			if backToOverview.Sections[0].Items[0].Value != tabOverview {
				t.Fatalf("back from Tonight's Pick did not return to overview: %+v", backToOverview.Sections[0])
			}
		})
	}
}

func TestConfiguredStoreTabOwnershipBadgesAndTargetsBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	// Owned games: firstApp (Synthetic Adventure). Wishlist: secondApp (Zeta Rally).
	// Store highlights: Specials has firstApp (owned), Top Sellers has secondApp (wishlisted) + unowned App 999.
	f.reply(ownedPath, http.StatusOK, fmt.Sprintf(`{"response":{"game_count":1,"games":[{"appid":%d,"name":"Synthetic Adventure","playtime_forever":120}]}}`, firstApp))
	f.reply(wishlistPath, http.StatusOK, fmt.Sprintf(`{"response":{"items":[{"appid":%d,"priority":1}]}}`, secondApp))
	f.handle(featuredCategoriesPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"specials": map[string]any{
				"items": []map[string]any{
					{"id": firstApp, "type": 0, "name": "Synthetic Adventure", "discounted": true, "discount_percent": 40, "original_price": 699, "final_price": 399, "currency": "USD"},
				},
			},
			"top_sellers": map[string]any{
				"items": []map[string]any{
					{"id": secondApp, "type": 0, "name": "Zeta Rally", "discounted": false, "discount_percent": 0, "original_price": 699, "final_price": 699, "currency": "USD"},
					{"id": 999, "type": 0, "name": "Brand New Release", "discounted": true, "discount_percent": 25, "original_price": 2000, "final_price": 1500, "currency": "USD"},
				},
			},
		})
	})
	f.handle(appDetailsPath, func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("appids")
		_, _ = fmt.Fprintf(w, `{%q:{"success":true,"data":{"steam_appid":%s,"name":"Zeta Rally","short_description":"Fast rally racing.","is_free":false,"price_overview":{"currency":"USD","initial":699,"final":699,"discount_percent":0,"final_formatted":"$6.99"}}}}`, id, id)
	})

	dir := t.TempDir()
	h := startTestHost(t, f, fixtureID, "US", dir)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)

			// Seed a library search query first to verify Store search is isolated from Library search.
			lib := act(t, h, nav, overview, tabAction, map[string]string{tabField: tabLibrary})
			lib = act(t, h, nav, lib, "search", map[string]string{"q": "Synthetic"})

			// Switch to Store tab.
			storeTab := act(t, h, nav, lib, tabAction, map[string]string{tabField: tabStore})
			raw, _ := json.Marshal(storeTab)
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("configured store tab failed exttest.CheckView: %v", err)
			}
			// firstApp should have "In Library", secondApp "On Wishlist", 999 "-25%".
			specialRow := storeTab.Sections[1].Items[0]
			if specialRow.Badge == nil || specialRow.Badge.Text != tc.txt.storeUI.inLibraryBadge {
				t.Fatalf("owned store item missing In Library badge: %+v", specialRow)
			}
			wishStoreRow := storeTab.Sections[2].Items[0]
			if wishStoreRow.Badge == nil || wishStoreRow.Badge.Text != tc.txt.storeUI.onWishlistBadge {
				t.Fatalf("wishlisted store item missing On Wishlist badge: %+v", wishStoreRow)
			}
			unownedRow := storeTab.Sections[2].Items[1]
			if unownedRow.Badge == nil || unownedRow.Badge.Text != "-25%" {
				t.Fatalf("unowned store item should keep discount badge -25%%: %+v", unownedRow)
			}

			// Search in Store tab and verify Library search stays intact.
			searched := act(t, h, nav, storeTab, "search", map[string]string{"q": "adventure"})
			sRaw, _ := json.Marshal(searched)
			contains(t, string(sRaw), "Synthetic Adventure", tc.txt.storeUI.inLibraryBadge)
			backToLib := act(t, h, nav, searched, tabAction, map[string]string{tabField: tabLibrary})
			if backToLib.Search == nil || backToLib.Search.Value != "Synthetic" {
				t.Fatalf("store search clobbered library search: %+v", backToLib.Search)
			}

			// Open Store detail for wishlisted secondApp and save account-scoped target price.
			detail := act(t, h, nav, storeTab, wishStoreRow.Action.ID, nil)
			dRaw, _ := json.Marshal(detail)
			if err := exttest.CheckView(dRaw, false); err != nil {
				t.Fatalf("configured store detail failed exttest.CheckView: %v", err)
			}
			contains(t, string(dRaw), tc.txt.storeUI.onWishlistBadge, tc.txt.storeUI.ownershipWishlistNote)
			saved := act(t, h, nav, detail, wishlistTargetSaveAction, map[string]string{wishlistTargetPriceField: "5.50"})
			if got, ok, err := NewWishlistTargetStore(dir).Get(fixtureID, secondApp); err != nil || !ok || got.MaxUnits != 550 {
				t.Fatalf("store detail did not save account-scoped target: %+v, ok=%t, err=%v", got, ok, err)
			}
			_ = act(t, h, nav, saved, wishlistTargetClearAction, nil)
		})
	}
}

func TestFriendsRadarClickableCoopOverlapViewBilingual(t *testing.T) {
	friendPublic := syntheticFriendID(1)
	friendPrivate := syntheticFriendID(2)
	key := "synthetic-friends-ui-key"

	client := newFriendsClient(t, key, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case friendListPath:
			sendFriendList(t, w, r, []string{friendPublic, friendPrivate})
		case playerPath:
			ids := r.URL.Query().Get("steamids")
			if ids == fixtureID {
				_, _ = fmt.Fprintf(w, `{"response":{"players":[{"steamid":%q,"personaname":"Self Player","communityvisibilitystate":3,"personastate":1}]}}`, fixtureID)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"players": []map[string]any{
				{"steamid": friendPublic, "personaname": "Coop Buddy", "communityvisibilitystate": 3, "personastate": 1, "gameid": appIDText(firstApp), "gameextrainfo": "Coop Quest"},
				{"steamid": friendPrivate, "personaname": "Private Pal", "communityvisibilitystate": 3, "personastate": 1},
			}}})
		case ownedPath:
			switch r.URL.Query().Get("steamid") {
			case fixtureID:
				sendFriendGames(w, []game{
					{AppID: firstApp, Name: "Coop Quest", PlaytimeForever: 240},
					{AppID: secondApp, Name: "Solo Story", PlaytimeForever: 100},
				})
			case friendPublic:
				sendFriendGames(w, []game{
					{AppID: firstApp, Name: "Coop Quest", PlaytimeForever: 180},
					{AppID: secondApp, Name: "Solo Story", PlaytimeForever: 50},
				})
			default:
				_, _ = fmt.Fprint(w, `{"response":{}}`)
			}
		case recentPath:
			_, _ = fmt.Fprint(w, `{"response":{"total_count":0}}`)
		case wishlistPath:
			_, _ = fmt.Fprint(w, `{"response":{"items":[]}}`)
		case storeBrowsePath:
			sendFriendCategories(w, []uint32{firstApp, secondApp}, map[uint32][]int{
				firstApp:  {1, 38}, // Multi-player, Online Co-op
				secondApp: {2},     // Single-player only -> excluded by coop_only
			})
		default:
			http.NotFound(w, r)
		}
	})

	h := startFriendsHost(t, client, key, "en", fmt.Sprintf(`{"steam_id":%q,"friends_radar_enabled":true}`, fixtureID), t.TempDir(), time.Now)

	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)
			radar := overview.Sections[len(overview.Sections)-1]
			if radar.Title != tc.txt.coopUI.friendsRadarTitle || len(radar.Items) != 2 {
				t.Fatalf("unexpected friends radar section: %+v", radar)
			}

			// Click public friend -> Shared Co-op Games sub-view lists Coop Quest (excludes single-player Solo Story).
			coopView := act(t, h, nav, overview, friendCoopPrefix+friendPublic, nil)
			raw, _ := json.Marshal(coopView)
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("coop view failed exttest.CheckView: %v", err)
			}
			assertNoPlayIconInView(t, "coop-"+tc.locale, &coopView)
			contains(t, string(raw), "Coop Buddy", "Coop Quest", "Online Co-op", tc.txt.coopUI.everyonePlayed)
			assertHidden(t, string(raw), "Solo Story")

			// Click private friend -> graceful private library notice.
			privView := act(t, h, nav, overview, friendCoopPrefix+friendPrivate, nil)
			privRaw, _ := json.Marshal(privView)
			if err := exttest.CheckView(privRaw, false); err != nil {
				t.Fatalf("private friend coop view failed exttest.CheckView: %v", err)
			}
			contains(t, string(privRaw), "Private Pal", tc.txt.coopUI.privateLibrary)
		})
	}
}

func TestEnrichedGameDetailAchievementsAndSingleGameNewsBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	f.reply(achievementsPath, http.StatusOK, `{"playerstats":{"success":true,"gameName":"Synthetic Adventure","achievements":[
		{"apiname":"ACH_EASY_1","achieved":0,"unlocktime":0},
		{"apiname":"ACH_EASY_2","achieved":0,"unlocktime":0},
		{"apiname":"ACH_HIDDEN","achieved":0,"unlocktime":0},
		{"apiname":"ACH_DONE_OLD","achieved":1,"unlocktime":1700000000},
		{"apiname":"ACH_DONE_NEW","achieved":1,"unlocktime":1730000000}
	]}}`)
	f.reply(globalAchievementsPath, http.StatusOK, `{"achievementpercentages":{"achievements":[
		{"name":"ACH_EASY_1","percent":85.5},
		{"name":"ACH_EASY_2","percent":42.0},
		{"name":"ACH_HIDDEN","percent":65.0},
		{"name":"ACH_DONE_OLD","percent":90.0},
		{"name":"ACH_DONE_NEW","percent":12.3}
	]}}`)
	f.reply(keyAchievementSchema, http.StatusOK, `{"game":{"gameName":"Synthetic Adventure","availableGameStats":{"achievements":[
		{"name":"ACH_EASY_1","displayName":"First Steps","description":"Complete the tutorial","hidden":0},
		{"name":"ACH_EASY_2","displayName":"Explorer","description":"Visit 5 zones","hidden":0},
		{"name":"ACH_HIDDEN","displayName":"SECRET_SPOILER_NAME","description":"SECRET_SPOILER_DESC","hidden":1},
		{"name":"ACH_DONE_OLD","displayName":"Warmup","description":"Start a run","hidden":0},
		{"name":"ACH_DONE_NEW","displayName":"Boss Slayer","description":"Defeat the final boss","hidden":0}
	]}}}`)
	f.handle(newsForAppPath, func(w http.ResponseWriter, r *http.Request) {
		app := r.URL.Query().Get("appid")
		_, _ = fmt.Fprintf(w, `{"appnews":{"appid":%s,"newsitems":[
			{"gid":"9001","date":1731000000,"title":"Patch 2.1 Balance Update","feedname":"steam_community_announcements","contents":"<b>New raid</b> and fixes"},
			{"gid":"9002","date":1730500000,"title":"Hotfix 2.0.1","feedname":"steam_community_announcements","contents":"Crash fix"}
		]}}`, app)
	})

	h := startTestHost(t, f, fixtureID, "US", t.TempDir())
	for _, tc := range []struct {
		locale string
		txt    *text
	}{
		{"en-US", &english},
		{"zh-Hans", &chinese},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			overview := viewAnswer(t, h, nav)
			detail := act(t, h, nav, overview, "library-game-"+appIDText(firstApp), nil)
			raw, _ := json.Marshal(detail)
			if err := exttest.CheckView(raw, false); err != nil {
				t.Fatalf("enriched game detail failed exttest.CheckView: %v", err)
			}
			assertNoPlayIconInView(t, "detail-"+tc.locale, &detail)

			// Verify easiest locked + hidden protection + recent unlocked + single-game updates.
			contains(t, string(raw),
				tc.txt.achDetail.easiestLocked, "First Steps", "85.5%",
				tc.txt.achDetail.hiddenTitle, tc.txt.achDetail.hiddenDetail,
				tc.txt.achDetail.recentUnlocked, "Boss Slayer", "Warmup",
				"Patch 2.1 Balance Update", "Hotfix 2.0.1",
			)
			// Hidden locked achievement must NEVER leak spoiler name/desc; excerpt must stay hidden when summary toggle is off.
			assertHidden(t, string(raw), "SECRET_SPOILER_NAME", "SECRET_SPOILER_DESC", "New raid")
		})
	}

	// Verify graceful degradation when global rates, schema, and news fail.
	t.Run("graceful_degradation", func(t *testing.T) {
		fDeg := newFakeSteam(t, time.Second)
		fDeg.reply(globalAchievementsPath, http.StatusServiceUnavailable, "down")
		fDeg.reply(keyAchievementSchema, http.StatusServiceUnavailable, "down")
		fDeg.reply(gameAchievementsPath, http.StatusServiceUnavailable, "down")
		fDeg.reply(newsForAppPath, http.StatusServiceUnavailable, "down")
		hDeg := startTestHost(t, fDeg, fixtureID, "US", t.TempDir())
		nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en"}
		detail := act(t, hDeg, nav, viewAnswer(t, hDeg, nav), "library-game-"+appIDText(firstApp), nil)
		raw, _ := json.Marshal(detail)
		if err := exttest.CheckView(raw, false); err != nil {
			t.Fatalf("degraded game detail failed exttest.CheckView: %v", err)
		}
		contains(t, string(raw), "2 of 3 unlocked", english.noRecentNews, english.backlog.annotation)
	})
}

func TestEnrichedGameNewsPageSummaryToggleBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	f.handle(newsForAppPath, func(w http.ResponseWriter, r *http.Request) {
		app := r.URL.Query().Get("appid")
		_, _ = fmt.Fprintf(w, `{"appnews":{"appid":%s,"newsitems":[
			{"gid":"5001","date":1731000000,"title":"Major Expansion Patch","feedname":"steam_community_announcements","feedlabel":"Steam Announcements","contents":"<p>Added <b>co-op dungeon</b> and new weapons.</p>"}
		]}}`, app)
	})

	// When patch_notes_summary_enabled is true: rich news card includes cleaned plain-text excerpt.
	a := &app{}
	h := startInboxTestHost(t, f, a, time.Now, t.TempDir(), "zh-Hans", `"patch_notes_summary_enabled":true`)
	for _, locale := range []string{"en-US", "zh-Hans"} {
		nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: locale}
		overview := viewAnswer(t, h, nav)
		news := act(t, h, nav, overview, gameNewsAction, nil)
		raw, _ := json.Marshal(news)
		if err := exttest.CheckView(raw, false); err != nil {
			t.Fatalf("enriched news page failed exttest.CheckView: %v", err)
		}
		assertNoPlayIconInView(t, "news-"+locale, &news)
		if len(news.Sections) < 2 || len(news.Sections[1].Items) != 3 {
			t.Fatalf("expected news card with row + excerpt + link, got %+v", news.Sections)
		}
		row := news.Sections[1].Items[0]
		if row.Type != wire.ComponentRow || row.Thumbnail == nil || row.Thumbnail.Aspect != wire.ThumbnailAspectWide {
			t.Fatalf("news card missing wide capsule thumbnail: %+v", row)
		}
		contains(t, string(raw), "Major Expansion Patch", "Added co-op dungeon and new weapons.")
		assertHidden(t, string(raw), "<b>", "<p>")
	}
}
