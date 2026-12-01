package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// byteSpan records the exact byte offset and length of one JSON value or JSONL record on disk.
type byteSpan struct {
	off    int64
	length int32
}

// fileOffsetIndex maps string keys to on-disk byte spans and auto-invalidates whenever the underlying
// file's size, mtime, or identity (inode/dev via os.SameFile on atomic rename) changes.
type fileOffsetIndex struct {
	fi      os.FileInfo
	size    int64
	modTime time.Time
	spans   map[string]byteSpan
}

func (idx *fileOffsetIndex) matches(fi os.FileInfo) bool {
	if idx == nil || fi == nil {
		return false
	}
	return fi.Size() == idx.size && fi.ModTime().Equal(idx.modTime) && os.SameFile(fi, idx.fi)
}

// ---- Lightweight JSON object byte-span scanner (for items-v3.json) ----

type byteOffsetReader struct {
	br  *bufio.Reader
	off int64
}

func (r *byteOffsetReader) readByte() (byte, error) {
	b, err := r.br.ReadByte()
	if err == nil {
		r.off++
	}
	return b, err
}

func (r *byteOffsetReader) unreadByte() error {
	if err := r.br.UnreadByte(); err != nil {
		return err
	}
	r.off--
	return nil
}

func (r *byteOffsetReader) skipWS() error {
	for {
		b, err := r.readByte()
		if err != nil {
			return err
		}
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			return r.unreadByte()
		}
	}
}

func (r *byteOffsetReader) readJSONString(scratch *[]byte) (string, error) {
	b, err := r.readByte()
	if err != nil {
		return "", err
	}
	if b != '"' {
		return "", fmt.Errorf("expected '\"', got %q", b)
	}
	buf := (*scratch)[:0]
	buf = append(buf, '"')
	escaped := false
	hasEscape := false
	for {
		c, err := r.readByte()
		if err != nil {
			return "", err
		}
		buf = append(buf, c)
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			hasEscape = true
			continue
		}
		if c == '"' {
			break
		}
	}
	*scratch = buf
	if !hasEscape {
		return string(buf[1 : len(buf)-1]), nil
	}
	var decoded string
	if err := json.Unmarshal(buf, &decoded); err != nil {
		return "", err
	}
	return decoded, nil
}

func (r *byteOffsetReader) skipJSONStringAfterQuote() error {
	escaped := false
	for {
		c, err := r.readByte()
		if err != nil {
			return err
		}
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			return nil
		}
	}
}

func (r *byteOffsetReader) skipJSONValue() error {
	b, err := r.readByte()
	if err != nil {
		return err
	}
	switch b {
	case '"':
		return r.skipJSONStringAfterQuote()
	case '{', '[':
		depth := 1
		inStr := false
		escaped := false
		for depth > 0 {
			c, err := r.readByte()
			if err != nil {
				return err
			}
			if inStr {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
			}
		}
		return nil
	default:
		for {
			c, err := r.readByte()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			switch c {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				return r.unreadByte()
			}
		}
	}
}

