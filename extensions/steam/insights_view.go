package main

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	insightsViewRecap        = "recap"
	insightsViewAchievements = "achievements"
	insightsViewValue        = "value"

	insightsViewAction         = "insights-view"
	insightsViewField          = "insights_view"
	insightsHydrateValueAction = "insights-hydrate-value"

	insightsTrendChartMaxPoints = 30
	insightsTopGamesChartLimit  = 8
	insightsBestValueRowLimit   = 15
)

func validInsightsView(v string) bool {
	switch v {
	case insightsViewRecap, insightsViewAchievements, insightsViewValue:
		return true
	default:
		return false
	}
}

func insightsNavSection(t *text, activeView string) wire.Section {
	return wire.Section{
		Key:  "steam-insights-nav",
		Link: &wire.SectionLink{Title: t.back, Action: wire.Action{ID: "back"}},
		Items: []wire.Component{{
			Type:   wire.ComponentSegmented,
			Key:    "insights-subview",
			Name:   insightsViewField,
			Value:  activeView,
			Action: &wire.Action{ID: insightsViewAction},
			Choices: []wire.Choice{
				{Value: insightsViewRecap, Title: t.insights.tabRecap},
				{Value: insightsViewAchievements, Title: t.insights.tabAchievements},
				{Value: insightsViewValue, Title: t.insights.tabValue},
			},
		}},
	}
}

func (a *app) insightsTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	subView := st.InsightsView
	if subView == "" {
		subView = insightsViewRecap
		st.InsightsView = subView
	}
	switch subView {
	case insightsViewAchievements:
		return a.insightsAchievementsTab(ctx, d, t, st, refresh)
	case insightsViewValue:
		return a.insightsValueTab(ctx, d, t, st, refresh, nil)
	default:
		st.InsightsView = insightsViewRecap
		return a.insightsRecapTab(ctx, d, t, st, refresh)
	}
}

