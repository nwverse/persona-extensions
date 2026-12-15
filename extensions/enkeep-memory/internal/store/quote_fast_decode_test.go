package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
)

func TestDecodeQuoteRecordValue_DifferentialParity(t *testing.T) {
	lines := []string{
		`{"k":"a1b2c3d4e5f6","q":"Synthetic plain quote about orchard pruning."}`,
		`{"k":"0123456789ab","q":"【合成样例】温室湿度偏低时需要提前洒水"}`,
		`{"k":"0123456789cd","q":"line1\nline2\t\"quoted\"\\path\/end\r\b\f"}`,
		`{"k":"0123456789ef","q":"ends with backslash \\"}`,
		`{"k":"012345678900","q":""}`,
		"  {\"k\":\"012345678901\",\"q\":\"trimmed whitespace\"}\n",
		// Fallback cases (must match json.Unmarshal identically):
		`{"k":"012345678902","q":"unicode escape \u4e16\u754c"}`,
		`{"q":"reordered fields","k":"012345678903"}`,
		`{"k":"012345678904","q":"with extra field","extra":"ignored"}`,
		`{"k": "012345678905", "q": "pretty spaced json"}`,
		// Malformed JSON cases (fast extractor returns ok=false so json.Unmarshal reports error):
		`{"k":"012345678906","q":"unterminated escape \"}`,
		`{"k":"012345678907","q":"raw` + "\n" + `newline"}`,
		`not json at all`,
	}

	for i, line := range lines {
		buf := []byte(line)
		var wantRec QuoteRecord
		wantErr := json.Unmarshal(buf, &wantRec)

		got, ok := decodeQuoteRecordValue(buf)
		if wantErr != nil {
			if ok {
				t.Fatalf("case %d (%q): fast decoder accepted malformed JSON as %q", i, line, got)
			}
			continue
		}
		if ok && got != wantRec.Q {
			t.Fatalf("case %d (%q): decodeQuoteRecordValue = %q, want %q", i, line, got, wantRec.Q)
		}
	}

	// Verify fast path actually handles standard compact lines (including UTF-8 and common escapes).
	for i := 0; i <= 5; i++ {
		if _, ok := decodeQuoteRecordValue([]byte(lines[i])); !ok {
			t.Fatalf("expected standard compact line %d (%q) to take fast path", i, lines[i])
		}
	}
}

func TestQuoteSidecar_FastDecodeLookupAndAllocCap(t *testing.T) {
	dir := t.TempDir()
	qs := NewQuoteSidecar(filepath.Join(dir, "quotes-v3.jsonl"))
	defer func() { _ = qs.Close() }()

	quotes := map[string]string{
		"a1b2c3d4e501": "Synthetic plain orchard quote for fast lookup.",
		"a1b2c3d4e502": "【合成样例】图书馆编目规则：按出版年份递增归档。",
		"a1b2c3d4e503": "Line one\nLine two with \"quotes\" and \\slash\\",
		"a1b2c3d4e504": "Unicode fallback \u00e9 and \u4e16\u754c",
	}
	if _, err := qs.AppendBatch(quotes); err != nil {
		t.Fatalf("AppendBatch: %v", err)
	}

	for k, want := range quotes {
		got, ok, err := qs.Lookup(k)
		if err != nil || !ok || got != want {
			t.Fatalf("Lookup(%q) = (%q, %v, %v), want (%q, true, nil)", k, got, ok, err, want)
		}
	}

	// Verify bounded LRU byte cap is still strictly enforced.
	if qs.lru.curBytes > quoteSidecarLRUMaxBytes {
		t.Fatalf("QuoteSidecar LRU bytes = %d exceeds cap %d", qs.lru.curBytes, quoteSidecarLRUMaxBytes)
	}

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	sample := []byte(fmt.Sprintf(`{"k":"a1b2c3d4e501","q":%q}`, quotes["a1b2c3d4e501"]))
	allocs := testing.AllocsPerRun(200, func() {
		q, ok := decodeQuoteRecordValue(sample)
		if !ok || q != quotes["a1b2c3d4e501"] {
			t.Fatalf("unexpected fast decode result: %q %v", q, ok)
		}
	})
	if allocs > 1 {
		t.Fatalf("decodeQuoteRecordValue(unescaped) allocs = %.1f, want <= 1", allocs)
	}
}
