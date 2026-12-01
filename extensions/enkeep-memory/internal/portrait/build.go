package portrait

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/recall"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// BuildOptions configures deterministic 10-dimension portrait construction.
type BuildOptions struct {
	Now         time.Time
	Lang        string
	DataThrough string // optional YYYY-MM-DD data window; Day always reflects real generation date Now
	// LedgerItems optionally syncs active/hard guardrails and cognitive patterns from internal/ledger
	// without introducing an import dependency on internal/ledger.
	LedgerItems []entry.ResidentLedgerItem
	// Existing optionally carries user confirmations, rejections, and edits across rebuilds.
	Existing *Portrait
}

// Build deterministically compiles the 10-dimension Portrait from st and opts.
// It never calls a model and never mutates st.
func Build(st *store.State, opts BuildOptions) *Portrait {
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	lang := strings.TrimSpace(opts.Lang)
	if lang == "" {
		lang = "zh-Hans"
	}
	zh := isChinese(lang)

	p := New(lang)
	p.GeneratedAt = now.UTC().Format(time.RFC3339)
	p.Day = now.UTC().Format("2006-01-02")
	p.DataThrough = strings.TrimSpace(opts.DataThrough)
	p.Mode = ModeDeterministic

	// Index existing user decisions so confirmations, rejections, and edits survive rebuilds.
	existingByID := map[string]PortraitClaim{}
	if opts.Existing != nil {
		for _, cl := range opts.Existing.AllClaims() {
			if cl.ID != "" {
				existingByID[cl.ID] = cl
			}
		}
	}

	type rawClaim struct {
		claim    PortraitClaim
		priority int
		weight   int
	}
	byDim := map[string][]rawClaim{}
	maxDataDay := p.DataThrough

	recordDay := func(day string) {
		day = strings.TrimSpace(day)
		if len(day) >= 10 {
			day = day[:10]
		}
		if len(day) == 10 && day > maxDataDay {
			maxDataDay = day
		}
	}

	// 1. Collect from store.State entries.
	if st != nil {
		ids := make([]string, 0, len(st.Entries))
		for id := range st.Entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			e := st.Entries[id]
			cl, prio, wt, ok := claimFromEntry(st, e, lang)
			if !ok {
				continue
			}
			recordDay(e.Last)
			byDim[cl.Dimension] = append(byDim[cl.Dimension], rawClaim{claim: cl, priority: prio, weight: wt})
		}
	}

	// 2. Sync guardrails and cognitive patterns from ledger projections (v0.5 §4.3).
	for _, lr := range opts.LedgerItems {
		cl, prio, wt, ok := claimFromLedgerItem(lr, lang)
		if !ok {
			continue
		}
		recordDay(lr.LastEvidenceAt)
		byDim[cl.Dimension] = append(byDim[cl.Dimension], rawClaim{claim: cl, priority: prio, weight: wt})
	}

	// 3. Re-attach any user-authored/edited claims from Existing that no longer have a matching state entry.
	seenFromBuild := map[string]bool{}
	for _, list := range byDim {
		for _, rc := range list {
			seenFromBuild[rc.claim.ID] = true
		}
	}
	for id, old := range existingByID {
		if seenFromBuild[id] {
			continue
		}
		if old.SourceKind == SourceUserEdited || old.UserEdit != nil {
			if spec, ok := DimSpecOf(old.Dimension); ok {
				enforceClaimInvariants(&old, spec)
				byDim[old.Dimension] = append(byDim[old.Dimension], rawClaim{claim: old, priority: 0, weight: 1000})
			}
		}
	}

	// 4. Deduplicate, preserve user decisions, sort, and cap per dimension.
	var basisClaims []PortraitClaim
	for i := range p.Sections {
		sec := &p.Sections[i]
		spec, _ := DimSpecOf(sec.Dimension)
		raw := byDim[sec.Dimension]
		sort.SliceStable(raw, func(a, b int) bool {
			if raw[a].claim.Status != raw[b].claim.Status {
				return statusOrder(raw[a].claim.Status) < statusOrder(raw[b].claim.Status)
			}
			if raw[a].priority != raw[b].priority {
				return raw[a].priority < raw[b].priority
			}
			if raw[a].weight != raw[b].weight {
				return raw[a].weight > raw[b].weight
			}
			if raw[a].claim.UpdatedAt != raw[b].claim.UpdatedAt {
				return raw[a].claim.UpdatedAt > raw[b].claim.UpdatedAt
			}
			return raw[a].claim.ID < raw[b].claim.ID
		})

		var kept []PortraitClaim
		seenText := map[string]int{} // canonical text -> index in kept
		for _, rc := range raw {
			cl := rc.claim
			if prev, ok := existingByID[cl.ID]; ok {
				cl = mergeExistingDecision(cl, prev)
			}
			enforceClaimInvariants(&cl, spec)
			key := norm.Q(cl.Shown())
			if key == "" {
				continue
			}
			if idx, dup := seenText[key]; dup {
				kept[idx] = mergeDuplicateClaims(kept[idx], cl)
				continue
			}
			// Also fold near-duplicate claims in the same dimension (Jaccard >= 0.72).
			nearIdx := -1
			for idx, ex := range kept {
				if norm.Jaccard(ex.Shown(), cl.Shown()) >= 0.72 {
					nearIdx = idx
					break
				}
			}
			if nearIdx >= 0 {
				kept[nearIdx] = mergeDuplicateClaims(kept[nearIdx], cl)
				continue
			}
			if len(kept) >= MaxClaimsPerDim {
				continue
			}
			seenText[key] = len(kept)
			kept = append(kept, cl)
		}
		sec.Claims = kept
		sec.Summary = buildSectionSummary(sec, zh)
		basisClaims = append(basisClaims, kept...)
	}

	if p.DataThrough == "" && maxDataDay != "" {
		p.DataThrough = maxDataDay
	}
	// Deterministic BioOverview is composed STRICTLY from confirmed claims in the 5 general dimensions
	// (0 sensitive claims, 0 proposed claims, 0 ops/collab rules).
	p.BioOverview = buildDeterministicBioOverview(p, zh)
	p.recount()
	p.BasisHash = computeBasisHash(lang, basisClaims)
	return p
}

