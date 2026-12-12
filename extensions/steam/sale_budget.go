package main

import (
	"fmt"
	"slices"
	"time"

	"github.com/nwverse/persona-extensions/extensions/steam/internal/market"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	saleToggleAction = "sale-toggle"
	salePlanAction   = "sale-plan"
	saleBudgetField  = "sale_budget"
)

func planSale(budget uint32, currency string, targets map[uint32]WishlistTarget, histories map[uint32]PriceHistory, now time.Time, lists ...reading[wishList]) market.Plan {
	var offers []market.SaleItem
	for _, list := range lists {
		if list.Data == nil {
			continue
		}
		offers = slices.Grow(offers, len(list.Data.Items))
		for _, item := range list.Data.Items {
			offers = append(offers, market.SaleItem{Item: item, Stale: list.Stale, Original: list.Data.Store[item.AppID].originalPrice()})
		}
	}
	return market.PlanSale(budget, currency, targets, histories, now, offers)
}

func saleReason(t *text, pick market.Pick) string {
	var parts []string
	if pick.Met {
		parts = append(parts, t.wishTarget.metBadge)
	}
	if discount := pick.Item.Price.DiscountPercent; discount > 0 {
		parts = append(parts, fmt.Sprintf("-%d%%", discount))
	}
	if pick.Low != market.NoLow {
		parts = append(parts, t.lowBadge(pick.Low))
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
		{Label: fmt.Sprintf(t.sale.total, len(plan.Picks)), Value: formatCurrencyAmount(currency, plan.Total)},
		{Label: t.sale.left, Value: formatCurrencyAmount(currency, st.SaleBudget-plan.Total)},
		{Label: t.sale.saved, Value: formatCurrencyUnits64(currency, plan.Saved)},
	}})
	section.Footer = fmt.Sprintf(t.sale.excluded, plan.Free, plan.Missing, plan.Foreign)
	if plan.UnknownSavings > 0 {
		section.Footer = joinText(section.Footer, fmt.Sprintf(t.sale.unknown, plan.UnknownSavings))
	}
	if len(plan.Picks) == 0 {
		section.Items = append(section.Items, emptyWithIcon(t.sale.empty, wire.NavIconTag))
	}
	start, end := window(len(plan.Picks), &st.SalePage)
	for _, pick := range plan.Picks[start:end] {
		id := appIDText(pick.Item.AppID)
		section.Items = append(section.Items, wire.Component{Type: wire.ComponentRow, Key: "sale-pick-" + id, Title: t.gameName(pick.Item.AppID, pick.Item.Name), Subtitle: saleReason(t, pick), Value: formatCurrencyAmount(currency, pick.Item.Price.Final), Action: &wire.Action{ID: openStorePagePrefix + id}})
	}
	addPager(t, &section, "sale", start, end, len(plan.Picks))
	return section
}
