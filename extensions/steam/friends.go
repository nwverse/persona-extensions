package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	friendsRadarTool  = "steam_friends_radar"
	coopOverlapTool   = "steam_coop_overlap"
	friendListPath    = "/ISteamUser/GetFriendList/v1/"
	friendListTTL     = 6 * time.Hour
	friendStateTTL    = 2 * time.Minute
	friendMaxStaleAge = 5 * time.Minute
	friendBatchSize   = 100
	maxFriends        = 2_000
	pageFriendsShown  = 8
	coopViewLimit     = 20
	friendCoopPrefix  = "friend-coop-"
	maxOverlapFriends = 5
	maxCoopScan       = 3 * storeBatchSize

	problemFriendsDisabled  problem = "friends_radar_disabled"
	problemFriendList       problem = "friends_list_unavailable"
	problemFriendState      problem = "friends_presence_unavailable"
	problemFriendListCap    problem = "friends_list_truncated"
	problemFriendUnverified problem = "friend_not_verified"
	problemFriendName       problem = "friend_name_not_found"
	problemFriendNameDup    problem = "friend_name_ambiguous"
	problemFriendLibrary    problem = "friend_game_details_unavailable"
	problemFriendLibraryCap problem = "shared_library_truncated"
	problemCoopStore        problem = "store_categories_unavailable"
)

var friendsTools = []wire.ConnectorTool{
	{
		Name:        friendsRadarTool,
		Description: "Read friends' visible presence and current games. The in_game_now groups cover the returned page. Use next_offset to read more.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + pageProperties + `,"online_only":{"type":"boolean","default":true},"in_game_only":{"type":"boolean","default":false}}}`),
	},
	{
		Name:        coopOverlapTool,
		Description: "Find games shared by the current account and all selected friends whose libraries Steam shares. Provide one friend selector and continue with next_offset. Check friend visibility and coop_support in the result.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{` + pageProperties + `,"friend_steam_id":{"type":"string","pattern":"^[0-9]{17}$"},"friend_steam_ids":{"type":"array","description":"One to five distinct friend SteamID64 strings.","items":{"type":"string","pattern":"^[0-9]{17}$"}},"friend_query":{"type":"string","description":"An exact friend nickname, ignoring case."},"coop_only":{"type":"boolean","default":true,"description":"Keep multiplayer, co-op and games with unknown Store categories."}}}`),
	},
}

type friendsRadarArgs struct {
	listArgs
	OnlineOnly *bool `json:"online_only"`
	InGameOnly bool  `json:"in_game_only"`
}

type friendRoster struct {
	IDs       []string `json:"ids"`
	Truncated bool     `json:"truncated,omitempty"`
}

type friendActivity struct {
	roster  *friendRoster
	players []player
	issue   problem
	stale   bool
	at      time.Time
}

func (d *steamData) readFriendRoster(ctx context.Context, ui, refresh bool) (string, reading[friendRoster]) {
	if d.friendList == nil {
		return "", reading[friendRoster]{Issue: problemFriendsDisabled}
	}
	if issue := d.keyReadIssue(); issue != "" {
		return "", reading[friendRoster]{Issue: issue}
	}
	id := d.config.SteamID
	if d.config.steamIDIsVanity {
		if ui && !refresh {
			r := d.resolveVanity(ctx, false)
			if r.Data == nil {
				return "", reading[friendRoster]{Issue: r.Issue}
			}
			id = *r.Data
		} else {
			var issue problem
			id, issue = d.confirmedAccountID(ctx, refresh)
			if issue != "" {
				return "", reading[friendRoster]{Issue: issue}
			}
		}
	}
	fetch := func(ctx context.Context) (*friendRoster, problem) { return d.client.friendsList(ctx, id) }
	if ui {
		return id, d.friendList.read(ctx, id, friendListTTL, refresh, fetch)
	}
	return id, d.friendList.readThrough(ctx, id, friendListTTL, false, 0, fetch)
}