func statusOrder(s string) int {
	switch s {
	case entry.PortraitStatusConfirmed:
		return 0
	case entry.PortraitStatusProposed:
		return 1
	default:
		return 2
	}
}

func mergeExistingDecision(cur, prev PortraitClaim) PortraitClaim {
	if prev.Status == entry.PortraitStatusRejected {
		cur.Status = entry.PortraitStatusRejected
		if prev.UpdatedAt > cur.UpdatedAt {
			cur.UpdatedAt = prev.UpdatedAt
		}
		return cur
	}
	if prev.UserEdit != nil && strings.TrimSpace(prev.UserEdit.Text) != "" {
		cur.UserEdit = prev.UserEdit
		cur.Status = entry.PortraitStatusConfirmed
		cur.SourceKind = SourceUserEdited
		cur.Confidence = ConfidenceHigh
		if prev.UpdatedAt > cur.UpdatedAt {
			cur.UpdatedAt = prev.UpdatedAt
		}
		return cur
	}
	if prev.Status == entry.PortraitStatusConfirmed && cur.Status == entry.PortraitStatusProposed {
		cur.Status = entry.PortraitStatusConfirmed
		cur.Confidence = ConfidenceHigh
		if prev.UpdatedAt > cur.UpdatedAt {
			cur.UpdatedAt = prev.UpdatedAt
		}
	}
	return cur
}

func mergeDuplicateClaims(a, b PortraitClaim) PortraitClaim {
	if statusOrder(b.Status) < statusOrder(a.Status) {
		a.Status = b.Status
	}
	if b.Confidence == ConfidenceHigh {
		a.Confidence = ConfidenceHigh
	}
	for _, eid := range b.EvidenceIDs {
		if eid != "" && !slices.Contains(a.EvidenceIDs, eid) {
			a.EvidenceIDs = append(a.EvidenceIDs, eid)
		}
	}
	for _, s := range b.Subjects {
		if s != "" && !slices.Contains(a.Subjects, s) {
			a.Subjects = append(a.Subjects, s)
		}
	}
	for _, q := range b.Quotes {
		if len(a.Quotes) >= MaxQuotesPerClaim {
			break
		}
		if strings.TrimSpace(q.Text) == "" {
			continue
		}
		dup := slices.ContainsFunc(a.Quotes, func(x PortraitQuote) bool { return norm.Q(x.Text) == norm.Q(q.Text) })
		if !dup {
			a.Quotes = append(a.Quotes, q)
		}
	}
	if b.UpdatedAt > a.UpdatedAt {
		a.UpdatedAt = b.UpdatedAt
	}
	return a
}