// scanJSONObjectSpans streams a top-level JSON object and records exact byte offsets/lengths of each
// member value without materializing values on the heap.
func scanJSONObjectSpans(r io.Reader) (map[string]byteSpan, error) {
	br := &byteOffsetReader{br: bufio.NewReaderSize(r, 64*1024)}
	if err := br.skipWS(); err != nil {
		if errors.Is(err, io.EOF) {
			return map[string]byteSpan{}, nil
		}
		return nil, err
	}
	first, err := br.readByte()
	if errors.Is(err, io.EOF) {
		return map[string]byteSpan{}, nil
	}
	if err != nil {
		return nil, err
	}
	if first == 'n' {
		// Top-level "null"
		if err := br.unreadByte(); err != nil {
			return nil, err
		}
		if err := br.skipJSONValue(); err != nil {
			return nil, err
		}
		return map[string]byteSpan{}, nil
	}
	if first != '{' {
		return nil, fmt.Errorf("items-v3.json: expected object, got %q", first)
	}

	spans := map[string]byteSpan{}
	scratch := make([]byte, 0, 128)
	expectCommaOrEnd := false
	for {
		if err := br.skipWS(); err != nil {
			return nil, err
		}
		b, err := br.readByte()
		if err != nil {
			return nil, err
		}
		if b == '}' {
			return spans, nil
		}
		if expectCommaOrEnd {
			if b != ',' {
				return nil, fmt.Errorf("items-v3.json: expected ',' or '}', got %q", b)
			}
			if err := br.skipWS(); err != nil {
				return nil, err
			}
		} else {
			if err := br.unreadByte(); err != nil {
				return nil, err
			}
		}
		key, err := br.readJSONString(&scratch)
		if err != nil {
			return nil, fmt.Errorf("items-v3.json key: %w", err)
		}
		if err := br.skipWS(); err != nil {
			return nil, err
		}
		colon, err := br.readByte()
		if err != nil {
			return nil, err
		}
		if colon != ':' {
			return nil, fmt.Errorf("items-v3.json: expected ':', got %q", colon)
		}
		if err := br.skipWS(); err != nil {
			return nil, err
		}
		valStart := br.off
		if err := br.skipJSONValue(); err != nil {
			return nil, fmt.Errorf("items-v3.json value %q: %w", key, err)
		}
		valEnd := br.off
		if valEnd < valStart || valEnd-valStart > math.MaxInt32 {
			return nil, fmt.Errorf("items-v3.json value %q exceeds indexable span", key)
		}
		spans[key] = byteSpan{off: valStart, length: int32(valEnd - valStart)}
		expectCommaOrEnd = true
	}
}

// lookupItemIndexed resolves one v3 Item from items-v3.json via an auto-validated byte-offset index and ReadAt.
func lookupItemIndexed(path string, mu *sync.RWMutex, idxPtr **fileOffsetIndex, id string) (*Item, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}

	mu.RLock()
	cur := *idxPtr
	if cur.matches(fi) {
		span, ok := cur.spans[id]
		mu.RUnlock()
		if !ok {
			return nil, false, nil
		}
		return readItemAtSpan(f, span)
	}
	mu.RUnlock()

	mu.Lock()
	if cur := *idxPtr; cur.matches(fi) {
		span, ok := cur.spans[id]
		mu.Unlock()
		if !ok {
			return nil, false, nil
		}
		return readItemAtSpan(f, span)
	}
	fi2, err := f.Stat()
	if err != nil {
		mu.Unlock()
		return nil, false, err
	}
	if cur := *idxPtr; cur.matches(fi2) {
		span, ok := cur.spans[id]
		mu.Unlock()
		if !ok {
			return nil, false, nil
		}
		return readItemAtSpan(f, span)
	}
	spans, err := scanJSONObjectSpans(f)
	if err != nil {
		mu.Unlock()
		return nil, false, err
	}
	fresh := &fileOffsetIndex{
		fi:      fi2,
		size:    fi2.Size(),
		modTime: fi2.ModTime(),
		spans:   spans,
	}
	*idxPtr = fresh
	span, ok := fresh.spans[id]
	mu.Unlock()
	if !ok {
		return nil, false, nil
	}
	return readItemAtSpan(f, span)
}

func readItemAtSpan(f *os.File, span byteSpan) (*Item, bool, error) {
	if span.length <= 0 {
		return nil, false, nil
	}
	buf := make([]byte, span.length)
	if _, err := io.ReadFull(io.NewSectionReader(f, span.off, int64(span.length)), buf); err != nil {
		return nil, false, err
	}
	trimmed := bytes.TrimSpace(buf)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	var it Item
	if err := json.Unmarshal(trimmed, &it); err != nil {
		return nil, false, err
	}
	return &it, true, nil
}

// ---- Quotes sidecar (quotes-v3.jsonl) with lightweight byte-offset index ----

// QuoteRecord is one JSONL record in quotes-v3.jsonl.
type QuoteRecord struct {
	K string `json:"k"`
	Q string `json:"q"`
}

// QuoteSidecar provides concurrency-safe, sub-millisecond ReadAt lookups and low-allocation appends
// for externalized entry.Evidence quotes stored in quotes-v3.jsonl without pinning quote texts on the heap.
type QuoteSidecar struct {
	path string
	mu   sync.RWMutex
	idx  *fileOffsetIndex
}

