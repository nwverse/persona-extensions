package main

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	wishlistTargetPriceField  = "target_price"
	wishlistTargetSaveAction  = "wishlist-target-save"
	wishlistTargetClearAction = "wishlist-target-clear"
)

type wishRowSignals struct {
	giveaway bool
	low      priceLow
}

func (d *steamData) wishlistNow() time.Time {
	if d != nil && d.wishes != nil && d.wishes.now != nil {
		return d.wishes.now().UTC()
	}
	return time.Now().UTC()
}

func (d *steamData) wishlistPriceHistories(steamID, country string, items []wishItem) map[uint32]PriceHistory {
	if d == nil || d.stores.prices == nil || !validSteamID(steamID) || len(items) == 0 {
		return nil
	}
	if !validCountryCode(country) {
		country = defaultCountry
	}
	ids := make([]uint32, 0, len(items))
	for _, item := range items {
		if item.AppID != 0 {
			ids = append(ids, item.AppID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	histories, err := d.stores.prices.Histories(steamID, country, ids...)
	if err != nil {
		return nil
	}
	return histories
}

func wishlistItemSignals(item wishItem, store map[uint32]storeBrowseItem, histories map[uint32]PriceHistory, now time.Time) wishRowSignals {
	giveaway, _ := store[item.AppID].promotion(item.Price, now)
	history := histories[item.AppID]
	low := history.latestLow(item.Price, now)
	if low == tiedLow && !history.ObservedLowestImproved && item.Price.DiscountPercent == 0 {
		low = noLow
	}
	return wishRowSignals{giveaway: giveaway, low: low}
}

func (t *text) lowBadge(low priceLow) string {
	switch low {
	case newLow:
		return t.wishRadar.localLowBadge
	case tiedLow:
		return t.wishRadar.tiedLowBadge
	}
	return ""
}

func wishlistRow(t *text, item wishItem, target WishlistTarget, hasTarget bool) wire.Component {
	return wishlistRowWithSignals(t, item, target, hasTarget, wishRowSignals{})
}

func (t *text) targetHint(target WishlistTarget, price *storePrice) string {
	hint := fmt.Sprintf(t.wishTarget.rowHint, formatCurrencyAmount(target.Currency, target.MaxUnits))
	if price != nil && target.Currency != price.Currency {
		hint = joinWithDot(hint, fmt.Sprintf(t.wishHistory.currencyMismatch, target.Currency, price.Currency))
	}
	return hint
}

func (d *steamData) targetForm(t *text, target WishlistTarget, currency string, onWishlist, unavailable bool) (prefill, status string) {
	if target.Currency != currency {
		return "", joinWithDot(t.targetHint(target, nil), fmt.Sprintf(t.wishHistory.currencyMismatch, target.Currency, currency))
	}
	prefill = formatPriceInput(target.MaxUnits)
	switch {
	case d.setup != "":
		status = t.wishTarget.savedDevice
	case unavailable:
		status = t.wishTarget.unverified
	case !onWishlist:
		status = t.wishTarget.savedOnly
	case !d.config.AllowsInboxEvents():
		status = t.wishTarget.paused
	default:
		status = t.wishTarget.monitoring
	}
	return prefill, status
}

func wishlistRowWithSignals(t *text, item wishItem, target WishlistTarget, hasTarget bool, sig wishRowSignals) wire.Component {
	id := appIDText(item.AppID)
	row := wire.Component{
		Type:      wire.ComponentRow,
		Key:       "wish-" + id,
		Title:     t.gameName(item.AppID, item.Name),
		Thumbnail: &wire.Thumbnail{Ref: appCapsuleRef(item.AppID), Aspect: wire.ThumbnailAspectWide},
		Action:    &wire.Action{ID: "wish-game-" + id},
	}
	switch {
	case sig.giveaway:
		row.Value = t.inboxGiveaway
		row.Badge = &wire.Badge{Text: t.wishRadar.giveawayBadge, Tone: wire.TonePositive}
	case item.Price != nil:
		row.Value = item.Price.FinalFormatted
		if row.Value == "" {
			row.Value = formatCurrencyAmount(item.Price.Currency, item.Price.Final)
		}
		if sig.low == newLow {
			row.Badge = &wire.Badge{Text: t.lowBadge(sig.low), Tone: wire.TonePositive}
			if item.Price.DiscountPercent > 0 {
				row.Subtitle = fmt.Sprintf(t.discount, item.Price.DiscountPercent)
			}
		} else if discount := item.Price.DiscountPercent; discount > 0 {
			row.Badge = &wire.Badge{Text: fmt.Sprintf("-%d%%", discount), Tone: wire.TonePositive}
			row.Subtitle = t.lowBadge(sig.low)
		} else if sig.low == tiedLow {
			row.Badge = &wire.Badge{Text: t.lowBadge(sig.low), Tone: wire.TonePositive}
		}
	case item.IsFree:
		row.Value = t.freeToPlay
		row.Badge = &wire.Badge{Text: t.freeBadge, Tone: wire.TonePositive}
	case item.PriceChecked:
		row.Subtitle = t.noPrice
		row.Badge = &wire.Badge{Text: t.unpricedBadge}
	default:
		row.Subtitle = t.priceUnchecked
		row.Badge = &wire.Badge{Text: t.pricePendingBadge, Tone: wire.ToneCaution}
	}

	if hasTarget {
		targetHint := t.targetHint(target, item.Price)
		if target.metBy(item.Price) {
			row.Badge = &wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive}
			var parts []string
			if item.Price.DiscountPercent > 0 {
				parts = append(parts, fmt.Sprintf(t.discount, item.Price.DiscountPercent))
			}
			parts = append(parts, t.lowBadge(sig.low), targetHint)
			row.Subtitle = joinWithDot(parts...)
		} else {
			row.Subtitle = joinWithDot(row.Subtitle, targetHint)
		}
	}
	return row
}

func joinWithDot(parts ...string) string {
	out := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if out == "" {
			out = part
		} else {
			out += " · " + part
		}
	}
	return out
}

func filterWishlistItems(items []wishItem, targets map[uint32]WishlistTarget, filter string) []wishItem {
	switch filter {
	case "", wishFilterAll:
		return items
	case wishFilterDiscount:
		out := make([]wishItem, 0, len(items))
		for _, item := range items {
			if item.Price != nil && item.Price.DiscountPercent > 0 {
				out = append(out, item)
			}
		}
		return out
	case wishFilterTargetMet:
		out := make([]wishItem, 0, len(items))
		for _, item := range items {
			if target, ok := targets[item.AppID]; ok && target.metBy(item.Price) {
				out = append(out, item)
			}
		}
		return out
	case wishFilterHasTarget:
		out := make([]wishItem, 0, len(items))
		for _, item := range items {
			if _, ok := targets[item.AppID]; ok {
				out = append(out, item)
			}
		}
		return out
	default:
		return items
	}
}

func wishlistFilterEmptyMessage(t *text, filter string) string {
	switch filter {
	case wishFilterDiscount:
		return t.wishRadar.emptyDiscounted
	case wishFilterTargetMet:
		return t.wishRadar.emptyTargetMet
	case wishFilterHasTarget:
		return t.wishRadar.emptyHasTarget
	default:
		return t.noWishes
	}
}

func wishlistFilterControl(t *text, active string) wire.Component {
	if !validWishFilter(active) {
		active = wishFilterAll
	}
	return wire.Component{
		Type:   wire.ComponentSegmented,
		Key:    "wishlist-filter",
		Name:   wishFilterField,
		Value:  active,
		Action: &wire.Action{ID: wishFilterAction},
		Choices: []wire.Choice{
			{Value: wishFilterAll, Title: t.wishRadar.filterAll},
			{Value: wishFilterDiscount, Title: t.wishRadar.filterDiscounted},
			{Value: wishFilterTargetMet, Title: t.wishRadar.filterTargetMet},
			{Value: wishFilterHasTarget, Title: t.wishRadar.filterHasTarget},
		},
	}
}

func wishlistDealRadarSection(t *text, r reading[wishList], targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time) (*wire.Section, []uint32) {
	if r.Data == nil || len(r.Data.Items) == 0 {
		return nil, nil
	}
	type radarCandidate struct {
		item      wishItem
		target    WishlistTarget
		hasTarget bool
		targetMet bool
		sig       wishRowSignals
		discount  int
		index     int
	}
	var targetMetCount, localLowCount, freeCount int
	deals := make([]radarCandidate, 0)
	for i, item := range r.Data.Items {
		target, hasTarget := targets[item.AppID]
		met := hasTarget && target.metBy(item.Price)
		sig := wishlistItemSignals(item, r.Data.Store, histories, now)
		discount := 0
		if item.Price != nil {
			discount = item.Price.DiscountPercent
		}
		isFree := sig.giveaway || item.IsFree
		if met {
			targetMetCount++
		}
		if sig.low == newLow {
			localLowCount++
		}
		if isFree {
			freeCount++
		}
		if !met && sig.low != newLow && !isFree && discount <= 0 {
			continue
		}
		deals = append(deals, radarCandidate{
			item:      item,
			target:    target,
			hasTarget: hasTarget,
			targetMet: met,
			sig:       sig,
			discount:  discount,
			index:     i,
		})
	}

	radarTier := func(c radarCandidate) int {
		switch {
		case c.targetMet:
			return 0
		case c.sig.low == newLow || c.sig.giveaway:
			return 1
		case c.item.IsFree:
			return 2
		default:
			return 3
		}
	}
	slices.SortFunc(deals, func(a, b radarCandidate) int {
		if byTier := cmp.Compare(radarTier(a), radarTier(b)); byTier != 0 {
			return byTier
		}
		if a.sig.giveaway != b.sig.giveaway {
			if a.sig.giveaway {
				return -1
			}
			return 1
		}
		if (a.sig.low == newLow) != (b.sig.low == newLow) {
			if a.sig.low == newLow {
				return -1
			}
			return 1
		}
		if byDisc := cmp.Compare(b.discount, a.discount); byDisc != 0 {
			return byDisc
		}
		return cmp.Compare(a.index, b.index)
	})
	if len(deals) > dealsSpotlightLimit {
		deals = deals[:dealsSpotlightLimit]
	}

	total := max(r.Data.Total, len(r.Data.Items))
	discountStat := wire.Stat{Label: t.wishRadar.statDiscounted, Value: discountValue(t, r)}
	if r.Data.Discounted > 0 {
		discountStat.Tone = wire.TonePositive
	}
	targetStat := wire.Stat{Label: t.wishRadar.statTargetMet, Value: strconv.Itoa(targetMetCount)}
	if targetMetCount > 0 {
		targetStat.Tone = wire.TonePositive
	}
	lowStat := wire.Stat{Label: t.wishRadar.statLocalLow, Value: strconv.Itoa(localLowCount)}
	if localLowCount > 0 {
		lowStat.Tone = wire.TonePositive
	}
	stats := []wire.Stat{
		{Label: t.wishRadar.statTotal, Value: strconv.Itoa(total)},
		discountStat,
		targetStat,
		lowStat,
	}
	if freeCount > 0 {
		stats = append(stats, wire.Stat{
			Label: t.wishRadar.statFree,
			Value: strconv.Itoa(freeCount),
			Tone:  wire.TonePositive,
		})
	}

	items := make([]wire.Component, 0, len(deals)+2)
	items = append(items, wire.Component{
		Type:  wire.ComponentStatGrid,
		Key:   "wishlist-deal-radar-stats",
		Stats: stats,
	})
	ids := make([]uint32, 0, len(deals))
	if len(deals) == 0 {
		items = append(items, wire.Component{
			Type:  wire.ComponentText,
			Key:   "wishlist-deal-radar-empty",
			Text:  t.wishRadar.noDealsHint,
			Style: "secondary",
		})
	} else {
		for _, deal := range deals {
			row := wishlistRowWithSignals(t, deal.item, deal.target, deal.hasTarget, deal.sig)
			row.Key = "radar-wish-" + appIDText(deal.item.AppID)
			items = append(items, row)
			ids = append(ids, deal.item.AppID)
		}
	}

	return &wire.Section{
		Title:     t.wishRadar.sectionTitle,
		Icon:      wire.NavIconTag,
		IconColor: "green",
		Items:     items,
	}, ids
}

func wishlistTabListSection(t *text, r reading[wishList], st *pageState, targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time) (wire.Section, []uint32) {
	section := wire.Section{Title: t.wishlist, Icon: wire.NavIconStar, Footer: t.message(r.Issue, r.Stale)}
	if r.Data == nil {
		section.Items, section.Footer = []wire.Component{emptyWithIcon(section.Footer, wire.NavIconInfo)}, ""
		return section, nil
	}
	filter := st.WishFilter
	if !validWishFilter(filter) {
		filter = wishFilterAll
	}
	if len(r.Data.Items) > 0 || filter != wishFilterAll {
		section.Items = append(section.Items, wishlistFilterControl(t, filter))
	}
	items := filterWishlistItems(r.Data.Items, targets, filter)
	if len(items) == 0 {
		section.Items = append(section.Items, emptyWithIcon(wishlistFilterEmptyMessage(t, filter), wire.NavIconStar))
	}
	start, end := window(len(items), &st.WishPage)
	visibleIDs := make([]uint32, 0, end-start)
	for _, item := range items[start:end] {
		target, hasTarget := targets[item.AppID]
		sig := wishlistItemSignals(item, r.Data.Store, histories, now)
		section.Items = append(section.Items, wishlistRowWithSignals(t, item, target, hasTarget, sig))
		visibleIDs = append(visibleIDs, item.AppID)
	}
	addPager(t, &section, wishSection, start, end, len(items))
	if r.Data.Total > len(r.Data.Items) {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.capped, len(r.Data.Items), r.Data.Total))
	}
	return section, visibleIDs
}