func (c steamClient) friendsList(ctx context.Context, id string) (*friendRoster, problem) {
	var reply struct {
		List *struct {
			Friends []struct {
				SteamID      string `json:"steamid"`
				Relationship string `json:"relationship"`
			} `json:"friends"`
		} `json:"friendslist"`
	}
	params := url.Values{"steamid": {id}, "relationship": {"friend"}}
	switch issue := c.get(ctx, apiBase+friendListPath, params, true, &reply); issue {
	case "":
	case problemBadCall, problemDenied, problemMissing:
		return nil, problemFriendList
	default:
		return nil, issue
	}
	if reply.List == nil || reply.List.Friends == nil {
		return nil, problemFriendList
	}
	roster := &friendRoster{IDs: make([]string, 0, min(len(reply.List.Friends), maxFriends))}
	seen := make(map[string]bool, cap(roster.IDs))
	for _, f := range reply.List.Friends {
		if f.SteamID == id || !validSteamID(f.SteamID) || (f.Relationship != "" && f.Relationship != "friend") || seen[f.SteamID] {
			continue
		}
		if len(roster.IDs) == maxFriends {
			roster.Truncated = true
			break
		}
		seen[f.SteamID] = true
		roster.IDs = append(roster.IDs, f.SteamID)
	}
	slices.Sort(roster.IDs)
	return roster, ""
}

func (d *steamData) readFriendPresence(ctx context.Context, id string, roster *friendRoster, ui, refresh bool) reading[[]player] {
	// A changed roster must never reuse presence from a removed friend.
	digest := sha256.Sum256([]byte(strings.Join(roster.IDs, ",")))
	scope := fmt.Sprintf("%s/%x", id, digest)
	fetch := func(ctx context.Context) (*[]player, problem) {
		if len(roster.IDs) == 0 {
			empty := []player{}
			return &empty, ""
		}
		return d.client.friendsPresence(ctx, roster.IDs)
	}
	if ui {
		return d.friendState.read(ctx, scope, friendStateTTL, refresh, fetch)
	}
	return d.friendState.readThrough(ctx, scope, friendStateTTL, false, friendMaxStaleAge, fetch)
}

func (c steamClient) friendsPresence(ctx context.Context, ids []string) (*[]player, problem) {
	players := make([]player, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	var issue problem
	available := len(ids) == 0
	for _, batch := range runBatches(ctx, ids, friendBatchSize, batchTimeout, c.friendSummaries) {
		if issue == "" {
			issue = batch.issue
		}
		available = available || batch.issue == "" || len(batch.value) > 0
		for _, p := range batch.value {
			if seen[p.SteamID] {
				continue
			}
			if p.State == "invisible" {
				p.State, p.PlayApp, p.Playing = "offline", 0, ""
			}
			seen[p.SteamID] = true
			players = append(players, p)
		}
	}
	if !available {
		return nil, issue
	}
	slices.SortFunc(players, func(a, b player) int {
		if order := cmp.Compare(friendRank(a), friendRank(b)); order != 0 {
			return order
		}
		if byName := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); byName != 0 {
			return byName
		}
		return strings.Compare(a.SteamID, b.SteamID)
	})
	return &players, issue
}

func (c steamClient) friendSummaries(ctx context.Context, ids []string) ([]player, problem) {
	var reply struct {
		Response *struct {
			Players []struct {
				SteamID      string `json:"steamid"`
				Name         string `json:"personaname"`
				Visibility   int    `json:"communityvisibilitystate"`
				State        *int   `json:"personastate"`
				GameID       string `json:"gameid"`
				Game         string `json:"gameextrainfo"`
				AvatarFull   string `json:"avatarfull"`
				AvatarMedium string `json:"avatarmedium"`
			} `json:"players"`
		} `json:"response"`
	}
	params := url.Values{"steamids": {strings.Join(ids, ",")}}
	switch issue := c.get(ctx, apiBase+playerPath, params, true, &reply); issue {
	case "":
	case problemBadCall, problemDenied, problemMissing:
		return nil, problemFriendState
	default:
		return nil, issue
	}
	if reply.Response == nil || reply.Response.Players == nil {
		return nil, problemResponse
	}
	players := make([]player, 0, len(ids))
	for _, item := range reply.Response.Players {
		if !slices.Contains(ids, item.SteamID) {
			continue
		}
		p := player{
			SteamID:    item.SteamID,
			Name:       c.text(item.Name),
			Public:     item.Visibility == 3,
			State:      "unknown",
			AvatarHash: parseAvatarURL(item.AvatarFull, item.AvatarMedium),
		}
		if p.Public {
			c.setPresence(&p, item.State, item.GameID, item.Game)
		}
		players = append(players, p)
	}
	return players, ""
}

