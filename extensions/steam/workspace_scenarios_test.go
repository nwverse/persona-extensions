package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/steam/internal/collection"
	"github.com/nwverse/persona-extensions/extensions/steam/internal/workspace"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func scenarioCollection(t *testing.T, application *app, scenario collection.Scenario) (workspace.ObjectRef, wire.ConversationIntent) {
	t.Helper()
	owner, target := collectionRef(t, fixtureID, "plan")
	_, _, err := application.collections.apply(owner, target, workspace.Edit[[]collection.Operation]{RequestID: "create", Operation: []collection.Operation{
		{Kind: collection.Create, Name: "Plan", Scenario: scenario, Players: 1},
		{Kind: collection.Add, AppID: 42}, {Kind: collection.Add, AppID: 43}, {Kind: collection.Add, AppID: 44},
		{Kind: collection.Reject, AppID: 44, Reason: "not for me"},
	}}, collectionOwner)
	requireStoreOK(t, err)
	intent, err := application.refs.issue(target, "summary", application.clock())
	requireStoreOK(t, err)
	return target, intent
}

func TestWorkspacePurchaseUsesMarketPlan(t *testing.T) {
	application := workspaceFixture(t, t.TempDir(), fixtureID)
	target, intent := scenarioCollection(t, application, collection.Sale)
	price := func(id, units uint32, discount int) wishItem {
		return wishItem{AppID: id, PriceChecked: true, Price: &storePrice{Currency: "USD", Final: units, DiscountPercent: discount}}
	}
	wishes := &wishList{Items: []wishItem{price(42, 800, 80), price(43, 600, 10), price(44, 10, 95), price(99, 20, 99)}}
	application.wishes.Read(t.Context(), fixtureID+"/US/english", wishlistTTL, false, func(context.Context) (*wishList, problem) { return wishes, "" })
	goal := WishlistTarget{AppID: 43, Currency: "USD", MaxUnits: 650, UpdatedAt: time.Now()}
	requireStoreOK(t, application.stores.targets.Set(fixtureID, goal))
	nav := dslNav(14, "en")
	nav.State = ext.EncodeState(pageState{Collections: true, CollectionID: "plan", CollectionView: colViewDetail, CollectionState: colStateAll})
	view := collectionRenderView(t, application, nav)
	if !hasAction(view, collectionBudgetAction) {
		t.Fatal("missing local budget action")
	}
	guideActResult(t, application, nav, view, collectionBudgetAction, map[string]string{saleBudgetField: "9.00"})
	list, err := application.collections.read(target.Scope(), target)
	requireStoreOK(t, err)
	if list.Budget.Units != 900 || list.Budget.Currency != "USD" || list.Revision != 2 {
		t.Fatalf("invalid persisted budget: %+v", list)
	}
	want := planSale(900, "USD", map[uint32]WishlistTarget{43: goal}, nil, time.Now(), reading[wishList]{Data: &wishList{Items: wishes.Items[:2]}})
	projection := workspaceProjectionFor(t, application, intent)
	contains(t, fmt.Sprint(projection.Entries), "sale_plan", fmt.Sprintf("total_minor=%d", want.Total), "game_43=600", "target_met=true")
	if want.Total != 600 || strings.Contains(fmt.Sprint(projection.Entries), "game_99") {
		t.Fatal("budget escaped active collection items")
	}
	goal.Watched = true
	requireStoreOK(t, application.stores.targets.Set(fixtureID, goal))
	application.wishes.Read(t.Context(), fixtureID+"/US/english", wishlistTTL, true, func(context.Context) (*wishList, problem) {
		return &wishList{Items: []wishItem{{AppID: 42, IsFree: true, PriceChecked: true}}}, ""
	})
	application.storeBrowse.Read(t.Context(), watchCacheKey(fixtureID, "US", "english", []uint32{43}), wishlistTTL, false, func(context.Context) (*map[uint32]storeBrowseItem, problem) {
		return &map[uint32]storeBrowseItem{43: {AppID: 43, BestPurchase: &storePurchaseOption{Final: "525"}}}, ""
	})
	contains(t, fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries), "total_minor=525", "free=1", "game_43=525 target_met=true")
	application.config.CountryCode = "GB"
	if strings.Contains(fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries), "total_minor=") {
		t.Fatal("carried a USD budget into GBP")
	}
}