func (a *app) insightsRecapTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	period := st.Recap
	if period == "" {
		period = recapMonth
		st.Recap = period
	}
	r := a.readPlaytimeRecap(ctx, d, t, period, defaultRecapTop, refresh)
	choices := make([]wire.Choice, 0, len(recapPeriods))
	for _, p := range recapPeriods {
		choices = append(choices, wire.Choice{Value: string(p), Title: t.recap.periods[p]})
	}

	summary := wire.Section{
		Title:  t.recap.title,
		Icon:   wire.NavIconChart,
		Link:   &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
		Footer: r.Hint,
		Items: []wire.Component{{
			Type:    wire.ComponentSegmented,
			Key:     "recap-period",
			Name:    "period",
			Value:   string(period),
			Action:  &wire.Action{ID: recapPeriodAction},
			Choices: choices,
		}},
	}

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

	sections := []wire.Section{
		insightsNavSection(t, insightsViewRecap),
		summary,
	}

	if trend := a.recapTrendSection(d, t, period, r.Library); trend != nil {
		sections = append(sections, *trend)
	}

	var artworkIDs []uint32
	if delta := r.Delta; delta != nil {
		win := fmt.Sprintf(t.recap.window, delta.From.UTC().Format(time.DateOnly), delta.To.UTC().Format(time.DateOnly))
		section := wire.Section{
			Title:  t.recap.topGames,
			Icon:   wire.NavIconClock,
			Footer: win,
			Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: []wire.Stat{
				{Label: t.recap.addedTime, Value: t.playtime(delta.PlaytimeMinutes)},
				{Label: t.recap.newGames, Value: strconv.Itoa(delta.NewGames)},
			}}},
		}
		if chart := topGamesBarChart("recap-top-games-chart", t, delta.TopGames); chart != nil {
			section.Items = append(section.Items, *chart)
		}
		artworkIDs = append(artworkIDs, addRecapGames(&section, t, delta.TopGames)...)
		sections = append(sections, section)
		if p := delta.Progress; p != nil {
			pItems := make([]wire.Component, 0, 2)
			if p.Rate != nil {
				tone := wire.ToneNeutral
				if *p.Rate >= 0.5 {
					tone = wire.TonePositive
				}
				pItems = append(pItems, wire.Component{
					Type:   wire.ComponentProgress,
					Key:    "recap-backlog-progress",
					Style:  wire.ProgressStyleBar,
					Label:  t.recap.consumption,
					Value:  fmt.Sprintf("%.0f%%", *p.Rate*100),
					Ratio:  pluginkit.Ratio(*p.Rate),
					Detail: fmt.Sprintf(t.insights.backlogConsumedDetail, p.Consumed, p.AtStart),
					Tone:   tone,
				})
			}
			pStats := make([]wire.Stat, 0, len(recapBuckets)+1)
			for _, bucket := range recapBuckets {
				label := t.backlog.statuses[BacklogStatus(bucket)]
				if bucket == recapBacklog {
					label = t.recap.backlog
				}
				pStats = append(pStats, wire.Stat{Label: label, Value: fmt.Sprintf("%+d", p.CountChanges[bucket]),
					Detail: fmt.Sprintf(t.recap.movedInto, p.MovedInto[bucket])})
			}
			if p.Rate != nil {
				pStats = append(pStats, wire.Stat{Label: t.recap.consumption, Value: fmt.Sprintf("%.0f%%", *p.Rate*100),
					Detail: fmt.Sprintf("%d / %d", p.Consumed, p.AtStart)})
			}
			pItems = append(pItems, wire.Component{Type: wire.ComponentStatGrid, Stats: pStats})
			sections = append(sections, wire.Section{
				Title: t.recap.progress,
				Icon:  wire.NavIconCheck,
				Items: pItems,
			})
		}
	} else if r.Recent != nil {
		section := wire.Section{Title: t.recent, Icon: wire.NavIconClock}
		if chart := topGamesBarChart("recap-recent-games-chart", t, r.Recent.TopGames); chart != nil {
			section.Items = append(section.Items, *chart)
		}
		artworkIDs = append(artworkIDs, addRecapGames(&section, t, r.Recent.TopGames)...)
		if len(section.Items) == 0 {
			section.Items = []wire.Component{empty(t.noRecent)}
		}
		sections = append(sections, section)
	}
	if r.Annotations != nil {
		aStats := make([]wire.Stat, 0, len(backlogStatuses))
		for _, status := range backlogStatuses {
			aStats = append(aStats, wire.Stat{Label: t.backlog.statuses[status], Value: strconv.Itoa(r.Annotations[status])})
		}
		sections = append(sections, wire.Section{
			Title: t.recap.annotations,
			Icon:  wire.NavIconTag,
			Items: []wire.Component{{Type: wire.ComponentStatGrid, Stats: aStats}},
		})
	}
	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}

	return &wire.View{
		Title:    t.tabs.insights,
		State:    ext.EncodeState(st),
		Sections: sections,
	}
}

