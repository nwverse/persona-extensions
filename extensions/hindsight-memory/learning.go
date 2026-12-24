package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type retainRequest struct {
	partition
	OperationID string    `json:"operation_id"`
	Source      sourceRef `json:"source"`
	Scope       scope     `json:"scope"`
	Visibility  string    `json:"visibility"`
	Categories  []string  `json:"categories"`
	Content     string    `json:"content"`
	Context     string    `json:"context,omitempty"`
	Timestamp   string    `json:"timestamp,omitempty"`
}

var categoryPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func (p retainRequest) validate() error {
	if !p.Source.valid() || !p.Scope.valid() || !validVisibility(p.Visibility) || len(p.Categories) > 8 || strings.TrimSpace(p.Content) == "" || len(p.Content) > 1<<20 || len(p.Context) > 4096 {
		return invalid("Retain requires a versioned source, explicit scope, visibility, categories, and bounded content.")
	}
	// A nil category list means the caller did not classify the source.
	if p.Categories == nil {
		return errDenied
	}
	for _, category := range p.Categories {
		if !categoryPattern.MatchString(category) {
			return invalid("Invalid memory category.")
		}
	}
	if p.Timestamp != "" && p.Timestamp != "unset" {
		if _, err := time.Parse(time.RFC3339Nano, p.Timestamp); err != nil {
			return invalid("Invalid source timestamp.")
		}
	}
	return nil
}

type providerDocument struct {
	ID           string            `json:"id"`
	BankID       string            `json:"bank_id"`
	OriginalText string            `json:"original_text"`
	ContentHash  string            `json:"content_hash"`
	Tags         []string          `json:"tags"`
	Metadata     map[string]string `json:"document_metadata"`
	UnitCount    int               `json:"memory_unit_count"`
}

func (d documentRecord) metadata() map[string]string {
	return map[string]string{
		"persona_source_revision": strconv.FormatUint(d.Source.Revision, 10),
		"persona_digest":          d.Digest,
	}
}

func (d documentRecord) matchesMetadata(m map[string]string) bool {
	return m["persona_source_revision"] == strconv.FormatUint(d.Source.Revision, 10) && m["persona_digest"] == d.Digest
}

func (b *bank) readDocument(ctx context.Context, d documentRecord) (providerDocument, error) {
	var doc providerDocument
	err := b.client.request(ctx, http.MethodGet, b.path+"/documents/"+d.Source.documentID(), nil, &doc)
	if missing(err) || err == nil && (doc.ID != d.Source.documentID() || doc.BankID != b.id || doc.ContentHash != d.ContentHash || !d.matchesMetadata(doc.Metadata) || !hasTags(doc.Tags, d.tags())) {
		err = errConflict
	}
	return doc, err
}

func (b *bank) ensureCreated(ctx context.Context) error {
	if b.state.Created {
		return nil
	}
	if !b.state.Creating {
		// A bank without its ledger cannot be opened as a fresh writer.
		// This also protects a previous installation's source revisions.
		ids, err := b.client.bankIDs(ctx)
		if err != nil {
			return err
		}
		if slices.Contains(ids, b.id) {
			b.state.Rebuild = true
			if err := b.save(); err != nil {
				return err
			}
			return errConflict
		}
		b.state.Creating = true
		if err := b.save(); err != nil {
			return err
		}
	}
	var result struct {
		BankID string `json:"bank_id"`
	}
	if err := b.client.request(ctx, http.MethodPut, b.path, map[string]any{"name": b.id, "enable_observations": true}, &result); err != nil {
		return err
	}
	if result.BankID != b.id {
		return errConflict
	}
	b.state.Created = true
	b.state.Creating = false
	return b.save()
}

