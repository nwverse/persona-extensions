package main

import (
	"cmp"
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

const (
	sortPlaytime  = "playtime"
	sortName      = "name"
	maxQueryRunes = 100
	readBudget    = 18 * time.Second
	httpTimeout   = 12 * time.Second
)

type steamData struct {
	client      steamClient
	config      config
	setup       problem
	vanity      *cacheSlot[string]
	profile     *cacheSlot[player]
	library     *cacheSlot[gameList]
	recent      *cacheSlot[gameList]
	wishes      *cacheSlot[wishList]
	wishIDs     *cacheSlot[map[uint32]struct{}]
	friendList  *cacheSlot[friendRoster]
	friendState *cacheSlot[[]player]
	progress    gameReadCache[achievementProgressKey, achievementProgress]
	stores      steamStores
	memory      memoryObservations
	lastAccount atomic.Pointer[reading[player]]
	inbox       atomic.Pointer[wishlistInbox]
}

func newSteamData(cfg config, key, dir string, httpClient *http.Client, now func() time.Time) *steamData {
	key = strings.TrimSpace(key)
	cfg, setup := cfg.normalized(key)
	var cacheDir string
	if dir != "" {
		cacheDir = filepath.Join(dir, "steam-cache-v1")
	}
	d := &steamData{
		client:  steamClient{http: httpClient, key: key},
		config:  cfg,
		setup:   setup,
		vanity:  newSlot[string](cacheDir, "vanity", now),
		profile: newSlot[player](cacheDir, "profile", now),
		library: newSlot[gameList](cacheDir, "library", now),
		recent:  newSlot[gameList](cacheDir, "recent", now),
		wishes:  newSlot[wishList](cacheDir, "wishlist", now),
		wishIDs: newSlot[map[uint32]struct{}]("", "", now),
		stores:  newSteamStores(dir),
	}
	d.wishes.mergeStale = mergeStaleWishlist
	if cfg.CountryCode == "" {
		// Older profile snapshots can still supply stale presence during the first region lookup.
		d.profile.isFresh = func(p *player) bool { return p.ProfileCountry != nil }
	}
	if cfg.FriendsRadarEnabled {
		d.friendList = newSlot[friendRoster]("", "", now)
		d.friendState = newSlot[[]player]("", "", now)
		// Friend membership verifies visibility and selection for subsequent reads.
		d.friendList.staleLimit, d.friendState.staleLimit = 0, friendMaxStaleAge
	}
	return d
}

func (d *steamData) hasKey() bool { return d.client.key != "" }

func (d *steamData) keyReadIssue() problem {
	if d.setup != "" {
		return d.setup
	}
	if !d.hasKey() {
		return problemKeyRequired
	}
	return ""
}

func (d *steamData) account(ctx context.Context, ttl time.Duration, refresh bool) (out reading[player]) {
	if issue := d.keyReadIssue(); issue != "" {
		return reading[player]{Issue: issue}
	}
	defer func() {
		if out.Issue != problemCanceled {
			d.lastAccount.Store(&out)
		}
	}()
	id := d.config.SteamID
	if d.config.steamIDIsVanity {
		r := d.resolveVanity(ctx, refresh)
		if r.Data == nil {
			return reading[player]{Issue: r.Issue}
		}
		id = *r.Data
		// A failed vanity lookup may be using the former account. Keep the whole read visibly stale.
		p := d.readPlayer(ctx, id, ttl, refresh)
		if p.Data != nil && r.Stale && p.Issue == "" {
			p.Stale, p.Issue = true, r.Issue
		}
		return p
	}
	return d.readPlayer(ctx, id, ttl, refresh)
}

func (d *steamData) resolveVanity(ctx context.Context, refresh bool) reading[string] {
	name := d.config.SteamID
	return d.vanity.read(ctx, name, profileTTL, refresh, func(ctx context.Context) (*string, problem) {
		return d.client.resolve(ctx, name)
	})
}

// A vanity name can change owners. The caller can request a fresh lookup and
// this method only returns a mapping when Steam has confirmed it.
func (d *steamData) confirmedAccountID(ctx context.Context, refresh bool) (string, problem) {
	if d.setup != "" {
		return "", d.setup
	}
	if !d.config.steamIDIsVanity {
		return d.config.SteamID, ""
	}
	r := d.resolveVanity(ctx, refresh)
	if r.Issue != "" {
		return "", r.Issue
	}
	return *r.Data, ""
}

func (d *steamData) readPlayer(ctx context.Context, id string, ttl time.Duration, refresh bool) reading[player] {
	return d.profile.read(ctx, id, ttl, refresh, func(ctx context.Context) (*player, problem) {
		return d.client.profile(ctx, id)
	})
}

func publicProfile(p reading[player]) problem {
	if p.Data == nil {
		if p.Issue == "" {
			return problemResponse
		}
		return p.Issue
	}
	if !p.Data.Public {
		return problemPrivate
	}
	return ""
}

func (d *steamData) readID(p reading[player]) (string, problem) {
	if issue := d.keyReadIssue(); issue != "" {
		return "", issue
	}
	if issue := publicProfile(p); issue != "" {
		return "", issue
	}
	return p.Data.SteamID, ""
}

func (d *steamData) wishlistID(p reading[player]) (string, problem) {
	if d.setup == "" && !d.hasKey() {
		// In the public tier, Steam checks wishlist visibility on the wishlist request.
		return d.config.SteamID, ""
	}
	return d.readID(p)
}

func (d *steamData) ownedGames(ctx context.Context, p reading[player], refresh bool) reading[gameList] {
	return d.readGames(ctx, p, d.library, libraryTTL, refresh, false)
}

func (d *steamData) recentGames(ctx context.Context, p reading[player], refresh bool) reading[gameList] {
	return d.readGames(ctx, p, d.recent, recentTTL, refresh, true)
}

func (d *steamData) readGames(ctx context.Context, p reading[player], slot *cacheSlot[gameList], ttl time.Duration, refresh, recent bool) reading[gameList] {
	id, issue := d.readID(p)
	if issue != "" {
		return reading[gameList]{Issue: issue}
	}
	return slot.read(ctx, id, ttl, refresh, func(ctx context.Context) (*gameList, problem) {
		list, issue := d.client.games(ctx, id, recent)
		if !recent && issue == "" && list != nil && !list.Truncated && !p.Stale {
			snapshot := snapshotPlaytime(list, slot.now())
			_ = d.stores.playtime.Record(id, snapshot)
		}
		return list, issue
	})
}

func (d *steamData) wishlist(ctx context.Context, p reading[player], language string, refresh bool) reading[wishList] {
	r, _ := d.wishlistWithCountry(ctx, p, language, refresh)
	return r
}

func (d *steamData) wishlistWithCountry(ctx context.Context, p reading[player], language string, refresh bool) (reading[wishList], string) {
	id, issue := d.wishlistID(p)
	country := d.storeCountry(ctx, id)
	if issue != "" {
		return reading[wishList]{Issue: issue}, country
	}
	return d.wishes.read(ctx, id+"/"+country+"/"+language, wishlistTTL, refresh, func(ctx context.Context) (*wishList, problem) {
		list, issue := d.client.wishlist(ctx, id, country, language)
		if list != nil && issue != problemCanceled && !p.Stale {
			at, quotes := d.wishes.now(), wishlistQuotes(list)
			_ = d.stores.prices.Observe(id, country, at, quotes)
		}
		return list, issue
	}), country
}

func (d *steamData) achievements(ctx context.Context, p reading[player], appID uint32) reading[achievementProgress] {
	id, issue := d.readID(p)
	if issue != "" {
		return reading[achievementProgress]{Issue: issue}
	}
	return d.readAchievementProgress(ctx, id, appID, func(ctx context.Context) (*achievementProgress, problem) {
		return d.client.achievements(ctx, id, appID)
	})
}

func compareName(a, b game) int {
	if byName := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); byName != 0 {
		return byName
	}
	return cmp.Compare(a.AppID, b.AppID)
}

func compareRecent(a, b game) int {
	if byTime := cmp.Compare(b.Playtime2Weeks, a.Playtime2Weeks); byTime != 0 {
		return byTime
	}
	return compareName(a, b)
}

func libraryGames(list []game, query, sort string) []game {
	query = strings.ToLower(strings.TrimSpace(query))
	matches := make([]game, 0, len(list))
	for _, g := range list {
		if query == "" || strings.Contains(strings.ToLower(g.Name), query) || appIDText(g.AppID) == query {
			matches = append(matches, g)
		}
	}
	slices.SortFunc(matches, func(a, b game) int {
		if sort == sortPlaytime && a.PlaytimeForever != b.PlaytimeForever {
			return cmp.Compare(b.PlaytimeForever, a.PlaytimeForever)
		}
		return compareName(a, b)
	})
	return matches
}
