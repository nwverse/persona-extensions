package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestWhatACommandWrote(t *testing.T) {
	for _, step := range []struct{ tool, input, want string }{
		{"Bash", `{"command":"cat report.md | head; ls out.png && wc -l data.csv"}`, ""},
		{"Bash", `{"command":"sort data.csv > sorted.csv 2>/dev/null"}`, "sorted.csv"},
		{"Bash", `{"command":"cat > plan.md <<'EOF'\nThe Agent wrote other.md\nEOF\nls plan.md"}`, "plan.md"},
		{"Bash", `{"command":"python3 - <<'EOF'\nopen('made.csv','w').write('a')\nEOF"}`, "made.csv"},
		{"Bash", `{"command":"python3 - <<'EOF'\nprint(open('looked.csv').read())\nEOF"}`, ""},
		{"Bash", `{"command":"python3 -c \"print(open('looked.md').read())\""}`, ""},
		{"Bash", `{"command":"cp theirs.png mine.png; cp a.pdf b.pdf /tmp/dir/"}`, "a.pdf b.pdf mine.png"},
		{"Bash", `{"command":"FOO=1 timeout 60 pandoc -o book.docx"}`, "book.docx"},
		{"Bash", `{"command":"curl -s https://example.com/x -o page.html; git add notes.md"}`, "page.html"},
		{"Bash", `{"command":"tar -czf pack.tar.gz dir"}`, "pack.tar.gz"},
		{"run_command", `{"CommandLine":"node shot.js home.png"}`, "home.png"},
		{"shell", `{"command":["bash","-lc","echo hi > hi.md"]}`, "hi.md"},
		{"apply_patch", `{"input":"*** Begin Patch\n*** Add File: docs/new.md\n+see old.md\n*** End Patch"}`, "new.md"},
		{"browser_take_screenshot", `{"filename":"shot.png"}`, "shot.png"},
		{"mcp__persona__task_spawn", `{"title":"t","prompt":"write result.md"}`, ""},
	} {
		got := writtenNames(step.tool, json.RawMessage(step.input))
		slices.Sort(got)
		if s := strings.Join(slices.Compact(got), " "); s != step.want {
			t.Errorf("%s %s: wrote %q, want %q", step.tool, step.input, s, step.want)
		}
	}
}
