package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	storeSection           = "store"
	setupGuideAction       = "setup-guide"
	storeClearSearchAction = "store-clear-search"

	storeSearchAPIPath     = "/api/storesearch"
	featuredCategoriesPath = "/api/featuredcategories"

	publicStoreTimeout    = 4 * time.Second
	publicStoreMaxBytes   = 512 << 10
	featuredHighlightsTTL = time.Hour
	storeSearchCacheTTL   = 30 * time.Minute
	publicStoreDetailTTL  = 24 * time.Hour

	featuredCategoryLimit = 6
	storeSearchLimit      = 12
	knownStoreItemCap     = 256
)

type publicStoreItem struct {
	AppID         uint32
	Name          string
	Price         *storePrice
	OriginalUnits uint32
	IsFree        bool
	Artwork       appArtwork
}

type publicStoreHighlights struct {
	Specials   []publicStoreItem
	TopSellers []publicStoreItem
	Artwork    map[uint32]appArtwork
}

type publicStoreSearchResult struct {
	Query   string
	Total   int
	Items   []publicStoreItem
	Artwork map[uint32]appArtwork
}

type publicStoreGameDetail struct {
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

// publicStoreService handles zero-account, zero-key public Steam Store reads
// for the unconfigured Steam page (store.steampowered.com only).
type publicStoreService struct {
	client steamClient
	cacheEnv
	highlights keyedCache[publicStoreHighlights]
	searches   keyedCache[publicStoreSearchResult]
	details    keyedCache[publicStoreGameDetail]

	mu         sync.Mutex
	known      map[uint32]publicStoreItem
	knownOrder []uint32
	knownEpoch uint64
}

func newPublicStoreService(client *http.Client, env cacheEnv) *publicStoreService {
	return &publicStoreService{
		client:     steamClient{http: client},
		cacheEnv:   env,
		highlights: newKeyedCache[publicStoreHighlights](env, "store_highlights"),
		searches:   newKeyedCache[publicStoreSearchResult](env, "store_search"),
		details:    newKeyedCache[publicStoreGameDetail](env, "store_details"),
		known:      make(map[uint32]publicStoreItem),
	}
}

func (s *publicStoreService) syncKnownLocked() {
	if epoch := s.disk.generation(); epoch != s.knownEpoch {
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
	epoch := s.disk.generation()
	r := s.highlights.read(ctx, scope, featuredHighlightsTTL, refresh, func(ctx context.Context) (*publicStoreHighlights, problem) {
		return s.loadFeaturedCategories(ctx, country, language)
	})
	if r.Data != nil {
		s.rememberItems(r.Data.Specials, epoch)
		s.rememberItems(r.Data.TopSellers, epoch)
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
		Specials   *featuredBucketWire `json:"specials"`
		TopSellers *featuredBucketWire `json:"top_sellers"`
	}
	params := url.Values{"cc": {country}, "l": {language}}
	if issue := s.get(ctx, storeBase+featuredCategoriesPath, params, &reply); issue != "" {
		return nil, issue
	}
	artwork := make(map[uint32]appArtwork)
	parseBucket := func(bucket *featuredBucketWire) []publicStoreItem {
		if bucket == nil || len(bucket.Items) == 0 {
			return nil
		}
		out := make([]publicStoreItem, 0, min(len(bucket.Items), featuredCategoryLimit))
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
					item.IsFree = true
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
			art := appArtwork{
				HeaderPath:  extractStoreAssetPath(raw.HeaderImage),
				CapsulePath: firstNonEmpty(extractStoreAssetPath(raw.SmallCapsuleImage), extractStoreAssetPath(raw.LargeCapsuleImage)),
			}
			if art.HeaderPath != "" || art.CapsulePath != "" {
				item.Artwork = art
				artwork[raw.ID] = mergeArtwork(artwork[raw.ID], art)
			}
			out = append(out, item)
			if len(out) >= featuredCategoryLimit {
				break
			}
		}
		return out
	}
	out := &publicStoreHighlights{
		Specials:   parseBucket(reply.Specials),
		TopSellers: parseBucket(reply.TopSellers),
		Artwork:    artwork,
	}
	return out, ""
}

func (s *publicStoreService) fetchSearch(ctx context.Context, query, country, language string, refresh bool) reading[publicStoreSearchResult] {
	trimmed := strings.TrimSpace(query)
	scope := country + "/" + language + "/" + strings.ToLower(trimmed)
	epoch := s.disk.generation()
	r := s.searches.read(ctx, scope, storeSearchCacheTTL, refresh, func(ctx context.Context) (*publicStoreSearchResult, problem) {
		return s.loadStoreSearch(ctx, trimmed, country, language)
	})
	if r.Data != nil {
		s.rememberItems(r.Data.Items, epoch)
	}
	return r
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
	return s.details.read(ctx, scope, publicStoreDetailTTL, refresh, func(ctx context.Context) (*publicStoreGameDetail, problem) {
		return s.loadAppDetail(ctx, appID, country, language)
	})
}

func (s *publicStoreService) loadAppDetail(ctx context.Context, appID uint32, country, language string) (*publicStoreGameDetail, problem) {
	idText := appIDText(appID)
	params := url.Values{
		"appids":  {idText},
		"cc":      {country},
		"l":       {language},
		"filters": {"basic,price_overview,release_date,platforms"},
	}
	var reply map[string]struct {
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if issue := s.get(ctx, storeBase+appDetailsPath, params, &reply); issue != "" {
		return nil, issue
	}
	entry, ok := reply[idText]
	if !ok || entry.Success == nil {
		return nil, problemResponse
	}
	if !*entry.Success {
		return nil, problemMissing
	}
	var data struct {
		AppID            uint32 `json:"steam_appid"`
		Name             string `json:"name"`
		ShortDescription string `json:"short_description"`
		HeaderImage      string `json:"header_image"`
		IsFree           bool   `json:"is_free"`
		ReleaseDate      *struct {
			ComingSoon bool   `json:"coming_soon"`
			Date       string `json:"date"`
		} `json:"release_date"`
		Platforms struct {
			Windows bool `json:"windows"`
			Mac     bool `json:"mac"`
			Linux   bool `json:"linux"`
		} `json:"platforms"`
		PriceOverview *struct {
			Currency        string  `json:"currency"`
			Initial         *uint32 `json:"initial"`
			Final           *uint32 `json:"final"`
			DiscountPercent int     `json:"discount_percent"`
			FinalFormatted  string  `json:"final_formatted"`
		} `json:"price_overview"`
	}
	if json.Unmarshal(entry.Data, &data) != nil {
		return nil, problemResponse
	}
	detail := &publicStoreGameDetail{
		AppID:            appID,
		Name:             s.client.text(data.Name),
		ShortDescription: shortStoreDescription(data.ShortDescription),
		IsFree:           data.IsFree,
		Platforms:        storePlatforms(data.Platforms.Windows, data.Platforms.Mac, data.Platforms.Linux),
	}
	if data.ReleaseDate != nil {
		detail.ComingSoon = data.ReleaseDate.ComingSoon
		detail.ReleaseDate = cleanText(data.ReleaseDate.Date, 40)
	}
	if po := data.PriceOverview; po != nil && po.Final != nil {
		currency := normalizeCurrency(po.Currency, country)
		discount := clampDiscount(po.DiscountPercent)
		var orig uint32
		if po.Initial != nil {
			orig = *po.Initial
		}
		if discount == 0 && orig > *po.Final && orig > 0 {
			discount = computeDiscountPercent(orig, *po.Final)
		}
		formatted := s.client.text(po.FinalFormatted)
		if formatted == "" {
			formatted = formatCurrencyAmount(currency, *po.Final)
		}
		detail.Price = &storePrice{
			Currency:        currency,
			Final:           *po.Final,
			FinalFormatted:  formatted,
			DiscountPercent: discount,
		}
		if orig > *po.Final {
			detail.OriginalUnits = orig
		}
	}
	if header := extractStoreAssetPath(data.HeaderImage); header != "" {
		detail.Artwork = appArtwork{HeaderPath: header}
	}
	return detail, ""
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
	const marker = "store_item_assets/steam/apps/"
	idx := strings.Index(u.Path, marker)
	if idx < 0 {
		return ""
	}
	candidate := u.Path[idx:]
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

func (a *app) publicStorePage(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	if st.SetupGuide {
		return setupGuideView(t, ext.EncodeState(st), true)
	}
	ctx = context.WithValue(ctx, viewReadKey{}, true)
	if st.AppID != 0 && st.From == storeSection {
		return a.publicStoreGameDetailView(ctx, d, t, st, refresh)
	}
	return a.publicStoreHomeView(ctx, d, t, st, refresh)
}

func compactConnectSection(t *text) wire.Section {
	s := t.storeUI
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
				Title:    s.connectTitle,
				Subtitle: s.connectSubtitle,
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
				Key:    "store-storage",
				Title:  t.storage.title,
				Action: &wire.Action{ID: storageAction},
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
	owned    map[uint32]struct{}
	wishlist map[uint32]struct{}
}

func (a *app) loadStoreContext(ctx context.Context, d *steamData, t *text, publicOnly bool) (country, targetScope string, targets map[uint32]WishlistTarget, own storeOwnership) {
	if d.setup != "" {
		country = d.publicStoreCountry()
		targetScope = publicTargetScope
		if d.stores.targets != nil {
			targets, _ = d.stores.targets.List(publicTargetScope)
		}
		return country, targetScope, targets, own
	}

	p := d.account(ctx, profileTTL, false)
	steamID, _ := d.wishlistID(p)
	targetScope = publicTargetScope
	if validSteamID(steamID) {
		targetScope = steamID
	}

	var wishes reading[wishList]
	var wishCountry string
	var lib reading[gameList]
	var reads sync.WaitGroup
	reads.Go(func() {
		wishes, wishCountry = d.wishlistWithCountry(ctx, p, t.storeLanguage, false)
	})
	if !publicOnly && d.hasKey() {
		reads.Go(func() {
			lib = d.ownedGames(ctx, p, false)
		})
	}
	reads.Wait()

	country = wishCountry
	if !validCountryCode(country) {
		country = d.storeCountry(ctx, steamID)
	}
	if !validCountryCode(country) {
		country = d.publicStoreCountry()
	}

	if wishes.Data != nil && len(wishes.Data.Items) > 0 {
		own.wishlist = make(map[uint32]struct{}, len(wishes.Data.Items))
		for _, item := range wishes.Data.Items {
			own.wishlist[item.AppID] = struct{}{}
		}
	}
	if lib.Data != nil && len(lib.Data.Games) > 0 {
		own.owned = make(map[uint32]struct{}, len(lib.Data.Games))
		for _, g := range lib.Data.Games {
			own.owned[g.AppID] = struct{}{}
		}
	}
	if d.stores.targets != nil {
		targets, _ = d.stores.targets.List(targetScope)
	}
	return country, targetScope, targets, own
}

func (a *app) storeTabView(ctx context.Context, d *steamData, t *text, st pageState, refresh, publicOnly bool) *wire.View {
	epoch := d.cache.disk.generation()
	country, _, targets, own := a.loadStoreContext(ctx, d, t, publicOnly)
	view := &wire.View{
		Title: "Steam",
		Search: &wire.Search{
			Placeholder: t.storeUI.searchPlaceholder,
			Value:       st.StoreQuery,
			Action:      wire.Action{ID: "search"},
		},
		State: ext.EncodeState(st),
	}

	sections := []wire.Section{workspaceNavSection(t, tabStore, publicOnly)}
	if st.StoreQuery != "" {
		var searchRes reading[publicStoreSearchResult]
		if a.publicStore != nil {
			searchRes = a.publicStore.fetchSearch(ctx, st.StoreQuery, country, t.storeLanguage, refresh)
		} else {
			searchRes = reading[publicStoreSearchResult]{Issue: problemNetwork}
		}
		if searchRes.Data != nil && a.images != nil {
			a.images.recordArtworkAt(searchRes.Data.Artwork, epoch)
		}
		sections = append(sections, storeSearchSection(t, st.StoreQuery, searchRes, targets, own))
		view.Sections = sections
		return view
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
	if highlights.Data != nil && (len(highlights.Data.Specials) > 0 || len(highlights.Data.TopSellers) > 0) {
		staleNote := t.message(highlights.Issue, highlights.Stale)
		if len(highlights.Data.Specials) > 0 {
			sec := storeItemsSection(t, t.storeUI.specialsSection, wire.NavIconTag, "green", "store-special", highlights.Data.Specials, targets, own)
			sec.Link = &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}}
			if staleNote != "" && len(highlights.Data.TopSellers) == 0 {
				sec.Footer = staleNote
			}
			sections = append(sections, sec)
		}
		if len(highlights.Data.TopSellers) > 0 {
			sec := storeItemsSection(t, t.storeUI.topSellersSection, wire.NavIconStar, "blue", "store-top", highlights.Data.TopSellers, targets, own)
			if len(highlights.Data.Specials) == 0 {
				sec.Link = &wire.SectionLink{Title: t.refresh, Action: wire.Action{ID: "refresh"}}
			}
			if staleNote != "" {
				sec.Footer = staleNote
			}
			sections = append(sections, sec)
		}
		view.RefreshAfter = int(featuredHighlightsTTL.Seconds())
	} else {
		fallback := wire.Section{
			Title:     t.storeUI.highlightsSection,
			Icon:      wire.NavIconStar,
			IconColor: "blue",
			Items: []wire.Component{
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
	view.Sections = sections
	return view
}

func (a *app) publicStoreHomeView(ctx context.Context, d *steamData, t *text, st pageState, refresh bool) *wire.View {
	epoch := d.cache.disk.generation()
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

	sections := []wire.Section{compactConnectSection(t)}

	if st.Query != "" {
		var searchRes reading[publicStoreSearchResult]
		if a.publicStore != nil {
			searchRes = a.publicStore.fetchSearch(ctx, st.Query, country, t.storeLanguage, refresh)
		} else {
			searchRes = reading[publicStoreSearchResult]{Issue: problemNetwork}
		}
		if searchRes.Data != nil && a.images != nil {
			a.images.recordArtworkAt(searchRes.Data.Artwork, epoch)
		}
		sections = append(sections, storeSearchSection(t, st.Query, searchRes, targets, own))
		view.Sections = sections
		return view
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
	if highlights.Data != nil && (len(highlights.Data.Specials) > 0 || len(highlights.Data.TopSellers) > 0) {
		staleNote := t.message(highlights.Issue, highlights.Stale)
		if len(highlights.Data.Specials) > 0 {
			sec := storeItemsSection(t, t.storeUI.specialsSection, wire.NavIconTag, "green", "store-special", highlights.Data.Specials, targets, own)
			if staleNote != "" && len(highlights.Data.TopSellers) == 0 {
				sec.Footer = staleNote
			}
			sections = append(sections, sec)
		}
		if len(highlights.Data.TopSellers) > 0 {
			sec := storeItemsSection(t, t.storeUI.topSellersSection, wire.NavIconStar, "blue", "store-top", highlights.Data.TopSellers, targets, own)
			if staleNote != "" {
				sec.Footer = staleNote
			}
			sections = append(sections, sec)
		}
		view.RefreshAfter = int(featuredHighlightsTTL.Seconds())
	} else {
		fallback := wire.Section{
			Title:     t.storeUI.highlightsSection,
			Icon:      wire.NavIconStar,
			IconColor: "blue",
			Items: []wire.Component{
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
	view.Sections = sections
	return view
}

func storeSearchSection(t *text, query string, res reading[publicStoreSearchResult], targets map[uint32]WishlistTarget, own storeOwnership) wire.Section {
	title := fmt.Sprintf(t.storeUI.searchSectionQuery, truncateRunes(query, 40))
	section := wire.Section{
		Title:     title,
		Icon:      wire.NavIconList,
		IconColor: "blue",
		Footer:    t.message(res.Issue, res.Stale),
	}
	if res.Data == nil {
		section.Items = []wire.Component{
			{
				Type:      wire.ComponentEmpty,
				Key:       "store-search-error",
				Title:     t.storeUI.searchUnavailable,
				Detail:    section.Footer,
				Icon:      wire.NavIconInfo,
				IconColor: "gray",
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-search-retry",
				Title:  t.storeUI.retry,
				Action: &wire.Action{ID: "refresh"},
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-search-clear",
				Title:  t.storeUI.clearSearch,
				Action: &wire.Action{ID: storeClearSearchAction},
			},
		}
		section.Footer = ""
		return section
	}
	if len(res.Data.Items) == 0 {
		section.Items = []wire.Component{
			{
				Type:      wire.ComponentEmpty,
				Key:       "store-search-empty",
				Title:     t.storeUI.noSearchResults,
				Icon:      wire.NavIconInfo,
				IconColor: "gray",
			},
			{
				Type:   wire.ComponentButton,
				Key:    "store-search-clear",
				Title:  t.storeUI.clearSearch,
				Action: &wire.Action{ID: storeClearSearchAction},
			},
		}
		return section
	}
	for _, item := range res.Data.Items {
		target, hasTarget := targets[item.AppID]
		section.Items = append(section.Items, publicStoreRow(t, "store-search", item, target, hasTarget, own))
	}
	section.Items = append(section.Items, wire.Component{
		Type:   wire.ComponentButton,
		Key:    "store-search-clear",
		Title:  t.storeUI.clearSearch,
		Action: &wire.Action{ID: storeClearSearchAction},
	})
	return section
}

func storeItemsSection(t *text, title, icon, iconColor, keyPrefix string, items []publicStoreItem, targets map[uint32]WishlistTarget, own storeOwnership) wire.Section {
	section := wire.Section{
		Title:     title,
		Icon:      icon,
		IconColor: iconColor,
		Items:     make([]wire.Component, 0, len(items)),
	}
	for _, item := range items {
		target, hasTarget := targets[item.AppID]
		section.Items = append(section.Items, publicStoreRow(t, keyPrefix, item, target, hasTarget, own))
	}
	return section
}

func publicStoreRow(t *text, keyPrefix string, item publicStoreItem, target WishlistTarget, hasTarget bool, own storeOwnership) wire.Component {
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
	}

	targetMet := false
	if hasTarget {
		targetHint := fmt.Sprintf(t.wishTarget.rowHint, formatCurrencyAmount(target.Currency, target.MaxUnits))
		if wishlistTargetMet(item.Price, target, true) {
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
	epoch := d.cache.disk.generation()
	publicOnly := d.setup == "" && !d.hasKey()
	country, targetScope, _, own := a.loadStoreContext(ctx, d, t, publicOnly)
	if d.setup == "" && validSteamID(targetScope) {
		st.TargetAccount = targetScope
	}
	view := &wire.View{Title: t.storeUI.detailTitle, State: ext.EncodeState(st)}
	overview := wire.Section{
		Title: t.wishTarget.marketOverview,
		Icon:  wire.NavIconStar,
		Items: []wire.Component{button(t.back, "back")},
	}

	var detail *publicStoreGameDetail
	var detailIssue problem
	var detailStale bool
	if a.publicStore != nil {
		res := a.publicStore.fetchGameDetail(ctx, st.AppID, country, t.storeLanguage, refresh)
		detail, detailIssue, detailStale = res.Data, res.Issue, res.Stale
	} else {
		detailIssue = problemNetwork
	}

	// Fall back gracefully to cached search/highlight metadata when appdetails is unavailable.
	fallbackUsed := false
	if detail == nil && a.publicStore != nil {
		if known, ok := a.publicStore.lookupKnown(st.AppID); ok {
			detail = &publicStoreGameDetail{
				AppID:         known.AppID,
				Name:          known.Name,
				IsFree:        known.IsFree,
				Price:         known.Price,
				OriginalUnits: known.OriginalUnits,
				Artwork:       known.Artwork,
			}
			fallbackUsed = true
		}
	}
	if detail == nil {
		detail = &publicStoreGameDetail{AppID: st.AppID}
		fallbackUsed = true
	}

	if a.images != nil && (detail.Artwork.HeaderPath != "" || detail.Artwork.CapsulePath != "") {
		a.images.recordArtworkAt(map[uint32]appArtwork{st.AppID: detail.Artwork}, epoch)
	}

	view.Title = t.gameName(st.AppID, detail.Name)
	if fallbackUsed && detailIssue != "" {
		overview.Footer = joinText(t.storeUI.detailFallbackNote, t.message(detailIssue, detailStale))
	} else {
		overview.Footer = t.message(detailIssue, detailStale)
	}

	var target WishlistTarget
	var hasTarget bool
	var targetErr error
	if d.stores.targets != nil {
		target, hasTarget, targetErr = d.stores.targets.Get(targetScope, st.AppID)
	}
	var savedPtr *WishlistTarget
	if hasTarget {
		savedPtr = &target
	}
	currency := publicStoreDetailCurrency(detail, savedPtr, country)
	met := hasTarget && wishlistTargetMet(detail.Price, target, true)

	overview.Items = append(overview.Items, wire.Component{
		Type:   wire.ComponentImage,
		Key:    "store-hero-" + appIDText(st.AppID),
		Src:    &wire.ImageSource{Ref: appHeaderRef(st.AppID), Width: 460, Height: 215},
		Alt:    truncateRunes(view.Title, 200),
		Aspect: wire.ImageAspectAuto,
		Fit:    wire.ImageFitFill,
	})

	if _, isOwned := own.owned[st.AppID]; isOwned {
		overview.Items = append(overview.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-owned-" + appIDText(st.AppID),
			Title:     t.storeUI.inLibraryBadge,
			Subtitle:  t.storeUI.ownershipOwnedNote,
			Icon:      wire.NavIconCheck,
			IconColor: "blue",
			Badge:     &wire.Badge{Text: t.storeUI.inLibraryBadge, Color: "blue"},
		})
	} else if _, isWish := own.wishlist[st.AppID]; isWish {
		overview.Items = append(overview.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-wishlisted-" + appIDText(st.AppID),
			Title:     t.storeUI.onWishlistBadge,
			Subtitle:  t.storeUI.ownershipWishlistNote,
			Icon:      wire.NavIconStar,
			IconColor: "indigo",
			Badge:     &wire.Badge{Text: t.storeUI.onWishlistBadge, Color: "indigo"},
		})
	}

	if met {
		overview.Items = append(overview.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "store-target-met-" + appIDText(st.AppID),
			Title:     t.wishTarget.metBannerTitle,
			Subtitle:  fmt.Sprintf(t.wishTarget.metBannerDetail, formatCurrencyAmount(target.Currency, target.MaxUnits)),
			Icon:      wire.NavIconBell,
			IconColor: "green",
			Badge:     &wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive},
		})
	}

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

	stats := []wire.Stat{
		priceStat,
		{Label: t.wishTarget.regionCurrency, Value: country + " · " + currency},
	}
	if detail.ReleaseDate != "" {
		stats = append(stats, wire.Stat{Label: t.storeUI.releaseDate, Value: detail.ReleaseDate})
	} else if len(detail.Platforms) > 0 {
		stats = append(stats, wire.Stat{Label: t.storeUI.platforms, Value: formatStorePlatforms(detail.Platforms)})
	}

	overview.Items = append(overview.Items, wire.Component{Type: wire.ComponentStatGrid, Stats: stats})
	if detail.ShortDescription != "" {
		overview.Items = append(overview.Items, wire.Component{
			Type:  wire.ComponentText,
			Key:   "store-desc-" + appIDText(st.AppID),
			Text:  truncateRunes(detail.ShortDescription, 500),
			Style: "secondary",
		})
	}
	overview.Items = append(overview.Items,
		wire.Component{Type: wire.ComponentLink, Key: "store-link-" + appIDText(st.AppID), Title: t.wishTarget.viewInStore, URL: storeLink(st.AppID)},
		wire.Component{Type: wire.ComponentLink, Key: "store-community-" + appIDText(st.AppID), Title: t.communityHub, URL: communityLink(st.AppID)},
	)

	targetSection := wire.Section{Title: t.wishTarget.sectionTitle, Icon: wire.NavIconBell}
	if targetErr != nil {
		targetSection.Items = []wire.Component{emptyWithIcon(t.message(problemWishlistTargetStore, false), wire.NavIconWarning)}
	} else {
		prefill := ""
		if hasTarget {
			prefill = formatPriceInput(target.MaxUnits)
		}
		targetDesc := t.storeUI.targetDesc
		if d.setup == "" {
			targetDesc = t.storeUI.accountTargetDesc
		}
		targetSection.Items = append(targetSection.Items,
			wire.Component{Type: wire.ComponentText, Text: targetDesc, Style: "secondary"},
			wire.Component{
				Type:        wire.ComponentField,
				Kind:        wire.FieldKindNumber,
				Name:        wishlistTargetPriceField,
				Label:       fmt.Sprintf(t.wishTarget.priceLabel, currency),
				Value:       prefill,
				Placeholder: t.wishTarget.placeholder,
				Detail:      fmt.Sprintf(t.wishTarget.inputDetail, currency),
			},
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "store-target-save",
				Title:  t.wishTarget.save,
				Action: &wire.Action{ID: wishlistTargetSaveAction, Submit: true},
			},
		)
		if hasTarget {
			targetSection.Items = append(targetSection.Items, wire.Component{
				Type:   wire.ComponentButton,
				Key:    "store-target-clear",
				Title:  t.wishTarget.clear,
				Role:   "destructive",
				Action: &wire.Action{ID: wishlistTargetClearAction, Confirm: t.storeUI.confirmClearTarget},
			})
		}
	}

	view.Sections = []wire.Section{overview, targetSection}
	return view
}

func publicStoreDetailCurrency(detail *publicStoreGameDetail, saved *WishlistTarget, country string) string {
	if detail != nil && detail.Price != nil && validCurrencyCode(detail.Price.Currency) {
		return detail.Price.Currency
	}
	if saved != nil && validCurrencyCode(saved.Currency) {
		return saved.Currency
	}
	return storeCurrency(country)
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
	renderBack := func() *wire.View { return a.publicStorePage(ctx, d, t, st, false) }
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
		renderBack = func() *wire.View { return a.accountPage(ctx, d, t, st, false) }
	}

	if r.Action == wishlistTargetClearAction {
		if issue := d.clearWishlistTarget(ctx, targetScope, st.AppID); issue != "" {
			return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
		}
		return &wire.ActionResult{View: renderBack(), Toast: t.wishTarget.cleared}, nil
	}

	units, ok := parsePriceUnits(r.Values[wishlistTargetPriceField])
	if !ok {
		return nil, invalid(t.wishTarget.invalidPrice)
	}

	var detailPtr *publicStoreGameDetail
	if a.publicStore != nil {
		res := a.publicStore.fetchGameDetail(ctx, st.AppID, country, t.storeLanguage, false)
		detailPtr = res.Data
		if detailPtr == nil {
			if known, found := a.publicStore.lookupKnown(st.AppID); found {
				detailPtr = &publicStoreGameDetail{AppID: known.AppID, Price: known.Price}
			}
		}
	}
	var savedPtr *WishlistTarget
	if d.stores.targets != nil {
		if existing, found, err := d.stores.targets.Get(targetScope, st.AppID); err == nil && found {
			savedPtr = &existing
		}
	}
	currency := publicStoreDetailCurrency(detailPtr, savedPtr, country)

	now := time.Now().UTC()
	if a.publicStore != nil && a.publicStore.now != nil {
		now = a.publicStore.now().UTC()
	}
	target := WishlistTarget{AppID: st.AppID, Currency: currency, MaxUnits: units, UpdatedAt: now}
	if issue := d.saveWishlistTarget(ctx, targetScope, target); issue != "" {
		return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
	}
	toast := fmt.Sprintf(t.wishTarget.savedToast, formatCurrencyAmount(currency, units))
	return &wire.ActionResult{View: renderBack(), Toast: toast}, nil
}
