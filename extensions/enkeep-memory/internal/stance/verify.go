package stance

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

// ErrNoAllowedModel is returned by SanitizeNoGPTRoute when no permitted
// non-GPT model remains after stripping forbidden OpenAI/GPT models.
var ErrNoAllowedModel = errors.New("stance extraction route has no allowed non-GPT model")

// DefaultNoGPTRoute returns the default permitted route for stance extraction:
// Gemini Flash primary, Claude Sonnet long fallback, Claude Haiku short fallback.
func DefaultNoGPTRoute() *model.Route {
	return &model.Route{
		Primary:   []string{"gemini-2.5-flash"},
		Long:      "claude-sonnet-5-5",
		Short:     "claude-haiku-5-5",
		LongAbove: 16000,
		Timeout:   180,
	}
}

var forbiddenReasoningModelRe = regexp.MustCompile(`(^|[/._:-])(o1|o3|o4)($|[/._:-])`)

// IsForbiddenGPTModel reports whether modelName refers to any GPT / OpenAI /
// Codex / o1 / o3 / o4 model that must never be invoked by the stance layer.
func IsForbiddenGPTModel(modelName string) bool {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if s == "" {
		return false
	}
	// Strip optional effort or tag suffixes separated by spaces.
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		s = s[:idx]
	}
	for _, sub := range []string{"gpt", "openai", "codex", "chatgpt"} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	if forbiddenReasoningModelRe.MatchString(s) {
		return true
	}
	return false
}

// SanitizeNoGPTModels removes any forbidden GPT/OpenAI/o1/o3/o4/codex entries
// from models, returning (allowed, stripped, err). Returns ErrNoAllowedModel
// when no permitted model remains.
func SanitizeNoGPTModels(models []string) (allowed []string, stripped []string, err error) {
	seen := make(map[string]bool, len(models))
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if IsForbiddenGPTModel(m) {
			stripped = append(stripped, m)
			continue
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		allowed = append(allowed, m)
	}
	if len(allowed) == 0 {
		return nil, stripped, ErrNoAllowedModel
	}
	return allowed, stripped, nil
}

// SanitizeNoGPTRoute clones rt while hard-stripping every GPT/OpenAI/o1/o3/o4/codex
// model from Primary, Long, Short, and Fallback. It never mutates the input route.
// If any forbidden model is stripped and rt.Logf is set, a warning is logged.
// Returns ErrNoAllowedModel if rt is nil or no allowed model remains after filtering.
func SanitizeNoGPTRoute(rt *model.Route) (*model.Route, error) {
	if rt == nil {
		return nil, ErrNoAllowedModel
	}
	var stripped []string
	filterSlice := func(in []string) []string {
		var out []string
		for _, raw := range in {
			m := strings.TrimSpace(raw)
			if m == "" {
				continue
			}
			if IsForbiddenGPTModel(m) {
				stripped = append(stripped, m)
				continue
			}
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		return out
	}
	filterSingle := func(raw string) string {
		m := strings.TrimSpace(raw)
		if m == "" {
			return ""
		}
		if IsForbiddenGPTModel(m) {
			stripped = append(stripped, m)
			return ""
		}
		return m
	}

	out := &model.Route{
		Primary:   filterSlice(rt.Primary),
		Long:      filterSingle(rt.Long),
		Short:     filterSingle(rt.Short),
		Fallback:  filterSlice(rt.Fallback),
		LongAbove: rt.LongAbove,
		Timeout:   rt.Timeout,
		Stats:     rt.Stats,
		Logf:      rt.Logf,
		Now:       rt.Now,
	}
	if len(stripped) > 0 && rt.Logf != nil {
		rt.Logf("enkeep-memory: stance route stripped forbidden model(s): %s", strings.Join(stripped, ", "))
	}
	if !out.Enabled() && out.Long == "" && out.Short == "" && len(out.Primary) == 0 && len(out.Fallback) == 0 {
		return nil, fmt.Errorf("%w (stripped %d forbidden model(s))", ErrNoAllowedModel, len(stripped))
	}
	// If Short was stripped while Long or Fallback survived, backfill Short from
	// Fallback/Long so short-call routing remains enabled.
	if len(out.Primary) == 0 && out.Short == "" {
		if len(out.Fallback) > 0 {
			out.Short = out.Fallback[0]
		} else if out.Long != "" {
			out.Short = out.Long
		}
	}
	if len(out.Primary) == 0 && out.Long == "" && out.Short != "" {
		out.Long = out.Short
	}
	if !out.Enabled() {
		return nil, fmt.Errorf("%w (stripped %d forbidden model(s))", ErrNoAllowedModel, len(stripped))
	}
	return out, nil
}

// RouteChainForEstimate resolves the ordered non-GPT candidate chain for a call
// of estTokens using a filtered copy of rt.
func RouteChainForEstimate(rt *model.Route, estTokens int) ([]string, error) {
	clean, err := SanitizeNoGPTRoute(rt)
	if err != nil {
		return nil, err
	}
	var chain []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || IsForbiddenGPTModel(m) || slices.Contains(chain, m) || len(chain) >= 8 {
			return
		}
		chain = append(chain, m)
	}
	for _, m := range clean.Primary {
		add(m)
	}
	if clean.Size(estTokens) == model.SizeLong {
		add(clean.Long)
		add(clean.Short)
	} else {
		add(clean.Short)
		add(clean.Long)
	}
	for _, m := range clean.Fallback {
		add(m)
	}
	if len(chain) == 0 {
		return nil, ErrNoAllowedModel
	}
	return chain, nil
}

