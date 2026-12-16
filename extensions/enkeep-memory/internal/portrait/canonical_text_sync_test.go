package portrait

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestLedgerSyncUsesCanonicalTextAndExportsLedgerRef(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	lr := entry.ResidentLedgerItem{
		ID:              "lg-bakery-canon-01",
		Kind:            entry.LedgerKindGuardrail,
		Scope:           "global",
		Text:            "Never confuse experimental weekend sourdough notes with standing bakery oven schedules",
		CompactText:     "Weekend sourdough notes are not bakery schedules",
		Status:          entry.LedgerStatusActive,
		Origin:          "extracted",
		GuardrailExempt: true,
		CoveredIDs:      []string{"i-bakery-ev-01"},
		Subjects:        []string{"bakery", "sourdough"},
		LastEvidenceAt:  "2026-12-15",
	}

	cl, _, _, ok := claimFromLedgerItemWithOrigin(st, lr, "en", false)
	if !ok {
		t.Fatal("claimFromLedgerItemWithOrigin returned ok=false")
	}
	if cl.Text != lr.Text {
		t.Fatalf("synced claim text = %q, want canonical full text %q", cl.Text, lr.Text)
	}
	if cl.LedgerRef != lr.ID {
		t.Fatalf("synced claim LedgerRef = %q, want %q", cl.LedgerRef, lr.ID)
	}

	pt := &Portrait{
		Version:     CurrentVersion,
		GeneratedAt: "2026-12-15T00:00:00Z",
		DataThrough: "2026-12-15",
		Sections: []DimensionSection{{
			Dimension: entry.PortraitDimGuardrails,
			Group:     GroupGuardrails,
			Claims:    []PortraitClaim{cl},
		}},
	}
	view := pt.ExportView()
	if len(view.Claims) != 1 {
		t.Fatalf("ExportView claims len = %d, want 1", len(view.Claims))
	}
	if view.Claims[0].Text != lr.Text {
		t.Fatalf("ExportView claim text = %q, want %q", view.Claims[0].Text, lr.Text)
	}
	if view.Claims[0].LedgerRef != lr.ID {
		t.Fatalf("ExportView claim LedgerRef = %q, want %q", view.Claims[0].LedgerRef, lr.ID)
	}
}