func (a *app) recapTrendSection(d *steamData, t *text, period recapPeriod, current *PlaytimeSnapshot) *wire.Section {
	if d == nil || d.stores.playtime == nil {
		return nil
	}
	last := d.lastAccount.Load()
	if last == nil {
		return nil
	}
	id, issue := d.readID(*last)
	if issue != "" {
		return nil
	}
	history, err := d.stores.playtime.History(id)
	if err != nil {
		return nil
	}
	refTime := a.clock().UTC()
	if current != nil && validSnapshotTime(current.At) {
		refTime = current.At.UTC()
	}
	start := period.start(refTime)
	filtered := make([]PlaytimeSnapshot, 0, len(history)+1)
	for _, snap := range history {
		if validSnapshotTime(snap.At) && !snap.At.UTC().Before(start) {
			filtered = append(filtered, snap)
		}
	}
	if current != nil && validSnapshotTime(current.At) && !current.At.UTC().Before(start) {
		if len(filtered) == 0 || utcDay(current.At).After(utcDay(filtered[len(filtered)-1].At)) {
			filtered = append(filtered, *current)
		}
	}
	if len(filtered) < 2 {
		return nil
	}

	sampled := downsamplePlaytimeSnapshots(filtered, insightsTrendChartMaxPoints)
	base := sampled[0]
	lastSnap := sampled[len(sampled)-1]
	sameYear := base.At.UTC().Year() == lastSnap.At.UTC().Year()
	dateLayout := "2006-01-02"
	if sameYear {
		dateLayout = "01-02"
	}

	points := make([]wire.ChartPoint, 0, len(sampled))
	for _, snap := range sampled {
		var diff uint64
		if snap.TotalMinutes > base.TotalMinutes {
			diff = snap.TotalMinutes - base.TotalMinutes
		}
		display := t.playtime(diff)
		if diff > 0 {
			display = "+" + display
		}
		points = append(points, wire.ChartPoint{
			Label:   snap.At.UTC().Format(dateLayout),
			Value:   minutesToRoundedHours(diff),
			Display: truncateRunes(display, 40),
		})
	}
	var totalGrowth uint64
	if lastSnap.TotalMinutes > base.TotalMinutes {
		totalGrowth = lastSnap.TotalMinutes - base.TotalMinutes
	}
	footer := fmt.Sprintf(
		t.insights.trendFooter,
		base.At.UTC().Format(time.DateOnly),
		lastSnap.At.UTC().Format(time.DateOnly),
		t.playtime(totalGrowth),
	)
	return &wire.Section{
		Title:  t.insights.trendTitle,
		Icon:   wire.NavIconChart,
		Footer: footer,
		Items: []wire.Component{{
			Type: wire.ComponentChart,
			Key:  "recap-playtime-trend",
			Kind: wire.ChartKindArea,
			Unit: t.insights.hoursUnit,
			Series: []wire.ChartSeries{{
				Name:   truncateRunes(t.insights.trendSeries, 40),
				Color:  wire.ColorBlue,
				Points: points,
			}},
		}},
	}
}

func downsamplePlaytimeSnapshots(snaps []PlaytimeSnapshot, maxPoints int) []PlaytimeSnapshot {
	if maxPoints < 2 || len(snaps) <= maxPoints {
		return snaps
	}
	out := make([]PlaytimeSnapshot, 0, maxPoints)
	lastIdx := len(snaps) - 1
	for i := range maxPoints {
		idx := i * lastIdx / (maxPoints - 1)
		out = append(out, snaps[idx])
	}
	return out
}

func topGamesBarChart(key string, t *text, games []recapGame) *wire.Component {
	points := make([]wire.ChartPoint, 0, min(len(games), insightsTopGamesChartLimit))
	for _, g := range games {
		if g.Minutes == 0 {
			continue
		}
		points = append(points, wire.ChartPoint{
			Label:   truncateRunes(g.Name, 24),
			Value:   minutesToRoundedHours(uint64(g.Minutes)),
			Display: truncateRunes(t.playtime(uint64(g.Minutes)), 40),
		})
		if len(points) == insightsTopGamesChartLimit {
			break
		}
	}
	if len(points) == 0 {
		return nil
	}
	return &wire.Component{
		Type: wire.ComponentChart,
		Key:  key,
		Kind: wire.ChartKindBar,
		Unit: t.insights.hoursUnit,
		Series: []wire.ChartSeries{{
			Name:   truncateRunes(t.insights.topGamesSeries, 40),
			Color:  wire.ColorIndigo,
			Points: points,
		}},
	}
}

func minutesToRoundedHours(minutes uint64) float64 {
	return math.Round(float64(minutes)*100.0/60.0) / 100.0
}

func addRecapGames(section *wire.Section, t *text, games []recapGame) []uint32 {
	ids := make([]uint32, 0, len(games))
	for _, game := range games {
		id := appIDText(game.AppID)
		ids = append(ids, game.AppID)
		section.Items = append(section.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       id,
			Title:     game.Name,
			Value:     t.playtime(uint64(game.Minutes)),
			Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(game.AppID), Aspect: wire.ThumbnailAspectWide},
			Action:    &wire.Action{ID: librarySection + "-game-" + id},
		})
	}
	return ids
}