// ---- Entry classification & routing ----------------------------------------------------------------------------

var (
	// antiMisreadGuardrailRe matches pure anti-misread boundary expressions ("do not equate X with Y", etc.).
	antiMisreadGuardrailRe = regexp.MustCompile(`(?i)` +
		`防误读|不要把.{1,20}(等同|当成|误判|误解|理解为)|不要.{0,8}误解|未提.{1,16}时不带入|别把.{1,20}(等同|当成|看成)|` +
		`不代表.{1,16}(淡漠|冷漠|不满|生气|拒绝)|do not (equate|assume|misread|conflate)|anti[- ]?misread`)

	// opsOrCollabRuleRe rejects AI operational/agent/CI/formatting/workflow rules from entering BioOverview or general self-portrait.
	opsOrCollabRuleRe = regexp.MustCompile(`(?i)` +
		`跑门禁|CI\s*门禁|门禁脚本|合并\s*PR|草稿\s*PR|推分支|拉取仓库|工作树|合入\s*main|部署到|放\s*VPS|容器镜像|端口转发|跳板机|` +
		`先跑测试|禁止在本机编译|不要在本机跑|先备份配置|定时任务|长耗时.{0,8}报进度|不要擅自.{0,8}(合并|修改|删除|推送|提交)|` +
		`回答时先给结论|回复时用.{1,10}(格式|列表|表格)|不要反问用户|别把手工步骤甩回|不要用自造代号|派活\s*agent|` +
		`\b(go\s+test|go\s+build|go\s+vet|git\s+(push|rebase|merge|checkout)|docker|kubectl|ssh\s+|scp\s+|rsync\s+|` +
		`mcp\s+server|memory\.entries|kb\.update|decisions_query|send_message|run_command|draft\s+pr|squash\s+merge|ci\s+gate)\b`)

	// Fiction & API-quota false-positive guards (v0.5 §2.5) so non-private entries aren't misrouted to sensitive dims.
	fictionCtxRe = regexp.MustCompile(`(?i)角色|人设|设定|剧本|小说|动画|漫画|剧情|主角|配角|身高\s*\d{3}|世界观|\b(character|fictional|novel|anime|manga|plot|protagonist)\b`)
	apiQuotaRe   = regexp.MustCompile(`(?i)配额|限流|rate\s*limit|回补|拉取|同步脚本|API|接口|字段|webhook|token`)

	// Dimension keyword signals for deterministic 5-general-dimension routing.
	identityStageRe = regexp.MustCompile(`(?i)转型|管理|角色|职位|职责|负责人|处境|背景|常驻|时区|工程师|研发|架构师|创业|目标|在做的事|专注方向|` +
		`\b(role|stage|transition|manager|engineer|architect|background|timezone|responsibility|current_work|current_focus|goal)\b`)
	valuesBeliefsRe = regexp.MustCompile(`(?i)价值观|信念|看重|底线|取舍|长期主义|第一性原理|实用主义|开放|透明|诚实|尊重|原则|优先于|独立思考|` +
		`\b(value|values|belief|principle|tradeoff|integrity|autonomy|long[- ]term|priorit)\b`)
	thinkingDecisionRe = regexp.MustCompile(`(?i)思维|决策|判断|权衡|框架|依据|拆解|复盘|推演|实证|小步|灰度|验证|逻辑|风险评估|` +
		`\b(think(ing)?|decision|decid|judge|mental model|framework|trade[- ]off|evidence|analytical|first[- ]principles)\b`)
	commCognitionRe = regexp.MustCompile(`(?i)沟通|表达|认知|指令极简|直奔主题|先给结论|结论先行|不绕弯|简短|高密度|偏好直接|异步沟通|书面|` +
		`\b(communicat|cognit|concise|direct|brief|terse|high[- ]context|blunt|expression|listening)\b`)
	nonWorkInterestsRe = regexp.MustCompile(`(?i)兴趣|爱好|业余|周末|阅读|读书|看书|书单|电影|音乐|跑步|健身|运动|徒步|爬山|旅行|旅游|摄影|游戏|烹饪|咖啡|茶|历史|哲学|` +
		`\b(hobby|hobbies|interest|reading|music|film|movie|travel|hiking|running|coffee|cooking|gaming|non[- ]work|leisure)\b`)
)

