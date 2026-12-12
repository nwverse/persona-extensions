package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	storeSection              = "store"
	setupGuideAction          = "setup-guide"
	storeClearSearchAction    = "store-clear-search"
	storeClearFiltersAction   = "store-clear-filters"
	storeCategoryAction       = "store-category"
	storeCategoryField        = "store_category"
	storePlatformAction       = "store-platform"
	storePlatformField        = "store_platform"
	storeTagAction            = "store-tag"
	storeTagField             = "store_tag"
	storeRegionalPricesAction = "store-regional-prices"
	storeAboutToggleAction    = "store-about-toggle"
	storeTabAction            = "store-tab"
	storeTabField             = "store_tab"
	storeTabModelKey          = "store_tab"
	storeTabOverview          = "overview"
	storeTabAbout             = "about"
	storeTabMedia             = "media"
	openStorePagePrefix       = "open-store-page-"

	storeCatSpecials    = "specials"
	storeCatTopSellers  = "top_sellers"
	storeCatComingSoon  = "coming_soon"
	storeCatNewReleases = "new_releases"
	storeCatFree        = "free"

	storePlatformAll     = "all"
	storePlatformWindows = "windows"
	storePlatformMacOS   = "macos"
	storePlatformLinux   = "linux"
	storePlatformDeck    = "steam_deck"

	storeTagAll       = "all"
	storeTagCoop      = "1685"
	storeTagRoguelike = "1716"
	storeTagRPG       = "122"
	storeTagIndie     = "492"

	storeSearchAPIPath     = "/api/storesearch"
	featuredCategoriesPath = "/api/featuredcategories"

	publicStoreTimeout    = 4 * time.Second
	publicStoreMaxBytes   = 512 << 10
	featuredHighlightsTTL = time.Hour
	storeSearchCacheTTL   = 30 * time.Minute
	publicStoreDetailTTL  = 24 * time.Hour

	featuredCategoryLimit  = 6
	storeSearchLimit       = 12
	knownStoreItemCap      = 256
	storeAboutPreviewRunes = 1200
)

func validStoreCategory(v string) bool {
	switch v {
	case storeCatSpecials, storeCatTopSellers, storeCatComingSoon, storeCatNewReleases, storeCatFree:
		return true
	default:
		return false
	}
}

func validStorePlatform(v string) bool {
	switch v {
	case storePlatformAll, storePlatformWindows, storePlatformMacOS, storePlatformLinux, storePlatformDeck:
		return true
	default:
		return false
	}
}

func validStoreTag(v string) bool {
	switch v {
	case storeTagAll, storeTagCoop, storeTagRoguelike, storeTagRPG, storeTagIndie:
		return true
	default:
		return false
	}
}

func validStoreTab(v string) bool {
	switch v {
	case storeTabOverview, storeTabAbout, storeTabMedia:
		return true
	default:
		return false
	}
}

func normalizedStoreTab(v string) string {
	if validStoreTab(v) {
		return v
	}
	return storeTabOverview
}

type publicStoreItem struct {
	AppID         uint32
	Name          string
	Price         *storePrice
	OriginalUnits uint32
	IsFree        bool
	Artwork       appArtwork
}

type publicStoreHighlights struct {
	Specials       []publicStoreItem
	TopSellers     []publicStoreItem
	ComingSoon     []publicStoreItem
	NewReleases    []publicStoreItem
	FreeHighlights []publicStoreItem
	Artwork        map[uint32]appArtwork
}

type publicStoreSearchResult struct {
	Query   string
	Total   int
	Items   []publicStoreItem
	Artwork map[uint32]appArtwork
}

type publicStoreGameDetail struct {
	CategoryIDs      []uint32 `json:"category_ids,omitempty"`
	AppID            uint32
	Name             string
	ShortDescription string
	IsFree           bool
	ComingSoon       bool
	ReleaseDate      string
	Platforms        []string
	Price            *storePrice
	OriginalUnits    uint32
	Artwork          appArtwork
}

// publicStoreService handles zero-account, zero-key public Steam Store reads.
type publicStoreService struct {
	client steamClient
	cacheEnv
	highlights     keyedCache[publicStoreHighlights]
	searches       keyedCache[publicStoreSearchResult]
	details        keyedCache[publicStoreGameDetail]
	richDetails    keyedCache[richStoreDetail]
	reviews        keyedCache[storeReviewSummary]
	regionalPrices keyedCache[storeRegionalPrice]
	images         *imageProxy

	mu         sync.Mutex
	known      map[uint32]publicStoreItem
	knownOrder []uint32
	knownEpoch uint64
}

func newPublicStoreService(client *http.Client, env cacheEnv) *publicStoreService {
	return &publicStoreService{
		client:         steamClient{http: client},
		cacheEnv:       env,
		highlights:     newKeyedCache[publicStoreHighlights](env, "store_highlights"),
		searches:       newKeyedCache[publicStoreSearchResult](env, "store_search"),
		details:        newKeyedCache[publicStoreGameDetail](env, "store_details"),
		richDetails:    newKeyedCache[richStoreDetail](env, "store_rich_details"),
		reviews:        newKeyedCache[storeReviewSummary](env, "store_rich_reviews"),
		regionalPrices: newKeyedCache[storeRegionalPrice](env, "store_regional_prices"),
		known:          make(map[uint32]publicStoreItem),
	}
}

func (s *publicStoreService) syncKnownLocked() {
	if epoch := s.disk.Generation(); epoch != s.knownEpoch {
		clear(s.known)
		s.knownOrder = nil
		s.knownEpoch = epoch
	}
}

func (s *publicStoreService) get(ctx context.Context, target string, params url.Values, out any) problem {
	ctx, cancel := context.WithTimeout(ctx, publicStoreTimeout)
	defer cancel()
	return s.client.readBoundedJSON(ctx, target, params, false, publicStoreMaxBytes, out)
}

func (s *publicStoreService) rememberItems(items []publicStoreItem, epoch uint64) {
	if s == nil || len(items) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncKnownLocked()
	if epoch != s.knownEpoch {
		return
	}
	for _, item := range items {
		if item.AppID == 0 {
			continue
		}
		if _, exists := s.known[item.AppID]; !exists {
			if len(s.knownOrder) >= knownStoreItemCap {
				evict := s.knownOrder[0]
				s.knownOrder = s.knownOrder[1:]
				delete(s.known, evict)
			}
			s.knownOrder = append(s.knownOrder, item.AppID)
		}
		s.known[item.AppID] = item
	}
}

