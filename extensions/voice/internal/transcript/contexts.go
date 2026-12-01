package transcript

import (
	"github.com/nwverse/persona-extensions/extensions/voice/internal/compat"
	"github.com/nwverse/persona-extensions/extensions/voice/internal/lazyre"
	"html"
	"strings"
)

// injectedBlockRes are the blocks Persona and Claude Code put into a user message around what the user wrote: the
// <persona-context> snapshot and attributed blocks, the <persona-view-errors> feedback, <system-reminder>s.
var injectedBlockRes = []*lazyre.Regexp{
	lazyre.New(`(?s)<` + compat.ContextPattern() + `\b[^>]*>.*?</` + compat.ContextPattern() + `>`),
	lazyre.New(`(?s)<persona-view-errors\b[^>]*>.*?</persona-view-errors>`),
	lazyre.New(`(?s)<system-reminder\b[^>]*>.*?</system-reminder>`),
}

// injectedOpenRe is one of those blocks left open: a message clipped inside it (Meta.FirstUser is) ends there.
var injectedOpenRe = lazyre.New(`<(?:` + compat.ContextPattern() + `|persona-view-errors|system-reminder)\b`)

// StripInjected is what the user wrote in a message, for a line that shows it (a title, a notification): without the
// injected blocks, a block cut off by a clip, and the paste wrappers (what was pasted stays). "" when nothing is left.
func StripInjected(s string) string {
	if !strings.Contains(s, "<") {
		return strings.TrimSpace(s)
	}
	for _, re := range injectedBlockRes {
		s = re.ReplaceAllString(s, " ")
	}
	if loc := injectedOpenRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	s = cutPartialTag(s)
	return strings.TrimSpace(pastedRe.ReplaceAllString(s, ""))
}

// injectedNames are the injected blocks' tag names, for an opening tag a clip cut inside its name.
var injectedNames = append(compat.ContextNames(), "persona-view-errors", "system-reminder")

// cutPartialTag drops an opening tag clipped before its name ended ("…<persona-con…"), which injectedOpenRe cannot
// tell from text: what follows the last "<" is a start of one of the names, behind which a clip's "…" ends the text
// (or which is long enough not to be someone's "<p").
func cutPartialTag(s string) string {
	i := strings.LastIndexByte(s, '<')
	if i < 0 {
		return s
	}
	rest := strings.TrimSpace(s[i+1:])
	clipped := strings.HasSuffix(rest, "…") || strings.HasSuffix(rest, "...")
	rest = strings.TrimSuffix(strings.TrimSuffix(rest, "…"), "...")
	if rest == "" || (!clipped && len(rest) < 4) {
		return s
	}
	for _, name := range injectedNames {
		if strings.HasPrefix(name, rest) {
			return s[:i]
		}
	}
	return s
}

// blockTitleRe is an attributed block's whole opening tag with its title.
var blockTitleRe = lazyre.New(`<` + compat.ContextPattern() + `\b[^>]*?\stitle="([^"]*)"[^>]*>`)

const startScriptFilename = `agent-start-\d+\.sh`

var startScriptTitleRe = lazyre.New(`^(?:\.|source)[ \t]+(?:` +
	`(?:[^'" \t\r\n;&|<>]*[/\\])?` + startScriptFilename + `|` +
	`'(?:[^'\r\n]*[/\\])?` + startScriptFilename + `'|` +
	`"(?:[^"\r\n]*[/\\])?` + startScriptFilename + `"` +
	`)(?:[ \t]+&&(?:[ \t]+(?:t|tr|tru|true(?:[ \t]+[A-Za-z0-9_.-]+)?))?)?(?:…|\.\.\.)?$`)

// IsStartScriptTitle recognizes the shell echo of Persona's sourced startup script, including clipped echoes.
func IsStartScriptTitle(title string) bool {
	title = strings.TrimSpace(title)
	return (strings.HasPrefix(title, ".") || strings.HasPrefix(title, "source")) && startScriptTitleRe.MatchString(title)
}

// Title is a message (or a title someone made of one) as a title or a preview line: what the user wrote, else the
// title of the first attributed block ("Continuing the old main chat" for a main conversation handed over), else "" (the caller
// falls back to the agent's project). A tag cut off by a clip ("<persona-context kind="context" title="Continuing…") has
// no title to take: it is dropped. Strip first, then clip: a clip first can end inside a tag.
func Title(s string) string {
	if t := dropLeadingBlocks(StripInjected(s)); t != "" {
		if IsStartScriptTitle(t) {
			return ""
		}
		return t
	}
	if m := blockTitleRe.FindStringSubmatch(s); m != nil {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

// leadingTagRe is an opening tag with attributes at the start of a message (`<memory-index file="MEMORY.md">`), or one a
// clip cut off before its ">": markup a tool wrote into the first message, not words a person typed. Like a custom element
// the name has a "-" or "_", so HTML someone pasted (`<a href="…">`) stays.
var leadingTagRe = lazyre.New(`^<([A-Za-z][\w.]*[-_][\w.-]*)(?:\s+[\w:.-]+="[^"]*(?:"|$))+\s*(?:>|$)`)

// dropLeadingBlocks is a title without the blocks other tools put in front of what the user wrote: each one up to its
// closing tag, or to the end when a clip cut it off. Persona's own blocks are gone already (StripInjected).
func dropLeadingBlocks(s string) string {
	for {
		// Most titles start with words: skip the regexp for them, it allocates on every call (the session lists title
		// every row, #2371).
		if !strings.HasPrefix(s, "<") {
			return s
		}
		m := leadingTagRe.FindStringSubmatchIndex(s)
		if m == nil {
			return s
		}
		end := "</" + s[m[2]:m[3]] + ">"
		i := strings.Index(s[m[1]:], end)
		if i < 0 {
			return ""
		}
		s = strings.TrimSpace(s[m[1]+i+len(end):])
	}
}
