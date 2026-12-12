package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	pageSize                = 12
	recentSection           = "recent"
	librarySection          = "library"
	wishSection             = "wishlist"
	tabOverview             = "overview"
	tabLibrary              = "library"
	tabWishlist             = "wishlist"
	tabStore                = "store"
	tabInsights             = "insights"
	tabAction               = "tab"
	tabField                = "tab"
	topicsAction            = "open-topics"
	openWishlistAction      = "open-wishlist"
	openDiscoverAction      = "open-discover"
	wishFilterAction        = "wishlist-filter"
	wishFilterField         = "wishlist_filter"
	wishFilterAll           = "all"
	wishFilterDiscount      = "discounted"
	wishFilterTargetMet     = "target_met"
	wishFilterHasTarget     = "has_target"
	playStatusAction        = "play-status"
	playStatusField         = "play_status"
	ratingFilterAction      = "rating-filter"
	ratingFilterField       = "rating_filter"
	backlogFilterAction     = "backlog-filter"
	backlogFilterField      = "backlog_filter"
	tagFilterAction         = "tag-filter"
	tagFilterField          = "tag_filter"
	libraryFilterAction     = "library-filters-apply"
	libraryFilterClear      = "library-filters-clear"
	gameRecommendAction     = "game-recommend"
	gameNewsAction          = "game-news"
	newsPageLimit           = 5
	detailNewsLimit         = 3
	detailSupplementBudget  = 1500 * time.Millisecond
	detailLockedAchLimit    = 5
	detailUnlockedLimit     = 3
	dealsSpotlightLimit     = 4
	backlogStatusField      = "backlog_status"
	backlogRatingField      = "backlog_rating"
	backlogNoteField        = "backlog_note"
	backlogTagsField        = "backlog_tags"
	backlogEditToggleAction = "backlog-edit-toggle"
	recapAction             = "playtime-recap"
	recapPeriodAction       = "recap-period"
)

type pageState struct {
	Pushed             bool        `json:"pushed,omitempty"`
	Tab                string      `json:"tab,omitempty"`
	Query              string      `json:"query,omitempty"`
	StoreQuery         string      `json:"store_query,omitempty"`
	StoreCategory      string      `json:"store_cat,omitempty"`
	StorePlatform      string      `json:"store_plat,omitempty"`
	StoreTag           string      `json:"store_tag,omitempty"`
	StoreTab           string      `json:"store_tab,omitempty"`
	StoreRegions       bool        `json:"store_reg,omitempty"`
	StoreAboutFull     bool        `json:"store_about,omitempty"`
	EditBacklog        bool        `json:"edit_backlog,omitempty"`
	EditTarget         bool        `json:"edit_target,omitempty"`
	Sort               string      `json:"sort,omitempty"`
	PlayStatus         string      `json:"play_status,omitempty"`
	BacklogFilter      string      `json:"backlog_filter,omitempty"`
	RatingFilter       string      `json:"rating_filter,omitempty"`
	TagFilter          string      `json:"tag_filter,omitempty"`
	RecentPage         int         `json:"recent_page,omitempty"`
	LibraryPage        int         `json:"library_page,omitempty"`
	WishFilter         string      `json:"wishlist_filter,omitempty"`
	WishPage           int         `json:"wishlist_page,omitempty"`
	WatchPage          int         `json:"watch_page,omitempty"`
	WatchScope         string      `json:"watch_scope,omitempty"`
	SaleOpen           bool        `json:"sale_open,omitempty"`
	SaleCurrency       string      `json:"sale_currency,omitempty"`
	SaleBudget         uint32      `json:"sale_budget,omitempty"`
	SalePage           int         `json:"sale_page,omitempty"`
	AppID              uint32      `json:"appid,omitempty"`
	From               string      `json:"from,omitempty"`
	News               bool        `json:"news,omitempty"`
	SetupGuide         bool        `json:"setup_guide,omitempty"`
	Storage            bool        `json:"storage,omitempty"`
	Tonight            bool        `json:"tonight,omitempty"`
	TonightBudget      string      `json:"tonight_budget,omitempty"`
	TonightMood        string      `json:"tonight_mood,omitempty"`
	TonightBatch       int         `json:"tonight_batch,omitempty"`
	FriendCoopID       string      `json:"friend_coop_id,omitempty"`
	CoopPeers          []string    `json:"coop_peers,omitempty"`
	CoopPicking        bool        `json:"coop_picking,omitempty"`
	CoopPage           int         `json:"coop_page,omitempty"`
	CoopMode           string      `json:"coop_mode,omitempty"`
	BacklogAccount     string      `json:"backlog_account,omitempty"`
	TargetAccount      string      `json:"target_account,omitempty"`
	TargetCurrency     string      `json:"target_currency,omitempty"`
	Recap              recapPeriod `json:"recap,omitempty"`
	InsightsView       string      `json:"insights_view,omitempty"`
	TopicAppID         uint32      `json:"topic_appid,omitempty"`
	TopicView          string      `json:"topic_view,omitempty"`
	TopicSection       string      `json:"topic_sec,omitempty"`
	TopicQuery         string      `json:"topic_q,omitempty"`
	TopicDrillIdx      int         `json:"topic_drill,omitempty"`
	TopicDrillPick     int         `json:"topic_pick,omitempty"`
	Mahjong            bool        `json:"mj,omitempty"`
	MahjongMode        string      `json:"mj_mode,omitempty"`
	MahjongHand        string      `json:"mj_hand,omitempty"`
	MahjongPick        string      `json:"mj_pick,omitempty"`
	MahjongSeed        int64       `json:"mj_seed,omitempty"`
	MahjongAnalyzeHand string      `json:"mj_ah,omitempty"`
	MahjongAnalyzeVis  string      `json:"mj_av,omitempty"`
}

func (st *pageState) clearSubViews() {
	st.AppID = 0
	st.From = ""
	st.StoreTab = ""
	st.StoreRegions = false
	st.StoreAboutFull = false
	st.EditBacklog = false
	st.EditTarget = false
	st.WatchScope = ""
	st.News = false
	st.SetupGuide = false
	st.Storage = false
	st.Tonight = false
	st.TonightBatch = 0
	st.FriendCoopID = ""
	st.CoopPeers, st.CoopPicking, st.CoopPage, st.CoopMode = nil, false, 0, ""
	st.BacklogAccount = ""
	st.TargetAccount, st.TargetCurrency = "", ""
	st.TopicAppID = 0
	st.TopicView = ""
	st.TopicSection = ""
	st.TopicQuery = ""
	st.TopicDrillIdx = 0
	st.TopicDrillPick = 0
	st.Mahjong = false
	st.MahjongMode = ""
	st.MahjongHand = ""
	st.MahjongPick = ""
	st.MahjongSeed = 0
	st.MahjongAnalyzeHand = ""
	st.MahjongAnalyzeVis = ""
}

func validTab(tab string) bool {
	switch tab {
	case tabOverview, tabLibrary, tabWishlist, tabStore:
		return true
	default:
		return false
	}
}

func validBacklogFilter(v string) bool {
	switch v {
	case backlogFilterAll, backlogFilterPlaying, backlogFilterCompleted, backlogFilterPaused, backlogFilterWant, backlogFilterUnmarked:
		return true
	default:
		return false
	}
}

func validRatingFilter(v string) bool {
	switch v {
	case ratingFilterAll, ratingFilterRated, ratingFilter4Plus:
		return true
	default:
		return false
	}
}

func validWishFilter(v string) bool {
	switch v {
	case wishFilterAll, wishFilterDiscount, wishFilterTargetMet, wishFilterHasTarget:
		return true
	default:
		return false
	}
}

type snapshot struct {
	player      reading[player]
	recent      reading[gameList]
	library     reading[gameList]
	wishlist    reading[wishList]
	wishCountry string
}

func (d *steamData) snapshot(ctx context.Context, storeLanguage string, refresh, includeLibrary bool) snapshot {
	var s snapshot
	profile := d.account(ctx, presenceTTL, refresh)
	s.player = profile
	if _, issue := d.wishlistID(profile); issue != "" {
		return s
	}
	var reads sync.WaitGroup
	reads.Go(func() { s.recent = d.recentGames(ctx, profile, refresh) })
	reads.Go(func() { s.wishlist, s.wishCountry = d.wishlistWithCountry(ctx, profile, storeLanguage, refresh) })
	if includeLibrary {
		reads.Go(func() { s.library = d.ownedGames(ctx, profile, refresh) })
	}
	reads.Wait()
	return s
}

func (a *app) viewText(r *ext.UIRequest) *text {
	if r.Locale == "" {
		return textFor(a.locale)
	}
	return textFor(r.Locale)
}

func (a *app) viewQuery(value string) string {
	if a.client.key != "" {
		value = strings.ReplaceAll(value, a.client.key, "")
	}
	return cleanText(value, maxQueryRunes)
}

func (a *app) viewTagFilter(value string) string {
	if a.client.key != "" {
		value = strings.ReplaceAll(value, a.client.key, "")
	}
	return cleanText(value, maxBacklogTagRunes)
}