func isPlaying(p player) bool { return p.PlayApp != 0 || p.Playing != "" }

func friendRank(p player) int {
	if isPlaying(p) {
		return 0
	}
	switch p.State {
	case "online", "looking_to_play", "looking_to_trade":
		return 1
	case "away", "busy", "snooze":
		return 2
	case "offline":
		return 3
	default:
		return 4
	}
}

func (d *steamData) readFriendActivity(ctx context.Context, ui, refresh bool) friendActivity {
	id, roster := d.readFriendRoster(ctx, ui, refresh)
	if roster.Data == nil {
		return friendActivity{issue: roster.Issue}
	}
	presence := d.readFriendPresence(ctx, id, roster.Data, ui, refresh)
	activity := friendActivity{roster: roster.Data, issue: presence.Issue, stale: presence.Stale, at: presence.At}
	if roster.Stale && (!presence.Stale || roster.At.Before(presence.At)) {
		activity.stale, activity.at = true, roster.At
	}
	if activity.issue == "" {
		activity.issue = roster.Issue
	}
	if presence.Data != nil {
		activity.players = *presence.Data
	}
	return activity
}

func (d *steamData) friendsRadar(ctx context.Context, out map[string]any, t *text, args friendsRadarArgs) {
	a := d.readFriendActivity(ctx, false, false)
	describeReading(out, "friends_radar", reading[friendActivity]{Issue: a.issue, Stale: a.stale, At: a.at}, t)
	if a.roster != nil {
		out["friend_count"] = len(a.roster.IDs)
		if a.roster.Truncated {
			describeReading(out, "friends_list", reading[friendRoster]{Issue: problemFriendListCap}, t)
		}
	}
	if a.players == nil {
		return
	}
	activeOnly := args.OnlineOnly == nil || *args.OnlineOnly
	matches := make([]player, 0, len(a.players))
	playing, known := 0, 0
	for _, p := range a.players {
		rank := friendRank(p)
		if rank == 0 {
			playing++
		}
		if rank < 4 {
			known++
		}
		if (args.InGameOnly && rank != 0) || (activeOnly && rank >= 3) {
			continue
		}
		matches = append(matches, p)
	}
	out["available"], out["in_game_count"] = true, playing
	out["presence_unknown_count"] = len(a.roster.IDs) - known
	page := setPage(out, "friends", matches, args.listArgs)
	out["in_game_now"] = groupCurrentGames(page)
}

type currentFriendGame struct {
	AppID   uint32   `json:"appid,omitempty"`
	Game    string   `json:"game,omitempty"`
	Count   int      `json:"count"`
	Friends []string `json:"friends"`
}

func groupCurrentGames(page []player) []currentFriendGame {
	type gameKey struct {
		appID uint32
		name  string
	}
	groups := make([]currentFriendGame, 0)
	indices := make(map[gameKey]int)
	for _, p := range page {
		if !isPlaying(p) {
			break // In-game friends are first in the sorted page.
		}
		key := gameKey{appID: p.PlayApp}
		if key.appID == 0 {
			key.name = strings.ToLower(p.Playing)
		}
		i, found := indices[key]
		if !found {
			i = len(groups)
			indices[key] = i
			groups = append(groups, currentFriendGame{AppID: p.PlayApp})
		}
		group := &groups[i]
		if group.Game == "" {
			group.Game = p.Playing
		}
		name := p.Name
		if name == "" {
			name = p.SteamID
		}
		group.Friends = append(group.Friends, name)
		group.Count++
	}
	return groups
}

