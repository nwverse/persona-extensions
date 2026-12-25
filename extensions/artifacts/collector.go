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
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	// Incremental refresh bounds (upper bound: 4 base + 8 convs + 12 sessions = 24 requests).
	defaultMaxConversations = 8
	defaultListConvsLimit   = 12
	defaultMaxTodosOpen     = 25
	defaultMaxTodosClosed   = 15
	defaultMaxSessions      = 12
	defaultSessionTurns     = 2
	defaultMsgLimit         = 40

	// One-time first-run backfill bounds (upper bound: 5 base + 16 convs + 20 sessions = 41 requests).
	backfillMaxConversations = 16
	backfillListConvsLimit   = 20
	backfillMaxTodosOpen     = 40
	backfillMaxTodosClosed   = 40
	backfillMaxSessions      = 20
	backfillSessionTurns     = 3
	backfillMsgLimit         = 100

	// Bounds of reading one conversation for the panel beside it (at most 6 + 12 requests; readOlder).
	focusMaxTodos = 200
	focusMsgLimit = 100
	// After its first reading a conversation is read back to its oldest Agent, a batch of sessions at a time, over
	// every task the hub lists. What these bounds leave out is said on the page.
	olderSessionsBatch = 40
	olderBatchesMost   = 8
	olderTodoPagesMost = 20
	olderAgain         = 10 * time.Minute

	maxConcurrentReads    = 6
	maxKnownArtifacts     = 3000
	backgroundRefreshMost = 5 * time.Minute
	firstWaitMost         = 3 * time.Second

	defaultCacheTTL      = 45 * time.Second
	maxHTTPResponseBytes = 8 << 20
)

// ConversationGroup represents one selectable conversation/session scope in the filter dropdown.
type ConversationGroup struct {
	ID        string
	Title     string
	UpdatedAt time.Time
	Count     int
	IsAgent   bool
}

// Catalog is one point-in-time snapshot of indexed deliverables and their conversation scopes.
type Catalog struct {
	Artifacts     []Artifact
	ByID          map[string]Artifact
	Conversations []ConversationGroup
	FetchedAt     time.Time
	RequestCount  int
	Backfilled    bool
}

type hubMachine struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Hostname string `json:"hostname"`
	Online   bool   `json:"online"`
	OS       string `json:"os"`
}

type hubTodoArtifact struct {
	Kind       string `json:"kind"`
	MachineID  string `json:"machine_id"`
	Path       string `json:"path"`
	Label      string `json:"label"`
	ObservedAt string `json:"observed_at"`
}

type hubTodoAgent struct {
	MachineID   string     `json:"machine_id"`
	SessionID   string     `json:"session_id"`
	Title       string     `json:"title"`
	Cwd         string     `json:"cwd"`
	LinkedAt    time.Time  `json:"linked_at"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
}

// errGone is a session or page the hub no longer has: there is nothing more to read there.
var errGone = errors.New("no longer on the hub")

type hubTodo struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	Origin     string         `json:"origin"`
	UpdatedAt  time.Time      `json:"updated_at"`
	CreatedAt  time.Time      `json:"created_at"`
	Agents     []hubTodoAgent `json:"agents"`
	GoalReview *struct {
		Artifacts []hubTodoArtifact `json:"artifacts"`
	} `json:"goal_review"`
	Supervision *struct {
		Criteria []struct {
			Artifacts []hubTodoArtifact `json:"artifacts"`
		} `json:"criteria"`
		Reviews []struct {
			Checks []struct {
				Artifacts []hubTodoArtifact `json:"artifacts"`
			} `json:"checks"`
		} `json:"reviews"`
	} `json:"supervision"`
}

type hubSession struct {
	MachineID string `json:"machine_id"`
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
	Cwd       string `json:"cwd"`
	UpdatedAt string `json:"updated_at"`
	Work      *struct {
		TurnAt    string `json:"turn_at"`
		Artifacts []struct {
			Kind string `json:"kind"`
			Ref  string `json:"ref"`
		} `json:"artifacts"`
	} `json:"work"`
}

type hubSessionItem struct {
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Kind      string          `json:"kind"`
	Text      string          `json:"text"`
	ToolName  string          `json:"tool_name"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Args      json.RawMessage `json:"args"`
	Timestamp string          `json:"timestamp"`
	CreatedAt string          `json:"created_at"`
}

// hubSource abstracts all read-only Hub RPC and REST calls for clean testing.
type hubSource interface {
	Machines(ctx context.Context) ([]hubMachine, error)
	Todos(ctx context.Context, limit, closedLimit int) ([]hubTodo, error)
	// TodoPage is one page of every task, newest first; next is "" on the last one.
	TodoPage(ctx context.Context, limit int, cursor string) (page []hubTodo, next string, err error)
	Sessions(ctx context.Context) ([]hubSession, error)
	ArchivedSessions(ctx context.Context) ([]hubSession, error)
	SessionItems(ctx context.Context, machineID, sessionID string, turns int) ([]hubSessionItem, error)
	AssistantConversations(ctx context.Context, limit int) ([]wire.AssistantConversation, error)
	AssistantMessages(ctx context.Context, convID string, limit int) ([]wire.AssistantMessage, error)
}