func matchingPriceSamples(hist PriceHistory, hasHist bool, currency string) []PriceSample {
	if !hasHist || len(hist.Samples) == 0 || !validCurrencyCode(currency) {
		return nil
	}
	samples := make([]PriceSample, 0, len(hist.Samples))
	for _, sample := range hist.Samples {
		if sample.Currency == currency && !sample.At.IsZero() {
			samples = append(samples, sample)
		}
	}
	if len(samples) == 0 {
		return nil
	}
	slices.SortFunc(samples, func(a, b PriceSample) int {
		return cmp.Compare(a.At.UnixNano(), b.At.UnixNano())
	})
	if len(samples) > wire.PointsMost {
		samples = samples[len(samples)-wire.PointsMost:]
	}
	return samples
}

func wishlistPriceHistorySection(
	t *text,
	item wishItem,
	currency string,
	priceStat, lowStat wire.Stat,
	target WishlistTarget,
	hasTarget, met bool,
	samples []PriceSample,
) wire.Section {
	section := wire.Section{
		Title:  t.wishHistory.sectionTitle,
		Icon:   wire.NavIconChart,
		Footer: t.wishHistory.scope,
	}

	if len(samples) >= 2 {
		observedPoints := make([]wire.ChartPoint, 0, len(samples))
		for _, sample := range samples {
			observedPoints = append(observedPoints, wire.ChartPoint{
				Label:   sample.At.UTC().Format(time.DateOnly),
				Value:   float64(sample.Final) / 100.0,
				Display: formatCurrencyAmount(sample.Currency, sample.Final),
			})
		}
		series := []wire.ChartSeries{{
			Name:   t.wishHistory.observedSeries,
			Points: observedPoints,
		}}
		if hasTarget && target.Currency == currency {
			targetVal := float64(target.MaxUnits) / 100.0
			targetDisp := formatCurrencyAmount(target.Currency, target.MaxUnits)
			targetPoints := make([]wire.ChartPoint, len(observedPoints))
			for i, pt := range observedPoints {
				targetPoints[i] = wire.ChartPoint{
					Label:   pt.Label,
					Value:   targetVal,
					Display: targetDisp,
				}
			}
			tone := wire.ToneCaution
			if met {
				tone = wire.TonePositive
			}
			series = append(series, wire.ChartSeries{
				Name:   t.wishHistory.targetSeries,
				Tone:   tone,
				Points: targetPoints,
			})
		}
		detail := fmt.Sprintf(
			t.wishHistory.chartDetail,
			samples[0].At.UTC().Format(time.DateOnly),
			samples[len(samples)-1].At.UTC().Format(time.DateOnly),
			currency,
		)
		section.Items = append(section.Items, wire.Component{
			Type:   wire.ComponentChart,
			Key:    "wish-price-chart-" + appIDText(item.AppID),
			Kind:   wire.ChartKindLine,
			Unit:   currency,
			Detail: detail,
			Series: series,
		})
	} else {
		section.Items = append(section.Items, wire.Component{
			Type:   wire.ComponentEmpty,
			Key:    "wish-price-chart-empty-" + appIDText(item.AppID),
			Title:  t.wishHistory.collectingTitle,
			Detail: t.wishHistory.collectingDetail,
			Icon:   wire.NavIconChart,
		})
	}

	targetStat := wire.Stat{Label: t.wishHistory.targetPrice}
	if !hasTarget {
		targetStat.Value = t.wishHistory.notSet
		targetStat.Detail = t.wishHistory.setTargetHint
	} else {
		targetStat.Value = formatCurrencyAmount(target.Currency, target.MaxUnits)
		if target.Currency != currency {
			targetStat.Detail = fmt.Sprintf(t.wishHistory.currencyMismatch, target.Currency, currency)
		} else if item.Price != nil {
			if met {
				targetStat.Tone = wire.TonePositive
				if item.Price.Final < target.MaxUnits {
					targetStat.Detail = fmt.Sprintf(t.wishHistory.targetMetBelow, formatCurrencyAmount(target.Currency, target.MaxUnits-item.Price.Final))
				} else {
					targetStat.Detail = t.wishTarget.metBadge
				}
			} else {
				targetStat.Detail = fmt.Sprintf(t.wishHistory.targetGap, formatCurrencyAmount(target.Currency, item.Price.Final-target.MaxUnits))
			}
		}
	}

	obsStat := wire.Stat{
		Label: t.wishHistory.observations,
		Value: strconv.Itoa(len(samples)),
	}
	switch len(samples) {
	case 0:
		obsStat.Detail = t.wishHistory.obsNone
	case 1:
		obsStat.Detail = fmt.Sprintf(t.wishHistory.obsSingle, samples[0].At.UTC().Format(time.DateOnly))
	default:
		obsStat.Detail = fmt.Sprintf(
			t.wishHistory.obsRange,
			samples[0].At.UTC().Format(time.DateOnly),
			samples[len(samples)-1].At.UTC().Format(time.DateOnly),
		)
	}

	section.Items = append(section.Items, wire.Component{
		Type:  wire.ComponentStatGrid,
		Key:   "wish-price-history-stats-" + appIDText(item.AppID),
		Stats: []wire.Stat{priceStat, lowStat, targetStat, obsStat},
	})
	return section
}

