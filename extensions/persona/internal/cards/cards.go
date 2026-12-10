// Package cards is the extension's draft of a tone card: rules with their evidence, the watching list, the questions
// for the owner and examples, and how a draft becomes the card text the hub stores (rules at most 2000 characters,
// at most 12 examples of at most 600 characters each).
package cards

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/persona/internal/i18n"
)

// The two drafts the extension writes.
const (
	// ToOwner is "to me": how Persona speaks to the owner, from what the owner said to it.
	ToOwner = "to_owner"
	// AsOwner is "my voice": how the owner writes to other people, from the lines they typed themselves.
	AsOwner = "as_owner"
)

// Keys are the draft keys in order.
var Keys = []string{ToOwner, AsOwner}

// Limits of a card the hub accepts, and of the extension's own drafts.
const (
	MaxRules        = 8
	MaxQuotes       = 2
	MaxQuoteRunes   = 40
	MaxRulesRunes   = 2000
	MaxExamples     = 12
	MaxExampleRunes = 600
	MaxNameRunes    = 80
	MaxQuestions    = 3
)

// Quote is one piece of evidence: the owner's own words (scrubbed, at most 40 characters), the day and where.
type Quote struct {
	Text   string `json:"text"`
	Date   string `json:"date"`
	Source string `json:"source"` // persona_chat, chat:<source>, memory or stats
}

// Rule is one wording rule with its scope and evidence.
type Rule struct {
	ID         string  `json:"id"`
	Text       string  `json:"text"`
	Surface    string  `json:"surface,omitempty"`  // voice, read_aloud, briefing, meeting, chat, outbound_draft; "" or any is everywhere
	Language   string  `json:"language,omitempty"` // zh, en, ja; "" or any is every language
	Setting    string  `json:"setting,omitempty"`  // familiar or formal (as_owner); "" is every setting
	Dimension  string  `json:"dimension,omitempty"`
	Strength   string  `json:"strength,omitempty"` // explicit, repeated, inferred
	Days       int     `json:"days,omitempty"`
	Score      float64 `json:"score,omitempty"`
	FirstSeen  string  `json:"first_seen,omitempty"`
	LastSeen   string  `json:"last_seen,omitempty"`
	Since      string  `json:"since,omitempty"`
	Previously string  `json:"previously,omitempty"`
	Why        string  `json:"why,omitempty"` // a watching rule: why it is not on the card
	Quotes     []Quote `json:"quotes,omitempty"`
}

// Question is one thing to ask the owner: a conflict between two rules or a gap.
type Question struct {
	ID     string  `json:"id"`
	Kind   string  `json:"kind"` // conflict or gap
	Text   string  `json:"text"`
	Quotes []Quote `json:"quotes,omitempty"`
}

// Example is one example message, in the hub's shape.
type Example struct {
	Lang string `json:"lang"` // en, zh-Hans or ja
	Text string `json:"text"`
}

// Draft is one card being written.
type Draft struct {
	Key        string     `json:"key"`
	Name       string     `json:"name"`
	Lang       string     `json:"lang"` // the language the card's text is written in
	Source     string     `json:"source"`
	DefaultUse string     `json:"default_use"`
	Rules      []Rule     `json:"rules"`
	Watching   []Rule     `json:"watching,omitempty"`
	Questions  []Question `json:"questions,omitempty"`
	Examples   []Example  `json:"examples,omitempty"`
	// Baseline adds the outward writing baseline to the rules (as_owner).
	Baseline bool `json:"baseline,omitempty"`
	// RulesText replaces the compiled rules after a plain-language edit.
	RulesText string    `json:"rules_text,omitempty"`
	At        time.Time `json:"at"`
	// Saved is the card id once a save of this draft was allowed.
	Saved string `json:"saved,omitempty"`
}

// DefaultUseOf is the hub's default_use for a draft key.
func DefaultUseOf(key string) string {
	if key == AsOwner {
		return "outward"
	}
	return "owner"
}

// NameOf is a draft's card name in a language.
func NameOf(key string, l i18n.Lang) string { return i18n.T(l, "card_"+key) }

