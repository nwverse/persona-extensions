package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"unicode/utf8"
)

// CallError records one failed sub-call during codemode_exec.
type CallError struct {
	API   string `json:"api"`
	Error string `json:"error"`
}

// ExecStats reports execution accounting and truncation metadata.
type ExecStats struct {
	Calls               int            `json:"calls"`
	FailedCalls         int            `json:"failed_calls"`
	DurationMS          int64          `json:"duration_ms"`
	MaxCalls            int            `json:"max_calls"`
	OutputBytes         int            `json:"output_bytes"`
	MaxOutputBytes      int            `json:"max_output_bytes"`
	Truncated           bool           `json:"truncated"`
	OriginalOutputBytes int            `json:"original_output_bytes,omitempty"`
	OriginalCounts      map[string]int `json:"original_counts,omitempty"`
}

// ExecResponse is the structured JSON envelope returned by codemode_exec.
type ExecResponse struct {
	OK     bool        `json:"ok"`
	Result any         `json:"result,omitempty"`
	Error  string      `json:"error,omitempty"`
	Stats  ExecStats   `json:"stats"`
	Errors []CallError `json:"errors,omitempty"`
}

// marshalBounded serializes resp into valid JSON strictly within maxBytes.
// When the full JSON exceeds maxBytes, it structurally trims result (and errors
// if needed), marks stats.truncated=true, and preserves original byte/item counts.
func marshalBounded(resp ExecResponse, maxBytes int) ([]byte, error) {
	if maxBytes < MinOutputBytes {
		maxBytes = MinOutputBytes
	}
	if maxBytes > MaxOutputBytesCap {
		maxBytes = MaxOutputBytesCap
	}
	resp.Stats.MaxOutputBytes = maxBytes

	full, err := marshalWithSize(resp)
	if err != nil {
		return nil, err
	}
	if len(full) <= maxBytes {
		return full, nil
	}

	origBytes := len(full)
	counts := collectOriginalCounts(resp.Result)
	resp.Stats.Truncated = true
	resp.Stats.OriginalOutputBytes = origBytes
	if len(counts) > 0 {
		resp.Stats.OriginalCounts = counts
	}

	// Trim errors list if it alone is huge.
	if len(resp.Errors) > 8 {
		resp.Errors = resp.Errors[:8]
	}
	for i := range resp.Errors {
		resp.Errors[i].Error = truncateUTF8(resp.Errors[i].Error, 160)
	}

	// Try structural trimming of resp.Result.
	trimmed, ok := shrinkResultToFit(resp, maxBytes)
	if ok {
		return trimmed, nil
	}

	// Fallback: replace result with a compact summary guaranteed to fit.
	summary := map[string]any{
		"_truncated":     true,
		"original_type":  valueKind(resp.Result),
		"original_bytes": origBytes,
	}
	if len(counts) > 0 {
		summary["original_counts"] = counts
	}
	resp.Result = summary
	if b, err := marshalWithSize(resp); err == nil && len(b) <= maxBytes {
		return b, nil
	}

	// Extreme fallback for tiny budgets: drop optional metadata/errors so the
	// envelope remains valid JSON <= maxBytes.
	resp.Result = map[string]any{"_truncated": true}
	resp.Errors = nil
	resp.Stats.OriginalCounts = nil
	if len(resp.Error) > 120 {
		resp.Error = truncateUTF8(resp.Error, 120)
	}
	b, err := marshalWithSize(resp)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// marshalWithSize marshals resp and settles stats.output_bytes to the exact
// final UTF-8 byte length (fixed-point in <= 3 iterations).
func marshalWithSize(resp ExecResponse) ([]byte, error) {
	var b []byte
	var err error
	for range 4 {
		b, err = json.Marshal(resp)
		if err != nil {
			return nil, err
		}
		if resp.Stats.OutputBytes == len(b) {
			return b, nil
		}
		resp.Stats.OutputBytes = len(b)
	}
	return b, nil
}

func shrinkResultToFit(resp ExecResponse, maxBytes int) ([]byte, bool) {
	// Normalize resp.Result through JSON so we only work with nil, bool,
	// float64, string, []any, map[string]any.
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		return nil, false
	}
	var norm any
	if err := json.Unmarshal(raw, &norm); err != nil {
		return nil, false
	}

	switch v := norm.(type) {
	case string:
		// Binary search the longest UTF-8 rune prefix that fits.
		runes := []rune(v)
		lo, hi := 0, len(runes)
		var best []byte
		for lo <= hi {
			mid := (lo + hi) / 2
			candidate := resp
			candidate.Result = string(runes[:mid]) + "...(truncated)"
			b, err := marshalWithSize(candidate)
			if err == nil && len(b) <= maxBytes {
				best = b
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if len(best) > 0 {
			return best, true
		}
		return nil, false

	case []any:
		// First cap strings inside elements, then binary-search array prefix.
		capped := make([]any, len(v))
		for i, elem := range v {
			capped[i] = capStrings(elem, 240)
		}
		lo, hi := 0, len(capped)
		var best []byte
		for lo <= hi {
			mid := (lo + hi) / 2
			candidate := resp
			candidate.Result = capped[:mid]
			b, err := marshalWithSize(candidate)
			if err == nil && len(b) <= maxBytes {
				best = b
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if len(best) > 0 {
			return best, true
		}
		return nil, false

	case map[string]any:
		// Progressively tighten string lengths and slice lengths across keys.
		type budgetStep struct {
			maxStr   int
			maxSlice int
		}
		steps := []budgetStep{
			{maxStr: 512, maxSlice: 50},
			{maxStr: 256, maxSlice: 25},
			{maxStr: 160, maxSlice: 12},
			{maxStr: 100, maxSlice: 6},
			{maxStr: 64, maxSlice: 3},
			{maxStr: 40, maxSlice: 1},
			{maxStr: 24, maxSlice: 0},
		}
		for _, step := range steps {
			candidate := resp
			candidate.Result = trimValue(v, step.maxStr, step.maxSlice, 0)
			b, err := marshalWithSize(candidate)
			if err == nil && len(b) <= maxBytes {
				return b, true
			}
		}
		// If map has too many keys, keep sorted prefix of keys that fits.
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		lo, hi := 0, len(keys)
		var best []byte
		for lo <= hi {
			mid := (lo + hi) / 2
			sub := make(map[string]any, mid)
			for _, k := range keys[:mid] {
				sub[k] = trimValue(v[k], 64, 3, 1)
			}
			candidate := resp
			candidate.Result = sub
			b, err := marshalWithSize(candidate)
			if err == nil && len(b) <= maxBytes {
				best = b
				lo = mid + 1
			} else {
				hi = mid - 1
			}
		}
		if len(best) > 0 {
			return best, true
		}
		return nil, false
	default:
		return nil, false
	}
}

func trimValue(v any, maxStr, maxSlice, depth int) any {
	if depth > 4 {
		return "...(truncated)"
	}
	switch x := v.(type) {
	case string:
		return truncateUTF8(x, maxStr)
	case []any:
		limit := min(len(x), maxSlice)
		out := make([]any, limit)
		for i := range limit {
			out[i] = trimValue(x[i], maxStr, maxSlice, depth+1)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = trimValue(val, maxStr, maxSlice, depth+1)
		}
		return out
	default:
		return v
	}
}

func capStrings(v any, maxStr int) any {
	switch x := v.(type) {
	case string:
		return truncateUTF8(x, maxStr)
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			out[i] = capStrings(elem, maxStr)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = capStrings(val, maxStr)
		}
		return out
	default:
		return v
	}
}

func collectOriginalCounts(v any) map[string]int {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var norm any
	if err := json.Unmarshal(raw, &norm); err != nil {
		return nil
	}
	counts := map[string]int{}
	switch x := norm.(type) {
	case []any:
		counts["items"] = len(x)
	case string:
		counts["chars"] = utf8.RuneCountInString(x)
	case map[string]any:
		counts["keys"] = len(x)
		for k, val := range x {
			if s, ok := val.([]any); ok {
				counts[k] = len(s)
			}
		}
	}
	return counts
}

func valueKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func truncateUTF8(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}