// ValidateAndClassify enforces the three generic anti-mixing and speaker-verifiability
// gates on a candidate before persistence:
//  1. Reject AI/assistant operational engineering rules (interaction_rule) from
//     entering domain_principle or stance (pure generic mechanism, zero personal vocab).
//  2. Enforce topic/domain anchoring, verifiable source quotes, and reasoning +
//     counterexample/boundary completeness (plus vague personality & paraphrase guards).
//  3. Enforce speaker verifiability: unattributed recaps and secondhand reported
//     speech are strictly downgraded to status="tentative_unverified",
//     confidence="tentative", speaker_verified=false.
func ValidateAndClassify(cand Candidate, src SpeakerContext) (Record, RejectReason) {
	layer := strings.ToLower(strings.TrimSpace(cand.Layer))
	if layer != LayerStance && layer != LayerDomainPrinciple {
		return Record{}, RejectInvalidLayer
	}
	summary := strings.TrimSpace(cand.StanceSummary)
	if summary == "" {
		return Record{}, RejectEmpty
	}
	domain := normalizeDomain(cand.Domain)
	if domain == "" {
		return Record{}, RejectInvalidDomain
	}
	topic := strings.TrimSpace(cand.Topic)
	reasoning := strings.TrimSpace(cand.ReasoningPrinciple)
	counter := strings.TrimSpace(cand.Counterexample)

	// Gate 1: Reject AI/assistant operational rules from mixing into user domain
	// principles or topic stances.
	if IsAIOperationRule(topic, summary, reasoning, counter) {
		return Record{}, RejectAIRule
	}

	// Reject vague personality traits that express no concrete domain judgement or position.
	if isVaguePersonalityStatement(summary, reasoning, counter) {
		return Record{}, RejectVaguePersonality
	}

	// Build and normalize source citations from candidate + SpeakerContext.
	refs := buildCandidateSourceRefs(cand, src)
	if len(refs) == 0 {
		return Record{}, RejectMissingQuote
	}

	// Gate 2: Anchoring and completeness checks.
	projects := mergeUniqueSortedLowerStrings(src.Projects, cand.Projects)
	aliases := mergeUniqueSortedStrings(nil, cand.TopicAliases)
	entities := mergeUniqueSortedStrings(nil, cand.Entities)

	if layer == LayerStance {
		if topic == "" {
			return Record{}, RejectMissingAnchor
		}
		if len(projects) == 0 && len(entities) == 0 && len(aliases) == 0 {
			return Record{}, RejectMissingAnchor
		}
	} else {
		// domain_principle requires explicit domain, reasoning principle, and
		// boundary/counterexample (never bare slogans).
		if strings.TrimSpace(cand.Domain) == "" {
			return Record{}, RejectMissingAnchor
		}
		if reasoning == "" {
			return Record{}, RejectMissingReasoning
		}
		if counter == "" {
			return Record{}, RejectMissingCounterexample
		}
		if topic == "" {
			topic = domain
		}
		if isSingleQuoteParaphrase(summary, refs) {
			return Record{}, RejectParaphrase
		}
	}

	// Gate 3: Speaker verifiability & epistemic downgrade.
	verifiedSelf := false
	for i := range refs {
		if refs[i].SpeakerStatus == SpeakerVerifiedSelf && refs[i].SpeakerVerified {
			verifiedSelf = true
		} else {
			refs[i].SpeakerVerified = false
		}
	}

	status := StatusActive
	confidence := normalizeConfidence(cand.Confidence)
	if !verifiedSelf {
		// Hard rule: unattributed recap or secondhand reported speech may NEVER
		// become active or high/medium confidence.
		status = StatusTentativeUnverified
		confidence = ConfidenceTentative
	} else if confidence == "" {
		if countVerifiedDistinctRefs(refs) >= 2 {
			confidence = ConfidenceHigh
		} else {
			confidence = ConfidenceMedium
		}
	}

	updatedAt := strings.TrimSpace(cand.UpdatedAt)
	if updatedAt == "" {
		updatedAt = strings.TrimSpace(src.UpdatedAt)
	}
	if updatedAt == "" && strings.TrimSpace(src.Day) != "" {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(src.Day)); err == nil {
			updatedAt = t.UTC().Format(time.RFC3339)
		}
	}
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	originSpace := strings.TrimSpace(cand.OriginSpace)
	if originSpace == "" {
		originSpace = strings.TrimSpace(src.OriginSpace)
	}

	where := cand.Where.Clone()
	if where == nil {
		where = deriveDefaultWhere(projects, originSpace)
	} else {
		where = sanitizeWhereHint(where)
	}

	rec := Record{
		ID:                 DeterministicID(layer, domain, topic, summary),
		Layer:              layer,
		Domain:             domain,
		Topic:              topic,
		TopicAliases:       aliases,
		Projects:           projects,
		Entities:           entities,
		StanceSummary:      summary,
		ReasoningPrinciple: reasoning,
		Counterexample:     counter,
		SourceRefs:         refs,
		UpdatedAt:          updatedAt,
		Confidence:         confidence,
		Status:             status,
		Supersedes:         strings.TrimSpace(cand.Supersedes),
		OriginSpace:        originSpace,
		Where:              where,
	}
	normalizeRecordSlices(&rec)
	return rec, RejectNone
}

