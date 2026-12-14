package curate

// Weak core-slot hint resolution.
//
// The alias table in settle_v2.go maps an explicit attribute phrase to a core
// slot. A substring match in free text is only a weak signal: an ordinary
// narrative can mention another person's employer, a job-level framework or a
// former city. Treating the whole entry text as the slot value then creates a
// different "value" for every narrative sentence and floods the single-slot
// fuse with false disputes.
//
// This file keeps the fallback deterministic and high precision:
//   - the entry must not carry another explicit Person/Subject owner;
//   - a text-only match needs a self-owned clause and an explicit value boundary;
//   - the extracted value, not the whole statement, becomes the slot value.
//
// Structured slot: flags and Subject+Predicate resolution bypass these guards.

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// coreSlotHintMatch is one accepted weak alias resolution. Value is empty when
// a structured type/category signal or a high-trust seed keeps the legacy
// Target/full-text value fallback.
type coreSlotHintMatch struct {
	Slot  string
	Value string
}

// directValueAliases contain the value-bearing predicate itself: the text
// immediately after the alias is its object (city, date, school, name...).
var directValueAliases = map[string]bool{
	"my name is": true,
	"出生于":        true,
	"毕业于":        true,
	"现居":         true,
	"住在":         true,
	"born in":    true,
	"live in":    true,
	"based in":   true,
}

// tokenValueAliases are states whose alias token is already the complete
// normalized value. Anything after them in the same clause is supplementary
// detail and must not become a distinct mutually-exclusive value.
var tokenValueAliases = map[string]bool{
	"已婚": true,
	"未婚": true,
}

const (
	maxWeakSlotValueRunes      = 80
	maxSeedConnectorGap        = 24
	maxImplicitASCIIValueRunes = 32
	weakClausePunctuation      = "，。；！？、,!?;\n\r"
	weakLeadingValueConnectors = " \t\r\n：:=-—"
)

var weakSelfPrefixPhrases = []string{
	"我的", "本人的", "自己的", "用户的", "我们的",
	"本人", "自己", "用户", "我们", "我", "俺",
	"当前", "目前", "现在", "如今", "现阶段", "近期", "最近",
	"主要", "一直", "正", "在", "的", "则", "还", "也", "就", "已", "经",
}

var weakGapPhrases = []string{
	"当前", "目前", "现在", "如今", "现阶段", "近期", "最近",
	"大概", "可能", "应该", "好像", "似乎", "估计", "大约", "约",
	"一直", "已经", "已", "经", "则", "就", "还", "也", "的", "数值", "值",
}

var weakSelfPrefixWords = map[string]bool{
	"i": true, "me": true, "my": true, "mine": true, "myself": true,
	"we": true, "our": true, "ours": true, "user": true,
	"am": true, "m": true, "is": true, "was": true, "were": true,
	"current": true, "currently": true, "present": true, "now": true,
}

var weakGapWords = map[string]bool{
	"currently": true, "now": true, "probably": true, "maybe": true,
	"seems": true, "seem": true, "apparently": true, "also": true,
	"still": true, "about": true, "around": true, "approximately": true,
}

var weakCJKConnectors = []string{
	"叫做", "是：", "是:", "为：", "为:",
	"是", "为", "即", "叫", "：", ":", "=", "——",
}

// Past-tense copulas are intentionally absent: a former employer/role must
// not overwrite the present value. "born in" is a direct-value alias, so
// "I was born in ..." is handled by the prefix words above.
var weakLatinConnectors = []string{" is: ", " is:", " is ", " are ", ": ", " = "}

var weakSelfMarkersCJK = []string{"本人", "自己", "用户", "我", "俺"}
var weakSelfMarkersLatin = map[string]bool{
	"i": true, "me": true, "my": true, "mine": true, "myself": true,
	"we": true, "our": true, "ours": true, "user": true,
}

var weakOtherMarkersCJK = []string{
	"他们", "她们", "对方", "他人", "别人", "某人",
	"同事", "朋友", "员工", "负责人", "创始人", "老板", "客户", "候选人",
	"他", "她",
}