func (a *app) readState(r *ext.UIRequest, t *text) (pageState, error) {
	var st pageState
	if len(r.State) > 2048 || r.DecodeState(&st) != nil ||
		st.RecentPage < 0 || st.RecentPage > maxGames/pageSize ||
		st.LibraryPage < 0 || st.LibraryPage > maxGames/pageSize ||
		st.WatchPage < 0 || st.WatchPage > maxWishlistTargetsPerAccount/pageSize ||
		st.SalePage < 0 || st.SalePage > (maxWishlistItems+maxWishlistTargetsPerAccount)/pageSize ||
		st.WishPage < 0 || st.WishPage > maxWishlistItems/pageSize {
		return pageState{}, invalid(t.invalidPage)
	}

	subViews := 0
	if st.News {
		subViews++
	}
	if st.SetupGuide {
		subViews++
	}
	if st.Storage {
		subViews++
	}
	if st.Tonight {
		subViews++
	}
	if st.FriendCoopID != "" || st.CoopPicking || len(st.CoopPeers) > 0 {
		selection := st.coopSelection()
		args := coopOverlapArgs{FriendIDs: selection}
		if len(st.CoopPeers) >= maxGroupFriends || st.FriendCoopID == "" && len(st.CoopPeers) > 0 || len(selection) > 0 && !args.normalizeSelection() || st.CoopPage < 0 || st.CoopPage > maxGames/pageSize {
			return pageState{}, invalid(t.invalidPage)
		}
		subViews++
	}
	if st.AppID != 0 {
		if st.From != recentSection && st.From != librarySection && st.From != wishSection && st.From != storeSection && st.From != tonightSection {
			return pageState{}, invalid(t.invalidPage)
		}
		subViews++
	}
	if st.TopicAppID != 0 {
		subViews++
	}
	if st.Mahjong {
		subViews++
	}
	if subViews > 1 {
		return pageState{}, invalid(t.invalidPage)
	}

	if st.Tab == "" {
		st.Tab = tabOverview
		if a.steamData.setup == problemSetup {
			st.Tab = tabStore
		}
	}
	if !validTab(st.Tab) && st.Tab != tabTopics && st.Tab != tabInsights {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.Recap != "" && !slices.Contains(recapPeriods[:], st.Recap) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.InsightsView != "" && !validInsightsView(st.InsightsView) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.Sort == "" {
		st.Sort = sortPlaytime
	}
	if st.Sort != sortPlaytime && st.Sort != sortLastPlayed && st.Sort != sortName {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.PlayStatus == "" {
		st.PlayStatus = playStatusAll
	}
	if st.PlayStatus != playStatusAll && st.PlayStatus != playStatusPlayed && st.PlayStatus != playStatusUnplayed {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.BacklogFilter == "" {
		st.BacklogFilter = backlogFilterAll
	}
	if !validBacklogFilter(st.BacklogFilter) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.RatingFilter == "" {
		st.RatingFilter = ratingFilterAll
	}
	if !validRatingFilter(st.RatingFilter) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.WishFilter == "" {
		st.WishFilter = wishFilterAll
	}
	if !validWishFilter(st.WishFilter) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TonightBudget != "" && !validTonightBudget(st.TonightBudget) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TonightMood != "" && !validTonightMood(st.TonightMood) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TonightBatch < 0 || st.TonightBatch > 100 {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.StoreCategory == "" {
		st.StoreCategory = storeCatSpecials
	}
	if !validStoreCategory(st.StoreCategory) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.StorePlatform == "" {
		st.StorePlatform = storePlatformAll
	}
	if !validStorePlatform(st.StorePlatform) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.StoreTag == "" {
		st.StoreTag = storeTagAll
	}
	if !validStoreTag(st.StoreTag) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.AppID == 0 {
		st.From, st.BacklogAccount, st.TargetAccount, st.TargetCurrency = "", "", "", ""
		st.EditBacklog, st.EditTarget = false, false
	}
	if st.AppID == 0 || st.From == wishSection || st.From == storeSection {
		st.EditBacklog = false
	}
	if st.AppID == 0 || (st.From != wishSection && st.From != storeSection) {
		st.EditTarget = false
	}
	if st.AppID == 0 || st.From != storeSection {
		st.StoreTab = ""
		st.StoreRegions = false
		st.StoreAboutFull = false
	} else if st.StoreTab != "" && !validStoreTab(st.StoreTab) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TopicView != "" && !validTopicView(st.TopicView) {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TopicDrillIdx < 0 || st.TopicDrillIdx >= maxTopicDrills ||
		st.TopicDrillPick < 0 || st.TopicDrillPick > maxTopicChoices {
		return pageState{}, invalid(t.invalidPage)
	}
	if st.TopicAppID == 0 {
		st.TopicView, st.TopicSection, st.TopicQuery = "", "", ""
		st.TopicDrillIdx, st.TopicDrillPick = 0, 0
	}
	if st.MahjongMode != "" && !validMahjongMode(st.MahjongMode) {
		return pageState{}, invalid(t.invalidPage)
	}
	if !st.Mahjong {
		st.MahjongMode, st.MahjongHand, st.MahjongPick = "", "", ""
		st.MahjongSeed = 0
		st.MahjongAnalyzeHand, st.MahjongAnalyzeVis = "", ""
	}
	st.MahjongHand = cleanText(st.MahjongHand, 64)
	st.MahjongPick = cleanText(st.MahjongPick, 8)
	st.MahjongAnalyzeHand = cleanText(st.MahjongAnalyzeHand, 128)
	st.MahjongAnalyzeVis = cleanText(st.MahjongAnalyzeVis, 256)
	st.Query = a.viewQuery(st.Query)
	st.StoreQuery = a.viewQuery(st.StoreQuery)
	st.TopicQuery = a.viewQuery(st.TopicQuery)
	st.TopicSection = cleanText(st.TopicSection, maxTopicIDRunes)
	st.TagFilter = a.viewTagFilter(st.TagFilter)
	return st, nil
}

func pushPage(page pageState) *wire.ActionResult {
	page.Pushed = true
	return &wire.ActionResult{Push: &wire.Push{State: ext.EncodeState(page)}}
}

func (a *app) render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	ctx = withUIReqMeta(ctx, r)
	t := a.viewText(r)
	st, err := a.readState(r, t)
	if err != nil {
		return nil, err
	}
	view := a.page(ctx, t, st, false)
	a.prepareView(t, view)
	return view, nil
}

func (a *app) action(ctx context.Context, r *ext.UIRequest) (result *wire.ActionResult, err error) {
	ctx = withUIReqMeta(ctx, r)
	t := a.viewText(r)
	defer func() {
		if result != nil {
			a.prepareView(t, result.View)
		}
	}()
	st, err := a.readState(r, t)
	if err != nil {
		return nil, err
	}
	if a.ai.setupHint(t, r.Action) != "" {
		return &wire.ActionResult{OpenURL: steamSettingsURL}, nil
	}
	refresh := false
	switch r.Action {
	case openSettingsAction:
		return &wire.ActionResult{OpenURL: steamSettingsURL}, nil
	case gameRecommendAction:
		return &wire.ActionResult{OpenURL: topicComposeURL(gameRecommendPromptID, gameRecommendPromptText)}, nil
	case libraryRecommendAction:
		return &wire.ActionResult{OpenURL: topicComposeURL(libraryRecommendPromptID, libraryRecommendPromptText)}, nil
	case tabAction:
		tab := r.Values[tabField]
		if !validTab(tab) {
			return nil, invalid(t.invalidAction)
		}
		st.Tab = tab
		st.clearSubViews()
	case openWishlistAction:
		st.Tab = tabWishlist
		st.clearSubViews()
	case openDiscoverAction:
		st.Tab = tabStore
		st.clearSubViews()
	case topicsAction:
		return pushPage(pageState{Tab: tabTopics}), nil
	case wishFilterAction:
		wf := r.Values[wishFilterField]
		if !validWishFilter(wf) {
			return nil, invalid(t.invalidAction)
		}
		st.WishFilter, st.WishPage = wf, 0
	case "refresh":
		refresh = true
		if mode := r.Values[coopModeModelKey]; st.FriendCoopID != "" && validCoopMode(mode) {
			st.CoopMode = mode
		}
		if tab := r.Values[storeTabModelKey]; st.From == storeSection && validStoreTab(tab) {
			st.StoreTab = tab
		}
		if tab := r.Values[topicViewModelKey]; st.TopicAppID != 0 && validTopicView(tab) {
			st.TopicView = tab
		}
		if st.Tonight {
			if b := r.Values[tonightBudgetField]; validTonightBudget(b) {
				st.TonightBudget = b
			}
			if m := r.Values[tonightMoodField]; validTonightMood(m) {
				st.TonightMood = m
			}
		}
		if st.Tab == tabInsights && st.InsightsView == insightsViewRecap {
			if p := recapPeriod(r.Values[recapPeriodModelKey]); slices.Contains(recapPeriods[:], p) {
				st.Recap = p
			}
		}
	case "search":
		q := a.viewQuery(r.Values["q"])
		if a.steamData.setup == problemSetup {
			st.Query = q
		} else if st.Tab == tabStore {
			st.StoreQuery = q
		} else {
			st.Query = q
			st.LibraryPage = 0
		}
		st.clearSubViews()
	case storeClearSearchAction:
		if a.steamData.setup == problemSetup {
			st.Query = ""
		} else {
			st.StoreQuery = ""
		}
		st.StorePlatform = storePlatformAll
		st.StoreTag = storeTagAll
		st.clearSubViews()
	case storeClearFiltersAction:
		st.StorePlatform = storePlatformAll
		st.StoreTag = storeTagAll
		st.clearSubViews()
	case storeCategoryAction:
		cat := r.Values[storeCategoryField]
		if !validStoreCategory(cat) {
			return nil, invalid(t.invalidAction)
		}
		st.StoreCategory = cat
		st.clearSubViews()
	case storePlatformAction:
		plat := r.Values[storePlatformField]
		if !validStorePlatform(plat) {
			return nil, invalid(t.invalidAction)
		}
		st.StorePlatform = plat
		st.clearSubViews()
	case storeTagAction:
		tag := r.Values[storeTagField]
		if !validStoreTag(tag) {
			return nil, invalid(t.invalidAction)
		}
		st.StoreTag = tag
		st.clearSubViews()
	case storeTabAction:
		tab := r.Values[storeTabField]
		if st.AppID == 0 || st.From != storeSection || !validStoreTab(tab) {
			return nil, invalid(t.invalidAction)
		}
		st.StoreTab = tab
	case storeRegionalPricesAction:
		if st.AppID == 0 || st.From != storeSection {
			return nil, invalid(t.invalidAction)
		}
		st.StoreRegions = !st.StoreRegions
		st.StoreTab = storeTabOverview
	case storeAboutToggleAction:
		if st.AppID == 0 || st.From != storeSection {
			return nil, invalid(t.invalidAction)
		}
		st.StoreAboutFull = !st.StoreAboutFull
		st.StoreTab = storeTabAbout
	case backlogEditToggleAction:
		if st.AppID == 0 || st.From == wishSection || st.From == storeSection {
			return nil, invalid(t.invalidAction)
		}
		st.EditBacklog = !st.EditBacklog
	case wishlistTargetEditToggleAction:
		if st.AppID == 0 || (st.From != wishSection && st.From != storeSection) {
			return nil, invalid(t.invalidAction)
		}
		st.EditTarget = !st.EditTarget
		if st.From == storeSection {
			st.StoreTab = storeTabOverview
		}
	case setupGuideAction:
		st.clearSubViews()
		st.SetupGuide = true
	case storageAction:
		st.clearSubViews()
		st.Storage = true
	case clearCacheAction:
		if !st.Storage {
			return nil, invalid(t.invalidAction)
		}
		if err := a.clearCache(); err != nil {
			return nil, &ext.Error{Code: "cache_clear_failed", Message: t.storage.clearFailed}
		}
		return &wire.ActionResult{
			View:  a.storagePage(t, st, t.storage.clearedNotice),
			Toast: t.storage.clearedNotice,
		}, nil
	case tonightAction:
		st.clearSubViews()
		st.Tonight = true
		if st.TonightBudget == "" {
			st.TonightBudget = tonightBudget2h
		}
		if st.TonightMood == "" {
			st.TonightMood = tonightMoodContinue
		}
	case tonightBudgetAction:
		if !st.Tonight {
			return nil, invalid(t.invalidAction)
		}
		budget := r.Values[tonightBudgetField]
		if !validTonightBudget(budget) {
			return nil, invalid(t.invalidAction)
		}
		st.TonightBudget = budget
		st.TonightBatch = 0
	case tonightMoodAction:
		if !st.Tonight {
			return nil, invalid(t.invalidAction)
		}
		mood := r.Values[tonightMoodField]
		if !validTonightMood(mood) {
			return nil, invalid(t.invalidAction)
		}
		st.TonightMood = mood
		st.TonightBatch = 0
	case tonightShuffleAction:
		if !st.Tonight {
			return nil, invalid(t.invalidAction)
		}
		if b := r.Values[tonightBudgetField]; validTonightBudget(b) {
			st.TonightBudget = b
		}
		if m := r.Values[tonightMoodField]; validTonightMood(m) {
			st.TonightMood = m
		}
		st.TonightBatch = (st.TonightBatch + 1) % max(1, tonightPoolLimit/tonightViewLimit)
	case "sort":
		order := r.Values["order"]
		if order != sortPlaytime && order != sortLastPlayed && order != sortName {
			return nil, invalid(t.invalidAction)
		}
		if q, ok := r.Values["q"]; ok {
			st.Query = a.viewQuery(q)
		}
		st.Sort, st.LibraryPage = order, 0
	case playStatusAction:
		status := r.Values[playStatusField]
		if status != playStatusAll && status != playStatusPlayed && status != playStatusUnplayed {
			return nil, invalid(t.invalidAction)
		}
		if q, ok := r.Values["q"]; ok {
			st.Query = a.viewQuery(q)
		}
		st.PlayStatus, st.LibraryPage = status, 0
	case ratingFilterAction:
		rf := r.Values[ratingFilterField]
		if !validRatingFilter(rf) {
			return nil, invalid(t.invalidAction)
		}
		if q, ok := r.Values["q"]; ok {
			st.Query = a.viewQuery(q)
		}
		st.RatingFilter, st.LibraryPage = rf, 0
	case backlogFilterAction:
		bf := r.Values[backlogFilterField]
		if !validBacklogFilter(bf) {
			return nil, invalid(t.invalidAction)
		}
		st.BacklogFilter, st.LibraryPage = bf, 0
	case tagFilterAction:
		st.TagFilter, st.LibraryPage = a.viewTagFilter(r.Values[tagFilterField]), 0
	case libraryFilterAction:
		if bf, ok := r.Values[backlogFilterField]; ok {
			if bf == "" {
				bf = backlogFilterAll
			}
			if !validBacklogFilter(bf) {
				return nil, invalid(t.invalidAction)
			}
			st.BacklogFilter = bf
		}
		if tf, ok := r.Values[tagFilterField]; ok {
			st.TagFilter = a.viewTagFilter(tf)
		}
		st.LibraryPage = 0
	case libraryFilterClear:
		st.Query = ""
		st.PlayStatus = playStatusAll
		st.BacklogFilter = backlogFilterAll
		st.RatingFilter = ratingFilterAll
		st.TagFilter = ""
		st.LibraryPage = 0
	case "back":
		if st.Pushed {
			return &wire.ActionResult{Pop: true}, nil
		}
		if (st.Tab == tabTopics || st.Tab == tabInsights) && st.AppID == 0 && st.TopicAppID == 0 {
			st.Tab = tabLibrary
		}
		st.clearSubViews()
	case topicViewAction:
		tv := r.Values[topicViewField]
		if st.TopicAppID == 0 || !validTopicView(tv) {
			return nil, invalid(t.invalidAction)
		}
		st.TopicView = tv
	case topicSearchAction:
		if st.TopicAppID == 0 {
			return nil, invalid(t.invalidAction)
		}
		st.TopicView = topicViewTables
		st.TopicQuery = a.viewQuery(r.Values["q"])
	case topicClearSearchAction:
		if st.TopicAppID == 0 {
			return nil, invalid(t.invalidAction)
		}
		st.TopicView = topicViewTables
		st.TopicQuery = ""
	case topicDrillPrevAction:
		if st.TopicAppID == 0 {
			return nil, invalid(t.invalidAction)
		}
		st.TopicView = topicViewDrills
		if st.TopicDrillIdx > 0 {
			st.TopicDrillIdx--
		}
		st.TopicDrillPick = 0
	case topicDrillNextAction:
		if st.TopicAppID == 0 {
			return nil, invalid(t.invalidAction)
		}
		st.TopicView = topicViewDrills
		if st.TopicDrillIdx+1 < maxTopicDrills {
			st.TopicDrillIdx++
		}
		st.TopicDrillPick = 0
	case topicPinAction, topicUnpinAction:
		if st.TopicAppID == 0 || a.stores.topics == nil {
			return nil, invalid(t.invalidAction)
		}
		if err := a.stores.topics.editReader(st.TopicAppID, func(topic *GameTopic) {
			topic.Pinned = r.Action == topicPinAction
		}); err != nil {
			return nil, &ext.Error{Code: "internal", Message: t.topics.storeUnavailable}
		}
		if tab := r.Values[topicViewModelKey]; validTopicView(tab) {
			st.TopicView = tab
		}
	case topicRefreshAction:
		return a.topicRefreshComposeAction(t, st)
	case topicBuildSubmitAction:
		return a.topicBuildSubmitComposeAction(r, t)
	case topicDeleteAction:
		return a.topicDeleteConfirmAction(ctx, t, st)
	case openMahjongAction, openMahjongAnalyzerAction:
		return a.openMahjongFromTopic(r), nil
	case mahjongModeAction:
		mode := r.Values[mahjongModeField]
		if !st.Mahjong || !validMahjongMode(mode) {
			return nil, invalid(t.invalidAction)
		}
		st.MahjongMode = mode
		if mode == mahjongModeTrainer && st.MahjongHand == "" {
			a.nextMahjongDrill(&st)
		}
	case mahjongNextHandAction:
		if !st.Mahjong {
			return nil, invalid(t.invalidAction)
		}
		st.MahjongMode = mahjongModeTrainer
		a.nextMahjongDrill(&st)
	case mahjongOpenInAnalyzerAction:
		if !st.Mahjong || st.MahjongHand == "" {
			return nil, invalid(t.invalidAction)
		}
		st.MahjongMode = mahjongModeAnalyzer
		st.MahjongAnalyzeHand = st.MahjongHand
		st.MahjongAnalyzeVis = ""
	case mahjongAnalyzeSubmitAction:
		if !st.Mahjong {
			return nil, invalid(t.invalidAction)
		}
		st.MahjongMode = mahjongModeAnalyzer
		st.MahjongAnalyzeHand = cleanText(strings.TrimSpace(r.Values[mahjongHandField]), 128)
		st.MahjongAnalyzeVis = cleanText(strings.TrimSpace(r.Values[mahjongVisibleField]), 256)
		return &wire.ActionResult{View: a.mahjongPage(a.steamData, t, st, true)}, nil
	case mahjongAnalyzeClearAction:
		if !st.Mahjong {
			return nil, invalid(t.invalidAction)
		}
		st.MahjongMode = mahjongModeAnalyzer
		st.MahjongAnalyzeHand = ""
		st.MahjongAnalyzeVis = ""
	case mahjongAskAIAction:
		return a.mahjongAskAIAction(t, st)
	case gameNewsAction:
		st.clearSubViews()
		st.News = true
	case recapAction:
		return pushPage(pageState{Tab: tabInsights, InsightsView: insightsViewRecap}), nil
	case recapPeriodAction:
		period := recapPeriod(r.Values["period"])
		if st.Tab != tabInsights || !slices.Contains(recapPeriods[:], period) {
			return nil, invalid(t.invalidAction)
		}
		st.InsightsView = insightsViewRecap
		st.Recap = period
	case insightsViewAction:
		view := r.Values[insightsViewField]
		if st.Tab != tabInsights || !validInsightsView(view) {
			return nil, invalid(t.invalidAction)
		}
		st.clearSubViews()
		st.InsightsView = view
	case insightsHydrateValueAction:
		return a.hydrateValueAction(ctx, r, t, st)
	case "recent-next":
		st.RecentPage++
	case "recent-previous":
		st.RecentPage--
	case "library-next":
		st.LibraryPage++
	case "library-previous":
		st.LibraryPage--
	case "wishlist-next":
		st.WishPage++
	case "wishlist-previous":
		st.WishPage--
	case coopPickAction:
		if !a.config.FriendsRadarEnabled || !a.hasKey() {
			return nil, invalid(t.invalidAction)
		}
		if st.FriendCoopID == "" {
			return pushPage(pageState{CoopPicking: true}), nil
		}
		st.CoopPicking, st.CoopPage = true, 0
	case coopCompareAction:
		if !st.CoopPicking || st.FriendCoopID == "" {
			return nil, invalid(t.invalidAction)
		}
		st.CoopPicking, st.CoopPage, st.CoopMode = false, 0, coopModeAll
	case coopModeAction:
		mode := r.Values[coopModeModelKey]
		if st.FriendCoopID == "" || !validCoopMode(mode) {
			return nil, invalid(t.invalidAction)
		}
		st.CoopMode = mode
	case "coop-next", "coop-previous":
		if r.Action == "coop-next" {
			st.CoopPage++
		} else {
			st.CoopPage--
		}
		if mode := r.Values[coopModeModelKey]; validCoopMode(mode) {
			st.CoopMode = mode
		}
	case "watch-next":
		st.WatchPage++
	case "watch-previous":
		st.WatchPage--
	case saleToggleAction:
		st.SaleOpen = !st.SaleOpen
	case salePlanAction:
		amount, ok := parsePriceUnits(r.Values[saleBudgetField])
		if st.Tab != tabWishlist || !st.SaleOpen || !validCurrencyCode(st.SaleCurrency) {
			return nil, invalid(t.invalidAction)
		}
		if !ok {
			return nil, invalid(t.sale.invalid)
		}
		st.SaleBudget, st.SalePage = amount, 0
	case "sale-next":
		st.SalePage++
	case "sale-previous":
		st.SalePage--
	case watchAddAction, watchRemoveAction, watchSaveAction:
		return a.storeTargetAction(ctx, r, t, st)
	case "backlog-save", "backlog-clear":
		return a.backlogAction(ctx, r, t, st)
	case achievementPinAction, achievementUnpinAction:
		return a.changeAchievementPin(ctx, r, t, st)
	case wishlistTargetSaveAction, wishlistTargetClearAction:
		if st.From == storeSection {
			return a.storeTargetAction(ctx, r, t, st)
		}
		return a.wishlistTargetAction(ctx, r, t, st)
	default:
		if strings.HasPrefix(r.Action, watchRemovePrefix) || strings.HasPrefix(r.Action, watchEditPrefix) {
			id, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(r.Action, watchRemovePrefix), watchEditPrefix), 10, 32)
			if err != nil || id == 0 || st.Tab != tabWishlist {
				return nil, invalid(t.invalidAction)
			}
			scope := publicTargetScope
			if a.setup == "" {
				var issue problem
				scope, issue = a.confirmedAccountID(ctx, true)
				if issue != "" {
					return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
				}
			}
			if st.WatchScope != scope {
				return nil, invalid(t.wishTarget.accountChanged)
			}
			if strings.HasPrefix(r.Action, watchEditPrefix) {
				return pushPage(pageState{From: storeSection, AppID: uint32(id), EditTarget: true}), nil
			}
			if err := a.setPriceWatch(scope, uint32(id), "", false); err != nil {
				return nil, &ext.Error{Code: string(problemWishlistTargetStore), Message: t.message(problemWishlistTargetStore, false)}
			}
		} else if friendID, ok := strings.CutPrefix(r.Action, coopTogglePrefix); ok {
			if !st.CoopPicking || !validSteamID(friendID) {
				return nil, invalid(t.invalidAction)
			}
			selected := st.coopSelection()
			if index := slices.Index(selected, friendID); index >= 0 {
				selected = slices.Delete(selected, index, index+1)
			} else {
				if len(selected) >= maxGroupFriends {
					return nil, invalid(t.coopUI.choose)
				}
				selected = append(selected, friendID)
			}
			st.FriendCoopID, st.CoopPeers = "", nil
			if len(selected) > 0 {
				st.FriendCoopID, st.CoopPeers = selected[0], selected[1:]
			}
		} else if friendID, ok := strings.CutPrefix(r.Action, friendCoopPrefix); ok {
			if !validSteamID(friendID) || !a.steamData.config.FriendsRadarEnabled || !a.steamData.hasKey() {
				return nil, invalid(t.invalidAction)
			}
			return pushPage(pageState{FriendCoopID: friendID}), nil
		} else if rawID, ok := strings.CutPrefix(r.Action, openStorePagePrefix); ok {
			id, parseErr := strconv.ParseUint(rawID, 10, 32)
			if parseErr != nil || id == 0 {
				return nil, invalid(t.invalidAction)
			}
			return pushPage(pageState{AppID: uint32(id), From: storeSection}), nil
		} else if rawID, ok := strings.CutPrefix(r.Action, openTopicPrefix); ok {
			id, parseErr := strconv.ParseUint(rawID, 10, 32)
			if parseErr != nil || id == 0 {
				return nil, invalid(t.invalidAction)
			}
			return pushPage(pageState{TopicAppID: uint32(id), TopicView: topicViewSections}), nil
		} else if rawID, ok := strings.CutPrefix(r.Action, buildTopicPrefix); ok {
			id, parseErr := strconv.ParseUint(rawID, 10, 32)
			if parseErr != nil || id == 0 {
				return nil, invalid(t.invalidAction)
			}
			return a.triggerTopicCompose(t, "topic_build", uint32(id), "", "")
		} else if rawIdx, ok := strings.CutPrefix(r.Action, topicSelectSectionPrefix); ok {
			idx, parseErr := strconv.Atoi(rawIdx)
			if st.TopicAppID == 0 || parseErr != nil || idx < 0 || a.stores.topics == nil {
				return nil, invalid(t.invalidAction)
			}
			topic, getErr := a.stores.topics.Get(st.TopicAppID, "")
			if getErr != nil || topic == nil || idx >= len(topic.Sections) {
				return nil, invalid(t.invalidAction)
			}
			st.TopicView = topicViewSections
			st.TopicSection = topic.Sections[idx].ID
		} else if rawIdx, ok := strings.CutPrefix(r.Action, topicDrillSelectPrefix); ok {
			idx, parseErr := strconv.Atoi(rawIdx)
			if st.TopicAppID == 0 || parseErr != nil || idx < 0 || idx >= maxTopicDrills {
				return nil, invalid(t.invalidAction)
			}
			st.TopicView = topicViewDrills
			st.TopicDrillIdx = idx
			st.TopicDrillPick = 0
		} else if rawChoice, ok := strings.CutPrefix(r.Action, topicDrillAnswerPrefix); ok {
			choice, parseErr := strconv.Atoi(rawChoice)
			if parseErr != nil {
				return nil, invalid(t.invalidAction)
			}
			return a.topicDrillAnswerAction(ctx, t, st, choice)
		} else if rawTile, ok := strings.CutPrefix(r.Action, mahjongDiscardPrefix); ok {
			return a.mahjongDiscardAction(t, st, rawTile)
		} else if missedHand, ok := strings.CutPrefix(r.Action, mahjongRetryMissedPrefix); ok {
			if !st.Mahjong {
				return nil, invalid(t.invalidAction)
			}
			analysis, parseErr := AnalyzeMahjongHand(missedHand, "")
			if parseErr != nil {
				return nil, invalid(t.invalidAction)
			}
			st.MahjongMode = mahjongModeTrainer
			st.MahjongHand = analysis.Hand
			st.MahjongPick = ""
		} else if presetID, ok := strings.CutPrefix(r.Action, mahjongPresetPrefix); ok {
			if !st.Mahjong {
				return nil, invalid(t.invalidAction)
			}
			idx := slices.IndexFunc(mahjongClassicPresets, func(p mahjongPreset) bool { return p.id == presetID })
			if idx < 0 {
				return nil, invalid(t.invalidAction)
			}
			st.MahjongMode = mahjongModeAnalyzer
			st.MahjongAnalyzeHand = mahjongClassicPresets[idx].hand
			st.MahjongAnalyzeVis = mahjongClassicPresets[idx].visible
		} else {
			from, rawID, ok := strings.Cut(r.Action, "-game-")
			if from == "wish" {
				from = wishSection
			}
			id, parseErr := strconv.ParseUint(rawID, 10, 32)
			if !ok || parseErr != nil || id == 0 || (from != recentSection && from != librarySection && from != wishSection && from != storeSection && from != tonightSection) {
				return nil, invalid(t.invalidAction)
			}
			return pushPage(pageState{AppID: uint32(id), From: from}), nil
		}
	}
	view := a.page(ctx, t, st, refresh)
	if refresh && r.Hub != nil {
		_ = r.Hub.Invalidate(summaryID)
	}
	return &wire.ActionResult{View: view}, nil
}

func (a *app) page(ctx context.Context, t *text, st pageState, refresh bool) *wire.View {
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	return a.accountPage(ctx, a.steamData, t, st, refresh)
}

func workspaceTabs(t *text, activeTab string) *wire.Tabs {
	items := []wire.Tab{
		{Value: tabOverview, Title: t.tabs.overview},
		{Value: tabLibrary, Title: t.tabs.library},
		{Value: tabWishlist, Title: t.tabs.wishlist},
		{Value: tabStore, Title: t.tabs.store},
	}
	return &wire.Tabs{
		Name:   tabField,
		Value:  activeTab,
		Items:  items,
		Action: wire.Action{ID: tabAction},
	}
}

func guideShortcuts(t *text) []wire.Component {
	return []wire.Component{button(t.tabs.topics, topicsAction), button(t.topics.openMahjongHubBtn, openTopicPrefix+appIDText(mahjongSoulAppID))}
}

func viewHasAction(view *wire.View, actionID string) bool {
	if view == nil {
		return false
	}
	for _, sec := range view.Sections {
		if sec.Link != nil && sec.Link.Action.ID == actionID {
			return true
		}
		for _, item := range sec.Items {
			if item.Action != nil && item.Action.ID == actionID {
				return true
			}
		}
	}
	return false
}

func (a *app) accountPage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	ctx = context.WithValue(ctx, viewReadKey{}, true)
	switch {
	case st.Storage:
		return a.storagePage(t, st, "")
	case st.Mahjong:
		return a.mahjongPage(d, t, st, false)
	case st.TopicAppID != 0:
		return a.topicDetailPage(ctx, d, t, st)
	case st.SetupGuide && d.setup == problemSetup:
		return setupGuideView(t, ext.EncodeState(st), true)
	}
	st.SetupGuide = false
	st.BacklogAccount, st.TargetAccount, st.TargetCurrency = "", "", ""
	switch {
	case st.AppID != 0 && st.From == storeSection:
		return a.publicStoreGameDetailView(ctx, d, t, st, refresh)
	case st.Tab == tabTopics && st.AppID == 0:
		return a.topicsTab(d, t, st, d.keyReadIssue() != "")
	case d.setup != "" && d.setup != problemSetup:
		return unavailablePage(t, d.setup)
	case st.News:
		return a.gameNewsPage(ctx, d, t, st)
	case st.Tonight:
		return a.tonightPage(ctx, d, t, st, refresh)
	case st.FriendCoopID != "" || st.CoopPicking:
		return a.friendCoopPage(ctx, d, t, st, refresh)
	case st.AppID != 0 && st.From == wishSection:
		return a.wishlistDetail(ctx, d, t, st, refresh)
	case st.AppID != 0:
		return a.gameDetail(ctx, d, t, st, refresh)
	}

	if st.Tab == tabInsights {
		if d.keyReadIssue() == "" {
			return a.insightsTab(ctx, d, t, st, refresh)
		}
		st.Tab = tabLibrary
	}
	view := a.workspacePage(ctx, d, t, st, refresh)
	view.Tabs = workspaceTabs(t, st.Tab)
	if view.State == "" {
		view.State = ext.EncodeState(st)
	}
	switch st.Tab {
	case tabOverview:
		if len(view.Sections) > 0 && !viewHasAction(view, topicsAction) {
			view.Sections[0].Items = append(view.Sections[0].Items, guideShortcuts(t)...)
		}
	case tabLibrary:
		view.Sections[0].Items = append(guideShortcuts(t), view.Sections[0].Items...)
		view.Sections = append(view.Sections, wire.Section{
			Key: "library-management", Title: t.tabs.settings, Icon: wire.NavIconSettings,
			Link:  &wire.SectionLink{Title: t.guide.openSettings, Action: wire.Action{ID: openSettingsAction}},
			Items: []wire.Component{button(t.storage.title, storageAction)},
		})
	}
	return view
}

func (a *app) workspacePage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	if d.setup == problemSetup {
		if st.Tab == tabStore {
			return a.publicStoreHomeView(ctx, d, t, st, refresh)
		}
		if st.Tab == tabWishlist {
			return a.wishlistTab(ctx, d, t, st, refresh, true)
		}
		return &wire.View{Title: "Steam", Sections: []wire.Section{compactConnectSection(t, st.Tab)}}
	}
	switch st.Tab {
	case tabLibrary:
		if !d.hasKey() {
			return &wire.View{Title: "Steam", Sections: []wire.Section{publicOverviewSection(t)}}
		}
		return a.libraryTab(ctx, d, t, st, refresh)
	case tabStore:
		return a.storeTabView(ctx, d, t, st, refresh)
	case tabWishlist:
		return a.wishlistTab(ctx, d, t, st, refresh, !d.hasKey())
	default:
		if d.hasKey() {
			return a.overviewTab(ctx, d, t, st, refresh)
		}
		epoch := d.cache.disk.generation()
		p := reading[player]{Issue: problemKeyRequired}
		wishes, wishCountry := d.wishlistWithCountry(ctx, p, t.storeLanguage, refresh)
		var wishTargets map[uint32]WishlistTarget
		var wishHistories map[uint32]PriceHistory
		if wishes.Data != nil {
			if steamID, issue := d.wishlistID(p); issue == "" {
				wishTargets, _ = d.effectiveWishlistTargetsForView(steamID, wishCountry, wishes.Data.Items)
				wishHistories = d.wishlistPriceHistories(steamID, wishCountry, wishes.Data.Items)
			}
		}
		pubIntro := publicOverviewSection(t)
		pubIntro.Span = wire.SectionSpanFull
		sections := []wire.Section{
			pubIntro,
		}
		if spotlight, ids := wishlistDealsSpotlightSection(t, wishes, wishTargets, wishHistories, d.wishlistNow()); spotlight != nil {
			spotlight.Span = wire.SectionSpanFull
			sections = append(sections, *spotlight)
			if a.images != nil && len(ids) > 0 {
				a.images.prewarmArtwork(ids, epoch)
			}
		} else {
			wlSec := wishlistSection(t, wishes, &st, wishTargets)
			wlSec.Span = wire.SectionSpanFull
			sections = append(sections, wlSec)
		}
		return &wire.View{
			Title:        "Steam",
			Layout:       wire.LayoutColumns,
			Sections:     sections,
			State:        ext.EncodeState(st),
			RefreshAfter: int(wishlistTTL.Seconds()),
		}
	}
}