// NewQuoteSidecar creates a QuoteSidecar backed by path (quotes-v3.jsonl).
func NewQuoteSidecar(path string) *QuoteSidecar {
	return &QuoteSidecar{path: path}
}

// Path returns the underlying quotes-v3.jsonl file path.
func (qs *QuoteSidecar) Path() string {
	if qs == nil {
		return ""
	}
	return qs.path
}

// Invalidate drops the cached byte-offset index so the next Lookup or AppendBatch re-scans from disk.
func (qs *QuoteSidecar) Invalidate() {
	if qs == nil {
		return
	}
	qs.mu.Lock()
	qs.idx = nil
	qs.mu.Unlock()
}

// scanJSONLQuoteSpans streams a quotes-v3.jsonl file and builds a key -> byteSpan index in O(keys) memory.
func scanJSONLQuoteSpans(r io.Reader) (map[string]byteSpan, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	spans := map[string]byteSpan{}
	var off int64
	for {
		line, err := readRawLine(br)
		if len(line) > 0 {
			lineStart := off
			off += int64(len(line))
			// Trim leading/trailing ASCII whitespace while tracking exact start offset.
			start := 0
			end := len(line)
			for start < end && isASCIIWS(line[start]) {
				start++
			}
			for end > start && isASCIIWS(line[end-1]) {
				end--
			}
			trimmed := line[start:end]
			if len(trimmed) > 0 {
				if key, ok := extractQuoteRecordKey(trimmed); ok && key != "" && len(trimmed) <= math.MaxInt32 {
					spans[key] = byteSpan{off: lineStart + int64(start), length: int32(len(trimmed))}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return spans, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func readRawLine(br *bufio.Reader) ([]byte, error) {
	frag, err := br.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return frag, err
	}
	var full []byte
	full = append(full, frag...)
	for err == bufio.ErrBufferFull {
		frag, err = br.ReadSlice('\n')
		full = append(full, frag...)
	}
	return full, err
}

func isASCIIWS(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// extractQuoteRecordKey fast-parses `{"k":"<ascii-key>",...}` without full JSON decoding,
// falling back to json.Unmarshal when the line format differs.
func extractQuoteRecordKey(trimmed []byte) (string, bool) {
	const prefix = `{"k":"`
	if bytes.HasPrefix(trimmed, []byte(prefix)) && trimmed[len(trimmed)-1] == '}' {
		rest := trimmed[len(prefix):]
		for i := 0; i < len(rest); i++ {
			if rest[i] == '\\' {
				break
			}
			if rest[i] == '"' {
				return string(rest[:i]), true
			}
		}
	}
	var rec QuoteRecord
	if json.Unmarshal(trimmed, &rec) == nil && rec.K != "" {
		return rec.K, true
	}
	return "", false
}

// Lookup fetches the original quote text for ref using the cached byte-offset index and ReadAt.
func (qs *QuoteSidecar) Lookup(ref string) (string, bool, error) {
	if qs == nil || qs.path == "" || ref == "" {
		return "", false, nil
	}
	f, err := os.Open(qs.path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return "", false, err
	}

	qs.mu.RLock()
	if qs.idx.matches(fi) {
		span, ok := qs.idx.spans[ref]
		qs.mu.RUnlock()
		if !ok {
			return "", false, nil
		}
		return readQuoteAtSpan(f, span)
	}
	qs.mu.RUnlock()

	qs.mu.Lock()
	if qs.idx.matches(fi) {
		span, ok := qs.idx.spans[ref]
		qs.mu.Unlock()
		if !ok {
			return "", false, nil
		}
		return readQuoteAtSpan(f, span)
	}
	fi2, err := f.Stat()
	if err != nil {
		qs.mu.Unlock()
		return "", false, err
	}
	if qs.idx.matches(fi2) {
		span, ok := qs.idx.spans[ref]
		qs.mu.Unlock()
		if !ok {
			return "", false, nil
		}
		return readQuoteAtSpan(f, span)
	}
	spans, err := scanJSONLQuoteSpans(f)
	if err != nil {
		qs.mu.Unlock()
		return "", false, err
	}
	fresh := &fileOffsetIndex{
		fi:      fi2,
		size:    fi2.Size(),
		modTime: fi2.ModTime(),
		spans:   spans,
	}
	qs.idx = fresh
	span, ok := fresh.spans[ref]
	qs.mu.Unlock()
	if !ok {
		return "", false, nil
	}
	return readQuoteAtSpan(f, span)
}

func readQuoteAtSpan(f *os.File, span byteSpan) (string, bool, error) {
	if span.length <= 0 {
		return "", false, nil
	}
	buf := make([]byte, span.length)
	if _, err := io.ReadFull(io.NewSectionReader(f, span.off, int64(span.length)), buf); err != nil {
		return "", false, err
	}
	var rec QuoteRecord
	if err := json.Unmarshal(buf, &rec); err != nil {
		return "", false, err
	}
	return rec.Q, true, nil
}

// AppendBatch durably appends only quotes whose keys are not yet present in quotes-v3.jsonl,
// keeping extra heap allocations O(new quotes) and skipping disk writes completely when all keys already exist.
func (qs *QuoteSidecar) AppendBatch(quotes map[string]string) (int, error) {
	if qs == nil || qs.path == "" || len(quotes) == 0 {
		return 0, nil
	}
	qs.mu.Lock()
	defer qs.mu.Unlock()

	// Refresh index from disk if needed so already-persisted keys are never duplicated.
	if fi, err := os.Stat(qs.path); err == nil {
		if !qs.idx.matches(fi) {
			f, oerr := os.Open(qs.path)
			if oerr != nil {
				return 0, oerr
			}
			spans, serr := scanJSONLQuoteSpans(f)
			_ = f.Close()
			if serr != nil {
				return 0, serr
			}
			qs.idx = &fileOffsetIndex{
				fi:      fi,
				size:    fi.Size(),
				modTime: fi.ModTime(),
				spans:   spans,
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	} else {
		qs.idx = nil
	}

	var toAdd []string
	for k, q := range quotes {
		if k == "" || q == "" {
			continue
		}
		if qs.idx != nil {
			if _, exists := qs.idx.spans[k]; exists {
				continue
			}
		}
		toAdd = append(toAdd, k)
	}
	if len(toAdd) == 0 {
		return 0, nil
	}
	sort.Strings(toAdd)

	dir := filepath.Dir(qs.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(qs.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	fiBefore, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return 0, err
	}
	curOff := fiBefore.Size()
	bw := bufio.NewWriterSize(f, 64*1024)
	var lineBuf bytes.Buffer
	lineBuf.Grow(512)
	enc := json.NewEncoder(&lineBuf)
	enc.SetEscapeHTML(false)

	type addedSpan struct {
		k    string
		span byteSpan
	}
	addedSpans := make([]addedSpan, 0, len(toAdd))
	for _, k := range toAdd {
		lineBuf.Reset()
		rec := QuoteRecord{K: k, Q: quotes[k]}
		if err := enc.Encode(&rec); err != nil {
			_ = f.Close()
			return 0, err
		}
		b := lineBuf.Bytes()
		if _, err := bw.Write(b); err != nil {
			_ = f.Close()
			return 0, err
		}
		// Record exact trimmed span (excluding trailing '\n').
		trimmedLen := len(b)
		if trimmedLen > 0 && b[trimmedLen-1] == '\n' {
			trimmedLen--
		}
		if trimmedLen > 0 && trimmedLen <= math.MaxInt32 {
			addedSpans = append(addedSpans, addedSpan{
				k:    k,
				span: byteSpan{off: curOff, length: int32(trimmedLen)},
			})
		}
		curOff += int64(len(b))
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return 0, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return 0, err
	}
	fiAfter, statErr := f.Stat()
	if err := f.Close(); err != nil {
		return 0, err
	}

	if statErr == nil && qs.idx != nil && os.SameFile(fiAfter, qs.idx.fi) {
		for _, as := range addedSpans {
			qs.idx.spans[as.k] = as.span
		}
		qs.idx.fi = fiAfter
		qs.idx.size = fiAfter.Size()
		qs.idx.modTime = fiAfter.ModTime()
	} else {
		// Newly created or replaced file: let next Lookup lazily index cleanly.
		qs.idx = nil
	}
	return len(toAdd), nil
}
