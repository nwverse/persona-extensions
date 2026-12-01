package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestQuoteSidecarMigrationSaveAndLegacyCompat(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{"2026-11-30"}
	st.S.Entries["e-legacy"] = &entry.Entry{
		ID: "e-legacy", Facet: entry.Judgement, Grain: entry.Class, Status: entry.Stable,
		Text: "synthetic principle",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/team-alpha", Day: "2026-11-28", N: 1, Who: entry.WhoSelf, Quote: "legacy inline quote <alpha> & beta"},
		},
		Last: "2026-11-28", Updated: "2026-11-28T00:00:00Z",
	}
	// 1. Legacy mode (no quotes-v3.jsonl): inline quote stays inline and reads transparently without migration.
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Unlock()

	legacyRe, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if legacyRe.HasQuoteSidecar() {
		t.Fatal("legacy uncompacted store should not activate quotes-v3.jsonl automatically")
	}
	if got := legacyRe.S.QuoteOf(legacyRe.S.Entries["e-legacy"].Evidence[0]); got != "legacy inline quote <alpha> & beta" {
		t.Fatalf("legacy QuoteOf mismatch: %q", got)
	}

	// 2. CompactState activates quotes-v3.jsonl and strips inline quotes from state.json.
	legacyRe.Lock()
	rep, err := legacyRe.CompactState("2026-11-30", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.QuotesExternalized != 1 {
		t.Fatalf("expected 1 externalized quote, got %+v", rep)
	}
	stateHash1 := fileSHA256(t, filepath.Join(dir, "state.json"))
	quotesHash1 := fileSHA256(t, filepath.Join(dir, QuotesSidecarFile))

	// 3. Second CompactState is strictly idempotent (0 newly externalized, identical SHA-256 on both files).
	rep2, err := legacyRe.CompactState("2026-11-30", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep2.QuotesExternalized != 0 {
		t.Fatalf("second CompactState unexpectedly externalized %d quotes", rep2.QuotesExternalized)
	}
	if h := fileSHA256(t, filepath.Join(dir, "state.json")); h != stateHash1 {
		t.Fatalf("second CompactState changed state.json SHA-256: %s != %s", h, stateHash1)
	}
	if h := fileSHA256(t, filepath.Join(dir, QuotesSidecarFile)); h != quotesHash1 {
		t.Fatalf("second CompactState changed quotes-v3.jsonl SHA-256: %s != %s", h, quotesHash1)
	}

	// 4. Transparent read-back on both State and zero-copy ReadProjection.
	proj := legacyRe.ReadProjection(time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	if got := proj.QuoteOf(proj.Entries["e-legacy"].Evidence[0]); got != "legacy inline quote <alpha> & beta" {
		t.Fatalf("ReadProjection QuoteOf mismatch: %q", got)
	}

	// 5. Runtime Save() on active sidecar automatically strips new inline quotes without mutating prior snapshot.
	snapEvBefore := legacyRe.S.Entries["e-legacy"]
	legacyRe.S.Entries["e-runtime"] = &entry.Entry{
		ID: "e-runtime", Facet: entry.Interaction, Grain: entry.Action, Status: entry.Candidate,
		Text: "runtime synthetic entry",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/team-beta", Day: "2026-11-30", N: 2, Who: entry.WhoSelf, Quote: "runtime added quote"},
		},
		Last: "2026-11-30", Updated: "2026-11-30T00:00:00Z",
	}
	if err := legacyRe.Save(); err != nil {
		t.Fatal(err)
	}
	_ = snapEvBefore
	if rt := legacyRe.S.Entries["e-runtime"].Evidence[0]; rt.Quote != "" || rt.QuoteRef == "" {
		t.Fatalf("expected runtime Save to strip inline quote, got %+v", rt)
	}
	if got := legacyRe.S.QuoteOf(legacyRe.S.Entries["e-runtime"].Evidence[0]); got != "runtime added quote" {
		t.Fatalf("runtime QuoteOf mismatch: %q", got)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "state.json")); err != nil || strings.Contains(string(raw), "runtime added quote") {
		t.Fatalf("state.json unexpectedly kept runtime quote inline (err=%v)", err)
	}

	// 6. Runtime Save() with no new inline quotes has minimal allocation (zero sidecar rewrite).
	qPath := filepath.Join(dir, QuotesSidecarFile)
	fixedMtime := time.Unix(1700000500, 0)
	if err := os.Chtimes(qPath, fixedMtime, fixedMtime); err != nil {
		t.Fatal(err)
	}
	var mBefore, mAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mBefore)
	if err := legacyRe.Save(); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&mAfter)
	if fi, err := os.Stat(qPath); err != nil || !fi.ModTime().Equal(fixedMtime) {
		t.Fatalf("Save with zero new inline quotes rewrote quotes-v3.jsonl (err=%v mtime=%v)", err, fi.ModTime())
	}
	if alloc := mAfter.TotalAlloc - mBefore.TotalAlloc; alloc > 512*1024 {
		t.Fatalf("no-op quote externalization during Save allocated too much: %d bytes", alloc)
	}

	// 7. ScrubQuoteSidecar zero-hit does zero disk writes; hit removes only unreferenced refs.
	if err := legacyRe.ScrubQuoteSidecar(nil); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(qPath); err != nil || !fi.ModTime().Equal(fixedMtime) {
		t.Fatalf("zero-hit ScrubQuoteSidecar touched quotes-v3.jsonl")
	}
	dropRef := legacyRe.S.Entries["e-runtime"].Evidence[0].QuoteRef
	keepRef := legacyRe.S.Entries["e-legacy"].Evidence[0].QuoteRef
	delete(legacyRe.S.Entries, "e-runtime")
	if err := legacyRe.ScrubQuoteSidecar(map[string]bool{dropRef: true, keepRef: true}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := legacyRe.LookupQuote(dropRef); err != nil || ok {
		t.Fatalf("expected dropped quote ref %s to be removed, ok=%v err=%v", dropRef, ok, err)
	}
	if got, ok, err := legacyRe.LookupQuote(keepRef); err != nil || !ok || got != "legacy inline quote <alpha> & beta" {
		t.Fatalf("expected kept quote ref %s to survive scrub, got=%q ok=%v err=%v", keepRef, got, ok, err)
	}
	legacyRe.Unlock()
}

