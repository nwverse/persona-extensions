package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type providerMemory struct {
	ID          string            `json:"id"`
	Text        string            `json:"text"`
	Type        string            `json:"type"`
	FactType    string            `json:"fact_type"`
	DocumentID  string            `json:"document_id"`
	Tags        []string          `json:"tags"`
	Metadata    map[string]string `json:"metadata"`
	SourceFacts []string          `json:"source_fact_ids"`
	SourceUnits []string          `json:"source_memory_ids"`
	Mentioned   string            `json:"mentioned_at"`
	State       string            `json:"state"`
	Edited      string            `json:"edited_at"`
	Invalidated string            `json:"invalidated_at"`
}

func (m providerMemory) kind() string {
	if m.Type != "" {
		return m.Type
	}
	return m.FactType
}

func (m providerMemory) parents() []string {
	if len(m.SourceUnits) > 0 {
		return m.SourceUnits
	}
	return m.SourceFacts
}

type candidate struct {
	ID         string      `json:"id"`
	Text       string      `json:"text"`
	Kind       string      `json:"kind"`
	Scope      scope       `json:"scope"`
	Visibility string      `json:"visibility"`
	Categories []string    `json:"categories"`
	Sources    []sourceRef `json:"source_refs"`
	Revision   string      `json:"revision"`
	Mentioned  string      `json:"mentioned_at,omitempty"`
}

func (b *bank) readMemory(ctx context.Context, id string) (providerMemory, error) {
	var m providerMemory
	if !providerIDPattern.MatchString(id) {
		return m, invalid("Invalid memory ID.")
	}
	err := b.client.request(ctx, http.MethodGet, b.path+"/memories/"+id, nil, &m)
	if err == nil && m.ID != id {
		err = errConflict
	}
	return m, err
}

func (b *bank) factDocument(a access, m providerMemory) (documentRecord, bool) {
	d, ok := b.state.Documents[m.DocumentID]
	return d, ok && d.committed() && a.permits(d.Scope, d.Visibility) && (m.kind() == "world" || m.kind() == "experience") && (m.State == "" || m.State == "valid") && d.matchesMetadata(m.Metadata) && hasTags(m.Tags, d.tags())
}

func (b *bank) candidate(a access, m providerMemory, facts map[string]providerMemory) (candidate, bool) {
	if !providerIDPattern.MatchString(m.ID) || strings.TrimSpace(m.Text) == "" || (m.State != "" && m.State != "valid") {
		return candidate{}, false
	}
	c := candidate{ID: m.ID, Text: m.Text, Mentioned: m.Mentioned, Categories: []string{}}
	if m.kind() == "observation" {
		c.Kind = "entity_state"
		parents := m.parents()
		if len(parents) == 0 {
			return c, false
		}
		for i, id := range parents {
			fact, ok := facts[id]
			if !ok || fact.ID != id {
				return c, false
			}
			d, ok := b.factDocument(a, fact)
			if !ok || !hasTags(m.Tags, d.tags()) {
				return c, false
			}
			if i == 0 {
				c.Scope, c.Visibility = d.Scope, d.Visibility
			}
			if c.Scope != d.Scope || c.Visibility != d.Visibility {
				return c, false
			}
			if !slices.Contains(c.Sources, d.Source) {
				c.Sources = append(c.Sources, d.Source)
			}
			for _, category := range d.Categories {
				if !slices.Contains(c.Categories, category) {
					c.Categories = append(c.Categories, category)
				}
			}
		}
	} else {
		d, ok := b.factDocument(a, m)
		if !ok {
			return c, false
		}
		c.Kind = "fact"
		if m.kind() == "experience" {
			c.Kind = "experience"
		}
		c.Scope, c.Visibility, c.Categories, c.Sources = d.Scope, d.Visibility, d.Categories, []sourceRef{d.Source}
	}
	c.Revision = b.memoryRevision(m, c.Sources)
	return c, true
}