func (d *steamData) friendsSection(ctx context.Context, t *text, refresh bool) wire.Section {
	a := d.readFriendActivity(ctx, true, refresh)
	if a.players == nil {
		return wire.Section{
			Title: t.coopUI.friendsRadarTitle,
			Icon:  wire.NavIconPerson,
			Items: []wire.Component{emptyWithIcon(t.message(a.issue, false), wire.NavIconPerson)},
		}
	}
	section := wire.Section{
		Title:  t.coopUI.friendsRadarTitle,
		Icon:   wire.NavIconPerson,
		Footer: t.message(a.issue, a.stale),
	}
	if a.roster != nil && a.roster.Truncated {
		section.Footer = joinText(section.Footer, t.message(problemFriendListCap, false))
	}
	shown := 0
	for _, p := range a.players {
		rank := friendRank(p)
		if rank > 1 {
			break // Sorted: in-game (0), online (1), away/busy (2), offline (3), unknown (4).
		}
		if shown == pageFriendsShown {
			section.Footer = joinText(section.Footer, t.coopUI.moreActiveFriends)
			break
		}
		name := p.Name
		if name == "" {
			name = t.unknownFriend
		}
		row := wire.Component{
			Type:   wire.ComponentRow,
			Key:    "friend-" + p.SteamID,
			Title:  name,
			Avatar: playerAvatar(&p, name),
			Action: &wire.Action{ID: friendCoopPrefix + p.SteamID},
		}
		if isPlaying(p) {
			row.Subtitle = t.gameName(p.PlayApp, p.Playing)
			row.Badge = &wire.Badge{Text: t.inGameBadge, Tone: wire.TonePositive}
		} else {
			stateLabel := t.states[p.State]
			if stateLabel == "" {
				stateLabel = t.states["online"]
			}
			row.Subtitle = stateLabel
			row.Badge = &wire.Badge{Text: stateLabel, Color: "blue"}
		}
		section.Items = append(section.Items, row)
		shown++
	}
	if len(section.Items) == 0 {
		section.Items = []wire.Component{emptyWithIcon(t.coopUI.noActiveFriends, wire.NavIconPerson)}
	} else {
		section.Footer = joinText(t.coopUI.friendsTapHint, section.Footer)
	}
	return section
}

const (
	coopModeModelKey   = "coop_mode"
	coopModeAll        = "all"
	coopModeOnlineCoop = "online_coop"
	coopModePvP        = "pvp"
	coopModeLocal      = "local"
)

func sharedGameModes(cats []string) []string {
	modes := []string{coopModeAll}
	var hasCoop, hasPvP, hasLocal bool
	for _, c := range cats {
		switch c {
		case "Online Co-op", "Co-op", "LAN Co-op":
			hasCoop = true
		case "Online PvP", "PvP", "LAN PvP":
			hasPvP = true
		case "Shared/Split Screen", "Shared/Split Screen Co-op", "Shared/Split Screen PvP":
			hasLocal = true
			if strings.Contains(c, "Co-op") {
				hasCoop = true
			}
			if strings.Contains(c, "PvP") {
				hasPvP = true
			}
		}
	}
	if hasCoop {
		modes = append(modes, coopModeOnlineCoop)
	}
	if hasPvP {
		modes = append(modes, coopModePvP)
	}
	if hasLocal {
		modes = append(modes, coopModeLocal)
	}
	return modes
}

