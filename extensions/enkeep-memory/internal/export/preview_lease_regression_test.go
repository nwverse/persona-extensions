package export

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestPreviewReleasesScopedLookupLease(t *testing.T) {
	dir := t.TempDir()
	stFile, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	asOf := "2026-12-14"
	stFile.Lock()
	for i := 0; i < 6; i++ {
		cid := fmt.Sprintf("cold-prev-%03d", i)
		stFile.S.Entries[cid] = &entry.Entry{
			ID:     cid,
			Text:   fmt.Sprintf("Archived preview backing %03d", i),
			Facet:  entry.Workflow,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Origin: entry.Behavior,
			Status: entry.Dormant,
			First:  "2026-08-01",
			Last:   "2026-08-05",
			Count:  1,
		}
		hid := fmt.Sprintf("hot-prev-%03d", i)
		stFile.S.Entries[hid] = &entry.Entry{
			ID:      hid,
			Text:    fmt.Sprintf("Prefer concise preview output for area %03d", i),
			Facet:   entry.Workflow,
			Kind:    entry.KindRule,
			Grain:   entry.Class,
			Members: []string{cid},
			Origin:  entry.SelfReport,
			Status:  entry.Stable,
			First:   asOf,
			Last:    asOf,
			Count:   1,
			Vt:      &entry.ValidTime{F: "2020-01-01", T: "2020-06-01"},
		}
	}
	stFile.S.ActiveDays = []string{asOf}
	if err := stFile.Save(); err != nil {
		stFile.Unlock()
		t.Fatal(err)
	}
	if err := stFile.Retier(asOf); err != nil {
		stFile.Unlock()
		t.Fatal(err)
	}
	stFile.Unlock()
	if err := stFile.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if !reopened.S.HasColdStore() {
		t.Fatal("expected cold store after Retier")
	}

	var scans atomic.Int64
	reopened.S.ColdScanHook = func() { scans.Add(1) }

	src := &exitline.ClaimsSource{
		Mode:           exitline.ClaimsReadOn,
		Lookup:         store.EntryLookup(reopened.S),
		LookupUncached: true,
	}
	// 1. Pre-aggregated state after Retier resolves ColdClaims with 0 cold segment scans.
	readyFiles, err := Preview(context.Background(), reopened.S, Options{
		Dir:          dir,
		Lang:         "en",
		Loc:          time.UTC,
		ClaimsSource: src,
	})
	if err != nil {
		t.Fatalf("Preview (pre-aggregated) failed: %v", err)
	}
	if got := scans.Load(); got != 0 {
		t.Fatalf("Preview (pre-aggregated) ColdScanHook = %d, want 0", got)
	}
	if refs := store.ScopedEntryLookupLeaseRefs(reopened.S); refs != 0 {
		t.Fatalf("ScopedEntryLookupLeaseRefs after pre-aggregated Preview = %d, want 0", refs)
	}

	// 2. Legacy unmigrated state (ColdClaimsVersion == 0) falls back to cold segments
	// under a scoped lease (1 scan), releases the lease on exit, and produces byte-identical Preview files.
	for _, e := range reopened.S.Entries {
		if e != nil {
			e.InvalidateColdClaimsSummary()
		}
	}
	scans.Store(0)
	legacyFiles, err := Preview(context.Background(), reopened.S, Options{
		Dir:          dir,
		Lang:         "en",
		Loc:          time.UTC,
		ClaimsSource: src,
	})
	if err != nil {
		t.Fatalf("Preview (legacy fallback) failed: %v", err)
	}
	if got := scans.Load(); got != 1 {
		t.Fatalf("Preview (legacy fallback) ColdScanHook = %d, want 1", got)
	}
	if refs := store.ScopedEntryLookupLeaseRefs(reopened.S); refs != 0 {
		t.Fatalf("ScopedEntryLookupLeaseRefs after legacy Preview = %d, want 0", refs)
	}
	readyJSON, _ := json.Marshal(readyFiles)
	legacyJSON, _ := json.Marshal(legacyFiles)
	if !bytes.Equal(readyJSON, legacyJSON) {
		t.Fatalf("Preview output diverged between ColdClaims summary and cold-segment read:\nready:  %s\nlegacy: %s", readyJSON, legacyJSON)
	}
}
