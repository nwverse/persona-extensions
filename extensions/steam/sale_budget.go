package main

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	saleToggleAction = "sale-toggle"
	salePlanAction   = "sale-plan"
	saleBudgetField  = "sale_budget"
)

type salePick struct {
	item   wishItem
	met    bool
	low    priceLow
	saving uint32
}

type salePlan struct {
	picks                                  []salePick
	total                                  uint32
	saved                                  uint64
	free, missing, foreign, unknownSavings int
}

func planSale(budget uint32, currency string, targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time, lists ...reading[wishList]) salePlan {
	var plan salePlan
	var candidates []salePick
	seen := make(map[uint32]bool)
	for _, list := range lists {
		if list.Data == nil {
			continue
		}
		for _, item := range list.Data.Items {
			if seen[item.AppID] {
				continue
			}
			seen[item.AppID] = true
			price := item.Price
			switch {
			case list.Stale:
				plan.missing++
			case item.IsFree || price != nil && price.Final == 0:
				plan.free++
			case !item.PriceChecked || price == nil || !validCurrencyCode(price.Currency):
				plan.missing++
			case price.Currency != currency:
				plan.foreign++
			default:
				pick := salePick{item: item, met: targets[item.AppID].metBy(price), low: histories[item.AppID].latestLow(price, now)}
				if original, ok := originalPriceUnits(list.Data.Store[item.AppID], price.Final); ok {
					pick.saving = original - price.Final
				}
				candidates = append(candidates, pick)
			}
		}
	}
	slices.SortStableFunc(candidates, func(left, right salePick) int {
		if left.met != right.met {
			if left.met {
				return -1
			}
			return 1
		}
		if order := cmp.Compare(right.item.Price.DiscountPercent, left.item.Price.DiscountPercent); order != 0 {
			return order
		}
		rank := [...]int{noLow: 0, tiedLow: 1, newLow: 2}
		return cmp.Compare(rank[right.low], rank[left.low])
	})
	for _, pick := range candidates {
		if pick.item.Price.Final > budget-plan.total {
			continue
		}
		plan.total += pick.item.Price.Final
		plan.saved += uint64(pick.saving)
		if pick.saving == 0 && pick.item.Price.DiscountPercent > 0 {
			plan.unknownSavings++
		}
		plan.picks = append(plan.picks, pick)
	}
	return plan
}

func (pick salePick) reason(t *text) string {
	var parts []string
	if pick.met {
		parts = append(parts, t.wishTarget.metBadge)
	}
	if discount := pick.item.Price.DiscountPercent; discount > 0 {
		parts = append(parts, fmt.Sprintf("-%d%%", discount))
	}
	if pick.low != noLow {
		parts = append(parts, t.lowBadge(pick.low))
	}
	if len(parts) == 0 {
		return t.sale.order
	}
	return joinWithDot(parts...)
}

func saleBudgetSection(t *text, st *pageState, currency string, targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time, wishes, watches reading[wishList]) wire.Section {
	section := wire.Section{Key: "sale-budget", Title: t.sale.title + " · " + currency, Icon: wire.NavIconMoney, Link: &wire.SectionLink{Title: t.sale.collapse, Action: wire.Action{ID: saleToggleAction}}}
	if st.SaleCurrency != "" && st.SaleCurrency != currency {
		st.SaleBudget, st.SalePage = 0, 0
		section.Footer = t.sale.changed
	}
	st.SaleCurrency = currency
	field := wire.Component{Type: wire.ComponentField, Key: "sale-amount", Name: saleBudgetField, Kind: wire.FieldKindNumber, Label: fmt.Sprintf(t.sale.amount, currency), Placeholder: "100.00"}
	if st.SaleBudget > 0 {
		field.Value = formatPriceInput(st.SaleBudget)
	}
	section.Items = []wire.Component{field, {Type: wire.ComponentButton, Key: "sale-submit", Title: t.sale.calculate, Action: &wire.Action{ID: salePlanAction, Submit: true}}}
	if st.SaleBudget == 0 {
		return section
	}
	plan := planSale(st.SaleBudget, currency, targets, histories, now, wishes, watches)
	section.Items = append(section.Items, wire.Component{Type: wire.ComponentStatGrid, Key: "sale-totals", Stats: []wire.Stat{
		{Label: fmt.Sprintf(t.sale.total, len(plan.picks)), Value: formatCurrencyAmount(currency, plan.total)},
		{Label: t.sale.left, Value: formatCurrencyAmount(currency, st.SaleBudget-plan.total)},
		{Label: t.sale.saved, Value: formatCurrencyUnits64(currency, plan.saved)},
	}})
	section.Footer = fmt.Sprintf(t.sale.excluded, plan.free, plan.missing, plan.foreign)
	if plan.unknownSavings > 0 {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.sale.unknown, plan.unknownSavings))
	}
	if len(plan.picks) == 0 {
		section.Items = append(section.Items, emptyWithIcon(t.sale.empty, wire.NavIconTag))
	}
	start, end := window(len(plan.picks), &st.SalePage)
	for _, pick := range plan.picks[start:end] {
		id := appIDText(pick.item.AppID)
		section.Items = append(section.Items, wire.Component{Type: wire.ComponentRow, Key: "sale-pick-" + id, Title: t.gameName(pick.item.AppID, pick.item.Name), Subtitle: pick.reason(t), Value: formatCurrencyAmount(currency, pick.item.Price.Final), Action: &wire.Action{ID: openStorePagePrefix + id}})
	}
	addPager(t, &section, "sale", start, end, len(plan.picks))
	return section
}