func isAntiMisreadGuardrail(e *entry.Entry, text string) bool {
	if e == nil {
		return false
	}
	if entry.IsGuardrailExempt(e) {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(e.Type))
	if t == entry.LedgerKindGuardrail || t == "boundary" || t == "anti_misread" {
		return true
	}
	if e.Seed != nil && strings.EqualFold(strings.TrimSpace(e.Seed.Kind), entry.LedgerKindGuardrail) {
		return true
	}
	if (e.Facet == entry.Persona || e.Facet == entry.Interaction) && antiMisreadGuardrailRe.MatchString(text) {
		return true
	}
	return false
}

// looksLikeOpsOrCollabRule reports whether text is an operational/CI/tool/AI-collaboration rule
// that must never pollute the user's "who I am" BioOverview or general self-portrait.
func looksLikeOpsOrCollabRule(text string) bool {
	return opsOrCollabRuleRe.MatchString(text)
}

func hasDirectSelfStatement(e *entry.Entry) bool {
	if e == nil {
		return false
	}
	for _, ev := range e.Evidence {
		if ev.SessionClass == entry.SessionScheduled || ev.SessionClass == entry.SessionDispatchedTask || ev.Authority == entry.AuthAutomatedDispatch {
			continue
		}
		if ev.Authority == entry.AuthDirectSelfStatement || ev.Authority == entry.AuthDirectSelfCorrection || ev.Authority == entry.AuthUserConfirmedSeed {
			return true
		}
	}
	return false
}

func distinctDaysOf(e *entry.Entry) int {
	days := map[string]bool{}
	for _, d := range e.ActiveDays {
		if strings.TrimSpace(d) != "" {
			days[d] = true
		}
	}
	for _, ev := range e.Evidence {
		if strings.TrimSpace(ev.Day) != "" {
			days[ev.Day] = true
		}
	}
	return len(days)
}

func effectivePortraitCategories(e *entry.Entry, text string, guardrail bool) []string {
	if e == nil || guardrail {
		return nil
	}
	var cats []string
	add := func(c string) {
		if cn := entry.CategoryOf(c); cn != "" && !slices.Contains(cats, cn) && !slices.Contains(e.CatsRemoved, cn) {
			cats = append(cats, cn)
		}
	}
	workMethod := entry.IsWorkMethodFacet(e.Facet)
	payloadCats := entry.PayloadCategories(e.Facet, e.PayloadTexts()...)
	for _, c := range e.Categories {
		cn := entry.CategoryOf(c.Name)
		if cn == "" {
			continue
		}
		if c.By == entry.ByUser {
			add(cn)
			continue
		}
		if workMethod && !slices.Contains(payloadCats, cn) {
			continue
		}
		if cn == entry.CatRelationships && fictionCtxRe.MatchString(text) {
			continue
		}
		if cn == entry.CatHealth && apiQuotaRe.MatchString(text) && !slices.Contains(payloadCats, entry.CatHealth) {
			continue
		}
		add(cn)
	}
	if !workMethod {
		if cn := entry.CategoryOf(e.Sensitive); cn != "" {
			if !(cn == entry.CatRelationships && fictionCtxRe.MatchString(text)) &&
				!(cn == entry.CatHealth && apiQuotaRe.MatchString(text) && !slices.Contains(payloadCats, entry.CatHealth)) {
				add(cn)
			}
		}
		for _, c := range entry.SpaceDefaults(e.OriginSpace) {
			if c == entry.CatHealth && apiQuotaRe.MatchString(text) && !slices.Contains(payloadCats, entry.CatHealth) {
				continue
			}
			add(c)
		}
	}
	sort.Strings(cats)
	return cats
}

