package main

import (
	"encoding/json"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// A Persona conversation speaks of its Agents' files all the time, often under the same names as its own (REPORT.md),
// and looks them over and copies them. So what its commands wrote is taken from whole paths only. For a file a command
// named without its folder, or only passed to a program, the file itself has to show it: it was last written while that
// command ran. written.go is the looser reading for an Agent's session.

// ownShell follows the commands of a Persona conversation.
type ownShell struct {
	home string // the folder the conversation is in, where each command starts
	// made reports whether the conversation made the file at a path: a copy of its own file is its own.
	made func(p string) bool
}

var (
	reShellVar  = regexp.MustCompile(`\$(?:\{(\w+)\}|(\w+))`)
	reScriptVar = regexp.MustCompile(`(\w+)\s*=\s*(?:[\w.]*Path\()?[rf]?["']([^"'\n]+)["']`)
	copies      = []string{"cp", "mv", "rsync", "scp", "install", "ln"}
	shells      = []string{"bash", "sh", "zsh"}
)

// writes are the whole paths of the files a tool call wrote, and the files it named that it may have written.
func (sh *ownShell) writes(tool string, raw json.RawMessage) (paths, named []string) {
	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	dir := sh.home
	for _, key := range []string{"Cwd", "cwd", "workdir"} {
		if in, _ := in[key].(string); in != "" {
			dir = at(sh.home, in)
		}
	}
	var line string
	for _, key := range []string{"command", "cmd", "CommandLine"} {
		switch v := in[key].(type) {
		case string:
			line = v
		case []any:
			if len(v) > 0 {
				line, _ = v[len(v)-1].(string)
			}
		}
	}
	if line == "" {
		for _, p := range writtenPaths(tool, raw) {
			paths = append(paths, at(dir, p))
		}
		return whole(paths), nil
	}
	run := &ownRun{shell: sh, dir: dir, vars: map[string][]string{"HOME": {"~"}, "PWD": {dir}}}
	run.line(line)
	named = slices.DeleteFunc(run.named, func(p string) bool { return slices.Contains(run.brought, path.Base(p)) })
	return whole(run.paths), named
}

// at is p seen from dir.
func at(dir, p string) string {
	if strings.HasPrefix(p, "/") || p == "~" || strings.HasPrefix(p, "~/") {
		return p
	}
	return path.Join(dir, p)
}

// whole leaves out what is not known from the root down.
func whole(paths []string) []string {
	return slices.DeleteFunc(paths, func(p string) bool {
		return !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") || strings.ContainsAny(p, "$*?")
	})
}

// ownRun is one command line being followed.
type ownRun struct {
	shell *ownShell
	dir   string
	vars  map[string][]string // a loop's variable has several values
	paths []string
	// named are the files the line names that it may write, brought the names of copies of what is not its own.
	named, brought []string
}

func (r *ownRun) add(p string) {
	r.paths = append(r.paths, at(r.dir, p))
	r.mention(p)
}

// mention notes a file that may have been written, by as much of its path as is said.
func (r *ownRun) mention(text string) {
	for _, p := range pathsIn(text) {
		r.named = append(r.named, strings.TrimPrefix(p, "*/"))
	}
}

func (r *ownRun) line(line string) {
	line, scripts := cutHeredocs(line)
	for _, cmd := range commandsIn(line) {
		r.command(cmd)
	}
	for _, script := range scripts {
		r.script(script)
	}
}

// expand gives a word its variables' values, once for each.
func (r *ownRun) expand(word string) []string {
	m := reShellVar.FindStringSubmatchIndex(word)
	if m == nil {
		return []string{word}
	}
	name := reShellVar.FindStringSubmatch(word)
	values := r.vars[name[1]+name[2]]
	if len(values) == 0 {
		return []string{word}
	}
	var out []string
	for _, value := range values {
		for _, rest := range r.expand(word[m[1]:]) {
			if out = append(out, word[:m[0]]+value+rest); len(out) >= 100 {
				return out
			}
		}
	}
	return out
}

func (r *ownRun) command(cmd command) {
	for _, word := range slices.Concat(cmd.words, cmd.into) {
		for _, m := range reShellVar.FindAllStringSubmatch(word, -1) {
			name := m[1] + m[2]
			values := r.vars[name]
			if len(values) < 2 {
				continue
			}
			for _, value := range values[:min(len(values), 100)] { // in a loop: once for each
				r.vars[name] = []string{value}
				r.command(cmd)
			}
			r.vars[name] = values
			return
		}
	}
	for _, word := range cmd.words {
		name, value, ok := strings.Cut(word, "=")
		if word == "export" || word == "local" || word == "declare" {
			continue
		}
		if !ok || strings.ContainsAny(name, "-/.$ ") {
			break
		}
		r.vars[name] = r.expand(value)
	}
	words := commandWords(cmd.words)
	if len(words) > 3 && words[0] == "for" && words[2] == "in" {
		var values []string
		for _, word := range words[3:] {
			values = append(values, r.expand(word)...)
		}
		r.vars[words[1]] = values
		return
	}
	var full command
	for _, word := range words {
		full.words = append(full.words, r.expand(word)...)
	}
	for _, file := range cmd.into {
		for _, p := range r.expand(file) {
			for _, p := range pathsIn(p) {
				r.add(p)
			}
		}
	}
	if len(full.words) == 0 {
		return
	}
	program, args := path.Base(full.words[0]), full.words[1:]
	if program == "docker" && len(args) > 0 && args[0] == "cp" {
		for _, p := range args[1:] {
			r.brought = append(r.brought, path.Base(p))
		}
		return
	}
	switch {
	case program == "cd":
		if len(args) == 1 && !strings.Contains(args[0], "$") && args[0] != "-" {
			r.dir = at(r.dir, args[0])
		}
	case slices.Contains(shells, program):
		for i, arg := range args {
			if (arg == "-c" || arg == "-lc") && i+1 < len(args) {
				r.line(args[i+1])
				return
			}
		}
	case slices.Contains(copies, program):
		r.copy(args)
	case program == "sed", program == "touch":
	default:
		for i, arg := range args {
			if (arg == "-c" || arg == "-e" || arg == "--eval") && i+1 < len(args) && !slices.Contains(looks, program) {
				r.script(args[i+1])
				return
			}
		}
		r.outputs(program, args)
	}
}

// copy follows a copy: what the conversation made is still its own under the new name.
func (r *ownRun) copy(args []string) {
	args = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return strings.HasPrefix(a, "-") })
	if len(args) < 2 {
		return
	}
	to := args[len(args)-1]
	for _, from := range args[:len(args)-1] {
		source := at(r.dir, from)
		if !r.shell.made(source) && !slices.Contains(r.paths, source) {
			r.brought = append(r.brought, path.Base(from), path.Base(to))
			continue
		}
		if len(pathsIn(to)) == 0 {
			r.add(path.Join(to, path.Base(from)))
		} else {
			r.add(to)
		}
	}
}

