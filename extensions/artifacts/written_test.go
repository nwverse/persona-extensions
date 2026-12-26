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
		{"Bash", `{"command":"cp theirs.png mine.png; cp a.pdf b.pdf /tmp/dir/"}`, "/tmp/dir/a.pdf /tmp/dir/b.pdf mine.png"},
		{"Bash", `{"command":"FOO=1 timeout 60 pandoc -o book.docx"}`, "book.docx"},
		{"Bash", `{"command":"curl -s https://example.com/x -o page.html; git add notes.md"}`, "page.html"},
		{"Bash", `{"command":"tar -czf pack.tar.gz dir"}`, "pack.tar.gz"},
		{"Bash", `{"command":"grep -n \"plan|report\" theirs.md | head"}`, ""},
		{"Bash", `{"command":"rg 'a;b' x/theirs.md # see other.md"}`, ""},
		{"Bash", `{"command":"ffmpeg -y -i theirs.mp4 -vf scale=2 frame.png 2>&1"}`, "frame.png"},
		{"Bash", `{"command":"pandoc theirs.md -o mine.pdf; python3 draw.py --in theirs.csv --out mine.png"}`, "mine.pdf mine.png"},
		{"Bash", `{"command":"python3 - <<'EOF'\nt=open('theirs.md').read()\np='mine.md'\nopen(p,'w').write(t)\nEOF"}`, "mine.md"},
		{"Bash", `{"command":"(cd x && bash -c 'cat theirs.md > \"mine.md\"')"}`, "x/mine.md"},
		{"Bash", `{"command":"cd /work/trip && python3 draw.py --out a/map.png && cp $X/b.png $S/"}`, "/work/trip/a/map.png b.png"},
		{"run_command", `{"CommandLine":"node shot.js home.png"}`, "home.png"},
		{"shell", `{"command":["bash","-lc","echo hi > hi.md"]}`, "hi.md"},
		{"apply_patch", `{"input":"*** Begin Patch\n*** Add File: docs/new.md\n+see old.md\n*** End Patch"}`, "docs/new.md"},
		{"browser_take_screenshot", `{"filename":"shot.png"}`, "shot.png"},
		{"mcp__persona__task_spawn", `{"title":"t","prompt":"write result.md"}`, ""},
	} {
		got := writtenPaths(step.tool, json.RawMessage(step.input))
		slices.Sort(got)
		if s := strings.Join(slices.Compact(got), " "); s != step.want {
			t.Errorf("%s %s: wrote %q, want %q", step.tool, step.input, s, step.want)
		}
	}
}

// What a Persona conversation wrote is told by whole paths; what is only passed to a program, or is copied from
// elsewhere, is not its own.
func TestWhatAPersonaConversationWrote(t *testing.T) {
	sh := &ownShell{home: "/chat", made: func(p string) bool { return p == "/chat/mine.png" }}
	for _, step := range []struct{ command, want string }{
		{"echo a > a.md; echo b > /b/b.md", "/b/b.md /chat/a.md"},
		{"python3 check.py /agent/REPORT.md; cat /agent/a.md | tee /b/copy.md", "/b/copy.md"},
		{"S=~/out; for f in one two; do ffmpeg -i in.mp4 \"$S/$f.png\"; done", "~/out/one.png ~/out/two.png"},
		{"cp mine.png /b/; cp /agent/theirs.png /b/", "/b/mine.png"},
		{"echo x > $UNKNOWN/x.md", ""},
		{"python3 - <<'EOF'\nout='/b'\nplt.savefig(os.path.join(out, 'p.png'))\nimg.save(f'{out}/q.png')\nprint(open('/agent/r.md').read())\nEOF", "/b/p.png /b/q.png"},
		{"cd /work && pandoc /agent/r.md -o r.pdf", "/work/r.pdf"},
		{"echo y > y.md", "/chat/y.md"}, // each command starts where the conversation is
		{"sed -i s/a/b/ /agent/r.md; docker cp box:/x.png /b/x.png", ""},
	} {
		input, _ := json.Marshal(map[string]string{"command": step.command})
		got, _ := sh.writes("Bash", input)
		slices.Sort(got)
		if s := strings.Join(slices.Compact(got), " "); s != step.want {
			t.Errorf("%s: wrote %q, want %q", step.command, s, step.want)
		}
	}
}