func (s *publicStoreService) lookupKnown(appID uint32) (publicStoreItem, bool) {
	if s == nil || appID == 0 {
		return publicStoreItem{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.syncKnownLocked()
	item, ok := s.known[appID]
	return item, ok
}

func (s *publicStoreService) fetchHighlights(ctx context.Context, country, language string, refresh bool) reading[publicStoreHighlights] {
	scope := country + "/" + language
	epoch := s.disk.Generation()
	r := s.highlights.Read(ctx, scope, featuredHighlightsTTL, refresh, func(ctx context.Context) (*publicStoreHighlights, problem) {
		return s.loadFeaturedCategories(ctx, country, language)
	})
	if r.Data != nil {
		s.rememberItems(r.Data.ComingSoon, epoch)
		s.rememberItems(r.Data.NewReleases, epoch)
		s.rememberItems(r.Data.Specials, epoch)
		s.rememberItems(r.Data.TopSellers, epoch)
		s.rememberItems(r.Data.FreeHighlights, epoch)
	}
	return r
}

func (s *publicStoreService) loadFeaturedCategories(ctx context.Context, country, language string) (*publicStoreHighlights, problem) {
	type featuredItemWire struct {
		ID                uint32  `json:"id"`
		Type              int     `json:"type"`
		Name              string  `json:"name"`
		Discounted        bool    `json:"discounted"`
		DiscountPercent   int     `json:"discount_percent"`
		OriginalPrice     *uint32 `json:"original_price"`
		FinalPrice        *uint32 `json:"final_price"`
		Currency          string  `json:"currency"`
		LargeCapsuleImage string  `json:"large_capsule_image"`
		SmallCapsuleImage string  `json:"small_capsule_image"`
		HeaderImage       string  `json:"header_image"`
	}
	type featuredBucketWire struct {
		Items []featuredItemWire `json:"items"`
	}
	var reply struct {
		Specials    *featuredBucketWire `json:"specials"`
		TopSellers  *featuredBucketWire `json:"top_sellers"`
		ComingSoon  *featuredBucketWire `json:"coming_soon"`
		NewReleases *featuredBucketWire `json:"new_releases"`
	}
	params := url.Values{"cc": {country}, "l": {language}}
	if issue := s.get(ctx, storeBase+featuredCategoriesPath, params, &reply); issue != "" {
		return nil, issue
	}
	out := &publicStoreHighlights{Artwork: make(map[uint32]appArtwork)}
	freeSeen := make(map[uint32]bool, featuredCategoryLimit)
	parseBucket := func(bucket *featuredBucketWire, comingSoon, collectFree bool) []publicStoreItem {
		if bucket == nil || len(bucket.Items) == 0 {
			return nil
		}
		items := make([]publicStoreItem, 0, min(len(bucket.Items), featuredCategoryLimit))
		seen := make(map[uint32]bool, featuredCategoryLimit)
		for _, raw := range bucket.Items {
			// Steam type 0 denotes an App (1 = package, 2 = bundle).
			if raw.Type != 0 || raw.ID == 0 || seen[raw.ID] {
				continue
			}
			seen[raw.ID] = true
			item := publicStoreItem{
				AppID: raw.ID,
				Name:  s.client.text(raw.Name),
			}
			currency := normalizeCurrency(raw.Currency, country)
			if raw.FinalPrice != nil {
				discount := clampDiscount(raw.DiscountPercent)
				var orig uint32
				if raw.OriginalPrice != nil {
					orig = *raw.OriginalPrice
				}
				if discount == 0 && orig > *raw.FinalPrice && orig > 0 {
					discount = computeDiscountPercent(orig, *raw.FinalPrice)
				}
				if *raw.FinalPrice == 0 && orig == 0 && !raw.Discounted {
					// Coming Soon entries use a zero placeholder when no
					// purchase option has been published.
					item.IsFree = !comingSoon
				} else {
					item.Price = &storePrice{
						Currency:        currency,
						Final:           *raw.FinalPrice,
						FinalFormatted:  formatCurrencyAmount(currency, *raw.FinalPrice),
						DiscountPercent: discount,
					}
					if orig > *raw.FinalPrice {
						item.OriginalUnits = orig
					}
				}
			}
			free := collectFree && len(out.FreeHighlights) < featuredCategoryLimit && !freeSeen[item.AppID] &&
				(item.IsFree || item.Price != nil && item.Price.Final == 0 && item.Price.DiscountPercent == 100)
			if len(items) == featuredCategoryLimit && !free {
				continue
			}
			art := appArtwork{
				HeaderPath:  extractStoreAssetPath(raw.HeaderImage),
				CapsulePath: firstNonEmpty(extractStoreAssetPath(raw.SmallCapsuleImage), extractStoreAssetPath(raw.LargeCapsuleImage)),
			}
			if art.HeaderPath != "" || art.CapsulePath != "" {
				item.Artwork = art
				out.Artwork[raw.ID] = mergeArtwork(out.Artwork[raw.ID], art)
			}
			if len(items) < featuredCategoryLimit {
				items = append(items, item)
			}
			if free {
				out.FreeHighlights = append(out.FreeHighlights, item)
				freeSeen[item.AppID] = true
			}
			if len(items) == featuredCategoryLimit && (!collectFree || len(out.FreeHighlights) == featuredCategoryLimit) {
				break
			}
		}
		return items
	}
	out.Specials = parseBucket(reply.Specials, false, true)
	out.TopSellers = parseBucket(reply.TopSellers, false, true)
	out.ComingSoon = parseBucket(reply.ComingSoon, true, false)
	out.NewReleases = parseBucket(reply.NewReleases, false, false)
	return out, ""
}

func (s *publicStoreService) fetchSearch(ctx context.Context, query, country, language string, refresh bool) reading[publicStoreSearchResult] {
	trimmed := strings.TrimSpace(query)
	scope := country + "/" + language + "/" + strings.ToLower(trimmed)
	epoch := s.disk.Generation()
	r := s.searches.Read(ctx, scope, storeSearchCacheTTL, refresh, func(ctx context.Context) (*publicStoreSearchResult, problem) {
		return s.loadStoreSearch(ctx, trimmed, country, language)
	})
	if r.Data != nil {
		s.rememberItems(r.Data.Items, epoch)
	}
	return r
}

func (s *publicStoreService) fetchFilteredSearch(ctx context.Context, query, platform, tagID, country, language string, refresh bool) reading[publicStoreSearchResult] {
	trimmed := strings.TrimSpace(query)
	lang := storePageLanguage(language)
	scope := country + "/filter/" + lang + "/" + platform + "/" + tagID + "/" + strings.ToLower(trimmed)
	epoch := s.disk.Generation()
	r := s.searches.Read(ctx, scope, storeSearchCacheTTL, refresh, func(ctx context.Context) (*publicStoreSearchResult, problem) {
		return s.loadFilteredStoreSearch(ctx, trimmed, platform, tagID, country, lang)
	})
	if r.Data != nil {
		s.rememberItems(r.Data.Items, epoch)
	}
	return r
}

func (s *publicStoreService) loadFilteredStoreSearch(ctx context.Context, query, platform, tagID, country, language string) (*publicStoreSearchResult, problem) {
	params := url.Values{
		"query":     {""},
		"infinite":  {"1"},
		"start":     {"0"},
		"count":     {strconv.Itoa(storeSearchLimit)},
		"category1": {"998"},
		"cc":        {country},
		"l":         {language},
	}
	if query != "" {
		params.Set("term", query)
	}
	switch platform {
	case storePlatformWindows:
		params.Set("os", "win")
	case storePlatformMacOS:
		params.Set("os", "mac")
	case storePlatformLinux:
		params.Set("os", "linux")
	case storePlatformDeck:
		params.Set("deck_compatibility", "2,3")
	}
	if tagID != "" && tagID != storeTagAll {
		params.Set("tags", tagID)
	}
	var reply struct {
		Success int     `json:"success"`
		Total   *int    `json:"total_count"`
		HTML    *string `json:"results_html"`
	}
	if issue := s.get(ctx, storeBase+storeSearchPath, params, &reply); issue != "" {
		return nil, issue
	}
	if reply.Success != 1 || reply.Total == nil || *reply.Total < 0 || reply.HTML == nil {
		return nil, problemResponse
	}
	doc, err := html.Parse(strings.NewReader(*reply.HTML))
	if err != nil {
		return nil, problemResponse
	}
	currency := storeCurrency(country)
	items := make([]publicStoreItem, 0, storeSearchLimit)
	seen := make(map[uint32]bool, storeSearchLimit)
	deckFilter := platform == storePlatformDeck
	for node := range doc.Descendants() {
		if node.DataAtom != atom.A || !hasStoreClass(node, "search_result_row") {
			continue
		}
		id, err := strconv.ParseUint(storeAttr(node, "data-ds-appid"), 10, 32)
		if err != nil || id == 0 || storeAttr(node, "data-ds-itemkey") != "App_"+appIDText(uint32(id)) {
			continue
		}
		appID := uint32(id)
		if seen[appID] {
			continue
		}
		cand := parseSearchRow(node, appID, deckFilter)
		if cand.Name == "" {
			continue
		}
		if platform != storePlatformAll && !cand.supports([]string{platform}) {
			continue
		}
		seen[appID] = true
		item := publicStoreItem{AppID: appID, Name: cand.Name}
		if cand.Price != nil {
			if cand.Price.Final == 0 && cand.Price.DiscountPercent == 0 {
				item.IsFree = true
			} else {
				formatted := cand.Price.FinalFormatted
				if formatted == "" {
					formatted = formatCurrencyAmount(currency, cand.Price.Final)
				}
				item.Price = &storePrice{
					Currency:        currency,
					Final:           cand.Price.Final,
					FinalFormatted:  formatted,
					DiscountPercent: clampDiscount(cand.Price.DiscountPercent),
				}
			}
		}
		items = append(items, item)
		if len(items) >= storeSearchLimit {
			break
		}
	}
	total := *reply.Total
	if total < len(items) {
		total = len(items)
	}
	return &publicStoreSearchResult{
		Query: query,
		Total: total,
		Items: items,
	}, ""
}

func (s *publicStoreService) loadStoreSearch(ctx context.Context, query, country, language string) (*publicStoreSearchResult, problem) {
	var reply struct {
		Total int `json:"total"`
		Items []struct {
			Type      string          `json:"type"`
			Name      string          `json:"name"`
			ID        uint32          `json:"id"`
			Price     json.RawMessage `json:"price"`
			TinyImage string          `json:"tiny_image"`
		} `json:"items"`
	}
	params := url.Values{"term": {query}, "cc": {country}, "l": {language}}
	if issue := s.get(ctx, storeBase+storeSearchAPIPath, params, &reply); issue != "" {
		return nil, issue
	}
	items := make([]publicStoreItem, 0, min(len(reply.Items), storeSearchLimit))
	artwork := make(map[uint32]appArtwork)
	seen := make(map[uint32]bool, storeSearchLimit)
	for _, raw := range reply.Items {
		if raw.ID == 0 || seen[raw.ID] || (raw.Type != "" && raw.Type != "app") {
			continue
		}
		seen[raw.ID] = true
		item := publicStoreItem{
			AppID: raw.ID,
			Name:  s.client.text(raw.Name),
		}
		if price, orig, isFree := parseStoreSearchPrice(raw.Price, country, s.client); price != nil || isFree {
			item.Price = price
			item.OriginalUnits = orig
			item.IsFree = isFree
		}
		if capsule := extractStoreAssetPath(raw.TinyImage); capsule != "" {
			art := appArtwork{CapsulePath: capsule}
			item.Artwork = art
			artwork[raw.ID] = art
		}
		items = append(items, item)
		if len(items) >= storeSearchLimit {
			break
		}
	}
	total := reply.Total
	if total < len(items) {
		total = len(items)
	}
	return &publicStoreSearchResult{
		Query:   query,
		Total:   total,
		Items:   items,
		Artwork: artwork,
	}, ""
}

func parseStoreSearchPrice(raw json.RawMessage, country string, client steamClient) (*storePrice, uint32, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, 0, false
	}
	var p struct {
		Currency        string  `json:"currency"`
		Initial         *uint32 `json:"initial"`
		Final           *uint32 `json:"final"`
		DiscountPercent *int    `json:"discount_percent"`
		FinalFormatted  string  `json:"final_formatted"`
	}
	if json.Unmarshal(trimmed, &p) != nil || p.Final == nil {
		return nil, 0, false
	}
	currency := normalizeCurrency(p.Currency, country)
	var orig uint32
	if p.Initial != nil {
		orig = *p.Initial
	}
	discount := 0
	if p.DiscountPercent != nil {
		discount = clampDiscount(*p.DiscountPercent)
	} else if orig > *p.Final && orig > 0 {
		discount = computeDiscountPercent(orig, *p.Final)
	}
	if *p.Final == 0 && orig == 0 && discount == 0 {
		return nil, 0, true
	}
	formatted := client.text(p.FinalFormatted)
	if formatted == "" {
		formatted = formatCurrencyAmount(currency, *p.Final)
	}
	var origUnits uint32
	if orig > *p.Final {
		origUnits = orig
	}
	return &storePrice{
		Currency:        currency,
		Final:           *p.Final,
		FinalFormatted:  formatted,
		DiscountPercent: discount,
	}, origUnits, false
}

func (s *publicStoreService) fetchGameDetail(ctx context.Context, appID uint32, country, language string, refresh bool) reading[publicStoreGameDetail] {
	scope := country + "/" + language + "/" + appIDText(appID)
	return s.details.Read(ctx, scope, publicStoreDetailTTL, refresh, func(ctx context.Context) (*publicStoreGameDetail, problem) {
		return s.loadAppDetail(ctx, appID, country, language)
	})
}

func (s *publicStoreService) loadAppDetail(ctx context.Context, appID uint32, country, language string) (*publicStoreGameDetail, problem) {
	raw, issue := s.readAppDetails(ctx, appID, country, language, "basic,price_overview,release_date,platforms,categories")
	if issue != "" {
		return nil, issue
	}
	var data struct {
		storeBasicDetailsWire
		Categories []discoveryCategory `json:"categories"`
	}
	if json.Unmarshal(raw, &data) != nil || data.AppID != 0 && data.AppID != appID {
		return nil, problemResponse
	}
	detail := s.basicStoreDetail(appID, country, data.storeBasicDetailsWire)
	detail.CategoryIDs = storeCategoryIDs(data.Categories)
	return &detail, ""
}

func extractStoreAssetPath(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	return storeAssetPath(u.Path)
}

func storeAssetPath(path string) string {
	const marker = "store_item_assets/steam/apps/"
	idx := strings.Index(path, marker)
	if idx < 0 {
		return ""
	}
	candidate := path[idx:]
	if !validStoreAssetPath(candidate) {
		return ""
	}
	return candidate
}

func mergeArtwork(existing, next appArtwork) appArtwork {
	if existing.HeaderPath == "" {
		existing.HeaderPath = next.HeaderPath
	}
	if existing.CapsulePath == "" {
		existing.CapsulePath = next.CapsulePath
	}
	return existing
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func normalizeCurrency(code, country string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if validCurrencyCode(code) {
		return code
	}
	return storeCurrency(country)
}

func clampDiscount(pct int) int {
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

func computeDiscountPercent(original, final uint32) int {
	if original == 0 || final >= original {
		return 0
	}
	diff := uint64(original - final)
	pct := int((diff*100 + uint64(original)/2) / uint64(original))
	return clampDiscount(pct)
}

func (d *steamData) publicStoreCountry() string {
	if validCountryCode(d.config.CountryCode) {
		return d.config.CountryCode
	}
	return defaultCountry
}

func compactConnectSection(t *text, tab string) wire.Section {
	s := t.storeUI
	title, subtitle := s.connectTitle, s.connectSubtitle
	switch tab {
	case tabOverview:
		title, subtitle = t.tabs.overview, s.connectToday
	case tabLibrary:
		title, subtitle = t.tabs.library, s.connectLibrary
	case tabWishlist:
		title, subtitle = t.tabs.wishlist, t.guide.step2PublicDetail
	}
	return wire.Section{
		Title:     s.connectSection,
		Icon:      wire.NavIconShield,
		IconColor: "green",
		Footer:    t.message(problemSetup, false),
		Link:      &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}},
		Items: []wire.Component{
			{
				Type:     wire.ComponentHeader,
				Key:      "store-connect-header",
				Title:    title,
				Subtitle: subtitle,
				Badges: []wire.Badge{
					{Text: t.guide.zeroSession, Tone: wire.TonePositive},
					{Text: s.publicStoreBadge, Color: "blue"},
				},
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-open-settings",
				Title:  t.guide.openSettings,
				Action: &wire.Action{ID: openSettingsAction},
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-setup-guide",
				Title:  s.setupSteps,
				Action: &wire.Action{ID: setupGuideAction},
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-refresh",
				Title:  t.refresh,
				Action: &wire.Action{ID: "refresh"},
			},
		},
	}
}

type storeOwnership struct {
	owned               map[uint32]struct{}
	wishlist            map[uint32]struct{}
	wishlistUnavailable bool
}

func (d *steamData) storeAccount(ctx context.Context) (profile reading[player], country, targetScope string) {
	if d.setup != "" {
		return reading[player]{}, d.publicStoreCountry(), publicTargetScope
	}
	profile = d.account(ctx, profileTTL, false)
	steamID, _ := d.wishlistID(profile)
	targetScope = publicTargetScope
	if validSteamID(steamID) {
		targetScope = steamID
	}
	return profile, d.storeCountry(ctx, steamID), targetScope
}

func (d *steamData) storeOwnership(ctx context.Context, profile reading[player], language string) (own storeOwnership) {
	if d.setup != "" {
		return own
	}
	var wishes reading[wishList]
	var lib reading[gameList]
	var reads sync.WaitGroup
	reads.Go(func() {
		wishes = d.wishlist(ctx, profile, language, false)
	})
	if d.hasKey() {
		reads.Go(func() {
			lib = d.ownedGames(ctx, profile, false)
		})
	}
	reads.Wait()

	own.wishlistUnavailable = wishes.Data == nil || wishes.Stale
	if wishes.Data != nil && len(wishes.Data.Items) > 0 {
		own.wishlist = make(map[uint32]struct{}, len(wishes.Data.Items))
		for _, item := range wishes.Data.Items {
			own.wishlist[item.AppID] = struct{}{}
		}
	}
	if lib.Data != nil {
		own.owned = make(map[uint32]struct{}, len(lib.Data.Games))
		for _, g := range lib.Data.Games {
			own.owned[g.AppID] = struct{}{}
		}
	}
	return own
}

func normalizedStoreCategory(v string) string {
	if validStoreCategory(v) {
		return v
	}
	return storeCatSpecials
}

func normalizedStorePlatform(v string) string {
	if validStorePlatform(v) {
		return v
	}
	return storePlatformAll
}

func normalizedStoreTag(v string) string {
	if validStoreTag(v) {
		return v
	}
	return storeTagAll
}

func (a *app) storeTabView(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.Generation()
	profile, country, scope := d.storeAccount(ctx)
	own := d.storeOwnership(ctx, profile, t.storeLanguage)
	var targets map[uint32]WishlistTarget
	if d.stores.targets != nil {
		targets, _ = d.stores.targets.List(scope)
	}
	view := &wire.View{
		Title: "Steam",
		Search: &wire.Search{
			Placeholder: t.storeUI.searchPlaceholder,
			Value:       st.StoreQuery,
			Action:      wire.Action{ID: "search"},
		},
		State: ext.EncodeState(st),
	}

	discoverySections, refreshAfter := a.buildStoreDiscoverySections(ctx, epoch, t, st, st.StoreQuery, country, targets, own, refresh, true)
	view.Sections = discoverySections
	view.RefreshAfter = refreshAfter
	return view
}

func (a *app) publicStoreHomeView(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.Generation()
	country := d.publicStoreCountry()
	view := &wire.View{
		Title: "Steam",
		Search: &wire.Search{
			Placeholder: t.storeUI.searchPlaceholder,
			Value:       st.Query,
			Action:      wire.Action{ID: "search"},
		},
		State: ext.EncodeState(st),
	}

	var targets map[uint32]WishlistTarget
	if d.stores.targets != nil {
		targets, _ = d.stores.targets.List(publicTargetScope)
	}
	var own storeOwnership

	sections := []wire.Section{compactConnectSection(t, tabStore)}
	discoverySections, refreshAfter := a.buildStoreDiscoverySections(ctx, epoch, t, st, st.Query, country, targets, own, refresh, false)
	view.Sections = append(sections, discoverySections...)
	view.RefreshAfter = refreshAfter
	return view
}

func storeCategorySegmented(t *text, active string) wire.Component {
	s := t.storeUI
	return wire.Component{
		Type:   wire.ComponentSegmented,
		Key:    "store-category",
		Name:   storeCategoryField,
		Value:  active,
		Action: &wire.Action{ID: storeCategoryAction},
		Choices: []wire.Choice{
			{Value: storeCatSpecials, Title: s.catSpecials},
			{Value: storeCatTopSellers, Title: s.catTopSellers},
			{Value: storeCatComingSoon, Title: s.catComingSoon},
			{Value: storeCatNewReleases, Title: s.catNewReleases},
			{Value: storeCatFree, Title: s.catFree},
		},
	}
}

func storePlatformSegmented(t *text, active string) wire.Component {
	s := t.storeUI
	return wire.Component{
		Type:   wire.ComponentSegmented,
		Key:    "store-platform",
		Name:   storePlatformField,
		Value:  active,
		Action: &wire.Action{ID: storePlatformAction},
		Choices: []wire.Choice{
			{Value: storePlatformAll, Title: s.platformAll},
			{Value: storePlatformWindows, Title: "Windows"},
			{Value: storePlatformMacOS, Title: "macOS"},
			{Value: storePlatformLinux, Title: "Linux"},
			{Value: storePlatformDeck, Title: s.platformDeck},
		},
	}
}

func storeTagSegmented(t *text, active string) wire.Component {
	s := t.storeUI
	return wire.Component{
		Type:   wire.ComponentSegmented,
		Key:    "store-tag",
		Name:   storeTagField,
		Value:  active,
		Action: &wire.Action{ID: storeTagAction},
		Choices: []wire.Choice{
			{Value: storeTagAll, Title: s.tagAll},
			{Value: storeTagCoop, Title: s.tagCoop},
			{Value: storeTagRoguelike, Title: s.tagRoguelike},
			{Value: storeTagRPG, Title: s.tagRPG},
			{Value: storeTagIndie, Title: s.tagIndie},
		},
	}
}

func storePlatformLabel(t *text, platform string) string {
	switch platform {
	case storePlatformWindows:
		return "Windows"
	case storePlatformMacOS:
		return "macOS"
	case storePlatformLinux:
		return "Linux"
	case storePlatformDeck:
		return t.storeUI.platformDeck
	default:
		return ""
	}
}

func storeTagLabel(t *text, tagID string) string {
	switch tagID {
	case storeTagCoop:
		return t.storeUI.tagCoop
	case storeTagRoguelike:
		return t.storeUI.tagRoguelike
	case storeTagRPG:
		return t.storeUI.tagRPG
	case storeTagIndie:
		return t.storeUI.tagIndie
	default:
		return ""
	}
}

func (a *app) buildStoreDiscoverySections(
	ctx context.Context,
	epoch uint64,
	t *text,
	st pageState,
	query, country string,
	targets map[uint32]WishlistTarget,
	own storeOwnership,
	refresh, showRefreshLink bool,
) ([]wire.Section, int) {
	cat := normalizedStoreCategory(st.StoreCategory)
	platform := normalizedStorePlatform(st.StorePlatform)
	tagID := normalizedStoreTag(st.StoreTag)
	hasFilter := platform != storePlatformAll || tagID != storeTagAll

	if query != "" || hasFilter {
		var searchRes reading[publicStoreSearchResult]
		if a.publicStore != nil {
			if hasFilter {
				searchRes = a.publicStore.fetchFilteredSearch(ctx, query, platform, tagID, country, t.storeLanguage, refresh)
			} else {
				searchRes = a.publicStore.fetchSearch(ctx, query, country, t.storeLanguage, refresh)
			}
		} else {
			searchRes = reading[publicStoreSearchResult]{Issue: problemNetwork}
		}
		if searchRes.Data != nil && a.images != nil {
			if len(searchRes.Data.Artwork) > 0 {
				a.images.recordArtworkAt(searchRes.Data.Artwork, epoch)
			} else if len(searchRes.Data.Items) > 0 {
				ids := make([]uint32, 0, len(searchRes.Data.Items))
				for _, item := range searchRes.Data.Items {
					ids = append(ids, item.AppID)
				}
				a.images.prewarmArtwork(ids, epoch)
			}
		}
		return []wire.Section{storeSearchSection(t, query, platform, tagID, searchRes, targets, own)}, 0
	}

	var highlights reading[publicStoreHighlights]
	if a.publicStore != nil {
		highlights = a.publicStore.fetchHighlights(ctx, country, t.storeLanguage, refresh)
	} else {
		highlights = reading[publicStoreHighlights]{Issue: problemNetwork}
	}
	if highlights.Data != nil && a.images != nil {
		a.images.recordArtworkAt(highlights.Data.Artwork, epoch)
	}

	var sections []wire.Section
	refreshAfter := 0
	hasAnyHighlights := highlights.Data != nil &&
		(len(highlights.Data.Specials) > 0 ||
			len(highlights.Data.TopSellers) > 0 ||
			len(highlights.Data.ComingSoon) > 0 ||
			len(highlights.Data.NewReleases) > 0 ||
			len(highlights.Data.FreeHighlights) > 0)

	if hasAnyHighlights {
		title, icon, iconColor, keyPrefix, items := storeCategoryBucket(t, cat, highlights.Data)
		sec := wire.Section{
			Title:     title,
			Icon:      icon,
			IconColor: iconColor,
			Footer:    t.message(highlights.Issue, highlights.Stale),
			Items: []wire.Component{
				storeCategorySegmented(t, cat),
				storePlatformSegmented(t, platform),
				storeTagSegmented(t, tagID),
				aiComposeRow(t, t.storeUI.recommend, gameRecommendAction),
				{Type: wire.ComponentDivider, Key: "store-browse-divider"},
			},
		}
		if showRefreshLink {
			sec.Link = &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}}
		}
		if len(items) == 0 {
			sec.Items = append(sec.Items, wire.Component{
				Type:      wire.ComponentEmpty,
				Key:       "store-category-empty",
				Title:     t.storeUI.categoryEmpty,
				Icon:      wire.NavIconInfo,
				IconColor: "gray",
			})
		} else {
			comingSoon := cat == storeCatComingSoon
			for _, item := range items {
				target, hasTarget := targets[item.AppID]
				sec.Items = append(sec.Items, publicStoreRow(t, keyPrefix, item, target, hasTarget, own, comingSoon))
			}
		}
		sections = append(sections, sec)
		refreshAfter = int(featuredHighlightsTTL.Seconds())
	} else {
		fallback := wire.Section{
			Title:     t.storeUI.highlightsSection,
			Icon:      wire.NavIconStar,
			IconColor: "blue",
			Items: []wire.Component{
				aiComposeRow(t, t.storeUI.recommend, gameRecommendAction),
				{
					Type:      wire.ComponentEmpty,
					Key:       "store-highlights-empty",
					Title:     t.storeUI.highlightsEmpty,
					Detail:    t.message(highlights.Issue, highlights.Stale),
					Icon:      wire.NavIconInfo,
					IconColor: "gray",
				},
				{
					Type:   wire.ComponentButton,
					Key:    "store-highlights-retry",
					Title:  t.storeUI.retry,
					Action: &wire.Action{ID: "refresh"},
				},
			},
		}
		sections = append(sections, fallback)
	}

	if cal := steamEventsCalendarSection(t, a.clock().UTC()); cal != nil {
		sections = append(sections, *cal)
	}
	return sections, refreshAfter
}

