package entry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Trigger wire and compilation bounds (Opus v0.8 final §2.3, §7.2 P0-1/P0-2/P0-3, §7.4 HC-1).
const (
	TriggerSpecVersion          = 1
	MaxTriggerClauses           = 4
	MaxTriggerAll               = 3
	MaxTriggerAny               = 4
	MaxTriggerAnti              = 3
	MinTriggerTermRunes         = 2
	MaxTriggerTermRunes         = 24
	MinTriggerCJKRunes          = 3 // standalone CJK term >= 3 runes; 2-rune CJK only allowed with >=2 All terms
	MaxTriggerWireBytes         = 280
	MaxTriggerBasisAnchorQuotes = 3 // bounded earliest chronological anchor quotes hashed into TriggerSpec.Basis
	MinTriggerPriority          = 0
	MaxTriggerPriority          = 1000

	// TriggerSource* identify how a rule's TriggerSpec was produced (D9: single source per rule, never coexist).
	TriggerSourceModel       = "model"
	TriggerSourceDetFallback = "det_fallback"
	TriggerSourceUser        = "user"

	// TriggerDemote* record why a compiled TriggerSpec was downgraded to recall-only (empty wire triggers).
	TriggerDemoteRateExceeded  = "rate_exceeded"
	TriggerDemoteBudgetCap     = "budget_cap"
	TriggerDemoteNoSpecific    = "no_specific_terms"
	TriggerDemotePopulationCap = "population_cap"
)

// TriggerClause is one conjunctive clause in a rule's DNF trigger specification (HC-1).
// A clause matches when:
//   - len(All) + len(Any) > 0,
//   - every term in All matches the turn text,
//   - if len(Any) > 0, at least one term in Any matches, and
//   - no term in Anti matches.
type TriggerClause struct {
	All  []string `json:"all,omitempty"`
	Any  []string `json:"any,omitempty"`
	Anti []string `json:"anti,omitempty"`
}

// WireTriggerSpec is the compact wire representation exported on memory.entries (HC-1).
// Extension-local metadata (Basis, Source, EstRate, Demoted) is strictly excluded from wire.
type WireTriggerSpec struct {
	V        int             `json:"v"`
	Priority int             `json:"priority"`
	Clauses  []TriggerClause `json:"clauses"`
}

// TriggerSpec is the extension-local persisted DNF trigger specification stored on Entry or LedgerRule.
// Wire export MUST go through ToWire() so local-only metadata never leaks onto the wire and size <= 280 B holds.
type TriggerSpec struct {
	V            int             `json:"v,omitempty"`
	Priority     int             `json:"priority,omitempty"` // 0..1000
	Clauses      []TriggerClause `json:"clauses,omitempty"`  // 1..4 clauses (empty when demoted to recall-only)
	Basis        string          `json:"basis,omitempty"`    // SHA-256 hex digest of as-of rule fields + context quotes
	Source       string          `json:"source,omitempty"`   // "model" | "det_fallback" | "user"
	EstRate      float64         `json:"est_rate,omitempty"` // compile-time historical replay hit rate p̂_i
	Demoted      bool            `json:"demoted,omitempty"`  // downgraded to recall-only by P0-2/P0-3
	DemoteReason string          `json:"demote_reason,omitempty"`
}

// Clone returns a deep copy of c.
func (c TriggerClause) Clone() TriggerClause {
	return TriggerClause{
		All:  slices.Clone(c.All),
		Any:  slices.Clone(c.Any),
		Anti: slices.Clone(c.Anti),
	}
}

// Clone returns a deep copy of s (nil-safe).
func (s *TriggerSpec) Clone() *TriggerSpec {
	if s == nil {
		return nil
	}
	cp := *s
	if s.Clauses != nil {
		cp.Clauses = make([]TriggerClause, len(s.Clauses))
		for i, cl := range s.Clauses {
			cp.Clauses[i] = cl.Clone()
		}
	}
	return &cp
}