var weakOtherMarkersLatin = map[string]bool{
	"colleague": true, "colleagues": true, "friend": true, "friends": true,
	"he": true, "she": true, "they": true, "them": true, "their": true,
	"theirs": true, "his": true, "her": true, "hers": true,
	"other": true, "others": true, "someone": true, "somebody": true,
}

var weakStatusNegations = []string{"不是", "并非", "并未", "尚未", "还没", "没有"}

var weakAbbreviationDots = map[string]bool{
	"sr": true, "mr": true, "mrs": true, "ms": true, "dr": true,
	"prof": true, "st": true,
}

// coreSlotHint preserves the original boolean helper for package tests and
// callers that only need the slot name.
func coreSlotHint(e *entry.Entry) (string, bool) {
	m, ok := matchCoreSlotHint(e)
	if !ok {
		return "", false
	}
	return m.Slot, true
}

func matchCoreSlotHint(e *entry.Entry) (coreSlotHintMatch, bool) {
	if e == nil {
		return coreSlotHintMatch{}, false
	}
	if e.Facet != entry.Persona && e.Facet != entry.World {
		return coreSlotHintMatch{}, false
	}
	if e.Kind == entry.KindRule || e.Kind == entry.KindTrait {
		return coreSlotHintMatch{}, false
	}
	if e.Inferred || e.Part == entry.PartInferred {
		return coreSlotHintMatch{}, false
	}
	if e.Facet == entry.Persona && strings.Contains(strings.ToLower(strings.TrimSpace(e.Type)), "value") {
		return coreSlotHintMatch{}, false
	}
	if !weakHintSubjectAllowed(e) {
		return coreSlotHintMatch{}, false
	}

	// Machine-readable signals have priority over free text. Scan all of them
	// for every alias before falling back to any textual occurrence.
	for _, a := range coreSlotAliases {
		token := strings.ToLower(a.token)
		if _, found := findAliasToken(strings.ToLower(e.Type), token, a.cjk, 0); found {
			return coreSlotHintMatch{Slot: a.slot}, true
		}
		for _, c := range e.Categories {
			if _, found := findAliasToken(strings.ToLower(c.Name), token, a.cjk, 0); found {
				return coreSlotHintMatch{Slot: a.slot}, true
			}
		}
		for _, f := range e.Flags {
			if !strings.HasPrefix(f, "portrait_dim:") {
				continue
			}
			dim := strings.ToLower(strings.TrimPrefix(f, "portrait_dim:"))
			if _, found := findAliasToken(dim, token, a.cjk, 0); found {
				return coreSlotHintMatch{Slot: a.slot}, true
			}
		}
	}

	shown := e.Shown()
	lowerShown := lowerASCII(shown)
	highTrust := weakHintHighTrust(e)
	explicitSelf := weakHintExplicitSelfSubject(e)
	var seedFallback *coreSlotHintMatch

	for _, a := range coreSlotAliases {
		token := strings.ToLower(a.token)
		if _, found := findAliasToken(lowerShown, token, a.cjk, 0); !found {
			continue
		}
		if value, ok := extractWeakTextValue(shown, lowerShown, a, highTrust, explicitSelf); ok {
			return coreSlotHintMatch{Slot: a.slot, Value: value}, true
		}
		if highTrust && seedFallback == nil {
			// Imported/confirmed profile seeds may use a sentence shape the
			// extractor does not know. Prefer a parseable later alias, but keep
			// the first high-trust match as the legacy full-text fallback.
			seedFallback = &coreSlotHintMatch{Slot: a.slot}
		}
	}
	if seedFallback != nil {
		return *seedFallback, true
	}
	return coreSlotHintMatch{}, false
}

// weakHintSubjectAllowed rejects a self-slot inference when the entry explicitly
// belongs to another person or subject. An empty Subject is the legacy envelope
// default and remains eligible only after the text profile-shape guards.
func weakHintSubjectAllowed(e *entry.Entry) bool {
	if strings.TrimSpace(e.Person) != "" {
		return false
	}
	subject := strings.TrimSpace(e.Subject)
	return subject == "" || weakHintExplicitSelfSubject(e)
}

