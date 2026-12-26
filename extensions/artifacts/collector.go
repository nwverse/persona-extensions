package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	messagesPerPage = 500
	// A reading stops after this many pages; the rest is read on from there the next time.
	pagesMost = 60

	readingMost        = 5 * time.Minute
	firstWaitMost      = 3 * time.Second
	conversationsMost  = 64 // kept in memory
	defaultCacheTTL    = 45 * time.Second
	maxHTTPResponseMiB = 32
)

type hubMachine struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Hostname string `json:"hostname"`
}

// errGone is a conversation the hub does not have, or does not let this extension read: it says the same of both. What
// was made in it is unknown, which is not the same as nothing.
var errGone = errors.New("not on the hub, or not for this extension")

type hubSessionItem struct {
	Seq       int             `json:"seq"`
	TS        time.Time       `json:"ts"`
	Role      string          `json:"role"`
	Kind      string          `json:"kind"`
	Text      string          `json:"text"`
	ToolName  string          `json:"tool_name"`
	ToolInput json.RawMessage `json:"tool_input"`
	Withdrawn bool            `json:"withdrawn"`
}

// itemsPage is one page of an Agent session, oldest first. History names the session's lines: once it changes, their
// numbers mean something else.
type itemsPage struct {
	Items     []hubSessionItem `json:"items"`
	MoreAfter bool             `json:"more_after"`
	History   string           `json:"history"`
}

// hubSource is what Artifacts reads from the hub: one conversation at a time, after the last line it knows.
type hubSource interface {
	Machines(ctx context.Context) ([]hubMachine, error)
	SessionCwd(ctx context.Context, machineID, sessionID string) (string, error)
	SessionItems(ctx context.Context, machineID, sessionID string, after int) (itemsPage, error)
	AssistantMessages(ctx context.Context, convID string, after int) (wire.AssistantMessagesResult, error)
}

// realHubSource talks to the hub over stdio RPC (assistant.read) and the scoped HTTP API (agents.read, machines.read).
type realHubSource struct {
	hub     *ext.Hub
	baseURL string
	token   string
	client  *http.Client
}

