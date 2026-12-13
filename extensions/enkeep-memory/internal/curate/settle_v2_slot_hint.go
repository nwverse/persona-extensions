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
//   - for a text-only match, the phrase must sit in a self-profile prefix and
//     have an explicit value boundary (copula/colon, a verb that directly owns
//     its object, or an ASCII/quoted value in CJK text);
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
	maxWeakSlotValueRunes = 80
	maxSeedConnectorGap   = 24
	weakClauseDelimiters  = "，。；！？、,.!?;\n\r"
	weakPrefixPunctuation = " \t\r\n\"'“”‘’()（）[]【】"
)

var weakSelfPrefixPhrases = []string{
	"我的", "本人的", "自己的", "用户的", "我们的",
	"本人", "自己", "用户", "我们", "我",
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
	"we": true, "our": true, "ours": true, "user": true, "s": true,
	"am": true, "current": true, "currently": true, "present": true, "now": true,
}

var weakGapWords = map[string]bool{
	"currently": true, "now": true, "probably": true, "maybe": true,
	"seems": true, "seem": true, "apparently": true, "also": true,
	"still": true, "about": true, "around": true, "approximately": true,
}

var weakCJKConnectors = []string{"是", "为", "即", "叫", "：", ":", "=", "——"}
var weakLatinConnectors = []string{" is ", " are ", " was ", " were ", ": ", " = "}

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

	type signal struct {
		value  string
		isText bool
	}
	signals := make([]signal, 0, len(e.Categories)+3)
	signals = append(signals, signal{value: strings.ToLower(e.Type)})
	for _, c := range e.Categories {
		signals = append(signals, signal{value: strings.ToLower(c.Name)})
	}
	for _, f := range e.Flags {
		if strings.HasPrefix(f, "portrait_dim:") {
			signals = append(signals, signal{value: strings.ToLower(strings.TrimPrefix(f, "portrait_dim:"))})
		}
	}
	lowerText := lowerASCII(e.Text)
	signals = append(signals, signal{value: lowerText, isText: true})
	highTrust := weakHintHighTrust(e)
	explicitSelf := weakHintExplicitSelfSubject(e)
	var seedFallback *coreSlotHintMatch

	for _, a := range coreSlotAliases {
		token := strings.ToLower(a.token)
		for _, sig := range signals {
			if _, found := findAliasToken(sig.value, token, a.cjk, 0); !found {
				continue
			}
			if !sig.isText {
				// A machine-readable type/category/portrait dimension is already an
				// explicit slot identity; only free text needs the profile guard.
				return coreSlotHintMatch{Slot: a.slot}, true
			}
			if value, ok := extractWeakTextValue(e.Text, lowerText, a, highTrust, explicitSelf); ok {
				return coreSlotHintMatch{Slot: a.slot, Value: value}, true
			}
			if highTrust && seedFallback == nil {
				// Imported/confirmed profile seeds may use a sentence shape the
				// extractor does not know. Prefer a parseable later alias, but keep
				// the first high-trust match as the legacy full-text fallback.
				seedFallback = &coreSlotHintMatch{Slot: a.slot}
			}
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
// first-person prefix, so the extractor still requires a value boundary but
// does not reject an otherwise odd narrative prefix.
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
// tokens require the same word boundaries as the original matcher; CJK tokens
// are substring matched.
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

		clauseStart := 0
		if cut := strings.LastIndexAny(lower[:idx], weakClauseDelimiters); cut >= 0 {
			clauseStart = cut + 1
		}
		clauseEnd := len(lower)
		if cut := strings.IndexAny(lower[tokenEnd:], weakClauseDelimiters); cut >= 0 {
			clauseEnd = tokenEnd + cut
		}
		if !highTrust && !explicitSelf && !weakPrefixAllowed(original[clauseStart:idx], a.cjk) {
			continue
		}

		prefix := lower[clauseStart:idx]
		if token == "已婚" && strings.Contains(prefix, "不是") {
			continue
		}

		suffix := original[tokenEnd:clauseEnd]
		suffixLower := lower[tokenEnd:clauseEnd]
		if value, ok := weakValueFromSuffix(suffix, suffixLower, a, highTrust); ok {
			return value, true
		}
	}
	return "", false
}

func weakValueFromSuffix(suffix, suffixLower string, a coreSlotAlias, highTrust bool) (string, bool) {
	token := strings.ToLower(a.token)
	if tokenValueAliases[token] {
		return token, true
	}
	if directValueAliases[token] {
		return cleanWeakValue(strings.TrimLeft(suffix, " \t\r\n：:=-—于在"))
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
			gap := suffixLower[:pos]
			if highTrust {
				if utf8.RuneCountInString(gap) > maxSeedConnectorGap {
					continue
				}
			} else if !weakGapAllowed(gap, a.cjk) {
				continue
			}
			valueStart := pos + len(conn)
			return cleanWeakValue(suffix[valueStart:])
		}
	}

	// Chinese profile notes sometimes place an ASCII level identifier or a
	// quoted role phrase directly after the attribute without a copula. Accept
	// only that value-shaped prefix, not an arbitrary following noun such as
	// a framework, adjustment or compensation topic.
	if a.cjk {
		trimmed := strings.TrimLeft(suffix, " \t")
		if trimmed != "" {
			r, _ := utf8.DecodeRuneInString(trimmed)
			if r == '"' || r == '\'' || r == '“' || r == '‘' || isASCIIAlphaNumeric(r) {
				return cleanWeakValue(trimmed)
			}
		}
	}
	return "", false
}

func isASCIIAlphaNumeric(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

func cleanWeakValue(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	v = strings.Trim(v, weakPrefixPunctuation)
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "的")
	v = strings.TrimSpace(v)
	if v == "" || utf8.RuneCountInString(v) > maxWeakSlotValueRunes {
		return "", false
	}
	return v, true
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
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		if !allowed[w] {
			return false
		}
	}
	return true
}
