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

	// Bounds of reading one conversation for the panel beside it (at most 5 + 12 requests).
	focusMaxTodos = 100
	focusMsgLimit = 100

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

// Collect returns a cached catalog when fresh, or performs one bounded refresh (with a one-time
// bounded backfill on first run) merged with the persistent artifact index.
func (c *Collector) Collect(ctx context.Context, force bool) (*Catalog, error) {
	return c.CollectFor(ctx, Focus{}, force)
}

// CollectFor is Collect reading only the conversation of focus and the Agents it dispatched, however old they are, so
// the panel beside it neither waits for nor depends on the sweep of recent conversations. Every catalog also holds what
// the index knew already.
func (c *Collector) CollectFor(ctx context.Context, focus Focus, force bool) (*Catalog, error) {
	now := c.now()
	scope := focus.Scope()
	focused := scope != ""
	c.mu.Lock()
	if at, ok := c.scanned[scope]; ok && !force && c.cache != nil && now.Sub(at) < c.cacheTTL {
		cat := c.cache
		c.mu.Unlock()
		return cat, nil
	}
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
	maxSessions := c.maxSessions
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

	// 1. Fetch computers (1 request) to resolve human-friendly names & local Hub host.
	reqCount.Add(1)
	machines, err := c.source.Machines(ctx)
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
	convs, err := c.source.AssistantConversations(ctx, listConvsLimit)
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
	todos, err := c.source.Todos(ctx, todosOpen, todosClosed)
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
	for i := 0; i < convScanCount; i++ {
		conv := convs[i]
		reqCount.Add(1)
		msgs, msgErr := c.source.AssistantMessages(ctx, conv.ID, msgLimit)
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
	sessions, err := c.source.Sessions(ctx)
	if err == nil {
		okSources++
		if isBackfill || focused {
			reqCount.Add(1)
			if archived, archErr := c.source.ArchivedSessions(ctx); archErr == nil && len(archived) > 0 {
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

			reqCount.Add(1)
			items, itemErr := c.source.SessionItems(ctx, sess.MachineID, sess.SessionID, sessionTurns)
			if itemErr != nil {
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
	keep := func(items []Artifact) []Artifact {
		if !focused {
			return EnforceIndexCap(items, pinnedSet, maxPersistedArtifacts)
		}
		// The focused conversation is shown whole, even where the index only has room for newer files.
		kept := maps.Clone(pinnedSet)
		if kept == nil {
			kept = map[string]bool{}
		}
		for _, a := range items {
			if focus.Holds(a) {
				kept[a.ID] = true
			}
		}
		return EnforceIndexCap(items, kept, maxPersistedArtifacts)
	}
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

	cat := &Catalog{
		Artifacts:     merged,
		ByID:          byID,
		Conversations: groups,
		FetchedAt:     now,
		RequestCount:  int(reqCount.Load()),
		Backfilled:    isBackfill,
	}

	c.mu.Lock()
	c.cache = cat
	if c.scanned == nil || len(c.scanned) > 64 {
		c.scanned = map[string]time.Time{}
	}
	c.scanned[scope] = now
	c.mu.Unlock()
	return cat, nil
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
