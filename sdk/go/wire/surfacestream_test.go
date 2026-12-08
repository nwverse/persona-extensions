package wire

import (
	"encoding/json"
	"testing"
)

func TestSurfaceReducerStreamProtocol2LifecycleAndReadOnlyLock(t *testing.T) {
	r := NewSurfaceReducer("surf_1")
	if !r.ReadOnly() {
		t.Fatal("fresh reducer must be read-only")
	}

	// 1. surface_begin opens streaming surface in read-only mode.
	if err := r.ApplyJSON([]byte(`{
		"op":"surface_begin","protocol":2,"surface_id":"surf_1","seq":1,"ui_version":14,
		"title":"Decode Sim","fallback":"Batch=32 is memory-bound","display_mode":"inline",
		"model":{"batch":32,"weights_gb":14,"tmp":"dropme"}
	}`)); err != nil {
		t.Fatalf("surface_begin: %v", err)
	}
	if r.State != SurfaceStateStreaming || !r.ReadOnly() {
		t.Fatalf("after begin: state=%q readonly=%v", r.State, r.ReadOnly())
	}

	// Persistent reply/open actions are strictly locked while streaming, while local Action.set is allowed.
	replyAct := &Action{ID: "ask", Reply: "continue"}
	openAct := &Action{ID: "link", Open: "https://example.com"}
	setAct := &Action{ID: "local", Set: &SetActionTarget{AdditionalProperties: map[string]json.RawMessage{"batch": json.RawMessage(`256`)}}}
	if r.CanExecuteAction(replyAct) || r.CanExecuteAction(openAct) {
		t.Fatal("persistent reply/open actions must be blocked while streaming")
	}
	if !r.CanExecuteAction(setAct) {
		t.Fatal("local Action.set should be permitted while streaming")
	}

	// 2. patch_model applies RFC 7396 Merge Patch (updates batch, deletes tmp via null).
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_model","protocol":2,"surface_id":"surf_1","seq":2,
		"patch":{"batch":128,"tmp":null}
	}`)); err != nil {
		t.Fatalf("patch_model: %v", err)
	}

	// Non-monotonic seq must be rejected.
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_model","protocol":2,"surface_id":"surf_1","seq":2,
		"patch":{"batch":256}
	}`)); err == nil {
		t.Fatal("expected duplicate seq to be rejected")
	}

	// Prototype-chain key in patch_model must be rejected.
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_model","protocol":2,"surface_id":"surf_1","seq":3,
		"patch":{"__proto__":{"polluted":true}}
	}`)); err == nil {
		t.Fatal("expected __proto__ in patch_model to be rejected")
	}

	// 3. patch_section and patch_item build the tree atomically.
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_section","protocol":2,"surface_id":"surf_1","seq":3,"section_key":"main","title":"Metrics"
	}`)); err != nil {
		t.Fatalf("patch_section: %v", err)
	}
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_item","protocol":2,"surface_id":"surf_1","seq":4,"section_key":"main","item_key":"picker",
		"item":{"type":"control_bar","key":"picker","kind":"pills","bind":"batch","options":[{"label":"32","value":32},{"label":"128","value":128}]}
	}`)); err != nil {
		t.Fatalf("patch_item picker: %v", err)
	}
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_item","protocol":2,"surface_id":"surf_1","seq":5,"section_key":"main","item_key":"cta",
		"item":{"type":"button","key":"cta","title":"Analyze","action":{"id":"ask","reply":"Analyze batch","values":{"b":{"$expr":["fmt","{0}",["get","batch"]]}}}}
	}`)); err != nil {
		t.Fatalf("patch_item cta: %v", err)
	}

	// 4. surface_commit without registered:true passes CheckAssistantView but keeps ReadOnly until registration.
	if err := r.ApplyJSON([]byte(`{
		"op":"surface_commit","protocol":2,"surface_id":"surf_1","seq":6
	}`)); err != nil {
		t.Fatalf("surface_commit: %v", err)
	}
	if r.State != SurfaceStateCommitted || !r.ReadOnly() {
		t.Fatalf("unregistered commit must remain readonly: state=%q readonly=%v", r.State, r.ReadOnly())
	}
	if r.CanExecuteAction(replyAct) {
		t.Fatal("persistent reply must remain locked before durable registration")
	}

	// Verify RFC 7396 null deletion removed "tmp" and kept "batch": 128.
	if _, hasTmp := r.CommittedView().Model.AdditionalProperties["tmp"]; hasTmp {
		t.Fatal("expected RFC 7396 null patch to delete model.tmp")
	}

	// 5. Durable registration lifts read-only lock.
	if err := r.MarkRegistered("view_surf_1", 1); err != nil {
		t.Fatalf("MarkRegistered: %v", err)
	}
	if r.ReadOnly() || !r.CanExecuteAction(replyAct) || !r.CanExecuteAction(openAct) {
		t.Fatal("expected read-only lock to lift after MarkRegistered")
	}
}

