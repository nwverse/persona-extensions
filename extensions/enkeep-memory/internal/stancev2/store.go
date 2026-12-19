package stancev2

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
)

const maxEventLineBytes = 1 << 20 // 1 MiB safety bound per JSONL line

// maxEventsFileBytes is overridable in package tests to exercise rolling archive compression.
var maxEventsFileBytes int64 = DefaultMaxEventsFileBytes

// processLocks serializes goroutines inside one process alongside OS flock.
var processLocks sync.Map // canonical lock path -> *sync.Mutex

func lockMutexFor(path string) *sync.Mutex {
	v, _ := processLocks.LoadOrStore(path, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// StoreDir returns <dataDir>/stance-shadow-v2.
func StoreDir(dataDir string) string {
	d := strings.TrimSpace(dataDir)
	if d == "" {
		return ""
	}
	return filepath.Join(d, SubDir)
}

// LockPath returns <dataDir>/stance-shadow-v2/stance-v2.lock.
func LockPath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), LockFile)
}

// EventsPath returns <dataDir>/stance-shadow-v2/events.jsonl.
func EventsPath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), EventsFile)
}

// PositionsPath returns <dataDir>/stance-shadow-v2/positions.json.
func PositionsPath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), PositionsFile)
}

// ProcessedRefsPath returns <dataDir>/stance-shadow-v2/processed-refs.json.
func ProcessedRefsPath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), ProcessedRefsFile)
}

// MetricsDailyPath returns <dataDir>/stance-shadow-v2/metrics-daily.jsonl.
func MetricsDailyPath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), MetricsDailyFile)
}

// ArchivePath returns <dataDir>/stance-shadow-v2/archive.
func ArchivePath(dataDir string) string {
	return filepath.Join(StoreDir(dataDir), ArchiveDir)
}

// AcquireFileLock acquires both an in-process mutex and an OS-level exclusive
// advisory lock (flock LOCK_EX) on <dataDir>/stance-shadow-v2/stance-v2.lock.
// Callers MUST invoke the returned release function and NEVER hold this lock
// across model calls or nested with Store.mu / stances-state.lock.
func AcquireFileLock(dataDir string) (func(), error) {
	sub := StoreDir(dataDir)
	if sub == "" {
		return nil, errors.New("stancev2 lock dir is empty")
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, fmt.Errorf("mkdir %s for stancev2 lock: %w", sub, err)
	}
	lp := filepath.Join(sub, LockFile)
	if abs, err := filepath.Abs(lp); err == nil {
		lp = abs
	}
	mu := lockMutexFor(lp)
	mu.Lock()

	f, err := os.OpenFile(lp, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		mu.Unlock()
		return nil, fmt.Errorf("open %s: %w", LockFile, err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			break
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		_ = f.Close()
		mu.Unlock()
		return nil, fmt.Errorf("flock %s: %w", LockFile, err)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			_ = f.Close()
			mu.Unlock()
		})
	}, nil
}

// cleanupOrphanTmpFilesLocked removes leftover hidden temporary files left by
// a prior crash mid-atomic-write inside stance-shadow-v2/ and archive/.
// Caller MUST hold stance-v2.lock so no active writer is racing.
func cleanupOrphanTmpFilesLocked(dataDir string) {
	for _, dir := range []string{StoreDir(dataDir), ArchivePath(dataDir)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if strings.HasPrefix(name, ".") && strings.HasSuffix(name, ".tmp") {
				_ = os.Remove(filepath.Join(dir, name))
			}
		}
	}
}