func (a *app) overviewTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	var friends *wire.Section
	var reads sync.WaitGroup
	if d.config.FriendsRadarEnabled && d.hasKey() {
		reads.Go(func() {
			sec := d.friendsSection(ctx, t, refresh)
			sec.Key = "today-friends"
			friends = &sec
		})
	}
	s := d.snapshot(ctx, t.storeLanguage, refresh, true)
	reads.Wait()

	var artworkIDs []uint32
	if a.images != nil {
		defer func() { a.images.prewarmArtwork(artworkIDs, epoch) }()
		if list := s.recent.Data; list != nil && st.RecentPage > 0 {
			start, end := window(len(list.Games), &st.RecentPage)
			for _, g := range list.Games[start:end] {
				artworkIDs = append(artworkIDs, g.AppID)
			}
		}
	}

	view := &wire.View{Title: "Steam"}
	p := s.player.Data
	if p == nil {
		return unavailablePage(t, s.player.Issue)
	}

	name := p.Name
	if name == "" {
		name = t.status
	}
	header := wire.Component{
		Type:     wire.ComponentHeader,
		Key:      "today-player-header",
		Title:    name,
		Subtitle: t.presence(p),
		Avatar:   playerAvatar(p, name),
	}
	if !p.Public {
		header.Badges = []wire.Badge{{Text: t.guide.privateBadge, Tone: wire.ToneCaution}}
		profile := wire.Section{
			Key:    "today-focus",
			Title:  t.overview,
			Icon:   wire.NavIconPerson,
			Link:   &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
			Footer: t.message(s.player.Issue, s.player.Stale),
			Items:  []wire.Component{header, aiComposeRow(t, t.overviewUI.recommend, gameRecommendAction)},
		}
		view.Sections = []wire.Section{profile, privacyRecoverySection(t, problemPrivate, "private-overview", true)}
		return view
	}
	if p.Playing != "" || p.PlayApp != 0 {
		header.Badges = []wire.Badge{{Text: t.inGameBadge, Tone: wire.TonePositive}}
	}

	steamID, _ := d.readID(s.player)
	var entries map[uint32]BacklogEntry
	var libGames []backlogGame
	playingCount := "—"
	if s.library.Data != nil {
		entries, _ = a.backlogEntries(d, s.player)
		libGames = backlogGames(s.library.Data, s.recent, entries)
		counts := backlogCounts(libGames)
		playingCount = strconv.Itoa(counts[string(BacklogPlaying)])
	}

	var wishTargets map[uint32]WishlistTarget
	var wishHistories map[uint32]PriceHistory
	if s.wishlist.Data != nil {
		if wishID, issue := d.wishlistID(s.player); issue == "" {
			wishTargets, _ = d.effectiveWishlistTargetsForView(wishID, s.wishCountry, s.wishlist.Data.Items)
			wishHistories = d.wishlistPriceHistories(wishID, s.wishCountry, s.wishlist.Data.Items)
		}
	}

	// 1. Top full-span focus card: identity, key metrics, active/recent game with 1-click guide & progress, and concise shortcuts.
	focusTitle := t.overview
	var focusGame *game
	focusFrom := recentSection
	if p.PlayApp != 0 {
		focusTitle = t.overviewUI.nowPlayingSection
		if g, from, ok := findGameInSnapshot(p.PlayApp, s.recent.Data, s.library.Data); ok {
			focusGame = &g
			focusFrom = from
		} else {
			focusGame = &game{AppID: p.PlayApp, Name: p.Playing}
			focusFrom = librarySection
		}
	} else if s.recent.Data != nil && len(s.recent.Data.Games) > 0 {
		focusTitle = t.overviewUI.continueSection
		g := s.recent.Data.Games[0]
		focusGame = &g
		focusFrom = recentSection
	} else {
		focusTitle = t.overviewUI.focusNoRecent
	}

	focusItems := []wire.Component{
		header,
		{Type: wire.ComponentStatGrid, Key: "today-stats", Stats: []wire.Stat{
			{Label: t.recentTime, Value: recentValue(t, s.recent)},
			{Label: t.owned, Value: countValue(s.library.Data)},
			{Label: t.discounted, Value: discountValue(t, s.wishlist)},
			{Label: t.overviewUI.playingCount, Value: playingCount},
		}},
	}

	var focusAch *achievementProgress
	if focusGame != nil && focusGame.AppID != 0 {
		artworkIDs = append(artworkIDs, focusGame.AppID)
		id := appIDText(focusGame.AppID)
		focusRow := wire.Component{
			Type:      wire.ComponentRow,
			Key:       "today-focus-game",
			Title:     t.gameName(focusGame.AppID, focusGame.Name),
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(focusGame.AppID), Aspect: wire.ThumbnailAspectWide},
			Action:    &wire.Action{ID: focusFrom + "-game-" + id},
			Actions: []wire.RowAction{{
				Title:  t.overviewUI.guideAction,
				Icon:   wire.NavIconDoc,
				Action: wire.Action{ID: openTopicPrefix + id},
			}},
		}
		var subParts []string
		if focusGame.Playtime2Weeks > 0 {
			subParts = append(subParts, t.recentTime+" · "+t.playtime(uint64(focusGame.Playtime2Weeks)))
		}
		if focusGame.PlaytimeForever > 0 {
			subParts = append(subParts, t.totalTime+" · "+t.playtime(uint64(focusGame.PlaytimeForever)))
		}
		if post := a.latestCachedOfficialNews(focusGame.AppID); post != nil && post.Title != "" {
			subParts = append(subParts, truncateRunes(post.Title, 48))
		}
		focusRow.Subtitle = joinWithDot(subParts...)
		if p.PlayApp == focusGame.AppID {
			focusRow.Badge = &wire.Badge{Text: t.inGameBadge, Tone: wire.TonePositive}
		} else if badge := backlogBadge(t, entries[focusGame.AppID].Status); badge != nil {
			focusRow.Badge = badge
		}
		focusItems = append(focusItems, focusRow)
		if note := strings.Join(strings.Fields(entries[focusGame.AppID].Note), " "); note != "" {
			focusItems = append(focusItems, wire.Component{
				Type: wire.ComponentText, Key: "today-focus-note", Style: "secondary",
				Text: joinWithDot(t.backlog.note, truncateRunes(note, 48)),
			})
		}

		if steamID != "" {
			if cached := d.progress.peek(steamID+"/"+id, maxStaleAge); cached != nil && cached.Total > 0 {
				focusAch = cached
				ratio := float64(cached.Unlocked) / float64(cached.Total)
				tone := wire.ToneNeutral
				if ratio >= 0.75 {
					tone = wire.TonePositive
				}
				focusItems = append(focusItems, wire.Component{
					Type:   wire.ComponentProgress,
					Key:    "today-focus-progress",
					Style:  wire.ProgressStyleBar,
					Label:  t.achievements,
					Value:  fmt.Sprintf("%d / %d", cached.Unlocked, cached.Total),
					Ratio:  pluginkit.Ratio(ratio),
					Detail: fmt.Sprintf("%.0f%%", ratio*100),
					Tone:   tone,
				})
			}
		}
	} else if len(libGames) > 0 {
		focusItems = append(focusItems, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "today-focus-tonight",
			Title:     t.tonight.title,
			Subtitle:  t.tonight.subtitle,
			Icon:      wire.NavIconStar,
			IconColor: wire.ColorAmber,
			Action:    &wire.Action{ID: tonightAction},
		})
	} else {
		focusItems = append(focusItems, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "today-focus-discover",
			Title:     t.overviewUI.exploreStore,
			Subtitle:  t.overviewUI.exploreStoreHint,
			Icon:      wire.NavIconSearch,
			IconColor: wire.ColorBlue,
			Action:    &wire.Action{ID: openDiscoverAction},
		})
	}

	focusItems = append(focusItems,
		button(t.tonight.title, tonightAction),
		button(t.tabs.topics, topicsAction),
		button(t.topics.openMahjongHubBtn, openTopicPrefix+appIDText(mahjongSoulAppID)),
		button(t.tabs.insights, recapAction),
	)

	profile := wire.Section{
		Key:    "today-focus",
		Title:  focusTitle,
		Span:   wire.SectionSpanFull,
		Link:   &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
		Footer: t.message(s.player.Issue, s.player.Stale),
		Items:  focusItems,
	}

	sections := []wire.Section{profile}

	// 2. Balanced multi-column cards row: Tonight's Pick (top 3), Notable Deals (adaptive, with Spark), Friends Online (adaptive).
	if len(libGames) > 0 {
		if tonightSec, ids := todayTonightCard(t, libGames, entries); tonightSec != nil {
			sections = append(sections, *tonightSec)
			artworkIDs = append(artworkIDs, ids...)
		}
	}
	if spotlight, ids := wishlistDealsSpotlightSection(t, s.wishlist, wishTargets, wishHistories, d.wishlistNow()); spotlight != nil {
		sections = append(sections, *spotlight)
		artworkIDs = append(artworkIDs, ids...)
	}
	if friends != nil {
		sections = append(sections, *friends)
	}

	// 3. Full-width bands: Recently Played gallery + Recent Saved Guides (adaptive).
	libraryHidden := s.library.Data == nil && s.library.Issue == problemGameDetails
	recentSec := recentGallerySection(t, s.recent, &st, entries, p.PlayApp, false)
	recentSec.Key = "today-recent"
	recentSec.Span = wire.SectionSpanFull
	recentSec.Icon = wire.NavIconClock
	sections = append(sections, recentSec)
	if libraryHidden && s.recent.Data != nil {
		priv := privacyRecoverySection(t, problemGameDetails, "overview-library-privacy", false)
		priv.Span = wire.SectionSpanFull
		sections = append(sections, priv)
	}

	if guidesSec, ids := a.todayGuidesSection(d, t); guidesSec != nil {
		sections = append(sections, *guidesSec)
		artworkIDs = append(artworkIDs, ids...)
	}

	// 4. Bottom balanced multi-column row: Important Updates + Recent Progress (adaptive, real history only) + AI Discover.
	updatesSec, updateIDs := a.todayUpdatesSection(t, p.PlayApp, s.recent.Data, s.library.Data)
	artworkIDs = append(artworkIDs, updateIDs...)
	sections = append(sections, updatesSec)

	progressSec := a.todayProgressSection(d, t, steamID, s.library.Data, entries, focusGame, focusAch)
	discoverSec := wire.Section{
		Key:       "today-discover",
		Title:     t.overviewUI.discoverSection,
		Icon:      wire.NavIconBolt,
		IconColor: wire.ColorBlue,
		Items:     []wire.Component{aiComposeRow(t, t.overviewUI.recommend, gameRecommendAction)},
	}
	if progressSec != nil {
		sections = append(sections, *progressSec)
	}
	sections = append(sections, discoverSec)

	view.Layout = wire.LayoutColumns
	view.Sections = sections
	view.State = ext.EncodeState(st)
	view.RefreshAfter = int(presenceTTL.Seconds())
	return view
}