func claimFromEntry(st *store.State, e *entry.Entry, lang string) (PortraitClaim, int, int, bool) {
	if e == nil || !e.Live() {
		return PortraitClaim{}, 0, 0, false
	}
	if entry.IsAssistantNote(e.Origin) || entry.IsEphemeral(e) {
		return PortraitClaim{}, 0, 0, false
	}
	// Never include other people's cards, world entity facts, or tools/ops runbooks.
	if e.Facet == entry.People || e.Facet == entry.World || e.Facet == entry.Tools || entry.IsOpsRunbookEntry(e) {
		return PortraitClaim{}, 0, 0, false
	}
	if e.Origin == entry.Seed && !entry.On(st.Switches, entry.K21Seeds) {
		return PortraitClaim{}, 0, 0, false
	}
	if e.Domain == entry.Life && st.Onboarding != nil && st.Onboarding.Use == entry.Work {
		return PortraitClaim{}, 0, 0, false
	}

	text := cleanLine(recall.Line(e))
	if text == "" {
		return PortraitClaim{}, 0, 0, false
	}
	// Drop raw contaminated text unless the user explicitly authored/edited it.
	if !entry.IsTrueUserOwned(e) && norm.HasScriptContamination(text, lang) {
		return PortraitClaim{}, 0, 0, false
	}

	guardrail := isAntiMisreadGuardrail(e, text)
	isCogPattern := strings.EqualFold(strings.TrimSpace(e.Type), entry.LedgerKindCognitivePattern)

	// Gate by facet so AI collaboration rules & operational workflows never masquerade as "who I am".
	switch e.Facet {
	case entry.Persona:
		if !guardrail && looksLikeOpsOrCollabRule(text) {
			return PortraitClaim{}, 0, 0, false
		}
	case entry.Interaction:
		if !guardrail && !isCogPattern {
			return PortraitClaim{}, 0, 0, false
		}
	case entry.Workflow:
		if !guardrail && e.MemoryClass != entry.ClassCoreProfile {
			return PortraitClaim{}, 0, 0, false
		}
		if !guardrail && looksLikeOpsOrCollabRule(text) {
			return PortraitClaim{}, 0, 0, false
		}
	case entry.Judgement:
		if looksLikeOpsOrCollabRule(text) {
			return PortraitClaim{}, 0, 0, false
		}
		// Only accept durable/cross-scene or user-authored/direct-statement judgements about thinking/values.
		if !entry.IsTrueUserOwned(e) && !hasDirectSelfStatement(e) && e.Status != entry.Stable {
			return PortraitClaim{}, 0, 0, false
		}
	default:
		return PortraitClaim{}, 0, 0, false
	}

	// Block untrusted agent-only hallucinations (coding agent / dispatched task / meta-dev / legacy S3-only).
	if entry.IsUntrustedAgentOnly(e) {
		return PortraitClaim{}, 0, 0, false
	}

	// Always filter LOW_CONFIDENCE unless explicitly user-owned.
	owned := entry.IsTrueUserOwned(e)
	if !owned && slices.Contains(e.Flags, entry.FlagLowConfidence) {
		return PortraitClaim{}, 0, 0, false
	}

	// Determine Status, SourceKind, Confidence, Priority according to v0.5 §4.3.
	directSelf := hasDirectSelfStatement(e)
	isSeedHyp := e.Origin == entry.Seed && strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustHypothesis)
	isSeedConf := e.Origin == entry.Seed && !isSeedHyp

	var status, sourceKind, confidence string
	var priority int

	switch {
	case isSeedHyp:
		// Historical hypothesis seed: ALWAYS proposed until user clicks confirm (0% auto-confirmed).
		status = entry.PortraitStatusProposed
		sourceKind = SourceSeedHypothesis
		confidence = ConfidenceMedium
		priority = 4
	case owned:
		status = entry.PortraitStatusConfirmed
		if e.User != nil && strings.TrimSpace(e.User.Text) != "" {
			sourceKind = SourceUserEdited
		} else {
			sourceKind = SourceSelfStatement
		}
		confidence = ConfidenceHigh
		priority = 0
	case isSeedConf:
		status = entry.PortraitStatusConfirmed
		sourceKind = SourceSeedConfirmed
		confidence = ConfidenceHigh
		priority = 1
	case guardrail && (e.Status == entry.Stable || directSelf):
		// Pure anti-misread guardrails: confirmed if stable or repeated, proposed if single direct statement.
		if e.Status == entry.Stable || e.Count >= 2 || distinctDaysOf(e) >= 2 {
			status = entry.PortraitStatusConfirmed
			priority = 1
		} else {
			status = entry.PortraitStatusProposed
			priority = 3
		}
		sourceKind = SourceSelfStatement
		confidence = ConfidenceHigh
	case directSelf && !e.Inferred:
		// Key v0.5 rule (§4.3): a single high-confidence direct self-statement (AuthDirectSelfStatement)
		// is NOT killed by entry.IsUnreliableOneOff; it enters "proposed" awaiting 1-click confirmation
		// unless corroborated across >=2 sightings/days or explicitly marked durable / SelfFact.
		days := distinctDaysOf(e)
		if (e.Status == entry.Stable && (e.Count >= 2 || days >= 2)) || (entry.SelfFact(e) && e.Status == entry.Stable) || (slices.Contains(e.Flags, "durable") && e.Status == entry.Stable) {
			status = entry.PortraitStatusConfirmed
			if len(e.Kinds) >= 2 || days >= 2 {
				sourceKind = SourceMultiScene
			} else {
				sourceKind = SourceSelfStatement
			}
			confidence = ConfidenceHigh
			priority = 2
		} else {
			status = entry.PortraitStatusProposed
			sourceKind = SourceSelfStatement
			confidence = ConfidenceHigh
			priority = 3
		}
	default:
		// Non-direct or legacy entries: respect IsUnreliableOneOff and require Stable.
		if entry.IsUnreliableOneOff(e) || e.Status != entry.Stable {
			return PortraitClaim{}, 0, 0, false
		}
		if e.Inferred && e.Count < 2 {
			return PortraitClaim{}, 0, 0, false
		}
		if e.Count >= 2 || entry.SelfFact(e) {
			status = entry.PortraitStatusConfirmed
			sourceKind = SourceMultiScene
			confidence = ConfidenceHigh
			priority = 2
		} else {
			status = entry.PortraitStatusProposed
			sourceKind = SourceSelfStatement
			confidence = ConfidenceMedium
			priority = 4
		}
	}

	cats := effectivePortraitCategories(e, text, guardrail)
	dim := classifyDimension(e, text, guardrail, isCogPattern, cats)
	spec, ok := DimSpecOf(dim)
	if !ok {
		return PortraitClaim{}, 0, 0, false
	}

	// Build quotes for provenance expansion.
	var quotes []PortraitQuote
	for i := len(e.Evidence) - 1; i >= 0 && len(quotes) < MaxQuotesPerClaim; i-- {
		ev := e.Evidence[i]
		q := strings.TrimSpace(st.QuoteOf(ev))
		if q == "" {
			continue
		}
		quotes = append(quotes, PortraitQuote{
			Text:   clipRunes(cleanLine(q), 180),
			Ref:    ev.Ref,
			Day:    ev.Day,
			Source: ev.Source,
		})
	}

	updated := e.Last
	if updated == "" {
		updated = e.Updated
	}

	cl := PortraitClaim{
		ID:              ClaimID(dim, text),
		Dimension:       dim,
		Text:            clipRunes(text, 180),
		Status:          status,
		SourceKind:      sourceKind,
		Confidence:      confidence,
		GuardrailExempt: spec.Group == GroupGuardrails,
		Categories:      cats,
		OriginSpace:     e.OriginSpace,
		EvidenceIDs:     []string{e.ID},
		Subjects:        collectSubjects(e, dim),
		Quotes:          quotes,
		UserEdit:        e.User,
		UpdatedAt:       updated,
	}
	enforceClaimInvariants(&cl, spec)
	weight := max(e.Count, 1)*10 + len(e.Kinds)*5
	if e.Pinned {
		weight += 500
	}
	return cl, priority, weight, true
}