func (a *app) insightsRecovery(t *text, p reading[player], st pageState) *wire.View {
	var view *wire.View
	if p.Data == nil {
		view = unavailablePage(t, p.Issue)
	} else {
		view = a.privateProfileTabView(t, p, st)
	}
	view.State = ext.EncodeState(st)
	view.Sections = append([]wire.Section{insightsNavSection(t, st.InsightsView)}, view.Sections...)
	return view
}

func (a *app) insightsAchievementsTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	p := d.account(ctx, profileTTL, refresh)
	if p.Data == nil || !p.Data.Public {
		return a.insightsRecovery(t, p, st)
	}

	showcase := buildAchievementShowcase(ctx, d, p, refresh)

	unlockedDetail := ""
	if showcase.TotalAchievements > 0 {
		pct := float64(showcase.TotalUnlocked) * 100.0 / float64(showcase.TotalAchievements)
		unlockedDetail = fmt.Sprintf(t.insights.achCompletionDetail, pct)
	}
	perfectedTone := wire.ToneNeutral
	if len(showcase.Perfected) > 0 {
		perfectedTone = wire.TonePositive
	}
	sprintTone := wire.ToneNeutral
	if len(showcase.NearCompletion) > 0 {
		sprintTone = wire.ToneCaution
	}

	summaryFooter := t.insights.achScopeHint
	var hasPrivacyWarning, hasStaleWarning bool
	seenWarn := make(map[string]bool)
	for _, w := range showcase.Warnings {
		if w.Issue == problemGameDetails || w.Issue == problemPrivate {
			hasPrivacyWarning = true
		}
		if w.Stale {
			hasStaleWarning = true
		}
		if w.Issue != "" {
			msg := t.message(w.Issue, false)
			if msg != "" && !seenWarn[msg] {
				summaryFooter = joinText(summaryFooter, msg)
				seenWarn[msg] = true
			}
		}
	}
	if showcase.CandidateCount > 0 && showcase.ScannedCount < showcase.CandidateCount {
		summaryFooter = joinText(summaryFooter, fmt.Sprintf(t.insights.achPartialNotice, showcase.ScannedCount, showcase.CandidateCount))
	}
	if hasStaleWarning {
		summaryFooter = joinText(summaryFooter, t.stale)
	}

	summarySection := wire.Section{
		Title:     t.insights.achTitle,
		Icon:      wire.NavIconStar,
		IconColor: wire.ColorAmber,
		Link:      &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
		Footer:    summaryFooter,
		Items: []wire.Component{{
			Type: wire.ComponentStatGrid,
			Key:  "insights-ach-stats",
			Stats: []wire.Stat{
				{
					Label:  t.insights.achScannedLabel,
					Value:  strconv.Itoa(showcase.ScannedCount),
					Detail: fmt.Sprintf(t.insights.achCandidateDetail, achievementShowcaseLimit),
				},
				{
					Label:  t.insights.achUnlockedLabel,
					Value:  fmt.Sprintf("%d / %d", showcase.TotalUnlocked, showcase.TotalAchievements),
					Detail: unlockedDetail,
				},
				{
					Label: t.insights.achPerfectedLabel,
					Value: strconv.Itoa(len(showcase.Perfected)),
					Tone:  perfectedTone,
				},
				{
					Label: t.insights.achSprintLabel,
					Value: strconv.Itoa(len(showcase.NearCompletion)),
					Tone:  sprintTone,
				},
			},
		}},
	}

	sections := []wire.Section{
		insightsNavSection(t, insightsViewAchievements),
		summarySection,
	}

	if showcase.ScannedCount == 0 && hasPrivacyWarning {
		sections = append(sections, privacyRecoverySection(t, problemGameDetails, "insights-ach-privacy", false))
	}

	var artworkIDs []uint32

	perfectedSection := wire.Section{
		Title:     t.insights.perfectedTitle,
		Icon:      wire.NavIconCheck,
		IconColor: wire.ColorGreen,
	}
	if len(showcase.Perfected) > 0 {
		for _, g := range showcase.Perfected {
			id := appIDText(g.AppID)
			artworkIDs = append(artworkIDs, g.AppID)
			perfectedSection.Items = append(perfectedSection.Items, wire.Component{
				Type:      wire.ComponentRow,
				Key:       "ach-perfected-" + id,
				Title:     t.gameName(g.AppID, g.Name),
				Subtitle:  fmt.Sprintf(t.insights.perfectedSubtitle, g.Total, t.playtime(uint64(g.PlaytimeForever))),
				Badge:     &wire.Badge{Text: "100%", Tone: wire.TonePositive},
				Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(g.AppID), Aspect: wire.ThumbnailAspectWide},
				Action:    &wire.Action{ID: librarySection + "-game-" + id},
			})
		}
	} else {
		perfectedSection.Items = []wire.Component{{
			Type:   wire.ComponentEmpty,
			Key:    "ach-perfected-empty",
			Title:  t.insights.perfectedEmpty,
			Detail: t.insights.perfectedEmptyDetail,
			Icon:   wire.NavIconStar,
		}}
	}
	sections = append(sections, perfectedSection)

	sprintSection := wire.Section{
		Title:     t.insights.sprintTitle,
		Icon:      wire.NavIconGauge,
		IconColor: wire.ColorAmber,
		Footer:    t.insights.sprintClickHint,
	}
	if len(showcase.NearCompletion) > 0 {
		for _, g := range showcase.NearCompletion {
			id := appIDText(g.AppID)
			artworkIDs = append(artworkIDs, g.AppID)
			name := t.gameName(g.AppID, g.Name)
			pctText := fmt.Sprintf("%.0f%%", g.CompletionRatio*100)
			barTone := wire.ToneNeutral
			if g.CompletionRatio >= 0.9 {
				barTone = wire.TonePositive
			}
			sprintSection.Items = append(sprintSection.Items,
				wire.Component{
					Type:      wire.ComponentRow,
					Key:       "ach-sprint-" + id,
					Title:     name,
					Subtitle:  fmt.Sprintf(t.insights.sprintSubtitle, g.Unlocked, g.Total, g.Remaining),
					Value:     pctText,
					Badge:     &wire.Badge{Text: fmt.Sprintf(t.insights.sprintLeftBadge, g.Remaining), Tone: wire.ToneCaution},
					Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(g.AppID), Aspect: wire.ThumbnailAspectWide},
					Action:    &wire.Action{ID: librarySection + "-game-" + id},
				},
				wire.Component{
					Type:  wire.ComponentProgress,
					Key:   "ach-sprint-progress-" + id,
					Style: wire.ProgressStyleBar,
					Label: truncateRunes(name, 80),
					Value: fmt.Sprintf("%d/%d", g.Unlocked, g.Total),
					Ratio: pluginkit.Ratio(g.CompletionRatio),
					Tone:  barTone,
				},
			)
		}
	} else {
		sprintSection.Items = []wire.Component{{
			Type:   wire.ComponentEmpty,
			Key:    "ach-sprint-empty",
			Title:  t.insights.sprintEmpty,
			Detail: t.insights.sprintEmptyDetail,
			Icon:   wire.NavIconGauge,
		}}
	}
	sections = append(sections, sprintSection)

	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}

	return &wire.View{
		Title:        t.tabs.insights,
		State:        ext.EncodeState(st),
		Sections:     sections,
		RefreshAfter: int(achievementsTTL.Seconds()),
	}
}