// weakHintExplicitSelfSubject reports that the structured envelope already
// attributes the statement to the user. That is stronger than a lexical
// first-person prefix, but explicit other-person wording in the clause is still
// rejected by extractWeakTextValue.
func weakHintExplicitSelfSubject(e *entry.Entry) bool {
	subject := strings.TrimSpace(e.Subject)
	return subject != "" && slotNamespace(subject) == "self"
}

func weakHintHighTrust(e *entry.Entry) bool {
	if e.User != nil && strings.TrimSpace(e.User.Text) != "" {
		return true
	}
	if e.Origin == entry.SelfReport || e.Origin == entry.FromOnboarding {
		return true
	}
	if e.Origin != entry.Seed {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustUserConfirmed) {
		return true
	}
	return e.Seed != nil && strings.TrimSpace(e.Seed.Confirmed) != ""
}

// lowerASCII folds only ASCII letters. Alias matching is case-insensitive for
// ASCII, and preserving every non-ASCII byte length keeps match indices aligned
// with the original string when extracting the value substring.
func lowerASCII(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// findAliasToken returns the byte index of the next alias occurrence. Latin
// tokens require word boundaries; CJK tokens are substring matched.
func findAliasToken(signal, token string, cjk bool, from int) (int, bool) {
	if from < 0 || from > len(signal) {
		return 0, false
	}
	for idx := from; idx <= len(signal); {
		rel := strings.Index(signal[idx:], token)
		if rel < 0 {
			return 0, false
		}
		start := idx + rel
		end := start + len(token)
		if cjk {
			return start, true
		}
		beforeOK := start == 0 || !isLatinWordChar(signal[start-1])
		afterOK := end >= len(signal) || !isLatinWordChar(signal[end])
		if beforeOK && afterOK {
			return start, true
		}
		idx = end
	}
	return 0, false
}

func extractWeakTextValue(original, lower string, a coreSlotAlias, highTrust, explicitSelf bool) (string, bool) {
	token := strings.ToLower(a.token)
	for from := 0; from <= len(lower); {
		idx, found := findAliasToken(lower, token, a.cjk, from)
		if !found {
			return "", false
		}
		tokenEnd := idx + len(token)
		from = tokenEnd

		clauseStart, priorClause := weakClauseStartAndPrior(lower, idx)
		prefix := original[clauseStart:idx]
		if hasOtherSubjectMarker(prefix, a.cjk) {
			continue
		}
		if !highTrust && !explicitSelf && !weakPrefixAllowed(prefix, a.cjk) {
			continue
		}
		if clauseStart > 0 && !hasSelfMarker(prefix, a.cjk) {
			// A later clause with an omitted subject is ambiguous. Noun
			// attributes require an explicit self/user subject; direct
			// predicates may omit it only when the preceding clause did not
			// introduce another person.
			if !directValueAliases[token] && !tokenValueAliases[token] {
				continue
			}
			if hasOtherSubjectMarker(priorClause, a.cjk) {
				continue
			}
		}

		if value, ok := weakValueFromSuffix(original, lower, prefix, token, tokenEnd, a, highTrust); ok {
			return value, true
		}
	}
	return "", false
}

func weakValueFromSuffix(original, lower, prefix, token string, tokenEnd int, a coreSlotAlias, highTrust bool) (string, bool) {
	clauseEnd := weakClauseEnd(lower, tokenEnd)
	suffix := original[tokenEnd:clauseEnd]
	suffixLower := lower[tokenEnd:clauseEnd]

	if tokenValueAliases[token] {
		prefixLower := strings.ToLower(prefix)
		for _, neg := range weakStatusNegations {
			if strings.Contains(prefixLower, neg) {
				return "", false
			}
		}
		if !tokenStatusSuffixAllowed(suffix) {
			return "", false
		}
		return token, true
	}
	if directValueAliases[token] {
		v := strings.TrimLeft(suffix, weakLeadingValueConnectors)
		if token == "现居" {
			// "现居于 <place>" is grammatical; 出生于/住在 already contain
			// their own preposition and must not strip a place's first rune.
			v = strings.TrimPrefix(v, "于")
		}
		return cleanWeakValue(v)
	}

	connectors := weakCJKConnectors
	if !a.cjk {
		connectors = weakLatinConnectors
	}
	for pos := 0; pos < len(suffixLower); pos++ {
		for _, conn := range connectors {
			if !strings.HasPrefix(suffixLower[pos:], conn) {
				continue
			}
			if !weakConnectorAllowedAt(suffixLower, conn, pos) {
				continue
			}
			gap := suffixLower[:pos]
			if highTrust {
				if utf8.RuneCountInString(gap) > maxSeedConnectorGap {
					continue
				}
			} else if !weakGapAllowed(gap, a.cjk) {
				continue
			}
			value := suffix[pos+len(conn):]
			if weakEnglishNegatedValue(value) {
				continue
			}
			if cleaned, ok := cleanWeakValue(value); ok {
				return cleaned, true
			}
		}
	}

	// Chinese profile notes sometimes place an ASCII level identifier or a
	// quoted role phrase directly after the attribute without a copula. Accept
	// only paired quoted text or a short ASCII identifier phrase, never an
	// arbitrary following Chinese sentence.
	if a.cjk {
		trimmed := strings.TrimSpace(suffix)
		if inner, ok := pairedQuoteInner(trimmed); ok {
			return cleanWeakValue(inner)
		}
		if shortASCIIValue(trimmed) {
			return cleanWeakValue(trimmed)
		}
	}
	return "", false
}

func tokenStatusSuffixAllowed(suffix string) bool {
	t := strings.TrimSpace(suffix)
	if t == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(t)
	if unicode.IsSpace(r) || unicode.IsPunct(r) {
		return true
	}
	for _, p := range []string{"了", "状态", "的状态"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

func weakConnectorAllowedAt(s, conn string, pos int) bool {
	if conn != "是" && conn != "为" && conn != "即" && conn != "叫" {
		return true
	}
	_, nextSize := utf8.DecodeRuneInString(s[pos:])
	next := ""
	if pos+nextSize < len(s) {
		r, _ := utf8.DecodeRuneInString(s[pos+nextSize:])
		next = string(r)
	}
	prev := ""
	if pos > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:pos])
		prev = string(r)
	}
	switch conn {
	case "是":
		if next == "否" || next == "不" || prev == "不" {
			return false
		}
	case "为":
		if next == "何" || next == "什" || prev == "作" || prev == "成" || prev == "因" {
			return false
		}
	case "即":
		if next == "将" || prev == "立" {
			return false
		}
	case "叫":
		// Let the longer "叫做" connector win when both are present.
		if next == "做" {
			return false
		}
	}
	return true
}