func (a *app) wishlistDetail(ctx context.Context, d *steamData, t *text, st pageState) *wire.View {
	view := &wire.View{Title: t.wishTarget.detailTitle, State: ext.EncodeState(st)}
	overview := wire.Section{Title: t.wishTarget.marketOverview, Icon: wire.NavIconStar, Items: []wire.Component{button(t.back, "back")}}

	p := d.account(ctx, profileTTL, false)
	wishes, country := d.wishlistWithCountry(ctx, p, t.storeLanguage, false)
	if !validCountryCode(country) {
		country = defaultCountry
	}
	if wishes.Data == nil {
		overview.Items = append(overview.Items, emptyWithIcon(t.message(wishes.Issue, wishes.Stale), wire.NavIconInfo))
		view.Sections = []wire.Section{overview}
		return view
	}
	idx := slices.IndexFunc(wishes.Data.Items, func(item wishItem) bool { return item.AppID == st.AppID })
	if idx < 0 {
		overview.Items = append(overview.Items, emptyWithIcon(t.missingGame, wire.NavIconInfo))
		view.Sections = []wire.Section{overview}
		return view
	}

	item := wishes.Data.Items[idx]
	meta := wishes.Data.Store[item.AppID]
	view.Title = t.gameName(item.AppID, item.Name)
	overview.Footer = t.message(wishes.Issue, wishes.Stale)

	steamID, _ := d.wishlistID(p)
	currency := wishlistTargetCurrency(item.Price, country)
	st.TargetAccount, st.TargetCurrency = steamID, currency
	view.State = ext.EncodeState(st)

	target, hasTarget, isLocal, targetErr := d.effectiveWishlistTarget(steamID, country, &item)
	met := hasTarget && target.metBy(item.Price)

	overview.Items = append(overview.Items, wire.Component{
		Type:   wire.ComponentImage,
		Key:    "hero-" + appIDText(item.AppID),
		Src:    &wire.ImageSource{Ref: appHeaderRef(item.AppID), Width: 460, Height: 215},
		Alt:    truncateRunes(view.Title, 200),
		Aspect: wire.ImageAspectAuto,
		Fit:    wire.ImageFitFill,
	})

	if met {
		overview.Items = append(overview.Items, wire.Component{
			Type:      wire.ComponentRow,
			Key:       "wish-target-met-" + appIDText(item.AppID),
			Title:     t.wishTarget.metBannerTitle,
			Subtitle:  fmt.Sprintf(t.wishTarget.metBannerDetail, formatCurrencyAmount(target.Currency, target.MaxUnits)),
			Icon:      wire.NavIconBell,
			IconColor: "green",
			Badge:     &wire.Badge{Text: t.wishTarget.metBadge, Tone: wire.TonePositive},
		})
	}

	now := d.wishlistNow()

	// Build current price stat aligned with Steam Store terminology.
	priceStat := wire.Stat{Label: t.wishTarget.currentPrice}
	switch {
	case item.Price != nil:
		priceStat.Value = item.Price.FinalFormatted
		if priceStat.Value == "" {
			priceStat.Value = formatCurrencyAmount(item.Price.Currency, item.Price.Final)
		}
		if item.Price.DiscountPercent > 0 {
			priceStat.Tone = wire.TonePositive
			if orig, ok := originalPriceUnits(meta, item.Price.Final); ok {
				priceStat.Detail = fmt.Sprintf(t.wishTarget.wasPriceDiscount, formatCurrencyAmount(item.Price.Currency, orig), item.Price.DiscountPercent)
			} else {
				priceStat.Detail = fmt.Sprintf(t.discount, item.Price.DiscountPercent)
			}
		} else if met {
			priceStat.Tone = wire.TonePositive
		}
	case item.IsFree:
		priceStat.Value = t.freeToPlay
		priceStat.Tone = wire.TonePositive
	default:
		if state, _ := meta.releaseState(now); state == "upcoming" {
			priceStat.Value = t.wishTarget.comingSoon
			priceStat.Detail = t.wishTarget.unreleasedHint
		} else if item.PriceChecked {
			priceStat.Value = t.wishTarget.unpriced
			priceStat.Detail = t.noPrice
		} else {
			priceStat.Value = "—"
			priceStat.Detail = t.priceUnchecked
		}
	}

	// Read locally observed lowest price and samples from PriceHistoryStore in the effective Store country.
	lowStat := wire.Stat{Label: t.wishTarget.observedLow, Value: t.wishTarget.noHistory}
	hist, hasHist := d.wishlistPriceHistories(steamID, country, []wishItem{item})[item.AppID]
	if !hist.ObservedLowestAt.IsZero() && hist.Latest.Currency == currency {
		lowStat.Value = formatCurrencyAmount(currency, hist.ObservedLowestFinal)
		lowStat.Detail = fmt.Sprintf(t.wishHistory.lowDetail, hist.ObservedLowestAt.UTC().Format(time.DateOnly), len(hist.Samples))
		if hist.ObservedLowestDiscount > 0 {
			lowStat.Detail += " · " + fmt.Sprintf(t.discount, hist.ObservedLowestDiscount)
		}
		priceStat.Detail = joinWithDot(priceStat.Detail, t.lowBadge(hist.latestLow(item.Price, now)))
	}
	samples := matchingPriceSamples(hist, hasHist, currency)

	regionStat := wire.Stat{
		Label: t.wishTarget.regionCurrency,
		Value: country + " · " + currency,
	}

	overview.Items = append(overview.Items,
		wire.Component{Type: wire.ComponentStatGrid, Stats: []wire.Stat{priceStat, lowStat, regionStat}},
		wire.Component{
			Type:   wire.ComponentButton,
			Key:    "open-store-page-" + appIDText(item.AppID),
			Title:  t.storeUI.openStorePageBtn,
			Action: &wire.Action{ID: openStorePagePrefix + appIDText(item.AppID)},
		},
		wire.Component{Type: wire.ComponentLink, Title: t.wishTarget.viewInStore, URL: storeLink(item.AppID)},
		wire.Component{Type: wire.ComponentLink, Title: t.communityHub, URL: communityLink(item.AppID)},
	)

	historySection := wishlistPriceHistorySection(t, item, currency, priceStat, lowStat, target, hasTarget, met, samples)

	// Target price alert form section.
	targetSection := wire.Section{Title: t.wishTarget.sectionTitle, Icon: wire.NavIconBell}
	if targetErr != nil {
		targetSection.Items = []wire.Component{emptyWithIcon(t.message(problemWishlistTargetStore, false), wire.NavIconWarning)}
	} else {
		desc := t.wishTarget.description
		prefill := ""
		if hasTarget {
			prefill, desc = d.targetForm(t, target, currency, true, wishes.Stale)
			if !isLocal {
				desc = joinText(desc, t.wishTarget.legacyHint)
			}
		}
		targetSection.Items = append(targetSection.Items,
			wire.Component{Type: wire.ComponentText, Text: desc, Style: "secondary"},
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
				Title:  t.wishTarget.save,
				Action: &wire.Action{ID: wishlistTargetSaveAction, Submit: true},
			},
		)
		if isLocal {
			targetSection.Items = append(targetSection.Items, wire.Component{
				Type:   wire.ComponentButton,
				Title:  t.wishTarget.clear,
				Role:   "destructive",
				Action: &wire.Action{ID: wishlistTargetClearAction, Confirm: t.wishTarget.confirmClear},
			})
		}
	}

	view.Sections = []wire.Section{overview, historySection, targetSection}
	return view
}