func (a *app) hydrateValueAction(ctx context.Context, _ *ext.UIRequest, t *text, st pageState) (*wire.ActionResult, error) {
	if st.Tab != tabInsights {
		return nil, invalid(t.invalidAction)
	}
	st.clearSubViews()
	st.InsightsView = insightsViewValue

	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	ctx = context.WithValue(ctx, viewReadKey{}, true)

	d := a.steamData
	if d.setup != "" {
		return &wire.ActionResult{View: a.accountPage(ctx, d, t, st, false)}, nil
	}
	p := d.account(ctx, profileTTL, false)
	if p.Data == nil || !p.Data.Public {
		return &wire.ActionResult{View: a.insightsRecovery(t, p, st)}, nil
	}
	owned := d.ownedGames(ctx, p, false)
	id, _ := d.readID(p)
	country := d.storeCountry(ctx, id)
	hydrated := hydrateValueInsights(ctx, d, owned.Data, country, t.storeLanguage)
	view := a.renderInsightsValueView(d, t, st, owned, country, hydrated)
	toast := fmt.Sprintf(t.insights.hydrateValueToast, hydrated.PricedCount)
	return &wire.ActionResult{View: view, Toast: toast}, nil
}

func (a *app) insightsValueTab(ctx context.Context, d *steamData, t *text, st pageState, refresh bool, precomputed *valueInsights) *wire.View {
	p := d.account(ctx, profileTTL, refresh)
	if p.Data == nil || !p.Data.Public {
		return a.insightsRecovery(t, p, st)
	}
	owned := d.ownedGames(ctx, p, refresh)
	id, _ := d.readID(p)
	country := d.storeCountry(ctx, id)
	var val valueInsights
	if precomputed != nil {
		val = *precomputed
	} else {
		val = buildValueInsights(d, owned.Data, country)
	}
	return a.renderInsightsValueView(d, t, st, owned, country, val)
}