// Clone returns a deep copy of w (nil-safe).
func (w *WireTriggerSpec) Clone() *WireTriggerSpec {
	if w == nil {
		return nil
	}
	cp := *w
	if w.Clauses != nil {
		cp.Clauses = make([]TriggerClause, len(w.Clauses))
		for i, cl := range w.Clauses {
			cp.Clauses[i] = cl.Clone()
		}
	}
	return &cp
}

// TriggerBasisFields defines the canonical as-of rule fields hashed into TriggerSpec.Basis (Opus §2.4).
// ExplicitExceptions must ONLY contain user-explicit exceptions grounded in verbatim user quotes (P0-2).
// TriggerQuotes must ONLY contain as-of pre-cutoff local trigger-context excerpts ordered chronologically
// ascending (earliest first, never exported on wire). At most MaxTriggerBasisAnchorQuotes (K=3) earliest
// unique quotes are hashed into Basis so routine post-compilation recurrences do not cause fake Basis drift.
type TriggerBasisFields struct {
	Text               string
	Situation          string
	Object             string
	ExplicitExceptions []string
	TriggerQuotes      []string
}

// ComputeTriggerBasis computes the canonical SHA-256 hex digest of a rule's as-of trigger basis fields:
// stable semantic fields (Text, Situation, Object, ExplicitExceptions) plus at most
// MaxTriggerBasisAnchorQuotes (K=3) earliest chronologically ordered TriggerQuotes.
func ComputeTriggerBasis(f TriggerBasisFields) string {
	normSorted := func(in []string) []string {
		seen := map[string]bool{}
		var out []string
		for _, s := range in {
			s = strings.TrimSpace(s)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
		sort.Strings(out)
		return out
	}
	// Preserve chronological input order while deduplicating and bounding to the earliest K=3 anchors,
	// then sort the bounded set canonically so ties on the same timestamp remain order-independent
	// while quotes beyond K=3 never alter the digest.
	boundAnchorQuotes := func(in []string, limit int) []string {
		seen := map[string]bool{}
		var out []string
		for _, s := range in {
			s = strings.TrimSpace(s)
			if s == "" || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, s)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		sort.Strings(out)
		return out
	}
	excs := normSorted(f.ExplicitExceptions)
	quotes := boundAnchorQuotes(f.TriggerQuotes, MaxTriggerBasisAnchorQuotes)

	h := sha256.New()
	writeField := func(name, val string) {
		fmt.Fprintf(h, "%s=%d:%s\x00", name, len(val), val)
	}
	writeField("text", strings.TrimSpace(f.Text))
	writeField("situation", strings.TrimSpace(f.Situation))
	writeField("object", strings.TrimSpace(f.Object))
	writeField("exceptions", strings.Join(excs, "\x1f"))
	writeField("quotes", strings.Join(quotes, "\x1f"))
	return hex.EncodeToString(h.Sum(nil))
}

// momentWordSet mirrors memsrc.momentWords (Opus §2.1, §2.3 #5).
// Strictly forbidden in det_fallback triggers and rejected as standalone broad triggers.
var momentWordSet = map[string]bool{
	"提问": true, "问用户": true, "ask": true,
	"汇报": true, "report": true,
	"派活": true, "dispatch": true,
	"开工": true, "task": true,
	"回复": true, "reply": true,
	"工具": true, "tool": true,
	"评审": true, "review": true,
}

// triggerFillerWords are low-information linguistic fillers/pronouns rejected in all clause positions.
var triggerFillerWords = map[string]bool{
	// English fillers
	"the": true, "and": true, "for": true, "with": true, "from": true, "that": true, "this": true,
	"these": true, "those": true, "into": true, "onto": true, "over": true, "under": true, "about": true,
	"just": true, "only": true, "also": true, "very": true, "more": true, "most": true, "some": true,
	"any": true, "all": true, "not": true, "but": true, "are": true, "was": true, "were": true,
	"been": true, "being": true, "have": true, "has": true, "had": true, "will": true, "would": true,
	"could": true, "should": true, "can": true, "may": true, "might": true, "must": true, "shall": true,
	"you": true, "your": true, "we": true, "our": true, "they": true, "their": true, "it": true, "its": true,
	"yes": true, "no": true, "ok": true, "okay": true, "please": true, "thanks": true, "thank": true,
	"here": true, "there": true, "when": true, "where": true, "what": true, "which": true, "who": true,
	"how": true, "why": true, "then": true, "than": true, "now": true, "out": true, "off": true,
	"do": true, "does": true, "did": true, "done": true, "be": true, "is": true, "am": true, "to": true,
	"of": true, "in": true, "on": true, "at": true, "by": true, "as": true, "or": true, "if": true,
	"so": true, "up": true, "an": true, "my": true, "me": true, "he": true, "she": true, "his": true, "her": true,
	// Chinese pure fillers / pronouns / vague connectors
	"我们": true, "你们": true, "他们": true, "自己": true, "这个": true, "那个": true, "这些": true, "那些": true,
	"什么": true, "怎么": true, "为什么": true, "可以": true, "需要": true, "应该": true, "已经": true, "还是": true,
	"但是": true, "因为": true, "所以": true, "如果": true, "或者": true, "而且": true, "然后": true, "进行": true,
	"一下": true, "一个": true, "一些": true, "这样": true, "那样": true, "时候": true, "地方": true, "东西": true,
	"事情": true, "情况": true, "方面": true, "这里": true, "那里": true, "之后": true, "之前": true, "时候再": true,
}

// triggerBroadWords are generic single-word scene/topic labels (aligned with Hub genericEntityStopwords + momentWords).
// Forbidden as standalone triggers (len(All)==1 && len(Any)==0, or in Any when len(All)==0), and forbidden in det_fallback.
var triggerBroadWords = map[string]bool{
	// English generic / scene words
	"ai": true, "bot": true, "app": true, "api": true, "cli": true, "dev": true, "ops": true, "web": true,
	"doc": true, "docs": true, "code": true, "data": true, "file": true, "files": true, "item": true, "items": true,
	"list": true, "log": true, "logs": true, "main": true, "mode": true, "name": true, "note": true, "notes": true,
	"page": true, "path": true, "plan": true, "repo": true, "rule": true, "rules": true, "run": true, "runs": true,
	"step": true, "steps": true, "sync": true, "tag": true, "tags": true, "task": true, "tasks": true,
	"team": true, "test": true, "tests": true, "text": true, "time": true, "todo": true, "todos": true,
	"tool": true, "tools": true, "type": true, "user": true, "users": true, "work": true, "chat": true,
	"chats": true, "check": true, "build": true, "fix": true, "bug": true, "bugs": true, "issue": true,
	"issues": true, "error": true, "errors": true, "help": true, "info": true, "make": true, "need": true,
	"read": true, "write": true, "start": true, "stop": true, "open": true, "close": true, "send": true,
	"show": true, "find": true, "keep": true, "move": true, "change": true, "update": true, "create": true,
	"delete": true, "remove": true, "status": true, "result": true, "report": true, "review": true,
	"reply": true, "ask": true, "dispatch": true, "config": true, "system": true, "model": true, "server": true,
	"service": true, "project": true, "memory": true, "agent": true, "session": true, "script": true,
	"version": true, "deploy": true, "debug": true, "summary": true, "message": true, "context": true,
	"default": true, "general": true, "global": true, "local": true, "other": true, "current": true,
	// Chinese generic & scene words (aligned with Hub genericEntityStopwords + momentWords)
	"任务": true, "测试": true, "文档": true, "系统": true, "模型": true, "配置": true, "工具": true,
	"方案": true, "实验": true, "报告": true, "笔记": true, "项目": true, "助手": true, "对话": true,
	"记忆": true, "平台": true, "代码": true, "开发": true, "部署": true, "发布": true, "问题": true,
	"修复": true, "需求": true, "计划": true, "日志": true, "数据": true, "文件": true, "目录": true,
	"脚本": true, "接口": true, "服务": true, "版本": true, "用户": true, "工作": true, "沟通": true,
	"协作": true, "汇报": true, "提问": true, "问用户": true, "派活": true, "评审": true, "验收": true, "开工": true,
	"回复": true, "排期": true, "门禁": true, "待办": true, "设置": true, "消息": true, "通知": true,
	"提醒": true, "摘要": true, "总结": true, "规则": true, "规矩": true, "原则": true, "策略": true,
	"状态": true, "进展": true, "结果": true, "决定": true, "决策": true, "背景": true, "信息": true,
	"内容": true, "方式": true, "流程": true, "时间": true, "今天": true, "明天": true, "昨天": true,
	"最近": true, "现在": true, "所有": true, "全部": true, "通用": true, "全局": true, "默认": true,
	"其他": true, "个人": true, "主要": true, "基础": true, "核心": true, "用户侧写": true,
	"处理方式": true, "注意事项": true, "一般情况": true, "日常工作": true, "默认判断": true,
}

// IsMomentWord reports whether raw matches one of the broad scene momentWords (case-insensitive).
func IsMomentWord(raw string) bool {
	return momentWordSet[strings.ToLower(NormalizeTriggerTerm(raw))]
}

// IsTriggerFillerWord reports whether raw is a pure linguistic filler/stopword rejected in all positions.
func IsTriggerFillerWord(raw string) bool {
	return triggerFillerWords[strings.ToLower(NormalizeTriggerTerm(raw))]
}

// IsGenericTriggerStopword reports whether raw is a broad/generic scene or stopword unsuitable as a standalone
// trigger or det_fallback term.
func IsGenericTriggerStopword(raw string) bool {
	norm := strings.ToLower(NormalizeTriggerTerm(raw))
	return norm == "" || triggerFillerWords[norm] || triggerBroadWords[norm] || momentWordSet[norm]
}

// NormalizeTriggerTerm trims and collapses whitespace in a candidate trigger term.
func NormalizeTriggerTerm(raw string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
}

// IsASCIIString reports whether every byte in s is ASCII (< 0x80).
func IsASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func isASCIIAlnumByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func hasAnyLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

// MatchASCIIWholeWord reports whether termLower occurs in textLower with non-alphanumeric boundaries on both sides.
func MatchASCIIWholeWord(textLower, termLower string) bool {
	if termLower == "" || len(termLower) > len(textLower) {
		return false
	}
	start := 0
	for {
		idx := strings.Index(textLower[start:], termLower)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(termLower)
		leftOK := pos == 0 || !isASCIIAlnumByte(textLower[pos-1])
		rightOK := end == len(textLower) || !isASCIIAlnumByte(textLower[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

// TriggerTermMatches applies Opus §2.3 #4 / HC-2 matching semantics against already-lowercased turn text:
//   - ASCII terms: case-insensitive whole-word match
//   - Non-ASCII / CJK terms: case-insensitive substring match
func TriggerTermMatches(textLower, rawTerm string) bool {
	termLower := strings.ToLower(NormalizeTriggerTerm(rawTerm))
	if termLower == "" || textLower == "" {
		return false
	}
	if IsASCIIString(termLower) {
		return MatchASCIIWholeWord(textLower, termLower)
	}
	return strings.Contains(textLower, termLower)
}

// EvalTriggerClause evaluates one conjunctive clause (All AND optional Any AND NOT Anti) against lowercased text.
func EvalTriggerClause(textLower string, c TriggerClause) bool {
	hasPositive := false
	for _, t := range c.All {
		if NormalizeTriggerTerm(t) == "" {
			continue
		}
		hasPositive = true
		if !TriggerTermMatches(textLower, t) {
			return false
		}
	}
	hasAny := false
	anyMatched := false
	for _, t := range c.Any {
		if NormalizeTriggerTerm(t) == "" {
			continue
		}
		hasPositive = true
		hasAny = true
		if TriggerTermMatches(textLower, t) {
			anyMatched = true
			break
		}
	}
	if !hasPositive || (hasAny && !anyMatched) {
		return false
	}
	for _, t := range c.Anti {
		if NormalizeTriggerTerm(t) == "" {
			continue
		}
		if TriggerTermMatches(textLower, t) {
			return false
		}
	}
	return true
}

// EvalTriggerClauses evaluates a DNF slice of clauses against a raw user turn text.
func EvalTriggerClauses(text string, clauses []TriggerClause) bool {
	if len(clauses) == 0 {
		return false
	}
	textLower := strings.ToLower(strings.TrimSpace(text))
	if textLower == "" {
		return false
	}
	return EvalTriggerClausesLower(textLower, clauses)
}

// EvalTriggerClausesLower evaluates a DNF slice of clauses against pre-lowercased turn text.
func EvalTriggerClausesLower(textLower string, clauses []TriggerClause) bool {
	if len(clauses) == 0 || textLower == "" {
		return false
	}
	for _, cl := range clauses {
		if EvalTriggerClause(textLower, cl) {
			return true
		}
	}
	return false
}

// EvalTriggerSpec evaluates a persisted TriggerSpec against a raw user turn text.
// Demoted specs or specs without clauses never match.
func EvalTriggerSpec(text string, spec TriggerSpec) bool {
	if spec.Demoted || len(spec.Clauses) == 0 {
		return false
	}
	return EvalTriggerClauses(text, spec.Clauses)
}

// EvalWireTriggerSpec evaluates a wire WireTriggerSpec against a raw user turn text.
func EvalWireTriggerSpec(text string, spec *WireTriggerSpec) bool {
	if spec == nil || len(spec.Clauses) == 0 {
		return false
	}
	return EvalTriggerClauses(text, spec.Clauses)
}

// TriggerSanitizeOptions controls compile-time / wire-time clause validation (P0-2 & HC-1).
type TriggerSanitizeOptions struct {
	// ForbidMomentWords enforces the det_fallback hard rule: zero momentWords or broad stopwords in any slot.
	ForbidMomentWords bool
	// AllowAnti, when false, strips all Anti terms (used when a rule has no user-explicit exceptions).
	AllowAnti bool
	// AllowedAntiGrounds, when non-empty (and AllowAnti=true), requires every Anti term to be grounded in
	// at least one user-explicit exception text (case-insensitive substring / ASCII whole-word check).
	AllowedAntiGrounds []string
}

func basicValidTerm(raw string, forbidBroad bool) (string, bool) {
	t := NormalizeTriggerTerm(raw)
	if t == "" {
		return "", false
	}
	n := utf8.RuneCountInString(t)
	if n < MinTriggerTermRunes || n > MaxTriggerTermRunes {
		return "", false
	}
	if !hasAnyLetter(t) {
		return "", false
	}
	low := strings.ToLower(t)
	if triggerFillerWords[low] {
		return "", false
	}
	if forbidBroad && (momentWordSet[low] || triggerBroadWords[low]) {
		return "", false
	}
	return t, true
}

func isShortNonASCIITerm(t string) bool {
	return !IsASCIIString(t) && utf8.RuneCountInString(t) < MinTriggerCJKRunes
}

func antiGroundedIn(term string, grounds []string) bool {
	if len(grounds) == 0 {
		return true
	}
	for _, g := range grounds {
		gl := strings.ToLower(strings.TrimSpace(g))
		if gl == "" {
			continue
		}
		if TriggerTermMatches(gl, term) {
			return true
		}
	}
	return false
}

// SanitizeTriggerClause validates and normalizes a single TriggerClause under Opus P0-2 and HC-1 rules:
//   - All[<=3], Any[<=4], Anti[<=3], each term 2..24 runes with at least one letter, deduplicated.
//   - Non-ASCII / CJK terms require >= 3 runes, EXCEPT 2-rune CJK terms are allowed only when len(All) >= 2.
//   - Standalone broad stopwords / momentWords (len(All)==1 && len(Any)==0, or Any when len(All)==0) are rejected.
//   - When opts.ForbidMomentWords is true (det_fallback), momentWords & broad stopwords are rejected in ALL slots.
//   - When opts.AllowAnti is false, Anti is stripped; when AllowedAntiGrounds is set, Anti must be grounded in them.
func SanitizeTriggerClause(c TriggerClause, opts TriggerSanitizeOptions) (TriggerClause, bool) {
	var all []string
	seenAll := map[string]bool{}
	for _, raw := range c.All {
		t, ok := basicValidTerm(raw, opts.ForbidMomentWords)
		if !ok {
			continue
		}
		low := strings.ToLower(t)
		if seenAll[low] {
			continue
		}
		seenAll[low] = true
		all = append(all, t)
		if len(all) >= MaxTriggerAll {
			break
		}
	}

	// Enforce P0-2 CJK >= 3 rule: 2-rune non-ASCII/CJK terms are ONLY permitted in clauses with >= 2 All terms.
	if len(all) < 2 {
		filtered := all[:0]
		for _, t := range all {
			if isShortNonASCIITerm(t) {
				delete(seenAll, strings.ToLower(t))
				continue
			}
			filtered = append(filtered, t)
		}
		all = filtered
	}
	hasTwoAll := len(all) >= 2

	var anyTerms []string
	seenAny := map[string]bool{}
	for _, raw := range c.Any {
		t, ok := basicValidTerm(raw, opts.ForbidMomentWords)
		if !ok {
			continue
		}
		if !hasTwoAll && isShortNonASCIITerm(t) {
			continue
		}
		low := strings.ToLower(t)
		if seenAll[low] || seenAny[low] {
			continue
		}
		// With len(All)==0, every Any term acts as a standalone OR trigger -> reject broad words/momentWords.
		if len(all) == 0 && (momentWordSet[low] || triggerBroadWords[low]) {
			continue
		}
		seenAny[low] = true
		anyTerms = append(anyTerms, t)
		if len(anyTerms) >= MaxTriggerAny {
			break
		}
	}

	// Reject empty positive side or standalone single broad word/momentWord.
	if len(all) == 0 && len(anyTerms) == 0 {
		return TriggerClause{}, false
	}
	if len(all) == 1 && len(anyTerms) == 0 {
		low := strings.ToLower(all[0])
		if momentWordSet[low] || triggerBroadWords[low] {
			return TriggerClause{}, false
		}
	}

	var anti []string
	if opts.AllowAnti {
		seenAnti := map[string]bool{}
		for _, raw := range c.Anti {
			t, ok := basicValidTerm(raw, opts.ForbidMomentWords)
			if !ok {
				continue
			}
			if !hasTwoAll && isShortNonASCIITerm(t) {
				continue
			}
			low := strings.ToLower(t)
			if seenAll[low] || seenAnti[low] {
				continue
			}
			if len(opts.AllowedAntiGrounds) > 0 && !antiGroundedIn(t, opts.AllowedAntiGrounds) {
				continue
			}
			seenAnti[low] = true
			anti = append(anti, t)
			if len(anti) >= MaxTriggerAnti {
				break
			}
		}
	}

	return TriggerClause{
		All:  all,
		Any:  anyTerms,
		Anti: anti,
	}, true
}

// SanitizeTriggerClauses validates, deduplicates, and caps a slice of TriggerClauses (<= MaxTriggerClauses).
func SanitizeTriggerClauses(clauses []TriggerClause, opts TriggerSanitizeOptions) []TriggerClause {
	if len(clauses) == 0 {
		return nil
	}
	var out []TriggerClause
	seen := map[string]bool{}
	for _, cl := range clauses {
		clean, ok := SanitizeTriggerClause(cl, opts)
		if !ok {
			continue
		}
		key := canonicalClauseKey(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, clean)
		if len(out) >= MaxTriggerClauses {
			break
		}
	}
	return out
}

func canonicalClauseKey(c TriggerClause) string {
	normSort := func(xs []string) string {
		if len(xs) == 0 {
			return ""
		}
		cp := make([]string, len(xs))
		for i, x := range xs {
			cp[i] = strings.ToLower(x)
		}
		sort.Strings(cp)
		return strings.Join(cp, "\x1f")
	}
	return normSort(c.All) + "\x1e" + normSort(c.Any) + "\x1e" + normSort(c.Anti)
}

// ClampTriggerPriority clamps p to [MinTriggerPriority, MaxTriggerPriority] (0..1000).
func ClampTriggerPriority(p int) int {
	if p < MinTriggerPriority {
		return MinTriggerPriority
	}
	if p > MaxTriggerPriority {
		return MaxTriggerPriority
	}
	return p
}

// FitWireTriggerSpec enforces the HC-1 <= 280 B JSON size cap on w by trimming trailing clauses or optional
// Any/Anti terms deterministically. Returns nil if no valid clause fits within MaxTriggerWireBytes.
func FitWireTriggerSpec(w *WireTriggerSpec) *WireTriggerSpec {
	if w == nil || len(w.Clauses) == 0 {
		return nil
	}
	cp := w.Clone()
	cp.V = TriggerSpecVersion
	cp.Priority = ClampTriggerPriority(cp.Priority)
	if len(cp.Clauses) > MaxTriggerClauses {
		cp.Clauses = cp.Clauses[:MaxTriggerClauses]
	}

	fits := func() bool {
		b, err := json.Marshal(cp)
		return err == nil && len(b) <= MaxTriggerWireBytes
	}
	if fits() {
		return cp
	}
	// First drop trailing clauses until <= 280 B (keeping at least 1 clause).
	for len(cp.Clauses) > 1 && !fits() {
		cp.Clauses = cp.Clauses[:len(cp.Clauses)-1]
	}
	if fits() {
		return cp
	}
	// If even a single clause exceeds 280 B, trim trailing Anti then optional Any terms.
	cl := &cp.Clauses[0]
	for len(cl.Anti) > 0 && !fits() {
		cl.Anti = cl.Anti[:len(cl.Anti)-1]
	}
	for len(cl.Any) > 0 && !fits() {
		if len(cl.All) == 0 && len(cl.Any) == 1 {
			break
		}
		cl.Any = cl.Any[:len(cl.Any)-1]
	}
	// Re-check standalone broad-word guard if trimming Any reduced All=1, Any=0.
	if len(cl.All) == 1 && len(cl.Any) == 0 {
		low := strings.ToLower(cl.All[0])
		if momentWordSet[low] || triggerBroadWords[low] || isShortNonASCIITerm(cl.All[0]) {
			return nil
		}
	}
	if fits() && (len(cl.All) > 0 || len(cl.Any) > 0) {
		return cp
	}
	return nil
}

// ToWire converts a local persisted TriggerSpec into the compact HC-1 WireTriggerSpec (<= 280 B),
// stripping all extension-local fields (Basis, Source, EstRate, Demoted).
// Returns nil when s is nil, demoted, empty, or fails HC-1/P0-2 validation.
func (s *TriggerSpec) ToWire() *WireTriggerSpec {
	if s == nil || s.Demoted || len(s.Clauses) == 0 {
		return nil
	}
	opts := TriggerSanitizeOptions{
		ForbidMomentWords: s.Source == TriggerSourceDetFallback,
		AllowAnti:         true,
	}
	clean := SanitizeTriggerClauses(s.Clauses, opts)
	if len(clean) == 0 {
		return nil
	}
	return FitWireTriggerSpec(&WireTriggerSpec{
		V:        TriggerSpecVersion,
		Priority: ClampTriggerPriority(s.Priority),
		Clauses:  clean,
	})
}

// NormalizeWireTriggerSpec validates and bounds an already-wire WireTriggerSpec (e.g. on memsrc.Extra).
func NormalizeWireTriggerSpec(w *WireTriggerSpec) *WireTriggerSpec {
	if w == nil || len(w.Clauses) == 0 {
		return nil
	}
	clean := SanitizeTriggerClauses(w.Clauses, TriggerSanitizeOptions{AllowAnti: true})
	if len(clean) == 0 {
		return nil
	}
	return FitWireTriggerSpec(&WireTriggerSpec{
		V:        TriggerSpecVersion,
		Priority: ClampTriggerPriority(w.Priority),
		Clauses:  clean,
	})
}

// HasAnyMomentWord reports whether any term across clauses matches momentWordSet.
func HasAnyMomentWord(clauses []TriggerClause) bool {
	for _, cl := range clauses {
		for _, t := range cl.All {
			if IsMomentWord(t) {
				return true
			}
		}
		for _, t := range cl.Any {
			if IsMomentWord(t) {
				return true
			}
		}
		for _, t := range cl.Anti {
			if IsMomentWord(t) {
				return true
			}
		}
	}
	return false
}
