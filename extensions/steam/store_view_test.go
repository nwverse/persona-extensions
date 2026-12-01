package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func checkPublicStoreView(t *testing.T, v wire.View) {
	t.Helper()
	if err := wire.CheckView(&v); err != nil {
		t.Fatalf("wire.CheckView failed: %v", err)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	if err := exttest.CheckView(raw, false); err != nil {
		t.Fatalf("exttest.CheckView failed: %v", err)
	}
}

func startTimedPublicSteamHost(t *testing.T, f *fakeSteam, now func() time.Time, dir, cfg string) *exttest.Host {
	t.Helper()
	if dir != "" {
		t.Setenv("PERSONA_EXTENSION_DATA_DIR", dir)
	}
	return exttest.StartWith(t, manifest, serveSteam(t, &app{}, f.http, now), func(p *wire.InitializeParams) {
		p.Config = json.RawMessage(cfg)
		p.Hub.Locale = "en-US"
	})
}

func TestPublicStoreHomeAndSetupSubViewBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	h := startPublicSteamHost(t, f, &app{}, t.TempDir(), `{}`)

	cases := []struct {
		locale       string
		connectTitle string
		settingsPath string
		openSettings string
		setupBtn     string
		specialsSec  string
		topSellers   string
		playtimeHint string
	}{
		{
			locale:       "en-US",
			connectTitle: "Browse Steam Store · No account needed",
			settingsPath: "Settings › Extensions › Steam",
			openSettings: "Open Settings",
			setupBtn:     "Setup steps",
			specialsSec:  "Featured specials",
			topSellers:   "Top sellers",
			playtimeHint: "Always keep my total playtime private even if users can see my game details",
		},
		{
			locale:       "zh-Hans-CN",
			connectTitle: "免账号浏览 Steam 商店",
			settingsPath: "设置 › 扩展 › Steam",
			openSettings: "前往设置",
			setupBtn:     "查看获取步骤",
			specialsSec:  "精选特惠",
			topSellers:   "热销商品",
			playtimeHint: "即使在我公开游戏详情时，仍将我的总游戏时间设为私密",
		},
	}

	for _, tc := range cases {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			home := viewAnswer(t, h, nav)
			checkPublicStoreView(t, home)
			assertNoFields(t, home)

			// Landing page must be compact (Connect Card + Featured Specials + Top Sellers), never a 5-section doc wall.
			if len(home.Sections) != 3 {
				t.Fatalf("landing sections = %d, want 3", len(home.Sections))
			}
			if len(home.Sections[0].Items) != 5 {
				t.Fatalf("connect card items = %d, want 5 (header + open settings + setup + storage + refresh)", len(home.Sections[0].Items))
			}
			if home.Search == nil || home.Search.Action.ID != "search" {
				t.Fatalf("missing Store search bar: %+v", home.Search)
			}
			if !hasActionButton(home, openSettingsAction) || !hasActionButton(home, setupGuideAction) || !hasActionButton(home, storageAction) || !hasActionButton(home, "refresh") {
				t.Fatal("connect card missing Open Settings, Setup steps, Storage & cache, or Refresh button")
			}
			homeRaw, _ := json.Marshal(home)
			contains(t, string(homeRaw), tc.connectTitle, tc.settingsPath, tc.openSettings, tc.setupBtn, tc.specialsSec, tc.topSellers, "Synthetic Adventure", "-40%", "$3.99", "Zeta Rally", "$6.99")

			// Verify highlight rows include cover thumbnails and detail actions.
			specialRow := home.Sections[1].Items[0]
			if specialRow.Thumbnail == nil || specialRow.Thumbnail.Ref != appCapsuleRef(firstApp) {
				t.Fatalf("special row thumbnail = %+v, want %s", specialRow.Thumbnail, appCapsuleRef(firstApp))
			}
			if specialRow.Action == nil || specialRow.Action.ID != storeSection+"-game-"+appIDText(firstApp) {
				t.Fatalf("special row action = %+v", specialRow.Action)
			}

			// Navigate to on-demand Setup Guide sub-view and verify full guidance + links + Open Settings + Back button.
			guide := act(t, h, nav, home, setupGuideAction, nil)
			checkPublicStoreView(t, guide)
			assertNoFields(t, guide)
			if len(guide.Sections) != 5 {
				t.Fatalf("setup guide sub-view sections = %d, want 5", len(guide.Sections))
			}
			if !hasActionButton(guide, "back") || !hasActionButton(guide, openSettingsAction) || !hasActionButton(guide, "refresh") {
				t.Fatal("setup guide sub-view missing Back, Open Settings, or Refresh button")
			}
			for _, u := range []string{steamProfileSelfURL, steamAPIKeyURL, steamPrivacyURL} {
				if !hasLink(guide, u) {
					t.Errorf("setup guide sub-view missing official link %s", u)
				}
			}
			guideRaw, _ := json.Marshal(guide)
			contains(t, string(guideRaw), tc.settingsPath, tc.playtimeHint, "localhost")

			// Navigate back to Public Store Home.
			backView := act(t, h, nav, guide, "back", nil)
			checkPublicStoreView(t, backView)
			assertNoFields(t, backView)
			if len(backView.Sections) != 3 || backView.Search == nil {
				t.Fatalf("back from setup guide returned unexpected layout: sections=%d search=%v", len(backView.Sections), backView.Search)
			}
		})
	}

	for _, path := range []string{vanityPath, playerPath, ownedPath, recentPath, wishlistPath} {
		if f.hit(path) != 0 {
			t.Errorf("unconfigured Store home unexpectedly called account endpoint %s", path)
		}
	}
}

func TestPublicStoreSearchFlowBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	f.handle(storeSearchAPIPath, func(w http.ResponseWriter, r *http.Request) {
		term := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("term")))
		switch term {
		case "synthetic":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total": 3,
				"items": []map[string]any{
					{
						"type":       "app",
						"id":         firstApp,
						"name":       "Synthetic Adventure",
						"tiny_image": fmt.Sprintf("https://%s/store_item_assets/steam/apps/%d/capsule_231x87.jpg?t=123", assetCDNHost, firstApp),
						"price":      map[string]any{"currency": "USD", "initial": 1999, "final": 999},
					},
					{
						"type":       "app",
						"id":         thirdApp,
						"name":       "Synthetic Free Edition",
						"tiny_image": fmt.Sprintf("https://%s/store_item_assets/steam/apps/%d/capsule_231x87.jpg", assetCDNHost, thirdApp),
						"price":      map[string]any{"currency": "USD", "initial": 0, "final": 0},
					},
					{
						"type":  "bundle",
						"id":    999999,
						"name":  "Ignored Bundle",
						"price": false,
					},
				},
			})
		case "empty":
			_ = json.NewEncoder(w).Encode(map[string]any{"total": 0, "items": []any{}})
		default:
			http.Error(w, "upstream error", http.StatusServiceUnavailable)
		}
	})
	h := startPublicSteamHost(t, f, &app{}, t.TempDir(), `{}`)

	for _, tc := range []struct {
		locale   string
		freeText string
		noMatch  string
		clearBtn string
		errTitle string
	}{
		{"en-US", "Free to play", "No Steam Store games matched this search.", "Clear search", "Steam Store search is temporarily unavailable."},
		{"zh-Hans-CN", "免费游玩", "未找到匹配的 Steam 商店游戏。", "清除搜索", "Steam 商店搜索暂不可用。"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			home := viewAnswer(t, h, nav)
			checkPublicStoreView(t, home)

			// 1. Matching search returns rows with cover art, formatted prices, discount/free badges, and ignores bundles.
			matched := act(t, h, nav, home, "search", map[string]string{"q": "synthetic"})
			checkPublicStoreView(t, matched)
			assertNoFields(t, matched)
			if len(matched.Sections) != 2 {
				t.Fatalf("search results view has %d sections, want 2 (connect card + results)", len(matched.Sections))
			}
			resItems := matched.Sections[1].Items
			if len(resItems) != 3 { // 2 app rows + clear search button
				t.Fatalf("search results items = %d, want 3 (2 apps + clear button): %+v", len(resItems), resItems)
			}
			if resItems[0].Thumbnail == nil || resItems[0].Thumbnail.Ref != appCapsuleRef(firstApp) {
				t.Fatalf("first search row thumbnail = %+v", resItems[0].Thumbnail)
			}
			if resItems[0].Badge == nil || resItems[0].Badge.Text != "-50%" {
				t.Fatalf("first search row discount badge = %+v, want -50%%", resItems[0].Badge)
			}
			if resItems[0].Value != "$9.99" {
				t.Fatalf("first search row price = %q, want $9.99", resItems[0].Value)
			}
			if resItems[1].Value != tc.freeText {
				t.Fatalf("second search row price = %q, want %q", resItems[1].Value, tc.freeText)
			}
			rawMatched, _ := json.Marshal(matched)
			if strings.Contains(string(rawMatched), "Ignored Bundle") {
				t.Fatal("non-app bundle entry leaked into Store search results")
			}

			// 2. Zero-result search shows clean empty state + Clear search button.
			zero := act(t, h, nav, matched, "search", map[string]string{"q": "empty"})
			checkPublicStoreView(t, zero)
			assertNoFields(t, zero)
			rawZero, _ := json.Marshal(zero)
			contains(t, string(rawZero), tc.noMatch, tc.clearBtn)
			if !hasActionButton(zero, storeClearSearchAction) {
				t.Fatal("zero-result search missing Clear search button")
			}

			// 3. Clear search returns to Featured Highlights.
			cleared := act(t, h, nav, zero, storeClearSearchAction, nil)
			checkPublicStoreView(t, cleared)
			if cleared.Search == nil || cleared.Search.Value != "" {
				t.Fatalf("clear search did not reset search value: %+v", cleared.Search)
			}
			if len(cleared.Sections) != 3 {
				t.Fatalf("clear search did not restore highlights sections: got %d", len(cleared.Sections))
			}

			// 4. Upstream search failure degrades gracefully without breaking Connect Card or Search.
			failed := act(t, h, nav, cleared, "search", map[string]string{"q": "boom"})
			checkPublicStoreView(t, failed)
			assertNoFields(t, failed)
			rawFailed, _ := json.Marshal(failed)
			contains(t, string(rawFailed), tc.errTitle)
			if !hasActionButton(failed, setupGuideAction) || failed.Search == nil {
				t.Fatal("search failure broke Connect Card or Search bar")
			}
		})
	}
}