func (a *app) renderInsightsValueView(d *steamData, t *text, st pageState, owned reading[gameList], country string, val valueInsights) *wire.View {
	epoch := d.cache.disk.generation()
	sections := []wire.Section{
		insightsNavSection(t, insightsViewValue),
	}

	if owned.Data == nil {
		if owned.Issue == problemGameDetails {
			sections = append(sections, privacyRecoverySection(t, problemGameDetails, "insights-value-privacy", false))
		} else {
			sections = append(sections, wire.Section{
				Title: t.insights.valueTitle,
				Icon:  wire.NavIconMoney,
				Link:  &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
				Items: []wire.Component{emptyWithIcon(t.message(owned.Issue, owned.Stale), wire.NavIconInfo)},
			})
		}
		return &wire.View{
			Title:        t.tabs.insights,
			State:        ext.EncodeState(st),
			Sections:     sections,
			RefreshAfter: int(libraryTTL.Seconds()),
		}
	}

	totalGames := val.PricedCount + val.UnpricedCount
	knownTotalText := "—"
	if val.PricedCount > 0 {
		knownTotalText = formatCurrencyUnits64(val.Currency, val.KnownTotalUnits)
	}
	bestRateValue := "—"
	bestRateDetail := ""
	bestRateTone := wire.ToneNeutral
	if len(val.BestValue) > 0 {
		best := val.BestValue[0]
		bestRateValue = formatCostPerHour(val.Currency, best.CostPerHour)
		bestRateDetail = truncateRunes(t.gameName(best.AppID, best.Name), 40)
		bestRateTone = wire.TonePositive
	}

	summaryItems := []wire.Component{{
		Type: wire.ComponentStatGrid,
		Key:  "insights-value-stats",
		Stats: []wire.Stat{
			{
				Label:  t.insights.valuePricedLabel,
				Value:  fmt.Sprintf("%d / %d", val.PricedCount, totalGames),
				Detail: fmt.Sprintf(t.insights.valueUnpricedDetail, val.UnpricedCount),
			},
			{
				Label:  t.insights.valueKnownTotalLabel,
				Value:  knownTotalText,
				Detail: fmt.Sprintf(t.insights.valueRegionDetail, valueStoreCountry(country), val.Currency),
			},
			{
				Label:  t.insights.valueBestRateLabel,
				Value:  bestRateValue,
				Detail: bestRateDetail,
				Tone:   bestRateTone,
			},
			{
				Label:  t.insights.valueRankedLabel,
				Value:  strconv.Itoa(len(val.BestValue)),
				Detail: t.insights.valueMinPlaytimeDetail,
			},
		},
	}}

	summaryFooter := t.insights.valueCacheNote
	if val.UnpricedCount > 0 {
		summaryItems = append(summaryItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "insights-hydrate-value-btn",
			Title:  t.insights.hydrateValueButton,
			Action: &wire.Action{ID: insightsHydrateValueAction},
		})
	} else if val.PricedCount > 0 {
		summaryFooter = joinText(summaryFooter, t.insights.valueAllCachedNote)
	}
	if owned.Data.Truncated {
		summaryFooter = joinText(summaryFooter, fmt.Sprintf(t.capped, len(owned.Data.Games), owned.Data.Total))
	}
	summaryFooter = joinText(summaryFooter, t.message(owned.Issue, owned.Stale))

	sections = append(sections, wire.Section{
		Title:     t.insights.valueTitle,
		Icon:      wire.NavIconMoney,
		IconColor: wire.ColorGreen,
		Link:      &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
		Footer:    summaryFooter,
		Items:     summaryItems,
	})

	rankingSection := wire.Section{
		Title:     t.insights.valueRankingTitle,
		Icon:      wire.NavIconChart,
		IconColor: wire.ColorTeal,
		Footer:    t.insights.valueRankingFooter,
	}
	var artworkIDs []uint32
	if len(val.BestValue) > 0 {
		limit := min(len(val.BestValue), insightsBestValueRowLimit)
		for i, vg := range val.BestValue[:limit] {
			id := appIDText(vg.AppID)
			artworkIDs = append(artworkIDs, vg.AppID)
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       "value-game-" + id,
				Title:     fmt.Sprintf("#%d %s", i+1, t.gameName(vg.AppID, vg.Name)),
				Subtitle:  fmt.Sprintf("%s · %s", formatCurrencyAmount(val.Currency, vg.PriceUnits), t.playtime(uint64(vg.PlaytimeForever))),
				Value:     formatCostPerHour(val.Currency, vg.CostPerHour),
				Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(vg.AppID), Aspect: wire.ThumbnailAspectWide},
				Action:    &wire.Action{ID: librarySection + "-game-" + id},
			}
			if i == 0 {
				row.Badge = &wire.Badge{Text: t.insights.valueBestBadge, Tone: wire.TonePositive}
			}
			rankingSection.Items = append(rankingSection.Items, row)
		}
	} else {
		rankingSection.Items = []wire.Component{{
			Type:   wire.ComponentEmpty,
			Key:    "value-ranking-empty",
			Title:  t.insights.valueEmptyTitle,
			Detail: t.insights.valueEmptyDetail,
			Icon:   wire.NavIconMoney,
		}}
	}
	sections = append(sections, rankingSection)

	if a.images != nil && len(artworkIDs) > 0 {
		a.images.prewarmArtwork(artworkIDs, epoch)
	}

	return &wire.View{
		Title:        t.tabs.insights,
		State:        ext.EncodeState(st),
		Sections:     sections,
		RefreshAfter: int(libraryTTL.Seconds()),
	}
}

func applyCurrencySymbol(currency, amount string) string {
	switch currency {
	case "CNY":
		return "¥" + amount
	case "USD":
		return "$" + amount
	case "EUR":
		return "€" + amount
	case "GBP":
		return "£" + amount
	case "HKD":
		return "HK$" + amount
	case "TWD":
		return "NT$" + amount
	case "KRW":
		return "₩" + amount
	default:
		if currency == "" {
			return amount
		}
		return currency + " " + amount
	}
}

func formatCurrencyUnits64(currency string, units uint64) string {
	amount := fmt.Sprintf("%d.%02d", units/100, units%100)
	return applyCurrencySymbol(currency, amount)
}

func formatCostPerHour(currency string, costPerHourUnits float64) string {
	if costPerHourUnits <= 0 || math.IsNaN(costPerHourUnits) || math.IsInf(costPerHourUnits, 0) {
		return "—"
	}
	if costPerHourUnits < 0.5 {
		return "<" + applyCurrencySymbol(currency, "0.01") + "/h"
	}
	amount := fmt.Sprintf("%.2f", costPerHourUnits/100.0)
	return applyCurrencySymbol(currency, amount) + "/h"
}