// IsAIOperationRule reports whether a candidate describes an operational rule
// constraining how an AI assistant/agent operates (tool calls, plugins, prompts,
// reply formatting, context compaction, model routing, or coding/CI habits)
// rather than the user's domain judgement or topic stance.
func IsAIOperationRule(topic, summary, reasoning, counter string) bool {
	combined := strings.ToLower(strings.TrimSpace(topic + " " + summary + " " + reasoning))
	if combined == "" {
		return false
	}
	sumLower := strings.ToLower(strings.TrimSpace(summary))

	// 1. Explicit AI/assistant/agent actor directives in the summary.
	aiActorsEN := []string{
		"the assistant ", "assistant should", "assistant must", "assistant may not", "assistant cannot", "assistant never",
		"the ai ", "ai should", "ai must", "ai may not", "ai never", "ai cannot",
		"the agent ", "agent should", "agent must", "agent may not", "agent never",
		"the copilot ", "copilot should", "copilot must",
		"the bot ", "bot should", "bot must",
		"when replying to the user", "before answering the user", "in every reply", "in assistant replies",
	}
	for _, p := range aiActorsEN {
		if strings.Contains(sumLower, p) {
			return true
		}
	}
	aiActorsZH := []string{
		"助手必须", "助手应", "助手不得", "助手不要", "助手不能", "助手先", "助手汇报", "助手回复", "助手回答",
		"ai必须", "ai应", "ai不得", "ai不要", "ai不能", "ai在", "给ai",
		"代理必须", "代理应", "代理不得", "代理不要", "智能体必须", "智能体应", "智能体不得",
	}
	for _, p := range aiActorsZH {
		if strings.Contains(sumLower, p) {
			return true
		}
	}

	// 2. Assistant/agent engineering, tooling, plugin, prompt, memory, or routing rules.
	aiOpsSignals := []string{
		// English generic assistant/tooling operation signals
		"plugin marketplace", "plugin market", "extension marketplace", "mcp server", "mcp tool",
		"tool call", "tool calling", "tool consolidation", "consolidate tools", "replace existing tools",
		"system prompt", "prompt template", "context compaction", "context compression",
		"standing memory", "memory injection", "memory extension", "memory recall",
		"model routing", "model selection policy", "fallback model", "llm routing", "token budget",
		"reply format", "response format", "formatting replies", "report format",
		"shrink the user's goal", "narrow the user's goal", "set the agenda for the user",
		"without asking the user", "ask user question", "git commit message", "draft pull request",
		"ci gate", "unit test suite", "code review checklist", "run tests before",
		// Chinese generic assistant/tooling operation signals
		"插件市场", "插件化接入", "扩展接入", "工具整合", "工具替换", "合并工具", "工具调用",
		"提示词", "系统提示", "上下文压缩", "常驻记忆", "记忆注入", "记忆召回",
		"模型路由", "选模型策略", "模型选型", "回退模型", "回复格式", "汇报格式",
		"缩小目标", "替用户定议题", "擅自改范围", "提交信息", "跑单测", "集成检查",
	}
	for _, sig := range aiOpsSignals {
		if strings.Contains(combined, sig) {
			return true
		}
	}

	// 3. Combination check: mentions assistant/agent/ai/prompt/plugin/tool alongside
	// a behavioural imperative ("always", "never", "must", "should", "do not", "优先", "禁止", "不得", "必须").
	hasActorOrSurface := containsAnyWord(combined,
		"assistant", "agent", "copilot", "chatbot", "plugin", "extension", "prompt", "mcp",
		"助手", "智能体", "插件", "扩展", "提示词",
	)
	if hasActorOrSurface {
		hasDirective := containsAnySubstring(sumLower,
			"must", "should", "never", "always", "do not", "don't", "avoid", "prefer", "format", "report", "reply", "invoke", "route",
			"必须", "应该", "不得", "不要", "禁止", "优先", "先问", "先查", "汇报", "回复", "调用", "接入",
		)
		if hasDirective {
			return true
		}
	}
	return false
}