func (a *app) friendCoopPage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	meta := uiReqMetaFrom(ctx)
	epoch := d.cache.disk.generation()
	view := &wire.View{Title: t.coopUI.title, Layout: wire.LayoutColumns, State: ext.EncodeState(st)}
	if !d.config.FriendsRadarEnabled || !d.hasKey() {
		view.Sections = []wire.Section{{
			Key:  "coop-disabled",
			Span: wire.SectionSpanFull,
			Link: &wire.SectionLink{Title: t.back, Action: wire.Action{ID: "back"}},
			Items: []wire.Component{
				emptyWithIcon(t.message(problemFriendsDisabled, false), wire.NavIconPerson),
			},
		}}
		return view
	}

	friendID := st.FriendCoopID
	friendName := st.FriendCoopName
	var friendPlayer *player
	if activity := d.readFriendActivity(ctx, true, refresh); activity.players != nil {
		for i := range activity.players {
			if activity.players[i].SteamID == friendID {
				p := activity.players[i]
				friendPlayer = &p
				if p.Name != "" {
					friendName = p.Name
				}
				break
			}
		}
	}
	if friendName == "" {
		friendName = t.unknownFriend
	}
	view.Title = fmt.Sprintf(t.coopUI.titleWithFriend, friendName)

	limit := coopViewLimit
	coopOnly := true
	out := make(map[string]any)
	args := coopOverlapArgs{
		listArgs: listArgs{Limit: &limit},
		FriendID: &friendID,
		CoopOnly: &coopOnly,
	}
	args.normalizeSelection()
	d.coopOverlap(ctx, out, t, args)

	games, _ := out["games"].([]sharedGame)
	sharedCount, _ := out["shared_count"].(int)
	friends, _ := out["friends"].([]overlapFriend)
	available, _ := out["available"].(bool)

	var friendVis string
	if len(friends) > 0 {
		friendVis = friends[0].Visibility
	}

	header := wire.Component{
		Type:     wire.ComponentHeader,
		Key:      "coop-friend-header",
		Title:    friendName,
		Subtitle: t.coopUI.subtitle,
		Avatar:   playerAvatar(friendPlayer, friendName),
	}
	if friendPlayer != nil && isPlaying(*friendPlayer) {
		header.Badges = []wire.Badge{{Text: t.inGameBadge, Tone: wire.TonePositive}}
	}

	summary := wire.Section{
		Key:   "coop-summary",
		Title: t.coopUI.title,
		Icon:  wire.NavIconPerson,
		Span:  wire.SectionSpanFull,
		Link:  &wire.SectionLink{Title: t.back, Action: wire.Action{ID: "back"}},
		Items: []wire.Component{header},
	}
	if available {
		summary.Items = append(summary.Items, wire.Component{
			Type: wire.ComponentStatGrid,
			Key:  "coop-stats",
			Stats: []wire.Stat{
				{Label: t.coopUI.sharedCount, Value: fmt.Sprintf("%d", sharedCount)},
				{Label: t.coopUI.coopCount, Value: fmt.Sprintf("%d", len(games))},
			},
		})
	}
	if warnings, ok := out["warnings"].([]toolWarning); ok {
		seen := make(map[string]bool)
		for _, w := range warnings {
			if w.Message != "" && !seen[w.Message] {
				summary.Footer = joinText(summary.Footer, w.Message)
				seen[w.Message] = true
			}
		}
	}

	listSection := wire.Section{
		Key:     "coop-games",
		Title:   t.coopUI.listSection,
		Icon:    wire.NavIconList,
		Span:    wire.SectionSpanFull,
		Columns: 2,
	}
	switch {
	case friendVis == libraryHidden:
		listSection.Items = []wire.Component{emptyWithIcon(t.coopUI.privateLibrary, wire.NavIconLock)}
	case !available:
		msg := summary.Footer
		if msg == "" {
			msg = t.message(problemNetwork, false)
		}
		listSection.Items = []wire.Component{emptyWithIcon(msg, wire.NavIconInfo)}
	case len(games) == 0:
		listSection.Items = []wire.Component{emptyWithIcon(t.coopUI.noSharedGames, wire.NavIconList)}
	default:
		var useLocalModes bool
		if meta.supportsLocalVisible() {
			present := map[string]bool{}
			for _, g := range games {
				for _, m := range sharedGameModes(g.Categories) {
					if m != coopModeAll {
						present[m] = true
					}
				}
			}
			if len(present) >= 2 {
				opts := []wire.ControlBarOption{pillOption(t.coopUI.modeAll, coopModeAll)}
				if present[coopModeOnlineCoop] {
					opts = append(opts, pillOption(t.coopUI.modeOnlineCoop, coopModeOnlineCoop))
				}
				if present[coopModePvP] {
					opts = append(opts, pillOption(t.coopUI.modePvP, coopModePvP))
				}
				if present[coopModeLocal] {
					opts = append(opts, pillOption(t.coopUI.modeLocal, coopModeLocal))
				}
				listSection.Items = append(listSection.Items, pillsControlBar("coop-mode-bar", coopModeModelKey, t.coopUI.modeLabel, opts))
				view.Model = stringDataModel(map[string]string{coopModeModelKey: coopModeAll})
				useLocalModes = true
			}
		}
		var artworkIDs []uint32
		for _, g := range games {
			artworkIDs = append(artworkIDs, g.AppID)
			id := appIDText(g.AppID)
			subtitle := fmt.Sprintf(t.coopUI.combinedTime, t.playtime(g.TotalPlaytime))
			if len(g.Categories) > 0 {
				cats := g.Categories
				if len(cats) > 3 {
					cats = cats[:3]
				}
				subtitle = strings.Join(cats, " · ") + " · " + subtitle
			} else if g.CoopSupport == coopUnknown {
				subtitle = t.coopUI.coopUnknown + " · " + subtitle
			}
			row := wire.Component{
				Type:      wire.ComponentRow,
				Key:       "coop-game-" + id,
				Title:     t.gameName(g.AppID, g.Name),
				Subtitle:  subtitle,
				Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(g.AppID), Aspect: wire.ThumbnailAspectWide},
				Action:    &wire.Action{ID: librarySection + "-game-" + id},
			}
			if useLocalModes {
				row.Visible = modelInExpr(coopModeModelKey, sharedGameModes(g.Categories)...)
			}
			if g.EveryonePlayed {
				row.Badge = &wire.Badge{Text: t.coopUI.everyonePlayed, Tone: wire.TonePositive}
			}
			listSection.Items = append(listSection.Items, row)
		}
		if a.images != nil {
			a.images.prewarmArtwork(artworkIDs, epoch)
		}
	}

	view.Sections = []wire.Section{summary, listSection}
	return view
}

