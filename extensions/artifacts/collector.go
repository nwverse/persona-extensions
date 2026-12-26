package main

import (
	"cmp"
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
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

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
	closedTTL          = 10 * time.Second // the hub also keeps a conversation back while it looks through its latest turn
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
	ToolUseID string          `json:"tool_use_id"`
	Outcome   *struct {
		DurationMS int64 `json:"duration_ms"`
	} `json:"outcome"`
	Withdrawn bool `json:"withdrawn"`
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

// conversation is what one conversation is known to have made. Nothing in it comes from another conversation. Its own
// are the files it handed over, and those it wrote and also spoke of in a reply.
type conversation struct {
	files map[string]Artifact
	// cited are files a reply named by path; written are files a tool wrote, by the whole path (wrote, created with it)
	// or as a command spelled it (names). said are the file names in replies.
	cited   []Artifact
	wrote   map[string]Artifact
	created map[string]bool
	names   map[string]bool
	said    map[string]bool
	// shell follows the commands of a Persona conversation, whose own files are only those it wrote itself; nil for an
	// Agent session, where one it hands over is its own too.
	shell *ownShell
	// runs are the commands of a Persona conversation that wrote files, or named some they may have written.
	runs []commandRun

	id      string
	local   bool   // its files are on the hub's own computer
	host    string // the computer the session is on
	after   int    // the last line read
	texts   int    // of a Persona conversation, the last line read of its words (assistant.messages)
	history string // itemsPage.History
	cwd     string
	blind   bool // the hub gives this conversation's words but not its tool calls

	whole  bool // read to its end at least once
	readAt time.Time
	err    error
	busy   chan struct{} // closed when the reading under way ends
	usedAt time.Time
}

func (cv *conversation) fork() *conversation {
	next := *cv
	next.files, next.cited, next.wrote = maps.Clone(cv.files), slices.Clone(cv.cited), maps.Clone(cv.wrote)
	next.created, next.names, next.said = maps.Clone(cv.created), maps.Clone(cv.names), maps.Clone(cv.said)
	next.runs = slices.Clone(cv.runs)
	if cv.shell != nil {
		next.shell = &ownShell{home: cv.shell.home}
	}
	return &next
}

// take makes next's files cv's own, and its place in the conversation too once it was read to the end.
func (cv *conversation) take(next *conversation) {
	whole, readAt, err, busy, usedAt := cv.whole, cv.readAt, cv.err, cv.busy, cv.usedAt
	*cv = *next
	cv.whole, cv.readAt, cv.err, cv.busy, cv.usedAt = whole, readAt, err, busy, usedAt
}

func emptyConversation() *conversation {
	return &conversation{files: map[string]Artifact{}, wrote: map[string]Artifact{}, created: map[string]bool{}, names: map[string]bool{}, said: map[string]bool{}}
}

// artifacts are the conversation's files, newest first.
func (cv *conversation) artifacts() []Artifact {
	files := maps.Clone(cv.files)
	for _, art := range cv.cited {
		if _, wrote := cv.wrote[art.ID]; wrote || cv.commanded(art.CanonicalPath) {
			addArtifact(files, art)
		}
	}
	for id, art := range cv.wrote {
		if _, listed := files[id]; !listed && cv.created[id] && cv.speaksOf(path.Base(art.CanonicalPath)) {
			files[id] = art
		}
	}
	return sortedArtifacts(files)
}

// commanded reports whether a command wrote the file at p: by its whole path, or by as much of its end as the command said.
func (cv *conversation) commanded(p string) bool {
	if cv.shell != nil {
		return cv.names[p] || cv.wroteByCommand(p)
	}
	for end := p; ; {
		if cv.names[end] {
			return true
		}
		i := strings.Index(end, "/")
		if i < 0 {
			return false
		}
		end = end[i+1:]
	}
}

// speaksOf reports whether a reply has the file name, also right after a word of a language without spaces.
func (cv *conversation) speaksOf(name string) bool {
	if cv.said[name] {
		return true
	}
	for said := range cv.said {
		if before, ok := strings.CutSuffix(said, name); ok {
			if r, _ := utf8.DecodeLastRuneInString(before); r > unicode.MaxASCII {
				return true
			}
		}
	}
	return false
}

// add puts what a tool call wrote or handed over in cv.
func (cv *conversation) add(it hubSessionItem, artifact func(raw string, explicit bool) (Artifact, bool)) {
	switch {
	case handsOver(it.ToolName):
		for _, p := range toolPaths(it.ToolInput) {
			if art, ok := artifact(p, true); ok && cv.shell == nil {
				addArtifact(cv.files, art)
			} else if ok {
				cv.cited = append(cv.cited, art)
			}
		}
	case cv.shell != nil && changes(it.ToolName) && !adds(it.ToolInput): // it may be an Agent's
	case creates(it.ToolName), changes(it.ToolName):
		for _, p := range toolPaths(it.ToolInput) {
			if art, ok := artifact(p, true); ok {
				cv.names[art.CanonicalPath] = true // also one of a kind that is listed only when handed over
			}
			if art, ok := artifact(p, false); ok {
				addArtifact(cv.wrote, art)
				cv.created[art.ID] = cv.created[art.ID] || creates(it.ToolName) || cv.shell != nil
			}
		}
	case cv.shell != nil:
		canonical := func(p string) string {
			if art, ok := artifact(p, true); ok {
				return art.CanonicalPath
			}
			return p
		}
		cv.shell.made = func(p string) bool {
			p = canonical(p)
			return cv.names[p] || slices.ContainsFunc(cv.runs, func(run commandRun) bool { return slices.Contains(run.wrote, p) }) || cv.id != "" && strings.Contains(p, cv.id) || strings.Contains(p, "/generated_images/")
		}
		paths, named := cv.shell.writes(it.ToolName, it.ToolInput)
		for i, p := range paths {
			paths[i] = canonical(p)
		}
		if len(paths)+len(named) > 0 {
			cv.runs = append(cv.runs, commandRun{id: it.ToolUseID, wrote: paths, named: named, from: it.TS, to: it.TS})
		}
	default:
		for _, name := range writtenPaths(it.ToolName, it.ToolInput) {
			if strings.HasPrefix(name, "/") || strings.HasPrefix(name, "~/") {
				if art, ok := artifact(name, true); ok {
					name = art.CanonicalPath
				}
			}
			cv.names[strings.TrimPrefix(name, "*/")] = true
		}
	}
}

// hear takes in a reply. A file an Agent hands over is its own; any other named in it has to be written by it too.
func (cv *conversation) hear(text string, home HomeAliases, artifact func(raw string, explicit bool) (Artifact, bool)) {
	for _, name := range namesIn(text) {
		cv.said[name] = true
	}
	for _, m := range ExtractDeliverablePathsForHome(text, home) {
		given := m.Explicit || cv.shell != nil && m.Linked
		if art, ok := artifact(m.Path, given); ok && given && cv.shell == nil {
			addArtifact(cv.files, art)
		} else if ok {
			cv.cited = append(cv.cited, art)
		}
	}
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
		for _, art := range cv.artifacts() {
			if art.ID == id {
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
	if cv.busy == nil && (force || cv.readAt.IsZero() || c.now().Sub(cv.readAt) >= c.cacheTTL || errors.Is(cv.err, errGone) && c.now().Sub(cv.readAt) >= closedTTL) {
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
			if info, err := os.Stat(files[i].Path); err == nil {
				files[i].Heavy = info.Size() > maxImageFileBytes
			}
		}
	}
	return files, done, err
}

// Blind reports whether focus is a Persona conversation whose tool calls the hub does not give, so that nobody can tell
// which files it wrote.
func (c *Collector) Blind(focus Focus) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv := c.conversations[focus]
	return cv != nil && cv.whole && cv.blind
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
	add := c.readPersona
	if focus.MachineID != "" {
		add = c.readItems
	}
	var err error
	for more, pages := true, 0; more && err == nil && pages < pagesMost; pages++ {
		if more, err = add(ctx, focus, next); err == nil {
			c.mu.Lock()
			if !cv.whole { // the first reading shows what it has found so far
				cv.take(next.fork())
			}
			c.mu.Unlock()
		}
	}
	c.mu.Lock()
	first := !cv.whole
	if err == nil {
		cv.take(next)
		cv.whole = true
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

// readPersona adds the next page of a Persona conversation: its words, and then what its own tools wrote. The words come
// first each time. They follow what the user lets this extension read (personal information); once the hub keeps them
// back, the tool calls are not asked for either.
func (c *Collector) readPersona(ctx context.Context, focus Focus, cv *conversation) (more bool, err error) {
	page, err := c.source.AssistantMessages(ctx, focus.ID, cv.texts)
	if err != nil {
		return false, err
	}
	var items itemsPage
	if !cv.blind {
		if items, err = c.personaItems(ctx, focus.ID, cv); err != nil {
			return false, err
		}
	}
	if cv.history != "" && items.History != "" && items.History != cv.history {
		*cv = *emptyConversation()
		return true, nil
	}
	machineID, machineName, home, err := c.place(ctx, cv.host)
	if err != nil {
		return false, err
	}
	cv.local = machineID == ""
	if cv.id, cv.shell = focus.ID, cmp.Or(cv.shell, &ownShell{}); cv.shell.home == "" && cv.host != "" {
		cv.shell.home, _ = c.source.SessionCwd(ctx, cv.host, focus.ID) // without it, only whole paths are known
	}
	for _, msg := range page.Messages {
		cv.texts = max(cv.texts, msg.Seq)
		if msg.Role == wire.AssistantRoleAssistant {
			cv.hear(msg.Text, home, func(raw string, explicit bool) (Artifact, bool) {
				return c.artifact(raw, explicit, machineID, machineName, msg.At)
			})
		}
	}
	if page.NextSeq != nil && *page.NextSeq >= cv.texts {
		more = *page.NextSeq > cv.texts || len(page.Messages) > 0
		cv.texts = *page.NextSeq
	}
	moreItems := c.addItems(ctx, focus.ID, cv, items, machineID, machineName, home, false)
	return more || moreItems, nil
}

// personaItems reads on in the session behind a Persona conversation. The hub does not say which computer it is on, so
// the first time the computers are asked, the hub's own first; blind when none has it for this extension.
func (c *Collector) personaItems(ctx context.Context, id string, cv *conversation) (itemsPage, error) {
	if cv.host != "" {
		page, err := c.source.SessionItems(ctx, cv.host, id, cv.after)
		if errors.Is(err, errGone) {
			cv.blind = true
			return itemsPage{}, nil
		}
		return page, err
	}
	machines, err := c.source.Machines(ctx)
	if err != nil {
		return itemsPage{}, err
	}
	slices.SortStableFunc(machines, func(a, b hubMachine) int { return cmp.Compare(c.remote(a), c.remote(b)) })
	for _, m := range machines {
		if page, err := c.source.SessionItems(ctx, m.ID, id, 0); err == nil {
			cv.host = m.ID
			return page, nil
		}
	}
	cv.blind = true
	return itemsPage{}, nil
}

// readItems adds the next page of an Agent session.
func (c *Collector) readItems(ctx context.Context, focus Focus, cv *conversation) (more bool, err error) {
	cv.host = focus.MachineID
	page, err := c.source.SessionItems(ctx, cv.host, focus.ID, cv.after)
	if err != nil {
		return false, err
	}
	if cv.history != "" && page.History != "" && page.History != cv.history {
		*cv = *emptyConversation()
		return true, nil
	}
	machineID, machineName, home, err := c.place(ctx, cv.host)
	if err != nil {
		return false, err
	}
	return c.addItems(ctx, focus.ID, cv, page, machineID, machineName, home, true), nil
}

// addItems adds a page of a session's lines: its tool calls and, for an Agent (words), its replies.
func (c *Collector) addItems(ctx context.Context, id string, cv *conversation, page itemsPage, machineID, machineName string, home HomeAliases, words bool) (more bool) {
	if page.History != "" {
		cv.history = page.History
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
		case it.Kind == "tool_result" && cv.shell != nil:
			for i := len(cv.runs) - 1; i >= 0; i-- {
				if cv.runs[i].id == it.ToolUseID {
					cv.runs[i].end(it)
					break
				}
			}
		case it.Kind == "tool_use":
			cv.add(it, func(raw string, explicit bool) (Artifact, bool) {
				return c.artifact(c.absolute(ctx, id, cv, raw), explicit, machineID, machineName, it.TS)
			})
		case words && it.Kind == "text" && it.Role == "assistant":
			cv.hear(it.Text, home, func(raw string, explicit bool) (Artifact, bool) {
				return c.artifact(raw, explicit, machineID, machineName, it.TS)
			})
		}
	}
	return page.MoreAfter && cv.after > start
}

// remote is 0 for the hub's own computer.
func (c *Collector) remote(m hubMachine) int {
	if strings.EqualFold(m.Kind, "local") || c.localHostname != "" && strings.EqualFold(m.Hostname, c.localHostname) {
		return 0
	}
	return 1
}

// place tells what a file on computer id is recorded with; all of it is the hub's own computer's when id is "".
func (c *Collector) place(ctx context.Context, id string) (machineID, name string, home HomeAliases, err error) {
	if id == "" {
		return "", "", c.home, nil
	}
	if machineID, name, err = c.machine(ctx, id); err != nil || machineID == "" {
		return "", "", c.home, err
	}
	return machineID, name, HomeAliases{}, nil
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
		if c.remote(m) == 0 {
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
func (c *Collector) absolute(ctx context.Context, id string, cv *conversation, p string) string {
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~/") {
		return p
	}
	if cv.cwd == "" {
		cv.cwd, _ = c.source.SessionCwd(ctx, cv.host, id)
	}
	if cv.cwd == "" {
		return ""
	}
	return filepath.Join(cv.cwd, p)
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
