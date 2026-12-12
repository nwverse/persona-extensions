package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestLocalWatchActionsAndDSL(t *testing.T) {
	for _, version := range []int{12, 14, 15} {
		t.Run(fmt.Sprint(version), func(t *testing.T) {
			server := newFakeSteam(t, time.Second)
			server.reply(wishlistPath, 200, `{"response":{"items":[]}}`)
			server.reply(appDetailsPath, 200, `{}`)
			steam := &app{}
			host := startPublicSteamHost(t, server, steam, t.TempDir(), fmt.Sprintf(`{"steam_id":%q}`, fixtureID))
			nav := dslNav(version, "en")
			home := viewAnswer(t, host, nav)
			step := func(view wire.View, action string, values map[string]string) wire.View {
				next := detailActionView(t, steam, nav, view, action, values)
				requireStoreOK(t, checkDSLVersion(next, version))
				return next
			}
			store := step(home, openStorePagePrefix+appIDText(firstApp), nil)
			watch := step(store, watchAddAction, nil)
			if !viewHasAction(&watch, watchRemoveAction) {
				t.Fatal("watch not removable")
			}
			check := func(units uint32) {
				target, found, err := steam.stores.targets.Get(fixtureID, firstApp)
				if err != nil || !found || !target.Watched || target.MaxUnits != units {
					t.Fatalf("watch = %+v, %v", target, err)
				}
				if _, found, _ := steam.stores.targets.Get(fixtureID2, firstApp); found {
					t.Fatal("watch leaked to another account")
				}
			}
			check(0)
			list := step(home, openWishlistAction, nil)
			row := findComponentByKey(list, "watch-"+appIDText(firstApp))
			if row == nil || len(row.Actions) != 2 || findComponentByKey(list, "wish-"+appIDText(firstApp)) != nil {
				t.Fatalf("local group: %+v", row)
			}
			calls := server.dataHit(storeBrowsePath)
			edit := step(list, row.Actions[0].Action.ID, nil)
			saved := step(edit, wishlistTargetSaveAction, map[string]string{wishlistTargetPriceField: "4"})
			check(400)
			step(saved, wishlistTargetClearAction, nil)
			check(0)
			step(list, openWishlistAction, nil)
			if server.dataHit(storeBrowsePath) != calls {
				t.Fatal("a fresh watch quote was fetched twice")
			}
			removed := step(list, row.Actions[1].Action.ID, nil)
			if findComponentByKey(removed, row.Key) != nil {
				t.Fatal("watch still listed")
			}
		})
	}
}

func TestLocalWatchInboxAndCleanup(t *testing.T) {
	server := newFakeSteam(t, time.Second)
	now := time.Now().UTC()
	steam := newInboxTestApp(server, t.TempDir(), func() time.Time { return now }, config{CountryCode: "US", TokenConfig: TokenConfig{InboxEventsEnabled: true, SaleRoundupEnabled: true, InboxMaxEventsPerDay: 1}})
	seedInboxWishlist(t, server, inboxFixtureGame{firstApp, 399, 70, ""}, inboxFixtureGame{secondApp, 450, 60, ""}, inboxFixtureGame{thirdApp, 550, 50, ""}, inboxFixtureGame{777, 600, 40, ""})
	server.reply(wishlistPath, http.StatusOK, fmt.Sprintf(`{"response":{"items":[{"appid":%d},{"appid":%d},{"appid":%d}]}}`, firstApp, secondApp, thirdApp))
	for _, id := range []uint32{777, firstApp, 888} {
		units := uint32(100)
		if id == 777 {
			units = 600
		}
		requireStoreOK(t, steam.stores.targets.Set(fixtureID, WishlistTarget{AppID: id, Watched: true, MaxUnits: units, Currency: "USD", UpdatedAt: now}))
	}
	server.reply(ownedPath, 200, `{"response":{"game_count":1,"games":[{"appid":888,"name":"Owned"}]}}`)
	things, changed := scanTestInbox(t, steam, &english)
	if !changed || len(things) != 1 || things[0].Kind != wishlistPriceKind || things[0].URL != storeLink(777) {
		t.Fatalf("local target lost to roundup: %+v", things)
	}
	for _, id := range []uint32{firstApp, 888} {
		target, _, err := steam.stores.targets.Get(fixtureID, id)
		if err != nil || target.Watched || id == firstApp && target.MaxUnits != 100 {
			t.Fatalf("cleanup: %+v %v", target, err)
		}
	}
	history, err := steam.stores.prices.Histories(fixtureID, "US", 777)
	requireStoreOK(t, err)
	if history[777].Latest.Final != 600 {
		t.Fatal("missing history")
	}
	raw, _ := json.Marshal(things)
	contains(t, string(raw), english.inboxTarget)
}