// realHubSource talks to the Persona hub over stdio RPC (assistant.read) and scoped HTTP API
// (todos.read, agents.read, machines.read).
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
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxHTTPResponseBytes {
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

func (s *realHubSource) Todos(ctx context.Context, limit, closedLimit int) ([]hubTodo, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	if closedLimit > 0 {
		q.Set("closed_limit", fmt.Sprintf("%d", closedLimit))
	}
	var out struct {
		Todos []hubTodo `json:"todos"`
	}
	if err := s.getJSON(ctx, "/api/v1/todos?"+q.Encode(), &out); err != nil {
		return nil, err
	}
	return out.Todos, nil
}

func (s *realHubSource) TodoPage(ctx context.Context, limit int, cursor string) ([]hubTodo, string, error) {
	q := url.Values{"limit": {fmt.Sprintf("%d", limit)}}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	var out struct {
		Todos      []hubTodo `json:"todos"`
		NextCursor string    `json:"next_cursor"`
		HasMore    bool      `json:"has_more"`
	}
	if err := s.getJSON(ctx, "/api/v1/todos?"+q.Encode(), &out); err != nil {
		return nil, "", err
	}
	if !out.HasMore {
		out.NextCursor = ""
	}
	return out.Todos, out.NextCursor, nil
}

func (s *realHubSource) Sessions(ctx context.Context) ([]hubSession, error) {
	var out struct {
		Sessions []hubSession `json:"sessions"`
	}
	if err := s.getJSON(ctx, "/api/v1/sessions", &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (s *realHubSource) ArchivedSessions(ctx context.Context) ([]hubSession, error) {
	var out struct {
		Sessions []hubSession `json:"sessions"`
	}
	if err := s.getJSON(ctx, "/api/v1/sessions/archived", &out); err != nil {
		return nil, err
	}
	return out.Sessions, nil
}

func (s *realHubSource) SessionItems(ctx context.Context, machineID, sessionID string, turns int) ([]hubSessionItem, error) {
	p := fmt.Sprintf("/api/v1/sessions/%s/%s/items?turns=%d&lazy_images=1",
		url.PathEscape(machineID), url.PathEscape(sessionID), max(turns, 1))
	var out struct {
		Items []hubSessionItem `json:"items"`
	}
	if err := s.getJSON(ctx, p, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

func (s *realHubSource) AssistantConversations(ctx context.Context, limit int) ([]wire.AssistantConversation, error) {
	if s == nil || s.hub == nil {
		return nil, errors.New("hub RPC not configured")
	}
	res, err := s.hub.AssistantConversations(ctx, wire.AssistantConversationsParams{Limit: limit})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

func (s *realHubSource) AssistantMessages(ctx context.Context, convID string, limit int) ([]wire.AssistantMessage, error) {
	if s == nil || s.hub == nil {
		return nil, errors.New("hub RPC not configured")
	}
	res, err := s.hub.AssistantMessages(ctx, wire.AssistantMessagesParams{ID: convID, Limit: limit})
	if err != nil {
		return nil, err
	}
	return res.Messages, nil
}

// Collector builds, caches, and incrementally persists a bounded Catalog of artifacts across
// Persona conversations and Agent sessions.
type Collector struct {
	source           hubSource
	indexStore       *IndexStore
	prefsStore       *PrefsStore
	homeAliases      HomeAliases
	localHostname    string
	now              func() time.Time
	cacheTTL         time.Duration
	maxConversations int
	maxSessions      int

	mu    sync.Mutex
	cache *Catalog
	// scanned is when each scope was last read: "" every conversation, else a Focus scope.
	scanned map[string]time.Time
	// read is the scopes read at least once in this process, refreshing those being read in the background.
	read       map[string]bool
	refreshing map[string][]chan error
	// older is how far each conversation has been read back to its oldest Agent.
	older map[string]*olderReading
	// changed is told once a background refresh has a new catalog.
	changed func()
	// firstWait is how long a page waits for a scope nothing is known of.
	firstWait time.Duration
}

// olderReading is one conversation's way back: the sessions read (and when each was last updated then), whether that
// was all of them, and when it was last tried.
type olderReading struct {
	seen map[string]string
	left int
	done bool
	// failed are the sessions that could not be read (a computer offline); they are tried again the next time.
	failed map[string]bool
	at     time.Time
}

// start runs f as soon as a slot is free and returns how to wait for its answer.
func start[T any](slots chan struct{}, f func() (T, error)) func() (T, error) {
	var v T
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		slots <- struct{}{}
		defer func() { <-slots }()
		v, err = f()
	}()
	return func() (T, error) { <-done; return v, err }
}

// Focus is the one conversation a panel is shown beside: a Persona conversation, or an Agent session.
type Focus struct {
	MachineID string // an Agent session's computer; "" for a Persona conversation
	ID        string
}

// Scope is the conversation's scope in the catalog and in the page's state.
func (f Focus) Scope() string {
	switch {
	case f.ID == "":
		return ""
	case f.MachineID != "":
		return "agent:" + f.MachineID + ":" + f.ID
	default:
		return f.ID
	}
}

// Holds reports whether art was made in the conversation. An Agent's files belong to its own session and, when Persona
// dispatched it, to that conversation too.
func (f Focus) Holds(art Artifact) bool {
	if art.ConversationID == f.Scope() {
		return true
	}
	return f.MachineID != "" && art.SourceSessionMachine == f.MachineID && art.SourceSessionID == f.ID
}

func NewCollector(source hubSource, now func() time.Time) *Collector {
	return NewCollectorWithStores(source, nil, nil, "", now)
}

func NewCollectorWithStores(source hubSource, indexStore *IndexStore, prefsStore *PrefsStore, homeDir string, now func() time.Time) *Collector {
	if now == nil {
		now = time.Now
	}
	host, _ := os.Hostname()
	return &Collector{
		source:           source,
		indexStore:       indexStore,
		prefsStore:       prefsStore,
		homeAliases:      NewHomeAliases(homeDir),
		localHostname:    host,
		now:              now,
		cacheTTL:         defaultCacheTTL,
		maxConversations: defaultMaxConversations,
		maxSessions:      defaultMaxSessions,
		firstWait:        firstWaitMost,
	}
}

// Invalidate makes the next render of every scope read the hub again. The catalog stays for looking files up by ID.
func (c *Collector) Invalidate() {
	c.mu.Lock()
	c.scanned = nil
	c.mu.Unlock()
}

// Cached returns the current cached catalog if present (nil if none yet).
func (c *Collector) Cached() *Catalog {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cache
}

// Remember puts a file the user pinned in the index if it had no room for it (an old conversation is shown whole, the
// index is not), so the pin outlasts a restart.
func (c *Collector) Remember(ctx context.Context, id string) {
	cat := c.Cached()
	if cat == nil || c.indexStore == nil || c.prefsStore == nil {
		return
	}
	art, ok := cat.ByID[id]
	index := c.indexStore.Load(ctx)
	if !ok || slices.ContainsFunc(index.Artifacts, func(a Artifact) bool { return a.ID == id }) {
		return
	}
	index.Artifacts = MergeArtifacts(append(index.Artifacts, art))
	_ = c.indexStore.Save(ctx, index, c.prefsStore.Load(ctx).PinnedSet())
}

// Collect returns a cached catalog when fresh, or performs one bounded refresh (with a one-time
// bounded backfill on first run) merged with the persistent artifact index.
func (c *Collector) Collect(ctx context.Context, force bool) (*Catalog, error) {
	return c.CollectFor(ctx, Focus{}, force)
}

// CollectFor is Collect reading only the conversation of focus and the Agents it dispatched, however old they are, so
// the panel beside it neither waits for nor depends on the sweep of recent conversations. Every catalog also holds what
// the index knew already.
func (c *Collector) CollectFor(ctx context.Context, focus Focus, force bool) (*Catalog, error) {
	return c.collect(ctx, focus, force, nil)
}

// collect reads focus; with older it reads the next batch of the conversation's sessions not in older.seen instead of
// its most recent ones, and sets what is left.
func (c *Collector) collect(ctx context.Context, focus Focus, force bool, older *olderReading) (*Catalog, error) {
	maxSessions := c.maxSessions
	now := c.now()
	scope := focus.Scope()
	focused := scope != ""
	c.mu.Lock()
	if at, ok := c.scanned[scope]; ok && !force && c.cache != nil && now.Sub(at) < c.cacheTTL {
		cat := c.cache
		c.mu.Unlock()
		return cat, nil
	}
	before := c.cache
	c.mu.Unlock()

	if c.source == nil {
		return nil, errors.New("hub source not initialized")
	}

	var persisted PersistedIndex
	if c.indexStore != nil {
		persisted = c.indexStore.Load(ctx)
	}
	home := c.homeAliases.WithRecordedRealHome(persisted.Home, persisted.RealHome)
	isBackfill := !focused && c.indexStore != nil && persisted.BackfilledAt.IsZero()

	listConvsLimit := defaultListConvsLimit
	maxConvs := c.maxConversations
	msgLimit := defaultMsgLimit
	todosOpen := defaultMaxTodosOpen
	todosClosed := defaultMaxTodosClosed
	sessionTurns := defaultSessionTurns
	if isBackfill {
		listConvsLimit = backfillListConvsLimit
		maxConvs = backfillMaxConversations
		msgLimit = backfillMsgLimit
		todosOpen = backfillMaxTodosOpen
		todosClosed = backfillMaxTodosClosed
		maxSessions = backfillMaxSessions
		sessionTurns = backfillSessionTurns
	}
	if focused {
		msgLimit = focusMsgLimit
		todosOpen, todosClosed = focusMaxTodos, focusMaxTodos
		sessionTurns = backfillSessionTurns
	}

	var reqCount atomic.Int32
	var okSources int
	var firstErr error
	recordErr := func(err error) {
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}

	// The lists do not depend on each other: ask for them together, a few requests at a time.
	slots := make(chan struct{}, maxConcurrentReads)
	machinesOf := start(slots, func() ([]hubMachine, error) { return c.source.Machines(ctx) })
	convsOf := start(slots, func() ([]wire.AssistantConversation, error) {
		return c.source.AssistantConversations(ctx, listConvsLimit)
	})
	allTodos := true
	todosOf := start(slots, func() ([]hubTodo, error) {
		if older == nil {
			return c.source.Todos(ctx, todosOpen, todosClosed)
		}
		var all []hubTodo
		cursor := ""
		for range olderTodoPagesMost {
			page, next, err := c.source.TodoPage(ctx, focusMaxTodos, cursor)
			if err != nil {
				return nil, err
			}
			if all = append(all, page...); next == "" {
				return all, nil
			}
			cursor = next
		}
		allTodos = false
		return all, nil
	})
	sessionsOf := start(slots, func() ([]hubSession, error) { return c.source.Sessions(ctx) })
	archivedOf := func() ([]hubSession, error) { return nil, nil }
	if isBackfill || focused {
		reqCount.Add(1)
		archivedOf = start(slots, func() ([]hubSession, error) { return c.source.ArchivedSessions(ctx) })
	}

	// 1. Fetch computers (1 request) to resolve human-friendly names & local Hub host.
	reqCount.Add(1)
	machines, err := machinesOf()
	machineByID := make(map[string]hubMachine, len(machines))
	if err == nil {
		okSources++
		for _, m := range machines {
			machineByID[m.ID] = m
		}
	} else {
		recordErr(err)
	}

	isLocalMachine := func(mid string) bool {
		mid = strings.TrimSpace(mid)
		if mid == "" || strings.EqualFold(mid, "local") {
			return true
		}
		m, ok := machineByID[mid]
		if !ok {
			return false
		}
		if strings.EqualFold(m.Kind, "local") {
			return true
		}
		if c.localHostname != "" && m.Hostname != "" && strings.EqualFold(m.Hostname, c.localHostname) {
			return true
		}
		return false
	}

	machineName := func(mid string) string {
		mid = strings.TrimSpace(mid)
		if mid == "" || isLocalMachine(mid) {
			return ""
		}
		if m, ok := machineByID[mid]; ok && strings.TrimSpace(m.Name) != "" {
			return strings.TrimSpace(m.Name)
		}
		return mid
	}

	// Canonical machine key for deduplication: all Hub-local aliases normalize to "".
	canonicalMachineID := func(mid string) string {
		if isLocalMachine(mid) {
			return ""
		}
		return strings.TrimSpace(mid)
	}

	classifyForMachine := func(raw string, explicit, local bool) (ArtifactKind, string, string, bool) {
		if local {
			return ClassifyPathWithHome(raw, explicit, home, false)
		}
		return ClassifyPathWithHome(raw, explicit, HomeAliases{}, true)
	}

	// 2. Fetch recent Persona conversations (1 RPC).
	reqCount.Add(1)
	convs, err := convsOf()
	convTitleByID := make(map[string]string, len(convs))
	if err == nil {
		okSources++
		for _, conv := range convs {
			title := strings.TrimSpace(conv.Title)
			if title == "" {
				title = "Persona"
			}
			convTitleByID[conv.ID] = title
		}
	} else {
		recordErr(err)
	}

	// 3. Fetch bounded recent Todos (1 HTTP request).
	reqCount.Add(1)
	todos, err := todosOf()
	if err == nil {
		okSources++
	} else {
		recordErr(err)
	}

	type agentTodoLink struct {
		convID    string
		convTitle string
		todoID    string
		todoTitle string
	}
	sessionLinks := make(map[string]agentTodoLink)

	// Start from previously persisted artifacts so older deliverables that rolled out of the
	// recent window are never lost across refreshes or restarts.
	candidates := make([]Artifact, 0, len(persisted.Artifacts)+32)
	for _, prev := range persisted.Artifacts {
		if isPageCapture(prev.Kind, path.Base(prev.Path)) {
			continue // Saved before captures were left out.
		}
		// Re-normalize any legacy persisted local paths through current home aliases.
		if prev.IsLocal {
			if _, _, canon, ok := ClassifyPathWithHome(prev.Path, true, home, false); ok {
				prev.CanonicalPath = canon
				prev.Path = canon
				prev.MachineID = ""
				prev.ID = MakeArtifactID("", canon)
			}
		}
		candidates = append(candidates, prev)
	}
	if before != nil {
		// What the index had no room for, of any conversation read since the start.
		candidates = append(candidates, before.Artifacts...)
	}

	for _, td := range todos {
		convID := strings.TrimSpace(td.Origin)
		convTitle := convTitleByID[convID]
		if convID != "" && convTitle == "" {
			convTitle = strings.TrimSpace(td.Title)
		}
		todoTitle := strings.TrimSpace(td.Title)
		for _, ag := range td.Agents {
			if ag.DismissedAt != nil || ag.MachineID == "" || ag.SessionID == "" {
				continue
			}
			key := ag.MachineID + "\x00" + ag.SessionID
			if _, exists := sessionLinks[key]; !exists {
				sessionLinks[key] = agentTodoLink{
					convID:    convID,
					convTitle: convTitle,
					todoID:    td.ID,
					todoTitle: todoTitle,
				}
			}
		}

		var todoArts []hubTodoArtifact
		if td.GoalReview != nil {
			todoArts = append(todoArts, td.GoalReview.Artifacts...)
		}
		if td.Supervision != nil {
			for _, cr := range td.Supervision.Criteria {
				todoArts = append(todoArts, cr.Artifacts...)
			}
			if n := len(td.Supervision.Reviews); n > 0 {
				for _, ck := range td.Supervision.Reviews[n-1].Checks {
					todoArts = append(todoArts, ck.Artifacts...)
				}
			}
		}
		for _, ta := range todoArts {
			k := strings.ToLower(strings.TrimSpace(ta.Kind))
			if k != "file" && k != "image" && k != "doc" {
				continue
			}
			mid := strings.TrimSpace(ta.MachineID)
			local := isLocalMachine(mid)
			kind, extName, canon, ok := classifyForMachine(ta.Path, true, local)
			if !ok {
				continue
			}
			at := parseTimestamp(ta.ObservedAt)
			if at.IsZero() {
				at = td.UpdatedAt
			}
			if at.IsZero() {
				at = td.CreatedAt
			}
			title := strings.TrimSpace(ta.Label)
			if title == "" {
				title = filepath.Base(canon)
			}
			var firstSessMachine, firstSessID string
			for _, ag := range td.Agents {
				if ag.DismissedAt == nil && ag.SessionID != "" {
					firstSessMachine, firstSessID = ag.MachineID, ag.SessionID
					break
				}
			}
			scopeID := convID
			scopeTitle := convTitle
			if scopeID == "" && firstSessID != "" {
				scopeID = "agent:" + firstSessMachine + ":" + firstSessID
				scopeTitle = todoTitle
			}
			cMid := canonicalMachineID(mid)
			candidates = append(candidates, Artifact{
				ID:                   MakeArtifactID(cMid, canon),
				Title:                title,
				Path:                 canon,
				CanonicalPath:        canon,
				Kind:                 kind,
				Extension:            extName,
				MachineID:            cMid,
				MachineName:          machineName(mid),
				IsLocal:              local,
				ConversationID:       scopeID,
				ConversationTitle:    scopeTitle,
				SourceTitle:          todoTitle,
				SourceSessionMachine: firstSessMachine,
				SourceSessionID:      firstSessID,
				SourceTodoID:         td.ID,
				UpdatedAt:            at,
				UpdateCount:          1,
			})
		}
	}

	// 4. Scan recent Persona conversation messages (bounded to maxConvs), or only the focused conversation.
	if focused {
		convs = slices.DeleteFunc(slices.Clone(convs), func(conv wire.AssistantConversation) bool { return conv.ID != focus.ID })
		if len(convs) == 0 && focus.MachineID == "" {
			convs = []wire.AssistantConversation{{ID: focus.ID}}
		}
	}
	convScanCount := min(len(convs), maxConvs)
	messagesOf := make([]func() ([]wire.AssistantMessage, error), convScanCount)
	for i, conv := range convs[:convScanCount] {
		reqCount.Add(1)
		messagesOf[i] = start(slots, func() ([]wire.AssistantMessage, error) { return c.source.AssistantMessages(ctx, conv.ID, msgLimit) })
	}
	for i := 0; i < convScanCount; i++ {
		conv := convs[i]
		msgs, msgErr := messagesOf[i]()
		if msgErr != nil {
			continue
		}
		for _, msg := range msgs {
			if strings.ToLower(strings.TrimSpace(msg.Role)) != "assistant" {
				continue
			}
			mentions := ExtractDeliverablePathsForHome(msg.Text, home)
			for _, m := range mentions {
				kind, extName, canon, ok := ClassifyPathWithHome(m.Path, m.Explicit, home, false)
				if !ok {
					continue
				}
				at := msg.At
				if at.IsZero() {
					at = conv.Updated
				}
				candidates = append(candidates, Artifact{
					ID:                MakeArtifactID("", canon),
					Title:             filepath.Base(canon),
					Path:              canon,
					CanonicalPath:     canon,
					Kind:              kind,
					Extension:         extName,
					MachineID:         "",
					MachineName:       "",
					IsLocal:           true,
					ConversationID:    conv.ID,
					ConversationTitle: convTitleByID[conv.ID],
					SourceTitle:       "", // Persona self-produced: intentionally omitted.
					UpdatedAt:         at,
					UpdateCount:       1,
				})
			}
		}
	}

	// 5. Fetch active Agent sessions (1 HTTP request), plus archived sessions once during first-run backfill.
	reqCount.Add(1)
	sessions, err := sessionsOf()
	if err == nil {
		okSources++
		if isBackfill || focused {
			if archived, archErr := archivedOf(); archErr == nil && len(archived) > 0 {
				seenSess := make(map[string]bool, len(sessions))
				for _, s := range sessions {
					seenSess[s.MachineID+"\x00"+s.SessionID] = true
				}
				for _, s := range archived {
					k := s.MachineID + "\x00" + s.SessionID
					if !seenSess[k] {
						seenSess[k] = true
						sessions = append(sessions, s)
					}
				}
			}
		}

		if focused {
			// Only the focused session, or those the focused conversation dispatched.
			sessions = slices.DeleteFunc(slices.Clone(sessions), func(s hubSession) bool {
				if focus.MachineID != "" {
					return s.MachineID != focus.MachineID || s.SessionID != focus.ID
				}
				return sessionLinks[s.MachineID+"\x00"+s.SessionID].convID != focus.ID
			})
		}
		if older != nil {
			// A dispatched session the lists no longer hold can still be read.
			listed := map[string]bool{}
			for _, s := range sessions {
				listed[s.MachineID+"\x00"+s.SessionID] = true
			}
			for _, td := range todos {
				if strings.TrimSpace(td.Origin) != focus.ID {
					continue
				}
				for _, ag := range td.Agents {
					key := ag.MachineID + "\x00" + ag.SessionID
					if ag.DismissedAt == nil && ag.MachineID != "" && ag.SessionID != "" && !listed[key] {
						listed[key] = true
						sessions = append(sessions, hubSession{MachineID: ag.MachineID, SessionID: ag.SessionID, Title: ag.Title, Cwd: ag.Cwd, UpdatedAt: ag.LinkedAt.Format(time.RFC3339)})
					}
				}
			}
			sessions = slices.DeleteFunc(sessions, func(s hubSession) bool {
				at, ok := older.seen[s.MachineID+"\x00"+s.SessionID]
				return ok && at == s.UpdatedAt
			})
			maxSessions = olderSessionsBatch
		}
		sort.SliceStable(sessions, func(i, j int) bool {
			li := sessionLinks[sessions[i].MachineID+"\x00"+sessions[i].SessionID].convID != ""
			lj := sessionLinks[sessions[j].MachineID+"\x00"+sessions[j].SessionID].convID != ""
			ti := sessionUpdatedTime(sessions[i])
			tj := sessionUpdatedTime(sessions[j])
			if li != lj {
				return li
			}
			return ti.After(tj)
		})

		sessScanCount := min(len(sessions), maxSessions)
		if older != nil {
			older.left = len(sessions) - sessScanCount
			older.done = older.left == 0 && allTodos
			for _, s := range sessions[:sessScanCount] {
				older.seen[s.MachineID+"\x00"+s.SessionID] = s.UpdatedAt
			}
		}
		itemsOf := make([]func() ([]hubSessionItem, error), sessScanCount)
		for i, sess := range sessions[:sessScanCount] {
			reqCount.Add(1)
			itemsOf[i] = start(slots, func() ([]hubSessionItem, error) {
				return c.source.SessionItems(ctx, sess.MachineID, sess.SessionID, sessionTurns)
			})
		}
		for i := 0; i < sessScanCount; i++ {
			sess := sessions[i]
			link := sessionLinks[sess.MachineID+"\x00"+sess.SessionID]
			sessUpdated := sessionUpdatedTime(sess)
			sessTitle := strings.TrimSpace(sess.Title)
			if sessTitle == "" {
				sessTitle = filepath.Base(strings.TrimSpace(sess.Cwd))
			}
			if sessTitle == "" || sessTitle == "." || sessTitle == "/" {
				sessTitle = "Agent"
			}

			scopeID := link.convID
			scopeTitle := link.convTitle
			sourceTitle := link.todoTitle
			if scopeID == "" {
				scopeID = "agent:" + sess.MachineID + ":" + sess.SessionID
				scopeTitle = sessTitle
				sourceTitle = ""
			} else if sourceTitle == "" {
				sourceTitle = sessTitle
			}

			local := isLocalMachine(sess.MachineID)
			cMid := canonicalMachineID(sess.MachineID)
			var ha HomeAliases
			if local {
				ha = home
			}

			if sess.Work != nil {
				for _, wa := range sess.Work.Artifacts {
					wk := strings.ToLower(strings.TrimSpace(wa.Kind))
					if wk != "file" && wk != "doc" && wk != "image" {
						continue
					}
					kind, extName, canon, ok := classifyForMachine(wa.Ref, true, local)
					if !ok {
						continue
					}
					candidates = append(candidates, Artifact{
						ID:                   MakeArtifactID(cMid, canon),
						Title:                filepath.Base(canon),
						Path:                 canon,
						CanonicalPath:        canon,
						Kind:                 kind,
						Extension:            extName,
						MachineID:            cMid,
						MachineName:          machineName(sess.MachineID),
						IsLocal:              local,
						ConversationID:       scopeID,
						ConversationTitle:    scopeTitle,
						SourceTitle:          sourceTitle,
						SourceSessionMachine: sess.MachineID,
						SourceSessionID:      sess.SessionID,
						SourceTodoID:         link.todoID,
						UpdatedAt:            sessUpdated,
						UpdateCount:          1,
					})
				}
			}

			items, itemErr := itemsOf[i]()
			if itemErr != nil {
				if older != nil && !errors.Is(itemErr, errGone) {
					older.failed[sess.MachineID+"\x00"+sess.SessionID] = true
				}
				continue
			}
			extracted := extractSessionItemDeliverables(items, sess.Cwd, ha)
			for _, ex := range extracted {
				kind, extName, canon, ok := classifyForMachine(ex.Path, ex.Explicit, local)
				if !ok {
					continue
				}
				at := ex.At
				if at.IsZero() {
					at = sessUpdated
				}
				candidates = append(candidates, Artifact{
					ID:                   MakeArtifactID(cMid, canon),
					Title:                filepath.Base(canon),
					Path:                 canon,
					CanonicalPath:        canon,
					Kind:                 kind,
					Extension:            extName,
					MachineID:            cMid,
					MachineName:          machineName(sess.MachineID),
					IsLocal:              local,
					ConversationID:       scopeID,
					ConversationTitle:    scopeTitle,
					SourceTitle:          sourceTitle,
					SourceSessionMachine: sess.MachineID,
					SourceSessionID:      sess.SessionID,
					SourceTodoID:         link.todoID,
					UpdatedAt:            at,
					UpdateCount:          1,
				})
			}
		}
	} else {
		recordErr(err)
	}

	if okSources == 0 && len(persisted.Artifacts) == 0 && firstErr != nil {
		return nil, firstErr
	}

	merged := MergeArtifacts(candidates)
	// An Agent first seen on its own belongs to the conversation that dispatched it once that is known.
	for i := range merged {
		link := sessionLinks[merged[i].SourceSessionMachine+"\x00"+merged[i].SourceSessionID]
		if link.convID != "" && strings.HasPrefix(merged[i].ConversationID, "agent:") {
			merged[i].ConversationID, merged[i].ConversationTitle = link.convID, link.convTitle
			merged[i].SourceTitle, merged[i].SourceTodoID = link.todoTitle, link.todoID
		}
	}

	var pinnedSet map[string]bool
	if c.prefsStore != nil {
		pinnedSet = c.prefsStore.Load(ctx).PinnedSet()
	}
	// In memory there is room for far more than the index keeps (IndexStore.Save), so an old conversation stays whole.
	keep := func(items []Artifact) []Artifact { return EnforceIndexCap(items, pinnedSet, maxKnownArtifacts) }
	merged = keep(merged)

	// Persist merged metadata index to Hub storage so older items survive turnover and restarts.
	if c.indexStore != nil && okSources > 0 {
		// Another scan (a panel beside a conversation, the page) may have saved meanwhile: keep what it added.
		had := make(map[string]bool, len(persisted.Artifacts)+len(merged))
		for _, a := range slices.Concat(persisted.Artifacts, merged) {
			had[a.ID] = true
		}
		latest := c.indexStore.Load(ctx)
		added := slices.DeleteFunc(latest.Artifacts, func(a Artifact) bool { return had[a.ID] })
		if len(added) > 0 {
			merged = keep(MergeArtifacts(append(merged, added...)))
		}
		persisted.BackfilledAt = latest.BackfilledAt
		nextIdx := PersistedIndex{
			Version:      1,
			BackfilledAt: persisted.BackfilledAt,
			UpdatedAt:    now.UTC(),
			Home:         persisted.Home,
			RealHome:     persisted.RealHome,
			Artifacts:    merged,
		}
		if !sandboxed() {
			nextIdx.Home, nextIdx.RealHome = home.Home, home.RealHome
		}
		if nextIdx.BackfilledAt.IsZero() && !focused {
			nextIdx.BackfilledAt = now.UTC()
		}
		_ = c.indexStore.Save(ctx, nextIdx, pinnedSet)
	}

	cat := c.catalog(merged, home, now)
	cat.RequestCount, cat.Backfilled = int(reqCount.Load()), isBackfill

	c.mu.Lock()
	c.cache = cat
	if c.scanned == nil || len(c.scanned) > 64 {
		c.scanned = map[string]time.Time{}
	}
	c.scanned[scope] = now
	if c.read == nil || len(c.read) > 256 {
		c.read = map[string]bool{}
	}
	c.read[scope] = true
	c.mu.Unlock()
	return cat, nil
}

// catalog groups merged by conversation and checks which local files can still be read.
func (c *Collector) catalog(merged []Artifact, home HomeAliases, now time.Time) *Catalog {
	// Mark missing local files cleanly without failing the list.
	byID := make(map[string]Artifact, len(merged))
	groupMap := make(map[string]*ConversationGroup)
	for i := range merged {
		if merged[i].IsLocal {
			merged[i].Missing, merged[i].Unreadable = LocalFileState(merged[i], home.Home)
		}
		a := merged[i]
		byID[a.ID] = a
		if a.ConversationID == "" {
			continue
		}
		g, ok := groupMap[a.ConversationID]
		if !ok {
			title := strings.TrimSpace(a.ConversationTitle)
			if title == "" {
				title = "Persona"
			}
			g = &ConversationGroup{
				ID:        a.ConversationID,
				Title:     title,
				UpdatedAt: a.UpdatedAt,
				IsAgent:   strings.HasPrefix(a.ConversationID, "agent:"),
			}
			groupMap[a.ConversationID] = g
		}
		g.Count++
		if a.UpdatedAt.After(g.UpdatedAt) {
			g.UpdatedAt = a.UpdatedAt
		}
	}

	groups := make([]ConversationGroup, 0, len(groupMap))
	for _, g := range groupMap {
		groups = append(groups, *g)
	}
	sort.Slice(groups, func(i, j int) bool {
		if !groups[i].UpdatedAt.Equal(groups[j].UpdatedAt) {
			return groups[i].UpdatedAt.After(groups[j].UpdatedAt)
		}
		return groups[i].Title < groups[j].Title
	})

	return &Catalog{
		Artifacts:     merged,
		ByID:          byID,
		Conversations: groups,
		FetchedAt:     now,
	}
}

// Show answers a page with what is known of its scope and reads the hub behind it, telling changed when there is
// something newer. When nothing is known yet, or the user asked for it (force), it gives the reading a moment first: a
// long conversation takes longer than the hub waits for a page. done is false while the answer may still grow.
func (c *Collector) Show(ctx context.Context, focus Focus, force bool) (cat *Catalog, done bool, err error) {
	scope := focus.Scope()
	c.mu.Lock()
	at, ok := c.scanned[scope]
	fresh := ok && !force && c.cache != nil && c.now().Sub(at) < c.cacheTTL
	known, read, changed := c.cache, c.read[scope], c.changed
	c.mu.Unlock()
	if fresh || changed == nil {
		cat, err = c.CollectFor(ctx, focus, force)
		return cat, true, err
	}
	if known == nil && c.indexStore != nil {
		index := c.indexStore.Load(ctx)
		read = scope == "" && !index.BackfilledAt.IsZero()
		known = c.catalog(index.Artifacts, c.homeAliases.WithRecordedRealHome(index.Home, index.RealHome), c.now())
		c.mu.Lock()
		if c.cache == nil {
			c.cache = known // images are looked up in it
		}
		c.mu.Unlock()
	}
	reading := c.refresh(focus, changed)
	if !force && known != nil && (read || scope != "" && slices.ContainsFunc(known.Artifacts, focus.Holds)) {
		return known, true, nil
	}
	select {
	case err = <-reading:
		return c.Cached(), true, err
	case <-time.After(c.firstWait):
	case <-ctx.Done():
	}
	if known = c.Cached(); known == nil {
		known = &Catalog{}
	}
	return known, false, nil
}

// refresh reads focus's scope in the background, once at a time, and tells changed. The first time it goes on to the
// conversation's older Agents after showing the recent ones. The channel gets the first reading's result.
func (c *Collector) refresh(focus Focus, changed func()) <-chan error {
	scope := focus.Scope()
	result := make(chan error, 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if waiting, busy := c.refreshing[scope]; busy {
		c.refreshing[scope] = append(waiting, result)
		return result
	}
	if c.refreshing == nil {
		c.refreshing = map[string][]chan error{}
	}
	c.refreshing[scope] = []chan error{result}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), backgroundRefreshMost)
		defer cancel()
		_, err := c.CollectFor(ctx, focus, true)
		c.mu.Lock()
		waiting := c.refreshing[scope]
		delete(c.refreshing, scope)
		c.mu.Unlock()
		for _, w := range waiting {
			w <- err
		}
		if err == nil {
			changed()
			if focus.MachineID == "" && focus.ID != "" {
				c.readOlder(ctx, focus, changed)
			}
		}
	}()
	return result
}

// readOlder reads the conversation back to its oldest Agent, telling changed after each batch. Sessions already read
// and unchanged are left out; one that could not be read is tried again later.
func (c *Collector) readOlder(ctx context.Context, focus Focus, changed func()) {
	scope := focus.Scope()
	c.mu.Lock()
	was := c.older[scope]
	if was != nil && c.now().Sub(was.at) < olderAgain {
		c.mu.Unlock()
		return
	}
	reading := &olderReading{seen: map[string]string{}, failed: map[string]bool{}, at: c.now()}
	if was != nil {
		for key, at := range was.seen {
			if !was.failed[key] {
				reading.seen[key] = at
			}
		}
	}
	if c.older == nil {
		c.older = map[string]*olderReading{}
	}
	c.older[scope] = reading
	c.mu.Unlock()

	for range olderBatchesMost {
		next := &olderReading{seen: maps.Clone(reading.seen), failed: maps.Clone(reading.failed), at: reading.at}
		if _, err := c.collect(ctx, focus, true, next); err != nil {
			return
		}
		reading = next
		c.mu.Lock()
		c.older[scope] = reading
		c.mu.Unlock()
		changed()
		if reading.left == 0 {
			return
		}
	}
}

// ReadWhole reports whether focus has been read back to its oldest Agent; an Agent's own session always is.
func (c *Collector) ReadWhole(focus Focus) bool {
	if focus.ID == "" || focus.MachineID != "" || c.changed == nil {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	o := c.older[focus.Scope()]
	return o != nil && o.done && len(o.failed) == 0
}

type sessionDeliverable struct {
	Path     string
	Explicit bool
	At       time.Time
}

func extractSessionItemDeliverables(items []hubSessionItem, cwd string, ha HomeAliases) []sessionDeliverable {
	readOnly := make(map[string]bool)
	written := make(map[string]bool)
	var hasShell bool
	var out []sessionDeliverable

	resolve := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") && strings.TrimSpace(cwd) != "" {
			p = filepath.Join(cwd, p)
		}
		return CanonicalizePathForHome(p, ha)
	}

	for _, it := range items {
		at := parseTimestamp(it.Timestamp)
		if at.IsZero() {
			at = parseTimestamp(it.CreatedAt)
		}
		if it.Kind == "tool_use" {
			name := strings.ToLower(strings.TrimSpace(it.ToolName))
			if name == "" {
				name = strings.ToLower(strings.TrimSpace(it.Name))
			}
			rawInput := it.Input
			if len(rawInput) == 0 {
				rawInput = it.Args
			}
			p := resolve(extractToolPath(rawInput))
			switch name {
			case "senduserfile", "send_user_file", "artifact", "create_artifact":
				if p != "" {
					written[p] = true
					out = append(out, sessionDeliverable{Path: p, Explicit: true, At: at})
				}
			case "write", "write_file", "write_to_file", "edit", "edit_file", "multiedit", "replace_file_content", "notebookedit":
				if p != "" {
					written[p] = true
				}
			case "read", "read_file", "view_file":
				if p != "" {
					readOnly[p] = true
				}
			case "bash", "run_command", "shell":
				hasShell = true
			}
		}
	}

	for _, it := range items {
		if it.Kind != "text" && it.Kind != "" {
			continue
		}
		if strings.ToLower(strings.TrimSpace(it.Role)) != "assistant" {
			continue
		}
		at := parseTimestamp(it.Timestamp)
		if at.IsZero() {
			at = parseTimestamp(it.CreatedAt)
		}
		for _, m := range ExtractDeliverablePathsForHome(it.Text, ha) {
			if !m.Explicit && readOnly[m.Path] && !written[m.Path] && !hasShell {
				continue
			}
			out = append(out, sessionDeliverable{Path: m.Path, Explicit: m.Explicit, At: at})
		}
	}
	return out
}

func extractToolPath(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	for _, key := range []string{"path", "file_path", "Path", "TargetFile", "filename", "file"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func sessionUpdatedTime(s hubSession) time.Time {
	if s.Work != nil {
		if t := parseTimestamp(s.Work.TurnAt); !t.IsZero() {
			return t
		}
	}
	return parseTimestamp(s.UpdatedAt)
}

func parseTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