func (b *bank) memoryRevision(m providerMemory, sources []sourceRef) string {
	// Recall omits edit timestamps. The persisted bank generation also
	// prevents an ABA edit from making an older revision valid again.
	state := m.State
	if state == "" {
		state = "valid"
	}
	return digest([]any{m.ID, m.Text, state, sources, b.state.Generation})
}

type recallRequest struct {
	access
	Query     string `json:"query"`
	Limit     int    `json:"limit"`
	MaxTokens int    `json:"max_tokens,omitempty"`
}

type recallResult struct {
	Candidates []candidate `json:"candidates"`
	Degraded   string      `json:"degraded,omitempty"`
	Truncated  bool        `json:"truncated,omitempty"`
}

type recallResponse struct {
	Results []providerMemory          `json:"results"`
	Facts   map[string]providerMemory `json:"source_facts"`
}

func (b *bank) recallCandidates(a access, res recallResponse) []candidate {
	type match struct {
		candidate
		parents []string
	}
	var matches []match
	rawFacts := make(map[string]candidate)
	for _, m := range res.Results {
		c, allowed := b.candidate(a, m, res.Facts)
		if !allowed {
			continue
		}
		if c.Kind == "entity_state" {
			matches = append(matches, match{candidate: c, parents: m.parents()})
		} else {
			rawFacts[c.ID] = c
			matches = append(matches, match{candidate: c})
		}
	}

	candidates := []candidate{}
	seen := make(map[string]bool)
	add := func(c candidate) {
		if !seen[c.ID] {
			seen[c.ID] = true
			candidates = append(candidates, c)
		}
	}
	for _, m := range matches {
		// Consolidation can omit details. When all parents were also recalled,
		// keep their full text at the earliest position of each linked result.
		if len(m.parents) > 0 && !slices.ContainsFunc(m.parents, func(id string) bool {
			_, found := rawFacts[id]
			return !found
		}) {
			for _, id := range m.parents {
				add(rawFacts[id])
			}
			continue
		}
		add(m.candidate)
	}
	return candidates
}