func storeCategoryBucket(t *text, cat string, h *publicStoreHighlights) (title, icon, iconColor, keyPrefix string, items []publicStoreItem) {
	switch cat {
	case storeCatTopSellers:
		return t.storeUI.topSellersSection, wire.NavIconStar, "blue", "store-top", h.TopSellers
	case storeCatComingSoon:
		return t.storeUI.comingSoonSection, wire.NavIconClock, "indigo", "store-soon", h.ComingSoon
	case storeCatNewReleases:
		return t.storeUI.newReleasesSection, wire.NavIconBolt, "amber", "store-new", h.NewReleases
	case storeCatFree:
		return t.storeUI.freeSection, wire.NavIconHeart, "green", "store-free", h.FreeHighlights
	default:
		return t.storeUI.specialsSection, wire.NavIconTag, "green", "store-special", h.Specials
	}
}

func steamEventsCalendarSection(t *text, now time.Time) *wire.Section {
	events := upcomingSteamEvents(now, 3)
	if len(events) == 0 {
		return nil
	}
	items := make([]wire.Component, 0, len(events))
	for _, ev := range events {
		icon := wire.NavIconTag
		iconColor := "amber"
		if ev.Kind == "next_fest" {
			icon = wire.NavIconCalendar
			iconColor = "indigo"
		}
		badge := &wire.Badge{Text: formatEventUpcomingBadge(t, ev.DaysUntilStart), Color: "blue"}
		if ev.Status == "active" {
			badge = &wire.Badge{Text: formatEventActiveBadge(t, ev.DaysRemaining), Tone: wire.TonePositive}
		}
		items = append(items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-event-" + ev.ID,
			Title:     formatSteamEventTitle(t, ev.steamEvent),
			Subtitle:  fmt.Sprintf("%s – %s (UTC)", ev.Start.UTC().Format(time.DateOnly), ev.End.UTC().Format(time.DateOnly)),
			Icon:      icon,
			IconColor: iconColor,
			Badge:     badge,
		})
	}
	return &wire.Section{
		Title:     t.storeUI.eventsSection,
		Icon:      wire.NavIconCalendar,
		IconColor: "amber",
		Footer:    t.storeUI.eventsFooter,
		Items:     items,
	}
}