func claimFromLedgerItem(lr entry.ResidentLedgerItem, lang string) (PortraitClaim, int, int, bool) {
	if lr.Status == entry.LedgerStatusDemoted || lr.Status == entry.LedgerStatusRetired {
		return PortraitClaim{}, 0, 0, false
	}
	text := cleanLine(lr.EffectiveText())
	if text == "" {
		return PortraitClaim{}, 0, 0, false
	}
	if !lr.UserEdited && norm.HasScriptContamination(text, lang) {
		return PortraitClaim{}, 0, 0, false
	}

	var dim string
	switch lr.Kind {
	case entry.LedgerKindGuardrail:
		dim = entry.PortraitDimGuardrails
	case entry.LedgerKindCognitivePattern:
		if len(lr.Categories) > 0 || looksLikeOpsOrCollabRule(text) {
			return PortraitClaim{}, 0, 0, false
		}
		dim = entry.PortraitDimCommunicationCognition
	default:
		// Ordinary collaboration rules ("rule") stay in ledger-state.json, never in portrait.json.
		return PortraitClaim{}, 0, 0, false
	}

	status := entry.PortraitStatusConfirmed
	confidence := ConfidenceHigh
	priority := 1
	if lr.Status == entry.LedgerStatusProposed {
		status = entry.PortraitStatusProposed
		confidence = ConfidenceMedium
		priority = 3
	}
	spec, _ := DimSpecOf(dim)
	evIDs := slices.Clone(lr.CoveredIDs)
	if lr.ID != "" && !slices.Contains(evIDs, lr.ID) {
		evIDs = append([]string{lr.ID}, evIDs...)
	}
	cl := PortraitClaim{
		ID:              ClaimID(dim, text),
		Dimension:       dim,
		Text:            clipRunes(text, 180),
		Status:          status,
		SourceKind:      SourceLedgerSynced,
		Confidence:      confidence,
		GuardrailExempt: dim == entry.PortraitDimGuardrails,
		EvidenceIDs:     evIDs,
		Subjects:        slices.Clone(lr.Subjects),
		UpdatedAt:       lr.LastEvidenceAt,
	}
	if lr.UserEdited {
		cl.SourceKind = SourceUserEdited
		cl.UserEdit = &entry.UserEdit{Text: text, At: lr.LastEvidenceAt}
	}
	enforceClaimInvariants(&cl, spec)
	weight := max(lr.EvidenceCount, 1)*10 + lr.ViolationCount*15
	if lr.Status == entry.LedgerStatusHard {
		weight += 200
	}
	return cl, priority, weight, true
}

