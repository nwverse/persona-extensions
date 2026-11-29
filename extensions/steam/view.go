package main

import (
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
	pageSize           = 12
	recentSection      = "recent"
	librarySection     = "library"
	wishSection        = "wishlist"
	playStatusAction   = "play-status"
	playStatusField    = "play_status"
	gameNewsAction     = "game-news"
	newsPageLimit      = 5
	backlogStatusField = "backlog_status"
	backlogRatingField = "backlog_rating"
	backlogNoteField   = "backlog_note"
	backlogTagsField   = "backlog_tags"
	recapAction        = "playtime-recap"
	recapPeriodAction  = "recap-period"
)

type pageState struct {
	Query          string      `json:"query,omitempty"`
	Sort           string      `json:"sort,omitempty"`
	PlayStatus     string      `json:"play_status,omitempty"`
	RecentPage     int         `json:"recent_page,omitempty"`
	LibraryPage    int         `json:"library_page,omitempty"`
	WishPage       int         `json:"wishlist_page,omitempty"`
	AppID          uint32      `json:"appid,omitempty"`
	From           string      `json:"from,omitempty"`
	News           bool        `json:"news,omitempty"`
	SetupGuide     bool        `json:"setup_guide,omitempty"`
	Storage        bool        `json:"storage,omitempty"`
	BacklogAccount string      `json:"backlog_account,omitempty"`
	TargetAccount  string      `json:"target_account,omitempty"`
	Recap          recapPeriod `json:"recap,omitempty"`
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

func (a *app) readState(r *ext.UIRequest, t *text) (pageState, error) {
	var st pageState
	if len(r.State) > 2048 || r.DecodeState(&st) != nil ||
		st.RecentPage < 0 || st.RecentPage > maxGames/pageSize ||
		st.LibraryPage < 0 || st.LibraryPage > maxGames/pageSize ||
		st.WishPage < 0 || st.WishPage > maxWishlistItems/pageSize ||
		(st.SetupGuide && (st.News || st.AppID != 0 || st.Recap != "")) ||
		(st.Storage && (st.News || st.SetupGuide || st.AppID != 0 || st.Recap != "")) ||
		(st.Recap != "" && (!slices.Contains(recapPeriods[:], st.Recap) || st.News || st.AppID != 0)) ||
		(st.AppID != 0 && (st.News || (st.From != recentSection && st.From != librarySection && st.From != wishSection && st.From != storeSection))) {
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
	if st.AppID == 0 {
		st.From, st.BacklogAccount, st.TargetAccount = "", "", ""
	}
	st.Query = a.viewQuery(st.Query)
	return st, nil
}

func (a *app) render(ctx context.Context, r *ext.UIRequest) (*wire.View, error) {
	t := a.viewText(r)
	st, err := a.readState(r, t)
	if err != nil {
		return nil, err
	}
	view := a.page(ctx, t, st, false)
	a.images.applyArtwork(view)
	return view, nil
}

func (a *app) action(ctx context.Context, r *ext.UIRequest) (result *wire.ActionResult, err error) {
	defer func() {
		if result != nil {
			a.images.applyArtwork(result.View)
		}
	}()
	t := a.viewText(r)
	st, err := a.readState(r, t)
	if err != nil {
		return nil, err
	}
	refresh := false
	switch r.Action {
	case openSettingsAction:
		return &wire.ActionResult{OpenURL: steamSettingsURL}, nil
	case "refresh":
		refresh = true
		st.AppID, st.From, st.News, st.SetupGuide = 0, "", false, false
	case "search":
		st.Query, st.LibraryPage, st.AppID, st.From, st.SetupGuide, st.Storage = a.viewQuery(r.Values["q"]), 0, 0, "", false, false
	case storeClearSearchAction:
		st.Query, st.AppID, st.From, st.SetupGuide, st.Storage = "", 0, "", false, false
	case setupGuideAction:
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = 0, "", false, "", true, false
	case storageAction:
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = 0, "", false, "", false, true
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
	case "back":
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = 0, "", false, "", false, false
	case gameNewsAction:
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = 0, "", true, "", false, false
	case recapAction:
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = 0, "", false, recapMonth, false, false
	case recapPeriodAction:
		period := recapPeriod(r.Values["period"])
		if st.Recap == "" || !slices.Contains(recapPeriods[:], period) {
			return nil, invalid(t.invalidAction)
		}
		st.Recap = period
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
	case "backlog-save", "backlog-clear":
		return a.backlogAction(ctx, r, t, st)
	case wishlistTargetSaveAction, wishlistTargetClearAction:
		if st.From == storeSection {
			return a.storeTargetAction(ctx, r, t, st)
		}
		return a.wishlistTargetAction(ctx, r, t, st)
	default:
		from, rawID, ok := strings.Cut(r.Action, "-game-")
		if from == "wish" {
			from = wishSection
		}
		id, parseErr := strconv.ParseUint(rawID, 10, 32)
		if !ok || parseErr != nil || id == 0 || (from != recentSection && from != librarySection && from != wishSection && from != storeSection) {
			return nil, invalid(t.invalidAction)
		}
		st.AppID, st.From, st.News, st.Recap, st.SetupGuide, st.Storage = uint32(id), from, false, "", false, false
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

func (a *app) accountPage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	if st.Storage {
		return a.storagePage(t, st, "")
	}
	if d.setup != "" {
		if d.setup == problemSetup {
			return a.publicStorePage(ctx, d, t, st, refresh)
		}
		return unavailablePage(t, d.setup)
	}
	ctx = context.WithValue(ctx, viewReadKey{}, true)
	st.SetupGuide = false
	if st.From == storeSection {
		st.AppID, st.From = 0, ""
	}
	st.BacklogAccount, st.TargetAccount = "", ""
	switch {
	case st.Recap != "":
		return a.recapPage(ctx, d, t, st, refresh)
	case st.News:
		return a.gameNewsPage(ctx, d, t, st)
	case st.AppID != 0 && st.From == wishSection:
		return a.wishlistDetail(ctx, d, t, st)
	case st.AppID != 0:
		return a.gameDetail(ctx, d, t, st)
	case d.config.FriendsRadarEnabled && d.hasKey():
		var friends wire.Section
		var reads sync.WaitGroup
		reads.Go(func() { friends = d.friendsSection(ctx, t, refresh) })
		view := a.overview(ctx, d, t, st, refresh)
		reads.Wait()
		view.Sections = append(view.Sections, friends)
		return view
	default:
		return a.overview(ctx, d, t, st, refresh)
	}
}

func (a *app) overview(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	s := d.snapshot(ctx, t.storeLanguage, refresh, true)
	var artworkIDs []uint32
	if a.images != nil {
		defer func() { a.images.prewarmArtwork(artworkIDs, epoch) }()
		if list := s.recent.Data; list != nil && st.RecentPage > 0 {
			start, end := window(len(list.Games), &st.RecentPage)
			for _, game := range list.Games[start:end] {
				artworkIDs = append(artworkIDs, game.AppID)
			}
		}
		if list := s.wishlist.Data; list != nil && st.WishPage > 0 {
			start, end := window(len(list.Items), &st.WishPage)
			for _, item := range list.Items[start:end] {
				artworkIDs = append(artworkIDs, item.AppID)
			}
		}
	}
	view := &wire.View{Title: "Steam"}
	profile := wire.Section{Title: t.overview}
	p := s.player.Data
	if p == nil && s.player.Issue != problemKeyRequired {
		return unavailablePage(t, s.player.Issue)
	}
	var wishTargets map[uint32]WishlistTarget
	if s.wishlist.Data != nil {
		if steamID, issue := d.wishlistID(s.player); issue == "" {
			wishTargets, _ = d.effectiveWishlistTargetsForView(steamID, s.wishCountry, s.wishlist.Data.Items)
		}
	}
	wishlist := wishlistSection(t, s.wishlist, &st, wishTargets)
	if p == nil {
		view.Sections = []wire.Section{publicOverviewSection(t), wishlist}
		view.State = ext.EncodeState(st)
		view.RefreshAfter = int(wishlistTTL.Seconds())
		return view
	}

	name := p.Name
	if name == "" {
		name = t.status
	}
	header := wire.Component{
		Type:     wire.ComponentHeader,
		Title:    name,
		Subtitle: t.presence(p),
		Avatar:   playerAvatar(p, name),
	}
	if !p.Public {
		header.Badges = []wire.Badge{{Text: t.guide.privateBadge, Tone: wire.ToneCaution}}
		profile.Items = []wire.Component{header}
		profile.Footer = t.message(s.player.Issue, s.player.Stale)
		view.Sections = []wire.Section{profile, privacyRecoverySection(t, problemPrivate, "private-overview", true)}
		return view
	}
	if p.Playing != "" || p.PlayApp != 0 {
		header.Badges = []wire.Badge{{Text: t.inGameBadge, Tone: wire.TonePositive}}
	}
	profile.Items = []wire.Component{header}
	profile.Footer = t.message(s.player.Issue, s.player.Stale)

	profile.Items = append(profile.Items, wire.Component{Type: wire.ComponentStatGrid, Stats: []wire.Stat{
		{Label: t.recentTime, Value: recentValue(t, s.recent)},
		{Label: t.owned, Value: countValue(s.library.Data)},
		{Label: t.discounted, Value: discountValue(t, s.wishlist)},
	}}, button(t.refresh, "refresh"), button(t.recentNews, gameNewsAction), button(t.recap.title, recapAction), button(t.storage.title, storageAction))
	view.Search = &wire.Search{Placeholder: t.search, Value: st.Query, Action: wire.Action{ID: "search"}}
	view.Filter = &wire.Filter{
		Name: "order", Title: t.sort, Value: st.Sort, Action: wire.Action{ID: "sort"},
		Choices: []wire.Choice{
			{Value: sortPlaytime, Title: t.byPlaytime},
			{Value: sortLastPlayed, Title: t.byLastPlayed},
			{Value: sortName, Title: t.byName},
		},
	}
	var entries map[uint32]BacklogEntry
	var backlogIssue problem
	if s.library.Data != nil {
		entries, backlogIssue = a.backlogEntries(d, s.player)
	}
	libraryShowsPrivacy := s.library.Data == nil && s.library.Issue == problemGameDetails
	library, visibleGames := gamesSection(t, librarySection, s.library, &st, entries)
	if a.images != nil {
		for _, game := range visibleGames {
			artworkIDs = append(artworkIDs, game.AppID)
		}
	}
	view.Sections = []wire.Section{
		profile,
		recentGallerySection(t, s.recent, &st, entries, p.PlayApp, libraryShowsPrivacy),
		library,
		wishlist,
	}
	if s.library.Data != nil {
		view.Sections = append(view.Sections, backlogSection(t, s.library.Data, s.recent, entries, backlogIssue))
	}
	view.State = ext.EncodeState(st)
	view.RefreshAfter = int(presenceTTL.Seconds())
	return view
}

func (a *app) gameNewsPage(ctx context.Context, d *steamData, t *text, st pageState) *wire.View {
	options := gameNewsOptions{limit: newsPageLimit, gamesLimit: defaultNewsGames, officialOnly: true}
	news := a.accountGameNews(ctx, d, t, options)
	section := wire.Section{Items: []wire.Component{button(t.back, "back")}}
	for _, item := range news.Updates {
		date := time.Unix(item.Date, 0).UTC().Format(time.DateOnly)
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentLink, Key: item.GID, URL: item.URL,
			Title: item.Title + " · " + item.GameName + " · " + date,
		})
	}
	if news.Available && len(news.Updates) == 0 {
		section.Items = append(section.Items, empty(t.noRecentNews))
	}
	seen := make(map[string]bool)
	for _, warning := range news.Warnings {
		if !seen[warning.Message] {
			section.Footer = joinText(section.Footer, warning.Message)
			seen[warning.Message] = true
		}
	}
	return &wire.View{Title: t.recentNews, State: ext.EncodeState(st), Sections: []wire.Section{section}}
}

func (a *app) recapPage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	r := a.readPlaytimeRecap(ctx, d, t, st.Recap, defaultRecapTop, refresh)
	choices := make([]wire.Choice, 0, len(recapPeriods))
	for _, period := range recapPeriods {
		choices = append(choices, wire.Choice{Value: string(period), Title: t.recap.periods[period]})
	}
	view := &wire.View{Title: t.recap.title, State: ext.EncodeState(st), Filter: &wire.Filter{
		Name: "period", Title: t.recap.period, Choices: choices, Value: string(st.Recap), Action: wire.Action{ID: recapPeriodAction},
	}}
	summary := wire.Section{Items: []wire.Component{button(t.back, "back"), button(t.refresh, "refresh")}, Footer: r.Hint}
	var stats []wire.Stat
	if library := r.Library; library != nil {
		if r.Truncated {
			summary.Footer = joinText(summary.Footer, t.message(problemPartialLibrary, false))
		}
		stats = append(stats,
			wire.Stat{Label: t.owned, Value: strconv.FormatUint(uint64(library.OwnedGames), 10)},
			wire.Stat{Label: t.totalTime, Value: t.playtime(library.TotalMinutes)},
			wire.Stat{Label: t.backlog.bucketTitle(neverPlayed), Value: strconv.FormatUint(uint64(library.UnplayedGames), 10)})
	}
	if r.Recent != nil {
		stats = append(stats, wire.Stat{Label: t.recentTime, Value: t.playtime(r.Recent.Playtime)})
	}
	if len(stats) > 0 {
		summary.Items = append(summary.Items, wire.Component{Type: wire.ComponentStatGrid, Stats: stats})
	}
	for _, warning := range r.Warnings {
		summary.Footer = joinText(summary.Footer, warning.Message)
	}
	view.Sections = []wire.Section{summary}
	if delta := r.Delta; delta != nil {
		window := fmt.Sprintf(t.recap.window, delta.From.UTC().Format(time.DateOnly), delta.To.UTC().Format(time.DateOnly))
		section := wire.Section{Title: t.recap.topGames, Footer: window, Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: []wire.Stat{
			{Label: t.recap.addedTime, Value: t.playtime(delta.PlaytimeMinutes)},
			{Label: t.recap.newGames, Value: strconv.Itoa(delta.NewGames)},
		}}}}
		addRecapGames(&section, t, delta.TopGames)
		view.Sections = append(view.Sections, section)
		if p := delta.Progress; p != nil {
			stats := make([]wire.Stat, 0, len(recapBuckets)+1)
			for _, bucket := range recapBuckets {
				label := t.backlog.statuses[BacklogStatus(bucket)]
				if bucket == recapBacklog {
					label = t.recap.backlog
				}
				stats = append(stats, wire.Stat{Label: label, Value: fmt.Sprintf("%+d", p.CountChanges[bucket]),
					Detail: fmt.Sprintf(t.recap.movedInto, p.MovedInto[bucket])})
			}
			if p.Rate != nil {
				stats = append(stats, wire.Stat{Label: t.recap.consumption, Value: fmt.Sprintf("%.0f%%", *p.Rate*100),
					Detail: fmt.Sprintf("%d / %d", p.Consumed, p.AtStart)})
			}
			view.Sections = append(view.Sections, wire.Section{Title: t.recap.progress,
				Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: stats}}})
		}
	} else if r.Recent != nil {
		section := wire.Section{Title: t.recent}
		addRecapGames(&section, t, r.Recent.TopGames)
		if len(section.Items) == 0 {
			section.Items = []wire.Component{empty(t.noRecent)}
		}
		view.Sections = append(view.Sections, section)
	}
	if r.Annotations != nil {
		stats := make([]wire.Stat, 0, len(backlogStatuses))
		for _, status := range backlogStatuses {
			stats = append(stats, wire.Stat{Label: t.backlog.statuses[status], Value: strconv.Itoa(r.Annotations[status])})
		}
		view.Sections = append(view.Sections, wire.Section{Title: t.recap.annotations,
			Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: stats}}})
	}
	return view
}