func findGameInSnapshot(appID uint32, recent, library *gameList) (game, string, bool) {
	if recent != nil {
		if i := slices.IndexFunc(recent.Games, func(g game) bool { return g.AppID == appID }); i >= 0 {
			return recent.Games[i], recentSection, true
		}
	}
	if library != nil {
		if i := slices.IndexFunc(library.Games, func(g game) bool { return g.AppID == appID }); i >= 0 {
			return library.Games[i], librarySection, true
		}
	}
	return game{}, "", false
}

func todayTonightCard(t *text, games []backlogGame, entries map[uint32]BacklogEntry) (*wire.Section, []uint32) {
	picks := newTonightPool(games, entries).picks(tonightArgs{
		AvailableMinutes: tonightMinutesForBudget(tonightBudget2h),
		Mood:             moodContinue,
		Limit:            tonightViewLimit,
	}, &t.backlog)
	if len(picks) == 0 {
		return nil, nil
	}
	items := make([]wire.Component, 0, len(picks))
	ids := make([]uint32, 0, len(picks))
	for _, pick := range picks {
		ids = append(ids, pick.AppID)
		items = append(items, tonightPickRow(t, pick, "today-tonight", 0))
	}
	return &wire.Section{
		Key:       "today-tonight",
		Title:     t.tonight.title,
		Icon:      wire.NavIconStar,
		IconColor: wire.ColorAmber,
		Link:      &wire.SectionLink{Title: t.overviewUI.tonightLink, Action: wire.Action{ID: tonightAction}},
		Items:     items,
	}, ids
}

func (a *app) todayGuidesSection(d *steamData, t *text) (*wire.Section, []uint32) {
	if d == nil || d.stores.topics == nil {
		return nil, nil
	}
	topics, err := d.stores.topics.List()
	if err != nil || len(topics) == 0 {
		return nil, nil
	}
	const maxTodayGuides = 4
	if len(topics) > maxTodayGuides {
		topics = topics[:maxTodayGuides]
	}
	items := make([]wire.Component, 0, len(topics))
	ids := make([]uint32, 0, len(topics))
	for _, item := range topics {
		if item.AppID == 0 {
			continue
		}
		ids = append(ids, item.AppID)
		id := appIDText(item.AppID)
		sub := fmt.Sprintf(t.topics.countsFmt, item.Sections, item.Tables, item.Drills)
		if item.Sections == 0 && item.Tables == 0 && item.Drills == 0 && item.Subtitle != "" {
			sub = truncateRunes(item.Subtitle, 80)
		}
		row := wire.Component{
			Type:      wire.ComponentRow,
			Key:       "today-guide-" + id,
			Title:     t.gameName(item.AppID, item.GameName),
			Subtitle:  sub,
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(item.AppID), Aspect: wire.ThumbnailAspectWide},
			Action:    &wire.Action{ID: openTopicPrefix + id},
		}
		if !item.UpdatedAt.IsZero() {
			row.Value = item.UpdatedAt.UTC().Format(time.DateOnly)
		}
		if item.LastSectionTitle != "" {
			row.Subtitle = truncateRunes(fmt.Sprintf(t.topics.resumeFmt, item.LastSectionTitle), 80)
			row.Value = item.LastReadAt.UTC().Format(time.DateOnly)
		}
		if item.Pinned {
			row.Badge = &wire.Badge{Text: t.topics.pinned, Tone: wire.TonePositive}
		} else if item.AppID == mahjongSoulAppID {
			row.Badge = &wire.Badge{Text: t.topics.mahjongTableBadge, Tone: wire.TonePositive}
		} else {
			row.Badge = &wire.Badge{Text: t.topics.readyBadge, Tone: wire.TonePositive}
		}
		items = append(items, row)
	}
	if len(items) == 0 {
		return nil, nil
	}
	return &wire.Section{
		Key:     "today-guides",
		Title:   t.overviewUI.guidesTitle,
		Icon:    wire.NavIconDoc,
		Span:    wire.SectionSpanFull,
		Columns: 2,
		Link:    &wire.SectionLink{Title: t.tabs.topics, Action: wire.Action{ID: topicsAction}},
		Items:   items,
	}, ids
}