func weakEnglishNegatedValue(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(v, "not ") || strings.HasPrefix(v, "no longer ")
}

func pairedQuoteInner(s string) (string, bool) {
	pairs := [][2]string{{"“", "”"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"}}
	for _, p := range pairs {
		if !strings.HasPrefix(s, p[0]) {
			continue
		}
		rest := s[len(p[0]):]
		if i := strings.Index(rest, p[1]); i >= 0 {
			inner := strings.TrimSpace(rest[:i])
			if inner != "" {
				return inner, true
			}
		}
		return "", false
	}
	return "", false
}

func shortASCIIValue(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > maxImplicitASCIIValueRunes {
		return false
	}
	hasLetterOrDigit := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			hasLetterOrDigit = true
		case strings.ContainsRune("_-. /", r):
		default:
			return false
		}
	}
	return hasLetterOrDigit
}

func cleanWeakValue(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	v = strings.TrimLeft(v, weakLeadingValueConnectors)
	v = strings.TrimSpace(v)
	v = stripMatchedOuterPairs(v)
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > maxWeakSlotValueRunes {
		return "", false
	}
	if !strings.ContainsFunc(v, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "", false
	}
	return v, true
}

// stripMatchedOuterPairs removes only complete, matching outer pairs. An
// unmatched closing bracket or quote is preserved instead of being shaved off.
func stripMatchedOuterPairs(s string) string {
	pairs := [][2]string{
		{"“", "”"}, {"‘", "’"}, {"\"", "\""}, {"'", "'"},
		{"（", "）"}, {"(", ")"}, {"【", "】"}, {"[", "]"},
	}
	for {
		changed := false
		s = strings.TrimSpace(s)
		for _, p := range pairs {
			if len(s) <= len(p[0])+len(p[1]) || !strings.HasPrefix(s, p[0]) || !strings.HasSuffix(s, p[1]) {
				continue
			}
			s = strings.TrimSpace(s[len(p[0]) : len(s)-len(p[1])])
			changed = true
			break
		}
		if !changed {
			return s
		}
	}
}