func TestPublicStoreHighlightsCacheCappingAndGracefulDegradation(t *testing.T) {
	t.Run("cache TTL, capping, deduplication and stale fallback", func(t *testing.T) {
		f := newFakeSteam(t, time.Second)
		now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		var clockMu sync.Mutex
		clock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		advance := func(d time.Duration) {
			clockMu.Lock()
			now = now.Add(d)
			clockMu.Unlock()
		}

		// Return 10 specials + 1 bundle + overlapping top sellers to test capping & unique keys.
		specials := make([]map[string]any, 0, 11)
		specials = append(specials, map[string]any{"id": 999, "type": 2, "name": "Skipped Bundle", "final_price": 100, "currency": "USD"})
		for i := range 10 {
			id := firstApp + uint32(i)
			specials = append(specials, map[string]any{
				"id": id, "type": 0, "name": fmt.Sprintf("Special Game %02d", i),
				"discounted": true, "discount_percent": 25, "original_price": 2000, "final_price": 1500, "currency": "USD",
			})
		}
		f.handle(featuredCategoriesPath, func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"specials":    map[string]any{"items": specials},
				"top_sellers": map[string]any{"items": specials[:8]},
			})
		})

		h := startTimedPublicSteamHost(t, f, clock, t.TempDir(), `{}`)
		nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en-US"}

		// First load hits featuredcategories once.
		v1 := viewAnswer(t, h, nav)
		checkPublicStoreView(t, v1)
		if f.hit(featuredCategoriesPath) != 1 {
			t.Fatalf("hits after first render = %d, want 1", f.hit(featuredCategoriesPath))
		}
		if len(v1.Sections[1].Items) != featuredCategoryLimit {
			t.Fatalf("specials capped count = %d, want %d", len(v1.Sections[1].Items), featuredCategoryLimit)
		}
		if len(v1.Sections[2].Items) != featuredCategoryLimit {
			t.Fatalf("top sellers capped count = %d, want %d", len(v1.Sections[2].Items), featuredCategoryLimit)
		}
		raw1, _ := json.Marshal(v1)
		if strings.Contains(string(raw1), "Skipped Bundle") {
			t.Fatal("bundle entry should not appear in highlights")
		}

		// A second load inside the one-hour TTL serves from cache.
		advance(10 * time.Minute)
		v2 := viewAnswer(t, h, nav)
		checkPublicStoreView(t, v2)
		if f.hit(featuredCategoriesPath) != 1 {
			t.Fatalf("hits within TTL = %d, want 1", f.hit(featuredCategoriesPath))
		}

		// After TTL expires, Steam outage serves labeled stale cache cleanly.
		advance(time.Hour)
		f.reply(featuredCategoriesPath, http.StatusServiceUnavailable, "down")
		v3 := viewAnswer(t, h, nav)
		checkPublicStoreView(t, v3)
		raw3, _ := json.Marshal(v3)
		contains(t, string(raw3), "Special Game 00", english.stale)
		waitForCache(t, func() bool {
			v := viewAnswer(t, h, nav)
			raw, _ := json.Marshal(v)
			return strings.Contains(string(raw), english.message(problemNetwork, true))
		})
		if f.hit(featuredCategoriesPath) != 2 {
			t.Fatalf("hits after TTL expiry = %d, want 2", f.hit(featuredCategoriesPath))
		}
	})

	t.Run("cold failure degrades gracefully without breaking Connect Card or Search", func(t *testing.T) {
		f := newFakeSteam(t, time.Second)
		f.reply(featuredCategoriesPath, http.StatusGatewayTimeout, "timeout")
		h := startPublicSteamHost(t, f, &app{}, t.TempDir(), `{}`)

		for _, tc := range []struct {
			locale    string
			emptyHint string
			retryBtn  string
		}{
			{"en-US", "Steam Store highlights are temporarily unavailable.", "Retry"},
			{"zh-Hans-CN", "Steam 商店精选暂不可用", "重试"},
		} {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			v := viewAnswer(t, h, nav)
			checkPublicStoreView(t, v)
			assertNoFields(t, v)
			if len(v.Sections) != 2 {
				t.Fatalf("%s cold-failure sections = %d, want 2 (connect card + fallback)", tc.locale, len(v.Sections))
			}
			if v.Search == nil || !hasActionButton(v, setupGuideAction) || !hasActionButton(v, "refresh") {
				t.Fatalf("%s cold failure broke Connect Card or Search", tc.locale)
			}
			raw, _ := json.Marshal(v)
			contains(t, string(raw), tc.emptyHint, tc.retryBtn)

			// Search must still succeed even while highlights are failing!
			searched := act(t, h, nav, v, "search", map[string]string{"q": "synthetic"})
			checkPublicStoreView(t, searched)
			rawSearch, _ := json.Marshal(searched)
			contains(t, string(rawSearch), "Synthetic Adventure", "$3.99")
		}
	})
}

