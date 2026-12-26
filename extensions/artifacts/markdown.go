package main

import (
	"regexp"
	"strings"

	"github.com/nwverse/persona/sdk/go/wire"
)

var reMarkdownLink = regexp.MustCompile(`!?\[([^\]\n]*)\]\(([^)\n]*)\)`)

// markdownBody shows a document's text. The hub refuses a whole page over a link that is not https, and documents link to
// their own headings and to files beside them: those links become their words. What it refuses still is shown as it is
// written.
func markdownBody(text string) []wire.Component {
	fenced := false
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if mark := strings.TrimSpace(line); strings.HasPrefix(mark, "```") || strings.HasPrefix(mark, "~~~") {
			fenced = !fenced
		} else if !fenced {
			lines[i] = reMarkdownLink.ReplaceAllStringFunc(line, func(link string) string {
				m := reMarkdownLink.FindStringSubmatch(link)
				if strings.HasPrefix(m[2], "https://") && !strings.HasPrefix(link, "!") {
					return link
				}
				return m[1]
			})
		}
	}
	shown := wire.Component{Type: wire.ComponentMarkdown, Text: strings.Join(lines, "\n")}
	if accepted(shown) {
		return []wire.Component{shown}
	}
	return []wire.Component{{Type: wire.ComponentText, Text: text, Style: "code"}}
}

func accepted(c wire.Component) bool {
	return wire.CheckView(&wire.View{Title: "-", Sections: []wire.Section{{Items: []wire.Component{c}}}}) == nil
}