func addRecapGames(section *wire.Section, t *text, games []recapGame) {
	for _, game := range games {
		section.Items = append(section.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       appIDText(game.AppID),
			Title:     game.Name,
			Value:     t.playtime(uint64(game.Minutes)),
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(game.AppID), Aspect: wire.ThumbnailAspectWide},
		})
	}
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

func libraryEmptyMessage(t *text, st *pageState) string {
	switch {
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
		if len(r.Data.Games) > 0 || st.PlayStatus != playStatusAll {
			section.Items = append(section.Items, wire.Component{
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
			})
		}
		games = queryLibraryGames(games, st.Query, st.Sort, st.PlayStatus)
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

func (a *app) gameDetail(ctx context.Context, d *steamData, t *text, st pageState) *wire.View {
	view := &wire.View{Title: t.details, State: ext.EncodeState(st)}
	p := d.account(ctx, profileTTL, false)
	var games reading[gameList]
	if st.From == recentSection {
		games = d.recentGames(ctx, p, false)
	} else {
		games = d.ownedGames(ctx, p, false)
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
		section := wire.Section{Items: []wire.Component{button(t.back, "back"), empty(t.message(games.Issue, games.Stale))}}
		view.Sections = []wire.Section{section}
		return view
	}
	i := slices.IndexFunc(games.Data.Games, func(g game) bool { return g.AppID == st.AppID })
	if i < 0 {
		section := wire.Section{Items: []wire.Component{button(t.back, "back"), empty(t.missingGame)}}
		view.Sections = []wire.Section{section}
		return view
	}
	item := games.Data.Games[i]
	if st.From == recentSection && item.RtimeLastPlayed == 0 {
		if owned := d.ownedGames(ctx, p, false); owned.Data != nil {
			if j := slices.IndexFunc(owned.Data.Games, func(g game) bool { return g.AppID == st.AppID }); j >= 0 && owned.Data.Games[j].RtimeLastPlayed > 0 {
				item.RtimeLastPlayed = owned.Data.Games[j].RtimeLastPlayed
			}
		}
	}
	view.Title = t.gameName(item.AppID, item.Name)
	stats := []wire.Stat{{Label: t.totalTime, Value: t.playtime(uint64(item.PlaytimeForever))}}
	if st.From == recentSection || item.Playtime2Weeks > 0 {
		stats = append(stats, wire.Stat{Label: t.recentTime, Value: t.playtime(uint64(item.Playtime2Weeks))})
	}
	stats = append(stats, lastPlayedStat(t, item))
	section := wire.Section{
		Footer: t.message(games.Issue, games.Stale),
		Items: []wire.Component{
			{
				Type:   wire.ComponentImage,
				Key:    "hero-" + appIDText(item.AppID),
				Src:    &wire.ImageSource{Ref: appHeaderRef(item.AppID), Width: 460, Height: 215},
				Alt:    truncateRunes(view.Title, 200),
				Aspect: wire.ImageAspectAuto,
				Fit:    wire.ImageFitFill,
			},
			{Type: wire.ComponentStatGrid, Stats: stats},
			{Type: wire.ComponentLink, Title: t.store, URL: storeLink(item.AppID)},
			{Type: wire.ComponentLink, Title: t.communityHub, URL: communityLink(item.AppID)},
			button(t.back, "back"),
		},
	}
	progress := d.achievements(ctx, p, item.AppID, false)
	achievement := wire.Section{Title: t.achievements, Icon: wire.NavIconStar}
	if progress.Data != nil {
		achievement.Footer = t.message(progress.Issue, progress.Stale)
	}
	switch {
	case progress.Data == nil:
		achievement.Items = []wire.Component{empty(t.message(progress.Issue, false))}
	case progress.Data.Total == 0:
		achievement.Items = []wire.Component{empty(t.noAchievements)}
	default:
		achievement.Items = []wire.Component{{
			Type: wire.ComponentProgress, Label: t.achievements,
			Ratio:  pluginkit.Ratio(float64(progress.Data.Unlocked) / float64(progress.Data.Total)),
			Detail: fmt.Sprintf(t.unlocked, progress.Data.Unlocked, progress.Data.Total),
		}}
	}
	steamID, _ := d.readID(p)
	st.BacklogAccount = steamID
	view.State = ext.EncodeState(st)
	view.Sections = []wire.Section{section, achievement, a.backlogDetail(t, steamID, item.AppID)}
	return view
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

func (a *app) backlogDetail(t *text, steamID string, appID uint32) wire.Section {
	section := wire.Section{Title: t.backlog.annotation, Icon: wire.NavIconTag}
	entry, marked, err := a.backlog.Get(steamID, appID)
	if err != nil {
		section.Items = []wire.Component{emptyWithIcon(t.message(problemBacklogStore, false), wire.NavIconWarning)}
		return section
	}
	status := entry.Status
	if !marked {
		section.Items = append(section.Items, wire.Component{Type: wire.ComponentText, Text: t.backlog.unmarked, Style: "secondary"})
	} else {
		updatedText := t.backlog.updatedAtUnknown
		if !entry.UpdatedAt.IsZero() {
			updatedText = fmt.Sprintf(t.backlog.updatedAt, entry.UpdatedAt.UTC().Format(time.DateOnly))
		}
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentText, Key: "backlog-updated-at", Text: updatedText, Style: "secondary",
		})
	}
	if t.backlog.statuses[status] == "" {
		status = ""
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
			Type: wire.ComponentField, Kind: wire.FieldKindChoice, Label: t.backlog.status, Name: backlogStatusField,
			Value: string(status), Choices: choices,
		},
		wire.Component{
			Type: wire.ComponentField, Kind: wire.FieldKindChoice, Label: t.backlog.rating, Name: backlogRatingField,
			Value: ratingValue, Choices: ratingChoices,
		},
		wire.Component{
			Type: wire.ComponentField, Kind: wire.FieldKindMultiline, Label: t.backlog.note, Name: backlogNoteField,
			Value: entry.Note, Placeholder: t.backlog.notePlaceholder, Detail: t.backlog.noteDetail,
		},
		wire.Component{
			Type: wire.ComponentField, Kind: wire.FieldKindText, Label: t.backlog.tags, Name: backlogTagsField,
			Value: strings.Join(entry.Tags, ", "), Placeholder: t.backlog.tagsPlaceholder, Detail: t.backlog.tagsDetail,
		},
		wire.Component{
			Type: wire.ComponentButton, Title: t.backlog.save, Action: &wire.Action{ID: "backlog-save", Submit: true},
		},
	)
	if marked {
		section.Items = append(section.Items, wire.Component{
			Type: wire.ComponentButton, Title: t.backlog.clear, Role: "destructive",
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