func classifyDimension(e *entry.Entry, text string, guardrail, isCogPattern bool, cats []string) string {
	// 1. Pinned anti-misread guardrails always take guardrails.
	if guardrail {
		return entry.PortraitDimGuardrails
	}
	// 2. Sensitive categories strictly route into the 4 controlled private dimensions (never general dims).
	if len(cats) > 0 {
		switch {
		case slices.Contains(cats, entry.CatHealth):
			return entry.PortraitDimHealthLifestyle
		case slices.Contains(cats, entry.CatFinance), slices.Contains(cats, entry.CatLegalID):
			return entry.PortraitDimFinanceLegal
		case slices.Contains(cats, entry.CatRelationships):
			return entry.PortraitDimRelationshipsFamily
		case slices.Contains(cats, entry.CatEmotion):
			return entry.PortraitDimEmotionStress
		}
	}
	// 3. Explicit dimension hint on Seed or Entry.Type.
	if e.Seed != nil && IsGeneralDim(e.Seed.Category) {
		return strings.ToLower(strings.TrimSpace(e.Seed.Category))
	}
	t := strings.ToLower(strings.TrimSpace(e.Type))
	if IsGeneralDim(t) {
		return t
	}
	if isCogPattern {
		return entry.PortraitDimCommunicationCognition
	}

	// 4. Structured type / leverage dimension signals.
	switch t {
	case "role", "responsibility", "situation", "current_work", "current_focus", "goal", "background", "identity", "stage",
		"角色", "职位", "职责", "处境", "在做的事", "目标", "背景", "转型":
		return entry.PortraitDimIdentityStage
	case "value", "values", "belief", "beliefs", "priority", "tradeoff", "价值观", "信念", "取舍":
		return entry.PortraitDimValuesBeliefs
	case "decision", "thinking", "judgement", "mental_model", "思维", "决策", "判断":
		return entry.PortraitDimThinkingDecision
	case "communication", "cognition", "expression", "沟通", "认知", "表达":
		return entry.PortraitDimCommunicationCognition
	case "interest", "interests", "hobby", "hobbies", "lifestyle", "non_work", "兴趣", "爱好", "非工作":
		return entry.PortraitDimNonWorkInterests
	}
	if e.Leverage != nil {
		switch strings.ToLower(strings.TrimSpace(e.Leverage.Dimension)) {
		case "communication", "attention", "reaction":
			return entry.PortraitDimCommunicationCognition
		case "decision", "thinking":
			return entry.PortraitDimThinkingDecision
		}
	}
	if e.Facet == entry.Judgement {
		if valuesBeliefsRe.MatchString(text) {
			return entry.PortraitDimValuesBeliefs
		}
		return entry.PortraitDimThinkingDecision
	}

	// 5. Textual keyword classification across the 5 general dimensions.
	switch {
	case nonWorkInterestsRe.MatchString(text) || e.Domain == entry.Life:
		if valuesBeliefsRe.MatchString(text) && !nonWorkInterestsRe.MatchString(text) {
			return entry.PortraitDimValuesBeliefs
		}
		return entry.PortraitDimNonWorkInterests
	case valuesBeliefsRe.MatchString(text):
		return entry.PortraitDimValuesBeliefs
	case thinkingDecisionRe.MatchString(text):
		return entry.PortraitDimThinkingDecision
	case commCognitionRe.MatchString(text):
		return entry.PortraitDimCommunicationCognition
	case identityStageRe.MatchString(text):
		return entry.PortraitDimIdentityStage
	default:
		if entry.SelfFact(e) {
			return entry.PortraitDimIdentityStage
		}
		return entry.PortraitDimIdentityStage
	}
}

