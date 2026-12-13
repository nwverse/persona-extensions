# Steam

[Documentation](../README.md) · [Source](../../extensions/steam/README.md)

Steam 0.3.43 is a read-only Steam extension for **Personal › Steam**. Its four tabs are **Today**, **Library**, **Wishlist**, and **Discover**. Without an account, you start in Discover and can search the Store, inspect regional prices and screenshots, watch prices locally, plan a sale budget, organize scenario collections and use local living guides. A SteamID64 adds the public wishlist. A personal Web API key unlocks the library, playtime, achievements and optional Friends Radar.

**Today**, **Library**, and **Discover** mount unified entries to **My Collections**, **My guides / Wiki**, **Classic topics & drills** (including Mahjong Soul) and, when personal data is available, **Insights & recap**. **Wishlist** integrates **Sale purchase lists** beside Deal Radar and **Sale budget**, while **Library** integrates **Backlog clearing** and **Achievement route** entries. Details open on the host navigation stack. **Back** restores the previous filters, page and selection. **Refresh** keeps the detail open. Open **Library › Steam settings › Storage & cache** to inspect local data or clear rebuildable caches.

Everyday pages use Persona UI DSL v8–v15. On v15, guide and Store tabs, Tonight filters, co-op modes and eligible recap periods switch between already loaded results locally. Older clients get extension-handled controls rather than all panels at once. Searches, edits, refreshes and budget submissions still go to the extension. Browsing, filtering and calculations do not call a model.

## Setup

Steam uses read-only requests and creates no Steam login session. The Connect card opens **Setup steps** or **Open Settings**. Recovery cards help with custom URLs, private profiles, hidden game details, rejected keys and invalid IDs. Connector status shows the active access mode.

