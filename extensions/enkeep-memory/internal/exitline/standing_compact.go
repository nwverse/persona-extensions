package exitline

import (
	"strings"
)

// StripStandingScopeParens removes redundant exitline-appended trailing
// parenthetical applicability/citation suffixes after coreHead (prefix+body)
// when structured wire applicability already carries where/who/when.
//
// It NEVER modifies coreHead (the user's rule body itself), so conditional
// parentheticals written inside a rule body (such as "only after explicit user
// confirmation") are always preserved verbatim. Explicit exception clauses
// ("除非"/"例外"/"unless"/"except") in an appended tail are also preserved.
func StripStandingScopeParens(line, coreHead string) string {
	s := strings.TrimSpace(line)
	if s == "" || coreHead == "" {
		return s
	}
	if !strings.HasPrefix(s, coreHead) || len(s) <= len(coreHead) {
		return s
	}
	tail := s[len(coreHead):]
	keptTail := filterStandingTailKeepExceptions(tail)
	return strings.TrimSpace(coreHead + keptTail)
}

func filterStandingTailKeepExceptions(tail string) string {
	trimmed := strings.TrimSpace(tail)
	if trimmed == "" {
		return ""
	}
	inner, _, ok := peelTrailingParen(trimmed)
	if !ok {
		return tail
	}
	kept := filterScopeClausesKeepExceptions(inner)
	if kept == "" {
		return ""
	}
	if strings.HasSuffix(trimmed, ")") {
		return " (" + kept + ")"
	}
	return "（" + kept + "）"
}

func peelTrailingParen(s string) (inner, before string, ok bool) {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "）") {
		idx := strings.LastIndex(s, "（")
		if idx < 0 {
			return "", s, false
		}
		inner = strings.TrimSpace(s[idx+len("（") : len(s)-len("）")])
		return inner, strings.TrimSpace(s[:idx]), true
	}
	if strings.HasSuffix(s, ")") {
		idx := strings.LastIndex(s, "(")
		if idx < 0 {
			return "", s, false
		}
		inner = strings.TrimSpace(s[idx+1 : len(s)-1])
		return inner, strings.TrimSpace(s[:idx]), true
	}
	return "", s, false
}

func filterScopeClausesKeepExceptions(inner string) string {
	// Split clauses by Chinese or ASCII semicolons.
	parts := strings.FieldsFunc(inner, func(r rune) bool {
		return r == '；' || r == ';'
	})
	var kept []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if hasExceptionCue(p) {
			kept = append(kept, p)
			continue
		}
		if isExitlineAppendedScopeTail(p) {
			continue
		}
		// Keep non-scope semantic clauses (e.g. poles or concrete situation caveats).
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return ""
	}
	return strings.Join(kept, "；")
}

func hasExceptionCue(s string) bool {
	low := strings.ToLower(s)
	for _, cue := range []string{"除非", "例外", "特例", "unless ", "except when", "except if", "exception:"} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func isExitlineAppendedScopeTail(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return false
	}
	for _, cue := range exitlineScopeTailCues {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

// exitlineScopeTailCues matches only explicit applicability/source tags rendered
// by exitline in its own appended tail, never general conditional clauses.
var exitlineScopeTailCues = []string{
	"适用范围",
	"生效范围",
	"适用于",
	"在项目",
	"在空间",
	"来源：",
	"来源:",
	"出自",
	"主对话",
	"负责人",
	"执行者",
	"applies to ",
	"applicable to ",
	"scope:",
	"source:",
	"in space ",
	"in project ",
	"for project ",
	"for executor",
	"main conversation",
}
