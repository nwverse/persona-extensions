package main

import (
	"encoding/json"
	"path"
	"regexp"
	"slices"
	"strings"
)

// What a tool call wrote, told from its input alone. A file a call only reads, lists or passes on in words (a message
// to an Agent, a task's notes) is not written by it.

// creates reports a tool that writes a whole file, changes one that edits it.
func creates(tool string) bool {
	switch toolName(tool) {
	case "write", "write_file", "write_to_file", "create_file":
		return true
	}
	return false
}

func changes(tool string) bool {
	switch toolName(tool) {
	case "edit", "edit_file", "multiedit", "replace_file_content", "multi_replace_file_content", "notebookedit", "str_replace_editor":
		return true
	}
	return false
}

// handsOver reports a tool whose only purpose is to give the user a file.
func handsOver(tool string) bool {
	switch toolName(tool) {
	case "senduserfile", "send_user_file", "artifact", "create_artifact":
		return true
	}
	return false
}

func toolName(tool string) string { return strings.ToLower(strings.TrimSpace(tool)) }

var (
	// reFileName finds the names of possible deliverables in text.
	reFileName = regexp.MustCompile(`[^\s"'\\/=<>|;&(){}\[\],:` + "`" + `]+\.[A-Za-z0-9]{1,8}`)
	rePathName = regexp.MustCompile(`[^\s"'\\=<>|;&(){}\[\],:` + "`" + `]+\.[A-Za-z0-9]{1,8}`)
	rePatched  = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update) File: (.+)$|^\*\*\* Move to: (.+)$`)
	reHeredoc  = regexp.MustCompile(`<<-?\s*["']?(\w+)["']?`)
	reScript   = regexp.MustCompile(`["'][wax]b?\+?["']|writeFile|write_text|write_bytes|\.write\(|\.save|savefig|screenshot|to_csv|to_excel|to_html|createWriteStream|\.dump\(`)
	reReads    = regexp.MustCompile(`open\(|\.read|read_|load\(|readFile`)
	reAssigned = regexp.MustCompile(`(\w+)\s*=[^=]`)
)

// namesIn are the names of deliverables in text.
func namesIn(text string) []string {
	return slices.DeleteFunc(reFileName.FindAllString(text, -1), func(name string) bool {
		ext := DeliverableExt("/" + name)
		return deliverableExts[ext] == "" && ext != ".gz" && ext != ".tar.gz"
	})
}

// pathsIn are the deliverables in text as it spells them, with what it says of their folder: "/a/b.md", "b/c.md" or
// "c.md". A folder in a variable is somewhere: "*/c.md".
func pathsIn(text string) (paths []string) {
	for _, p := range rePathName.FindAllString(text, -1) {
		if i := strings.LastIndex(p, "$"); i >= 0 {
			if _, p, _ = strings.Cut(p[i:], "/"); p != "" {
				p = "*/" + p
			}
		}
		if ext := DeliverableExt("/" + p); p == "" || deliverableExts[ext] == "" && ext != ".gz" && ext != ".tar.gz" {
			continue
		}
		if p = path.Clean(p); strings.HasPrefix(p, "../") {
			p = path.Base(p)
		}
		paths = append(paths, p)
	}
	return paths
}

// writtenPaths are the files, as pathsIn spells them, a tool call other than creates and changes wrote.
func writtenPaths(tool string, raw json.RawMessage) (names []string) {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		var patch string // a freeform tool's input is one string
		if json.Unmarshal(raw, &patch) != nil {
			return nil
		}
		in = map[string]any{"input": patch}
	}
	switch name := toolName(tool); {
	case name == "apply_patch":
		for _, v := range in {
			text, _ := v.(string)
			for _, m := range rePatched.FindAllStringSubmatch(text, -1) {
				names = append(names, pathsIn(m[1]+m[2])...)
			}
		}
	case slices.Contains([]string{"bash", "shell", "run_command", "exec_command", "shell_command", "local_shell", "execute_command", "run_terminal_cmd"}, name):
		for _, key := range []string{"command", "cmd", "CommandLine"} {
			switch v := in[key].(type) {
			case string:
				names = append(names, shellWrites(v)...)
			case []any:
				if len(v) > 0 {
					last, _ := v[len(v)-1].(string) // ["bash", "-lc", "…"]
					names = append(names, shellWrites(last)...)
				}
			}
		}
	default:
		for key, v := range in {
			key = strings.ToLower(key)
			if text, ok := v.(string); ok && (strings.HasPrefix(key, "out") || strings.HasPrefix(key, "save") || strings.HasPrefix(key, "dest") ||
				strings.Contains(name, "screenshot") && (key == "path" || key == "filename" || key == "file_path")) {
				names = append(names, pathsIn(text)...)
			}
		}
	}
	return names
}