type coopOverlapArgs struct {
	listArgs
	FriendID    *string  `json:"friend_steam_id"`
	FriendIDs   []string `json:"friend_steam_ids"`
	FriendQuery *string  `json:"friend_query"`
	CoopOnly    *bool    `json:"coop_only"`
}

func (a *coopOverlapArgs) normalizeSelection() bool {
	if a.FriendQuery != nil {
		*a.FriendQuery = strings.TrimSpace(*a.FriendQuery)
		return a.FriendID == nil && a.FriendIDs == nil && *a.FriendQuery != "" && utf8.RuneCountInString(*a.FriendQuery) <= nameRunes
	}
	if a.FriendID != nil {
		if a.FriendIDs != nil {
			return false
		}
		a.FriendIDs = []string{*a.FriendID}
	}
	if len(a.FriendIDs) < 1 || len(a.FriendIDs) > maxOverlapFriends {
		return false
	}
	for i, id := range a.FriendIDs {
		id = strings.TrimSpace(id)
		if !validSteamID(id) || slices.Contains(a.FriendIDs[:i], id) {
			return false
		}
		a.FriendIDs[i] = id
	}
	return true
}

func (d *steamData) findFriend(ctx context.Context, id string, roster *friendRoster, query string) (player, problem) {
	if roster.Truncated {
		return player{}, problemFriendListCap
	}
	result := d.readFriendPresence(ctx, id, roster, false, false)
	if result.Issue != "" {
		return player{}, result.Issue
	}
	var match player
	for _, p := range *result.Data {
		if !strings.EqualFold(p.Name, query) {
			continue
		}
		if match.SteamID != "" {
			return player{}, problemFriendNameDup
		}
		match = p
	}
	if match.SteamID == "" {
		return player{}, problemFriendName
	}
	return match, ""
}

const (
	libraryUnverified  = "not_verified"
	libraryUnavailable = "unavailable"
	libraryHidden      = "private_or_unavailable"
	libraryVisible     = "visible"
)

type overlapFriend struct {
	SteamID    string `json:"steam_id"`
	Name       string `json:"name,omitempty"`
	Visibility string `json:"library_visibility"`
}