func (e *engine) recall(ctx context.Context, p recallRequest) (recallResult, error) {
	result := recallResult{Candidates: []candidate{}}
	if err := p.access.validate(); err != nil {
		return result, err
	}
	if strings.TrimSpace(p.Query) == "" || len(p.Query) > 8192 || p.Limit < 1 || p.Limit > 500 || p.MaxTokens < 0 || p.MaxTokens > 8192 {
		return result, invalid("Recall requires a bounded query, result limit, and token budget.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.bankFor(p.partition)
	if err != nil {
		return result, err
	}
	// Retain can wait on the provider while holding the writer lock. The
	// ledger is replaced atomically, so recall can read its committed state
	// and check the fence again after the provider responds.
	b.state, err = b.loadState()
	if err != nil {
		return result, err
	}
	if in := b.state.Intent; in != nil && in.Kind == "retain" && !b.state.Rebuild && !b.state.recallable(p.access) {
		locked, err := e.openBank(ctx, p.partition, false)
		if err != nil {
			if err != errBusy {
				return result, err
			}
		} else {
			if !locked.state.recallable(p.access) {
				err = locked.reconcileRetain(ctx, false)
			}
			b.state = locked.state
			locked.close()
			if err != nil {
				return result, err
			}
		}
	}
	if !b.state.recallable(p.access) {
		result.Degraded = "bank_pending"
		return result, nil
	}
	if !b.state.Created {
		return result, nil
	}
	scopeTags, visibilityTags := []string{}, []string{}
	for _, s := range p.Scopes {
		scopeTags = append(scopeTags, s.tag())
	}
	for _, v := range p.Visibility {
		visibilityTags = append(visibilityTags, visibilityTag(v))
	}
	if p.MaxTokens == 0 {
		p.MaxTokens = 2048
	}
	var res recallResponse
	query := map[string]any{
		"query": p.Query, "budget": "low", "max_tokens": p.MaxTokens,
		"types": []string{"world", "experience", "observation"},
		// The adapter folds only authorized parents and keeps their full text.
		"prefer_observations": false,
		// Hindsight rejects a flat tags filter alongside compound groups.
		"tag_groups": []any{map[string]any{"tags": []string{managedTag}, "match": "all_strict"}, map[string]any{"tags": scopeTags, "match": "any_strict"}, map[string]any{"tags": visibilityTags, "match": "any_strict"}},
		"include":    map[string]any{"source_facts": map[string]int{"max_tokens": p.MaxTokens}},
	}
	if err := b.client.request(ctx, http.MethodPost, b.path+"/memories/recall", query, &res); err != nil || res.Results == nil {
		result.Degraded = "provider_unavailable"
		return result, nil
	}
	current, err := b.loadState()
	if err != nil {
		return result, err
	}
	if !current.recallable(p.access) || current.Generation != b.state.Generation {
		result.Degraded = "bank_pending"
		return result, nil
	}
	result.Candidates = b.recallCandidates(p.access, res)
	if len(result.Candidates) > p.Limit {
		result.Truncated = true
		result.Candidates = result.Candidates[:p.Limit]
	}
	return result, nil
}

type inspectRequest struct {
	access
	Kind           string `json:"kind"`
	ID             string `json:"id"`
	IncludeHistory bool   `json:"include_history,omitempty"`
}

type inspectResult struct {
	Memory   *candidate        `json:"memory,omitempty"`
	Document *providerDocument `json:"document,omitempty"`
	Source   *sourceRef        `json:"source,omitempty"`
	Model    *providerModel    `json:"mental_model,omitempty"`
	Revision uint64            `json:"revision,omitempty"`
	History  json.RawMessage   `json:"history,omitempty"`
}

func (e *engine) inspect(ctx context.Context, p inspectRequest) (inspectResult, error) {
	var out inspectResult
	if err := p.access.validate(); err != nil {
		return out, err
	}
	if !providerIDPattern.MatchString(p.ID) {
		return out, invalid("Invalid inspect ID.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, false)
	if err != nil {
		return out, err
	}
	defer b.close()
	if err := b.reconcileRetain(ctx, false); err != nil {
		return out, err
	}
	if err := b.readable(); err != nil {
		return out, err
	}
	if !b.state.Created {
		return out, errDenied
	}
	var historyPath string
	switch p.Kind {
	case "document":
		d, ok := b.state.Documents[p.ID]
		if !ok || d.Purged || !p.access.permits(d.Scope, d.Visibility) {
			return out, errDenied
		}
		if d.Uncommitted {
			// A failed write can leave partial data. Denying it would tell
			// the host that there is nothing to purge.
			return out, errConflict
		}
		doc, err := b.readDocument(ctx, d)
		if err != nil {
			return out, err
		}
		out.Document, out.Source, out.Revision = &doc, &d.Source, d.Source.Revision
		historyPath = "/documents/" + p.ID + "/history"
	case "memory":
		m, err := b.readMemory(ctx, p.ID)
		if err != nil {
			return out, err
		}
		facts := map[string]providerMemory{}
		for _, id := range m.parents() {
			fact, err := b.readMemory(ctx, id)
			if err != nil {
				return out, err
			}
			facts[id] = fact
		}
		c, ok := b.candidate(p.access, m, facts)
		if !ok {
			return out, errDenied
		}
		out.Memory = &c
	case "mental_model":
		m, ok := b.state.Models[p.ID]
		if !ok || !p.access.permits(m.Scope, m.Visibility) {
			return out, errDenied
		}
		if m.Generation != b.state.Generation {
			return out, errBusy
		}
		model, err := b.readModel(ctx, m)
		if err != nil {
			return out, err
		}
		if model.Stale {
			return out, errBusy
		}
		out.Model, out.Revision = &model, m.Revision
		historyPath = "/mental-models/" + p.ID + "/history"
	default:
		return out, invalid("Unknown inspect kind.")
	}
	if p.IncludeHistory && historyPath != "" {
		if err := b.client.request(ctx, http.MethodGet, b.path+historyPath, nil, &out.History); err != nil {
			return inspectResult{}, err
		}
	}
	return out, nil
}

type mutateRequest struct {
	access
	OperationID string `json:"operation_id"`
	ID          string `json:"id"`
	Expected    string `json:"expected_revision"`
	Action      string `json:"action"`
	Text        string `json:"text,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

func (e *engine) mutate(ctx context.Context, p mutateRequest) (receipt, error) {
	if err := p.access.validate(); err != nil {
		return receipt{}, err
	}
	if !providerIDPattern.MatchString(p.ID) || p.Expected == "" || !validCoordinate(p.OperationID) || (p.Action != "edit" && p.Action != "invalidate") || (p.Action == "edit" && (strings.TrimSpace(p.Text) == "" || len(p.Text) > 4096)) || len(p.Reason) > 512 {
		return receipt{}, invalid("Mutate requires a fact, expected revision, operation ID, and edit or invalidate action.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, true)
	if err != nil {
		return receipt{}, err
	}
	defer b.close()
	key := p.OperationID
	p.OperationID = ""
	fingerprint := digest(p)
	if saved, ok := b.state.Receipts[key]; ok {
		if !p.access.permits(saved.Scope, saved.Visibility) || saved.Fingerprint != fingerprint {
			return receipt{}, errConflict
		}
		return saved.Result, nil
	}
	if b.state.Rebuild || !b.state.Created {
		return receipt{}, errBusy
	}
	if in := b.state.Intent; in != nil && (in.ID != key || in.Fingerprint != fingerprint) {
		return receipt{}, errBusy
	}
	m, err := b.readMemory(ctx, p.ID)
	if err != nil {
		return receipt{}, err
	}
	// On retry, an already invalidated fact still needs its ownership checked.
	check := m
	check.State = "valid"
	d, ok := b.factDocument(p.access, check)
	if !ok {
		return receipt{}, errDenied
	}
	alreadyApplied := (p.Action == "edit" && m.Text == p.Text && m.State != "invalidated") || (p.Action == "invalidate" && m.State == "invalidated")
	if b.state.Intent == nil {
		if m.State == "invalidated" || b.memoryRevision(m, []sourceRef{d.Source}) != p.Expected {
			return receipt{}, errConflict
		}
		if err := b.begin(&intent{Kind: "mutate", ID: key, Fingerprint: fingerprint, Scope: d.Scope, Visibility: d.Visibility, DocumentID: m.DocumentID}); err != nil {
			return receipt{}, err
		}
	} else if !alreadyApplied && b.memoryRevision(m, []sourceRef{d.Source}) != p.Expected {
		return b.pending("mutation_conflict"), nil
	}
	if !alreadyApplied {
		patch := map[string]string{"text": p.Text}
		if p.Action == "invalidate" {
			patch = map[string]string{"state": "invalidated", "reason": p.Reason}
		}
		if err := b.client.request(ctx, http.MethodPatch, b.path+"/memories/"+p.ID, patch, nil); err != nil {
			return b.pending("mutation"), nil
		}
		m, err = b.readMemory(ctx, p.ID)
		if err != nil || (p.Action == "edit" && (m.Text != p.Text || m.State == "invalidated")) || (p.Action == "invalidate" && m.State != "invalidated") {
			return b.pending("mutation_readback"), nil
		}
	}
	b.state.Generation++
	return b.finish(receipt{DocumentID: d.Source.documentID(), Revision: d.Source.Revision, Verified: []string{"mutation_readback"}})
}

// entriesInteractiveTimeout bounds one interactive memory.entries read on the
// adapter side. The host applies its own (often shorter) scene deadline, so
// this only caps the adapter; 1.5s is the task's relaxed interactive bound for
// a cold multilingual embedding. Measured Hindsight embedding itself is fast
// (~70ms); a CPU cross-encoder rerank can dominate and is governed by the
// service/bank configuration, not this deadline.
const entriesInteractiveTimeout = 1500 * time.Millisecond

// entriesEnvelope is the published memory.entries params plus the host's
// opt-in v2 contract fields. They ride the same RPC and stay private to the
// trusted host experiment; older hosts never send them.
type entriesEnvelope struct {
	wire.MemoryEntriesParams
	ContractVersion      int    `json:"contract_version,omitempty"`
	DatasetID            string `json:"dataset_id,omitempty"`
	IncludeAssistantOnly bool   `json:"include_assistant_only,omitempty"`
}

// entriesAnswer carries the negotiation ack on every successful v2 page.
// The embedded v1 result keeps every published field and encoding unchanged.
type entriesAnswer struct {
	wire.MemoryEntriesResult
	ContractVersion int    `json:"contract_version,omitempty"`
	DatasetID       string `json:"dataset_id,omitempty"`
}

// entries keeps the v1 entry point used by the live integration test and
// direct callers; the RPC handler goes through answerEntries with the envelope.
func (e *engine) entries(ctx context.Context, p wire.MemoryEntriesParams) (wire.MemoryEntriesResult, error) {
	answer, err := e.answerEntries(ctx, entriesEnvelope{MemoryEntriesParams: p})
	return answer.MemoryEntriesResult, err
}

// Legacy v1 requests have no task or actor grant. Explicit project coordinates
// always narrow the read. A query-bearing request addressed to the main space
// may additionally read the owner's global/main shared pool, which is the
// authoritative home of standing rules and imported general memories. Every
// result still has to pass the same strict scope/visibility lineage checks.
func (e *engine) answerEntries(ctx context.Context, env entriesEnvelope) (entriesAnswer, error) {
	p := env.MemoryEntriesParams
	out := entriesAnswer{MemoryEntriesResult: wire.MemoryEntriesResult{Entries: []wire.MemoryEntry{}, Tagged: true}}
	if p.Contribution != "memory" || p.Limit < 1 || p.Limit > 500 || len(p.After) > 512 {
		return out, invalid("Invalid memory.entries request.")
	}
	if !e.cfg.Enabled {
		return out, errNotReady
	}
	if env.ContractVersion != 0 && env.ContractVersion != 2 {
		return out, invalid("Unsupported memory.entries contract version.")
	}
	v2 := env.ContractVersion == 2
	// The private v2 engine grant carries the configured dataset. A mismatch is
	// an out-of-scope read and must never downgrade to the broader path.
	if v2 && env.DatasetID != e.cfg.DatasetID {
		return out, errDenied
	}
	// An empty page still belongs to the negotiated dataset. The host treats
	// a missing acknowledgement as a legacy response.
	if v2 {
		out.ContractVersion, out.DatasetID = 2, e.cfg.DatasetID
	}
	if p.Domain != "" && p.Domain != "work" && p.Domain != "general" {
		return out, nil
	}
	for _, layer := range p.Layers {
		if !validEntryLayer(layer) {
			return out, nil
		}
	}
	spaceID := p.Space
	if spaceID == "" {
		spaceID = "main"
	}
	if !spacePattern.MatchString(spaceID) {
		return out, invalid("Invalid memory space.")
	}
	query := strings.TrimSpace(p.Query)
	// A semantic entries page always needs a query. The host's unfiltered pool
	// refresh sends no query and stays empty; it must not become a broad
	// semantic page.
	if query == "" {
		return out, nil
	}
	// The host builds every scene from the authenticated conversation space
	// and only narrows it. A query addressed to the main space (empty or
	// "main") is an authorized main-space read in either contract shape: the
	// private v2 envelope or the published v1 scene frame that carries the
	// host's bound main-space grant. Other privacy spaces stay on the explicit
	// project boundary and never reach global/main: they open a different bank
	// partition and the candidate scope check denies the global coordinate.
	mainSpaceGranted := spaceID == "main"
	// The adapter projects facts only; an explicit non-fact layer cannot be
	// answered from these records.
	if len(p.Layers) > 0 && !slices.Contains(p.Layers, "fact") {
		return out, nil
	}
	a := access{partition: partition{OwnerID: e.cfg.OwnerID, SpaceID: spaceID, DatasetID: e.cfg.DatasetID}, Visibility: []string{"shared_with_workers"}}
	if v2 && mainSpaceGranted && env.IncludeAssistantOnly {
		a.Visibility = []string{"shared_with_workers", "assistant_only"}
	}
	if mainSpaceGranted {
		a.Scopes = append(a.Scopes, scope{Kind: "global", ID: "main"})
	}
	seenProjects := map[string]bool{}
	for _, project := range p.Projects {
		s := scope{Kind: "project", ID: project}
		if !s.valid() {
			return out, invalid("Invalid project coordinate.")
		}
		if seenProjects[project] {
			continue
		}
		seenProjects[project] = true
		a.Scopes = append(a.Scopes, s)
	}
	if len(a.Scopes) == 0 {
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, entriesInteractiveTimeout)
	defer cancel()
	res, err := e.recall(ctx, recallRequest{access: a, Query: p.Query, Limit: 500, MaxTokens: 2048})
	if err != nil {
		return out, err
	}
	if res.Degraded != "" {
		return out, &ext.Error{Code: "not_ready", Message: "Hindsight recall is temporarily unavailable."}
	}
	entries := []wire.MemoryEntry{}
	for i, c := range res.Candidates {
		if c.Kind == "entity_state" || len(c.Sources) != 1 || utf8.RuneCountInString(c.Text) > 4096 || len(c.Categories) > 8 {
			continue
		}
		isMainGlobal := c.Scope.Kind == "global" && c.Scope.ID == "main"
		origin := spaceID
		if origin == "main" {
			origin = ""
		}
		entry := wire.MemoryEntry{ID: "hs-" + digest([]any{a.partition, c.ID}), Text: c.Text, Status: "active", OriginSpace: origin, Categories: c.Categories, Layer: "fact", Domain: "work", Rank: 1000 - i, SourceRef: c.Sources[0].ID}
		if !isMainGlobal {
			// Project facts keep their explicit applicability line and subject.
			entry.Where = &wire.MemoryWhere{Mode: "limited", Places: []wire.MemoryPlaceRef{{Kind: "project", ID: wire.MemoryPlaceID(c.Scope.ID)}}}
			if utf8.RuneCountInString(c.Scope.ID) <= 80 {
				entry.Subjects = []string{c.Scope.ID}
			}
		}
		entries = append(entries, entry)
	}
	start := 0
	fingerprint := digest([]any{env.ContractVersion, env.DatasetID, p.Space, a.Scopes, p.Query, p.Domain, p.Layers, entries})
	if p.After != "" {
		version, offset, ok := strings.Cut(p.After, ":")
		n, err := strconv.Atoi(offset)
		if !ok || err != nil || version != fingerprint || n < 1 || n >= len(entries) {
			return out, invalid("Memory cursor is invalid or stale.")
		}
		start = n
	}
	// Bound even a page of large UTF-8 entries below the v1 one-megabyte limit.
	end := min(start+p.Limit, len(entries), start+40)
	out.Entries = entries[start:end]
	if end < len(entries) {
		out.HasMore, out.After = true, fingerprint+":"+strconv.Itoa(end)
	}
	return out, nil
}

func listQuery(limit, offset int) url.Values {
	return url.Values{"limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
}

// validEntryLayer matches the host's published MemoryEntry layer vocabulary.
// The adapter currently projects only fact records; unknown layers yield no
// entries rather than being silently mislabeled.
func validEntryLayer(layer string) bool {
	switch layer {
	case "interaction_rule", "domain_principle", "stance", "portrait", "fact":
		return true
	}
	return false
}