// looks are commands that show, compare or pass on what they are given. What they write goes through ">" or "-o".
var looks = strings.Fields(`ls cat bat head tail less more grep egrep rg ag wc file stat du df find fd tree diff cmp comm sha256sum sha1sum
	md5sum cksum echo printf test [ [[ realpath readlink basename dirname jq yq awk sed sort uniq cut tr column xxd od strings identify exiftool
	ffprobe pdfinfo open xdg-open rm rmdir mkdir touch chmod chown cd pushd popd export set source . git gh glab curl wget ssh tar unzip gunzip
	zcat which type sleep wait kill pkill pgrep ps for if fi while case esac true false read`)

// lastArgument are commands that write their last argument.
var lastArgument = []string{"cp", "mv", "rsync", "scp", "install", "ln", "pdftotext", "convert", "magick"}

// command is one simple command: its words without their quotes, and the files it writes by ">".
type command struct{ words, into []string }

// commandsIn splits a command line where the shell does: not inside quotes, so that a pattern with "|" in it is one word.
func commandsIn(line string) (all []command) {
	var cur command
	var word strings.Builder
	started, redirect := false, false
	endWord := func() {
		if started {
			if redirect {
				cur.into = append(cur.into, word.String())
			} else {
				cur.words = append(cur.words, word.String())
			}
			redirect = false
		}
		word.Reset()
		started = false
	}
	endCommand := func() {
		endWord()
		redirect = false
		if len(cur.words)+len(cur.into) > 0 {
			all = append(all, cur)
		}
		cur = command{}
	}
	var quote rune
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' && i+1 < len(runes) {
				i++
				word.WriteRune(runes[i])
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, started = r, true
		case r == '\\' && i+1 < len(runes):
			if i++; runes[i] != '\n' {
				word.WriteRune(runes[i])
				started = true
			}
		case r == '#' && !started:
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
		case r == '>':
			if text := word.String(); text == "1" || text == "2" { // 2>
				word.Reset()
				started = false
			}
			endWord()
			for i+1 < len(runes) && (runes[i+1] == '>' || runes[i+1] == '|') {
				i++
			}
			redirect = true
		case r == '&' && redirect && !started: // >&2
			word.WriteRune(r)
			started = true
		case strings.ContainsRune(";|\n&()", r):
			endCommand()
		case r == ' ' || r == '\t' || r == '<':
			endWord()
		default:
			word.WriteRune(r)
			started = true
		}
	}
	endCommand()
	return all
}

// shellWrites are the names of the files a command line may have written. Only a file a reply also names by its path is
// listed for it.
func shellWrites(line string) (names []string) {
	line, scripts := cutHeredocs(line)
	for _, script := range scripts {
		for _, name := range scriptWrites(script) {
			names = append(names, strings.TrimPrefix(name, "*/"))
		}
	}
	dir := "" // as far as "cd" says
	for _, cmd := range commandsIn(line) {
		if words := commandWords(cmd.words); len(words) == 2 && words[0] == "cd" {
			if dir = ""; !strings.Contains(words[1], "$") {
				dir = words[1]
			}
			continue
		}
		for _, name := range cmd.writes() {
			if dir != "" && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "~/") && !strings.HasPrefix(name, "*/") {
				name = path.Join(dir, name)
			}
			names = append(names, strings.TrimPrefix(name, "*/"))
		}
	}
	return names
}

