package main

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"
)

type purgeRequest struct {
	partition
	PurgeID    string    `json:"purge_id"`
	Source     sourceRef `json:"source"`
	Scope      scope     `json:"scope"`
	Visibility string    `json:"visibility"`
}

type purgePlan struct {
	Units        []string `json:"units"`
	Observations []string `json:"observations"`
	Models       []string `json:"models"`
	Operations   []string `json:"operations"`
}

// List the complete collection. Incomplete or inconsistent pagination cannot
// establish the reverse lineage needed to issue a deletion receipt.
func listAll[T any](ctx context.Context, b *bank, path string, filter url.Values) ([]T, error) {
	const pageSize = 1000
	var result []T
	total := -1
	for offset := 0; ; {
		query := listQuery(pageSize, offset)
		maps.Copy(query, filter)
		var page struct {
			Items  []T  `json:"items"`
			Total  *int `json:"total"`
			Offset int  `json:"offset"`
		}
		if err := b.client.request(ctx, http.MethodGet, b.path+path+"?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		if page.Total == nil || page.Offset != offset || *page.Total > 100000 || offset+len(page.Items) > *page.Total || (total >= 0 && *page.Total != total) {
			return nil, errConflict
		}
		total = *page.Total
		result = append(result, page.Items...)
		offset += len(page.Items)
		if offset == *page.Total {
			return result, nil
		}
		if len(page.Items) == 0 {
			return nil, errConflict
		}
	}
}

// managedMemories lists what this adapter wrote. Observations keep the tags of
// their source facts ("combined" scopes), so other records in the bank cannot
// derive from a managed document. They can outnumber the managed ones by far.
func (b *bank) managedMemories(ctx context.Context) ([]providerMemory, error) {
	var units []providerMemory
	for _, state := range []string{"valid", "invalidated"} {
		page, err := listAll[providerMemory](ctx, b, "/memories/list", url.Values{"state": {state}, "tags": {managedTag}, "tags_match": {"all_strict"}})
		if err != nil {
			return nil, err
		}
		units = append(units, page...)
	}
	return units, nil
}