func (d *steamData) coopOverlap(ctx context.Context, out map[string]any, t *text, args coopOverlapArgs) {
	account, roster := d.readFriendRoster(ctx, false, false)
	describeReading(out, "friends_list", roster, t)
	if roster.Data == nil {
		return
	}
	var name string
	if args.FriendQuery != nil {
		p, issue := d.findFriend(ctx, account, roster.Data, *args.FriendQuery)
		if issue != "" {
			describeReading(out, "friend_selection", reading[player]{Issue: issue}, t)
			return
		}
		args.FriendIDs, name = []string{p.SteamID}, p.Name
	}
	if roster.Data.Truncated {
		describeReading(out, "friends_list", reading[friendRoster]{Issue: problemFriendListCap}, t)
	}
	friends := make([]overlapFriend, len(args.FriendIDs))
	verified := 0
	for i, id := range args.FriendIDs {
		f := overlapFriend{SteamID: id, Name: name, Visibility: libraryUnverified}
		if slices.Contains(roster.Data.IDs, id) {
			f.Visibility = libraryUnavailable
			verified++
		}
		friends[i] = f
	}
	out["friends"], out["included_friend_count"] = friends, 0
	if verified < len(friends) {
		describeReading(out, "friend_selection", reading[player]{Issue: problemFriendUnverified}, t)
	}
	if verified == 0 {
		return
	}
	own, peers := d.client.overlapLibraries(ctx, account, friends)
	if own.Data == nil && own.Issue.temporary() {
		own = d.library.interruptedRead(account, own.Issue)
	}
	describeReading(out, "library", own, t)
	visible := make([]*gameList, 0, verified)
	truncated := own.Data != nil && own.Data.Truncated
	reported := make(map[problem]bool)
	for i, read := range peers {
		if read.Data != nil {
			friends[i].Visibility = libraryVisible
			visible = append(visible, read.Data)
			truncated = truncated || read.Data.Truncated
		}
		if read.Issue == problemFriendLibrary {
			friends[i].Visibility = libraryHidden
		}
		if read.Issue != "" && !reported[read.Issue] {
			describeReading(out, "friend_library", read, t)
			reported[read.Issue] = true
		}
	}
	if truncated {
		describeReading(out, "coop_overlap", reading[gameList]{Issue: problemFriendLibraryCap}, t)
	}
	out["included_friend_count"] = len(visible)
	out["partial"] = truncated || own.Data == nil || own.Stale || len(visible) < len(friends)
	if own.Data == nil || len(visible) == 0 {
		return
	}
	shared := sharedGames(own.Data, visible)
	country := defaultCountry
	if args.Offset < len(shared) {
		country = d.storeCountry(ctx, account)
	}
	page, next, categoryIssue := d.coopPage(ctx, shared, args, country, t.storeLanguage)
	if categoryIssue != "" {
		out["partial"] = true
		describeReading(out, "store_categories", reading[gameList]{Issue: problemCoopStore}, t)
	}
	out["available"], out["offset"], out["limit"] = true, args.Offset, args.limit()
	out["games"], out["shared_count"] = page, len(shared)
	if next < len(shared) {
		out["next_offset"] = next
	}
}

func (c steamClient) overlapLibraries(ctx context.Context, account string, friends []overlapFriend) (reading[gameList], []reading[gameList]) {
	type libraryQuery struct {
		id    string
		index int
	}
	queries := []libraryQuery{{id: account, index: -1}}
	for i, friend := range friends {
		if friend.Visibility != libraryUnverified {
			queries = append(queries, libraryQuery{id: friend.SteamID, index: i})
		}
	}
	reads := runBatches(ctx, queries, 1, batchTimeout, func(ctx context.Context, batch []libraryQuery) (*gameList, problem) {
		q := batch[0]
		list, issue := c.games(ctx, q.id, false)
		if q.index >= 0 && (issue == problemGameDetails || issue == problemBadCall) {
			issue = problemFriendLibrary
		}
		return list, issue
	})
	own := reading[gameList]{Data: reads[0].value, Issue: reads[0].issue}
	peers := make([]reading[gameList], len(friends))
	for i, read := range reads[1:] {
		peers[queries[i+1].index] = reading[gameList]{Data: read.value, Issue: read.issue}
	}
	return own, peers
}

type sharedGame struct {
	AppID          uint32   `json:"appid"`
	Name           string   `json:"name,omitempty"`
	TotalPlaytime  uint64   `json:"total_playtime"`
	EveryonePlayed bool     `json:"everyone_played"`
	CoopSupport    string   `json:"coop_support"`
	Categories     []string `json:"multiplayer_categories,omitempty"`
}