// outputs are the arguments that say where a program writes. One only given to it may be what it reads.
func (r *ownRun) outputs(program string, args []string) {
	var plain []string
	for i := 0; i < len(args); i++ {
		option, value, joined := strings.Cut(args[i], "=")
		if !strings.HasPrefix(option, "-") {
			plain = append(plain, args[i])
			continue
		}
		name := strings.ToLower(strings.TrimLeft(option, "-"))
		writes := name == "o" || strings.HasPrefix(name, "out") || name == "screenshot" || strings.HasPrefix(name, "print-to-pdf") || name == "save" || name == "dest"
		reads := name == "i" || strings.HasPrefix(name, "in") || name == "from" || name == "src"
		if !joined && (writes || reads) && i+1 < len(args) {
			i++
			value = args[i]
		}
		if writes {
			for _, p := range pathsIn(value) {
				r.add(p)
			}
		}
	}
	if !slices.Contains(looks, program) {
		for _, p := range plain {
			r.mention(p)
		}
	}
	switch {
	case slices.Contains([]string{"ffmpeg", "pdftotext", "pdftoppm", "convert", "magick", "montage", "wkhtmltopdf", "wkhtmltoimage", "zip", "tee"}, program) && len(plain) > 0:
		to := plain[len(plain)-1]
		if program == "zip" || program == "tee" {
			to = plain[0]
		}
		for _, p := range pathsIn(to) {
			r.add(p)
		}
	case program == "tar" && len(args) > 1 && strings.Contains(args[0], "c") && !strings.HasPrefix(args[0], "--"):
		for _, p := range pathsIn(args[1]) {
			r.add(p)
		}
	}
}

// script follows a script given in the command, with the folders it keeps in variables.
func (r *ownRun) script(script string) {
	for _, m := range reScriptVar.FindAllStringSubmatch(script, -1) {
		if len(pathsIn(m[2])) > 0 || !strings.ContainsAny(m[2], "/~") || strings.ContainsAny(m[2], "{}") {
			continue
		}
		folder := strings.TrimSuffix(m[2], "/") + "/"
		script = strings.ReplaceAll(script, "{"+m[1]+"}/", folder)
		script = regexp.MustCompile(`\b`+m[1]+`\s*[+/,]\s*[rf]?["']/?`).ReplaceAllLiteralString(script, " "+folder)
	}
	for _, p := range scriptWrites(script) {
		r.add(p)
	}
	r.mention(script)
}

// commandRun is a command, the files it wrote by their whole paths, those it named that it may have written, and when it
// ran.
type commandRun struct {
	id           string
	wrote, named []string
	from, to     time.Time
}

// end sets when the command ended. Some runtimes record a command only then, with how long it took.
func (run *commandRun) end(result hubSessionItem) {
	run.to = result.TS
	if result.Outcome != nil && result.Outcome.DurationMS > 0 {
		if from := run.to.Add(-time.Duration(result.Outcome.DurationMS) * time.Millisecond); from.Before(run.from) {
			run.from = from
		}
	}
}

// wroteByCommand reports whether a command wrote the file at p, going by the file too when it is still there: one
// untouched since before the command was not written by it, and one the command named without its folder has to have
// been written last while it ran.
func (cv *conversation) wroteByCommand(p string) bool {
	const slack = 2 * time.Second
	var written time.Time
	here := cv.local
	if here {
		info, err := os.Stat(p)
		if here = err == nil; here {
			written = info.ModTime()
		}
	}
	return slices.ContainsFunc(cv.runs, func(run commandRun) bool {
		if slices.Contains(run.wrote, p) {
			return !here || !written.Before(run.from.Add(-slack))
		}
		return here && !written.Before(run.from.Add(-slack)) && !written.After(run.to.Add(slack)) &&
			slices.ContainsFunc(run.named, func(name string) bool {
				return p == name || strings.HasSuffix(p, "/"+strings.TrimPrefix(name, "~/"))
			})
	})
}

// adds reports an edit that made the file.
func adds(raw json.RawMessage) bool {
	var in struct {
		Change string `json:"change"`
	}
	return json.Unmarshal(raw, &in) == nil && in.Change == "add"
}
