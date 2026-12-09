package main

// v0.6 light UI: the promotion basis of a rule, distinct badges for user/seed [硬] and
// [硬·再犯升格] (violation_promoted) with a one-tap step-down, and the standing_auto_promote shadow-mode state.

import (
	"fmt"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
)

// isViolationPromotedHard reports whether r is a [硬] the engine escalated by itself (not a user/seed red line).
func isViolationPromotedHard(r *ledger.LedgerRule) bool {
	return r != nil && r.Status == ledger.StatusHard && r.HardReason == ledger.HardViolationPromoted
}

// ledgerRuleTag is the ledger page's tag of r: [硬·再犯升格] for an engine escalation, else the kind tag.
func (t tr) ledgerRuleTag(r *ledger.LedgerRule) string {
	if isViolationPromotedHard(r) {
		return t.s("[硬·再犯升格]", "[Hard·escalated]")
	}
	return t.ledgerKindTag(r.Kind, r.Status)
}

// promotionBasisText summarizes r's PromotionBasis: ISO weeks, scene types, non-S6 quotes and the method.
func (t tr) promotionBasisText(r *ledger.LedgerRule) string {
	if r == nil || r.PromotionBasis == nil {
		return ""
	}
	b := r.PromotionBasis
	src := t.s("非 S6", "non-S6")
	if r.Origin == ledger.OriginCorroboratedClue {
		src = t.s("S6 佐证", "S6 corroborated")
	}
	method := b.Method
	switch b.Method {
	case ledger.PromotionMethod1107Strict:
		method = t.s("严格自动晋升", "strict auto-promotion")
	case ledger.PromotionMethod2w2sRelaxed:
		method = t.s("2周2会话 自动", "2w2s auto")
	case ledger.PromotionMethodUser:
		method = t.s("用户确认", "user")
	case ledger.PromotionMethodSeed:
		method = t.s("种子确认", "seed")
	}
	return t.f("依据 %d 周 · %d 类场景 · 原话 %d · %s · %s", "basis %d weeks · %d scene types · %d quotes · %s · %s",
		b.ISOWeeks, len(b.SceneTypes), len(b.QuoteIDs), src, method)
}

// standingPromoteMode is the effective standing_auto_promote mode ("shadow" | "active").
func (a *app) standingPromoteMode() string {
	return ledger.NormalizeStandingAutoPromoteMode(a.ledgerPolicy().StandingAutoPromoteMode)
}

// shadowStatusRow shows the standing_auto_promote mode and, in shadow mode, how many rules wait for the gate to open.
// It evaluates the ledger alone (hydrated sets, no state scan), so it stays cheap on every render.
func (a *app) shadowStatusRow(t tr, ls *ledger.State) wire.Component {
	if a.standingPromoteMode() == ledger.StandingAutoPromoteActive {
		return wire.Component{Type: wire.ComponentRow,
			Title:    t.s("常驻自动晋升：已开闸（active）", "Standing auto-promotion: active"),
			Subtitle: t.s("通过全部安全闸的规则按严格自动晋升门槛生效", "Rules passing every safety gate take effect under the strict auto-promotion thresholds"),
			Badge:    &wire.Badge{Text: "active", Tone: wire.ToneCaution}}
	}
	standing, hard, hot := 0, 0, 0
	if ls != nil {
		standing, hard, hot = ls.ShadowPending(nil, a.localDay())
	}
	return wire.Component{Type: wire.ComponentRow,
		Title: t.s("常驻自动晋升：影子模式（shadow）", "Standing auto-promotion: shadow mode"),
		Subtitle: t.f("影子待开闸 %d 条（常驻 %d · 升硬 %d · 热槽 %d），只记入影子清单，不生效",
			"%d rules wait for the gate (standing %d · hard %d · hot slot %d); recorded only, not in effect",
			standing+hard+hot, standing, hard, hot),
		Badge: &wire.Badge{Text: t.s("影子", "shadow"), Tone: wire.ToneNeutral}}
}

// hardBadge distinguishes a user/seed [硬] from an engine escalation.
func hardBadge(t tr, r *ledger.LedgerRule, standing bool) *wire.Badge {
	if isViolationPromotedHard(r) {
		text := t.s("硬·再犯升格", "Hard·escalated")
		if standing {
			text += t.s("·常驻", "·Standing")
		}
		return &wire.Badge{Text: text, Tone: wire.ToneCaution}
	}
	if standing {
		return &wire.Badge{Text: t.s("硬规则·常驻", "Hard·Standing"), Tone: wire.TonePositive}
	}
	return &wire.Badge{Text: t.ledgerStatusLabel(r.Status), Tone: wire.TonePositive}
}

// hardOriginLine explains where a [硬] came from on the rule detail page.
func (t tr) hardOriginLine(r *ledger.LedgerRule) string {
	if r == nil || r.Status != ledger.StatusHard {
		return ""
	}
	if isViolationPromotedHard(r) {
		return t.s("[硬·再犯升格]：由近期反复违规自动升格，不是你确认的红线；可一键降回生效。",
			"[Hard·escalated]: raised automatically by repeated violations, not a red line you confirmed; step it down in one tap.")
	}
	who := strings.TrimSpace(r.HardReason)
	if who == "" {
		who = "user_confirmed"
	}
	return fmt.Sprintf("%s（%s）", t.s("[硬]：你或种子确认的红线", "[Hard]: a red line you or a seed confirmed"), who)
}