func TestSurfaceReducerAbortsOnInvalidCommit(t *testing.T) {
	r := NewSurfaceReducer("surf_bad")
	if err := r.ApplyJSON([]byte(`{
		"op":"surface_begin","protocol":2,"surface_id":"surf_bad","seq":1,"ui_version":14,
		"fallback":"Safe fallback text"
	}`)); err != nil {
		t.Fatal(err)
	}
	// Add a secret field (valid Component schema, forbidden by CheckAssistantView).
	if err := r.ApplyJSON([]byte(`{
		"op":"patch_item","protocol":2,"surface_id":"surf_bad","seq":2,"section_key":"s","item_key":"pw",
		"item":{"type":"field","key":"pw","name":"pw","label":"Password","kind":"secret"}
	}`)); err != nil {
		t.Fatal(err)
	}
	if err := r.ApplyJSON([]byte(`{
		"op":"surface_commit","protocol":2,"surface_id":"surf_bad","seq":3,"registered":true
	}`)); err == nil {
		t.Fatal("expected surface_commit with secret field to fail CheckAssistantView")
	}
	if r.State != SurfaceStateAborted || !r.ReadOnly() || r.Fallback() != "Safe fallback text" {
		t.Fatalf("expected aborted readonly state with fallback, got state=%q readonly=%v fallback=%q",
			r.State, r.ReadOnly(), r.Fallback())
	}
}

func TestSurfaceReducerPatchSectionReorderAndPreserveFields(t *testing.T) {
	r := NewSurfaceReducer("surf_order")
	frames := []string{
		`{"op":"surface_begin","protocol":2,"surface_id":"surf_order","seq":1,"ui_version":14,"fallback":"Order test"}`,
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":2,"section_key":"a","title":"Alpha","footer":"Foot A"}`,
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":3,"section_key":"b","title":"Beta","footer":"Foot B"}`,
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":4,"section_key":"c","title":"Gamma","footer":"Foot C"}`,
		// Reorder-only patch on existing section c (omitting title/footer) moves c before a and keeps Gamma/Foot C.
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":5,"section_key":"c","before_section":"a"}`,
		// Self-reference before_section must be a safe no-op and preserve title/footer.
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":6,"section_key":"c","before_section":"c"}`,
		// Nonexistent before_section must be a safe no-op and preserve title/footer.
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":7,"section_key":"a","before_section":"nonexistent"}`,
		// Forward reorder: move c (currently index 0) before b (currently index 2) while updating only footer.
		`{"op":"patch_section","protocol":2,"surface_id":"surf_order","seq":8,"section_key":"c","before_section":"b","footer":"Foot C2"}`,
		// Add items and reorder an existing item within section a.
		`{"op":"patch_item","protocol":2,"surface_id":"surf_order","seq":9,"section_key":"a","item_key":"i1","item":{"type":"text","key":"i1","text":"one"}}`,
		`{"op":"patch_item","protocol":2,"surface_id":"surf_order","seq":10,"section_key":"a","item_key":"i2","item":{"type":"text","key":"i2","text":"two"}}`,
		`{"op":"patch_item","protocol":2,"surface_id":"surf_order","seq":11,"section_key":"a","item_key":"i2","before_item":"i1","item":{"type":"text","key":"i2","text":"two-moved"}}`,
	}
	for i, raw := range frames {
		if err := r.ApplyJSON([]byte(raw)); err != nil {
			t.Fatalf("frame %d (%s): %v", i+1, raw, err)
		}
	}

	view, err := r.BuildView()
	if err != nil {
		t.Fatalf("BuildView: %v", err)
	}
	if len(view.Sections) != 3 {
		t.Fatalf("expected 3 sections, got %d", len(view.Sections))
	}
	gotOrder := []string{view.Sections[0].Key, view.Sections[1].Key, view.Sections[2].Key}
	wantOrder := []string{"a", "c", "b"}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("section order = %v, want %v", gotOrder, wantOrder)
		}
	}
	if view.Sections[0].Title != "Alpha" || view.Sections[0].Footer != "Foot A" {
		t.Fatalf("section a lost fields: %+v", view.Sections[0])
	}
	if view.Sections[1].Title != "Gamma" || view.Sections[1].Footer != "Foot C2" {
		t.Fatalf("section c mismatch: got title=%q footer=%q, want Gamma / Foot C2", view.Sections[1].Title, view.Sections[1].Footer)
	}
	if view.Sections[2].Title != "Beta" || view.Sections[2].Footer != "Foot B" {
		t.Fatalf("section b lost fields: %+v", view.Sections[2])
	}
	if len(view.Sections[0].Items) != 2 || view.Sections[0].Items[0].Key != "i2" || view.Sections[0].Items[0].Text != "two-moved" || view.Sections[0].Items[1].Key != "i1" {
		t.Fatalf("section a items not reordered: %+v", view.Sections[0].Items)
	}
}