func (a *app) todayUpdatesSection(t *text, playApp uint32, recent, library *gameList) (wire.Section, []uint32) {
	sec := wire.Section{
		Key:   "today-updates",
		Title: t.recentNews,
		Icon:  wire.NavIconDoc,
		Link:  &wire.SectionLink{Title: t.overviewUI.updatesLink, Action: wire.Action{ID: gameNewsAction}},
	}
	type cachedUpdate struct {
		appID    uint32
		gameName string
		post     gameNewsItem
	}
	seen := make(map[uint32]bool)
	candidates := make([]game, 0, 5)
	addCandidate := func(g game) {
		if g.AppID == 0 || seen[g.AppID] || len(candidates) >= 5 {
			return
		}
		seen[g.AppID] = true
		candidates = append(candidates, g)
	}
	if playApp != 0 {
		if g, _, ok := findGameInSnapshot(playApp, recent, library); ok {
			addCandidate(g)
		} else {
			addCandidate(game{AppID: playApp})
		}
	}
	if recent != nil {
		for _, g := range recent.Games {
			addCandidate(g)
		}
	}
	var updates []cachedUpdate
	for _, g := range candidates {
		if post := a.latestCachedOfficialNews(g.AppID); post != nil {
			updates = append(updates, cachedUpdate{appID: g.AppID, gameName: g.Name, post: *post})
		}
	}
	slices.SortFunc(updates, func(a, b cachedUpdate) int {
		return cmp.Compare(b.post.Date, a.post.Date)
	})
	if len(updates) > 3 {
		updates = updates[:3]
	}
	var ids []uint32
	for _, u := range updates {
		ids = append(ids, u.appID)
		date := time.Unix(u.post.Date, 0).UTC().Format(time.DateOnly)
		sec.Items = append(sec.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "today-update-" + appIDText(u.appID) + "-" + u.post.GID,
			Title:     truncateRunes(u.post.Title, 80),
			Subtitle:  joinWithDot(t.gameName(u.appID, u.gameName), date),
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(u.appID), Aspect: wire.ThumbnailAspectWide},
			Action:    &wire.Action{ID: gameNewsAction},
		})
	}
	if len(sec.Items) == 0 {
		sec.Items = []wire.Component{{
			Type:      wire.ComponentRow,
			Key:       "today-updates-open",
			Title:     t.overviewUI.updatesPrompt,
			Subtitle:  t.overviewUI.updatesHint,
			Icon:      wire.NavIconDoc,
			IconColor: wire.ColorBlue,
			Action:    &wire.Action{ID: gameNewsAction},
		}}
	}
	return sec, ids
}

func (a *app) todayProgressSection(
	d *steamData,
	t *text,
	steamID string,
	owned *gameList,
	entries map[uint32]BacklogEntry,
	focusGame *game,
	focusAch *achievementProgress,
) *wire.Section {
	if d == nil || d.stores.playtime == nil || !validSteamID(steamID) || owned == nil {
		return nil
	}
	history, err := d.stores.playtime.History(steamID)
	if err != nil || len(history) < 2 {
		return nil
	}
	now := a.clock().UTC()
	// Pick a real observed baseline within the last 7-31 days (strictly prior UTC day).
	todayDay := utcDay(now)
	weekCutoff := todayDay.AddDate(0, 0, -7)
	var base PlaytimeSnapshot
	found := false
	for _, snap := range history {
		if !validSnapshotTime(snap.At) || !utcDay(snap.At).Before(todayDay) {
			continue
		}
		if !snap.At.UTC().Before(weekCutoff) {
			base = snap
			found = true
			break
		}
	}
	if !found {
		for i := len(history) - 1; i >= 0; i-- {
			if validSnapshotTime(history[i].At) && utcDay(history[i].At).Before(todayDay) {
				base = history[i]
				found = true
				break
			}
		}
	}
	if !found {
		return nil
	}
	curSnap := snapshotPlaytime(owned, now)
	var addedMinutes uint64
	if curSnap.TotalMinutes > base.TotalMinutes {
		addedMinutes = curSnap.TotalMinutes - base.TotalMinutes
	}
	addedGames := 0
	if curSnap.OwnedGames > base.OwnedGames {
		addedGames = int(curSnap.OwnedGames - base.OwnedGames)
	}

	// Check real local recap backlog consumption rate when per-game recap history exists.
	var gauge *wire.Tile
	if recaps, rErr := d.stores.playtime.RecapHistory(steamID); rErr == nil && len(recaps) > 0 {
		current := recapSnapshot{
			At:       now,
			Minutes:  make(map[uint32]uint32, len(owned.Games)),
			Statuses: make(map[uint32]BacklogStatus, len(entries)),
		}
		for _, g := range owned.Games {
			current.Minutes[g.AppID] = g.PlaytimeForever
			if st := entries[g.AppID].Status; slices.Contains(backlogStatuses[:], st) {
				current.Statuses[g.AppID] = st
			}
		}
		for _, prior := range recaps {
			if prior.Minutes != nil && prior.Statuses != nil && utcDay(prior.At).Before(todayDay) {
				delta := compareRecap(prior, current, owned.Games, t, 3)
				if delta.Progress != nil && delta.Progress.Rate != nil {
					rate := *delta.Progress.Rate
					color := wire.ColorBlue
					if rate >= 0.5 {
						color = wire.ColorGreen
					}
					tile := gaugeTile(
						"today-progress-gauge",
						t.recap.consumption,
						fmt.Sprintf("%d / %d", delta.Progress.Consumed, delta.Progress.AtStart),
						"",
						"",
						color,
						rate,
					)
					gauge = &tile
				}
				break
			}
		}
	}
	// Fallback to real cached achievement ratio on the focus game if no backlog consumption ratio exists.
	if gauge == nil && focusGame != nil && focusAch != nil && focusAch.Total > 0 {
		ratio := float64(focusAch.Unlocked) / float64(focusAch.Total)
		color := wire.ColorAmber
		if ratio >= 0.75 {
			color = wire.ColorGreen
		} else if ratio >= 0.25 {
			color = wire.ColorBlue
		}
		tile := gaugeTile(
			"today-progress-gauge",
			truncateRunes(t.gameName(focusGame.AppID, focusGame.Name), 32),
			fmt.Sprintf("%d / %d", focusAch.Unlocked, focusAch.Total),
			"",
			"",
			color,
			ratio,
		)
		gauge = &tile
	}

	windowSub := fmt.Sprintf("%s – %s", base.At.UTC().Format("01-02"), now.Format("01-02"))
	if addedGames > 0 {
		windowSub = joinWithDot(windowSub, fmt.Sprintf(t.overviewUI.addedGames, addedGames))
	}
	playTile := wire.Tile{
		Key:      "today-progress-playtime",
		Title:    truncateRunes(t.overviewUI.addedPlaytime, 40),
		Subtitle: truncateRunes(windowSub, 80),
		Value:    truncateRunes("+"+t.playtime(addedMinutes), 40),
		Icon:     wire.NavIconClock,
		Color:    wire.ColorBlue,
	}
	tiles := make([]wire.Tile, 0, 2)
	if gauge != nil {
		tiles = append(tiles, *gauge)
	}
	tiles = append(tiles, playTile)

	return &wire.Section{
		Key:       "today-progress",
		Title:     t.overviewUI.progressTitle,
		Icon:      wire.NavIconGauge,
		IconColor: wire.ColorGreen,
		Link:      &wire.SectionLink{Title: t.tabs.insights, Action: wire.Action{ID: recapAction}},
		Items: []wire.Component{{
			Type:       wire.ComponentGrid,
			Key:        "today-progress-grid",
			MaxColumns: 2,
			Tiles:      tiles,
		}},
	}
}

func (a *app) libraryTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	p := d.account(ctx, profileTTL, refresh)
	if p.Data == nil {
		return unavailablePage(t, p.Issue)
	}
	if !p.Data.Public {
		return a.privateProfileTabView(t, p, st)
	}

	var lib, recent reading[gameList]
	var reads sync.WaitGroup
	reads.Go(func() { lib = d.ownedGames(ctx, p, refresh) })
	reads.Go(func() { recent = d.recentGames(ctx, p, refresh) })
	reads.Wait()

	var entries map[uint32]BacklogEntry
	var backlogIssue problem
	if lib.Data != nil {
		entries, backlogIssue = a.backlogEntries(d, p)
	}

	library, visibleGames := gamesSection(t, librarySection, lib, &st, entries)
	library.Key = "library-games"
	library.Columns = 2
	library.Link = &wire.SectionLink{Title: t.tonight.title, Action: wire.Action{ID: tonightAction}}
	library.Items = append([]wire.Component{button(t.tabs.insights, recapAction)}, library.Items...)

	if a.images != nil && len(visibleGames) > 0 {
		ids := make([]uint32, 0, len(visibleGames))
		for _, g := range visibleGames {
			ids = append(ids, g.AppID)
		}
		a.images.prewarmArtwork(ids, epoch)
	}

	sections := []wire.Section{
		library,
	}
	if lib.Data != nil {
		backlog := backlogSection(t, lib.Data, recent, entries, backlogIssue)
		backlog.Key = "library-backlog"
		backlog.Link = &wire.SectionLink{Title: t.tabs.insights, Action: wire.Action{ID: recapAction}}
		backlog.Items = append(backlog.Items, button(t.tonight.title, tonightAction))
		sections = append(sections, backlog)
	}

	return &wire.View{
		Title: "Steam",
		Search: &wire.Search{
			Placeholder: t.search,
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		},
		Filter: &wire.Filter{
			Name: "order", Title: t.sort, Value: st.Sort, Action: wire.Action{ID: "sort"},
			Choices: []wire.Choice{
				{Value: sortPlaytime, Title: t.byPlaytime},
				{Value: sortLastPlayed, Title: t.byLastPlayed},
				{Value: sortName, Title: t.byName},
			},
		},
		Sections:     sections,
		State:        ext.EncodeState(st),
		RefreshAfter: int(libraryTTL.Seconds()),
	}
}

func (a *app) wishlistTab(ctx context.Context, d *steamData, t *text, st pageState, refresh, publicOnly bool) *wire.View {
	epoch := d.cache.disk.generation()
	var p reading[player]
	if publicOnly {
		p = reading[player]{Issue: problemKeyRequired}
	} else {
		p = d.account(ctx, profileTTL, refresh)
		if p.Data == nil {
			return unavailablePage(t, p.Issue)
		}
		if !p.Data.Public {
			return a.privateProfileTabView(t, p, st)
		}
	}

	var wishes reading[wishList]
	steamID, wishCountry := publicTargetScope, d.publicStoreCountry()
	if d.setup == "" {
		steamID, _ = d.wishlistID(p)
		wishes, wishCountry = d.wishlistWithCountry(ctx, p, t.storeLanguage, refresh)
	}
	var watches reading[wishList]
	if d.setup == problemSetup || d.canObserve(steamID, p) {
		watches = d.localWatches(ctx, steamID, wishCountry, t.storeLanguage, p, wishes, refresh)
	}
	var items []wishItem
	if wishes.Data != nil {
		items = wishes.Data.Items
	}
	if watches.Data != nil {
		items = slices.Concat(items, watches.Data.Items)
		if validSteamID(steamID) && !watches.Stale && !watches.At.IsZero() {
			_ = d.stores.prices.Observe(steamID, wishCountry, watches.At, wishlistQuotes(watches.Data))
		}
	}
	wishTargets, _ := d.effectiveWishlistTargetsForView(steamID, wishCountry, items)
	histories := d.wishlistPriceHistories(steamID, wishCountry, items)

	now := d.wishlistNow()
	wl, visibleIDs := wishlistTabListSection(t, wishes, &st, wishTargets, histories, now)
	if d.setup == problemSetup {
		wl = compactConnectSection(t, tabWishlist)
	}
	wl.Link = &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}}

	var sections []wire.Section
	var artworkIDs []uint32
	if st.WishFilter == wishFilterAll && st.WishPage == 0 {
		if radar, ids := wishlistDealRadarSection(t, wishes, wishTargets, histories, now); radar != nil {
			sections = append(sections, *radar)
			artworkIDs = append(artworkIDs, ids...)
		}
	}
	st.WatchScope = ""
	if st.SaleOpen {
		sections = append(sections, saleBudgetSection(t, &st, storeCurrency(wishCountry), wishTargets, histories, now, wishes, watches))
	}
	if watches.Data != nil {
		st.WatchScope = steamID
		if d.setup == "" {
			wl.Title = "Steam " + t.wishlist
		}
		sections = append(sections, watchSection(t, watches, &st, wishTargets, histories, d.setup == "" && d.config.AllowsInboxEvents(), now))
	} else if watches.Issue != "" {
		wl.Footer = joinText(wl.Footer, t.message(watches.Issue, false))
	}
	if !st.SaleOpen && len(items) > 0 {
		title := t.sale.title + " · " + storeCurrency(wishCountry)
		if len(sections) > 0 {
			sections[0].Link = &wire.SectionLink{Title: title, Action: wire.Action{ID: saleToggleAction}}
		} else {
			wl.Items = append(wl.Items, button(title, saleToggleAction))
		}
	}
	sections = append(sections, wl)
	if st.WishPage > 0 || st.WishFilter != wishFilterAll {
		artworkIDs = append(artworkIDs, visibleIDs...)
	}
	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}

	return &wire.View{
		Title:        "Steam",
		Sections:     sections,
		State:        ext.EncodeState(st),
		RefreshAfter: int(wishlistTTL.Seconds()),
	}
}

func (a *app) privateProfileTabView(t *text, p reading[player], st pageState) *wire.View {
	name := p.Data.Name
	if name == "" {
		name = t.status
	}
	header := wire.Component{
		Type:     wire.ComponentHeader,
		Title:    name,
		Subtitle: t.presence(p.Data),
		Avatar:   playerAvatar(p.Data, name),
		Badges:   []wire.Badge{{Text: t.guide.privateBadge, Tone: wire.ToneCaution}},
	}
	profile := wire.Section{
		Title:  t.overview,
		Footer: t.message(p.Issue, p.Stale),
		Items:  []wire.Component{header},
	}
	return &wire.View{
		Title:    "Steam",
		State:    ext.EncodeState(st),
		Sections: []wire.Section{profile, privacyRecoverySection(t, problemPrivate, "private-overview", true)},
	}
}