func originalPriceUnits(meta storeBrowseItem, final uint32) (uint32, bool) {
	if meta.BestPurchase == nil || meta.BestPurchase.Original == "" || meta.BestPurchase.Original == "-1" {
		return 0, false
	}
	orig, err := strconv.ParseUint(meta.BestPurchase.Original.String(), 10, 32)
	if err != nil || uint32(orig) <= final {
		return 0, false
	}
	return uint32(orig), true
}

func (a *app) wishlistTargetAction(ctx context.Context, r *ext.UIRequest, t *text, st pageState) (*wire.ActionResult, error) {
	if st.AppID == 0 || st.From != wishSection || !validSteamID(st.TargetAccount) {
		return nil, invalid(t.invalidAction)
	}
	ctx, cancel := context.WithTimeout(ctx, readBudget)
	defer cancel()
	d := a.steamData

	id, issue := d.confirmedAccountID(ctx, true)
	if issue != "" {
		return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
	}
	if id != st.TargetAccount {
		return nil, invalid(t.wishTarget.accountChanged)
	}

	if r.Action == wishlistTargetClearAction {
		if issue := d.clearWishlistTarget(ctx, id, st.AppID); issue != "" {
			return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
		}
		return &wire.ActionResult{View: a.accountPage(ctx, d, t, st, false), Toast: t.wishTarget.cleared}, nil
	}

	units, ok := parsePriceUnits(r.Values[wishlistTargetPriceField])
	if !ok {
		return nil, invalid(t.wishTarget.invalidPrice)
	}

	var price *storePrice
	p := d.account(ctx, profileTTL, false)
	wishes, country := d.wishlistWithCountry(ctx, p, t.storeLanguage, false)
	if wishes.Data != nil {
		if idx := slices.IndexFunc(wishes.Data.Items, func(item wishItem) bool { return item.AppID == st.AppID }); idx >= 0 {
			price = wishes.Data.Items[idx].Price
		}
	}
	currency := wishlistTargetCurrency(price, country)
	if currency != st.TargetCurrency {
		return nil, invalid(t.wishTarget.currencyChanged)
	}

	target := WishlistTarget{AppID: st.AppID, Currency: currency, MaxUnits: units, UpdatedAt: d.wishlistNow()}
	if issue := d.saveWishlistTarget(ctx, id, target); issue != "" {
		return nil, &ext.Error{Code: string(issue), Message: t.message(issue, false)}
	}
	toast := fmt.Sprintf(t.wishTarget.savedToast, formatCurrencyAmount(currency, units))
	return &wire.ActionResult{View: a.accountPage(ctx, d, t, st, false), Toast: toast}, nil
}