// LoadEventsAndRepair reads all archived events and active events.jsonl,
// automatically truncating any torn trailing line in events.jsonl and
// quarantining any mid-file corrupt lines to events.corrupt-*.jsonl (0600)
// so neither daily runs nor ForgetSources are ever permanently bricked.
func LoadEventsAndRepair(dataDir string) ([]StanceEvent, bool, error) {
	var all []StanceEvent
	seenID := make(map[string]bool)

	archEvents, err := loadArchiveEvents(dataDir)
	if err != nil {
		return nil, false, err
	}
	for _, ev := range archEvents {
		id := ev.EventID
		if id == "" {
			id = DeterministicEventID(ev)
			ev.EventID = id
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true
		all = append(all, ev)
	}

	active, repaired, err := loadActiveEventsFile(EventsPath(dataDir), true)
	if err != nil {
		return nil, repaired, err
	}
	for _, ev := range active {
		id := ev.EventID
		if id == "" {
			id = DeterministicEventID(ev)
			ev.EventID = id
		}
		if seenID[id] {
			continue
		}
		seenID[id] = true
		all = append(all, ev)
	}
	return all, repaired, nil
}

// LoadEventsReadOnly reads archived and active events without mutating disk.
func LoadEventsReadOnly(dataDir string) ([]StanceEvent, bool, error) {
	var all []StanceEvent
	seenID := make(map[string]bool)

	archEvents, err := loadArchiveEvents(dataDir)
	if err != nil {
		return nil, false, err
	}
	for _, ev := range archEvents {
		id := ev.EventID
		if id == "" {
			id = DeterministicEventID(ev)
			ev.EventID = id
		}
		if !seenID[id] {
			seenID[id] = true
			all = append(all, ev)
		}
	}

	active, torn, err := loadActiveEventsFile(EventsPath(dataDir), false)
	if err != nil {
		return nil, torn, err
	}
	for _, ev := range active {
		id := ev.EventID
		if id == "" {
			id = DeterministicEventID(ev)
			ev.EventID = id
		}
		if !seenID[id] {
			seenID[id] = true
			all = append(all, ev)
		}
	}
	return all, torn, nil
}

// loadActiveEventsFile scans events.jsonl.
//   - Trailing incomplete/unparseable line (even followed by blank lines): repaired
//     by truncating cleanly to the exact byte offset of the last valid record.
//   - Mid-file corrupt line (followed by valid records): when repair=true, bad
//     lines are quarantined to events.corrupt-<ts>.jsonl (0600) and events.jsonl
//     is atomically rewritten with the valid records so ForgetSources and daily
//     passes never brick permanently.
func loadActiveEventsFile(path string, repair bool) ([]StanceEvent, bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}

	br := bufio.NewReaderSize(f, 64*1024)
	var (
		events        []StanceEvent
		validEnd      int64
		offset        int64
		needsTrunc    bool
		corruptMid    [][]byte
		pendingBadRaw []byte
	)
	for {
		line, rerr := readRawLineBounded(br, maxEventLineBytes)
		lineLen := int64(len(line))
		hasNL := len(line) > 0 && line[len(line)-1] == '\n'
		trimmed := bytes.TrimSpace(line)

		if len(trimmed) == 0 {
			offset += lineLen
			if len(pendingBadRaw) == 0 && len(corruptMid) == 0 {
				if hasNL {
					validEnd = offset
				} else if lineLen > 0 {
					needsTrunc = true
				}
			}
		} else {
			if len(pendingBadRaw) > 0 {
				// A valid or subsequent non-empty line follows a bad line -> mid-file corruption.
				corruptMid = append(corruptMid, pendingBadRaw)
				pendingBadRaw = nil
			}
			var ev StanceEvent
			if uerr := json.Unmarshal(trimmed, &ev); uerr != nil {
				offset += lineLen
				if errors.Is(rerr, io.EOF) {
					// Unparseable final line at EOF -> torn tail.
					needsTrunc = true
					break
				}
				pendingBadRaw = bytes.Clone(trimmed)
			} else if !hasNL && errors.Is(rerr, io.EOF) {
				// Complete-looking JSON without trailing newline at EOF -> incomplete append.
				offset += lineLen
				needsTrunc = true
				break
			} else {
				events = append(events, ev)
				offset += lineLen
				if len(corruptMid) == 0 {
					validEnd = offset
				}
			}
		}

		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = f.Close()
			return nil, false, rerr
		}
	}
	if cerr := f.Close(); cerr != nil {
		return nil, false, cerr
	}
	if len(pendingBadRaw) > 0 {
		// Unparseable line was indeed the last non-empty line before EOF -> torn tail.
		needsTrunc = true
	}

	if len(corruptMid) > 0 {
		if !repair {
			return events, true, nil
		}
		subDir := filepath.Dir(path)
		if qerr := writeQuarantineLines(subDir, corruptMid); qerr != nil {
			return nil, false, fmt.Errorf("stancev2 quarantine corrupt lines: %w", qerr)
		}
		if werr := writeEventsJSONLAtomic(subDir, events); werr != nil {
			return nil, false, fmt.Errorf("stancev2 rewrite after quarantine: %w", werr)
		}
		return events, true, nil
	}

	if needsTrunc && repair {
		if err := os.Truncate(path, validEnd); err != nil {
			return nil, false, fmt.Errorf("stancev2 repair truncate %s: %w", EventsFile, err)
		}
		_ = os.Chmod(path, 0o600)
	}
	return events, needsTrunc, nil
}

func writeQuarantineLines(subDir string, lines [][]byte) error {
	if len(lines) == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, ln := range lines {
		buf.Write(ln)
		buf.WriteByte('\n')
	}
	name := fmt.Sprintf("events.corrupt-%d.jsonl", time.Now().UTC().UnixNano())
	return writeBytesAtomic(subDir, name, buf.Bytes())
}