func TestPublicStoreGameDetailAndLocalPriceTargetsBilingual(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	f.handle(appDetailsPath, func(w http.ResponseWriter, r *http.Request) {
		cc := strings.ToUpper(r.URL.Query().Get("cc"))
		currency := storeCurrency(cc)
		formatted := "$3.99"
		if currency == "CNY" {
			formatted = "¥29.00"
		}
		finalPrice := 399
		origPrice := 699
		if currency == "CNY" {
			finalPrice = 2900
			origPrice = 5800
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			appIDText(firstApp): map[string]any{
				"success": true,
				"data": map[string]any{
					"steam_appid":       firstApp,
					"name":              "Synthetic Adventure",
					"short_description": "<b>Explore</b> an open-ended <i>synthetic</i> galaxy with friends.",
					"header_image":      fmt.Sprintf("https://%s/store_item_assets/steam/apps/%d/header.jpg?t=42", assetCDNHost, firstApp),
					"is_free":           false,
					"release_date":      map[string]any{"coming_soon": false, "date": "2026-05-01"},
					"platforms":         map[string]any{"windows": true, "mac": true, "linux": false},
					"price_overview": map[string]any{
						"currency":         currency,
						"initial":          origPrice,
						"final":            finalPrice,
						"discount_percent": 40,
						"final_formatted":  formatted,
					},
				},
			},
		})
	})

	dir := t.TempDir()
	h := startPublicSteamHost(t, f, &app{}, dir, `{"country_code":"CN"}`)

	for _, tc := range []struct {
		locale    string
		metBadge  string
		saveLabel string
		clearBtn  string
	}{
		{"en-US", "Target met", "Save target price", "Clear target price"},
		{"zh-Hans-CN", "已达目标价", "保存目标价", "清除目标价"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: tc.locale}
			home := viewAnswer(t, h, nav)
			checkPublicStoreView(t, home)

			// Search first so we can verify Back preserves the search query.
			searched := act(t, h, nav, home, "search", map[string]string{"q": "synthetic"})
			checkPublicStoreView(t, searched)

			// Open Store game detail sub-view.
			detail := act(t, h, nav, searched, storeSection+"-game-"+appIDText(firstApp), nil)
			checkPublicStoreView(t, detail)
			if detail.Title != "Synthetic Adventure" {
				t.Fatalf("detail title = %q, want Synthetic Adventure", detail.Title)
			}
			if !hasActionButton(detail, "back") {
				t.Fatal("Store detail view missing Back button")
			}
			if !hasLink(detail, storeLink(firstApp)) {
				t.Fatalf("Store detail view missing official Store link %s", storeLink(firstApp))
			}
			hasHero := false
			for _, item := range detail.Sections[0].Items {
				if item.Type == wire.ComponentImage && item.Src != nil && item.Src.Ref == appHeaderRef(firstApp) {
					hasHero = true
				}
			}
			if !hasHero {
				t.Fatal("Store detail view missing hero artwork component")
			}
			rawDetail, _ := json.Marshal(detail)
			contains(t, string(rawDetail), "Explore an open-ended synthetic galaxy with friends.", "¥29.00", "CN · CNY", "2026-05-01", tc.saveLabel)
			if strings.Contains(string(rawDetail), "<b>") {
				t.Fatal("short description did not strip HTML tags")
			}

			// Invalid price input is cleanly rejected.
			badParams := nav
			badParams.Action, badParams.State, badParams.Values = wishlistTargetSaveAction, detail.State, map[string]string{wishlistTargetPriceField: "0"}
			var badRes wire.ActionResult
			if err := h.Call("ui.action", badParams, &badRes); err == nil {
				t.Fatal("zero target price should be rejected")
			}

			// Save local target price (35.00 CNY >= 29.00 CNY -> immediately met!).
			saved := act(t, h, nav, detail, wishlistTargetSaveAction, map[string]string{wishlistTargetPriceField: "35"})
			checkPublicStoreView(t, saved)
			rawSaved, _ := json.Marshal(saved)
			contains(t, string(rawSaved), tc.metBadge, "35.00", tc.clearBtn)
			if !hasActionButton(saved, wishlistTargetClearAction) {
				t.Fatal("saved detail view missing Clear target price button")
			}

			// Back returns to the search results and preserves the query & shows target hint.
			backToSearch := act(t, h, nav, saved, "back", nil)
			checkPublicStoreView(t, backToSearch)
			if backToSearch.Search == nil || backToSearch.Search.Value != "synthetic" {
				t.Fatalf("back from detail lost search query: %+v", backToSearch.Search)
			}
			rawBack, _ := json.Marshal(backToSearch)
			contains(t, string(rawBack), "¥35.00")

			// Reopen detail and clear the local target price.
			reopened := act(t, h, nav, backToSearch, storeSection+"-game-"+appIDText(firstApp), nil)
			cleared := act(t, h, nav, reopened, wishlistTargetClearAction, nil)
			checkPublicStoreView(t, cleared)
			if hasActionButton(cleared, wishlistTargetClearAction) {
				t.Fatal("cleared detail view still has Clear target price button")
			}
		})
	}

	// Verify graceful detail fallback when /api/appdetails fails.
	f.reply(appDetailsPath, http.StatusServiceUnavailable, "unavailable")
	h2 := startPublicSteamHost(t, f, &app{}, t.TempDir(), `{}`)
	nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: "en-US"}
	home := viewAnswer(t, h2, nav)
	fallbackDetail := act(t, h2, nav, home, storeSection+"-game-"+appIDText(firstApp), nil)
	checkPublicStoreView(t, fallbackDetail)
	if fallbackDetail.Title != "Synthetic Adventure" || !hasLink(fallbackDetail, storeLink(firstApp)) || !hasActionButton(fallbackDetail, "back") {
		t.Fatalf("fallback detail view lost cached title, Store link, or Back button: title=%q", fallbackDetail.Title)
	}
	rawFallback, _ := json.Marshal(fallbackDetail)
	contains(t, string(rawFallback), english.storeUI.detailFallbackNote, "$3.99")
}