func sharedGames(own *gameList, peers []*gameList) []sharedGame {
	common := make(map[uint32]sharedGame, len(own.Games))
	for _, g := range own.Games {
		common[g.AppID] = sharedGame{AppID: g.AppID, Name: g.Name, TotalPlaytime: uint64(g.PlaytimeForever), EveryonePlayed: g.PlaytimeForever > 0}
	}
	for _, library := range peers {
		next := make(map[uint32]sharedGame, min(len(common), len(library.Games)))
		for _, g := range library.Games {
			match, found := common[g.AppID]
			if !found {
				continue
			}
			if match.Name == "" {
				match.Name = g.Name
			}
			match.TotalPlaytime += uint64(g.PlaytimeForever)
			match.EveryonePlayed = match.EveryonePlayed && g.PlaytimeForever > 0
			next[g.AppID] = match
		}
		common = next
	}
	return slices.SortedFunc(maps.Values(common), func(a, b sharedGame) int {
		if byTime := cmp.Compare(b.TotalPlaytime, a.TotalPlaytime); byTime != 0 {
			return byTime
		}
		return cmp.Compare(a.AppID, b.AppID)
	})
}

const (
	coopSupported = "supported"
	coopNotListed = "not_listed"
	coopUnknown   = "unknown"
)

var multiplayerCategories = map[uint32]string{
	1: "Multi-player", 9: "Co-op", 24: "Shared/Split Screen", 27: "Cross-Platform Multiplayer",
	36: "Online PvP", 37: "Shared/Split Screen PvP", 38: "Online Co-op", 39: "Shared/Split Screen Co-op",
	47: "LAN PvP", 48: "LAN Co-op", 49: "PvP",
}

type storeCoopSupport struct {
	status     string
	categories []string
}

func classifyPlayerCategories(ids []uint32) storeCoopSupport {
	result := storeCoopSupport{status: coopUnknown}
	singlePlayerOnly := len(ids) > 0
	for _, id := range ids {
		if label := multiplayerCategories[id]; label != "" && !slices.Contains(result.categories, label) {
			result.categories = append(result.categories, label)
		}
		singlePlayerOnly = singlePlayerOnly && id == 2 // Single-player
	}
	switch {
	case len(result.categories) > 0:
		result.status = coopSupported
	case singlePlayerOnly:
		result.status = coopNotListed
	}
	return result
}

func (d *steamData) coopPage(ctx context.Context, sorted []sharedGame, args coopOverlapArgs, country, language string) ([]sharedGame, int, problem) {
	coopOnly := args.CoopOnly == nil || *args.CoopOnly
	// The cursor counts examined entries in the raw intersection. A filtered page
	// can continue even if every game in this call's Store budget was single-player.
	limit, start := args.limit(), min(args.Offset, len(sorted))
	scan := limit
	if coopOnly {
		scan = maxCoopScan
	}
	candidates := sorted[start:min(len(sorted), start+scan)]
	ids := make([]uint32, 0, len(candidates))
	for _, game := range candidates {
		ids = append(ids, game.AppID)
	}
	key := fmt.Sprintf("coop/%s/%s/%v", country, language, ids)
	read := d.storeBrowse.read(ctx, key, publicStoreDetailTTL, false, func(ctx context.Context) (*map[uint32]storeBrowseItem, problem) {
		items, issue := d.client.browseStore(ctx, ids, country, language, storeDataRequest{})
		return &items, issue
	})
	var store map[uint32]storeBrowseItem
	if read.Data != nil {
		store = *read.Data
	}
	page := make([]sharedGame, 0, limit)
	next := start
	for _, g := range candidates {
		next++
		item := store[g.AppID]
		metadata := storeCoopSupport{status: coopUnknown}
		if item.Success == 1 && !item.Restricted {
			if g.Name == "" {
				g.Name = item.Name
			}
			if item.Categories != nil {
				metadata = classifyPlayerCategories(item.Categories.Players)
			}
		}
		if coopOnly && metadata.status == coopNotListed {
			continue
		}
		g.CoopSupport, g.Categories = metadata.status, metadata.categories
		page = append(page, g)
		if len(page) == limit {
			break
		}
	}
	return page, next, read.Issue
}