func readRawLineBounded(br *bufio.Reader, maxBytes int) ([]byte, error) {
	var out []byte
	for {
		frag, err := br.ReadSlice('\n')
		out = append(out, frag...)
		if len(out) > maxBytes && errors.Is(err, bufio.ErrBufferFull) {
			return out, fmt.Errorf("stancev2 jsonl line exceeds %d bytes", maxBytes)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return out, err
	}
}

func listArchiveFiles(dataDir string) ([]string, error) {
	archDir := ArchivePath(dataDir)
	entries, err := os.ReadDir(archDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var files []string
	for _, de := range entries {
		if !de.IsDir() && strings.HasPrefix(de.Name(), "events-") && strings.HasSuffix(de.Name(), ".jsonl.gz") {
			files = append(files, filepath.Join(archDir, de.Name()))
		}
	}
	sort.Strings(files)
	return files, nil
}

func loadArchiveEvents(dataDir string) ([]StanceEvent, error) {
	files, err := listArchiveFiles(dataDir)
	if err != nil {
		return nil, err
	}
	var out []StanceEvent
	for _, fp := range files {
		evs, rerr := readGzipEventsFile(fp)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, evs...)
	}
	return out, nil
}

func readGzipEventsFile(path string) ([]StanceEvent, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("open gzip %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = gz.Close() }()

	br := bufio.NewReaderSize(gz, 64*1024)
	var out []StanceEvent
	for {
		line, rerr := readRawLineBounded(br, maxEventLineBytes)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var ev StanceEvent
			if uerr := json.Unmarshal(trimmed, &ev); uerr != nil {
				return nil, fmt.Errorf("decode %s: %w", filepath.Base(path), uerr)
			}
			out = append(out, ev)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	return out, nil
}

// buildSeenIndexesFromSnapshot constructs O(1) dedup maps from the bounded
// metadata stored in positions.json (zero full-history or archive reads).
func buildSeenIndexesFromSnapshot(snap *PositionsSnapshot) (seenID, seenIdem map[string]bool) {
	seenID = make(map[string]bool, len(snap.RecentEventIDs)+len(snap.Positions)*2)
	seenIdem = make(map[string]bool, len(snap.RecentIdempotency))
	for _, id := range snap.RecentEventIDs {
		if id != "" {
			seenID[id] = true
		}
	}
	for _, p := range snap.Positions {
		if p == nil {
			continue
		}
		for _, id := range p.EventIDs {
			if id != "" {
				seenID[id] = true
			}
		}
	}
	for _, k := range snap.RecentIdempotency {
		if k != "" {
			seenIdem[k] = true
		}
	}
	return seenID, seenIdem
}

func appendBoundedWindow(slice []string, item string, limit int) []string {
	if item == "" {
		return slice
	}
	slice = append(slice, item)
	if limit > 0 && len(slice) > limit {
		slice = slice[len(slice)-limit:]
	}
	return slice
}

// AppendAndFoldIncrementalLocked performs an O(len(incoming)) append and
// incremental fold under stance-v2.lock without ever re-reading full history or
// decompressing archive/*.jsonl.gz.
//
// When positions.json does not yet exist while events.jsonl already has records
// (first bootstrap or recovery after manual deletion of positions.json), it runs
// one full repair+fold bootstrap and persists LastSeq + RecentEventIDs so all
// subsequent commits stay O(1) in history size.
func AppendAndFoldIncrementalLocked(
	ctx context.Context,
	dataDir string,
	incoming []StanceEvent,
	asOf time.Time,
) ([]StanceEvent, *PositionsSnapshot, FoldStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, nil, FoldStats{}, ctx.Err()
	}
	sub := StoreDir(dataDir)
	if sub == "" {
		return nil, nil, FoldStats{}, errors.New("stancev2 data dir is empty")
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, nil, FoldStats{}, err
	}
	cleanupOrphanTmpFilesLocked(dataDir)

	snap, snapExists, err := loadPositionsWithExistence(dataDir)
	if err != nil {
		return nil, nil, FoldStats{}, err
	}

	// Bootstrap positions.json once if missing while events exist on disk.
	if !snapExists {
		if _, stErr := os.Stat(EventsPath(dataDir)); stErr == nil {
			bootSnap, _, berr := FoldAndSavePositionsLocked(dataDir, asOf)
			if berr != nil {
				return nil, nil, FoldStats{}, berr
			}
			snap = bootSnap
		}
	}

	now := asOf.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}

	// Cross-month rotation check before appending new month's events.
	curMonth := now.Format("2006-01")
	if snap.ActiveMonth != "" && snap.ActiveMonth != curMonth {
		_ = rotateActiveEventsLocked(dataDir, snap.ActiveMonth, now)
	}

	seenID, seenIdem := buildSeenIndexesFromSnapshot(snap)
	maxSeq := snap.LastSeq

	var toAppend []StanceEvent
	for _, raw := range incoming {
		ev := raw.Clone()
		if ev.EventID == "" {
			ev.EventID = DeterministicEventID(ev)
		}
		if seenID[ev.EventID] {
			continue
		}
		if ev.IdempotencyKey != "" && seenIdem[ev.IdempotencyKey] {
			continue
		}
		maxSeq++
		ev.Seq = maxSeq
		seenID[ev.EventID] = true
		if ev.IdempotencyKey != "" {
			seenIdem[ev.IdempotencyKey] = true
		}
		toAppend = append(toAppend, ev)
	}
	if len(toAppend) == 0 {
		return nil, snap, FoldStats{}, nil
	}

	if ctx != nil && ctx.Err() != nil {
		return nil, snap, FoldStats{}, ctx.Err()
	}

	// Append only the new events (single O_APPEND write + fsync).
	path := EventsPath(dataDir)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, snap, FoldStats{}, fmt.Errorf("open %s: %w", EventsFile, err)
	}
	var buf bytes.Buffer
	for _, ev := range toAppend {
		b, merr := json.Marshal(ev)
		if merr != nil {
			_ = f.Close()
			return nil, snap, FoldStats{}, fmt.Errorf("marshal stancev2 event: %w", merr)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return nil, snap, FoldStats{}, fmt.Errorf("append %s: %w", EventsFile, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, snap, FoldStats{}, fmt.Errorf("sync %s: %w", EventsFile, err)
	}
	if err := f.Close(); err != nil {
		return nil, snap, FoldStats{}, err
	}

	// Incrementally fold ONLY the newly appended events onto the in-memory snapshot.
	stats := FoldEventsIncremental(snap.Positions, toAppend, now)
	snap.LastSeq = maxSeq
	snap.UpdatedAt = now.Format(time.RFC3339)
	snap.ActiveMonth = curMonth
	for _, ev := range toAppend {
		snap.RecentEventIDs = appendBoundedWindow(snap.RecentEventIDs, ev.EventID, DefaultMaxRecentSeenIDs)
		if ev.IdempotencyKey != "" {
			snap.RecentIdempotency = appendBoundedWindow(snap.RecentIdempotency, ev.IdempotencyKey, DefaultMaxRecentSeenIDs)
		}
	}
	snap.Summary = SummarizePositions(snap.Positions)
	if err := writeJSONAtomic(sub, PositionsFile, snap); err != nil {
		return toAppend, snap, stats, err
	}

	// Size-based streaming gzip rotation after durable positions commit.
	_ = maybeRotateEventsBySizeLocked(dataDir, now)
	return toAppend, snap, stats, nil
}

// AppendEventsLocked appends events to events.jsonl while the caller holds
// stance-v2.lock, using positions.json's LastSeq + RecentEventIDs index (when
// available) to avoid re-reading full archive history.
func AppendEventsLocked(dataDir string, incoming []StanceEvent) ([]StanceEvent, error) {
	if len(incoming) == 0 {
		return nil, nil
	}
	sub := StoreDir(dataDir)
	if sub == "" {
		return nil, errors.New("stancev2 data dir is empty")
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return nil, err
	}

	snap, snapExists, err := loadPositionsWithExistence(dataDir)
	if err != nil {
		return nil, err
	}
	var seenID, seenIdem map[string]bool
	var maxSeq uint64
	if snapExists && snap.LastSeq > 0 {
		seenID, seenIdem = buildSeenIndexesFromSnapshot(snap)
		maxSeq = snap.LastSeq
	} else {
		existing, _, lerr := LoadEventsAndRepair(dataDir)
		if lerr != nil {
			return nil, lerr
		}
		seenID = make(map[string]bool, len(existing))
		seenIdem = make(map[string]bool, len(existing))
		for _, ev := range existing {
			if ev.EventID != "" {
				seenID[ev.EventID] = true
			}
			if ev.IdempotencyKey != "" {
				seenIdem[ev.IdempotencyKey] = true
			}
			if ev.Seq > maxSeq {
				maxSeq = ev.Seq
			}
		}
	}

	var toAppend []StanceEvent
	for _, raw := range incoming {
		ev := raw.Clone()
		if ev.EventID == "" {
			ev.EventID = DeterministicEventID(ev)
		}
		if seenID[ev.EventID] {
			continue
		}
		if ev.IdempotencyKey != "" && seenIdem[ev.IdempotencyKey] {
			continue
		}
		maxSeq++
		ev.Seq = maxSeq
		seenID[ev.EventID] = true
		if ev.IdempotencyKey != "" {
			seenIdem[ev.IdempotencyKey] = true
		}
		toAppend = append(toAppend, ev)
	}
	if len(toAppend) == 0 {
		return nil, nil
	}

	path := EventsPath(dataDir)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", EventsFile, err)
	}
	var buf bytes.Buffer
	for _, ev := range toAppend {
		b, merr := json.Marshal(ev)
		if merr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("marshal stancev2 event: %w", merr)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("append %s: %w", EventsFile, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("sync %s: %w", EventsFile, err)
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	// Keep positions.json dedup metadata in sync if positions.json already existed.
	if snapExists {
		snap.LastSeq = maxSeq
		for _, ev := range toAppend {
			snap.RecentEventIDs = appendBoundedWindow(snap.RecentEventIDs, ev.EventID, DefaultMaxRecentSeenIDs)
			if ev.IdempotencyKey != "" {
				snap.RecentIdempotency = appendBoundedWindow(snap.RecentIdempotency, ev.IdempotencyKey, DefaultMaxRecentSeenIDs)
			}
		}
		_ = writeJSONAtomic(sub, PositionsFile, snap)
	}

	_ = maybeRotateEventsBySizeLocked(dataDir, time.Now().UTC())
	return toAppend, nil
}

func maybeRotateEventsBySizeLocked(dataDir string, now time.Time) error {
	path := EventsPath(dataDir)
	fi, err := os.Stat(path)
	if err != nil || fi.Size() < maxEventsFileBytes {
		return nil
	}
	return rotateActiveEventsLocked(dataDir, now.UTC().Format("2006-01"), now)
}

func rotateActiveEventsLocked(dataDir, monthLabel string, now time.Time) error {
	path := EventsPath(dataDir)
	fi, err := os.Stat(path)
	if err != nil || fi.Size() == 0 {
		return nil
	}
	archDir := ArchivePath(dataDir)
	if err := os.MkdirAll(archDir, 0o700); err != nil {
		return err
	}
	if strings.TrimSpace(monthLabel) == "" {
		monthLabel = now.UTC().Format("2006-01")
	}
	target := filepath.Join(archDir, fmt.Sprintf("events-%s-%d.jsonl.gz", monthLabel, now.UTC().UnixNano()))

	src, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()

	tmp, err := os.CreateTemp(archDir, ".events-arch-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	gz := gzip.NewWriter(tmp)
	if _, err := io.Copy(gz, src); err != nil {
		_ = gz.Close()
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := gz.Close(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpPath, target); err != nil {
		cleanup()
		return err
	}
	syncDir(archDir)
	if err := os.Truncate(path, 0); err != nil {
		return err
	}
	syncDir(StoreDir(dataDir))
	return nil
}

// FoldAndSavePositionsLocked deterministically folds all events into positions.json
// and writes the snapshot atomically (0600). Used on startup repair, ForgetSources,
// or explicit full rebuilds (NOT on every unit commit). Caller must hold stance-v2.lock.
func FoldAndSavePositionsLocked(dataDir string, asOf time.Time) (*PositionsSnapshot, FoldStats, error) {
	events, _, err := LoadEventsAndRepair(dataDir)
	if err != nil {
		return nil, FoldStats{}, err
	}
	return foldSliceAndSavePositionsLocked(dataDir, events, asOf)
}

func foldSliceAndSavePositionsLocked(dataDir string, events []StanceEvent, asOf time.Time) (*PositionsSnapshot, FoldStats, error) {
	var lastSeq uint64
	recentIDs := make([]string, 0, min(len(events), DefaultMaxRecentSeenIDs))
	recentIdem := make([]string, 0, min(len(events), DefaultMaxRecentSeenIDs))
	for _, ev := range events {
		if ev.Seq > lastSeq {
			lastSeq = ev.Seq
		}
		recentIDs = appendBoundedWindow(recentIDs, ev.EventID, DefaultMaxRecentSeenIDs)
		if ev.IdempotencyKey != "" {
			recentIdem = appendBoundedWindow(recentIdem, ev.IdempotencyKey, DefaultMaxRecentSeenIDs)
		}
	}
	positions, stats := FoldEvents(events, asOf)
	now := asOf.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	snap := &PositionsSnapshot{
		Version:           StateVersion,
		UpdatedAt:         now.Format(time.RFC3339),
		LastSeq:           lastSeq,
		ActiveMonth:       now.Format("2006-01"),
		RecentEventIDs:    recentIDs,
		RecentIdempotency: recentIdem,
		Positions:         positions,
		Summary:           SummarizePositions(positions),
	}
	if err := writeJSONAtomic(StoreDir(dataDir), PositionsFile, snap); err != nil {
		return nil, stats, err
	}
	return snap, stats, nil
}

// LoadPositions reads positions.json read-only without acquiring the file lock.
func LoadPositions(dataDir string) (*PositionsSnapshot, error) {
	snap, _, err := loadPositionsWithExistence(dataDir)
	return snap, err
}

func loadPositionsWithExistence(dataDir string) (*PositionsSnapshot, bool, error) {
	empty := &PositionsSnapshot{
		Version:   StateVersion,
		Positions: make(map[string]*Position),
	}
	if strings.TrimSpace(dataDir) == "" {
		return empty, false, nil
	}
	raw, err := os.ReadFile(PositionsPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return empty, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var snap PositionsSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return nil, false, fmt.Errorf("decode %s: %w", PositionsFile, err)
	}
	if snap.Positions == nil {
		snap.Positions = make(map[string]*Position)
	}
	if snap.Version == 0 {
		snap.Version = StateVersion
	}
	return &snap, true, nil
}

// LoadProcessedRefs reads processed-refs.json read-only.
func LoadProcessedRefs(dataDir string) (*ProcessedRefsState, error) {
	empty := &ProcessedRefsState{
		Version: StateVersion,
		Refs:    make(map[string]string),
	}
	if strings.TrimSpace(dataDir) == "" {
		return empty, nil
	}
	raw, err := os.ReadFile(ProcessedRefsPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil {
		return nil, err
	}
	var st ProcessedRefsState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("decode %s: %w", ProcessedRefsFile, err)
	}
	if st.Refs == nil {
		st.Refs = make(map[string]string)
	}
	if st.Version == 0 {
		st.Version = StateVersion
	}
	return &st, nil
}

// SaveProcessedRefsLocked atomically writes processed-refs.json (0600).
func SaveProcessedRefsLocked(dataDir string, st *ProcessedRefsState) error {
	if st == nil {
		st = &ProcessedRefsState{Version: StateVersion, Refs: make(map[string]string)}
	}
	if st.Version == 0 {
		st.Version = StateVersion
	}
	if st.Refs == nil {
		st.Refs = make(map[string]string)
	}
	if st.UpdatedAt == "" {
		st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return writeJSONAtomic(StoreDir(dataDir), ProcessedRefsFile, st)
}

// AppendDailyMetricLocked appends one content-free DailyMetric line
// to metrics-daily.jsonl (0600).
func AppendDailyMetricLocked(dataDir string, m DailyMetric) error {
	sub := StoreDir(dataDir)
	if sub == "" {
		return errors.New("stancev2 data dir is empty")
	}
	if err := os.MkdirAll(sub, 0o700); err != nil {
		return err
	}
	if m.RecordedAt == "" {
		m.RecordedAt = time.Now().UTC().Format(time.RFC3339)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	f, err := os.OpenFile(MetricsDailyPath(dataDir), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// ForgetSources removes all events, processed-ref fingerprints, and any residual
// position references matching match(ref) from <dataDir>/stance-shadow-v2/.
//
// Crash-safety & bounded-memory guarantees:
//   - Scans positions.SourceRefs as well as events/processed-refs so crash-left
//     positions residues are self-healed even when events were already pruned.
//   - Zero-hit guarantee: when no directory exists or zero refs match across
//     events, archives, processed-refs, and positions, performs ZERO disk writes.
//   - Cleans up any stale orphan .*.tmp files under lock before writing.
//   - Streams archive files one by one (never retaining multiple archives in RAM),
//     writing the clean positions.json FIRST before mutating events/archives so
//     readers never observe forgotten propositions after a mid-forget crash.
func ForgetSources(dataDir string, match func(ref string) bool) (int, error) {
	if strings.TrimSpace(dataDir) == "" || match == nil {
		return 0, nil
	}
	sub := StoreDir(dataDir)
	if _, err := os.Stat(sub); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}

	release, err := AcquireFileLock(dataDir)
	if err != nil {
		return 0, err
	}
	defer release()

	// 1. Inspect processed-refs.json (read-only).
	proc, err := LoadProcessedRefs(dataDir)
	if err != nil {
		return 0, err
	}
	var removedRefs []string
	for ref := range proc.Refs {
		if match(ref) {
			removedRefs = append(removedRefs, ref)
		}
	}

	// 2. Inspect existing positions.json for any crash-residual SourceRefs (read-only).
	existingPos, posExists, err := loadPositionsWithExistence(dataDir)
	if err != nil {
		return 0, err
	}
	posHits := 0
	if posExists {
		for _, p := range existingPos.Positions {
			if p == nil {
				continue
			}
			for _, ref := range p.SourceRefs {
				if match(ref) {
					posHits++
					break
				}
			}
		}
	}

	// 3. Inspect active events.jsonl (read-only first).
	activeEvents, _, err := loadActiveEventsFile(EventsPath(dataDir), false)
	if err != nil {
		return 0, err
	}
	removedActive := 0
	for _, ev := range activeEvents {
		if match(ev.Ref) {
			removedActive++
		}
	}

	// 4. Stream-scan archive files one by one to check hits without holding all
	//    archive contents in memory simultaneously.
	archFiles, err := listArchiveFiles(dataDir)
	if err != nil {
		return 0, err
	}
	var hitArchives []string
	removedArch := 0
	for _, fp := range archFiles {
		rem, serr := countArchiveMatches(fp, match)
		if serr != nil {
			return 0, serr
		}
		if rem > 0 {
			removedArch += rem
			hitArchives = append(hitArchives, fp)
		}
	}

	totalRemoved := removedActive + removedArch + len(removedRefs)
	if totalRemoved == 0 && posHits == 0 {
		// Strictly zero disk writes on zero hits (preserves all file mtimes).
		return 0, nil
	}

	// Clean up any stale crash-orphan temp files before writing.
	cleanupOrphanTmpFilesLocked(dataDir)

	// Repair any mid-file corruption in active events.jsonl before rewriting.
	if removedActive > 0 || posHits > 0 {
		activeEvents, _, err = loadActiveEventsFile(EventsPath(dataDir), true)
		if err != nil {
			return 0, err
		}
	}

	// 5. Stream-fold surviving events across archives + active into a fresh
	//    PositionsSnapshot in memory, and write positions.json FIRST so
	//    even a crash before event/archive rewrites leaves zero forgotten
	//    propositions in positions.json.
	now := time.Now().UTC()
	positions := make(map[string]*Position)
	var lastSeq uint64
	recentIDs := make([]string, 0, DefaultMaxRecentSeenIDs)
	recentIdem := make([]string, 0, DefaultMaxRecentSeenIDs)
	seenFoldID := make(map[string]bool)

	feedEvent := func(ev StanceEvent) {
		if match(ev.Ref) {
			return
		}
		id := ev.EventID
		if id == "" {
			id = DeterministicEventID(ev)
			ev.EventID = id
		}
		if seenFoldID[id] {
			return
		}
		seenFoldID[id] = true
		if ev.Seq > lastSeq {
			lastSeq = ev.Seq
		}
		recentIDs = appendBoundedWindow(recentIDs, id, DefaultMaxRecentSeenIDs)
		if ev.IdempotencyKey != "" {
			recentIdem = appendBoundedWindow(recentIdem, ev.IdempotencyKey, DefaultMaxRecentSeenIDs)
		}
		FoldEventsIncremental(positions, []StanceEvent{ev}, time.Time{})
	}

	for _, fp := range archFiles {
		if err := streamGzipEvents(fp, feedEvent); err != nil {
			return 0, err
		}
	}
	var keptActive []StanceEvent
	for _, ev := range activeEvents {
		if match(ev.Ref) {
			continue
		}
		keptActive = append(keptActive, ev)
		feedEvent(ev)
	}
	var decayStats FoldStats
	applyDecayPass(positions, now, &decayStats)

	if removedActive > 0 || removedArch > 0 || posHits > 0 {
		newSnap := &PositionsSnapshot{
			Version:           StateVersion,
			UpdatedAt:         now.Format(time.RFC3339),
			LastSeq:           lastSeq,
			ActiveMonth:       now.Format("2006-01"),
			RecentEventIDs:    recentIDs,
			RecentIdempotency: recentIdem,
			Positions:         positions,
			Summary:           SummarizePositions(positions),
		}
		if err := writeJSONAtomic(sub, PositionsFile, newSnap); err != nil {
			return 0, err
		}
	}

	// 6. Stream-rewrite each affected archive file one at a time (bounded memory).
	for _, fp := range hitArchives {
		if err := rewriteGzipArchiveStreaming(fp, match); err != nil {
			return 0, err
		}
	}
	if len(hitArchives) > 0 {
		syncDir(ArchivePath(dataDir))
	}

	// 7. Atomically rewrite active events.jsonl when changed.
	if removedActive > 0 {
		if err := writeEventsJSONLAtomic(sub, keptActive); err != nil {
			return 0, err
		}
	}

	// 8. Atomically rewrite processed-refs.json when changed.
	if len(removedRefs) > 0 {
		for _, ref := range removedRefs {
			delete(proc.Refs, ref)
		}
		proc.UpdatedAt = now.Format(time.RFC3339)
		if err := SaveProcessedRefsLocked(dataDir, proc); err != nil {
			return 0, err
		}
	}

	if totalRemoved == 0 && posHits > 0 {
		return posHits, nil
	}
	return totalRemoved, nil
}

func countArchiveMatches(path string, match func(ref string) bool) (int, error) {
	n := 0
	err := streamGzipEvents(path, func(ev StanceEvent) {
		if match(ev.Ref) {
			n++
		}
	})
	return n, err
}

func streamGzipEvents(path string, fn func(StanceEvent)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("open gzip %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = gz.Close() }()

	br := bufio.NewReaderSize(gz, 64*1024)
	for {
		line, rerr := readRawLineBounded(br, maxEventLineBytes)
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			var ev StanceEvent
			if uerr := json.Unmarshal(trimmed, &ev); uerr != nil {
				return fmt.Errorf("decode %s: %w", filepath.Base(path), uerr)
			}
			fn(ev)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return nil
}

// rewriteGzipArchiveStreaming filters one gzip archive file in streaming fashion
// (constant memory) and atomically replaces or removes it.
func rewriteGzipArchiveStreaming(target string, match func(ref string) bool) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".events-arch-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	gzOut := gzip.NewWriter(tmp)
	keptCount := 0
	var writeErr error
	streamErr := streamGzipEvents(target, func(ev StanceEvent) {
		if writeErr != nil || match(ev.Ref) {
			return
		}
		b, merr := json.Marshal(ev)
		if merr != nil {
			writeErr = merr
			return
		}
		if _, werr := gzOut.Write(append(b, '\n')); werr != nil {
			writeErr = werr
			return
		}
		keptCount++
	})
	if streamErr != nil || writeErr != nil {
		_ = gzOut.Close()
		_ = tmp.Close()
		cleanup()
		if streamErr != nil {
			return streamErr
		}
		return writeErr
	}
	if err := gzOut.Close(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if keptCount == 0 {
		cleanup()
		if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.Rename(tmpPath, target); err != nil {
		cleanup()
		return err
	}
	return nil
}

func writeEventsJSONLAtomic(subDir string, events []StanceEvent) error {
	var buf bytes.Buffer
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeBytesAtomic(subDir, EventsFile, buf.Bytes())
}

func writeJSONAtomic(subDir, filename string, v any) error {
	payload, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", filename, err)
	}
	payload = append(payload, '\n')
	return writeBytesAtomic(subDir, filename, payload)
}

func writeBytesAtomic(subDir, filename string, payload []byte) error {
	if strings.TrimSpace(subDir) == "" {
		return errors.New("stancev2 store dir is empty")
	}
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		return fmt.Errorf("mkdir %s: %w", subDir, err)
	}
	tmp, err := os.CreateTemp(subDir, "."+filename+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", filename, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("chmod temp for %s: %w", filename, err)
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write temp for %s: %w", filename, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("sync temp for %s: %w", filename, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close temp for %s: %w", filename, err)
	}
	target := filepath.Join(subDir, filename)
	if err := os.Rename(tmpPath, target); err != nil {
		cleanup()
		return fmt.Errorf("rename temp to %s: %w", filename, err)
	}
	syncDir(subDir)
	return nil
}

func syncDir(dir string) {
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
}

// RunOptions controls incremental shadow batch execution.
type RunOptions struct {
	Day             string
	Mode            string
	SkipProcessed   bool
	DryRun          bool
	MaxUnits        int
	WallClockBudget time.Duration
	PrivateKeywords []string
	Gate            *history.ModelGate
	MemoryGuard     *history.MemoryGuard
	YieldFunc       func() bool
	Now             func() time.Time
	Logf            func(format string, args ...any)
}

// BatchReport summarizes one ApplyUnitsUnlocked invocation.
type BatchReport struct {
	UnitsScanned             int
	UnitsAttempted           int
	UnitsSkippedMeta         int
	UnitsSkippedProcessed    int
	UnitsYieldedRSS          int
	Yielded                  bool
	YieldReason              string
	ExchangeEvents           int
	ShortRebuttalAccepted    int
	DualTrackOtherBlocked    int
	AIRuleBlocked            int
	PrivacyBlocked           int
	GateRejected             int
	LinkerTotal              int
	LinkerUnlinked           int
	LinkerContested          int
	LinkerExplicitSupersede  int
	SilentSupersedeBlocked   int
	ExploringPromotedBlocked int
	PeakVmRSSMiB             int64
	ModelCallsByID           map[string]int
	ForbiddenGPTBlocked      int
	InTokens                 int
	OutTokens                int
	Errors                   int
	StateDirty               bool
}

// ApplyUnitsUnlocked streams units sequentially OUTSIDE the file lock during
// model calls, committing each finished unit incrementally under stance-v2.lock
// in O(unit) time without re-reading historical archives. If ctx cancels mid-unit
// (including mid-linking), the entire in-flight unit is dropped cleanly without
// partial writes or duplicate records on rerun.
func ApplyUnitsUnlocked(
	ctx context.Context,
	dataDir string,
	m model.Model,
	rt *model.Route,
	units []Unit,
	opts RunOptions,
) (BatchReport, error) {
	var rep BatchReport
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	start := nowFn()

	if rt == nil {
		rep.ForbiddenGPTBlocked++
		return rep, stance.ErrNoAllowedModel
	}
	cleanRoute, err := stance.SanitizeNoGPTRoute(rt)
	if err != nil {
		rep.ForbiddenGPTBlocked++
		return rep, err
	}

	maxUnits := opts.MaxUnits
	if maxUnits <= 0 {
		maxUnits = DefaultDailyMaxUnits
	}
	ranked := RankAndQuotaUnits(units, maxUnits)
	if len(ranked) == 0 {
		return rep, nil
	}

	wallBudget := opts.WallClockBudget
	if wallBudget < 0 {
		wallBudget = 0
	}

	procState, err := LoadProcessedRefs(dataDir)
	if err != nil {
		return rep, err
	}
	posSnap, err := LoadPositions(dataDir)
	if err != nil {
		return rep, err
	}
	currentPositions := make(map[string]*Position, len(posSnap.Positions))
	for id, p := range posSnap.Positions {
		if p != nil {
			currentPositions[id] = p.Clone()
		}
	}

	recordModelCall := func(modelID string) {
		id := strings.TrimSpace(modelID)
		if id == "" {
			return
		}
		if rep.ModelCallsByID == nil {
			rep.ModelCallsByID = make(map[string]int)
		}
		rep.ModelCallsByID[id]++
	}

	var batchErr error
	for _, u := range ranked {
		if ctx.Err() != nil {
			rep.Yielded = true
			rep.YieldReason = "context_canceled"
			batchErr = ctx.Err()
			break
		}
		if wallBudget > 0 && nowFn().Sub(start) >= wallBudget {
			rep.Yielded = true
			rep.YieldReason = "wall_clock_budget"
			break
		}
		if opts.YieldFunc != nil && opts.YieldFunc() {
			rep.Yielded = true
			rep.YieldReason = "yield_signal"
			break
		}
		if opts.MemoryGuard != nil {
			shouldYield, miB := opts.MemoryGuard.ShouldYield()
			if miB > rep.PeakVmRSSMiB {
				rep.PeakVmRSSMiB = miB
			}
			if shouldYield {
				rep.Yielded = true
				rep.YieldReason = fmt.Sprintf("memory_pressure:%dMiB>%dMiB", miB, opts.MemoryGuard.Threshold())
				rep.UnitsYieldedRSS++
				break
			}
		}
		if maxUnits > 0 && rep.UnitsAttempted >= maxUnits {
			rep.Yielded = true
			rep.YieldReason = fmt.Sprintf("unit_cap:%d", maxUnits)
			break
		}

		rep.UnitsScanned++
		if u.IsMetadataOnly() {
			rep.UnitsSkippedMeta++
			continue
		}
		fp := Fingerprint(u)
		if opts.SkipProcessed && u.Ref != "" && procState.Refs[u.Ref] == fp {
			rep.UnitsSkippedProcessed++
			continue
		}

		var releaseGate func()
		if opts.Gate != nil {
			rel, gerr := opts.Gate.Acquire(ctx)
			if gerr != nil {
				rep.Yielded = true
				rep.YieldReason = "context_canceled"
				batchErr = gerr
				break
			}
			releaseGate = rel
		}

		rep.UnitsAttempted++
		xres, xerr := ExtractUnit(ctx, m, cleanRoute, u, opts.PrivateKeywords...)
		if releaseGate != nil {
			releaseGate()
		}
		if xerr != nil {
			rep.Errors++
			if errors.Is(xerr, stance.ErrNoAllowedModel) {
				rep.ForbiddenGPTBlocked++
			}
			if opts.Logf != nil {
				opts.Logf("enkeep-memory: stancev2 extract ref=%s failed: %v", u.Ref, xerr)
			}
			if errors.Is(xerr, model.ErrUnavailable) || errors.Is(xerr, stance.ErrNoAllowedModel) || ctx.Err() != nil {
				batchErr = xerr
				break
			}
			continue
		}

		recordModelCall(xres.Model)
		rep.InTokens += xres.InTokens
		rep.OutTokens += xres.OutTokens
		if xres.SkippedMetadataOnly {
			rep.UnitsSkippedMeta++
			continue
		}
		rep.ShortRebuttalAccepted += xres.ShortRebuttalAccepted
		rep.DualTrackOtherBlocked += xres.DualTrackOtherBlocked
		rep.AIRuleBlocked += xres.AIRuleBlocked
		rep.PrivacyBlocked += xres.PrivacyBlocked
		rep.GateRejected += len(xres.Rejected)

		// Decoupled linking for each extracted event (outside file lock).
		// Atomicity: if ctx cancels mid-linking, discard the whole in-flight unit
		// so partial events are never persisted without processed-refs.
		linkedEvents := make([]StanceEvent, 0, len(xres.Events))
		unitCanceled := false
		for _, ev := range xres.Events {
			if ctx.Err() != nil {
				unitCanceled = true
				batchErr = ctx.Err()
				break
			}
			var linkGateRel func()
			needModel := len(SelectLinkCandidates(ev, currentPositions, defaultLinkerCandidates)) > 0 &&
				strings.TrimSpace(ev.ExplicitTargetID) == ""
			if needModel && opts.Gate != nil {
				rel, gerr := opts.Gate.Acquire(ctx)
				if gerr != nil {
					unitCanceled = true
					batchErr = gerr
					break
				}
				linkGateRel = rel
			}
			lres, lerr := LinkEvent(ctx, m, cleanRoute, ev, currentPositions)
			if linkGateRel != nil {
				linkGateRel()
			}
			if ctx.Err() != nil {
				unitCanceled = true
				batchErr = ctx.Err()
				break
			}
			if lerr != nil {
				rep.Errors++
				if errors.Is(lerr, stance.ErrNoAllowedModel) {
					rep.ForbiddenGPTBlocked++
				}
				if opts.Logf != nil {
					opts.Logf("enkeep-memory: stancev2 link ref=%s failed: %v", u.Ref, lerr)
				}
				ev.LinkerRelation = RelUnlinked
				rep.LinkerTotal++
				rep.LinkerUnlinked++
				linkedEvents = append(linkedEvents, ev)
				continue
			}
			if lres.ModelCalled {
				recordModelCall(lres.Model)
				rep.InTokens += lres.InTokens
				rep.OutTokens += lres.OutTokens
			}
			ev.LinkerRelation = lres.Decision.Relation
			ev.LinkedPositionID = lres.Decision.TargetPositionID
			rep.LinkerTotal++
			switch lres.Decision.Relation {
			case RelUnlinked:
				rep.LinkerUnlinked++
			case RelContested:
				rep.LinkerContested++
			case RelExplicitSupersede:
				rep.LinkerExplicitSupersede++
			}
			if lres.SilentSupersedeBlocked {
				rep.SilentSupersedeBlocked++
			}
			if lres.ExploringPromotedBlocked {
				rep.ExploringPromotedBlocked++
			}
			// Defense in depth: re-check privacy before adding to commit batch.
			if EventMatchesPrivacyKeywords(ev, opts.PrivateKeywords) {
				rep.PrivacyBlocked++
				rep.GateRejected++
				continue
			}
			linkedEvents = append(linkedEvents, ev)
		}

		if unitCanceled || ctx.Err() != nil {
			rep.Yielded = true
			rep.YieldReason = "context_canceled"
			if batchErr == nil {
				batchErr = ctx.Err()
			}
			break
		}

		rep.ExchangeEvents += len(linkedEvents)

		if opts.DryRun || strings.TrimSpace(dataDir) == "" {
			if u.Ref != "" {
				procState.Refs[u.Ref] = fp
			}
			continue
		}

		// Commit this unit incrementally under a brief lock (< 2ms, O(1) w.r.t. archive history).
		releaseLock, lerr := AcquireFileLock(dataDir)
		if lerr != nil {
			batchErr = lerr
			break
		}
		var commitErr error
		if ctx.Err() != nil {
			commitErr = ctx.Err()
		}
		if commitErr == nil && len(linkedEvents) > 0 {
			_, snap, _, aerr := AppendAndFoldIncrementalLocked(ctx, dataDir, linkedEvents, nowFn().UTC())
			if aerr != nil {
				commitErr = aerr
			} else if snap != nil {
				currentPositions = make(map[string]*Position, len(snap.Positions))
				for id, p := range snap.Positions {
					if p != nil {
						currentPositions[id] = p.Clone()
					}
				}
				rep.StateDirty = true
			}
		}
		if commitErr == nil && u.Ref != "" && ctx.Err() == nil {
			freshProc, perr := LoadProcessedRefs(dataDir)
			if perr != nil {
				commitErr = perr
			} else {
				freshProc.Refs[u.Ref] = fp
				freshProc.UpdatedAt = nowFn().UTC().Format(time.RFC3339)
				if serr := SaveProcessedRefsLocked(dataDir, freshProc); serr != nil {
					commitErr = serr
				} else {
					procState.Refs[u.Ref] = fp
					rep.StateDirty = true
				}
			}
		}
		releaseLock()
		if commitErr != nil {
			if errors.Is(commitErr, context.Canceled) || errors.Is(commitErr, context.DeadlineExceeded) {
				rep.Yielded = true
				rep.YieldReason = "context_canceled"
			}
			batchErr = commitErr
			break
		}
	}

	if !opts.DryRun && strings.TrimSpace(dataDir) != "" && (rep.UnitsScanned > 0 || rep.Yielded || rep.Errors > 0) {
		if rel, lerr := AcquireFileLock(dataDir); lerr == nil {
			_ = AppendDailyMetricLocked(dataDir, DailyMetric{
				Day:                      strings.TrimSpace(opts.Day),
				RecordedAt:               nowFn().UTC().Format(time.RFC3339),
				Mode:                     strings.TrimSpace(opts.Mode),
				UnitsScanned:             rep.UnitsScanned,
				UnitsAttempted:           rep.UnitsAttempted,
				UnitsSkippedMeta:         rep.UnitsSkippedMeta,
				UnitsSkippedProcessed:    rep.UnitsSkippedProcessed,
				UnitsYieldedRSS:          rep.UnitsYieldedRSS,
				Yielded:                  rep.Yielded,
				YieldReason:              rep.YieldReason,
				ExchangeEventsTotal:      rep.ExchangeEvents,
				ShortRebuttalAccepted:    rep.ShortRebuttalAccepted,
				DualTrackOtherBlocked:    rep.DualTrackOtherBlocked,
				AIRuleBlocked:            rep.AIRuleBlocked,
				PrivacyBlocked:           rep.PrivacyBlocked,
				GateRejectedTotal:        rep.GateRejected,
				LinkerTotal:              rep.LinkerTotal,
				LinkerUnlinked:           rep.LinkerUnlinked,
				LinkerContested:          rep.LinkerContested,
				LinkerExplicitSupersede:  rep.LinkerExplicitSupersede,
				SilentSupersedeBlocked:   rep.SilentSupersedeBlocked,
				ExploringPromotedBlocked: rep.ExploringPromotedBlocked,
				DurationMS:               nowFn().Sub(start).Milliseconds(),
				PeakVmRSSMiB:             rep.PeakVmRSSMiB,
				ModelCallsByID:           rep.ModelCallsByID,
				ForbiddenGPTBlocked:      rep.ForbiddenGPTBlocked,
				TokensIn:                 rep.InTokens,
				TokensOut:                rep.OutTokens,
				Errors:                   rep.Errors,
			})
			rel()
		}
	}

	return rep, batchErr
}

// Keep slices import used for clean builds if needed.
var _ = slices.Contains[[]string, string]
