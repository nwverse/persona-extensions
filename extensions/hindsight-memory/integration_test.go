package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// This test exercises the actual Hindsight API. Each invocation exclusively
// owns two random, synthetic banks, even when an assertion fails midway.
func TestHindsightLiveLifecycle(t *testing.T) {
	endpoint := os.Getenv("HINDSIGHT_TEST_URL")
	if endpoint == "" {
		t.Skip("set HINDSIGHT_TEST_URL to the local Hindsight API")
	}
	u, err := url.Parse(endpoint)
	if err != nil || !loopback(u.Hostname()) {
		t.Fatal("integration tests require a numeric loopback endpoint")
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		t.Fatal(err)
	}
	cfg, err := normalizeConfig(config{Endpoint: endpoint, Enabled: true, AllowWrites: true, OwnerID: "test-owner", DatasetID: "alpha", BankPrefix: "hs-test-" + hex.EncodeToString(random[:]), TimeoutSeconds: 300}, "")
	if err != nil {
		t.Fatal(err)
	}
	e := &engine{cfg: cfg, client: newClient(cfg, "", nil), dir: t.TempDir()}
	ctx := context.Background()
	var health struct{ Status, Database string }
	if err := e.client.request(ctx, http.MethodGet, "/health", nil, &health); err != nil || health.Status != "healthy" || health.Database != "connected" {
		t.Fatalf("health: %+v %v", health, err)
	}
	var api struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
	}
	if err := e.client.request(ctx, http.MethodGet, "/openapi.json", nil, &api); err != nil || api.Info.Version != "1.3.3" {
		t.Fatalf("expected Hindsight 1.3.3, got %q: %v", api.Info.Version, err)
	}
	t.Logf("real Hindsight version=%s health=%s database=%s", api.Info.Version, health.Status, health.Database)
	bankA, _ := e.bankID(fixturePartition("alpha"))
	bankB, _ := e.bankID(fixturePartition("beta"))
	bankPath := func(id string) string { return "/v1/default/banks/" + id }
	listBanks := func(ctx context.Context) ([]string, error) {
		var ids []string
		for offset := 0; ; {
			var page struct {
				Banks []struct {
					ID          string `json:"bank_id"`
					AlternateID string `json:"id"`
				} `json:"banks"`
				Total int `json:"total"`
			}
			if err := e.client.request(ctx, http.MethodGet, fmt.Sprintf("/v1/default/banks?limit=100&offset=%d", offset), nil, &page); err != nil {
				return nil, err
			}
			for _, b := range page.Banks {
				id := b.ID
				if id == "" {
					id = b.AlternateID
				}
				ids = append(ids, id)
			}
			offset += len(page.Banks)
			if offset >= page.Total {
				return ids, nil
			}
			if len(page.Banks) == 0 {
				return nil, errConflict
			}
		}
	}
	existing, err := listBanks(ctx)
	if err != nil || slices.Contains(existing, bankA) || slices.Contains(existing, bankB) {
		t.Fatalf("test banks must be new: %v", err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		for _, id := range []string{bankA, bankB} {
			if err := e.client.request(cleanup, http.MethodDelete, bankPath(id), nil, nil); err != nil && !missing(err) {
				t.Errorf("cleanup %s: %v", id, err)
			}
		}
		ids, err := listBanks(cleanup)
		if err != nil || slices.Contains(ids, bankA) || slices.Contains(ids, bankB) {
			t.Errorf("temporary bank cleanup not verified: %v", err)
		} else {
			t.Logf("cleanup verified: both synthetic banks absent (remaining banks=%d)", len(ids))
		}
	})
	t.Logf("synthetic banks: %s %s", bankA, bankB)
	const query = "What is the synthetic Atlas device release gate code?"
	content := func(code string) string { return "The synthetic Atlas device release gate code is " + code + "." }
	a := fixtureRetain("alpha", "atlas-gate", "atlas", content("VIOLET-731"), 1)
	accessA := fixtureAccess("alpha", "atlas")
	first := retainComplete(t, e, a)
	inspectDoc := func(r receipt, access access) providerDocument {
		t.Helper()
		result, err := e.inspect(ctx, inspectRequest{access: access, Kind: "document", ID: r.DocumentID})
		if err != nil || result.Document == nil {
			t.Fatalf("inspect document: %v", err)
		}
		return *result.Document
	}
	firstDoc := inspectDoc(first, accessA)
	if firstDoc.UnitCount == 0 || !strings.Contains(firstDoc.OriginalText, "VIOLET-731") {
		t.Fatalf("first retain did not produce the source fact: %+v", firstDoc)
	}
	firstRecall := recallFixture(t, e, accessA)
	if len(firstRecall.Candidates) == 0 {
		t.Fatal("first retain did not recall")
	}
	replay := a
	replay.OperationID = "same-revision-replay"
	again := retainComplete(t, e, replay)
	againDoc := inspectDoc(again, accessA)
	if again.DocumentID != first.DocumentID || firstDoc.UnitCount != againDoc.UnitCount || firstDoc.ContentHash != againDoc.ContentHash {
		t.Fatal("retain replay changed stable document")
	}
	t.Logf("retain replay: same document=%s units=%d revision=%d hash unchanged", first.DocumentID, againDoc.UnitCount, again.Revision)
	a.Source.Revision = 2
	a.OperationID = "revision-2"
	a.Content = content("JADE-842")
	updated := retainComplete(t, e, a)
	updatedDoc := inspectDoc(updated, accessA)
	if updated.DocumentID != first.DocumentID || !strings.Contains(updatedDoc.OriginalText, "JADE-842") || strings.Contains(updatedDoc.OriginalText, "VIOLET-731") {
		t.Fatal("stable document replacement failed")
	}
	if _, err := e.retain(ctx, replay); err == nil {
		t.Fatal("older revision replay accepted")
	}
	t.Logf("retain revision=2 replaced prior text, units=%d, older revision rejected, async=%s", updatedDoc.UnitCount, updated.ProviderOperation)
	b := fixtureRetain("beta", "atlas-gate", "atlas", content("AMBER-946"), 1)
	beta := retainComplete(t, e, b)
	if beta.BankID == updated.BankID || beta.DocumentID != updated.DocumentID {
		t.Fatal("bank identity collision")
	}
	other := fixtureRetain("alpha", "other-gate", "other", content("SILVER-398"), 1)
	retainComplete(t, e, other)
	// Insert a synthetic untagged document via the public service API to
	// exercise the actual strict filter against a legacy provider record.
	var untagged struct {
		Success bool `json:"success"`
	}
	if err := e.client.request(ctx, http.MethodPost, bankPath(bankA)+"/memories", map[string]any{"items": []any{map[string]any{"document_id": "synthetic-untagged", "content": content("BRONZE-217")}}, "async": false}, &untagged); err != nil || !untagged.Success {
		t.Fatalf("untagged fixture: %v", err)
	}
	recall := func(a access) recallResult {
		t.Helper()
		r, err := e.recall(ctx, recallRequest{access: a, Query: query, Limit: 50})
		if err != nil || r.Degraded != "" {
			t.Fatalf("recall: %+v %v", r, err)
		}
		return r
	}
	checkRecall := func(r recallResult, expected string, forbidden ...string) {
		t.Helper()
		found := false
		for _, c := range r.Candidates {
			found = found || strings.Contains(c.Text, expected)
			for _, bad := range forbidden {
				if strings.Contains(c.Text, bad) {
					t.Fatalf("unexpected recall content %q", c.Text)
				}
			}
		}
		if !found {
			t.Fatalf("expected %s: %+v", expected, r)
		}
	}
	alphaRecall := recall(accessA)
	checkRecall(alphaRecall, "JADE-842", "VIOLET-731", "AMBER-946", "SILVER-398", "BRONZE-217")
	checkRecall(recall(fixtureAccess("beta", "atlas")), "AMBER-946", "JADE-842")
	if _, err := e.recall(ctx, recallRequest{access: access{partition: a.partition, Visibility: accessA.Visibility}, Query: query, Limit: 20}); err == nil {
		t.Fatal("empty scope accepted")
	}
	if _, err := e.inspect(ctx, inspectRequest{access: fixtureAccess("beta", "atlas"), Kind: "memory", ID: alphaRecall.Candidates[0].ID}); !missing(err) {
		t.Fatalf("cross-bank memory read should be HTTP 404, got %v", err)
	}
	t.Logf("strict recall: alpha=%d candidates, beta isolated, untagged and wrong-scope excluded, empty scope denied", len(alphaRecall.Candidates))
	legacy, err := e.entries(ctx, wire.MemoryEntriesParams{Contribution: "memory", Limit: 20, Projects: []string{"atlas"}, Query: query})
	if err != nil || len(legacy.Entries) == 0 {
		t.Fatalf("legacy memory.entries: %v", err)
	}
	t.Logf("memory.entries: %d tagged project entries", len(legacy.Entries))
	modelReq := reflectRequest{partition: a.partition, OperationID: "model-create", ModelID: "atlas-summary", Scope: a.Scope, Visibility: a.Visibility, Revision: 1, Name: "Synthetic Atlas gate summary", Query: query}
	model, err := e.reflect(ctx, modelReq)
	mustComplete(t, model, err)
	mi, err := e.inspect(ctx, inspectRequest{access: accessA, Kind: "mental_model", ID: model.ModelID, IncludeHistory: true})
	if err != nil || mi.Model == nil || !strings.Contains(mi.Model.Content, "JADE-842") {
		t.Fatalf("mental model did not reflect source: %+v %v", mi.Model, err)
	}
	t.Logf("mental model create completed: %s content=%q", model.ProviderOperation, mi.Model.Content)
	var fact candidate
	for _, c := range alphaRecall.Candidates {
		if c.Kind == "fact" || c.Kind == "experience" {
			fact = c
			break
		}
	}
	if fact.ID == "" {
		t.Fatal("no source fact to edit")
	}
	edit := mutateRequest{access: accessA, OperationID: "edit-fact", ID: fact.ID, Expected: fact.Revision, Action: "edit", Text: content("CORAL-265")}
	edited, err := e.mutate(ctx, edit)
	mustComplete(t, edited, err)
	checkRecall(recall(accessA), "CORAL-265", "JADE-842")
	if _, err := e.mutate(ctx, mutateRequest{access: accessA, OperationID: "stale-edit", ID: fact.ID, Expected: fact.Revision, Action: "edit", Text: content("STALE-000")}); err == nil {
		t.Fatal("stale edit accepted")
	}
	modelReq.OperationID = "model-refresh"
	modelReq.Expected = 1
	modelReq.Revision = 2
	model, err = e.reflect(ctx, modelReq)
	mustComplete(t, model, err)
	mi, err = e.inspect(ctx, inspectRequest{access: accessA, Kind: "mental_model", ID: model.ModelID, IncludeHistory: true})
	if err != nil || mi.Model == nil || !strings.Contains(mi.Model.Content, "CORAL-265") {
		t.Fatalf("mental model refresh: %+v %v", mi.Model, err)
	}
	if !strings.Contains(string(mi.History), "JADE-842") {
		t.Fatal("test needs real prior mental model history")
	}
	t.Logf("edit readback and refresh complete: model=%q, prior history contains JADE-842", mi.Model.Content)
	otherRecall := recall(fixtureAccess("alpha", "other"))
	var otherFact candidate
	for _, c := range otherRecall.Candidates {
		if c.Kind == "fact" || c.Kind == "experience" {
			otherFact = c
			break
		}
	}
	if otherFact.ID == "" {
		t.Fatal("no fact to invalidate")
	}
	invalidation, err := e.mutate(ctx, mutateRequest{access: fixtureAccess("alpha", "other"), OperationID: "invalidate-other", ID: otherFact.ID, Expected: otherFact.Revision, Action: "invalidate", Reason: "Synthetic correction"})
	mustComplete(t, invalidation, err)
	if len(recall(fixtureAccess("alpha", "other")).Candidates) != 0 {
		t.Fatal("invalidated fact remains in recall")
	}
	// Require a real derived observation before testing propagation.
	var consolidation struct {
		OperationID string `json:"operation_id"`
	}
	if err := e.client.request(ctx, http.MethodPost, bankPath(bankA)+"/consolidate", map[string]any{}, &consolidation); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 300*time.Second)
	_, err = e.client.waitOperation(bounded, bankPath(bankA), consolidation.OperationID)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	bank, err := e.openBank(ctx, a.partition, false)
	if err != nil {
		t.Fatal(err)
	}
	units, err := bank.managedMemories(ctx)
	bank.close()
	if err != nil {
		t.Fatal(err)
	}
	var derived []string
	for _, m := range units {
		if m.kind() == "observation" && slices.Contains(m.parents(), fact.ID) {
			derived = append(derived, m.ID)
		}
	}
	if len(derived) == 0 {
		t.Fatal("no source-linked observation before purge")
	}
	t.Logf("before purge: source fact=%s, derived observations=%d, mental model with prior history", fact.ID, len(derived))
	purge := purgeRequest{partition: a.partition, PurgeID: "source-forget", Source: a.Source, Scope: a.Scope, Visibility: a.Visibility}
	pr, err := e.purge(ctx, purge)
	mustComplete(t, pr, err)
	t.Logf("purge receipt: %+v", pr)
	for _, path := range []string{"/documents/" + updated.DocumentID, "/memories/" + fact.ID, "/mental-models/" + model.ModelID, "/mental-models/" + model.ModelID + "/history"} {
		if err := e.client.request(ctx, http.MethodGet, bankPath(bankA)+path, nil, nil); !missing(err) {
			t.Fatalf("expected 404 for %s: %v", path, err)
		}
		t.Logf("GET %s: HTTP 404", path)
	}
	for _, id := range derived {
		if err := e.client.request(ctx, http.MethodGet, bankPath(bankA)+"/memories/"+id, nil, nil); !missing(err) {
			t.Fatalf("derived observation %s still readable: %v", id, err)
		}
	}
	if len(recall(accessA).Candidates) != 0 {
		t.Fatal("purged source remains in strict recall")
	}
	checkRecall(recall(fixtureAccess("beta", "atlas")), "AMBER-946", "JADE-842", "CORAL-265")
	if _, err := e.retain(ctx, a); err == nil {
		t.Fatal("purged revision resurrected")
	}
	t.Log("after purge: strict recall empty; other bank retains its own fact; observation IDs and mental-model history absent")
}
