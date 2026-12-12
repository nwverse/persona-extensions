package main

import (
	"context"
	"fmt"
	"sync"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	tonightSection      = "tonight"
	tonightAction       = "tonight"
	tonightBudgetAction = "tonight-budget"
	tonightBudgetField  = "budget"
	tonightMoodAction   = "tonight-mood"
	tonightMoodField    = "mood"

	tonightBudget30m = "30"
	tonightBudget2h  = "90"
	tonightBudget3h  = "180"

	tonightMoodContinue = "continue"
	tonightMoodBacklog  = "backlog"
	tonightMoodShort    = "short"
	tonightMoodFresh    = "fresh"

	tonightViewLimit = 3
)

func validTonightBudget(v string) bool {
	switch v {
	case tonightBudget30m, tonightBudget2h, tonightBudget3h:
		return true
	default:
		return false
	}
}

func validTonightMood(v string) bool {
	switch v {
	case tonightMoodContinue, tonightMoodBacklog, tonightMoodShort, tonightMoodFresh:
		return true
	default:
		return false
	}
}

func tonightMinutesForBudget(budget string) int {
	switch budget {
	case tonightBudget30m:
		return 30
	case tonightBudget3h:
		return 180
	default:
		return 90
	}
}

func tonightMoodArg(mood string) string {
	switch mood {
	case tonightMoodBacklog:
		return moodBacklog
	case tonightMoodShort:
		return moodQuick
	case tonightMoodFresh:
		return moodHidden
	default:
		return moodContinue
	}
}

func (a *app) tonightPage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
	budget := st.TonightBudget
	if !validTonightBudget(budget) {
		budget = tonightBudget2h
		st.TonightBudget = budget
	}
	mood := st.TonightMood
	if !validTonightMood(mood) {
		mood = tonightMoodContinue
		st.TonightMood = mood
	}

	view := &wire.View{Title: t.tonight.title, State: ext.EncodeState(st)}

	controls := wire.Section{
		Items: []wire.Component{
			button(t.back, "back"),
			{
				Type:     wire.ComponentHeader,
				Key:      "tonight-header",
				Title:    t.tonight.title,
				Subtitle: t.tonight.subtitle,
			},
			{
				Type:   wire.ComponentSegmented,
				Key:    "tonight-budget",
				Name:   tonightBudgetField,
				Value:  budget,
				Action: &wire.Action{ID: tonightBudgetAction},
				Choices: []wire.Choice{
					{Value: tonightBudget30m, Title: t.tonight.budget30m},
					{Value: tonightBudget2h, Title: t.tonight.budget2h},
					{Value: tonightBudget3h, Title: t.tonight.budget3h},
				},
			},
			{
				Type:   wire.ComponentSegmented,
				Key:    "tonight-mood",
				Name:   tonightMoodField,
				Value:  mood,
				Action: &wire.Action{ID: tonightMoodAction},
				Choices: []wire.Choice{
					{Value: tonightMoodContinue, Title: t.tonight.moodContinue},
					{Value: tonightMoodBacklog, Title: t.tonight.moodBacklog},
					{Value: tonightMoodShort, Title: t.tonight.moodShort},
					{Value: tonightMoodFresh, Title: t.tonight.moodFresh},
				},
			},
		},
	}

	p := d.account(ctx, profileTTL, refresh)
	var owned, recent reading[gameList]
	var reads sync.WaitGroup
	reads.Go(func() { owned = d.ownedGames(ctx, p, refresh) })
	reads.Go(func() { recent = d.recentGames(ctx, p, refresh) })
	reads.Wait()

	picksSection := wire.Section{
		Title:  t.tonight.picksSection,
		Icon:   wire.NavIconStar,
		Footer: t.message(owned.Issue, owned.Stale),
	}
	if owned.Data == nil {
		if owned.Issue == problemGameDetails {
			picksSection.Items = privacyChecklistItems(t, "tonight-privacy")
		} else {
			picksSection.Items, picksSection.Footer = []wire.Component{emptyWithIcon(picksSection.Footer, wire.NavIconInfo)}, ""
		}
		view.Sections = []wire.Section{controls, picksSection}
		return view
	}

	entries, backlogIssue := a.backlogEntries(d, p)
	if backlogIssue != "" {
		picksSection.Footer = joinText(picksSection.Footer, t.message(backlogIssue, false))
	}

	games := backlogGames(owned.Data, recent, entries)
	picks := tonightPicks(games, entries, tonightArgs{
		AvailableMinutes: tonightMinutesForBudget(budget),
		Mood:             tonightMoodArg(mood),
		Limit:            tonightViewLimit,
	}, &t.backlog)

	if len(picks) == 0 {
		picksSection.Items = []wire.Component{emptyWithIcon(t.tonight.noPicks, wire.NavIconStar)}
	} else {
		artworkIDs := make([]uint32, 0, len(picks))
		for i, pick := range picks {
			artworkIDs = append(artworkIDs, pick.AppID)
			id := appIDText(pick.AppID)
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       "tonight-pick-" + id,
				Title:     fmt.Sprintf("#%d · %s", i+1, t.gameName(pick.AppID, pick.Name)),
				Subtitle:  pick.Reason,
				Value:     t.playtime(uint64(pick.PlaytimeForever)),
				Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(pick.AppID), Aspect: wire.ThumbnailAspectWide},
				Action:    &wire.Action{ID: tonightSection + "-game-" + id},
			}
			entry := entries[pick.AppID]
			if badge := backlogBadge(t, entry.Status); badge != nil {
				row.Badge = badge
			} else if badge := ratingBadge(entry.Rating); badge != nil {
				row.Badge = badge
			}
			picksSection.Items = append(picksSection.Items, row)
		}
		if a.images != nil {
			a.images.prewarmArtwork(artworkIDs, epoch)
		}
	}

	view.Sections = []wire.Section{controls, picksSection}
	if len(owned.Data.Games) > 0 {
		view.Sections = append(view.Sections, wire.Section{Items: []wire.Component{aiComposeRow(t, t.tonight.recommend, libraryRecommendAction)}})
	}
	return view
}