func wishlistDealsSpotlightSection(t *text, r reading[wishList], targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time) (*wire.Section, []uint32) {
	if r.Data == nil || len(r.Data.Items) == 0 {
		return nil, nil
	}
	type dealCandidate struct {
		item      wishItem
		target    WishlistTarget
		hasTarget bool
		targetMet bool
		sig       wishRowSignals
		discount  int
		index     int
	}
	deals := make([]dealCandidate, 0)
	for i, item := range r.Data.Items {
		target, hasTarget := targets[item.AppID]
		met := hasTarget && target.metBy(item.Price)
		sig := wishlistItemSignals(item, r.Data.Store, histories, now)
		discount := 0
		if item.Price != nil {
			discount = item.Price.DiscountPercent
		}
		if !met && sig.low != newLow && !sig.giveaway && discount <= 0 {
			continue
		}
		deals = append(deals, dealCandidate{
			item:      item,
			target:    target,
			hasTarget: hasTarget,
			targetMet: met,
			sig:       sig,
			discount:  discount,
			index:     i,
		})
	}
	if len(deals) == 0 {
		return nil, nil
	}
	slices.SortFunc(deals, func(a, b dealCandidate) int {
		if a.targetMet != b.targetMet {
			if a.targetMet {
				return -1
			}
			return 1
		}
		if (a.sig.low == newLow) != (b.sig.low == newLow) {
			if a.sig.low == newLow {
				return -1
			}
			return 1
		}
		if byDisc := cmp.Compare(b.discount, a.discount); byDisc != 0 {
			return byDisc
		}
		return cmp.Compare(a.index, b.index)
	})
	if len(deals) > dealsSpotlightLimit {
		deals = deals[:dealsSpotlightLimit]
	}

	items := make([]wire.Component, 0, len(deals))
	ids := make([]uint32, 0, len(deals))
	for _, deal := range deals {
		row := wishlistRowWithSignals(t, deal.item, deal.target, deal.hasTarget, deal.sig)
		row.Key = "spotlight-wish-" + appIDText(deal.item.AppID)
		row.Actions = nil
		if deal.item.Price != nil {
			if hist, ok := histories[deal.item.AppID]; ok {
				if spark := priceHistorySpark(hist, deal.item.Price.Currency); spark != nil {
					row.Spark = spark
					row.Thumbnail = nil
					row.Icon = wire.NavIconTag
					row.IconColor = "green"
				}
			}
		}
		items = append(items, row)
		ids = append(ids, deal.item.AppID)
	}
	return &wire.Section{
		Key:       "today-deals",
		Title:     t.overviewUI.dealsSpotlight,
		Icon:      wire.NavIconTag,
		IconColor: "green",
		Link:      &wire.SectionLink{Title: t.overviewUI.viewAllWishlist, Action: wire.Action{ID: openWishlistAction}},
		Footer:    t.message(r.Issue, r.Stale),
		Items:     items,
	}, ids
}

func (a *app) gameNewsPage(ctx context.Context, d *steamData, t *text, st pageState) *wire.View {
	epoch := d.cache.disk.generation()
	options := gameNewsOptions{
		limit:        newsPageLimit,
		gamesLimit:   defaultNewsGames,
		officialOnly: true,
		summary:      d.config.TokenConfig.AllowsPatchNotesSummary(),
	}
	news := a.accountGameNews(ctx, d, t, options)
	navSection := wire.Section{Items: []wire.Component{button(t.back, "back")}}
	if news.Available && len(news.Updates) == 0 {
		navSection.Items = append(navSection.Items, emptyWithIcon(t.noRecentNews, wire.NavIconDoc))
	}
	seen := make(map[string]bool)
	for _, warning := range news.Warnings {
		if !seen[warning.Message] {
			navSection.Footer = joinText(navSection.Footer, warning.Message)
			seen[warning.Message] = true
		}
	}

	sections := []wire.Section{navSection}
	var artworkIDs []uint32
	for _, item := range news.Updates {
		artworkIDs = append(artworkIDs, item.AppID)
		date := time.Unix(item.Date, 0).UTC().Format(time.DateOnly)
		gameTitle := t.gameName(item.AppID, item.GameName)
		subtitle := date
		if item.Label != "" {
			subtitle = date + " · " + item.Label
		}
		cardItems := []wire.Component{{
			Type:      wire.ComponentRow,
			Key:       "news-game-" + item.GID,
			Title:     gameTitle,
			Subtitle:  subtitle,
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(item.AppID), Aspect: wire.ThumbnailAspectWide},
		}}
		if news.SummaryEnabled && item.Excerpt != "" {
			cardItems = append(cardItems, wire.Component{
				Type:  wire.ComponentText,
				Key:   "news-excerpt-" + item.GID,
				Text:  truncateRunes(item.Excerpt, 320),
				Style: "secondary",
			})
		}
		if item.URL != "" {
			cardItems = append(cardItems, wire.Component{
				Type:  wire.ComponentLink,
				Key:   item.GID,
				URL:   item.URL,
				Title: item.Title,
			})
		} else {
			cardItems = append(cardItems, wire.Component{
				Type: wire.ComponentText,
				Key:  "news-title-" + item.GID,
				Text: item.Title,
			})
		}
		sections = append(sections, wire.Section{Items: cardItems})
	}
	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}
	return &wire.View{Title: t.recentNews, State: ext.EncodeState(st), Sections: sections}
}

func (a *app) card(ctx context.Context, r *ext.UIRequest) (view *wire.View, err error) {
	defer func() { a.images.applyArtwork(view) }()
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	ctx = context.WithValue(ctx, viewReadKey{}, true)
	t := a.viewText(r)
	s := a.snapshot(ctx, t.storeLanguage, false, false)
	issue := s.player.Issue
	if issue == "" && s.player.Data != nil && !s.player.Data.Public {
		issue = problemPrivate
	}
	if issue == problemKeyRequired {
		section := wire.Section{
			Footer: t.guide.cardPublicFooter,
			Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: []wire.Stat{
				{Label: t.discounted, Value: discountValue(t, s.wishlist), Detail: t.message(s.wishlist.Issue, s.wishlist.Stale)},
			}}},
		}
		return &wire.View{Title: t.overview, Sections: []wire.Section{section}, RefreshAfter: int(wishlistTTL.Seconds())}, nil
	}
	if card := compactIssueCard(t, issue, s.player.Data); card != nil {
		return card, nil
	}
	identity := wire.Component{Type: wire.ComponentText, Text: t.presence(s.player.Data)}
	if p := s.player.Data; p != nil {
		name := p.Name
		if name == "" {
			name = t.status
		}
		identity = wire.Component{
			Type:     wire.ComponentRow,
			Title:    name,
			Subtitle: t.presence(p),
			Avatar:   playerAvatar(p, name),
		}
		if p.Playing != "" || p.PlayApp != 0 {
			identity.Badge = &wire.Badge{Text: t.inGameBadge, Tone: wire.TonePositive}
		}
	}
	section := wire.Section{
		Footer: t.message(issue, s.player.Stale),
		Items: []wire.Component{
			identity,
			{Type: wire.ComponentStatGrid, Stats: []wire.Stat{
				{Label: t.recentTime, Value: recentValue(t, s.recent), Detail: t.message(s.recent.Issue, s.recent.Stale)},
				{Label: t.discounted, Value: discountValue(t, s.wishlist), Detail: t.message(s.wishlist.Issue, s.wishlist.Stale)},
			}},
		},
	}
	return &wire.View{Title: t.overview, Sections: []wire.Section{section}, RefreshAfter: int(presenceTTL.Seconds())}, nil
}

func recentValue(t *text, r reading[gameList]) string {
	if r.Data == nil {
		return "—"
	}
	return t.playtime(r.Data.Playtime2Weeks)
}

func countValue(list *gameList) string {
	if list == nil {
		return "—"
	}
	return strconv.Itoa(list.Total)
}

func discountValue(t *text, r reading[wishList]) string {
	if r.Data == nil || (r.Data.Total > 0 && r.Data.Checked == 0) {
		return "—"
	}
	if r.Data.Checked < r.Data.Total {
		return fmt.Sprintf(t.atLeast, r.Data.Discounted)
	}
	return strconv.Itoa(r.Data.Discounted)
}

func backlogBadge(t *text, status BacklogStatus) *wire.Badge {
	label := t.backlog.statuses[status]
	if label == "" {
		return nil
	}
	badge := &wire.Badge{Text: label}
	switch status {
	case BacklogPlaying, BacklogCompleted:
		badge.Tone = wire.TonePositive
	case BacklogPaused:
		badge.Tone = wire.ToneCaution
	}
	return badge
}

func formatRatingStars(rating int) string {
	if rating < 1 || rating > maxBacklogRating {
		return ""
	}
	return fmt.Sprintf("★ %d", rating)
}

func ratingBadge(rating int) *wire.Badge {
	label := formatRatingStars(rating)
	if label == "" {
		return nil
	}
	badge := &wire.Badge{Text: label}
	switch {
	case rating >= 4:
		badge.Tone = wire.TonePositive
	case rating <= 2:
		badge.Tone = wire.ToneCaution
	}
	return badge
}

func recentGallerySection(t *text, r reading[gameList], st *pageState, entries map[uint32]BacklogEntry, playingApp uint32, libraryShowsPrivacy bool) wire.Section {
	section := wire.Section{Title: t.recent, Footer: t.message(r.Issue, r.Stale)}
	if r.Data == nil {
		if r.Issue == problemGameDetails {
			if libraryShowsPrivacy {
				section.Items, section.Footer = []wire.Component{{
					Type:      wire.ComponentEmpty,
					Key:       "recent-privacy-hint",
					Title:     section.Footer,
					Detail:    t.guide.gameDetailsCompactHint,
					Icon:      wire.NavIconLock,
					IconColor: "amber",
				}}, ""
			} else {
				section.Items = privacyChecklistItems(t, "recent-privacy")
			}
			return section
		}
		section.Items, section.Footer = []wire.Component{empty(section.Footer)}, ""
		return section
	}
	games := r.Data.Games
	if len(games) == 0 {
		section.Items = []wire.Component{empty(t.noRecent)}
		return section
	}
	start, end := window(len(games), &st.RecentPage)
	tiles := make([]wire.Tile, 0, end-start)
	for _, game := range games[start:end] {
		id := appIDText(game.AppID)
		tile := wire.Tile{
			Key:      recentSection + "-" + id,
			Title:    truncateRunes(t.gameName(game.AppID, game.Name), 40),
			Subtitle: truncateRunes(t.totalTime+" · "+t.playtime(uint64(game.PlaytimeForever)), 80),
			Value:    truncateRunes(t.recentTime+" · "+t.playtime(uint64(game.Playtime2Weeks)), 40),
			Image:    &wire.ImageSource{Ref: appHeaderRef(game.AppID)},
			Action:   &wire.Action{ID: recentSection + "-game-" + id},
		}
		if badge := backlogBadge(t, entries[game.AppID].Status); badge != nil {
			tile.Badge = badge
		} else if playingApp != 0 && playingApp == game.AppID {
			tile.Badge = &wire.Badge{Text: t.inGameBadge, Tone: wire.TonePositive}
		} else if badge := ratingBadge(entries[game.AppID].Rating); badge != nil {
			tile.Badge = badge
		}
		tiles = append(tiles, tile)
	}
	maxCols := 3
	if len(tiles) <= 2 {
		maxCols = 2
	}
	section.Items = append(section.Items, wire.Component{
		Type:       wire.ComponentGrid,
		Key:        "recent-gallery",
		Tiles:      tiles,
		MaxColumns: maxCols,
	})
	addPager(t, &section, recentSection, start, end, len(games))
	if r.Data.Truncated {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.capped, len(r.Data.Games), r.Data.Total))
	}
	return section
}

func hasActiveLibraryFilters(st *pageState) bool {
	return st.Query != "" ||
		st.PlayStatus != playStatusAll ||
		st.BacklogFilter != backlogFilterAll ||
		st.RatingFilter != ratingFilterAll ||
		st.TagFilter != ""
}

func libraryEmptyMessage(t *text, st *pageState) string {
	extraFilters := st.BacklogFilter != backlogFilterAll || st.RatingFilter != ratingFilterAll || st.TagFilter != ""
	switch {
	case extraFilters:
		return t.noFilteredMatches
	case st.Query != "" && st.PlayStatus != playStatusAll:
		return t.noFilteredMatches
	case st.Query != "":
		return t.noMatches
	case st.PlayStatus == playStatusPlayed:
		return t.noPlayedGames
	case st.PlayStatus == playStatusUnplayed:
		return t.noUnplayedGames
	default:
		return t.noGames
	}
}

func gamesSection(t *text, kind string, r reading[gameList], st *pageState, entries map[uint32]BacklogEntry) (wire.Section, []game) {
	title, emptyMessage, sectionIcon := t.recent, t.noRecent, wire.NavIconClock
	index := &st.RecentPage
	if kind == librarySection {
		title, emptyMessage, sectionIcon, index = t.library, libraryEmptyMessage(t, st), wire.NavIconList, &st.LibraryPage
	}
	section := wire.Section{Title: title, Icon: sectionIcon, Footer: t.message(r.Issue, r.Stale)}
	if r.Data == nil {
		if r.Issue == problemGameDetails {
			section.Items = privacyChecklistItems(t, kind+"-privacy")
			return section, nil
		}
		section.Items, section.Footer = []wire.Component{emptyWithIcon(section.Footer, wire.NavIconInfo)}, ""
		return section, nil
	}
	games := r.Data.Games
	if kind == librarySection {
		if len(r.Data.Games) > 0 || hasActiveLibraryFilters(st) {
			f := t.libraryFilters
			section.Items = append(section.Items,
				wire.Component{
					Type:   wire.ComponentSegmented,
					Key:    "library-play-status",
					Name:   playStatusField,
					Value:  st.PlayStatus,
					Action: &wire.Action{ID: playStatusAction},
					Choices: []wire.Choice{
						{Value: playStatusAll, Title: t.playStatusAll},
						{Value: playStatusPlayed, Title: t.playStatusPlayed},
						{Value: playStatusUnplayed, Title: t.playStatusUnplayed},
					},
				},
				wire.Component{
					Type:   wire.ComponentSegmented,
					Key:    "library-rating-filter",
					Name:   ratingFilterField,
					Value:  st.RatingFilter,
					Action: &wire.Action{ID: ratingFilterAction},
					Choices: []wire.Choice{
						{Value: ratingFilterAll, Title: f.ratingAll},
						{Value: ratingFilterRated, Title: f.ratingRated},
						{Value: ratingFilter4Plus, Title: f.rating4Plus},
					},
				},
				wire.Component{
					Type:  wire.ComponentField,
					Key:   "library-backlog-filter",
					Kind:  wire.FieldKindChoice,
					Label: f.backlogLabel,
					Name:  backlogFilterField,
					Value: st.BacklogFilter,
					Choices: []wire.Choice{
						{Value: backlogFilterAll, Title: f.backlogAll},
						{Value: backlogFilterPlaying, Title: f.backlogPlaying},
						{Value: backlogFilterCompleted, Title: f.backlogCompleted},
						{Value: backlogFilterPaused, Title: f.backlogPaused},
						{Value: backlogFilterWant, Title: f.backlogWant},
						{Value: backlogFilterUnmarked, Title: f.backlogUnmarked},
					},
				},
			)
			tags := collectLibraryTags(r.Data.Games, entries)
			if len(tags) > 0 || st.TagFilter != "" {
				tagChoices := make([]wire.Choice, 0, len(tags)+2)
				tagChoices = append(tagChoices, wire.Choice{Value: "", Title: f.tagAll})
				hasSelected := st.TagFilter == ""
				for _, tag := range tags {
					tagChoices = append(tagChoices, wire.Choice{Value: tag, Title: tag})
					if strings.EqualFold(tag, st.TagFilter) {
						hasSelected = true
					}
				}
				if !hasSelected {
					tagChoices = append(tagChoices, wire.Choice{Value: st.TagFilter, Title: st.TagFilter})
				}
				section.Items = append(section.Items, wire.Component{
					Type:    wire.ComponentField,
					Key:     "library-tag-filter",
					Kind:    wire.FieldKindChoice,
					Label:   f.tagLabel,
					Name:    tagFilterField,
					Value:   st.TagFilter,
					Choices: tagChoices,
				})
			}
			section.Items = append(section.Items, wire.Component{
				Type:   wire.ComponentButton,
				Key:    "library-filters-apply",
				Title:  f.applyFilters,
				Action: &wire.Action{ID: libraryFilterAction, Submit: true},
			})
			if hasActiveLibraryFilters(st) {
				section.Items = append(section.Items, wire.Component{
					Type:   wire.ComponentButton,
					Key:    "library-filters-clear",
					Title:  f.clearFilters,
					Action: &wire.Action{ID: libraryFilterClear},
				})
			}
			section.Items = append(section.Items, wire.Component{Type: wire.ComponentDivider, Key: "library-filters-divider"})
		}
		games = filterLibraryGames(games, entries, st.Query, st.Sort, st.PlayStatus, st.BacklogFilter, st.RatingFilter, st.TagFilter)
	}
	if len(games) == 0 {
		section.Items = append(section.Items, emptyWithIcon(emptyMessage, sectionIcon))
	}
	start, end := window(len(games), index)
	visible := games[start:end]
	for _, game := range visible {
		subtitle := t.totalTime + " · " + t.playtime(uint64(game.PlaytimeForever))
		if kind == recentSection {
			subtitle = t.recentTime + " · " + t.playtime(uint64(game.Playtime2Weeks)) + "  /  " + subtitle
		} else if game.RtimeLastPlayed > 0 {
			subtitle += " · " + fmt.Sprintf(t.lastPlayedRow, game.lastPlayedAt().Format(time.DateOnly))
		}
		id := appIDText(game.AppID)
		row := wire.Component{
			Type:      wire.ComponentRow,
			Key:       kind + "-" + id,
			Title:     t.gameName(game.AppID, game.Name),
			Subtitle:  subtitle,
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(game.AppID), Aspect: wire.ThumbnailAspectWide},
			Action:    &wire.Action{ID: kind + "-game-" + id},
		}
		entry := entries[game.AppID]
		if badge := backlogBadge(t, entry.Status); badge != nil {
			row.Badge = badge
			if stars := formatRatingStars(entry.Rating); stars != "" {
				row.Value = stars
			}
		} else if badge := ratingBadge(entry.Rating); badge != nil {
			row.Badge = badge
		}
		section.Items = append(section.Items, row)
	}
	addPager(t, &section, kind, start, end, len(games))
	if r.Data.Truncated {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.capped, len(r.Data.Games), r.Data.Total))
	}
	return section, visible
}

