package entry

import (
	"fmt"
	"strings"
)

// MaxScenarioTags bounds the number of closed-loop collaboration scenarios on one rule.
// A small cap keeps broad scenario tags from diluting exact-subject recall.
const MaxScenarioTags = 2

// FlagScenarioPrefix marks canonical scenario codes persisted in Entry.Flags.
const FlagScenarioPrefix = "scenario:"

// Closed-loop collaboration scenario codes. These are generic routing labels, not a
// vocabulary of any particular person, project, organization, or conversation.
const (
	ScenarioDispatch         = "dispatch"
	ScenarioReport           = "report"
	ScenarioAskUser          = "ask_user"
	ScenarioTaskStart        = "task_start"
	ScenarioVerifyGate       = "verify_gate"
	ScenarioCodeReview       = "code_review"
	ScenarioSchedule         = "schedule"
	ScenarioConfigOps        = "config_ops"
	ScenarioCredentials      = "credentials"
	ScenarioExternalComm     = "external_comm"
	ScenarioDebugRootcause   = "debug_rootcause"
	ScenarioDocFormat        = "doc_format"
	ScenarioDecisionTradeoff = "decision_tradeoff"
	ScenarioProjectLocal     = "project_local"
)

// ScenarioDefinition describes one canonical scenario and the generic retrieval
// words written into the existing subject slot.
type ScenarioDefinition struct {
	Code  string
	Words []string
}

// ScenarioDefinitions is the canonical closed set in display order.
var ScenarioDefinitions = []ScenarioDefinition{
	{Code: ScenarioDispatch, Words: []string{"派活", "dispatch"}},
	{Code: ScenarioReport, Words: []string{"汇报", "report"}},
	{Code: ScenarioAskUser, Words: []string{"提问", "确认", "ask"}},
	{Code: ScenarioTaskStart, Words: []string{"开工", "方案", "task"}},
	{Code: ScenarioVerifyGate, Words: []string{"验收", "检查", "verify"}},
	{Code: ScenarioCodeReview, Words: []string{"评审", "质疑", "review"}},
	{Code: ScenarioSchedule, Words: []string{"排期", "优先级", "schedule"}},
	{Code: ScenarioConfigOps, Words: []string{"配置", "部署", "ops"}},
	{Code: ScenarioCredentials, Words: []string{"凭据", "安全", "security"}},
	{Code: ScenarioExternalComm, Words: []string{"外发", "回复", "reply"}},
	{Code: ScenarioDebugRootcause, Words: []string{"排障", "根因", "debug"}},
	{Code: ScenarioDocFormat, Words: []string{"文档", "格式", "doc"}},
	{Code: ScenarioDecisionTradeoff, Words: []string{"取舍", "默认判断", "tradeoff"}},
	{Code: ScenarioProjectLocal, Words: []string{"项目约定", "project"}},
}

// Scenarios lists all canonical scenario codes in display order.
var Scenarios = scenarioCodes()

var (
	scenarioByCode = func() map[string]ScenarioDefinition {
		m := make(map[string]ScenarioDefinition, len(ScenarioDefinitions))
		for _, def := range ScenarioDefinitions {
			m[def.Code] = def
		}
		return m
	}()
	scenarioCodeByWord = func() map[string]string {
		m := make(map[string]string)
		for _, def := range ScenarioDefinitions {
			m[def.Code] = def.Code
			for _, word := range def.Words {
				m[strings.ToLower(strings.TrimSpace(word))] = def.Code
			}
		}
		return m
	}()
)

func scenarioCodes() []string {
	out := make([]string, 0, len(ScenarioDefinitions))
	for _, def := range ScenarioDefinitions {
		out = append(out, def.Code)
	}
	return out
}

// ValidScenarioTag reports whether code is a canonical scenario code or one of its
// generic retrieval words.
func ValidScenarioTag(code string) bool {
	_, ok := scenarioCodeByWord[strings.ToLower(strings.TrimSpace(code))]
	return ok
}

// IsValidScenarioCode reports whether code is one of the canonical codes.
func IsValidScenarioCode(code string) bool {
	_, ok := scenarioByCode[strings.ToLower(strings.TrimSpace(code))]
	return ok
}

// CanonicalScenarioTag maps a code or generic retrieval word to its canonical code.
func CanonicalScenarioTag(tag string) (string, bool) {
	code, ok := scenarioCodeByWord[strings.ToLower(strings.TrimSpace(tag))]
	return code, ok
}

// NormalizeScenarioTags maps codes and words to unique canonical codes and caps the
// result at MaxScenarioTags. Unknown and empty tags are ignored on the write path.
func NormalizeScenarioTags(tags []string) []string {
	out := make([]string, 0, min(len(tags), MaxScenarioTags))
	seen := make(map[string]bool, MaxScenarioTags)
	for _, tag := range tags {
		code, ok := CanonicalScenarioTag(tag)
		if !ok || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
		if len(out) == MaxScenarioTags {
			break
		}
	}
	return out
}

// EntryScenarioTags extracts and normalizes scenario codes persisted in
// Entry.Flags. Flags without FlagScenarioPrefix, empty suffixes, and unknown
// codes are ignored; the result is deduplicated and capped at MaxScenarioTags.
func EntryScenarioTags(flags []string) []string {
	raw := make([]string, 0, len(flags))
	for _, flag := range flags {
		flag = strings.TrimSpace(flag)
		if strings.HasPrefix(flag, FlagScenarioPrefix) {
			raw = append(raw, strings.TrimPrefix(flag, FlagScenarioPrefix))
		}
	}
	return NormalizeScenarioTags(raw)
}

// ValidateScenarioTags rejects unknown tags and lists longer-than-allowed input.
// Use NormalizeScenarioTags on model output before persistence.
func ValidateScenarioTags(tags []string) error {
	if len(tags) > MaxScenarioTags {
		return fmt.Errorf("scenario tags: got %d, at most %d are allowed", len(tags), MaxScenarioTags)
	}
	for _, tag := range tags {
		if !ValidScenarioTag(tag) {
			return fmt.Errorf("unknown scenario tag %q", strings.TrimSpace(tag))
		}
	}
	return nil
}

// ScenarioSubjects returns the generic bilingual retrieval words for the given
// canonical codes or words, deduplicated and capped by the normalized tag count.
// Project-scope markers are added separately from the rule's actual scope.
func ScenarioSubjects(tags []string) []string {
	codes := NormalizeScenarioTags(tags)
	out := make([]string, 0, len(codes)*2)
	seen := make(map[string]bool)
	for _, code := range codes {
		def, ok := scenarioByCode[code]
		if !ok {
			continue
		}
		for _, word := range def.Words {
			key := strings.ToLower(word)
			if word == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, word)
		}
	}
	return out
}