func (cmd command) writes() (names []string) {
	for _, file := range cmd.into {
		names = append(names, pathsIn(file)...)
	}
	words := commandWords(cmd.words)
	if len(words) == 0 {
		return names
	}
	program, args := words[0][strings.LastIndex(words[0], "/")+1:], words[1:]
	if program == "docker" && len(args) > 0 && args[0] == "cp" {
		program, args = "cp", args[1:]
	}
	var plain, out []string // the arguments that are not options or what they read, and those named as output
	for i := 0; i < len(args); i++ {
		option, value, joined := strings.Cut(args[i], "=")
		name := strings.ToLower(strings.TrimLeft(option, "-"))
		switch {
		case !strings.HasPrefix(option, "-"):
			plain = append(plain, args[i])
			continue
		case !joined && i+1 < len(args) && (name == "c" || name == "e" || name == "lc" || name == "eval"):
			if name == "lc" || program == "bash" || program == "sh" || program == "zsh" {
				return append(names, shellWrites(args[i+1])...)
			}
			return append(names, scriptWrites(args[i+1])...)
		case !joined && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-"):
			value = args[i+1]
		}
		writes := name == "o" || strings.HasPrefix(name, "out")
		if writes {
			out = append(out, value)
		}
		if !joined && value != "" && (writes || name == "i" || strings.HasPrefix(name, "in") || name == "from" || name == "src") {
			i++
		}
	}
	names = append(names, pathsIn(strings.Join(out, "\n"))...)
	switch {
	case slices.Contains(lastArgument, program):
		if len(plain) < 2 {
			break
		}
		last := len(plain) - 1
		if to := pathsIn(plain[last]); len(to) > 0 {
			names = append(names, to...)
		} else { // into a folder, under their own names
			folder := plain[last]
			for _, from := range pathsIn(strings.Join(plain[:last], "\n")) {
				if name := path.Base(from); strings.Contains(folder, "$") {
					names = append(names, "*/"+name)
				} else {
					names = append(names, path.Join(folder[strings.LastIndex(folder, ":")+1:], name))
				}
			}
		}
	case program == "tee", program == "zip" && len(plain) > 0:
		names = append(names, pathsIn(strings.Join(plain[:min(len(plain), 1)], "\n"))...)
	case program == "sed" && slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-i") }):
		names = append(names, pathsIn(strings.Join(args[1:], "\n"))...)
	case program == "tar" && len(args) > 1 && strings.Contains(args[0], "c"):
		names = append(names, pathsIn(args[1])...)
	case len(names) == 0 && !slices.Contains(looks, program) && program != "docker":
		names = append(names, pathsIn(strings.Join(plain, "\n"))...)
	}
	return names
}

// scriptWrites are the names a script writes: those in a statement that writes, or kept in a variable one uses.
func scriptWrites(script string) (names []string) {
	statements := strings.FieldsFunc(script, func(r rune) bool { return r == '\n' || r == ';' })
	var writing []string
	for _, statement := range statements {
		if reScript.MatchString(statement) {
			writing = append(writing, statement)
		}
	}
	for _, statement := range statements {
		found := pathsIn(statement)
		if len(found) == 0 {
			continue
		}
		uses := func(w string) bool { return w == statement }
		if m := reAssigned.FindStringSubmatch(statement); m != nil && !reReads.MatchString(statement) {
			variable := regexp.MustCompile(`\b` + m[1] + `\b`)
			uses = func(w string) bool { return w == statement || variable.MatchString(w) }
		}
		if slices.ContainsFunc(writing, uses) {
			names = append(names, found...)
		}
	}
	return names
}

// commandWords are a command's words after what only sets it up: variables, sudo, timeout 60.
func commandWords(words []string) []string {
	for len(words) > 0 {
		switch w := words[0]; {
		case w == "timeout" && len(words) > 1:
			words = words[2:]
		case slices.Contains([]string{"sudo", "nohup", "time", "env", "{", "}", "!", "do", "done", "then", "else"}, w),
			strings.Contains(w, "=") && !strings.HasPrefix(w, "-"):
			words = words[1:]
		default:
			return words
		}
	}
	return nil
}

// cutHeredocs takes the here-documents out of a command line and returns those given to a program that runs them; the
// text of a file being written names files it is about, not files it writes.
func cutHeredocs(line string) (rest string, scripts []string) {
	var out []string
	lines := strings.Split(line, "\n")
	for i := 0; i < len(lines); i++ {
		m := reHeredoc.FindStringSubmatchIndex(lines[i])
		if m == nil {
			out = append(out, lines[i])
			continue
		}
		before, tag := lines[i][:m[0]], lines[i][m[2]:m[3]]
		out = append(out, before+" "+lines[i][m[1]:])
		start := i + 1
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != tag; i++ {
		}
		if all := commandsIn(before); len(all) > 0 {
			if words := commandWords(all[len(all)-1].words); len(words) > 0 && !slices.Contains(looks, words[0]) && words[0] != "tee" {
				scripts = append(scripts, strings.Join(lines[start:min(i, len(lines))], "\n"))
			}
		}
	}
	return strings.Join(out, "\n"), scripts
}
