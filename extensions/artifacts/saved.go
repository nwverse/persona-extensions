package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// What was read of a conversation is kept in the extension's cache folder, so that after a restart only what is new has
// to be read. It holds file paths and names, when and how the conversation wrote or named them, and how far it was read:
// no messages. It only saves time. It is shown once the hub said again that the conversation may be read and that its
// lines are still the same ones, and left out in every doubt.

const (
	// savedRules changes with the format, and whenever other files are taken for a conversation's own (own.go,
	// written.go, classify.go): what was kept by other rules is not used.
	savedRules    = 1
	savedMost     = conversationsMost
	savedBytes    = 2 << 20 // a conversation that takes more is read from its start each time
	savedFor      = 30 * 24 * time.Hour
	savedFolder   = "conversations"
	savedWaitMore = 3 * time.Second // a page waits so much longer for a list that was kept
	readAnewAfter = 24 * time.Hour  // since it was read from the start: files of messages taken back go
)

type savedFile struct {
	Path  string    `json:"path"`
	At    time.Time `json:"at"`
	Count int       `json:"count,omitempty"`
	New   bool      `json:"new,omitempty"` // the conversation created it
}

type savedRun struct {
	ID    string    `json:"id,omitempty"`
	Wrote []string  `json:"wrote,omitempty"`
	Named []string  `json:"named,omitempty"`
	From  time.Time `json:"from"`
	To    time.Time `json:"to"`
}

type savedConversation struct {
	Rules   int         `json:"rules"`
	Focus   Focus       `json:"focus"`
	Host    string      `json:"host"`
	Cwd     string      `json:"cwd,omitempty"`
	Home    string      `json:"home,omitempty"`
	After   int         `json:"after"`
	History string      `json:"history"`
	Start   time.Time   `json:"start"` // when it was last read from its start
	Files   []savedFile `json:"files,omitempty"`
	Cited   []savedFile `json:"cited,omitempty"`
	Wrote   []savedFile `json:"wrote,omitempty"`
	Names   []string    `json:"names,omitempty"`
	Said    []string    `json:"said,omitempty"`
	Runs    []savedRun  `json:"runs,omitempty"`
}

// savedStore keeps one file for each conversation in dir; "" keeps nothing.
type savedStore struct {
	dir string
	now func() time.Time
}

func (s savedStore) file(focus Focus) string {
	sum := sha256.Sum256([]byte(focus.MachineID + "\x00" + focus.ID))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

func (s savedStore) load(focus Focus) *savedConversation {
	if s.dir == "" {
		return nil
	}
	name := s.file(focus)
	info, err := os.Stat(name)
	if err != nil || info.Size() > savedBytes || s.now().Sub(info.ModTime()) > savedFor {
		return nil
	}
	raw, err := os.ReadFile(name)
	var saved savedConversation
	if err != nil || json.Unmarshal(raw, &saved) != nil || saved.Rules != savedRules || saved.Focus != focus || saved.After <= 0 || saved.History == "" {
		return nil
	}
	return &saved
}

func (s savedStore) has(focus Focus) bool {
	if s.dir == "" {
		return false
	}
	_, err := os.Stat(s.file(focus))
	return err == nil
}

func (s savedStore) drop(focus Focus) {
	if s.dir != "" {
		_ = os.Remove(s.file(focus))
	}
}

// save replaces what is kept of focus in one step, so a program that ends midway leaves the one before.
func (s savedStore) save(saved *savedConversation) {
	if s.dir == "" {
		return
	}
	raw, err := json.Marshal(saved)
	if err != nil || len(raw) > savedBytes || saved.History == "" {
		s.drop(saved.Focus)
		return
	}
	if os.MkdirAll(s.dir, 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(s.dir, "new-*")
	if err != nil {
		return
	}
	_, err = tmp.Write(raw)
	if err = cmp.Or(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), s.file(saved.Focus))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	s.prune()
}

// prune leaves the conversations kept most recently.
func (s savedStore) prune() {
	entries, _ := os.ReadDir(s.dir)
	var files []fs.FileInfo
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !e.IsDir() {
			if strings.HasSuffix(e.Name(), ".json") {
				files = append(files, info)
			} else if s.now().Sub(info.ModTime()) > time.Hour { // left by a program that ended midway
				_ = os.Remove(filepath.Join(s.dir, e.Name()))
			}
		}
	}
	slices.SortFunc(files, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	for i, info := range files {
		if i >= savedMost || s.now().Sub(info.ModTime()) > savedFor {
			_ = os.Remove(filepath.Join(s.dir, info.Name()))
		}
	}
}

func savedFiles(files []Artifact, created map[string]bool) (out []savedFile) {
	for _, art := range files {
		out = append(out, savedFile{Path: art.Path, At: art.UpdatedAt, Count: art.UpdateCount, New: created[art.ID]})
	}
	return out
}

func sortedNames(names map[string]bool) (out []string) {
	for name, on := range names {
		if on {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// keep is what is kept of cv.
func (cv *conversation) keep(focus Focus) *savedConversation {
	saved := &savedConversation{
		Rules: savedRules, Focus: focus, Host: cv.host, Cwd: cv.cwd, After: cv.after, History: cv.history, Start: cv.start,
		Files: savedFiles(sortedArtifacts(cv.files), nil), Cited: savedFiles(cv.cited, nil), Wrote: savedFiles(sortedArtifacts(cv.wrote), cv.created),
		Names: sortedNames(cv.names), Said: sortedNames(cv.said),
	}
	if cv.shell != nil {
		saved.Home = cv.shell.home
	}
	for _, run := range cv.runs {
		saved.Runs = append(saved.Runs, savedRun{ID: run.id, Wrote: run.wrote, Named: run.named, From: run.from, To: run.to})
	}
	return saved
}

// restore is the conversation as it was kept. Every path goes through the path policy again.
func (c *Collector) restore(saved *savedConversation, at place) *conversation {
	cv := emptyConversation()
	cv.host, cv.cwd, cv.after, cv.history, cv.start = saved.Host, saved.Cwd, saved.After, saved.History, saved.Start
	file := func(f savedFile) (Artifact, bool) {
		art, ok := c.artifact(f.Path, true, at.machineID, at.name, f.At)
		art.UpdateCount = max(f.Count, 1)
		return art, ok
	}
	for _, f := range saved.Files {
		if art, ok := file(f); ok {
			cv.files[art.ID] = art
		}
	}
	for _, f := range saved.Cited {
		if art, ok := file(f); ok {
			cv.cited = append(cv.cited, art)
		}
	}
	for _, f := range saved.Wrote {
		if art, ok := file(f); ok {
			cv.wrote[art.ID], cv.created[art.ID] = art, f.New
		}
	}
	for _, name := range saved.Names {
		cv.names[name] = true
	}
	for _, name := range saved.Said {
		cv.said[name] = true
	}
	for _, run := range saved.Runs {
		cv.runs = append(cv.runs, commandRun{id: run.ID, wrote: run.Wrote, named: run.Named, from: run.From, to: run.To})
	}
	if saved.Focus.MachineID == "" {
		cv.id, cv.shell = saved.Focus.ID, &ownShell{home: saved.Home}
	}
	return cv
}