func wishlistSection(t *text, r reading[wishList], st *pageState, targets map[uint32]WishlistTarget) wire.Section {
	section := wire.Section{Title: t.wishlist, Icon: wire.NavIconStar, Footer: t.message(r.Issue, r.Stale)}
	if r.Data == nil {
		section.Items, section.Footer = []wire.Component{emptyWithIcon(section.Footer, wire.NavIconInfo)}, ""
		return section
	}
	items := r.Data.Items
	if len(items) == 0 {
		section.Items = []wire.Component{emptyWithIcon(t.noWishes, wire.NavIconStar)}
	}
	start, end := window(len(items), &st.WishPage)
	for _, item := range items[start:end] {
		target, hasTarget := targets[item.AppID]
		section.Items = append(section.Items, wishlistRow(t, item, target, hasTarget))
	}
	addPager(t, &section, wishSection, start, end, len(items))
	if r.Data.Total > len(items) {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.capped, len(items), r.Data.Total))
	}
	return section
}

func lastPlayedStat(t *text, g game) wire.Stat {
	if g.RtimeLastPlayed > 0 {
		return wire.Stat{
			Label:  t.lastPlayedLabel,
			Value:  g.lastPlayedAt().Format(time.DateOnly),
			Detail: t.lastPlayedSteamDetail,
		}
	}
	if g.PlaytimeForever == 0 {
		return wire.Stat{Label: t.lastPlayedLabel, Value: t.lastPlayedNever}
	}
	return wire.Stat{Label: t.lastPlayedLabel, Value: t.lastPlayedUnknown}
}

func achievementRowTitle(t *text, item rankedAchievement) string {
	if item.Name != "" {
		return item.Name
	}
	if item.Hidden != nil && *item.Hidden && item.UnlockTime == 0 {
		return t.achDetail.hiddenTitle
	}
	if item.APIName != "" {
		return item.APIName
	}
	if item.id != "" {
		return item.id
	}
	return t.achDetail.hiddenTitle
}

func (a *app) gameDetail(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	reqMeta := uiReqMetaFrom(ctx)
	view := &wire.View{Title: t.details, State: ext.EncodeState(st)}
	p := d.account(ctx, profileTTL, refresh)
	var games reading[gameList]
	if st.From == recentSection {
		games = d.recentGames(ctx, p, refresh)
	} else {
		games = d.ownedGames(ctx, p, refresh)
	}
	if games.Data == nil {
		if games.Issue == problemGameDetails {
			items := append([]wire.Component{button(t.back, "back")}, privacyChecklistItems(t, "detail-privacy")...)
			items = append(items, button(t.refresh, "refresh"))
			view.Sections = []wire.Section{{
				Title:     t.guide.privacySectionTitle,
				Icon:      wire.NavIconLock,
				IconColor: "amber",
				Footer:    t.message(games.Issue, games.Stale),
				Items:     items,
			}}
			return view
		}
		section := wire.Section{Link: detailRefreshLink(t, nil), Items: []wire.Component{button(t.back, "back"), empty(t.message(games.Issue, games.Stale))}}
		view.Sections = []wire.Section{section}
		return view
	}
	i := slices.IndexFunc(games.Data.Games, func(g game) bool { return g.AppID == st.AppID })
	if i < 0 {
		section := wire.Section{Link: detailRefreshLink(t, nil), Items: []wire.Component{button(t.back, "back"), empty(t.missingGame)}}
		view.Sections = []wire.Section{section}
		return view
	}
	item := games.Data.Games[i]
	if st.From == recentSection && item.RtimeLastPlayed == 0 {
		if owned, _, ok := d.cachedOwnedGame(item.AppID); ok {
			item.RtimeLastPlayed = owned.RtimeLastPlayed
		}
	}

	steamID, _ := d.readID(p)
	entry, _, backlogErr := a.backlog.Get(steamID, item.AppID)
	marked := entry.hasAnnotation()
	var highlights achievementHighlights
	newsRes := newGameNewsResult(d.config.TokenConfig.AllowsPatchNotesSummary())
	var reads sync.WaitGroup
	reads.Go(func() {
		highlights = a.readAchievementHighlights(ctx, p, item.AppID, t.storeLanguage, refresh, entry.PinnedAchievements)
	})
	reads.Go(func() {
		if a.publicData == nil {
			return
		}
		newsCtx, cancel := context.WithTimeout(ctx, detailSupplementBudget)
		defer cancel()
		a.publicData.collectGameNews(newsCtx, []game{item}, gameNewsOptions{
			refresh:      refresh,
			limit:        detailNewsLimit,
			gamesLimit:   1,
			officialOnly: true,
			summary:      newsRes.SummaryEnabled,
		}, d, steamID, t, &newsRes)
	})
	var savedTopic *GameTopic
	if d.stores.topics != nil {
		savedTopic, _ = d.stores.topics.Get(item.AppID, "")
	}
	reads.Wait()
	summary := summarizeGame(item.AppID, item.Name, games.Data, nil, highlights.progress.Data, savedTopic)
	id := appIDText(item.AppID)
	title := t.gameName(item.AppID, summary.Name)

	badges := []wire.Badge{{Text: t.storeUI.inLibraryBadge, Color: "blue"}}
	if backlogErr == nil && marked {
		if b := backlogBadge(t, entry.Status); b != nil {
			badges = append(badges, *b)
		}
		if b := ratingBadge(entry.Rating); b != nil {
			badges = append(badges, *b)
		}
	}

	lastStat := lastPlayedStat(t, item)
	headerFacts := []wire.Fact{
		{Icon: wire.NavIconClock, Label: t.totalTime, Value: t.playtime(uint64(item.PlaytimeForever))},
	}
	if st.From == recentSection || item.Playtime2Weeks > 0 {
		headerFacts = append(headerFacts, wire.Fact{
			Icon:  wire.NavIconClock,
			Label: t.recentTime,
			Value: t.playtime(uint64(item.Playtime2Weeks)),
		})
	}
	headerFacts = append(headerFacts, wire.Fact{
		Icon:  wire.NavIconCalendar,
		Label: lastStat.Label,
		Value: lastStat.Value,
	})
	if summary.Achievements != nil && summary.Achievements.Total > 0 {
		headerFacts = append(headerFacts, wire.Fact{
			Icon:  wire.NavIconStar,
			Label: t.achievements,
			Value: fmt.Sprintf("%d / %d", summary.Achievements.Unlocked, summary.Achievements.Total),
		})
	}

	progress := highlights.progress
	achievement := wire.Section{Key: "game-achievements", Title: t.achievements, Icon: wire.NavIconStar}
	if progress.Data != nil {
		achievement.Footer = t.message(progress.Issue, progress.Stale)
	}
	switch {
	case progress.Data == nil:
		achievement.Items = []wire.Component{emptyWithIcon(t.message(progress.Issue, false), wire.NavIconStar)}
	case progress.Data.Total == 0:
		achievement.Items = []wire.Component{emptyWithIcon(t.noAchievements, wire.NavIconStar)}
	default:
		ratio := float64(progress.Data.Unlocked) / float64(progress.Data.Total)
		gaugeColor := wire.ColorAmber
		if ratio >= 0.75 {
			gaugeColor = wire.ColorGreen
		} else if ratio >= 0.25 {
			gaugeColor = wire.ColorBlue
		}
		unlockedText := fmt.Sprintf(t.unlocked, progress.Data.Unlocked, progress.Data.Total)
		remaining := progress.Data.Total - progress.Data.Unlocked

		var focusTile wire.Tile
		switch {
		case remaining <= 0:
			focusTile = wire.Tile{
				Key:      "game-ach-focus-" + id,
				Title:    truncateRunes(t.achDetail.perfected, 40),
				Subtitle: truncateRunes(unlockedText, 80),
				Value:    "100%",
				Icon:     wire.NavIconCheck,
				Color:    wire.ColorGreen,
			}
		case len(highlights.easiestLocked) > 0:
			next := highlights.easiestLocked[0]
			focusTitle := t.achDetail.nextSprint
			if len(highlights.pins) > 0 {
				focusTitle = t.achDetail.pinned
			}
			val := fmt.Sprintf(t.achDetail.remainingFmt, remaining)
			if next.GlobalPercent != nil {
				val = fmt.Sprintf("%.1f%%", *next.GlobalPercent)
			}
			focusTile = wire.Tile{
				Key:      "game-ach-focus-" + id,
				Title:    truncateRunes(focusTitle, 40),
				Subtitle: truncateRunes(achievementRowTitle(t, next), 80),
				Value:    truncateRunes(val, 40),
				Icon:     wire.NavIconStar,
				Color:    wire.ColorAmber,
			}
		default:
			focusTile = wire.Tile{
				Key:      "game-ach-focus-" + id,
				Title:    truncateRunes(t.achievements, 40),
				Subtitle: truncateRunes(unlockedText, 80),
				Value:    truncateRunes(fmt.Sprintf(t.achDetail.remainingFmt, remaining), 40),
				Icon:     wire.NavIconStar,
				Color:    wire.ColorBlue,
			}
		}

		achievement.Items = append(achievement.Items, wire.Component{
			Type:       wire.ComponentGrid,
			Key:        "game-ach-summary-" + id,
			MaxColumns: 2,
			Tiles: []wire.Tile{
				gaugeTile("game-ach-gauge-"+id, t.achievements, unlockedText, "", "", gaugeColor, ratio),
				focusTile,
			},
		})
		if len(highlights.easiestLocked) == 0 && len(highlights.recentUnlocked) == 0 {
			achievement.Items = append(achievement.Items, wire.Component{
				Type:   wire.ComponentProgress,
				Key:    "game-ach-progress-" + id,
				Label:  t.achievements,
				Ratio:  pluginkit.Ratio(ratio),
				Detail: unlockedText,
			})
		}
		if len(highlights.easiestLocked) > 0 {
			heading := t.achDetail.easiestLocked
			if len(highlights.pins) > 0 {
				heading = t.achDetail.sprintTargets
			}
			achievement.Items = append(achievement.Items, wire.Component{
				Type:  wire.ComponentText,
				Key:   "ach-easiest-heading",
				Text:  heading,
				Style: "headline",
			})
			for idx, ach := range highlights.easiestLocked {
				isHidden := ach.Hidden != nil && *ach.Hidden
				row := wire.Component{
					Type:      wire.ComponentRow,
					Key:       fmt.Sprintf("ach-locked-%d", idx),
					Title:     truncateRunes(achievementRowTitle(t, ach), 120),
					Icon:      wire.NavIconStar,
					IconColor: "amber",
				}
				if isHidden {
					row.Icon = wire.NavIconLock
					row.IconColor = "gray"
					row.Subtitle = t.achDetail.hiddenDetail
				} else if ach.Description != "" {
					row.Subtitle = truncateRunes(ach.Description, 160)
				}
				if ach.GlobalPercent != nil {
					row.Value = fmt.Sprintf("%.1f%%", *ach.GlobalPercent)
				}
				if backlogErr == nil {
					label, action := t.achDetail.pin, achievementPinAction
					if slices.Contains(highlights.pins, ach.id) {
						row.Badge = &wire.Badge{Text: t.achDetail.pinned, Tone: wire.TonePositive}
						label, action = t.achDetail.unpin, achievementUnpinAction
					}
					row.Actions = []wire.RowAction{{Title: label, Action: wire.Action{ID: action, Values: map[string]string{"target": achievementToken(ach.id)}}}}
				}
				achievement.Items = append(achievement.Items, row)
			}
		}
		if len(highlights.recentUnlocked) > 0 {
			achievement.Items = append(achievement.Items, wire.Component{
				Type:  wire.ComponentText,
				Key:   "ach-recent-heading",
				Text:  t.achDetail.recentUnlocked,
				Style: "headline",
			})
			for idx, ach := range highlights.recentUnlocked {
				date := time.Unix(ach.UnlockTime, 0).UTC().Format(time.DateOnly)
				subtitle := fmt.Sprintf(t.achDetail.unlockedOn, date)
				if ach.Description != "" {
					subtitle += " · " + truncateRunes(ach.Description, 140)
				}
				row := wire.Component{
					Type:      wire.ComponentRow,
					Key:       fmt.Sprintf("ach-unlocked-%d", idx),
					Title:     truncateRunes(achievementRowTitle(t, ach), 120),
					Subtitle:  subtitle,
					Icon:      wire.NavIconCheck,
					IconColor: "green",
				}
				if ach.GlobalPercent != nil {
					row.Value = fmt.Sprintf("%.1f%%", *ach.GlobalPercent)
				}
				achievement.Items = append(achievement.Items, row)
			}
		}
	}

	newsSection := wire.Section{Key: "game-news", Title: t.recentNews, Icon: wire.NavIconDoc}
	if len(newsRes.Updates) > 0 {
		for _, post := range newsRes.Updates {
			date := time.Unix(post.Date, 0).UTC().Format(time.DateOnly)
			if post.URL != "" {
				newsSection.Items = append(newsSection.Items, wire.Component{
					Type:  wire.ComponentLink,
					Key:   "detail-news-" + post.GID,
					Title: post.Title + " · " + date,
					URL:   post.URL,
				})
			} else {
				newsSection.Items = append(newsSection.Items, wire.Component{
					Type:     wire.ComponentRow,
					Key:      "detail-news-" + post.GID,
					Title:    post.Title,
					Subtitle: date,
					Icon:     wire.NavIconDoc,
				})
			}
			if newsRes.SummaryEnabled && post.Excerpt != "" {
				newsSection.Items = append(newsSection.Items, wire.Component{
					Type:  wire.ComponentText,
					Key:   "detail-news-excerpt-" + post.GID,
					Text:  truncateRunes(post.Excerpt, 280),
					Style: "secondary",
				})
			}
		}
	} else {
		newsSection.Items = []wire.Component{emptyWithIcon(t.noRecentNews, wire.NavIconDoc)}
		for _, w := range newsRes.Warnings {
			if w.Message != "" {
				newsSection.Footer = joinText(newsSection.Footer, w.Message)
				break
			}
		}
	}

	sideFacts := []wire.Component{
		detailMetaRow("game-side-playtime-"+id, t.totalTime, t.playtime(uint64(item.PlaytimeForever)), wire.NavIconClock),
	}
	if item.Playtime2Weeks > 0 {
		sideFacts = append(sideFacts, detailMetaRow("game-side-recent-"+id, t.recentTime, t.playtime(uint64(item.Playtime2Weeks)), wire.NavIconClock))
	}
	lastRow := detailMetaRow("game-side-last-"+id, lastStat.Label, lastStat.Value, wire.NavIconCalendar)
	if lastStat.Detail != "" {
		lastRow.Subtitle = lastStat.Detail
	}
	sideFacts = append(sideFacts, lastRow)

	topicTitle := t.topics.openGameHubBtn
	topicSub := ""
	if summary.Topic != nil {
		topicTitle = t.topics.openTopicBtn
		topicSub = fmt.Sprintf(t.topics.countsFmt, summary.Topic.Sections, summary.Topic.Tables, summary.Topic.Drills)
		if summary.Topic.LastSectionTitle != "" {
			topicSub = truncateRunes(fmt.Sprintf(t.topics.resumeFmt, summary.Topic.LastSectionTitle), 80)
		}
	} else if item.AppID == mahjongSoulAppID {
		topicTitle = t.topics.openMahjongHubBtn
	}
	sideLinks := []wire.Component{
		detailActionRow(openTopicPrefix+id, topicTitle, topicSub, wire.NavIconDoc, "blue", openTopicPrefix+id),
		detailActionRow("open-store-page-"+id, t.storeUI.openStorePageBtn, "", wire.NavIconTag, "green", openStorePagePrefix+id),
		{Type: wire.ComponentLink, Key: "game-store-link-" + id, Title: t.store, URL: storeLink(item.AppID)},
		{Type: wire.ComponentLink, Key: "game-community-link-" + id, Title: t.communityHub, URL: communityLink(item.AppID)},
	}

	identity := gameDetailIdentity{
		AppID:        item.AppID,
		Title:        title,
		Subtitle:     t.storeUI.ownershipOwnedNote,
		Badges:       badges,
		Facts:        headerFacts,
		BackTitle:    t.back,
		SectionKey:   "game-overview",
		SectionTitle: t.details,
		SectionIcon:  wire.NavIconDoc,
		Footer:       t.message(games.Issue, games.Stale),
		HeaderKey:    "game-header-" + id,
	}
	if note := truncateRunes(entry.Note, 100); note != "" && !st.EditBacklog {
		identity.ExtraItems = []wire.Component{{Type: wire.ComponentText, Key: "backlog-summary-note", Text: t.backlog.note + " · " + note, Style: "secondary"}}
	}
	sideSpec := gameDetailSideSpec{
		Key:      "game-side-info",
		Title:    t.topics.gameInfoTitle,
		Icon:     wire.NavIconInfo,
		AppID:    item.AppID,
		CoverKey: "hero-" + id,
		CoverAlt: title,
		Facts:    sideFacts,
		Links:    sideLinks,
	}

	st.BacklogAccount = steamID
	mainSections := []wire.Section{
		achievement,
		newsSection,
		backlogDetailSection(t, entry, marked, backlogErr, st.EditBacklog),
	}
	return buildGameDetailView(t, reqMeta, identity, mainSections, sideSpec, ext.EncodeState(st), nil)
}