func formatEventActiveBadge(t *text, days int) string {
	if days <= 1 {
		return t.storeUI.eventActiveOne
	}
	return fmt.Sprintf(t.storeUI.eventActiveMany, days)
}

func formatEventUpcomingBadge(t *text, days int) string {
	if days <= 1 {
		return t.storeUI.eventUpcomingOne
	}
	return fmt.Sprintf(t.storeUI.eventUpcomingMany, days)
}

func formatSteamEventTitle(t *text, ev steamEvent) string {
	parts := strings.Split(ev.ID, "-")
	year := ""
	if len(parts) > 0 && len(parts[len(parts)-1]) == 4 {
		year = parts[len(parts)-1]
	}
	if year == "" {
		year = strconv.Itoa(ev.Start.UTC().Year())
	}
	switch {
	case strings.HasPrefix(ev.ID, "spring-sale-"):
		return fmt.Sprintf(t.storeUI.eventSpringSale, year)
	case strings.HasPrefix(ev.ID, "summer-sale-"):
		return fmt.Sprintf(t.storeUI.eventSummerSale, year)
	case strings.HasPrefix(ev.ID, "autumn-sale-"):
		return fmt.Sprintf(t.storeUI.eventAutumnSale, year)
	case strings.HasPrefix(ev.ID, "winter-sale-"):
		return fmt.Sprintf(t.storeUI.eventWinterSale, year)
	case ev.Kind == "next_fest":
		if t.storeLanguage == "schinese" {
			return fmt.Sprintf(t.storeUI.eventNextFest, year, fmt.Sprintf("%d 月", int(ev.Start.UTC().Month())))
		}
		return fmt.Sprintf(t.storeUI.eventNextFest, ev.Start.UTC().Format("Jan"), year)
	default:
		return t.storeUI.eventFallbackSale
	}
}

func storeSearchSection(t *text, query, platform, tagID string, res reading[publicStoreSearchResult], targets map[uint32]WishlistTarget, own storeOwnership) wire.Section {
	hasFilter := platform != storePlatformAll || tagID != storeTagAll
	var title string
	if query != "" && !hasFilter {
		title = fmt.Sprintf(t.storeUI.searchSectionQuery, truncateRunes(query, 40))
	} else {
		var parts []string
		if query != "" {
			parts = append(parts, truncateRunes(query, 32))
		}
		if label := storePlatformLabel(t, platform); label != "" {
			parts = append(parts, label)
		}
		if label := storeTagLabel(t, tagID); label != "" {
			parts = append(parts, label)
		}
		if len(parts) == 0 {
			title = t.storeUI.searchSection
		} else {
			title = fmt.Sprintf(t.storeUI.filteredSectionTitle, strings.Join(parts, " · "))
		}
	}

	clearLabel := t.storeUI.clearSearch
	if hasFilter && query == "" {
		clearLabel = t.storeUI.resetFilters
	}
	emptyLabel := t.storeUI.noSearchResults
	if hasFilter {
		emptyLabel = t.storeUI.noFilterResults
	}

	section := wire.Section{
		Title:     title,
		Icon:      wire.NavIconList,
		IconColor: "blue",
		Footer:    t.message(res.Issue, res.Stale),
		Items: []wire.Component{
			storePlatformSegmented(t, platform),
			storeTagSegmented(t, tagID),
			aiComposeRow(t, t.storeUI.recommend, gameRecommendAction),
			{Type: wire.ComponentDivider, Key: "store-search-divider"},
		},
	}
	if res.Data == nil {
		section.Items = append(section.Items,
			wire.Component{
				Type:      wire.ComponentEmpty,
				Key:       "store-search-error",
				Title:     t.storeUI.searchUnavailable,
				Detail:    section.Footer,
				Icon:      wire.NavIconInfo,
				IconColor: "gray",
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "store-search-retry",
				Title:  t.storeUI.retry,
				Action: &wire.Action{ID: "refresh"},
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "store-search-clear",
				Title:  clearLabel,
				Action: &wire.Action{ID: storeClearSearchAction},
			},
		)
		section.Footer = ""
		return section
	}
	if len(res.Data.Items) == 0 {
		section.Items = append(section.Items,
			wire.Component{
				Type:      wire.ComponentEmpty,
				Key:       "store-search-empty",
				Title:     emptyLabel,
				Icon:      wire.NavIconInfo,
				IconColor: "gray",
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "store-search-clear",
				Title:  clearLabel,
				Action: &wire.Action{ID: storeClearSearchAction},
			},
		)
		return section
	}
	for _, item := range res.Data.Items {
		target, hasTarget := targets[item.AppID]
		section.Items = append(section.Items, publicStoreRow(t, "store-search", item, target, hasTarget, own, false))
	}
	section.Items = append(section.Items, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "store-search-clear",
		Title:  clearLabel,
		Action: &wire.Action{ID: storeClearSearchAction},
	})
	return section
}