func (e *engine) retain(ctx context.Context, p retainRequest) (receipt, error) {
	if err := p.validate(); err != nil {
		return receipt{}, err
	}
	if !validCoordinate(p.OperationID) {
		return receipt{}, invalid("An operation ID is required.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, true)
	if err != nil {
		return receipt{}, err
	}
	defer b.close()
	id := p.Source.documentID()
	key := p.OperationID
	p.OperationID = ""
	fingerprint := digest(p)
	if in := b.state.Intent; in != nil && (in.ID != key || in.Fingerprint == fingerprint) {
		if err := b.reconcileRetain(ctx, in.ID == key); err != nil {
			return receipt{}, err
		}
	}
	d := documentRecord{Source: p.Source, Scope: p.Scope, Visibility: p.Visibility, Categories: p.Categories, Digest: fingerprint, ContentHash: fmt.Sprintf("%x", sha256.Sum256([]byte(p.Content)))}
	old, exists := b.state.Documents[id]
	if exists && (old.Purged || old.Source.Revision > p.Source.Revision || old.Scope != p.Scope || old.Visibility != p.Visibility || !slices.Equal(old.Categories, p.Categories) || (old.Source.Revision == p.Source.Revision && old.Digest != fingerprint)) {
		return receipt{}, errConflict
	}
	if r, replay, err := b.previous(key, fingerprint, p.Scope, p.Visibility); replay || err != nil {
		return r, err
	}
	if b.state.Intent == nil {
		d.Operations = old.Operations
		if err := b.begin(&intent{Kind: "retain", ID: key, Fingerprint: fingerprint, Scope: p.Scope, Visibility: p.Visibility, DocumentID: id, Document: &d, ProviderID: operationUUID(rand.Text())}); err != nil {
			return receipt{}, err
		}
	}
	if exists && old.committed() && old.Source.Revision == d.Source.Revision {
		// Replay with a different host operation ID still consumes no new work.
		return b.finish(receipt{DocumentID: id, Revision: d.Source.Revision, Verified: []string{"revision_already_applied"}})
	}
	if err := b.ensureCreated(ctx); err != nil {
		return b.pending("bank_create"), nil
	}
	in := b.state.Intent
	item := map[string]any{"content": p.Content, "document_id": id, "update_mode": "replace", "metadata": d.metadata(), "tags": d.tags(), "observation_scopes": "combined"}
	if p.Context != "" {
		item["context"] = p.Context
	}
	if p.Timestamp == "" {
		item["timestamp"] = "unset"
	} else {
		item["timestamp"] = p.Timestamp
	}
	var submitted struct {
		Success      bool     `json:"success"`
		BankID       string   `json:"bank_id"`
		OperationID  string   `json:"operation_id"`
		OperationIDs []string `json:"operation_ids"`
	}
	// Persist one UUID per attempt so a lost acknowledgement can be retried
	// idempotently and a confirmed failure can be submitted as new work.
	err = b.client.request(ctx, http.MethodPost, b.path+"/memories", map[string]any{"items": []any{item}, "async": true, "operation_id": in.ProviderID}, &submitted)
	if err != nil || !submitted.Success || submitted.BankID != b.id || submitted.OperationID != in.ProviderID || len(submitted.OperationIDs) > 1 {
		return b.pending("retain_submission"), nil
	}
	op, err := b.client.waitOperation(ctx, b.path, in.ProviderID)
	if err != nil {
		return b.pending("retain_operation"), nil
	}
	return b.finishRetain(ctx, op)
}

// Reconcile under the bank lock. An unresolved retain keeps fencing callers.
// A retry of the original payload can reuse a UUID whose submission was lost.
func (b *bank) reconcileRetain(ctx context.Context, retry bool) error {
	in := b.state.Intent
	if in == nil || in.Kind != "retain" || b.state.Rebuild {
		return nil
	}
	if !b.state.Created {
		// The ledger must record bank creation before a retain can be submitted.
		if !retry {
			return b.abandonRetain(providerOperation{})
		}
		return nil
	}
	op, err := b.client.operationStatus(ctx, b.path, in.ProviderID)
	switch {
	case missing(err) || err == nil && op.Status == "not_found":
		if !retry {
			return b.abandonRetain(providerOperation{})
		}
	case err == nil && op.Status == "failed":
		return b.abandonRetain(op)
	case err == nil && op.Status == "completed":
		_, err := b.finishRetain(ctx, op)
		return err
	}
	// Cancellation is cooperative in Hindsight. The worker may still be writing.
	return nil
}

func (b *bank) abandonRetain(op providerOperation) error {
	in := b.state.Intent
	if in.Document == nil || in.DocumentID != in.Document.Source.documentID() {
		return stateError()
	}
	// A failed job can leave partial data. Keep its lineage for purge and
	// keep authorizing recall with the last verified document, if any.
	d, ok := b.state.Documents[in.DocumentID]
	if !ok {
		d = *in.Document
		d.Uncommitted = true
	}
	if op.ID != "" {
		d.Operations = appendOperations(d.Operations, op)
	}
	b.state.Documents[in.DocumentID] = d
	b.state.Intent = nil
	b.state.Generation++
	if err := b.save(); err != nil {
		return err
	}
	if b.changed != nil {
		b.changed("retain_abandoned")
	}
	return nil
}

func (b *bank) finishRetain(ctx context.Context, op providerOperation) (receipt, error) {
	in := b.state.Intent
	if in.Document == nil || in.DocumentID != in.Document.Source.documentID() {
		return receipt{}, stateError()
	}
	d := *in.Document
	if _, err := b.readDocument(ctx, d); err != nil {
		return b.pending("document_readback"), nil
	}
	d.Operations = appendOperations(d.Operations, op)
	b.state.Documents[in.DocumentID] = d
	b.state.Generation++
	return b.finish(receipt{DocumentID: in.DocumentID, Revision: d.Source.Revision, ProviderOperation: op.ID, Verified: []string{"operation_completed", "document_readback"}})
}

func appendOperations(previous []string, op providerOperation) []string {
	ids := slices.Clone(previous)
	ids = append(ids, op.ID)
	for _, child := range op.Child {
		if providerIDPattern.MatchString(child.ID) {
			ids = append(ids, child.ID)
		}
	}
	return ids
}

type reflectRequest struct {
	partition
	OperationID string `json:"operation_id"`
	ModelID     string `json:"model_id"`
	Scope       scope  `json:"scope"`
	Visibility  string `json:"visibility"`
	Revision    uint64 `json:"revision"`
	Expected    uint64 `json:"expected_revision"`
	Name        string `json:"name"`
	Query       string `json:"query"`
}

type providerModel struct {
	ID        string   `json:"id"`
	BankID    string   `json:"bank_id"`
	Name      string   `json:"name"`
	Query     string   `json:"source_query"`
	Content   string   `json:"content"`
	Tags      []string `json:"tags"`
	Stale     bool     `json:"is_stale"`
	Refreshed string   `json:"last_refreshed_at"`
}

func (m modelRecord) tags() []string {
	return []string{managedTag, m.Scope.tag(), visibilityTag(m.Visibility)}
}

func (b *bank) readModel(ctx context.Context, m modelRecord) (providerModel, error) {
	var model providerModel
	err := b.client.request(ctx, http.MethodGet, b.path+"/mental-models/"+m.ID, nil, &model)
	if err == nil && (model.ID != m.ID || model.BankID != b.id || !hasTags(model.Tags, m.tags()) || model.Refreshed == "") {
		err = errConflict
	}
	return model, err
}

func (e *engine) reflect(ctx context.Context, p reflectRequest) (receipt, error) {
	if !validCoordinate(p.ModelID) || !p.Scope.valid() || !validVisibility(p.Visibility) || p.Revision == 0 || p.Revision <= p.Expected || strings.TrimSpace(p.Query) == "" || len(p.Query) > 4096 || strings.TrimSpace(p.Name) == "" || len(p.Name) > 256 {
		return receipt{}, invalid("Reflect requires a model, query, scope, visibility, and expected revision.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, true)
	if err != nil {
		return receipt{}, err
	}
	defer b.close()
	id := "model-" + digest(p.ModelID)
	key := p.OperationID
	p.OperationID = ""
	fingerprint := digest(p)
	if r, replay, err := b.previous(key, fingerprint, p.Scope, p.Visibility); replay || err != nil {
		return r, err
	}
	old, exists := b.state.Models[id]
	definition := digest([]string{p.Name, p.Query})
	if old.Revision != p.Expected || (exists && (old.Scope != p.Scope || old.Visibility != p.Visibility || old.Digest != definition)) {
		return receipt{}, errConflict
	}
	hasSource := false
	for _, doc := range b.state.Documents {
		if doc.committed() && doc.Scope == p.Scope && doc.Visibility == p.Visibility {
			hasSource = true
			break
		}
	}
	if !hasSource || !b.state.Created {
		return receipt{}, errDenied
	}
	m := modelRecord{ID: id, Scope: p.Scope, Visibility: p.Visibility, Revision: p.Revision, Digest: definition, Generation: b.state.Generation, Operations: old.Operations}
	if b.state.Intent == nil {
		if err := b.begin(&intent{Kind: "reflect", ID: key, Fingerprint: fingerprint, Scope: p.Scope, Visibility: p.Visibility, Model: &m}); err != nil {
			return receipt{}, err
		}
	}
	in := b.state.Intent
	if !in.Submitting {
		// Let prior extraction and consolidation finish before the model
		// captures its source watermark.
		if err := b.drain(ctx); err != nil {
			return b.pending("drain_operations"), nil
		}
		in.Submitting = true
		if err := b.save(); err != nil {
			return receipt{}, err
		}
		var response struct {
			OperationID string `json:"operation_id"`
		}
		if exists {
			err = b.client.request(ctx, http.MethodPost, b.path+"/mental-models/"+id+"/refresh", map[string]string{"mode": "full"}, &response)
		} else {
			err = b.client.request(ctx, http.MethodPost, b.path+"/mental-models", map[string]any{"id": id, "name": p.Name, "source_query": p.Query, "tags": m.tags(), "max_tokens": 512, "trigger": map[string]any{"tags_match": "all_strict", "mode": "full", "budget": "low", "fact_types": []string{"world", "experience"}, "exclude_mental_models": true, "refresh_after_consolidation": false}}, &response)
		}
		if err != nil || !providerIDPattern.MatchString(response.OperationID) {
			// Create/refresh has no client operation ID. Do not repeat an
			// ambiguous submission, which could race a later edit or purge.
			b.state.Rebuild = true
			if err := b.save(); err != nil {
				return receipt{}, err
			}
			return b.pending("unconfirmed_model_submission"), nil
		}
		b.state.Intent.ProviderID = response.OperationID
		if err := b.save(); err != nil {
			return receipt{}, err
		}
	}
	if in.ProviderID == "" {
		b.state.Rebuild = true
		if err := b.save(); err != nil {
			return receipt{}, err
		}
		return b.pending("unconfirmed_model_submission"), nil
	}
	op, err := b.client.waitOperation(ctx, b.path, in.ProviderID)
	if err != nil {
		return b.pending("model_operation"), nil
	}
	model, err := b.readModel(ctx, m)
	if err != nil || model.Name != p.Name || model.Query != p.Query {
		return b.pending("model_readback"), nil
	}
	m.Operations = appendOperations(old.Operations, op)
	b.state.Models[id] = m
	return b.finish(receipt{ModelID: id, Revision: m.Revision, ProviderOperation: in.ProviderID, Verified: []string{"operation_completed", "model_readback"}})
}