func containsAnySubstring(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func containsAnyWord(s string, words ...string) bool {
	for _, w := range words {
		if isASCIIWord(w) {
			if hasASCIIWord(s, w) {
				return true
			}
		} else if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func isASCIIWord(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 128 {
			return false
		}
	}
	return true
}

func hasASCIIWord(s, word string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], word)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(word)
		leftOK := pos == 0 || !isASCIIAlphaNum(s[pos-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isVaguePersonalityStatement(summary, reasoning, counter string) bool {
	if reasoning != "" || counter != "" {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(summary))
	if len([]rune(low)) > 40 {
		return false
	}
	vague := []string{
		"user is pragmatic", "user is careful", "user is detail-oriented",
		"user prefers simplicity", "owner is pragmatic", "owner is cautious",
		"用户偏务实", "用户比较务实", "用户注重细节", "用户比较谨慎", "用户追求简单",
	}
	for _, v := range vague {
		if strings.Contains(low, v) {
			return true
		}
	}
	return false
}

func buildCandidateSourceRefs(cand Candidate, src SpeakerContext) []SourceRef {
	var raw []SourceRef
	if len(cand.SourceRefs) > 0 {
		raw = append(raw, cand.SourceRefs...)
	} else if q := strings.TrimSpace(cand.Quote); q != "" {
		loc := strings.TrimSpace(cand.Locator)
		if loc == "" {
			loc = strings.TrimSpace(src.Locator)
		}
		raw = append(raw, SourceRef{
			Source:          strings.TrimSpace(src.Source),
			Ref:             strings.TrimSpace(src.Ref),
			Day:             strings.TrimSpace(src.Day),
			Locator:         loc,
			Quote:           q,
			SpeakerStatus:   src.SpeakerStatus,
			SpeakerVerified: src.SpeakerVerified,
			StaleFetchedAt:  strings.TrimSpace(src.StaleFetchedAt),
		})
	}
	if len(raw) == 0 {
		return nil
	}
	out := make([]SourceRef, 0, len(raw))
	for _, r := range raw {
		if r.Source == "" {
			r.Source = strings.TrimSpace(src.Source)
		}
		if r.Ref == "" {
			r.Ref = strings.TrimSpace(src.Ref)
		}
		if r.Day == "" {
			r.Day = strings.TrimSpace(src.Day)
		}
		if r.Locator == "" {
			r.Locator = strings.TrimSpace(src.Locator)
		}
		if r.StaleFetchedAt == "" {
			r.StaleFetchedAt = strings.TrimSpace(src.StaleFetchedAt)
		}
		r.Quote = strings.TrimSpace(r.Quote)
		if r.Quote == "" || r.Ref == "" {
			continue
		}
		// Enforce SpeakerContext ceiling: if the unit context itself is unverified
		// recap or reported, an extracted candidate cannot self-upgrade to verified_self.
		effStatus := normalizeSpeakerStatus(r.SpeakerStatus)
		ctxStatus := normalizeSpeakerStatus(src.SpeakerStatus)
		if ctxStatus == SpeakerUnverifiedRecap || ctxStatus == SpeakerReported {
			effStatus = ctxStatus
		} else if effStatus == "" {
			effStatus = ctxStatus
		}
		if effStatus == "" {
			effStatus = SpeakerUnverifiedRecap
		}
		r.SpeakerStatus = effStatus
		r.SpeakerVerified = effStatus == SpeakerVerifiedSelf && (src.SpeakerStatus == "" || src.SpeakerVerified)
		if r.SpeakerVerified && len(src.OwnerLines) > 0 && !quoteMatchesAnyOwnerLine(r.Quote, src.OwnerLines) {
			// In a multi-speaker unit, a quote not matching any verified owner line
			// must never pass as verified_self.
			r.SpeakerStatus = SpeakerReported
			r.SpeakerVerified = false
		}
		out = append(out, r)
	}
	return mergeSourceRefs(nil, out)
}

func quoteMatchesAnyOwnerLine(quote string, ownerLines []string) bool {
	qn := normalizeMatchRunes(quote)
	if len(qn) < 4 {
		return false
	}
	for _, line := range ownerLines {
		ln := normalizeMatchRunes(line)
		if ln != "" && strings.Contains(ln, qn) {
			return true
		}
	}
	return false
}

func normalizeMatchRunes(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeSpeakerStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SpeakerVerifiedSelf:
		return SpeakerVerifiedSelf
	case SpeakerUnverifiedRecap:
		return SpeakerUnverifiedRecap
	case SpeakerReported:
		return SpeakerReported
	default:
		return ""
	}
}

func normalizeConfidence(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case ConfidenceHigh:
		return ConfidenceHigh
	case ConfidenceMedium:
		return ConfidenceMedium
	case ConfidenceTentative:
		return ConfidenceTentative
	default:
		return ""
	}
}

func deriveDefaultWhere(projects []string, originSpace string) *WhereHint {
	var places []WherePlace
	for _, p := range projects {
		if slug := strings.ToLower(strings.TrimSpace(p)); slug != "" {
			places = append(places, WherePlace{Kind: PlaceKindProject, ID: slug})
		}
	}
	if sp := strings.ToLower(strings.TrimSpace(originSpace)); sp != "" {
		places = append(places, WherePlace{Kind: PlaceKindSpace, ID: sp})
	}
	if len(places) > 0 {
		sortWherePlaces(places)
		return &WhereHint{
			Mode:   WhereModeLimited,
			Places: places,
		}
	}
	return &WhereHint{Mode: WhereModeAny}
}

func sanitizeWhereHint(w *WhereHint) *WhereHint {
	if w == nil {
		return nil
	}
	out := &WhereHint{
		Mode:      strings.ToLower(strings.TrimSpace(w.Mode)),
		Executors: validExecutors(w.Executors),
	}
	switch out.Mode {
	case WhereModeAny, WhereModeLimited, WhereModeUnstated:
	default:
		if len(w.Places) > 0 {
			out.Mode = WhereModeLimited
		} else {
			out.Mode = WhereModeAny
		}
	}
	filterPlaces := func(in []WherePlace) []WherePlace {
		var res []WherePlace
		for _, pl := range in {
			k := strings.ToLower(strings.TrimSpace(pl.Kind))
			id := strings.TrimSpace(pl.ID)
			if id == "" {
				continue
			}
			switch k {
			case PlaceKindSystem, PlaceKindSpace, PlaceKindProject, PlaceKindTask:
				res = append(res, WherePlace{Kind: k, ID: id, Name: strings.TrimSpace(pl.Name)})
			}
		}
		sortWherePlaces(res)
		return res
	}
	out.Places = filterPlaces(w.Places)
	out.Excluded = filterPlaces(w.Excluded)
	out.Reincluded = filterPlaces(w.Reincluded)
	if out.Mode == WhereModeLimited && len(out.Places) == 0 {
		out.Mode = WhereModeAny
	}
	return out
}

// isSingleQuoteParaphrase flags domain_principle summaries that merely copy a
// single raw quote almost verbatim (character-bigram Jaccard >= 0.90) without
// stating a generalized principle.
func isSingleQuoteParaphrase(summary string, refs []SourceRef) bool {
	if len(refs) != 1 {
		return false
	}
	sb := charBigrams(summary)
	qb := charBigrams(refs[0].Quote)
	if len(sb) < 6 || len(qb) < 6 {
		return false
	}
	inter := 0
	for k := range sb {
		if qb[k] {
			inter++
		}
	}
	union := len(sb) + len(qb) - inter
	if union == 0 {
		return false
	}
	return float64(inter)/float64(union) >= 0.90
}

func charBigrams(s string) map[string]bool {
	var runes []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) < 2 {
		return nil
	}
	out := make(map[string]bool, len(runes)-1)
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = true
	}
	return out
}
