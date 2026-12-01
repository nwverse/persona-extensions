package transcript

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// AnswerPart is one block of an agent's words in a turn, and whether a tool call came after it before its next words.
type AnswerPart struct {
	Text       string
	BeforeTool bool
}

// narrationMost is the most runes a passing line before a tool call has; longer words are addressed to the user.
const narrationMost = 120

// narrationSentences is the most sentences a passing line has.
const narrationSentences = 2

// AnswerParts is which of a turn's parts make its answer, by index, in order: all but the narration before a tool
// call (Narration); the last part always.
func AnswerParts(parts []AnswerPart) []int {
	var keep []int
	for i, p := range parts {
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		if i == len(parts)-1 || !p.BeforeTool || !Narration(p.Text) {
			keep = append(keep, i)
		}
	}
	return keep
}

// Narration reports whether text, said right before a tool call, is a passing line rather than words for the user:
// one paragraph of at most two sentences and narrationMost runes, with no Markdown structure (heading, list, table,
// quote, code).
func Narration(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || utf8.RuneCountInString(t) > narrationMost || strings.Contains(t, "\n\n") {
		return false
	}
	for line := range strings.SplitSeq(t, "\n") {
		if structured(strings.TrimSpace(line)) {
			return false
		}
	}
	return sentences(t) <= narrationSentences
}

// structured: a Markdown line that is more than a sentence (heading, list item, table row, quote, code fence, a bold
// lead-in, a "(1)" item).
func structured(line string) bool {
	for _, p := range []string{"#", "- ", "* ", "+ ", "> ", "|", "```", "~~~", "**", "__", "（", "("} {
		if strings.HasPrefix(line, p) {
			return true
		}
	}
	digits := strings.TrimLeftFunc(line, unicode.IsDigit)
	return len(digits) < len(line) && (strings.HasPrefix(digits, ". ") || strings.HasPrefix(digits, ") "))
}

// sentences counts the sentences in t: runs of sentence-ending marks (a "." only before a space or the end, so
// "v1.2" and "example.com" are one word), plus the words after the last one.
func sentences(t string) int {
	n, open := 0, false
	rs := []rune(t)
	for i, r := range rs {
		end := strings.ContainsRune("。！？!?；;…", r) || r == '.' && (i == len(rs)-1 || unicode.IsSpace(rs[i+1]))
		switch {
		case end && open:
			n++
			open = false
		case !end && !unicode.IsSpace(r):
			open = true
		}
	}
	if open {
		n++
	}
	return n
}