Steam 0.3.43 requires Persona Hub build `202612041932` or later. The Market retains a signed compatibility release for eligible older Hubs. [Install a local package](../installation.md#install-a-local-package) · [Compatible releases](../releases.md#compatible-releases)

1. In **Settings › Extensions › Steam**, paste your profile URL into **Steam profile URL or SteamID64** under **Account & connection**. The setting accepts a 17-digit SteamID64, a `steamcommunity.com/profiles/<SteamID64>` URL, a `steamcommunity.com/id/<vanity>` URL, or a plain vanity name. Profile URLs accept optional `http://` or `https://`, a `www.` prefix, and extra paths, queries or fragments. A custom `/id/` URL or plain vanity name requires a Web API key for resolution. Use a numeric SteamID64 or `/profiles/` URL for public access without a key. [Your Steam profile](https://steamcommunity.com/my/)
2. For the key tier, register a personal Web API key with Steam (any domain label such as `localhost` works; requires a non-limited Steam account with US$5+ spend), accept its terms, and paste the key into **Personal Steam Web API key (optional)**. The Hub stores the key as an encrypted secret. [Steam Web API key registration](https://steamcommunity.com/dev/apikey) · [Steamworks user keys](https://partner.steamgames.com/doc/webapi_overview/auth)
3. Set **My profile** and **Game details** to **Public** in Steam to make the wishlist and game activity visible, and uncheck **Always keep my total playtime private even if users can see my game details** (otherwise Steam reports 0 or empty playtime). For Friends Radar, also make **Friends List** public. Steam applies each player's own privacy settings to their data. Save the extension settings under **Settings › Extensions › Steam** and select **Refresh** on the Steam page. [Steam privacy settings](https://steamcommunity.com/my/edit/settings) · [Steam wishlist visibility](https://help.steampowered.com/en/faqs/view/0CAD-3B4D-B874-A065)

| Settings | What you can read |
| --- | --- |
| No account configured | In-page public Steam Store search, Featured Specials and Top Sellers, Store game details with local watches and a sale budget, guides and Mahjong practice, Store tags/research tools, public game news by AppID, and public achievement rankings. An on-demand Setup steps sub-view provides full onboarding guidance. |
| SteamID64 or numeric profile URL | The public tools above plus your public wishlist, regional prices, local observed lows and target prices, and optional wishlist Inbox alerts. |
| Steam profile or SteamID64 with a personal Web API key | The public features plus vanity resolution, profile and avatar, recent games, library and backlog, personal achievements, account-based game news, playtime recap, and optional Friends Radar and memory export. |

Existing Steam IDs, Web API keys, and local annotations carry forward. The extension ignores the old `auth_mode` setting. If you previously relied on QR sign-in, enter the profile URL or SteamID64 in settings. Steam's Authorized Devices page can revoke a previously issued session. [Steam Authorized Devices](https://store.steampowered.com/account/authorizeddevices)

### Settings layout

| Area | Controls |
| --- | --- |
| **Account & connection** | Your Steam profile URL or SteamID64 and optional personal Web API key are both visible before setup. |
| **Inbox & sync** | Steam Inbox events, sale roundups, wishlist event types, the discount threshold, the daily event cap, and triage rules. |
| Main settings form | Four visible feature toggles for Friends Radar, patch notes summaries, gaming profile memory export, and game discovery. |
| **More configuration & advanced settings** | Store country or region override, memory export dimensions, memory export item limit, discovery result limit and disk cache budget. |

## Store country or region

Leave **Store country or region override** (`country_code`) blank or select **Automatic** for wishlist prices, Inbox alerts and game research. With a Web API key, the extension uses the public profile's `loccountrycode` when Steam shares it. Public requests with no key and requests with no available profile country use `US`.

Choose a country or region to view prices and research games there. The picker shows both English and Chinese names beside the two-letter ISO 3166-1 alpha-2 code. A saved code takes priority, including `US` saved by an earlier version. If an earlier version saved a lowercase or mixed-case code, save it in uppercase before upgrading so it matches the picker's stored values. [ISO 3166 country codes](https://www.iso.org/iso-3166-country-codes.html)

## Collections, living guides and workspace collaboration

**My Collections** organizes games across reusable scenarios (**3-Player Co-op**, **Solo Relax**, **Deck Commute**, **Sale Decisions**, **Backlog Clear**, and custom lists) without adding a fifth top-level tab. Each item moves through four states (**Candidate**, **Shortlisted**, **Played**, and **Rejected** with an explicit reason). **Preference Profile** separates global preferences and protected hard exclusions (Layer 1) from per-collection scene rules (Layer 2) and transient one-off session constraints (Layer 3). Global hard exclusions apply across every list under the account and cannot be relaxed silently by AI.

**My guides / Wiki** provides stage-based living guides and a local spoiler-safe Wiki stored under `steam-store-v1`. Players choose their current stage and spoiler policy (**Current stage only**, **Allow next stage**, or **Unrestricted**) when starting a guide—no AI call is required. Locked-stage chapters, Wiki entries, builds and search results stay excluded from both the UI and assistant projections. Personal notes and reading state belong strictly to the player and survive AI revisions and cache clearing. When cached official patch notes arrive, affected entries show pending review status until verified.

Three high-frequency scenarios connect directly into these objects:

- **Sale purchase lists** (`Sale` scenario) reuse the deterministic local sale planner and saved target prices from **Wishlist**, displaying budget totals, remaining spend, known savings and top picks under budget.
- **Achievement routes** surface pinned sprint targets and confirmed Steam unlock progress inside the game's living guide, **Game details**, and **Insights & recap › Achievements**, never fabricating Steam unlock status or revealing locked hidden achievement names.
- **Backlog clearing lists** (`Backlog` scenario) reuse Tonight's Pick ranking and scoped monthly observed playtime recaps directly inside the collection and bridge cleanly from **Library** and **Tonight's Pick**.

Supported Persona clients open **Discuss this collection** or **Discuss this guide or Wiki entry** in a bound side panel or sheet scoped to that object (`conversation_scopes` `collection` and `guide`); older clients fall back to an editable `persona://compose` draft. Bound conversations read scoped projections via `steam_workspace_read` and submit revision-checked incremental edits via `steam_workspace_apply` (`confirm_always`), which always presents an approval summary before writing and never modifies personal notes, reading progress or global preferences.

## Guides and Mahjong Soul

**My guides** sorts pinned guides first, then recently read guides. Reopen a guide from Today, My guides or a game detail page to resume the last chapter. If it no longer exists, reading starts at the beginning. Reading and pinning leave the content revision date unchanged. When a cached official update is newer, the guide shows its date and headline. Opening or refreshing the guide does not request news.

The Mahjong Soul topic includes local hand analysis and discard practice. Only the interactive Web table uses the protected Static Web Bundle in `web/static/mahjong-table/`. It runs offline, without a privileged bridge. The manifest restricts it to Web and names the regular Steam UI as the fallback. The built-in trainer remains available without the Web table.

**Tonight’s Pick** asks AI about owned titles only when you choose the AI action. **Today** and **Discover** can instead request new games. Store discovery and guide creation or revision use separate opt-in skills. Available AI actions open a new conversation with an editable draft via `persona://compose`; they never send it automatically. If a required contribution is unavailable, follow the settings prompt.

## Assistant tools

The extension advertises these tools through its Steam connector, including to coding Agents. With `memory_sources` routing, Persona uses the curated gaming profile for recall and withholds the extension's connector reads and data-directory skill from ordinary assistant conversations. The `memory_export_enabled` setting controls what the profile shares. The navigation page provides the playtime recap and other account views. [Persona memory source routing](https://github.com/nwverse/persona/blob/main/docs/extensions/extensions.md#memory-sources)

| Tool | Result |
| --- | --- |
| `steam_profile` | Player name, presence and current game, with the owned game count when Steam shares it. |
| `steam_recent_games` | Games played in the last two weeks, lifetime minutes per game and total minutes played in the last two weeks. |
| `steam_library` | Owned games filtered by an optional `query` for title or AppID and `play_status` (`all`, `played`, or `unplayed`). Set `sort` to `playtime` (default), `last_played`, or `name`. |
| `steam_achievements` | Achievement progress for a single numeric `appid`, including unlocked and total counts. |
| `steam_wishlist` | Wishlist titles with current prices and discounts in the selected Store region. |
| `steam_achievement_hunter` | Locked achievements sorted by global unlock rate and a timeline of dated personal unlocks for one numeric `appid`. |
| `steam_game_news` | Latest game updates in descending date order for one optional numeric `appid` or a selection of the account's played games. |
| `steam_wishlist_deals` | Current wishlist discounts, target prices met, locally observed lows and limited-time giveaways, with Steam Store links. |
| `steam_backlog_summary` | Library counts by playtime, activity and local status, with optional paged titles. |
| `steam_backlog_mark` | Saves or clears one game's local annotation and returns the current annotation. |
| `steam_tonight_pick`, `steam_pick_game` | Ranked owned games with a short reason for each pick. |
| `steam_playtime_recap` | Period playtime, top games, new library entries and local progress changes. |
| `steam_topic_list`, `steam_topic_get` | List saved guides or read a guide, optionally filtering sections and tables by keyword. |
| `steam_topic_context` | Read the latest guide or Mahjong review handoff and available cached progress. |
| `steam_topic_upsert`, `steam_topic_delete` | Edit local guide content without changing Steam. |
| `steam_workspace_read`, `steam_workspace_apply` | Read scoped excerpts for a bound collection or living guide and propose approval-gated incremental updates. |
| `steam_mahjong_analyze` | Rank discards for a closed 14-tile Riichi hand, accounting for visible tiles. |
| `steam_storage_stats` | Bytes, file counts, item counts and the disk budget for local Steam data. |
| `steam_store_tags` | Localized Store tags and IDs when game research is enabled. |
| `steam_store_search` | Store games filtered by tags, price, language or platform when game research is enabled. |
| `steam_game_details` | Store details, Deck compatibility, prices and review summaries when game research is enabled. |
| `steam_friends_radar` | Friends' visible online and in-game activity when Friends Radar is enabled. |
| `steam_coop_overlap` | Shared games for up to five selected friends when Friends Radar is enabled. |

The recent games, library, wishlist and backlog list results accept an `offset` from 0 through 20,000 and a `limit` from 1 through 50, with 20 items by default. Continue with `next_offset` using the same filters and sort. Playtime is returned in minutes. Account reads can report `not_configured`, `api_key_required`, or `api_key_required_for_vanity` with setup guidance. A partial or cached result carries a warning when a request fails.

`steam_library` defaults to `play_status: all`. `played` requires positive lifetime minutes, and `unplayed` includes exactly zero lifetime minutes. `last_played` sorts by Steam's timestamp from newest to oldest, then lifetime minutes from highest to lowest, case-insensitive title and AppID. `last_played_at` is an RFC 3339 UTC timestamp from the existing `GetOwnedGames` response. A missing or zero Steam timestamp omits the field. Local annotation edits and library refresh times have no effect on it. [Steamworks GetOwnedGames](https://partner.steamgames.com/doc/webapi/IPlayerService#GetOwnedGames)

`steam_achievement_hunter` applies the same `offset` and `limit` to each list and provides `next_offset` when another page is available. The personal timeline uses Unix timestamps in seconds and starts with the most recent unlock. Hidden achievements carry `hidden: true`. Their names, API identifiers and descriptions appear only after a dated unlock. Missing achievement metadata yields `hidden: null` and hides those fields. When Steam withholds individual progress, use `global_easiest` and `global_rarest` as reference lists. Personal progress counts reflect what Steam supplies, with `unlocked: null` if it withholds the unlocked count.

`steam_game_news` accepts a `limit` from 1 through 20, with 10 updates by default. Pass an `appid` to read that game's news without a key. With a key, omit `appid` to check up to `games_limit` games (default 4, range 1–5) ranked by minutes played over the past two weeks. If the recent list is empty or unavailable, Steam ranks played library games by lifetime minutes. The default `official_only: true` uses Steam's official announcements feed and selects updates, patches and DLC using tags and headlines from up to 40 recent posts per game. This can miss posts without recognized tags or headlines. Set `official_only: false` to include other announcements and third-party media. Publication dates are Unix timestamps in seconds. [Steamworks news API](https://partner.steamgames.com/doc/webapi/ISteamNews)

`steam_wishlist_deals` accepts a `limit` from 1 through 50, with 20 by default. It checks the selected Store region on demand and sorts giveaways first, followed by new recorded lows and larger discounts. `observed_new_low` means the quote fell below the previous minimum recorded here for this region and currency. `observed_tied_low` marks a match instead. Neither flag establishes a Steam all-time low. The tool works while Inbox alerts are off and publishes no events.

## Backlog and tonight's picks

**Game library** supports sorting by **Playtime**, **Last played**, or **Name**, plus a segmented play-status filter (**All**, **Played**, or **Unplayed 0m**) that composes with search and resets pagination on change. Library rows display the official Steam last-played date when available and a compact personal star rating (`★ 1`–`★ 5`) harmonized with any local status badge. **Backlog & local progress** shows the counts for the visible library. Open a game from **Recently played** or **Game library** to inspect Steam's official **Last played** date separately from the local **Annotation updated** date, then choose an optional status, personal rating (Unrated or 1–5 ★), personal note (up to 240 characters), and custom tags (separated by commas or spaces, auto-trimmed and deduplicated, up to eight tags of 32 characters each), and select **Save annotation**. Rating-only annotations are supported. In game details, **Clear annotation** asks you to confirm removal of the status, rating, note and tags. It leaves achievement pins intact.

Use **Next session** to save a reminder. Today previews it for the current or most recent game, and game details show it outside the editor. Tonight boosts games rated 4–5 stars, lowers those rated 1–2 stars and rewards tags shared with other recent or highly rated games. A game cannot supply its own tag match.

Pin up to five locked achievements per account and game. Insights checks pinned games first in its 12-game scan, even below 75% completion. The completion figures show how many games were scanned. A confirmed unlock removes its pin; a failed read does not.

`steam_backlog_summary` returns counts by default. Pass a `bucket`, `status`, `limit` or `offset` to get a page of titles sorted by name. The `status` filter matches your exact local annotation, including `unplayed`. If you supply both filters, they apply together. Counts cover the analyzed games in the visible library and can overlap.

| Bucket | Included games |
| --- | --- |
| `never_played` | Zero lifetime minutes, excluding games marked `completed` or `dropped`. |
| `tried_under_2h` | One to 119 lifetime minutes. |
| `playing` | Marked `playing` or played within the last two weeks. |
| `long_term` | At least 1,200 lifetime minutes. |
| `queued`, `paused`, `completed`, `dropped` | Games with the corresponding local status. |

`steam_backlog_mark` takes a positive numeric `appid` and at least one of `status`, `rating`, `note` or `tags`. Valid statuses are `unplayed`, `playing`, `queued`, `paused`, `completed` and `dropped`. Use an integer from 1 to 5 for a personal star rating and `0` to clear it. Use an empty string to clear the note and an empty array to clear tags. Omitted fields keep their values. Send only `appid` and `clear: true` to remove the annotation. An annotation lasts while it has at least one populated field. Library refreshes preserve all four fields.

`steam_tonight_pick` and its alias `steam_pick_game` accept `available_minutes` from 1 to 1,440 (default 60) and a `mood` of `quick_session`, `continue_playing`, `clear_backlog`, `hidden_gem` or `any` (default). Quick picks favor games with recorded playtime within your budget. Continuing favors manually marked or recently active games. Clearing the backlog favors queued and unopened titles. Hidden gems favor games you tried briefly and haven't played in the last two weeks. The ranking uses aggregate playtime as a heuristic for time fit.

Filter tonight's candidates by an exact local `tag` or a title substring in `query`. Both ignore case and surrounding whitespace. The result defaults to five candidates, with a `limit` of 1 to 20. Set `include_completed: true` to consider completed games. Dropped games stay excluded.

Library, backlog and pick results include `rating` and `last_played_at` for each game when the corresponding data is available. Both the assistant tools and **Personal › Steam** support play-history sorting, played/unplayed filtering, personal 1–5 star ratings, and distinct official last-played vs. local annotation-updated timestamps. [Issue #1470](https://github.com/nwverse/persona-extensions/issues/1470)

## Playtime recap

Open **Personal › Steam › Library › Insights & recap** to switch between **Monthly**, **Quarterly**, **Yearly** and **All observed history**. The tool accepts `period` (`month`, `quarter`, `year`, or `all`, default `month`) and `top_n` (1–20, default 5).

Calendar periods begin at midnight UTC. The recap compares the earliest eligible snapshot in the period with the current complete library observation. They must be at least 24 hours apart and share at least one game. `all` starts at the earliest retained observation. The tool includes the actual `from` and `to` timestamps, so an observation that starts late in the period shows the shorter coverage. Only positive minute differences for games present at both endpoints count toward playtime and rankings. New games count as additions, not lifetime minutes gained. Removed games do not count as backlog progress.

With local annotations available at both ends, the recap reports net counts and games that moved into `completed`, `playing`, `backlog` or `dropped`. The backlog includes games marked unplayed, queued or paused and unmarked games with zero lifetime minutes. The backlog consumption rate is the share of games in that starting group that gained playtime or moved to playing or completed. The rate is null when the starting group is empty. The recap compares observed states at the two endpoints.

Without a comparable baseline, you see the current library, two weeks of recent playtime and current local annotation counts. Reopen it at least 24 hours after the first complete observation to compare changes. Older aggregate playtime files remain readable. The detailed observations begin with a complete recap read. The first complete observation each UTC day is eligible to save. The store retains each sampled month's first observation and the latest day, within a 400-day window. The extension writes recap observations atomically to `steam-store-v1/playtime-recap.json`.

**Value** estimates the library’s current value, not purchase history. Only priced paid games in the selected currency contribute. Free games, missing prices and other currencies are counted separately. Cost per hour uses eligible prices and lifetime hours with a one-hour minimum.

## Gaming profile memory

With a personal Web API key configured, enable **Export gaming profile to assistant memory** in **Settings › Extensions › Steam** and select the dimensions Persona may read. The `steam-gaming-profile` memory source makes zero outbound calls. It uses already observed games from the account's bounded local cache and the local ratings and statuses saved for that account. Genres and achievement milestones require data already collected by other Steam reads in the running extension.

| Dimension | Entries |
| --- | --- |
| `playstyle` | Most-played titles and known genres, plus up to three examples of 4–5 star games and up to three examples of 1–2 star or dropped games. These short summaries are eligible for standing context. |
| `active_games` | Games marked playing and games played in the last two weeks, with official UTC last-played dates when available. Completed and dropped games are omitted. |
| `backlog_progress` | Aggregate counts for games waiting or paused, playing, completed and dropped. |
| `milestones` | Representative titles with at least 20 hours of play, at least 90% of achievements unlocked when progress is known, or a local completion mark. |

All dimensions are selected by default when export is enabled. The default limit is 20 entries (1–100), with at most 2,048 UTF-8 bytes of entry text across the whole export. Turning export off or clearing the dimensions returns an empty profile, with zero Steam requests and zero extra context tokens. The profile leaves out Steam account IDs, credentials, emails, friend data, notes and tags. Persona applies its own rules for filtering and refreshing the entries it reads. [Persona memory source protocol and cache](https://github.com/nwverse/persona/blob/main/docs/extensions/extensions.md#memory-sources)

## Game research

| Tool | Arguments and result |
| --- | --- |
| `steam_store_tags` | Find Store tag IDs by name or ID with `query`. Set `language` for localized labels and use `limit` for a shorter list. |
| `steam_store_search` | Combine `query` and up to eight `tags` given as IDs or exact localized or English names. Set `max_price` in the selected Store currency, `discounted_only`, or `platforms` as needed. All listed platforms are required. `steam_deck` includes Verified and Playable games. Set `language` to require the listed game language and localize results. Sort by `relevance`, `reviews`, `price_asc`, or `release_date`. Use `exclude_owned` to remove titles confirmed in the current library. |
| `steam_game_details` | Pass one `appid` or an `appids` array, with optional `language`. Returns a short Store description, tags, genres, categories, release information, OS and Deck compatibility, controller and play modes, regional prices and discounts, and compact review summaries. |

The Store's display language defaults to the Hub locale where supported. Prices use the selected Store region, which both price-bearing research tools return as `country_code`. A budget of `19.99` means 19.99 in that currency, and `0` finds free offers. Use the formatted price in the answer. Numeric `final` values are in Steam's hundredths of the currency unit. Price may be absent for an unreleased or unpriced title. [Steam language codes](https://partner.steamgames.com/doc/store/localization/languages) · [Steam Deck compatibility](https://partner.steamgames.com/doc/steamhardware/compat)

Search uses a bounded first page from the Steam storefront and verifies its returned prices against the exact budget. A result marked `truncated` is a shortlist from a larger set. When the library or wishlist is unavailable, the corresponding `owned` or `in_wishlist` flag is null. With `exclude_owned` enabled the tool filters confirmed owned titles and preserves candidates whose status is unknown. [Steam storefront search](https://store.steampowered.com/search/?category1=998&deck_compatibility=3%2C2)

The tag directory has an eight-hour fresh cache and built-in common labels in English and Simplified Chinese for outages. Search has a three-second Store request budget and a 512 KiB response cap. Search results are fresh for 30 minutes. A cached result can display during background refresh for up to seven days from the last successful fetch. Results include an `as_of` timestamp. An uncached failure reports that search is unavailable. [Steam tag directory](https://store.steampowered.com/tagdata/populartags/english)

Details use StoreBrowse for app metadata, regional prices, supported platforms, categories and tags. A short storefront request can supply the separate genre taxonomy or fill missing app details. The review fields contain all-language Steam-purchase counts and percentages for the overall and rolling 30-day windows, with the Store's sentiment label when available. Percentages are absent for zero reviews. A failed data source can leave partial results with a warning. [Valve reviews API](https://partner.steamgames.com/doc/webapi/IUserReviewsService)

**Steam game discovery** is an optional skill under **Settings › Extensions › Steam › Contributions**. It helps the assistant translate natural language into tags, a search and a comparison of a few games. It starts switched off. Turning off `discovery_tools_enabled` hides the tools, returns a disabled error for direct calls, and withdraws the skill on the Hub's next skill refresh. [Persona skill delivery](https://github.com/nwverse/persona/blob/main/docs/extensions/extensions.md#assistant-content-from-the-data-directory-5770)

## Friends Radar

**Friends Radar** (`friends_radar_enabled`) is off by default. Enable it in **Settings › Extensions › Steam** to read friends' online status and public game libraries. **Personal › Steam** shows up to five friends with visible in-game activity. Only the navigation page and the two opt-in tools request friend data. The disabled setting hides the page section and both tool definitions, so the feature adds zero requests and zero tool definition tokens to assistant context.

From **Today**, select one to four friends. The page intersects your games with every readable selected library and identifies skipped friends. If none are readable, it shows no shared games. **Co-op**, **Multiplayer** and **PvP** use public Store categories for the current page. **All** retains single-player titles and games with missing categories. The tool below still accepts up to five friends.

| Tool | Inputs and results |
| --- | --- |
| `steam_friends_radar` | `online_only` defaults to `true` and includes friends who are playing, online, away or busy. Set `in_game_only` to `true` to see only friends whose current game is visible. Results rank playing friends first, followed by online friends, away or busy friends, then offline friends and unknown states. `in_game_count` counts visible playing friends across the scanned list. `in_game_now` groups the returned page by game. |
| `steam_coop_overlap` | Provide one `friend_steam_id` (a 17-digit SteamID64), `friend_steam_ids` (1–5 distinct SteamID64 strings), or `friend_query` (the full nickname, case insensitive). IDs must appear in the account's visible friends list. If multiple visible friends share a nickname, use a SteamID64. Games must be shared by you and every selected friend whose library Steam makes visible. The tool sorts by total lifetime minutes across those accounts and reports whether everyone included has played each title. |

Both tools accept `offset` and `limit`, with a default of 20 and a maximum of 50 results. Use `next_offset` with the same filters and friend selection. Friends Radar scans up to 2,000 friends and calls Steam for presence in batches of at most 100.

The overlap tool shows each selected friend's `library_visibility`. A private or unavailable library is omitted from the intersection, with a warning and a `partial` result when other libraries are visible. The tool needs at least one visible friend library and your own library to compute an intersection. Each library read uses up to 20,000 titles.

With `coop_only` enabled by default, the tool keeps Steam Store multiplayer and co-op categories such as **Online Co-op** and **Shared/Split Screen**. Check `multiplayer_categories` for the specific mode. Games with missing or inconclusive categories are included with `coop_support: unknown`. Setting `coop_only` to `false` also includes games that Steam categorizes as single-player only. `shared_count` is the intersection size before filtering. `next_offset` advances through that sorted intersection, so a page may have fewer games than requested or be empty and still have a next page. Each call checks up to 150 candidates in up to three anonymous Store batches.

Friends Radar requires a personal Web API key and a public **Friends List** to verify membership. Each friend's own privacy settings control their presence and **Game details**. You can select a verified SteamID directly when nickname lookup or presence is unavailable and Steam still shares the library. [Steam profile privacy](https://help.steampowered.com/en/faqs/view/588C-C67D-0251-C276) · [Steamworks friend list and player summaries](https://partner.steamgames.com/doc/webapi/ISteamUser#GetFriendList) · [Steamworks owned games](https://partner.steamgames.com/doc/webapi/IPlayerService#GetOwnedGames)

Friends Radar saves the roster and its presence snapshot while enabled. The roster is fresh for six hours and presence for two minutes. The Steam page can display cached activity while it refreshes. The friend tools verify membership with a current roster and can reuse presence up to five minutes old for the same roster after a temporary failure. Shared friend libraries are read for the current overlap request. Disabling Friends Radar removes the roster and presence files.

## Local watches and sale budgets

From a Store detail page, choose **Watch price locally** or **Save and watch locally** for a game outside your library and wishlist. Watches appear separately under **Wishlist**. They never add a game to Steam. Clearing the threshold keeps the watch; stopping a watch keeps the threshold. A confirmed library or wishlist match removes only the duplicate watch. Watches created before setup remain in the separate `public` scope.

**Sale budget** uses the displayed Store currency and loaded prices. It counts each AppID once, considers met targets first, then larger discounts, then new and tied recorded lows. Equal ranks keep list order. If a game does not fit, the planner tries the next one. It reports spend, remaining budget, known savings, and counts for free, missing or stale, and foreign-currency offers. It neither buys games nor calls AI.

## Wishlist Inbox alerts

Set **Steam Inbox events** in **Settings › Extensions › Steam** to opt in. With a resolved SteamID64 in either access tier, the extension checks the public wishlist, account-scoped local watches and regional Store data at startup and every six hours. The disabled setting runs zero background scans, produces zero events or Inbox notifications and uses zero extra LLM tokens. The page and assistant tools remain available for on-demand reads.

| Setting | Default | Effect |
| --- | --- | --- |
| `inbox_events_enabled` | Off | Turns on automatic wishlist alerts. The extension assigns the action tier, and Persona may apply its Inbox triage settings. |
| `triage_rules` | Empty | Write your own rules for sorting Steam wishlist alerts into Needs You, FYI, or Noise. Up to 4,000 characters. Leave blank to use the global Inbox rules. |
| `inbox_max_events_per_day` | 5 (1–50) | Hard cap on new events per Steam account and UTC day, shared across regions. |
| `wishlist_event_triggers` | All five | Choose `discount`, `local_low`, `release`, `demo` and `giveaway`. Target price rules and roundups have their own settings. |
| `wishlist_discount_threshold` | 50% (1–100) | Matches paid discounts at or above this percentage. The giveaway trigger handles 100%-off offers. |
| `sale_roundup_enabled` | Off | When at least three wishlist games have paid discounts, personal target hits keep individual alerts. The roundup lists up to five other offers, ranking new recorded lows first and larger discounts second. Giveaways, releases and demos have separate alerts. |

Per-game target prices are managed directly inside **Personal › Steam**: select any wishlist game to view its current Store price, locally observed low, active Store currency and Steam Store / Community links, then enter a human-readable amount (such as `99` or `19.99`) and save. Target prices are stored locally per SteamID64 in `steam-store-v1/wishlist-targets.json` (up to 200 targets per account), take precedence over any legacy `wishlist_target_prices` rules in existing configuration files, and highlight immediately on the wishlist row and detail page when met. Unreleased or unpriced games can still preset a target price using the active Store country's currency.

Saving a target on a Store page does not add the game to Steam's wishlist. A saved threshold alone does not enable monitoring. Background checks require a resolved SteamID64, enabled Inbox events and either a wishlist entry or a local watch for that account. Watches can still be checked when the wishlist is unavailable. A currency change pauses the old target. Enter and save an amount in the new currency to confirm it. Steam does not convert the saved amount.

One price alert may carry several reasons. Only a strict drop below the previous recorded minimum triggers a local-low alert. A tie can appear in an alert for another reason. Release alerts require an observed transition from upcoming to released. Demo alerts use the demo AppID supplied by the Store. Giveaways require a free-to-keep offer or a 100% discount with a zero final price. Steam distinguishes these offers from permanent free-to-play games and free weekends. [Steamworks Free to Keep](https://partner.steamgames.com/doc/marketing/discounts/freetokeep) · [Steamworks Demos](https://partner.steamgames.com/doc/store/application/demos)

In a sale window, each game and price is announced once. Steam's discount end date can distinguish successive windows. When Steam omits that date, a checked regular price ends the observed window. A roundup stays quiet during the same run of overlapping sales. Demo AppIDs and Steam release timestamps serve as version keys. Personal target hits get the first available slots under the UTC daily cap, followed by giveaways and the roundup. Qualifying offers can be picked up by a later scan when the cap resets, while one-time price or release transitions can be dropped when the cap is full.

The extension hands recent results to Persona through the memory-only `connector.inbox.collect` call. It sends `connector.changed` with scope `inbox` after new events are recorded. Rows keep stable identifiers for up to 24 hours after detection or until a known offer deadline, whichever comes first. Either tier can recover recent rows and the daily cap from atomically persisted cursors after a restart. [Persona Connector Inbox protocol](https://github.com/nwverse/persona/blob/main/docs/protocol/connector-protocol.md)

## Token settings

Under **Settings › Extensions › Steam**, these settings control what can enter assistant context or trigger triage. Turning off a feature brings its extra token use to zero. Recaps and local snapshots make no model calls. On-demand tool results use tokens when included in a conversation. [Issue #1282](https://github.com/nwverse/persona-extensions/issues/1282)

| Setting | Default | Effect |
| --- | --- | --- |
| `friends_radar_enabled` | Off | Off omits friend data and the friend tool definitions from context and stops friend requests. |
| `inbox_events_enabled` | Off | Off stops background wishlist scans, Inbox events and their token use. |
| `inbox_max_events_per_day` | 5 (1–50) | Caps events per UTC day and account. The effective cap is zero while Inbox events are off. |
| `patch_notes_summary_enabled` | Off | Allows `steam_game_news` to share up to 700 characters per update for summaries. Off uses zero excerpt tokens and returns `summary_enabled: false` with headline metadata. |
| `sale_roundup_enabled` | Off | Requires Inbox events. Off uses zero roundup tokens. Individual alerts follow the Inbox settings. |
| `memory_export_enabled` | Off | Off provides zero entries, makes zero Steam requests and adds zero tokens to context. |
| `memory_export_dimensions` | All four | Choose `playstyle`, `active_games`, `backlog_progress` and `milestones`. An empty selection stops export. |
| `memory_max_items` | 20 (1–100) | Caps profile items within a 2,048-byte text budget. |
| `discovery_tools_enabled` | On | Off hides and disables the research tools and withdraws the skill, with zero research context tokens. |
| `discovery_max_results` | 15 (1–50) | Caps tags and search candidates per call. Details batches use the lower of this setting and 10. |
| Steam game discovery contribution | Off | The optional skill's own switch follows the research gate and Hub delivery rules. |

Token settings use the documented default when a numeric limit is missing or outside its range. The Steam page shows news headlines, dates and links. The backlog tools compute counts and rankings locally on demand and bound their output. Steam collects local observations during normal reads.

## Refresh and storage

Open **My guides** or **Insights & recap** from **Today** or **Library**. Selecting a wishlist row opens its price and target details; its Store action goes straight to the Store page. **Back** returns one page at a time, keeping the previous search, filters, page and selected friend.

**Refresh** on a game, wishlist item, Store page or guide keeps that detail open. Saved guides reload from local storage, so you can see edits made in a conversation even if Steam is unavailable. Game details can still show your playtime, achievements and notes without the news feed.

Steam saves network snapshots in `steam-cache-v1` under the extension data directory. A normal view displays a matching snapshot up to seven days old immediately. Past its freshness window, one background request refreshes the snapshot. Views label stale data, and tool warnings include the snapshot's `as_of` time. The Steam page and Overview card redraw when a refresh changes data, clears a stale label shown in a view, or recovers from an error. A confirmed denial removes the affected cached data. Automatic retries wait 30 seconds after a failure. **Refresh** requests updated data in the foreground.

| Dataset | Freshness |
| --- | --- |
| Vanity resolution | 7 days |
| Store game details | 24 hours |
| Profile metadata and owned library | 8 hours |
| Personal achievement progress, official news and review summaries | 6 hours |
| Public Store highlights | 1 hour |
| Store search, wishlist and wishlist membership | 30 minutes |
| Recently played | 15 minutes |
| Player presence | 10 minutes |
| Friends Radar roster and presence | 6 hours and 2 minutes, respectively |
| Achievement schema and global rates | 8 hours and 1 hour, respectively |

**Advanced › Steam disk cache limit (MiB)** controls the combined rebuildable cache budget. It defaults to 256 MiB and accepts 32–2,048 MiB. Steam evicts the least recently used files across images and data to stay within the limit. The image cache can hold up to 8,192 files. Open **Personal › Steam › Library › Steam settings › Storage & cache** in any account mode to view total local usage, protected essential data (`backlog`, `wishlist_targets`, `inbox`, `history`, `topics`, `collections`, `guides`, `workspace`), and all seven rebuildable cache groups (`images`, `artwork_index`, `account_library`, `wishlist_prices`, `achievements_news`, `public_store`, `friends_radar`), clear only rebuildable caches in one tap with immediate refresh, or open **Settings › Extensions › Steam** via **Adjust cache limit**. The `steam_storage_stats` tool reports the same byte, file and item counts along with the configured limit. Cache groups with no files report zero usage. Local guides, annotations, price targets, watches, Inbox deduplication and observation histories live in a separate directory and survive cache eviction and clearing. [Issue #1484](https://github.com/nwverse/persona-extensions/issues/1484)

Automatic region resolution with a key has a 2.5-second budget and reuses the profile cache. A temporary failure can reuse a cached public profile location within its stale window. Wishlist prices, price history, alert deduplication and regional research caches use the selected country as part of their scope.

The HTTP client allows four active requests per Steam origin. Web API reads have an eight-second budget. Storefront requests have a five-second default, with shorter budgets for search and optional metadata. Each enrichment batch gets up to six seconds within the request's overall budget. Completed results stay available when a sibling times out. Discovery details allow up to 12 seconds for the StoreBrowse and review stages together.

The navigation and tools browse up to 20,000 library or recent entries and price up to 1,000 wishlist items in batches of 50. The wishlist keeps its full item count alongside the number of prices checked. During a partial refresh, cached names and quotes can fill missing fields for titles still on the current wishlist. The card shows a lower bound when some prices remain unchecked and a dash when none could be checked. Free-to-play titles have a localized label and unpriced titles show a price availability message.

### Local snapshots

Both tiers persist wishlist observations and event cursors in separate files under `steam-store-v1`. The Web API key tier also persists playtime observations. Price and playtime snapshots reuse data already read from Steam. The extension records new Inbox events before publishing them, and on-demand reads remain available if a snapshot write fails.

Targets and watches share `PERSONA_EXTENSION_DATA_DIR/steam-store-v1/wishlist-targets.json`. The Web API key tier saves backlog annotations in `PERSONA_EXTENSION_DATA_DIR/steam-store-v1/backlog.json`. Account records are grouped by SteamID64; pre-setup targets and watches use `public`. A local edit for a vanity name first resolves its current SteamID64. The stores use the Hub's data directory when the environment variable is absent, and fall back to in-memory storage when no directory is available. Versioned files have a 16 MiB limit and are replaced atomically.

| Store | Contents and limits |
| --- | --- |
| Price history | Fresh, checked wishlist and watch prices are scoped to the Steam account, Store country and AppID. Up to 2,000 series retain 32 sampled UTC days each, the latest quote and the first observation of the local low with its discount. A change in Store currency starts a new series. |
| Wishlist targets | Up to 200 targets or watches per SteamID64 or the local `public` Store scope (2,000 total), storing the currency, threshold in Steam minor units, update timestamp and optional watch flag. Target edits apply to local storage only and override any legacy `wishlist_target_prices` config rules. |
| Playtime | A complete library read records lifetime minutes, the two-week minutes supplied by the library, and counts of owned and unplayed games. The aggregate store keeps the latest snapshot on each UTC day for up to 400 days through the most recent observation, across up to 16 accounts. |
| Playtime recap | On-demand observations use per-AppID minutes and status for visible library games. The store keeps the first observation of each month and the latest observation overall. Retention is up to 400 days and up to 16 accounts, within the snapshot file budget. |
| Backlog | Up to 2,000 local annotations with optional status, personal 1–5 star rating, note of up to 240 characters and up to eight tags of 32 characters each. An existing entry without a rating is unrated. The same store keeps achievement pins. |
| Guides and drills | `game-topics.json` holds up to 64 saved legacy topics plus local reading state, handoffs and practice records. |
| Collections and guides | Account- and public-scoped scenario collections, layered preferences, living guides/Wikis and bound workspace references live under `steam-store-v1` and survive rebuildable cache eviction and clearing. |
| Event cursors | The store records the account, region, kind, deduplication key and sale window or version, along with the last observed sale and release states. Up to 5,000 records are retained. Cursors expire after 90 days without a matching observation. |

## Implementation boundaries

The Overview card opens the main Steam page. Settings and Market use `assets/icon.png`; navigation uses `assets/nav-icon.png` with `play` as the fallback on older Hubs.

The [Steam module](../../extensions/steam/README.md#development) keeps its UI DSL, host actions, HTTP adapters, account policy and bilingual `i18n*.go` files in the root package. `internal/cache` handles concurrent reads, refreshes, disk eviction and batch execution. It reuses directory checks from `internal/local`, which owns atomic v1 snapshots, not account or retention decisions. `internal/market` handles prices, targets, recorded lows and sale planning. It shares UTC observation rules in `internal/series` with playtime tracking. `internal/mahjong` contains the Riichi solver. `internal/workspace`, `internal/collection`, and `internal/guide` hold the workspace identity/versioning primitives, scenario collections with three-layer preferences, and spoiler-safe living guides/Wikis. None of these packages imports the root or the UI wire SDK.

## Network and credentials

The extension's network permissions are limited to `api.steampowered.com`, `store.steampowered.com`, `shared.fastly.steamstatic.com` (game artwork), and `avatars.steamstatic.com` (player avatars). The extension parses configured profile URLs locally and sends only the extracted ID or vanity name to Steam's API.

Game artwork and player avatars are served through Persona UI v6 `ui.image`. Images use internal references derived from an AppID or avatar hash. Each download uses an independent concurrency pool, a six-second timeout and a 1 MiB cap. Validated images are fresh for 30 days in the disk cache and can be served for seven further days during a background refresh. Steam sends CDN requests without credentials and refuses redirects.

Steam batches missing cover paths for visible library, recently played, and wishlist games through StoreBrowse and saves verified paths in `artwork_index.json` (up to 2,048 AppIDs). When newly resolved artwork changes a cover reference, the open Steam page redraws and requests the new reference. After an HTTP 404 on a legacy cover, the metadata lookup and alternate download share a four-second budget. Lookup uses the exact AppID and serves only matching paths on `shared.fastly.steamstatic.com`. Repeat misses wait 30 seconds.

The extension uses `X-WebAPI-Key` only for keyed HTTPS reads to `api.steampowered.com`. It reads the public wishlist, Store data and game news anonymously in both tiers. The client refuses redirects and reports fixed diagnostic messages. Backlog analysis and tonight's picks reuse the owned library and recent playtime reads. [Steamworks Web API key usage](https://partner.steamgames.com/doc/webapi_overview/auth)

| Read | Steam endpoint | Key |
| --- | --- | --- |
| Vanity resolution | `ISteamUser/ResolveVanityURL/v1` | Required |
| Player name, avatar, presence, current game and profile country | `ISteamUser/GetPlayerSummaries/v2` | Required |
| Recent playtime | `IPlayerService/GetRecentlyPlayedGames/v1` | Required |
| Owned games, lifetime playtime, last-played timestamps and shared libraries | `IPlayerService/GetOwnedGames/v1` | Required |
| Personal achievement progress and unlock times | `ISteamUserStats/GetPlayerAchievements/v1` | Required |
| Game achievement schema | `ISteamUserStats/GetSchemaForGame/v2` with public `IPlayerService/GetGameAchievements/v1` fallback | Optional |
| Global achievement percentages | `ISteamUserStats/GetGlobalAchievementPercentagesForApp/v2` | None |
| Game news by AppID | `ISteamNews/GetNewsForApp/v2` | None |
| Wishlist and prices | `IWishlistService/GetWishlist/v1` and `IStoreBrowseService/GetItems/v1` | None |
| Friends list and presence (opt-in) | `ISteamUser/GetFriendList/v1` and batched `ISteamUser/GetPlayerSummaries/v2` | Required |

`IStoreBrowseService/GetItems/v1` is the wishlist's sole source for display names, prices, release and demo signals, and artwork paths. It receives the selected Store country and language. Prices use Steam's integer hundredths and its formatted display string. The same API supplies multiplayer categories and fallback names for shared games. Inbox price observations and alerts use newly fetched quotes. [StoreBrowse message definitions](https://github.com/SteamDatabase/Protobufs/blob/master/webui/common.proto) · [Steam currency units](https://partner.steamgames.com/doc/store/pricing/currencies) · [Steamworks IPlayerService](https://partner.steamgames.com/doc/webapi/IPlayerService)

Store catalog, search and review requests use anonymous HTTPS GET. When no account is configured, the in-page public Store view uses `store.steampowered.com/api/storesearch`, `store.steampowered.com/api/featuredcategories`, and `store.steampowered.com/api/appdetails` with persistent, region- and language-scoped caches. Game research reads both review windows through `IUserReviewsService/GetAppReviews/v1` and passes explicit start and end dates for the recent window. StoreBrowse provides game details and localized category labels. The legacy `/api/appdetails` route has a 1.25-second budget for genres or missing discovery metadata. The Store tag directory and filtered search have individual budgets and cached fallback. Ownership and wishlist membership use account reads, with an IDs-only wishlist lookup. [Valve reviews API](https://partner.steamgames.com/doc/webapi/IUserReviewsService)