func publicStoreRow(t *text, keyPrefix string, item publicStoreItem, target WishlistTarget, hasTarget bool, own storeOwnership, comingSoon bool) wire.Component {
	id := appIDText(item.AppID)
	row := wire.Component{
		Type:      wire.ComponentRow,
		Key:       keyPrefix + "-" + id,
		Title:     truncateRunes(t.gameName(item.AppID, item.Name), 80),
		Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(item.AppID), Aspect: wire.ThumbnailAspectWide},
		Action:    &wire.Action{ID: storeSection + "-game-" + id},
	}
	switch {
	case item.Price != nil:
		row.Value = item.Price.FinalFormatted
		if row.Value == "" {
			row.Value = formatCurrencyAmount(item.Price.Currency, item.Price.Final)
		}
		if item.Price.DiscountPercent > 0 {
			row.Badge = &wire.Badge{Text: fmt.Sprintf("-%d%%", item.Price.DiscountPercent), Tone: wire.TonePositive}
			if item.OriginalUnits > item.Price.Final {
				row.Subtitle = fmt.Sprintf(t.wishTarget.wasPriceDiscount, formatCurrencyAmount(item.Price.Currency, item.OriginalUnits), item.Price.DiscountPercent)
			}
		}
	case item.IsFree:
		row.Value = t.freeToPlay
		row.Badge = &wire.Badge{Text: t.freeBadge, Tone: wire.TonePositive}
	case comingSoon:
		row.Badge = &wire.Badge{Text: t.wishTarget.comingSoon, Color: "indigo"}
	}

	targetMet := false
	if hasTarget && target.MaxUnits > 0 {
		targetHint := t.targetHint(target, item.Price)
		if target.metBy(item.Price) {
			targetMet = true
			row.Badge = &wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive}
			if item.Price != nil && item.Price.DiscountPercent > 0 {
				row.Subtitle = fmt.Sprintf(t.discount, item.Price.DiscountPercent) + " · " + targetHint
			} else {
				row.Subtitle = targetHint
			}
		} else if row.Subtitle == "" {
			row.Subtitle = targetHint
		} else {
			row.Subtitle += " · " + targetHint
		}
	}

	if _, isOwned := own.owned[item.AppID]; isOwned {
		if item.Price != nil && item.Price.DiscountPercent > 0 && row.Subtitle == "" {
			row.Subtitle = fmt.Sprintf(t.discount, item.Price.DiscountPercent)
		}
		row.Badge = &wire.Badge{Text: t.storeUI.inLibraryBadge, Color: "blue"}
	} else if _, isWish := own.wishlist[item.AppID]; isWish {
		if targetMet {
			row.Subtitle = t.storeUI.onWishlistBadge + " · " + row.Subtitle
		} else {
			if item.Price != nil && item.Price.DiscountPercent > 0 && row.Subtitle == "" {
				row.Subtitle = fmt.Sprintf(t.discount, item.Price.DiscountPercent)
			}
			row.Badge = &wire.Badge{Text: t.storeUI.onWishlistBadge, Color: "indigo"}
		}
	}
	return row
}

