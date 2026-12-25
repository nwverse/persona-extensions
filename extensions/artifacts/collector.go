package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	defaultMaxConversations = 8
	defaultListConvsLimit   = 12
	defaultMaxTodosOpen     = 25
	defaultMaxTodosClosed   = 15
	defaultMaxSessions      = 12
	defaultSessionTurns     = 2
	defaultMsgLimit         = 40
	defaultCacheTTL         = 45 * time.Second
	maxHTTPResponseBytes    = 8 << 20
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

// Collector builds and caches a bounded Catalog of artifacts across Persona conversations and Agent sessions.
type Collector struct {
	source           hubSource
	localHostname    string
	now              func() time.Time
	cacheTTL         time.Duration
	maxConversations int
	maxSessions      int

	mu    sync.Mutex
	cache *Catalog
}

func NewCollector(source hubSource, now func() time.Time) *Collector {
	if now == nil {
		now = time.Now
	}
	host, _ := os.Hostname()
	return &Collector{
		source:           source,
		localHostname:    host,
		now:              now,
		cacheTTL:         defaultCacheTTL,
		maxConversations: defaultMaxConversations,
		maxSessions:      defaultMaxSessions,
	}
}

// Invalidate drops the cached catalog so the next render fetches fresh data.
func (c *Collector) Invalidate() {
	c.mu.Lock()
	c.cache = nil
	c.mu.Unlock()
}

// Cached returns the current cached catalog if present (nil if none yet).
func (c *Collector) Cached() *Catalog {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cache
}

// Collect returns a cached catalog when fresh, or performs one bounded refresh.
func (c *Collector) Collect(ctx context.Context, force bool) (*Catalog, error) {
	now := c.now()
	c.mu.Lock()
	if !force && c.cache != nil && now.Sub(c.cache.FetchedAt) < c.cacheTTL {
		cat := c.cache
		c.mu.Unlock()
		return cat, nil
	}
	c.mu.Unlock()

	if c.source == nil {
		return nil, errors.New("hub source not initialized")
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

	// 2. Fetch recent Persona conversations (1 RPC).
	reqCount.Add(1)
	convs, err := c.source.AssistantConversations(ctx, defaultListConvsLimit)
	convTitleByID := make(map[string]string, len(convs))
	if err == nil {
		okSources++
		for _, conv := range convs {
			title := strings.TrimSpace(conv.Title)
			if title == "" {
				if conv.Main {
					title = "Persona"
				} else {
					title = "Persona"
				}
			}
			convTitleByID[conv.ID] = title
		}
	} else {
		recordErr(err)
	}

	// 3. Fetch bounded recent Todos (1 HTTP request).
	reqCount.Add(1)
	todos, err := c.source.Todos(ctx, defaultMaxTodosOpen, defaultMaxTodosClosed)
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
	var candidates []Artifact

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

		// Collect explicitly registered deliverable artifacts from this Todo.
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
			kind, extName, canon, ok := ClassifyPath(ta.Path, true)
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
			mid := strings.TrimSpace(ta.MachineID)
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
			candidates = append(candidates, Artifact{
				ID:                   MakeArtifactID(mid, canon),
				Title:                title,
				Path:                 canon,
				CanonicalPath:        canon,
				Kind:                 kind,
				Extension:            extName,
				MachineID:            mid,
				MachineName:          machineName(mid),
				IsLocal:              isLocalMachine(mid),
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

	// 4. Scan recent Persona conversation messages (bounded to maxConversations).
	convScanCount := min(len(convs), c.maxConversations)
	for i := 0; i < convScanCount; i++ {
		conv := convs[i]
		reqCount.Add(1)
		msgs, msgErr := c.source.AssistantMessages(ctx, conv.ID, defaultMsgLimit)
		if msgErr != nil {
			continue
		}
		for _, msg := range msgs {
			if strings.ToLower(strings.TrimSpace(msg.Role)) != "assistant" {
				continue
			}
			mentions := ExtractDeliverablePaths(msg.Text)
			for _, m := range mentions {
				kind, extName, canon, ok := ClassifyPath(m.Path, m.Explicit)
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

	// 5. Fetch active Agent sessions (1 HTTP request), then scan bounded top sessions.
	reqCount.Add(1)
	sessions, err := c.source.Sessions(ctx)
	if err == nil {
		okSources++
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

		sessScanCount := min(len(sessions), c.maxSessions)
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
				sourceTitle = "" // Standalone Agent session: no redundant "From:" subtitle.
			} else if sourceTitle == "" {
				sourceTitle = sessTitle
			}

			// Closeout artifacts directly on the session summary (zero extra requests).
			if sess.Work != nil {
				for _, wa := range sess.Work.Artifacts {
					wk := strings.ToLower(strings.TrimSpace(wa.Kind))
					if wk != "file" && wk != "doc" && wk != "image" {
						continue
					}
					kind, extName, canon, ok := ClassifyPath(wa.Ref, true)
					if !ok {
						continue
					}
					candidates = append(candidates, Artifact{
						ID:                   MakeArtifactID(sess.MachineID, canon),
						Title:                filepath.Base(canon),
						Path:                 canon,
						CanonicalPath:        canon,
						Kind:                 kind,
						Extension:            extName,
						MachineID:            sess.MachineID,
						MachineName:          machineName(sess.MachineID),
						IsLocal:              isLocalMachine(sess.MachineID),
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

			// Bounded recent turns of this session (1 HTTP request).
			reqCount.Add(1)
			items, itemErr := c.source.SessionItems(ctx, sess.MachineID, sess.SessionID, defaultSessionTurns)
			if itemErr != nil {
				continue
			}
			extracted := extractSessionItemDeliverables(items, sess.Cwd)
			for _, ex := range extracted {
				kind, extName, canon, ok := ClassifyPath(ex.Path, ex.Explicit)
				if !ok {
					continue
				}
				at := ex.At
				if at.IsZero() {
					at = sessUpdated
				}
				candidates = append(candidates, Artifact{
					ID:                   MakeArtifactID(sess.MachineID, canon),
					Title:                filepath.Base(canon),
					Path:                 canon,
					CanonicalPath:        canon,
					Kind:                 kind,
					Extension:            extName,
					MachineID:            sess.MachineID,
					MachineName:          machineName(sess.MachineID),
					IsLocal:              isLocalMachine(sess.MachineID),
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

	if okSources == 0 && firstErr != nil {
		return nil, firstErr
	}

	merged := MergeArtifacts(candidates)
	byID := make(map[string]Artifact, len(merged))
	groupMap := make(map[string]*ConversationGroup)
	for _, a := range merged {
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
	}

	c.mu.Lock()
	c.cache = cat
	c.mu.Unlock()
	return cat, nil
}

type sessionDeliverable struct {
	Path     string
	Explicit bool
	At       time.Time
}

func extractSessionItemDeliverables(items []hubSessionItem, cwd string) []sessionDeliverable {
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
		return CanonicalizePath(p)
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
		for _, m := range ExtractDeliverablePaths(it.Text) {
			if !m.Explicit && readOnly[m.Path] && !written[m.Path] && !hasShell {
				// Purely read-only input mentioned in the reply: skip.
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