// Text is the card's rules as the hub stores them: the plain-language edit when there is one, else the compiled rules.
func (d Draft) Text() string {
	edited := strings.TrimSpace(d.RulesText)
	if edited == "" {
		return Compile(d)
	}
	if d.Baseline {
		l := i18n.Lang(d.Lang)
		if i18n.Resolve(d.Lang) == "" {
			l = i18n.Default
		}
		if title := i18n.T(l, "baseline_title"); !strings.Contains(edited, title) {
			// The outward baseline stays with an edited "my voice" draft: generated outward text that drops it reads
			// as polished AI text.
			block := baselineBlock(l)
			if utf8.RuneCountInString(edited)+1+utf8.RuneCountInString(block) <= MaxRulesRunes {
				edited += "\n" + block
			}
		}
	}
	return clipRunes(edited, MaxRulesRunes)
}

func baselineBlock(l i18n.Lang) string {
	var b strings.Builder
	b.WriteString(i18n.T(l, "baseline_title"))
	for _, k := range []string{"baseline_1", "baseline_2", "baseline_3", "baseline_4"} {
		b.WriteString("\n- ")
		b.WriteString(i18n.T(l, k))
	}
	return b.String()
}

// Compile writes the rules one per line with their scope and, for an overridden rule, since when; then the outward
// baseline. Lowest-weighted rules go first when the text would pass the hub's limit.
func Compile(d Draft) string {
	l := i18n.Lang(d.Lang)
	if i18n.Resolve(d.Lang) == "" {
		l = i18n.Default
	}
	rules := d.Rules
	if len(rules) > MaxRules {
		rules = rules[:MaxRules]
	}
	for n := len(rules); n >= 0; n-- {
		var b strings.Builder
		for _, r := range rules[:n] {
			b.WriteString("- ")
			b.WriteString(Line(r, l))
			b.WriteString("\n")
		}
		if d.Baseline {
			b.WriteString(baselineBlock(l))
		}
		out := strings.TrimSpace(b.String())
		if utf8.RuneCountInString(out) <= MaxRulesRunes {
			return out
		}
	}
	return ""
}

// Line is one rule as the card writes it: the rule, its scope, and since when it replaced an earlier one.
func Line(r Rule, l i18n.Lang) string {
	s := strings.TrimSpace(r.Text)
	if scope := ScopeWords(r, l); scope != "" {
		s += i18n.T(l, "scope_only", i18n.Args{"scope": scope})
	}
	if r.Since != "" {
		s += i18n.T(l, "since", i18n.Args{"date": r.Since, "previously": r.Previously})
	}
	return s
}

// ScopeWords is a rule's scope in words ("in voice, in Chinese"), "" when it holds everywhere.
func ScopeWords(r Rule, l i18n.Lang) string {
	var parts []string
	if r.Surface != "" && r.Surface != "any" {
		if w := i18n.T(l, "scope_surface_"+r.Surface); w != "scope_surface_"+r.Surface {
			parts = append(parts, w)
		}
	}
	if r.Setting != "" && r.Setting != "any" {
		if w := i18n.T(l, "scope_setting_"+r.Setting); w != "scope_setting_"+r.Setting {
			parts = append(parts, w)
		}
	}
	if r.Language != "" && r.Language != "any" {
		if w := i18n.T(l, "scope_language_"+r.Language); w != "scope_language_"+r.Language {
			parts = append(parts, w)
		}
	}
	return strings.Join(parts, i18n.T(l, "list_sep"))
}

// CleanExamples keeps at most 12 examples in a known language, each cut to 600 characters, without duplicates.
func CleanExamples(in []Example) []Example {
	var out []Example
	seen := map[string]bool{}
	for _, e := range in {
		lang := NormalizeLang(e.Lang)
		text := strings.TrimSpace(e.Text)
		if lang == "" || text == "" || seen[lang+"\x00"+text] {
			continue
		}
		seen[lang+"\x00"+text] = true
		out = append(out, Example{Lang: lang, Text: clipRunes(text, MaxExampleRunes)})
		if len(out) == MaxExamples {
			break
		}
	}
	return out
}

// NormalizeLang is a language tag as the hub's examples take it (en, zh-Hans, ja), "" for another.
func NormalizeLang(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "zh", "zh-hans", "zh-cn", "zh_cn", "cn", "chinese":
		return "zh-Hans"
	case "en", "en-us", "en-gb", "english":
		return "en"
	case "ja", "ja-jp", "japanese", "jp":
		return "ja"
	}
	return ""
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
