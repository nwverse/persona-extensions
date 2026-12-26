package main

import (
	"encoding/json"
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
	rePatched  = regexp.MustCompile(`(?m)^\*\*\* (?:Add|Update) File: (.+)$|^\*\*\* Move to: (.+)$`)
	reHeredoc  = regexp.MustCompile(`<<-?\s*["']?(\w+)["']?`)
	reSegment  = regexp.MustCompile(`&&|\|\||[;|\n]`)
	reInto     = regexp.MustCompile(`(?:>>?|(?:^|\s)(?:-o|-O|--out(?:put)?(?:[-_]?(?:file|path))?)(?:\s+|=))\s*["']?([^\s"'<>|;&]+)`)
	reScript   = regexp.MustCompile(`["'][wax]b?\+?["']|writeFile|write_text|write_bytes|\.write\(|\.save|savefig|screenshot|to_csv|to_excel|to_html|createWriteStream|\.dump\(`)
	reInline   = regexp.MustCompile(`(?:^|\s)(?:-c|-e|--eval)\s`)
)

// namesIn are the names of deliverables in text.
func namesIn(text string) []string {
	return slices.DeleteFunc(reFileName.FindAllString(text, -1), func(name string) bool {
		ext := DeliverableExt("/" + name)
		return deliverableExts[ext] == "" && ext != ".gz" && ext != ".tar.gz"
	})
}

// writtenNames are the names of the files a tool call other than creates and changes wrote.
func writtenNames(tool string, raw json.RawMessage) (names []string) {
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
				names = append(names, namesIn(m[1]+m[2])...)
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
				names = append(names, namesIn(text)...)
			}
		}
	}
	return names
}

// looks are commands that show, compare or pass on what they are given. What they write goes through ">" or "-o".
var looks = strings.Fields(`ls cat bat head tail less more grep egrep rg ag wc file stat du df find fd tree diff cmp comm sha256sum sha1sum
	md5sum cksum echo printf test [ [[ realpath readlink basename dirname jq yq awk sed sort uniq cut tr column xxd od strings identify exiftool
	ffprobe pdfinfo open xdg-open rm rmdir mkdir touch chmod chown cd pushd popd export set source . git gh glab curl wget ssh tar unzip gunzip
	zcat which type sleep wait kill pkill pgrep ps for do done if then else fi while case esac true false read`)

// shellWrites are the names of the files a command line may have written. It errs on the side of naming one: only a file
// a reply also names by its path is listed for it.
func shellWrites(cmd string) (names []string) {
	cmd, scripts := cutHeredocs(cmd)
	for _, script := range scripts {
		if reScript.MatchString(script) {
			names = append(names, namesIn(script)...)
		}
	}
	for _, m := range reInto.FindAllStringSubmatch(cmd, -1) {
		names = append(names, namesIn(m[1])...)
	}
	if reInline.MatchString(cmd) { // a script in quotes: what looks like more commands is its code
		if reScript.MatchString(cmd) {
			names = append(names, namesIn(cmd)...)
		}
		return names
	}
	for _, segment := range reSegment.Split(cmd, -1) {
		words := commandWords(segment)
		if len(words) == 0 {
			continue
		}
		program, args := words[0][strings.LastIndex(words[0], "/")+1:], words[1:]
		if program == "docker" && len(args) > 0 {
			program, args = args[0], args[1:]
			if program != "cp" {
				continue
			}
		}
		switch {
		case slices.Contains([]string{"cp", "mv", "rsync", "scp", "install", "ln"}, program):
			if len(args) < 2 {
				continue
			}
			if to := namesIn(args[len(args)-1]); len(to) > 0 {
				names = append(names, to...)
			} else { // into a folder, under their own names
				names = append(names, namesIn(strings.Join(args[:len(args)-1], " "))...)
			}
		case program == "tee", program == "zip":
			names = append(names, namesIn(strings.Join(args[:min(len(args), 2)], " "))...)
		case program == "sed" && slices.ContainsFunc(args, func(a string) bool { return strings.HasPrefix(a, "-i") }),
			program == "tar" && len(args) > 0 && strings.Contains(args[0], "c"):
			names = append(names, namesIn(segment)...)
		case !slices.Contains(looks, program):
			names = append(names, namesIn(strings.Join(args, " "))...)
		}
	}
	return names
}

// commandWords are a command's words after what only sets it up: variables, sudo, timeout 60.
func commandWords(segment string) []string {
	words := strings.Fields(segment)
	for len(words) > 0 {
		switch w := words[0]; {
		case w == "timeout" && len(words) > 1:
			words = words[2:]
		case slices.Contains([]string{"sudo", "nohup", "time", "env", "(", "{", "!", "do", "then", "else"}, w),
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
func cutHeredocs(cmd string) (rest string, scripts []string) {
	var out []string
	lines := strings.Split(cmd, "\n")
	for i := 0; i < len(lines); i++ {
		out = append(out, lines[i])
		m := reHeredoc.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		start := i + 1
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != m[1]; i++ {
		}
		before, _, _ := strings.Cut(lines[start-1], "<<")
		parts := reSegment.Split(before, -1)
		if words := commandWords(parts[len(parts)-1]); len(words) > 0 && !slices.Contains(looks, words[0]) && words[0] != "tee" {
			scripts = append(scripts, strings.Join(lines[start:min(i, len(lines))], "\n"))
		}
	}
	return strings.Join(out, "\n"), scripts
}