func (a *app) publicStoreGameDetailView(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	reqMeta := uiReqMetaFrom(ctx)
	epoch := d.cache.disk.Generation()
	profile, country, targetScope := d.storeAccount(ctx)
	if d.setup == "" && validSteamID(targetScope) {
		st.TargetAccount = targetScope
	}
	id := appIDText(st.AppID)

	var own storeOwnership
	var reads sync.WaitGroup
	reads.Go(func() {
		supplement, cancel := context.WithTimeout(ctx, detailSupplementBudget)
		defer cancel()
		own = d.storeOwnership(supplement, profile, t.storeLanguage)
	})

	var richDetail *richStoreDetail
	var detailIssue problem
	var detailStale bool
	var reviews *storeReviewSummary
	var reviewStale bool
	if a.publicStore != nil {
		page := a.publicStore.fetchRichStorePage(ctx, st.AppID, country, t.storeLanguage, refresh)
		richDetail, detailIssue, detailStale = page.Detail.Data, page.Detail.Issue, page.Detail.Stale
		reviews, reviewStale = page.Reviews.Data, page.Reviews.Stale
	} else {
		detailIssue = problemNetwork
	}

	// Fall back gracefully to cached search/highlight metadata when appdetails is unavailable.
	fallbackUsed := false
	if richDetail == nil && a.publicStore != nil {
		if known, ok := a.publicStore.lookupKnown(st.AppID); ok {
			if known.Price != nil && known.Price.Currency != storeCurrency(country) {
				known.Price, known.OriginalUnits = nil, 0
			}
			richDetail = &richStoreDetail{
				publicStoreGameDetail: publicStoreGameDetail{
					AppID:         known.AppID,
					Name:          known.Name,
					IsFree:        known.IsFree,
					Price:         known.Price,
					OriginalUnits: known.OriginalUnits,
					Artwork:       known.Artwork,
				},
			}
			fallbackUsed = true
		}
	}
	if richDetail == nil {
		richDetail = &richStoreDetail{
			publicStoreGameDetail: publicStoreGameDetail{AppID: st.AppID},
		}
		fallbackUsed = true
	}

	detail := &richDetail.publicStoreGameDetail
	if a.images != nil && richDetail.Artwork != (appArtwork{}) {
		a.images.recordArtworkAt(map[uint32]appArtwork{st.AppID: richDetail.Artwork}, epoch)
	}

	title := t.gameName(st.AppID, detail.Name)
	var overviewFooter string
	if fallbackUsed && detailIssue != "" {
		overviewFooter = joinText(t.storeUI.detailFallbackNote, t.message(detailIssue, detailStale))
	} else {
		overviewFooter = t.message(detailIssue, detailStale)
		if overviewFooter == "" && reviewStale {
			overviewFooter = t.stale
		}
	}

	var target WishlistTarget
	var hasTarget bool
	var targetErr error
	if d.stores.targets != nil {
		target, hasTarget, targetErr = d.stores.targets.Get(targetScope, st.AppID)
		hasTarget = hasTarget && target.MaxUnits > 0
	}

	// Assemble shared GameSummary + OfferEvaluation so ownership, target-met,
	// currency mismatch, and monitoring semantics have one source of truth.
	reads.Wait()
	_, isOwned := own.owned[st.AppID]
	_, onWishlist := own.wishlist[st.AppID]
	var ownedBool, wishBool *bool
	if d.setup == "" {
		if own.owned != nil {
			ownedBool = new(isOwned)
		}
		if !own.wishlistUnavailable {
			wishBool = new(onWishlist)
		}
	}
	var savedTopic *GameTopic
	if d.stores.topics != nil {
		savedTopic, _ = d.stores.topics.Get(st.AppID, "")
	}
	summary := GameSummary{
		AppID:      st.AppID,
		Name:       title,
		Owned:      ownedBool,
		InWishlist: wishBool,
	}
	if savedTopic != nil {
		summary.Topic = new(savedTopic.summary())
	}
	var targetPtr *WishlistTarget
	if hasTarget {
		targetPtr = &target
	}
	var hist PriceHistory
	if d.setup == "" && validSteamID(targetScope) && d.stores.prices != nil {
		if histories, err := d.stores.prices.Histories(targetScope, country, st.AppID); err == nil {
			hist = histories[st.AppID]
		}
	}
	offer := summary.evaluateOffer(detail.Price, targetPtr, hist, a.clock().UTC(), country, d.setup == "" && d.config.AllowsInboxEvents())
	currency := offer.Currency
	st.TargetCurrency = currency

	stats := buildStoreOverviewStats(t, richDetail, reviews, country, currency, offer.TargetMet)

	// Build concise header badges (direct "-XX%", ownership, target status).
	badges := make([]wire.Badge, 0, 3)
	if detail.Price != nil && detail.Price.DiscountPercent > 0 {
		badges = append(badges, wire.Badge{Text: fmt.Sprintf("-%d%%", detail.Price.DiscountPercent), Tone: wire.TonePositive})
	} else if detail.IsFree {
		badges = append(badges, wire.Badge{Text: t.freeBadge, Tone: wire.TonePositive})
	} else if detail.ComingSoon {
		badges = append(badges, wire.Badge{Text: t.wishTarget.comingSoon, Color: "indigo"})
	}
	if isOwned {
		badges = append(badges, wire.Badge{Text: t.storeUI.inLibraryBadge, Color: "blue"})
	} else if onWishlist {
		badges = append(badges, wire.Badge{Text: t.storeUI.onWishlistBadge, Color: "indigo"})
	}
	if len(badges) < 3 {
		if offer.TargetMet {
			badges = append(badges, wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive})
		} else if offer.CurrencyMismatch {
			badges = append(badges, wire.Badge{Text: t.wishTarget.reconfirmBadge, Tone: wire.ToneCaution})
		}
	}

	headerFacts := []wire.Fact{
		{Icon: wire.NavIconMoney, Label: t.wishTarget.currentPrice, Value: stats[0].Value},
	}
	if reviews != nil && reviews.TotalReviews > 0 {
		headerFacts = append(headerFacts, wire.Fact{
			Icon:  wire.NavIconStar,
			Label: t.storeUI.reviewsLabel,
			Value: formatReviewPercent(reviews.PositivePercent) + " · " + formatReviewCount(t, reviews.TotalReviews),
		})
	}
	if richDetail.SteamDeck != "" && richDetail.SteamDeck != "unknown" {
		deckText, _ := storeDeckDisplay(t, richDetail.SteamDeck)
		headerFacts = append(headerFacts, wire.Fact{
			Icon:  wire.NavIconCheck,
			Label: t.storeUI.deckLabel,
			Value: deckText,
		})
	}
	headerFacts = append(headerFacts, wire.Fact{
		Icon:  wire.NavIconTag,
		Label: t.wishTarget.regionCurrency,
		Value: country + " · " + currency,
	})

	var headerExtras []wire.Component
	if offer.TargetMet && offer.Target != nil {
		headerExtras = append(headerExtras, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-target-met-" + id,
			Title:     t.wishTarget.metBannerTitle,
			Subtitle:  fmt.Sprintf(t.wishTarget.metBannerDetail, formatCurrencyAmount(offer.Target.Currency, offer.Target.MaxUnits)),
			Icon:      wire.NavIconBell,
			IconColor: "green",
			Badge:     &wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive},
		})
	} else if offer.CurrencyMismatch && offer.Target != nil {
		headerExtras = append(headerExtras, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-currency-mismatch-" + id,
			Title:     fmt.Sprintf(t.wishTarget.reconfirmBtn, currency),
			Subtitle:  fmt.Sprintf(t.wishHistory.currencyMismatch, offer.Target.Currency, currency),
			Icon:      wire.NavIconWarning,
			IconColor: "amber",
			Badge:     &wire.Badge{Text: t.wishTarget.reconfirmBadge, Tone: wire.ToneCaution},
			Action:    &wire.Action{ID: wishlistTargetEditToggleAction},
		})
	}

	// Build Overview tab sections (lean first screen: price, reviews, regional prices trigger/table, collapsed target alert).
	summaryItems := []wire.Component{
		{Type: wire.ComponentStatGrid, Key: "store-stats-" + id, Stats: stats},
	}
	if reviews != nil && reviews.TotalReviews > 0 {
		label := reviews.ScoreDesc
		if label == "" {
			label = t.storeUI.reviewsLabel
		}
		summaryItems = append(summaryItems, wire.Component{
			Type:   wire.ComponentProgress,
			Key:    "store-reviews-bar-" + id,
			Label:  label,
			Ratio:  pluginkit.Ratio(reviews.PositivePercent / 100.0),
			Detail: fmt.Sprintf(t.storeUI.reviewsPosNegFmt, formatGroupedUint(uint64(reviews.TotalPositive)), formatGroupedUint(uint64(reviews.TotalNegative))),
		})
	}
	if !st.StoreRegions {
		summaryItems = append(summaryItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "store-regional-prices-open",
			Title:  t.storeUI.compareRegionsBtn,
			Action: &wire.Action{ID: storeRegionalPricesAction},
		})
	}

	overviewSecs := []wire.Section{{
		Key:   "store-summary",
		Title: t.storeUI.tabOverview,
		Icon:  wire.NavIconChart,
		Items: summaryItems,
	}}
	if st.StoreRegions && a.publicStore != nil {
		quotes := a.publicStore.fetchRegionalPrices(ctx, st.AppID, t.storeLanguage, nil, refresh)
		overviewSecs = append(overviewSecs, storeRegionalPricesSection(t, id, quotes, reqMeta.supportsLocalVisible()))
	}

	defaultTargetDesc := t.storeUI.targetDesc
	if d.setup == "" {
		defaultTargetDesc = t.storeUI.accountTargetDesc
	}
	if target.Watched {
		defaultTargetDesc = t.wishTarget.watchOnly
	}
	targetSection := d.offerTargetSection(
		t,
		"store-target",
		offer,
		hasTarget,
		true,
		hasTarget,
		onWishlist || target.Watched,
		own.wishlistUnavailable && !target.Watched,
		targetErr,
		st.EditTarget,
		defaultTargetDesc,
		t.storeUI.confirmClearTarget,
	)
	if !onWishlist && !isOwned && targetErr == nil && (validSteamID(targetScope) || d.setup == problemSetup) {
		switch {
		case target.Watched:
			targetSection.Items = append(targetSection.Items, button(t.wishTarget.watchRemove, watchRemoveAction))
		case st.EditTarget:
			save := button(t.wishTarget.watchSave, watchSaveAction)
			save.Action.Submit = true
			targetSection.Items = append(targetSection.Items, save)
		default:
			targetSection.Items = append(targetSection.Items, button(t.wishTarget.watchAdd, watchAddAction))
		}
	}
	overviewSecs = append(overviewSecs, targetSection)

	// Build About & Specs tab sections (offloaded from the first screen so long descriptions don't flood the viewport).
	var aboutSecs []wire.Section
	if about := storeAboutSection(t, id, richDetail.AboutTheGame, st.StoreAboutFull); about != nil {
		aboutSecs = append(aboutSecs, *about)
	}
	if specs := storeSpecsSection(t, id, richDetail); specs != nil {
		aboutSecs = append(aboutSecs, *specs)
	}
	if reqs := storePCRequirementsSection(t, id, richDetail.PCRequirements); reqs != nil {
		aboutSecs = append(aboutSecs, *reqs)
	}

	// Build Screenshots tab section (Carousel kept off initial Overview to control first-screen density).
	var mediaSecs []wire.Section
	if gallery := storeScreenshotsSection(t, st.AppID, richDetail.Artwork); gallery != nil {
		mediaSecs = append(mediaSecs, *gallery)
	}

	hasAboutTab := len(aboutSecs) > 0
	hasMediaTab := len(mediaSecs) > 0

	// Normalize active tab against available tabs so we never select an empty tab.
	activeTab := normalizedStoreTab(st.StoreTab)
	if activeTab == storeTabAbout && !hasAboutTab {
		activeTab = storeTabOverview
	}
	if activeTab == storeTabMedia && !hasMediaTab {
		activeTab = storeTabOverview
	}
	st.StoreTab = activeTab

	// Side pane (desktop split left column / mobile bottom info): compact cover + ownership + publisher/dev/platforms/languages + links.
	var sideFacts []wire.Component
	if isOwned {
		sideFacts = append(sideFacts, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-owned-" + id,
			Title:     t.storeUI.inLibraryBadge,
			Subtitle:  t.storeUI.ownershipOwnedNote,
			Icon:      wire.NavIconCheck,
			IconColor: "blue",
		})
	} else if onWishlist {
		sideFacts = append(sideFacts, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-wishlisted-" + id,
			Title:     t.storeUI.onWishlistBadge,
			Subtitle:  t.storeUI.ownershipWishlistNote,
			Icon:      wire.NavIconStar,
			IconColor: "indigo",
		})
	}
	sideFacts = append(sideFacts, buildStoreSideFacts(t, id, richDetail)...)
	topicTitle := t.topics.openGameHubBtn
	topicSub := ""
	if summary.Topic != nil {
		topicTitle = t.topics.openTopicBtn
		topicSub = fmt.Sprintf(t.topics.countsFmt, summary.Topic.Sections, summary.Topic.Tables, summary.Topic.Drills)
	} else if st.AppID == mahjongSoulAppID {
		topicTitle = t.topics.openMahjongHubBtn
	}
	sideLinks := []wire.Component{
		detailActionRow(openTopicPrefix+id, topicTitle, topicSub, wire.NavIconDoc, "blue", openTopicPrefix+id),
		{Type: wire.ComponentLink, Key: "store-link-" + id, Title: t.wishTarget.viewInStore, URL: storeLink(st.AppID)},
		{Type: wire.ComponentLink, Key: "store-community-" + id, Title: t.communityHub, URL: communityLink(st.AppID)},
	}
	sideSpec := gameDetailSideSpec{
		Key:      "store-side-info",
		Title:    t.storeUI.metadataSection,
		Icon:     wire.NavIconInfo,
		AppID:    st.AppID,
		CoverKey: "store-hero-" + id,
		CoverAlt: title,
		Facts:    sideFacts,
		Links:    sideLinks,
	}

	var mainSections []wire.Section
	var model *wire.DataModel
	if hasAboutTab || hasMediaTab {
		useLocalTabs := false
		if reqMeta.supportsLocalVisible() {
			visOverview := withSectionVisible(overviewSecs, modelEqExpr(storeTabModelKey, storeTabOverview))
			visAbout := withSectionVisible(aboutSecs, modelEqExpr(storeTabModelKey, storeTabAbout))
			visMedia := withSectionVisible(mediaSecs, modelEqExpr(storeTabModelKey, storeTabMedia))
			totalItems := len(headerExtras) + 2 + len(sideFacts) + len(sideLinks) +
				countWireSectionItems(visOverview) +
				countWireSectionItems(visAbout) +
				countWireSectionItems(visMedia)
			if totalItems <= v15LocalMultiTabItemBudget {
				useLocalTabs = true
				opts := []wire.ControlBarOption{pillOption(t.storeUI.tabOverview, storeTabOverview)}
				if hasAboutTab {
					opts = append(opts, pillOption(t.storeUI.tabAbout, storeTabAbout))
				}
				if hasMediaTab {
					opts = append(opts, pillOption(t.storeUI.tabMedia, storeTabMedia))
				}
				headerExtras = append(headerExtras, pillsControlBar("store-detail-tab", storeTabModelKey, "", opts))
				mainSections = append(mainSections, visOverview...)
				mainSections = append(mainSections, visAbout...)
				mainSections = append(mainSections, visMedia...)
				model = stringDataModel(map[string]string{storeTabModelKey: activeTab})
			}
		}
		if !useLocalTabs {
			choices := []wire.Choice{{Value: storeTabOverview, Title: t.storeUI.tabOverview}}
			if hasAboutTab {
				choices = append(choices, wire.Choice{Value: storeTabAbout, Title: t.storeUI.tabAbout})
			}
			if hasMediaTab {
				choices = append(choices, wire.Choice{Value: storeTabMedia, Title: t.storeUI.tabMedia})
			}
			headerExtras = append(headerExtras, wire.Component{
				Type:    wire.ComponentSegmented,
				Key:     "store-detail-tab",
				Name:    storeTabField,
				Value:   activeTab,
				Action:  &wire.Action{ID: storeTabAction},
				Choices: choices,
			})
			switch activeTab {
			case storeTabAbout:
				mainSections = append(mainSections, aboutSecs...)
			case storeTabMedia:
				mainSections = append(mainSections, mediaSecs...)
			default:
				mainSections = append(mainSections, overviewSecs...)
			}
		}
	} else {
		mainSections = overviewSecs
	}

	subtitle := detail.ShortDescription
	if subtitle == "" {
		if isOwned {
			subtitle = t.storeUI.ownershipOwnedNote
		} else if onWishlist {
			subtitle = t.storeUI.ownershipWishlistNote
		}
	}
	identity := gameDetailIdentity{
		AppID:        st.AppID,
		Title:        title,
		Subtitle:     subtitle,
		Badges:       badges,
		Facts:        headerFacts,
		BackTitle:    t.back,
		SectionKey:   "store-overview",
		SectionTitle: t.wishTarget.marketOverview,
		SectionIcon:  wire.NavIconTag,
		Footer:       overviewFooter,
		HeaderKey:    "store-header-" + id,
		ExtraItems:   headerExtras,
	}

	return buildGameDetailView(t, reqMeta, identity, mainSections, sideSpec, ext.EncodeState(st), model)
}