func collectSubjects(e *entry.Entry, dim string) []string {
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		for _, p := range []string{"project:", "person:", "system:", "object:"} {
			s = strings.TrimPrefix(s, p)
		}
		s = strings.TrimSpace(s)
		if s == "" || len(out) >= 8 || slices.Contains(out, s) {
			return
		}
		out = append(out, clipRunes(s, 36))
	}
	if e != nil {
		add(e.Object)
		for _, sc := range e.Scopes {
			if sc.Kind != entry.ScopeGlobal {
				add(sc.Name)
			}
		}
	}
	if spec, ok := DimSpecOf(dim); ok {
		add(spec.TitleZH)
	}
	return out
}

func buildSectionSummary(sec *DimensionSection, zh bool) string {
	var parts []string
	for _, cl := range sec.Claims {
		if cl.Status != entry.PortraitStatusConfirmed {
			continue
		}
		t := strings.TrimRight(cl.Shown(), "。.;；")
		if t != "" {
			parts = append(parts, t)
		}
		if len(parts) >= 3 {
			break
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if zh {
		return strings.Join(parts, "；") + "。"
	}
	return strings.Join(parts, "; ") + "."
}

// buildDeterministicBioOverview builds a 3–5 sentence "who I am" overview strictly from confirmed claims
// in the 5 general dimensions (never sensitive dimensions, never proposed/rejected claims, never ops/collab rules).
func buildDeterministicBioOverview(p *Portrait, zh bool) string {
	var sentences []string
	for _, dim := range GeneralDims {
		sec, ok := p.Section(dim)
		if !ok {
			continue
		}
		var picked []string
		for _, cl := range sec.Claims {
			if cl.Status != entry.PortraitStatusConfirmed || len(cl.Categories) > 0 {
				continue
			}
			txt := strings.TrimRight(cl.Shown(), "。.;；")
			if txt == "" || looksLikeOpsOrCollabRule(txt) {
				continue
			}
			picked = append(picked, txt)
			if len(picked) >= 2 {
				break
			}
		}
		if len(picked) == 0 {
			continue
		}
		if zh {
			sentences = append(sentences, strings.Join(picked, "，")+"。")
		} else {
			sentences = append(sentences, strings.Join(picked, "; ")+".")
		}
		if len(sentences) >= 5 {
			break
		}
	}
	if len(sentences) == 0 {
		return ""
	}
	if zh {
		return strings.Join(sentences, "")
	}
	return strings.Join(sentences, " ")
}

func computeBasisHash(lang string, claims []PortraitClaim) string {
	sorted := slices.Clone(claims)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	h := sha1.New()
	fmt.Fprintf(h, "v%d|%s\n", CurrentVersion, lang)
	for _, cl := range sorted {
		fmt.Fprintf(h, "%s|%s|%s|%v|%s|%s\n", cl.ID, cl.Dimension, cl.Status, cl.GuardrailExempt, strings.Join(cl.Categories, ","), cl.Shown())
	}
	return hex.EncodeToString(h.Sum(nil))
}

func isChinese(lang string) bool {
	l := strings.ToLower(strings.TrimSpace(lang))
	return l == "" || strings.HasPrefix(l, "zh")
}

func cleanLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	return s
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