func TestSidecarOffsetIndexLookupInvalidateAndRace(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{"2026-11-30"}
	const nItems = 200
	for i := 0; i < nItems; i++ {
		id := fmt.Sprintf("item-%03d", i)
		st.S.Items[id] = &Item{
			ID:       id,
			Class:    Fact,
			Claim:    fmt.Sprintf("synthetic claim #%d with <tags> & \"quotes\"", i),
			About:    "project-alpha",
			Status:   "active",
			LastSeen: "2026-11-28",
			Evidence: []Evidence{{Chat: "chats/team-a", Day: "2026-11-28", N: i + 1, Quote: fmt.Sprintf("item quote %d", i)}},
		}
		eid := fmt.Sprintf("e-%03d", i)
		st.S.Entries[eid] = &entry.Entry{
			ID: eid, Facet: entry.World, Grain: entry.Action, Status: entry.Stable,
			Text: fmt.Sprintf("synthetic entry %d", i),
			Evidence: []entry.Evidence{{
				Source: entry.SrcChat, Ref: "chats/team-a", Day: "2026-11-28", N: i + 1,
				Who: entry.WhoSelf, Quote: fmt.Sprintf("quote payload #%d with <html & \"escaped\" text>", i),
			}},
			Last: "2026-11-28", Updated: "2026-11-28T00:00:00Z",
		}
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompactState("2026-11-30", false); err != nil {
		t.Fatal(err)
	}
	st.Unlock()

	re, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Hit & miss verification on indexed items-v3.json and quotes-v3.jsonl.
	for _, idx := range []int{0, 1, 77, 199} {
		id := fmt.Sprintf("item-%03d", idx)
		it, ok, err := re.LookupItem(id)
		if err != nil || !ok || it == nil {
			t.Fatalf("LookupItem(%s) failed: it=%v ok=%v err=%v", id, it, ok, err)
		}
		wantClaim := fmt.Sprintf("synthetic claim #%d with <tags> & \"quotes\"", idx)
		if it.Claim != wantClaim {
			t.Fatalf("LookupItem(%s) claim mismatch: got %q want %q", id, it.Claim, wantClaim)
		}

		ev := re.S.Entries[fmt.Sprintf("e-%03d", idx)].Evidence[0]
		wantQ := fmt.Sprintf("quote payload #%d with <html & \"escaped\" text>", idx)
		if gotQ := re.S.QuoteOf(ev); gotQ != wantQ {
			t.Fatalf("QuoteOf(e-%03d) mismatch: got %q want %q", idx, gotQ, wantQ)
		}
	}
	if it, ok, err := re.LookupItem("item-missing"); err != nil || ok || it != nil {
		t.Fatalf("expected miss for item-missing, got it=%v ok=%v err=%v", it, ok, err)
	}
	if q, ok, err := re.LookupQuote("missing-ref"); err != nil || ok || q != "" {
		t.Fatalf("expected miss for missing-ref, got q=%q ok=%v err=%v", q, ok, err)
	}

	// Automatic index invalidation when files are atomically replaced out-of-band (even same byte length & mtime).
	itemsPath := filepath.Join(dir, ItemsSidecarFile)
	origStat, err := os.Stat(itemsPath)
	if err != nil {
		t.Fatal(err)
	}
	replacedItems := map[string]*Item{
		"item-000": {ID: "item-000", Class: Fact, Claim: "replaced claim 000", Status: "active", LastSeen: "2026-11-29"},
		"item-new": {ID: "item-new", Class: Fact, Claim: "newly inserted item", Status: "active", LastSeen: "2026-11-30"},
	}
	if err := writeItemsSidecarAtomic(itemsPath, replacedItems); err != nil {
		t.Fatal(err)
	}
	// Force identical mtime to verify os.SameFile / size catches replacement immediately.
	_ = os.Chtimes(itemsPath, origStat.ModTime(), origStat.ModTime())
	if it, ok, err := re.LookupItem("item-000"); err != nil || !ok || it.Claim != "replaced claim 000" {
		t.Fatalf("expected auto-invalidation on replaced items-v3.json, got it=%+v ok=%v err=%v", it, ok, err)
	}
	if it, ok, err := re.LookupItem("item-new"); err != nil || !ok || it.Claim != "newly inserted item" {
		t.Fatalf("expected item-new after auto-invalidation, got it=%+v ok=%v err=%v", it, ok, err)
	}
	if _, ok, err := re.LookupItem("item-199"); err != nil || ok {
		t.Fatalf("expected stale item-199 to vanish after replacement, ok=%v err=%v", ok, err)
	}

	// Same auto-invalidation test for quotes-v3.jsonl (same-size replacement).
	quotesPath := filepath.Join(dir, QuotesSidecarFile)
	qOrigStat, err := os.Stat(quotesPath)
	if err != nil {
		t.Fatal(err)
	}
	refA := entry.QuoteRefFor("updated quote alpha")
	lineBytes, _ := json.Marshal(QuoteRecord{K: refA, Q: "updated quote alpha"})
	lineBytes = append(lineBytes, '\n')
	tmpQ := filepath.Join(dir, ".tmp-replace-quotes")
	if err := os.WriteFile(tmpQ, lineBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpQ, quotesPath); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(quotesPath, qOrigStat.ModTime(), qOrigStat.ModTime())
	if got, ok, err := re.LookupQuote(refA); err != nil || !ok || got != "updated quote alpha" {
		t.Fatalf("expected auto-invalidation on replaced quotes-v3.jsonl, got=%q ok=%v err=%v", got, ok, err)
	}

	// Concurrent -race stress test: parallel readers + writer updating both sidecars.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	errCh := make(chan error, 16)
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				if _, _, err := re.LookupItem("item-000"); err != nil {
					select {
					case errCh <- fmt.Errorf("worker %d LookupItem: %w", worker, err):
					default:
					}
					return
				}
				if _, _, err := re.LookupQuote(refA); err != nil {
					select {
					case errCh <- fmt.Errorf("worker %d LookupQuote: %w", worker, err):
					default:
					}
					return
				}
				if i%16 == 0 {
					runtime.Gosched()
				}
			}
		}(g)
	}

	qs := re.ensureQuoteSidecar()
	for round := 0; round < 15; round++ {
		newQ := fmt.Sprintf("concurrent quote round %d", round)
		if _, err := qs.AppendBatch(map[string]string{entry.QuoteRefFor(newQ): newQ}); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("concurrent AppendBatch round %d: %v", round, err)
		}
		replacedItems[fmt.Sprintf("item-r-%d", round)] = &Item{
			ID: fmt.Sprintf("item-r-%d", round), Class: Fact, Claim: fmt.Sprintf("round %d claim", round), Status: "active", LastSeen: "2026-11-30",
		}
		if err := writeItemsSidecarAtomic(itemsPath, replacedItems); err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("concurrent items rewrite round %d: %v", round, err)
		}
	}
	close(stop)
	wg.Wait()
	select {
	case err := <-errCh:
		t.Fatal(err)
	default:
	}

	// Final verification of latest concurrent writes.
	if it, ok, err := re.LookupItem("item-r-14"); err != nil || !ok || it.Claim != "round 14 claim" {
		t.Fatalf("final concurrent LookupItem failed: it=%+v ok=%v err=%v", it, ok, err)
	}
	wantLastQ := "concurrent quote round 14"
	if got, ok, err := re.LookupQuote(entry.QuoteRefFor(wantLastQ)); err != nil || !ok || got != wantLastQ {
		t.Fatalf("final concurrent LookupQuote failed: got=%q ok=%v err=%v", got, ok, err)
	}
}