func buildStoreOverviewStats(t *text, richDetail *richStoreDetail, reviews *storeReviewSummary, country, currency string, met bool) []wire.Stat {
	detail := &richDetail.publicStoreGameDetail
	priceStat := wire.Stat{Label: t.wishTarget.currentPrice}
	switch {
	case detail.Price != nil:
		priceStat.Value = detail.Price.FinalFormatted
		if priceStat.Value == "" {
			priceStat.Value = formatCurrencyAmount(detail.Price.Currency, detail.Price.Final)
		}
		if detail.Price.DiscountPercent > 0 {
			priceStat.Tone = wire.TonePositive
			if detail.OriginalUnits > detail.Price.Final {
				priceStat.Detail = fmt.Sprintf(t.wishTarget.wasPriceDiscount, formatCurrencyAmount(detail.Price.Currency, detail.OriginalUnits), detail.Price.DiscountPercent)
			} else {
				priceStat.Detail = fmt.Sprintf(t.discount, detail.Price.DiscountPercent)
			}
		} else if met {
			priceStat.Tone = wire.TonePositive
		}
	case detail.IsFree:
		priceStat.Value = t.freeToPlay
		priceStat.Tone = wire.TonePositive
	case detail.ComingSoon:
		priceStat.Value = t.wishTarget.comingSoon
		priceStat.Detail = t.wishTarget.unreleasedHint
	default:
		priceStat.Value = t.wishTarget.unpriced
	}

	stats := []wire.Stat{priceStat}

	if reviews != nil {
		reviewStat := wire.Stat{Label: t.storeUI.reviewsLabel}
		if reviews.TotalReviews > 0 {
			reviewStat.Value = formatReviewPercent(reviews.PositivePercent)
			countLabel := formatReviewCount(t, reviews.TotalReviews)
			if reviews.ScoreDesc != "" {
				reviewStat.Detail = reviews.ScoreDesc + " · " + countLabel
			} else {
				reviewStat.Detail = countLabel
			}
			switch {
			case reviews.PositivePercent >= 70:
				reviewStat.Tone = wire.TonePositive
			case reviews.PositivePercent >= 40:
				reviewStat.Tone = wire.ToneCaution
			default:
				reviewStat.Tone = wire.ToneDanger
			}
		} else {
			reviewStat.Value = t.storeUI.noReviews
		}
		stats = append(stats, reviewStat)
	}

	if richDetail.SteamDeck != "" {
		deckText, deckTone := storeDeckDisplay(t, richDetail.SteamDeck)
		stats = append(stats, wire.Stat{
			Label: t.storeUI.deckLabel,
			Value: deckText,
			Tone:  deckTone,
		})
	}

	if detail.ReleaseDate != "" {
		stats = append(stats, wire.Stat{Label: t.storeUI.releaseDate, Value: detail.ReleaseDate})
	} else if len(detail.Platforms) > 0 {
		stats = append(stats, wire.Stat{Label: t.storeUI.platforms, Value: formatStorePlatforms(detail.Platforms)})
	}

	stats = append(stats, wire.Stat{Label: t.wishTarget.regionCurrency, Value: country + " · " + currency})
	return stats
}

func formatReviewPercent(pct float64) string {
	rounded := math.Round(pct*10) / 10
	if rounded == math.Trunc(rounded) {
		return fmt.Sprintf("%.0f%%", rounded)
	}
	return fmt.Sprintf("%.1f%%", rounded)
}

func formatReviewCount(t *text, n uint32) string {
	if n == 1 {
		return t.storeUI.reviewsCountOne
	}
	return fmt.Sprintf(t.storeUI.reviewsCountMany, formatGroupedUint(uint64(n)))
}

func formatGroupedUint(n uint64) string {
	raw := strconv.FormatUint(n, 10)
	if len(raw) <= 3 {
		return raw
	}
	var out strings.Builder
	rem := len(raw) % 3
	if rem > 0 {
		out.WriteString(raw[:rem])
	}
	for i := rem; i < len(raw); i += 3 {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(raw[i : i+3])
	}
	return out.String()
}

func storeDeckDisplay(t *text, status string) (string, string) {
	switch status {
	case "verified":
		return t.storeUI.deckVerified, wire.TonePositive
	case "playable":
		return t.storeUI.deckPlayable, wire.ToneCaution
	case "unsupported":
		return t.storeUI.deckUnsupported, wire.ToneDanger
	default:
		return t.storeUI.deckUnknown, ""
	}
}

func storeScreenshotsSection(t *text, appID uint32, art appArtwork) *wire.Section {
	var tiles []wire.Tile
	id := appIDText(appID)
	for _, path := range art.ScreenshotPaths {
		if path == "" {
			continue
		}
		ref := appScreenshotRef(appID, path)
		if ref == "" {
			continue
		}
		idx := len(tiles) + 1
		tiles = append(tiles, wire.Tile{
			Key:   fmt.Sprintf("store-ss-%s-%d", id, idx),
			Title: truncateRunes(fmt.Sprintf(t.storeUI.screenshotLabel, idx), 40),
			Image: &wire.ImageSource{Ref: ref},
		})
	}
	if len(tiles) == 0 {
		return nil
	}
	return &wire.Section{
		Key:       "store-media",
		Title:     t.storeUI.screenshotsSection,
		Icon:      wire.NavIconCamera,
		IconColor: "blue",
		Items: []wire.Component{{
			Type:  wire.ComponentCarousel,
			Key:   "store-screenshots-" + id,
			Width: wire.TileWidthWide,
			Tiles: tiles,
		}},
	}
}

// sortRegionalQuotes orders regional price readings by minor currency units
// ONLY when every priced quote shares a single currency. Quotes in different
// currencies are never compared or cross-currency sorted.
func sortRegionalQuotes(quotes []regionalPriceReading) (sorted []regionalPriceReading, sharedCurrency string, sameCurrency bool) {
	sorted = make([]regionalPriceReading, len(quotes))
	copy(sorted, quotes)

	var seenCurrency string
	mixed := false
	pricedCount := 0
	for _, q := range sorted {
		if q.Data == nil {
			continue
		}
		if q.Data.Price != nil && q.Data.Price.Currency != "" {
			pricedCount++
			if seenCurrency == "" {
				seenCurrency = q.Data.Price.Currency
			} else if seenCurrency != q.Data.Price.Currency {
				mixed = true
			}
		}
	}
	if mixed || seenCurrency == "" || pricedCount < 2 {
		return sorted, seenCurrency, false
	}
	slices.SortStableFunc(sorted, func(a, b regionalPriceReading) int {
		rank := func(q regionalPriceReading) (int, uint32) {
			if q.Data == nil {
				return 2, 0
			}
			if q.Data.IsFree {
				return 0, 0
			}
			if q.Data.Price != nil {
				return 0, q.Data.Price.Final
			}
			return 1, 0
		}
		ra, fa := rank(a)
		rb, fb := rank(b)
		if c := cmp.Compare(ra, rb); c != 0 {
			return c
		}
		return cmp.Compare(fa, fb)
	})
	return sorted, seenCurrency, true
}

func storeRegionalPricesSection(t *text, id string, quotes []regionalPriceReading, allowSortable bool) wire.Section {
	ordered, sharedCurrency, sameCurrency := sortRegionalQuotes(quotes)
	rows := make([][]string, 0, len(ordered))
	hasPartial := false
	for _, q := range ordered {
		if q.Issue != "" || q.Stale {
			hasPartial = true
		}
		regionLabel := t.storeUI.regionNames[q.Country]
		if regionLabel == "" {
			regionLabel = q.Country
		}
		finalCell, origCell, discCell := "—", "—", "—"
		if q.Data != nil {
			switch {
			case q.Data.IsFree:
				finalCell = t.freeToPlay
			case q.Data.Price != nil:
				finalCell = q.Data.Price.FinalFormatted
				if finalCell == "" {
					finalCell = formatCurrencyAmount(q.Data.Price.Currency, q.Data.Price.Final)
				}
				if q.Data.OriginalFormatted != "" {
					origCell = q.Data.OriginalFormatted
				} else if q.Data.OriginalUnits > 0 {
					origCell = formatCurrencyAmount(q.Data.Price.Currency, q.Data.OriginalUnits)
				}
				if q.Data.Price.DiscountPercent > 0 {
					discCell = fmt.Sprintf("-%d%%", q.Data.Price.DiscountPercent)
				}
			default:
				finalCell = t.wishTarget.unpriced
			}
		}
		rows = append(rows, []string{regionLabel, finalCell, origCell, discCell})
	}
	caption := t.storeUI.regionalTableCaption
	footer := t.storeUI.regionalLocalCurrencyNote
	if sameCurrency {
		footer = fmt.Sprintf(t.storeUI.regionalSortedNote, sharedCurrency)
	}
	if hasPartial {
		footer = joinText(footer, t.storeUI.regionalPartialNote)
	}
	sec := wire.Section{
		Key:       "store-regional",
		Title:     t.storeUI.regionalSection,
		Icon:      wire.NavIconMoney,
		IconColor: "green",
		Footer:    footer,
		Items: []wire.Component{
			{
				Type:     wire.ComponentTable,
				Key:      "store-regional-table-" + id,
				Caption:  caption,
				Sortable: allowSortable && sameCurrency,
				Columns: []wire.TableColumn{
					{Title: t.storeUI.colRegion, Align: wire.TableAlignStart},
					{Title: t.storeUI.colFinalPrice, Align: wire.TableAlignEnd},
					{Title: t.storeUI.colOriginalPrice, Align: wire.TableAlignEnd},
					{Title: t.storeUI.colDiscount, Align: wire.TableAlignEnd},
				},
				Rows: rows,
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-regional-prices-hide",
				Title:  t.storeUI.hideRegionsBtn,
				Action: &wire.Action{ID: storeRegionalPricesAction},
			},
		},
	}
	return sec
}

func storeAboutSection(t *text, id, about string, expanded bool) *wire.Section {
	about = strings.TrimSpace(about)
	if about == "" {
		return nil
	}
	long := utf8.RuneCountInString(about) > storeAboutPreviewRunes
	shown := about
	if long && !expanded {
		shown = truncateRunes(about, storeAboutPreviewRunes)
	}
	items := []wire.Component{safeStoreMarkdown("store-about-md-"+id, shown)}
	if long {
		btnTitle := t.storeUI.showFullAbout
		if expanded {
			btnTitle = t.storeUI.collapseAbout
		}
		items = append(items, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "store-about-toggle-" + id,
			Title:  btnTitle,
			Action: &wire.Action{ID: storeAboutToggleAction},
		})
	}
	return &wire.Section{
		Key:   "store-about",
		Title: t.storeUI.aboutSection,
		Icon:  wire.NavIconDoc,
		Items: items,
	}
}