func weakPrefixAllowed(prefix string, cjk bool) bool {
	if cjk {
		return weakCJKResidual(prefix, weakSelfPrefixPhrases) == ""
	}
	return weakWordsAllowed(prefix, weakSelfPrefixWords)
}

func weakGapAllowed(gap string, cjk bool) bool {
	if cjk {
		return weakCJKResidual(gap, weakGapPhrases) == ""
	}
	return weakWordsAllowed(gap, weakGapWords)
}

func hasSelfMarker(s string, cjk bool) bool {
	if cjk {
		for _, m := range weakSelfMarkersCJK {
			if strings.Contains(s, m) {
				return true
			}
		}
		return false
	}
	for _, w := range weakWords(s) {
		if weakSelfMarkersLatin[w] {
			return true
		}
	}
	return false
}

func hasOtherSubjectMarker(s string, cjk bool) bool {
	if cjk {
		// "其他" contains the single-character marker "他" but is not a person.
		s = strings.ReplaceAll(s, "其他", "")
		for _, m := range weakOtherMarkersCJK {
			if strings.Contains(s, m) {
				return true
			}
		}
		return false
	}
	for _, w := range weakWords(s) {
		if weakOtherMarkersLatin[w] {
			return true
		}
	}
	return false
}

func weakCJKResidual(s string, phrases []string) string {
	s = strings.ToLower(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || strings.ContainsRune("\"'“”‘’()（）[]【】", r) {
			return -1
		}
		return r
	}, s)
	for {
		before := s
		for _, p := range phrases {
			s = strings.ReplaceAll(s, p, "")
		}
		if s == before {
			return s
		}
	}
}

func weakWordsAllowed(s string, allowed map[string]bool) bool {
	for _, w := range weakWords(s) {
		if !allowed[w] {
			return false
		}
	}
	return true
}

func weakWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// weakClauseStartAndPrior returns the start byte of the clause containing idx
// and the text of the immediately preceding clause. All returned offsets are
// UTF-8 boundaries.
func weakClauseStartAndPrior(s string, idx int) (int, string) {
	cut, size := weakLastBoundaryBefore(s, idx)
	if cut < 0 {
		return 0, ""
	}
	start := cut + size
	prevCut, prevSize := weakLastBoundaryBefore(s, cut)
	prevStart := 0
	if prevCut >= 0 {
		prevStart = prevCut + prevSize
	}
	return start, s[prevStart:cut]
}

func weakClauseEnd(s string, from int) int {
	for i, r := range s[from:] {
		pos := from + i
		if strings.ContainsRune(weakClausePunctuation, r) || r == '.' && weakDotIsBoundary(s, pos) {
			return pos
		}
	}
	return len(s)
}

func weakLastBoundaryBefore(s string, limit int) (cut, size int) {
	cut = -1
	for i, r := range s[:limit] {
		if strings.ContainsRune(weakClausePunctuation, r) {
			cut, size = i, utf8.RuneLen(r)
			continue
		}
		if r == '.' && weakDotIsBoundary(s, i) {
			cut, size = i, 1
		}
	}
	return cut, size
}

// weakDotIsBoundary treats a period as a sentence boundary only at the end of
// the text or before whitespace, and never inside common honorific
// abbreviations such as "Sr. Engineer".
func weakDotIsBoundary(s string, pos int) bool {
	if pos > 0 {
		start := pos
		for start > 0 {
			r, size := utf8.DecodeLastRuneInString(s[:start])
			if !unicode.IsLetter(r) {
				break
			}
			start -= size
		}
		word := strings.ToLower(s[start:pos])
		if weakAbbreviationDots[word] {
			return false
		}
	}
	if pos+1 >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[pos+1:])
	return unicode.IsSpace(r)
}