func TestWorkspacePinnedRouteRequiresSteamEvidence(t *testing.T) {
	application := workspaceFixture(t, t.TempDir(), fixtureID)
	owner, _ := workspace.AccountScope(fixtureID)
	target := createGuideFixture(t, application.guides, owner)
	intent, err := application.refs.issue(target, "summary", application.clock())
	requireStoreOK(t, err)
	pins := []string{"locked", "done", "secret", "missing"}
	requireStoreOK(t, application.backlog.Set(fixtureID, 42, BacklogEntry{PinnedAchievements: pins, Note: "private route"}))
	checkCached(t, "profile", application.account(t.Context(), profileTTL, false))
	before := fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries)
	contains(t, before, "achievement_route", "unknown")
	application.hunter.Read(t.Context(), fixtureID+"/42", achievementsTTL, false, func(context.Context) (*legacyAchievements, problem) {
		return &legacyAchievements{Success: true, Achievements: []legacyAchievement{{ID: "locked", Achieved: new(0)}, {ID: "done", Achieved: new(1)}, {ID: "secret", Achieved: new(0)}}}, ""
	})
	application.publicData.schemas.Read(t.Context(), "42/english", profileTTL, false, func(context.Context) (*achievementSchema, problem) {
		return &achievementSchema{Definitions: map[string]achievementDefinition{"locked": {Name: "Explore"}, "secret": {Name: "Unseen spoiler", Hidden: true}}}, ""
	})
	got := fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries)
	contains(t, got, "unlocked=1/3", "active=2", "unknown=1", "Explore")
	if strings.Contains(got, "Unseen spoiler") || strings.Contains(got, "private route") || strings.Contains(got, "secret") {
		t.Fatal("leaked locked or private data", got)
	}
	entry, _, err := application.backlog.Get(fixtureID, 42)
	if err != nil || !reflect.DeepEqual(entry.PinnedAchievements, pins) {
		t.Fatal("projection modified pins", entry, err)
	}
}

func TestWorkspaceBacklogUsesTonightAndScopedRecap(t *testing.T) {
	application := workspaceFixture(t, t.TempDir(), fixtureID)
	current := time.Date(2026, 6, 19, 10, 0, 0, 0, time.UTC)
	application.now = func() time.Time { return current }
	_, intent := scenarioCollection(t, application, collection.Backlog)
	checkCached(t, "profile", application.account(t.Context(), profileTTL, false))
	owned := &gameList{Games: []game{{AppID: 42, Name: "Alpha", PlaytimeForever: 95}, {AppID: 43, Name: "Beta", PlaytimeForever: 60}, {AppID: 44, Name: "Rejected game"}, {AppID: 99, Name: "Unrelated"}}}
	application.library.Read(t.Context(), fixtureID, libraryTTL, false, func(context.Context) (*gameList, problem) { return owned, "" })
	marks := map[uint32]BacklogEntry{42: {Rating: 5, Tags: []string{"puzzle"}, Note: "Hidden memo"}, 43: {Rating: 2}, 99: {Rating: 5}}
	for id, mark := range marks {
		requireStoreOK(t, application.backlog.Set(fixtureID, id, mark))
	}
	prior := recapSnapshot{At: current.Add(-48 * time.Hour), Minutes: map[uint32]uint32{42: 60, 43: 50, 99: 10}}
	_, err := application.stores.playtime.observeRecap(fixtureID, prior)
	requireStoreOK(t, err)
	if strings.Contains(fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries), "playtime_minutes=") {
		t.Fatal("fabricated a comparison from one observation")
	}
	_, err = application.stores.playtime.observeRecap(fixtureID, recapSnapshot{At: current, Minutes: map[uint32]uint32{42: 95, 43: 60, 99: 600}})
	requireStoreOK(t, err)
	pool := newTonightPool(backlogGames(owned, reading[gameList]{}, marks), marks)
	pool.games = pool.games[:2]
	want, _, _, _ := pool.batchPicks(tonightBudget2h, tonightMoodBacklog, 0, &english.backlog)
	got := fmt.Sprint(workspaceProjectionFor(t, application, intent).Entries)
	contains(t, got, "tonight", fmt.Sprintf("first=game_%d", want[0].AppID), "playtime_minutes=45", "compared_games=2")
	if strings.Contains(got, "Hidden memo") || strings.Contains(got, "Unrelated") || strings.Contains(got, "game_99") {
		t.Fatal("out-of-scope play data", got)
	}
}