func (b *bank) drain(ctx context.Context) error {
	for {
		busy := false
		for _, status := range []string{"pending", "processing"} {
			var page struct {
				Total *int `json:"total"`
			}
			if err := b.client.request(ctx, http.MethodGet, b.path+"/operations?limit=1&status="+status, nil, &page); err != nil {
				return err
			}
			if page.Total == nil || *page.Total < 0 {
				return errConflict
			}
			busy = busy || *page.Total > 0
		}
		if !busy {
			return nil
		}
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (b *bank) planPurge(ctx context.Context, doc documentRecord) (*purgePlan, error) {
	plan := &purgePlan{Operations: slices.Clone(doc.Operations)}
	id := doc.Source.documentID()
	units, err := b.managedMemories(ctx)
	if err != nil {
		return nil, err
	}
	facts := map[string]bool{}
	affected := map[string]bool{}
	for _, m := range units {
		if !providerIDPattern.MatchString(m.ID) {
			return nil, errConflict
		}
		if m.kind() != "observation" {
			facts[m.ID] = true
			if m.DocumentID == id || slices.Contains(m.Tags, documentTag(id)) {
				affected[m.ID] = true
				plan.Units = append(plan.Units, m.ID)
			}
		}
	}
	for _, m := range units {
		if m.kind() != "observation" {
			continue
		}
		linked := slices.Contains(m.Tags, documentTag(id))
		unknown := len(m.parents()) == 0
		for _, parent := range m.parents() {
			linked = linked || affected[parent]
			unknown = unknown || !facts[parent]
		}
		if linked {
			plan.Observations = append(plan.Observations, m.ID)
		} else if unknown {
			// The missing source could be the target of this purge.
			b.state.Rebuild = true
			return nil, errConflict
		}
	}
	models, err := listAll[providerModel](ctx, b, "/mental-models", nil)
	if err != nil {
		return nil, err
	}
	for _, m := range models {
		local, ok := b.state.Models[m.ID]
		if !ok || m.BankID != b.id || !hasTags(m.Tags, local.tags()) {
			// Unknown models (including their histories) have no proven scope.
			b.state.Rebuild = true
			return nil, errConflict
		}
	}
	// Model scope and visibility are immutable. The model's trigger excludes
	// other models and uses strict tags, so all its historical generations
	// are confined to these coordinates. Delete every matching model.
	for _, m := range b.state.Models {
		if m.Scope == doc.Scope && m.Visibility == doc.Visibility {
			plan.Models = append(plan.Models, m.ID)
			plan.Operations = append(plan.Operations, m.Operations...)
		}
	}
	slices.Sort(plan.Models)
	slices.Sort(plan.Operations)
	plan.Operations = slices.Compact(plan.Operations)
	return plan, nil
}

func (b *bank) absent(ctx context.Context, path string) bool {
	return missing(b.client.request(ctx, http.MethodGet, b.path+path, nil, nil))
}

func (b *bank) eraseOperation(ctx context.Context, id string) bool {
	if !providerIDPattern.MatchString(id) {
		return false
	}
	path := b.path + "/operations/" + id
	err := b.client.request(ctx, http.MethodDelete, path+"/delete", nil, nil)
	if err != nil && !missing(err) {
		return false
	}
	var op providerOperation
	err = b.client.request(ctx, http.MethodGet, path, nil, &op)
	return missing(err) || (err == nil && op.ID == id && op.Status == "not_found")
}

func (e *engine) purge(ctx context.Context, p purgeRequest) (receipt, error) {
	if !p.Source.valid() || !p.Scope.valid() || !validVisibility(p.Visibility) || !validCoordinate(p.PurgeID) {
		return receipt{}, invalid("Purge requires an authorized source, revision, scope, visibility, and purge ID.")
	}
	ctx, cancel := e.deadline(ctx)
	defer cancel()
	b, err := e.openBank(ctx, p.partition, true)
	if err != nil {
		return receipt{}, err
	}
	defer b.close()
	if err := b.reconcileRetain(ctx, false); err != nil {
		return receipt{}, err
	}
	id := p.Source.documentID()
	key := p.PurgeID
	// The tombstone covers the whole document. The host can raise the revision
	// while it retries, and must still resume the same purge.
	target := p
	target.PurgeID, target.Source.Revision = "", 0
	fingerprint := digest(target)
	if r, replay, err := b.previous(key, fingerprint, p.Scope, p.Visibility); replay || err != nil {
		return r, err
	}
	doc, known := b.state.Documents[id]
	if known && (doc.Source.Revision > p.Source.Revision || doc.Scope != p.Scope || doc.Visibility != p.Visibility) {
		return receipt{}, errConflict
	}
	if b.state.Intent == nil {
		if err := b.begin(&intent{Kind: "purge", ID: key, Fingerprint: fingerprint, Scope: p.Scope, Visibility: p.Visibility, DocumentID: id, Document: &doc}); err != nil {
			return receipt{}, err
		}
	}
	if !known {
		b.state.Rebuild = true
		if err := b.save(); err != nil {
			return receipt{}, err
		}
		return b.pending("unknown_source_lineage"), nil
	}
	if !b.state.Created {
		ids, err := b.client.bankIDs(ctx)
		if err != nil {
			return b.pending("bank_readback"), nil
		}
		if !slices.Contains(ids, b.id) {
			return b.finishPurge(p.Source, doc, []string{"bank_absent"})
		}
		if !b.state.Creating {
			b.state.Rebuild = true
			if err := b.save(); err != nil {
				return receipt{}, err
			}
			return b.pending("unknown_source_lineage"), nil
		}
	}
	if err := b.drain(ctx); err != nil {
		return b.pending("drain_operations"), nil
	}
	in := b.state.Intent
	if in.Purge == nil {
		plan, err := b.planPurge(ctx, doc)
		if err != nil {
			if err := b.save(); err != nil {
				return receipt{}, err
			}
			return b.pending("reverse_lineage"), nil
		}
		in.Purge = plan
		if err := b.save(); err != nil {
			return receipt{}, err
		}
	}
	plan := in.Purge
	docPath := "/documents/" + id
	var deleted struct {
		Success bool `json:"success"`
	}
	err = b.client.request(ctx, http.MethodDelete, b.path+docPath, nil, &deleted)
	if (err != nil && !missing(err)) || (err == nil && !deleted.Success) || !b.absent(ctx, docPath) {
		return b.pending("document_delete_readback"), nil
	}
	for _, model := range plan.Models {
		path := "/mental-models/" + model
		err := b.client.request(ctx, http.MethodDelete, b.path+path, nil, nil)
		if (err != nil && !missing(err)) || !b.absent(ctx, path) || !b.absent(ctx, path+"/history") {
			return b.pending("mental_model_delete_readback"), nil
		}
	}
	if err := b.drain(ctx); err != nil {
		return b.pending("drain_operations"), nil
	}
	for _, unit := range plan.Units {
		if !b.absent(ctx, "/memories/"+unit) {
			return b.pending("fact_delete_readback"), nil
		}
	}
	for _, observation := range plan.Observations {
		if !b.absent(ctx, "/memories/"+observation) || !b.absent(ctx, "/memories/"+observation+"/history") {
			return b.pending("observation_delete_readback"), nil
		}
	}
	remaining, err := b.managedMemories(ctx)
	if err != nil {
		return b.pending("memory_list_readback"), nil
	}
	for _, m := range remaining {
		if m.DocumentID == id || slices.Contains(m.Tags, documentTag(id)) || slices.Contains(plan.Observations, m.ID) {
			return b.pending("remaining_memories"), nil
		}
		for _, parent := range m.parents() {
			if slices.Contains(plan.Units, parent) {
				return b.pending("remaining_observations"), nil
			}
		}
	}
	var recall recallResponse
	query := map[string]any{"query": "Recall facts about the deleted source.", "budget": "low", "max_tokens": 1024, "tags": []string{documentTag(id)}, "tags_match": "all_strict", "types": []string{"world", "experience", "observation"}}
	if err := b.client.request(ctx, http.MethodPost, b.path+"/memories/recall", query, &recall); err != nil || recall.Results == nil || len(recall.Results) != 0 {
		return b.pending("strict_recall_readback"), nil
	}
	for _, op := range plan.Operations {
		if !b.eraseOperation(ctx, op) {
			return b.pending("operation_delete_readback"), nil
		}
	}
	// Hindsight retains document history event IDs and counters. The adapter
	// never exposes this history after the source is tombstoned.
	for _, model := range plan.Models {
		delete(b.state.Models, model)
	}
	return b.finishPurge(p.Source, doc, []string{"document_404", "facts_404", "observations_404", "mental_models_and_history_404", "strict_recall_empty", "operations_absent"})
}

func (b *bank) finishPurge(source sourceRef, doc documentRecord, verified []string) (receipt, error) {
	// Keep only a tombstone, not source text, content hash or old receipts' payloads.
	id := source.documentID()
	b.state.Documents[id] = documentRecord{Source: source, Scope: doc.Scope, Visibility: doc.Visibility, Purged: true}
	b.state.Generation++
	return b.finish(receipt{DocumentID: id, Revision: source.Revision, Verified: verified})
}