func safeStoreMarkdown(key, md string) wire.Component {
	probe := &wire.View{
		Title: "Steam",
		Sections: []wire.Section{{
			Items: []wire.Component{{
				Type: wire.ComponentMarkdown,
				Key:  key,
				Text: md,
			}},
		}},
	}
	if wire.CheckView(probe) == nil {
		return wire.Component{
			Type: wire.ComponentMarkdown,
			Key:  key,
			Text: md,
		}
	}
	return wire.Component{
		Type:  wire.ComponentText,
		Key:   key,
		Text:  truncateRunes(md, wire.StringMost),
		Style: "secondary",
	}
}

func buildStoreSideFacts(t *text, id string, d *richStoreDetail) []wire.Component {
	var items []wire.Component
	if len(d.Developers) > 0 {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-dev-" + id,
			Title:    t.storeUI.developers,
			Subtitle: truncateRunes(strings.Join(d.Developers, ", "), 160),
			Icon:     wire.NavIconPerson,
		})
	}
	if len(d.Publishers) > 0 {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-pub-" + id,
			Title:    t.storeUI.publishers,
			Subtitle: truncateRunes(strings.Join(d.Publishers, ", "), 160),
			Icon:     wire.NavIconBank,
		})
	}
	if len(d.Platforms) > 0 {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-platforms-" + id,
			Title:    t.storeUI.platforms,
			Subtitle: formatStorePlatforms(d.Platforms),
			Icon:     wire.NavIconTv,
		})
	}
	if d.SteamDeck != "" {
		deckText, deckTone := storeDeckDisplay(t, d.SteamDeck)
		badge := &wire.Badge{Text: deckText}
		if deckTone != "" {
			badge.Tone = deckTone
		}
		items = append(items, wire.Component{
			Type:  wire.ComponentRow,
			Key:   "store-meta-deck-" + id,
			Title: t.storeUI.deckLabel,
			Badge: badge,
			Icon:  wire.NavIconCheck,
		})
	}
	if d.ReleaseDate != "" {
		items = append(items, detailMetaRow("store-meta-release-"+id, t.storeUI.releaseDate, d.ReleaseDate, wire.NavIconCalendar))
	}
	if len(d.Genres) > 0 {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-genres-" + id,
			Title:    t.storeUI.genres,
			Subtitle: truncateRunes(strings.Join(d.Genres, " · "), 160),
			Icon:     wire.NavIconTag,
		})
	}
	if d.SupportedLanguages != "" {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-langs-" + id,
			Title:    t.storeUI.languages,
			Subtitle: truncateRunes(d.SupportedLanguages, 160),
			Icon:     wire.NavIconChat,
		})
	}
	if d.DLCCount > 0 {
		dlcVal := t.storeUI.dlcCountOne
		if d.DLCCount > 1 {
			dlcVal = fmt.Sprintf(t.storeUI.dlcCountMany, d.DLCCount)
		}
		items = append(items, detailMetaRow("store-meta-dlc-"+id, t.storeUI.dlcLabel, dlcVal, wire.NavIconExtension))
	}
	return items
}

func storeSpecsSection(t *text, id string, d *richStoreDetail) *wire.Section {
	var items []wire.Component
	if features := formatStoreFeatures(t, d.Features, d.Categories); features != "" {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-features-" + id,
			Title:    t.storeUI.features,
			Subtitle: truncateRunes(features, 400),
			Icon:     wire.NavIconStar,
		})
	}
	if d.SupportedLanguages != "" && utf8.RuneCountInString(d.SupportedLanguages) > 160 {
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-meta-langs-full-" + id,
			Title:    t.storeUI.languages,
			Subtitle: truncateRunes(d.SupportedLanguages, 400),
			Icon:     wire.NavIconChat,
		})
	}
	if d.DLCCount > 0 {
		dlcVal := t.storeUI.dlcCountOne
		if d.DLCCount > 1 {
			dlcVal = fmt.Sprintf(t.storeUI.dlcCountMany, d.DLCCount)
		}
		items = append(items, wire.Component{
			Type:     wire.ComponentRow,
			Key:      "store-specs-dlc-" + id,
			Title:    t.storeUI.dlcLabel,
			Subtitle: t.storeUI.dlcHint,
			Value:    dlcVal,
			Icon:     wire.NavIconExtension,
		})
	}
	if len(items) == 0 {
		return nil
	}
	return &wire.Section{
		Key:   "store-specs",
		Title: t.storeUI.metadataSection,
		Icon:  wire.NavIconInfo,
		Items: items,
	}
}

func formatStoreFeatures(t *text, f *discoveryFeatures, categories []discoveryCategory) string {
	var labels []string
	add := func(label string) {
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if f != nil {
		if f.SinglePlayer {
			add(t.storeUI.featSinglePlayer)
		}
		if f.Multiplayer {
			add(t.storeUI.featMultiplayer)
		}
		if f.OnlineCoop {
			add(t.storeUI.featOnlineCoop)
		}
		if f.LocalCoop {
			add(t.storeUI.featLocalCoop)
		}
		if f.Coop && !f.OnlineCoop && !f.LocalCoop {
			add(t.storeUI.featCoop)
		}
		switch f.Controller {
		case "full":
			add(t.storeUI.featControllerFull)
		case "partial":
			add(t.storeUI.featControllerPartial)
		}
	}
	for _, cat := range categories {
		switch cat.ID {
		case 22:
			add(t.storeUI.featAchievements)
		case 23:
			add(t.storeUI.featCloud)
		case 30:
			add(t.storeUI.featWorkshop)
		case 29:
			add(t.storeUI.featTradingCards)
		}
	}
	if len(labels) == 0 {
		for _, cat := range categories[:min(len(categories), 6)] {
			add(cat.Name)
		}
	}
	return strings.Join(labels, " · ")
}

func storePCRequirementsSection(t *text, id string, req storePCRequirements) *wire.Section {
	minText := strings.TrimSpace(req.Minimum)
	recText := strings.TrimSpace(req.Recommended)
	if minText == "" && recText == "" {
		return nil
	}
	var items []wire.Component
	if minText != "" {
		items = append(items,
			wire.Component{Type: wire.ComponentText, Key: "store-req-min-head-" + id, Text: t.storeUI.pcReqMinimum, Style: "headline"},
			wire.Component{Type: wire.ComponentText, Key: "store-req-min-body-" + id, Text: truncateRunes(minText, 1800), Style: "secondary"},
		)
	}
	if recText != "" {
		items = append(items,
			wire.Component{Type: wire.ComponentText, Key: "store-req-rec-head-" + id, Text: t.storeUI.pcReqRecommended, Style: "headline"},
			wire.Component{Type: wire.ComponentText, Key: "store-req-rec-body-" + id, Text: truncateRunes(recText, 1800), Style: "secondary"},
		)
	}
	return &wire.Section{
		Key:   "store-pc-reqs",
		Title: t.storeUI.pcReqSection,
		Icon:  wire.NavIconSettings,
		Items: items,
	}
}

func formatStorePlatforms(platforms []string) string {
	labels := make([]string, 0, len(platforms))
	for _, p := range platforms {
		switch p {
		case "windows":
			labels = append(labels, "Windows")
		case "macos":
			labels = append(labels, "macOS")
		case "linux":
			labels = append(labels, "Linux")
		}
	}
	return strings.Join(labels, " · ")
}

func (a *app) storeTargetAction(ctx context.Context, r *ext.UIRequest, t *text, st pageState) (*wire.ActionResult, error) {
	if st.AppID == 0 || st.From != storeSection {
		return nil, invalid(t.invalidAction)
	}
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	d := a.steamData

	targetScope := publicTargetScope
	country := d.publicStoreCountry()
	if d.setup != "" && st.TargetAccount != "" {
		return nil, invalid(t.wishTarget.accountChanged)
	}
	renderBack := func() *wire.View { return a.accountPage(ctx, d, t, st, false) }
	if d.setup == "" {
		if !validSteamID(st.TargetAccount) {
			return nil, invalid(t.invalidAction)
		}
		id, issue := d.confirmedAccountID(ctx, true)
		if issue != "" {
			return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
		}
		if id != st.TargetAccount {
			return nil, invalid(t.wishTarget.accountChanged)
		}
		targetScope = id
		country = d.storeCountry(ctx, id)
	}

	if r.Action == watchAddAction || r.Action == watchRemoveAction {
		if err := d.setPriceWatch(targetScope, st.AppID, storeCurrency(country), r.Action == watchAddAction); err != nil {
			return nil, &ext.Error{Code: string(problemWishlistTargetStore), Message: t.message(problemWishlistTargetStore, false)}
		}
		st.EditTarget = false
		return &wire.ActionResult{View: renderBack()}, nil
	}
	if r.Action == wishlistTargetClearAction {
		if issue := d.clearWishlistTarget(ctx, targetScope, st.AppID); issue != "" {
			return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
		}
		st.EditTarget = false
		return &wire.ActionResult{View: renderBack(), Toast: t.wishTarget.cleared}, nil
	}

	units, ok := parsePriceUnits(r.Values[wishlistTargetPriceField])
	if !ok {
		return nil, invalid(t.wishTarget.invalidPrice)
	}

	var price *storePrice
	if a.publicStore != nil {
		page := a.publicStore.fetchRichStorePage(ctx, st.AppID, country, t.storeLanguage, false)
		if page.Detail.Data != nil {
			price = page.Detail.Data.Price
		}
	}
	currency := wishlistTargetCurrency(price, country)
	if currency != st.TargetCurrency {
		return nil, invalid(t.wishTarget.currencyChanged)
	}

	now := time.Now().UTC()
	if a.publicStore != nil && a.publicStore.now != nil {
		now = a.publicStore.now().UTC()
	}
	target := WishlistTarget{AppID: st.AppID, Currency: currency, MaxUnits: units, UpdatedAt: now, Watched: r.Action == watchSaveAction}
	if issue := d.saveWishlistTarget(ctx, targetScope, target); issue != "" {
		return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
	}
	toast := fmt.Sprintf(t.wishTarget.savedToast, formatCurrencyAmount(currency, units))
	st.EditTarget = false
	return &wire.ActionResult{View: renderBack(), Toast: toast}, nil
}