func newRealHubSource(hub *ext.Hub, baseURL, token string) *realHubSource {
	return &realHubSource{
		hub:     hub,
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (s *realHubSource) getJSON(ctx context.Context, path string, out any) error {
	if s == nil || s.baseURL == "" || s.token == "" {
		return errors.New("hub HTTP API not configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header = ext.HubHeaders(s.token)
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return fmt.Errorf("GET %s: %w", path, errGone)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GET %s: HTTP %d", path, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseMiB<<20+1))
	if err != nil {
		return err
	}
	if len(raw) > maxHTTPResponseMiB<<20 {
		return fmt.Errorf("GET %s: response too large", path)
	}
	return json.Unmarshal(raw, out)
}

func (s *realHubSource) Machines(ctx context.Context) ([]hubMachine, error) {
	var out struct {
		Machines []hubMachine `json:"machines"`
	}
	if err := s.getJSON(ctx, "/api/v1/machines", &out); err != nil {
		return nil, err
	}
	return out.Machines, nil
}

func (s *realHubSource) SessionCwd(ctx context.Context, machineID, sessionID string) (string, error) {
	var out struct {
		Cwd string `json:"cwd"`
	}
	err := s.getJSON(ctx, "/api/v1/sessions/"+url.PathEscape(machineID)+"/"+url.PathEscape(sessionID)+"/info", &out)
	return out.Cwd, err
}

func (s *realHubSource) SessionItems(ctx context.Context, machineID, sessionID string, after int) (page itemsPage, err error) {
	err = s.getJSON(ctx, fmt.Sprintf("/api/v1/sessions/%s/%s/items?after_seq=%d&lazy_images=1",
		url.PathEscape(machineID), url.PathEscape(sessionID), after), &page)
	return page, err
}

func (s *realHubSource) AssistantMessages(ctx context.Context, convID string, after int) (wire.AssistantMessagesResult, error) {
	if s == nil || s.hub == nil {
		return wire.AssistantMessagesResult{}, errors.New("hub RPC not configured")
	}
	res, err := s.hub.AssistantMessages(ctx, wire.AssistantMessagesParams{ID: convID, AfterSeq: &after, Limit: messagesPerPage})
	if err != nil {
		var coded *ext.Error
		if errors.As(err, &coded) && coded.Code == "not_found" {
			err = errGone
		}
		return wire.AssistantMessagesResult{}, err
	}
	return res, nil
}

// Focus is the one conversation the panel is shown beside: a Persona conversation, or an Agent session.
type Focus struct {
	MachineID string // an Agent session's computer; "" for a Persona conversation
	ID        string
}

// conversation is what one conversation is known to have made. Nothing in it comes from another conversation.
type conversation struct {
	files map[string]Artifact
	// cited are files an Agent named in passing. Its own are those it also handled with something other than a reading
	// tool (handled, by file name).
	cited   []Artifact
	handled map[string]bool

	after   int    // the last line read
	history string // itemsPage.History
	cwd     string

	whole  bool // read to its end at least once
	readAt time.Time
	err    error
	busy   chan struct{} // closed when the reading under way ends
	usedAt time.Time
}

func (cv *conversation) fork() *conversation {
	return &conversation{files: maps.Clone(cv.files), cited: slices.Clone(cv.cited), handled: maps.Clone(cv.handled),
		after: cv.after, history: cv.history, cwd: cv.cwd}
}

func emptyConversation() *conversation {
	return &conversation{files: map[string]Artifact{}, handled: map[string]bool{}}
}

// artifacts are the conversation's files, newest first.
func (cv *conversation) artifacts() []Artifact {
	files := maps.Clone(cv.files)
	for _, art := range cv.cited {
		if cv.handled[path.Base(art.CanonicalPath)] {
			addArtifact(files, art)
		}
	}
	return sortedArtifacts(files)
}

// Collector reads the files each conversation made, on demand, and keeps the conversations looked at in memory.
type Collector struct {
	source        hubSource
	home          HomeAliases
	localHostname string
	now           func() time.Time
	cacheTTL      time.Duration
	// firstWait is how long a page waits for a conversation nothing is known of.
	firstWait time.Duration
	// changed is told once a reading found something the page may not show yet.
	changed func()

	mu            sync.Mutex
	conversations map[Focus]*conversation
}

func NewCollector(source hubSource, homeDir string, now func() time.Time) *Collector {
	if now == nil {
		now = time.Now
	}
	host, _ := os.Hostname()
	return &Collector{
		source: source, home: NewHomeAliases(homeDir), localHostname: host, now: now,
		cacheTTL: defaultCacheTTL, firstWait: firstWaitMost, conversations: map[Focus]*conversation{},
	}
}

// Invalidate makes the next page of an Agent session read the hub again, and reports whether it was ever shown.
func (c *Collector) Invalidate(focus Focus) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv := c.conversations[focus]
	if cv != nil {
		cv.readAt = time.Time{}
	}
	return cv != nil
}

// Lookup finds a file by ID among the conversations looked at; pictures are asked for by ID alone.
func (c *Collector) Lookup(id string) (Artifact, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cv := range c.conversations {
		if art, ok := cv.files[id]; ok {
			return art, true
		}
		for _, art := range cv.cited {
			if art.ID == id && cv.handled[path.Base(art.CanonicalPath)] {
				return art, true
			}
		}
	}
	return Artifact{}, false
}

// Show answers a page with the files of one conversation. What is known shows at once while the hub is read behind it
// and changed tells when there is more; a conversation nothing is known of, or one the user refreshed (force: read again
// from its first line), gets a moment first. done is false while the first reading goes on.
func (c *Collector) Show(ctx context.Context, focus Focus, force bool) (files []Artifact, done bool, err error) {
	c.mu.Lock()
	cv := c.conversations[focus]
	if cv == nil {
		cv = emptyConversation()
		c.conversations[focus] = cv
		c.dropOldest(focus)
	}
	cv.usedAt = c.now()
	if cv.busy == nil && (force || cv.readAt.IsZero() || c.now().Sub(cv.readAt) >= c.cacheTTL) {
		cv.busy = make(chan struct{})
		go c.read(focus, cv, force)
	}
	busy, wait := cv.busy, force || !cv.whole
	c.mu.Unlock()
	if busy != nil && wait {
		select {
		case <-busy:
		case <-time.After(c.firstWait):
		case <-ctx.Done():
		}
	}
	c.mu.Lock()
	files, done, err = cv.artifacts(), cv.whole || cv.busy == nil, cv.err
	c.mu.Unlock()
	for i := range files {
		if files[i].IsLocal {
			files[i].Missing, files[i].Unreadable = LocalFileState(files[i], c.home.Home)
		}
	}
	return files, done, err
}

// dropOldest forgets the conversation looked at longest ago when there are too many; c.mu is held.
func (c *Collector) dropOldest(keep Focus) {
	if len(c.conversations) <= conversationsMost {
		return
	}
	var oldest Focus
	var at time.Time
	for focus, cv := range c.conversations {
		if focus != keep && cv.busy == nil && (at.IsZero() || cv.usedAt.Before(at)) {
			oldest, at = focus, cv.usedAt
		}
	}
	if !at.IsZero() {
		delete(c.conversations, oldest)
	}
}

// read reads cv on from its last line, or from its first one, and then lets go of cv.busy.
func (c *Collector) read(focus Focus, cv *conversation, anew bool) {
	ctx, cancel := context.WithTimeout(context.Background(), readingMost)
	defer cancel()
	c.mu.Lock()
	before, next := cv.artifacts(), cv.fork()
	c.mu.Unlock()
	if anew {
		next = emptyConversation()
	}
	add := c.readMessages
	if focus.MachineID != "" {
		add = c.readItems
	}
	var err error
	for more, pages := true, 0; more && err == nil && pages < pagesMost; pages++ {
		if more, err = add(ctx, focus, next); err == nil {
			c.mu.Lock()
			if !cv.whole { // the first reading shows what it has found so far
				part := next.fork()
				cv.files, cv.cited, cv.handled = part.files, part.cited, part.handled
			}
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	first := !cv.whole
	if err == nil {
		cv.files, cv.cited, cv.handled = next.files, next.cited, next.handled
		cv.after, cv.history, cv.cwd, cv.whole = next.after, next.history, next.cwd, true
	}
	cv.err, cv.readAt = err, c.now()
	news := first || !slices.Equal(before, cv.artifacts())
	close(cv.busy)
	cv.busy = nil
	c.mu.Unlock()
	if news && c.changed != nil {
		c.changed()
	}
}

// readMessages adds the next page of a Persona conversation. Its replies talk about files Agents made all the time, so
// only a file a reply hands over is the conversation's own: a "file:" line, or a link or picture that opens it.
func (c *Collector) readMessages(ctx context.Context, focus Focus, cv *conversation) (more bool, err error) {
	page, err := c.source.AssistantMessages(ctx, focus.ID, cv.after)
	if err != nil {
		return false, err
	}
	for _, msg := range page.Messages {
		cv.after = max(cv.after, msg.Seq)
		if msg.Role != wire.AssistantRoleAssistant {
			continue
		}
		for _, m := range ExtractDeliverablePathsForHome(msg.Text, c.home) {
			if !m.Explicit && !m.Linked {
				continue
			}
			if art, ok := c.artifact(m.Path, true, "", "", msg.At); ok {
				addArtifact(cv.files, art)
			}
		}
	}
	if page.NextSeq == nil || *page.NextSeq < cv.after {
		return false, nil
	}
	more = *page.NextSeq > cv.after || len(page.Messages) > 0
	cv.after = *page.NextSeq
	return more, nil
}

// readItems adds the next page of an Agent session: the files it handed over, and those it named after handling them.
func (c *Collector) readItems(ctx context.Context, focus Focus, cv *conversation) (more bool, err error) {
	page, err := c.source.SessionItems(ctx, focus.MachineID, focus.ID, cv.after)
	if err != nil {
		return false, err
	}
	if cv.history != "" && page.History != "" && page.History != cv.history {
		*cv = *emptyConversation()
		return true, nil
	}
	cv.history = page.History
	machineID, machineName, home := "", "", c.home
	if len(page.Items) > 0 {
		if machineID, machineName, err = c.machine(ctx, focus.MachineID); err != nil {
			return false, err
		}
	}
	if machineID != "" {
		home = HomeAliases{}
	}
	start := cv.after
	for _, it := range page.Items {
		if it.Seq <= start { // a computer that does not page this way answers everything
			continue
		}
		cv.after = max(cv.after, it.Seq)
		if it.Withdrawn {
			continue
		}
		switch {
		case it.Kind == "tool_use" && handsOver(it.ToolName):
			for _, p := range toolPaths(it.ToolInput) {
				if art, ok := c.artifact(c.absolute(ctx, focus, cv, p), true, machineID, machineName, it.TS); ok {
					addArtifact(cv.files, art)
				}
			}
		case it.Kind == "tool_use" && !onlyReads(it.ToolName):
			for _, name := range fileNames(it.ToolInput) {
				cv.handled[name] = true
			}
		case it.Kind == "text" && it.Role == "assistant":
			for _, m := range ExtractDeliverablePathsForHome(it.Text, home) {
				art, ok := c.artifact(m.Path, m.Explicit, machineID, machineName, it.TS)
				switch {
				case ok && m.Explicit:
					addArtifact(cv.files, art)
				case ok:
					cv.cited = append(cv.cited, art)
				}
			}
		}
	}
	return page.MoreAfter && cv.after > start, nil
}

// machine tells a computer's ID and name for a file on it; both are "" on the hub's own computer.
func (c *Collector) machine(ctx context.Context, id string) (machineID, name string, err error) {
	machines, err := c.source.Machines(ctx)
	if err != nil {
		return "", "", err
	}
	for _, m := range machines {
		if m.ID != id {
			continue
		}
		if strings.EqualFold(m.Kind, "local") || c.localHostname != "" && strings.EqualFold(m.Hostname, c.localHostname) {
			return "", "", nil
		}
		if name = strings.TrimSpace(m.Name); name != "" {
			return id, name, nil
		}
	}
	return id, id, nil
}

// artifact is the file at raw when it is a deliverable; machineID is "" on the hub's own computer.
func (c *Collector) artifact(raw string, explicit bool, machineID, machineName string, at time.Time) (Artifact, bool) {
	home := c.home
	if machineID != "" {
		home = HomeAliases{}
	}
	kind, extName, canon, ok := ClassifyPathWithHome(raw, explicit, home, machineID != "")
	if !ok {
		return Artifact{}, false
	}
	return Artifact{
		ID: MakeArtifactID(machineID, canon), Title: path.Base(canon), Path: canon, CanonicalPath: canon,
		Kind: kind, Extension: extName, MachineID: machineID, MachineName: machineName, IsLocal: machineID == "",
		UpdatedAt: at, UpdateCount: 1,
	}, true
}

// absolute completes a path a tool was given relative to the session's folder.
func (c *Collector) absolute(ctx context.Context, focus Focus, cv *conversation, p string) string {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") {
		return p
	}
	if cv.cwd == "" {
		cv.cwd, _ = c.source.SessionCwd(ctx, focus.MachineID, focus.ID)
	}
	if cv.cwd == "" {
		return ""
	}
	return filepath.Join(cv.cwd, p)
}

var reFileName = regexp.MustCompile(`[^\s"'\\/=<>|;&(){}\[\],:` + "`" + `]+\.[A-Za-z0-9]{1,8}`)

// fileNames are the names of possible deliverables anywhere in a tool's input.
func fileNames(raw json.RawMessage) (names []string) {
	var in any
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			for _, name := range reFileName.FindAllString(v, -1) {
				if ext := DeliverableExt("/" + name); deliverableExts[ext] != "" || ext == ".gz" || ext == ".tar.gz" {
					names = append(names, name)
				}
			}
		case []any:
			for _, one := range v {
				walk(one)
			}
		case map[string]any:
			for _, one := range v {
				walk(one)
			}
		}
	}
	walk(in)
	return names
}

// handsOver reports a tool whose only purpose is to give the user a file.
func handsOver(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "senduserfile", "send_user_file", "artifact", "create_artifact":
		return true
	}
	return false
}

func onlyReads(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "read", "read_file", "view", "view_file", "view_image", "grep", "glob", "ls", "list_dir", "grep_search":
		return true
	}
	return false
}

func toolPaths(raw json.RawMessage) (paths []string) {
	var in map[string]any
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	for _, key := range []string{"path", "file_path", "Path", "TargetFile", "filename", "file", "files"} {
		switch v := in[key].(type) {
		case string:
			paths = append(paths, v)
		case []any:
			for _, one := range v {
				if p, ok := one.(string); ok {
					paths = append(paths, p)
				}
			}
		}
	}
	return slices.DeleteFunc(paths, func(p string) bool { return strings.TrimSpace(p) == "" })
}