func backlogSection(t *text, owned *gameList, recent reading[gameList], entries map[uint32]BacklogEntry, issue problem) wire.Section {
	section := wire.Section{Title: t.backlog.title, Icon: wire.NavIconTag}
	if issue != "" {
		section.Items = []wire.Component{empty(t.message(issue, false))}
		return section
	}
	counts := backlogCounts(backlogGames(owned, recent, entries))
	for _, buckets := range [][]string{backlogBuckets[:4], backlogBuckets[4:]} {
		stats := make([]wire.Stat, 0, len(buckets))
		for _, bucket := range buckets {
			stats = append(stats, wire.Stat{Label: t.backlog.bucketTitle(bucket), Value: strconv.Itoa(counts[bucket])})
		}
		section.Items = append(section.Items, wire.Component{Type: wire.ComponentStatGrid, Stats: stats})
	}
	section.Footer = t.backlog.overlap
	if owned.Truncated {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.capped, len(owned.Games), owned.Total))
	}
	return section
}

func backlogDetailSection(t *text, entry BacklogEntry, marked bool, loadErr error, editing bool) wire.Section {
	section := wire.Section{Key: "game-backlog", Title: t.backlog.annotation, Icon: wire.NavIconTag}
	if loadErr != nil {
		section.Items = []wire.Component{emptyWithIcon(t.message(problemBacklogStore, false), wire.NavIconWarning)}
		return section
	}
	status := entry.Status
	if t.backlog.statuses[status] == "" {
		status = ""
	}
	updatedText := ""
	if marked {
		updatedText = t.backlog.updatedAtUnknown
		if !entry.UpdatedAt.IsZero() {
			updatedText = fmt.Sprintf(t.backlog.updatedAt, entry.UpdatedAt.UTC().Format(time.DateOnly))
		}
	}

	if !editing {
		if !marked {
			section.Items = []wire.Component{
				{Type: wire.ComponentText, Key: "backlog-unmarked", Text: t.backlog.unmarked, Style: "secondary"},
				{
					Type:   wire.ComponentButton,
					Key:    "backlog-edit-open",
					Title:  t.backlog.addBtn,
					Action: &wire.Action{ID: backlogEditToggleAction},
				},
			}
			return section
		}

		statusVal := t.backlog.statusUnset
		if status != "" {
			statusVal = t.backlog.statuses[status]
		}
		summaryRow := wire.Component{
			Type:     wire.ComponentRow,
			Key:      "backlog-summary-status",
			Title:    t.backlog.status,
			Value:    statusVal,
			Subtitle: updatedText,
			Icon:     wire.NavIconTag,
		}
		if b := backlogBadge(t, status); b != nil {
			summaryRow.Badge = b
			summaryRow.Value = ""
		}
		if stars := formatRatingStars(entry.Rating); stars != "" {
			summaryRow.Value = stars
		}
		section.Items = append(section.Items, summaryRow)

		if len(entry.Tags) > 0 {
			section.Items = append(section.Items, wire.Component{
				Type:     wire.ComponentRow,
				Key:      "backlog-summary-tags",
				Title:    t.backlog.tags,
				Subtitle: strings.Join(entry.Tags, ", "),
				Icon:     wire.NavIconList,
			})
		}
		section.Items = append(section.Items, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "backlog-edit-open",
			Title:  t.backlog.editBtn,
			Action: &wire.Action{ID: backlogEditToggleAction},
		})
		return section
	}

	if !marked {
		section.Items = append(section.Items, wire.Component{Type: wire.ComponentText, Key: "backlog-unmarked", Text: t.backlog.unmarked, Style: "secondary"})
	} else {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentText, Key: "backlog-updated-at", Text: updatedText, Style: "secondary",
		})
	}
	choices := make([]wire.Choice, 0, len(backlogStatuses)+1)
	choices = append(choices, wire.Choice{Value: "", Title: t.backlog.statusUnset})
	for _, value := range backlogStatuses {
		choices = append(choices, wire.Choice{Value: string(value), Title: t.backlog.statuses[value]})
	}
	ratingChoices := []wire.Choice{
		{Value: "0", Title: t.backlog.unrated},
		{Value: "5", Title: "5 ★"},
		{Value: "4", Title: "4 ★"},
		{Value: "3", Title: "3 ★"},
		{Value: "2", Title: "2 ★"},
		{Value: "1", Title: "1 ★"},
	}
	ratingValue := "0"
	if entry.Rating >= 1 && entry.Rating <= maxBacklogRating {
		ratingValue = strconv.Itoa(entry.Rating)
	}
	section.Items = append(section.Items,
		wire.Component{
			Type: wire.ComponentField, Key: "backlog-field-status", Kind: wire.FieldKindChoice, Label: t.backlog.status, Name: backlogStatusField,
			Value: string(status), Choices: choices,
		},
		wire.Component{
			Type: wire.ComponentField, Key: "backlog-field-rating", Kind: wire.FieldKindChoice, Label: t.backlog.rating, Name: backlogRatingField,
			Value: ratingValue, Choices: ratingChoices,
		},
		wire.Component{
			Type: wire.ComponentField, Key: "backlog-field-note", Kind: wire.FieldKindMultiline, Label: t.backlog.note, Name: backlogNoteField,
			Value: entry.Note, Placeholder: t.backlog.notePlaceholder, Detail: t.backlog.noteDetail,
		},
		wire.Component{
			Type: wire.ComponentField, Key: "backlog-field-tags", Kind: wire.FieldKindText, Label: t.backlog.tags, Name: backlogTagsField,
			Value: strings.Join(entry.Tags, ", "), Placeholder: t.backlog.tagsPlaceholder, Detail: t.backlog.tagsDetail,
		},
		wire.Component{
			Type: wire.ComponentButton, Key: "backlog-save-btn", Title: t.backlog.save, Action: &wire.Action{ID: "backlog-save", Submit: true},
		},
		wire.Component{
			Type: wire.ComponentButton, Key: "backlog-edit-cancel", Title: t.backlog.cancelEdit, Action: &wire.Action{ID: backlogEditToggleAction},
		},
	)
	if marked {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentButton, Key: "backlog-clear-btn", Title: t.backlog.clear, Role: "destructive",
			Action: &wire.Action{ID: "backlog-clear", Confirm: t.backlog.confirmClear},
		})
	}
	return section
}

func (a *app) backlogAction(ctx context.Context, r *ext.UIRequest, t *text, st pageState) (*wire.ActionResult, error) {
	if !validSteamID(st.BacklogAccount) {
		return nil, invalid(t.invalidAction)
	}
	args := backlogMarkArgs{AppID: st.AppID, Clear: r.Action == "backlog-clear"}
	if !args.Clear {
		if rawStatus, ok := r.Values[backlogStatusField]; ok {
			status := BacklogStatus(rawStatus)
			args.Status = &status
			if status == "" {
				args.allowEmptyStatus = true
			}
		}
		if rawRating, ok := r.Values[backlogRatingField]; ok {
			rating, err := parseBacklogRatingInput(rawRating)
			if err != nil {
				return nil, invalid(t.backlog.invalidRating)
			}
			args.Rating = &rating
		}
		if rawNote, ok := r.Values[backlogNoteField]; ok {
			note, err := cleanBacklogNoteInput(rawNote)
			if err != nil {
				return nil, invalid(t.backlog.invalidNote)
			}
			args.Note = &note
		}
		if rawTags, ok := r.Values[backlogTagsField]; ok {
			tags, err := parseBacklogTagsInput(rawTags)
			if err != nil {
				return nil, invalid(t.backlog.invalidTags)
			}
			args.Tags = &tags
		}
	}
	if args.validate() != nil {
		return nil, invalid(t.invalidAction)
	}
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	d := a.steamData
	id, issue := d.backlogMarkID(ctx)
	var saved *BacklogEntry
	if issue == "" {
		if id != st.BacklogAccount {
			return nil, invalid(t.backlog.accountChanged)
		}
		saved, issue = a.markBacklog(ctx, id, args)
	}
	if issue != "" {
		return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
	}
	toast := t.backlog.saved
	if args.Clear || saved == nil {
		toast = t.backlog.cleared
	}
	st.EditBacklog = false
	return &wire.ActionResult{View: a.accountPage(ctx, d, t, st, false), Toast: toast}, nil
}

func window(total int, index *int) (start, end int) {
	*index = min(max(0, (total-1)/pageSize), max(0, *index))
	start = *index * pageSize
	return start, min(start+pageSize, total)
}

func addPager(t *text, section *wire.Section, kind string, start, end, total int) {
	if start > 0 {
		section.Items = append(section.Items, button(t.previous, kind+"-previous"))
	}
	if end < total {
		section.Items = append(section.Items, button(t.next, kind+"-next"))
	}
	if total > pageSize {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.showing, start+1, end, total))
	}
}

func button(title, action string) wire.Component {
	return wire.Component{Type: wire.ComponentButton, Title: title, Action: &wire.Action{ID: action}}
}

func aiComposeRow(t *text, title, action string) wire.Component {
	hint := t.composeHint
	switch action {
	case gameRecommendAction:
		hint = t.ai.discoveryReady
	case libraryRecommendAction:
		hint = t.ai.libraryReady
	}
	return wire.Component{
		Type:      wire.ComponentRow,
		Key:       action,
		Title:     title,
		Subtitle:  hint,
		Icon:      wire.NavIconBolt,
		IconColor: "blue",
		Badge:     &wire.Badge{Text: t.aiBadge, Color: "blue"},
		Action:    &wire.Action{ID: action},
	}
}

func empty(message string) wire.Component {
	return wire.Component{Type: wire.ComponentEmpty, Title: message}
}

func emptyWithIcon(message, icon string) wire.Component {
	return wire.Component{Type: wire.ComponentEmpty, Title: message, Icon: icon}
}

func joinText(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + " " + b
}