func TestPublicStoreServiceConcurrentRaceClean(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	f.reply(appDetailsPath, http.StatusOK, fmt.Sprintf(`{%q:{"success":true,"data":{"steam_appid":%d,"name":"Synthetic Adventure","short_description":"Race test"}}}`, appIDText(firstApp), firstApp))
	svc := newPublicStoreService(f.http, cacheEnv{now: time.Now})

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			r := svc.fetchHighlights(t.Context(), "US", "english", false)
			if r.Data == nil || len(r.Data.Specials) == 0 {
				t.Errorf("concurrent fetchHighlights returned %+v", r)
			}
		})
		wg.Go(func() {
			r := svc.fetchSearch(t.Context(), "synthetic", "US", "english", false)
			if r.Data == nil || len(r.Data.Items) == 0 {
				t.Errorf("concurrent fetchSearch returned %+v", r)
			}
		})
		wg.Go(func() {
			r := svc.fetchGameDetail(t.Context(), firstApp, "US", "english", false)
			if r.Data == nil || r.Data.Name != "Synthetic Adventure" {
				t.Errorf("concurrent fetchGameDetail returned %+v", r)
			}
		})
	}
	wg.Wait()

	// Public target scope isolates cleanly from real SteamID64 accounts.
	store := NewWishlistTargetStore(t.TempDir())
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	if err := store.Set(publicTargetScope, WishlistTarget{AppID: firstApp, Currency: "USD", MaxUnits: 1999, UpdatedAt: now}); err != nil {
		t.Fatalf("public target Set failed: %v", err)
	}
	if err := store.Set(fixtureID, WishlistTarget{AppID: firstApp, Currency: "USD", MaxUnits: 999, UpdatedAt: now}); err != nil {
		t.Fatalf("account target Set failed: %v", err)
	}
	pubTargets, err := store.List(publicTargetScope)
	if err != nil || len(pubTargets) != 1 || pubTargets[firstApp].MaxUnits != 1999 {
		t.Fatalf("public targets = %+v, err=%v", pubTargets, err)
	}
	acctTargets, err := store.List(fixtureID)
	if err != nil || len(acctTargets) != 1 || acctTargets[firstApp].MaxUnits != 999 {
		t.Fatalf("account targets = %+v, err=%v", acctTargets, err)
	}
	// Validate helper edge cases.
	if got := extractStoreAssetPath("https://shared.fastly.steamstatic.com/store_item_assets/steam/apps/570/header.jpg?t=1"); got != "store_item_assets/steam/apps/570/header.jpg" {
		t.Errorf("extractStoreAssetPath valid = %q", got)
	}
	for _, bad := range []string{"", "http://example.com/store_item_assets/steam/apps/570/header.jpg", "https://example.com/other/path.jpg", "https://example.com/store_item_assets/steam/apps/../etc/passwd.jpg"} {
		if got := extractStoreAssetPath(bad); got != "" {
			t.Errorf("extractStoreAssetPath(%q) = %q, want empty", bad, got)
		}
	}
	if !slices.Equal(strings.Split(formatStorePlatforms([]string{"windows", "macos", "linux"}), " · "), []string{"Windows", "macOS", "Linux"}) {
		t.Error("formatStorePlatforms mismatch")
	}
}

func TestOpenSettingsActionReturnsNativeURL(t *testing.T) {
	f := newFakeSteam(t, time.Second)
	h := startPublicSteamHost(t, f, &app{}, t.TempDir(), `{}`)

	for _, locale := range []string{"en-US", "zh-Hans-CN"} {
		t.Run(locale, func(t *testing.T) {
			nav := wire.UIParams{Contribution: extensionID, Size: wire.SizeFull, Placement: wire.PlacementNavPage, UIVersion: 12, Locale: locale}
			home := viewAnswer(t, h, nav)
			params := nav
			params.Action = openSettingsAction
			params.State = home.State

			var res wire.ActionResult
			if err := h.Call("ui.action", params, &res); err != nil {
				t.Fatalf("open_settings action failed: %v", err)
			}
			if res.OpenURL != "persona://settings/extensions/steam" || res.View != nil {
				t.Fatalf("open_settings returned %+v, want OpenURL=%q and View=nil", res, "persona://settings/extensions/steam")
			}
		})
	}
}
