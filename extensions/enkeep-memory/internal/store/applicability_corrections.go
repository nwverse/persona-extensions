package store

// applicability-corrections.jsonl is the append-only log of the two
// applicability correction kinds ("not applicable here", "applies here too")
// and their revokes; applicability-pairs.jsonl is the append-only record of
// side-by-side pairs. Both are separate from corrections.jsonl: this file never
// opens the fact correction log, so its bytes and every reader of it stay as
// they are. The event format and validation of the correction log live in
// internal/settle; this file owns durable I/O, locking, deduplication by id,
// and the small pair record.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// ApplicabilityCorrectionsFile is the applicability correction log inside the
// state directory.
const ApplicabilityCorrectionsFile = "applicability-corrections.jsonl"

// ApplicabilityPairsFile is the side-by-side pair record inside the state
// directory.
const ApplicabilityPairsFile = "applicability-pairs.jsonl"

// ApplicabilityCorrectionsPath returns the applicability correction log path.
func ApplicabilityCorrectionsPath(dir string) string {
	return filepath.Join(dir, ApplicabilityCorrectionsFile)
}

// ApplicabilityPairsPath returns the pair record path.
func ApplicabilityPairsPath(dir string) string {
	return filepath.Join(dir, ApplicabilityPairsFile)
}

// AppendApplicabilityCorrections validates every event first (nothing is
// written when any event is invalid), drops events whose id is already in the
// batch or in the file, and appends the rest under one lock. The file is
// created 0600 and an existing file is tightened to 0600. It returns the ids
// written and the ids skipped as already present, in input order.
func AppendApplicabilityCorrections(dir string, evs []settle.ApplicabilityLogEvent) (written, skipped []string, err error) {
	written, skipped = []string{}, []string{}
	if len(evs) == 0 {
		return written, skipped, nil
	}
	for i, ev := range evs {
		if reason := settle.ValidateApplicabilityLogAppend(ev); reason != "" {
			return written, skipped, fmt.Errorf("store: applicability correction %d invalid: %s", i, reason)
		}
	}
	ids := make([]string, len(evs))
	lines := make([][]byte, len(evs))
	for i, ev := range evs {
		var buf bytes.Buffer
		if err := settle.EncodeApplicabilityLogEvent(&buf, ev); err != nil {
			return written, skipped, err
		}
		ids[i] = ev.ID
		lines[i] = buf.Bytes()
	}
	return appendJSONLDedup(dir, ApplicabilityCorrectionsFile, ids, lines, applicabilityCorrectionIDs)
}

// LoadApplicabilityCorrections reads the log in append order. A missing file
// returns empty slices without error; unreadable lines are skipped and
// reported.
func LoadApplicabilityCorrections(dir string) ([]settle.ApplicabilityLogEvent, []settle.ApplicabilityLogIssue, error) {
	f, err := os.Open(ApplicabilityCorrectionsPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []settle.ApplicabilityLogEvent{}, []settle.ApplicabilityLogIssue{}, nil
		}
		return nil, nil, fmt.Errorf("store: open %s: %w", ApplicabilityCorrectionsFile, err)
	}
	defer f.Close()
	events, issues := settle.DecodeApplicabilityLog(f)
	return events, issues, nil
}

func applicabilityCorrectionIDs(r io.Reader) map[string]bool {
	events, _ := settle.DecodeApplicabilityLog(r)
	ids := make(map[string]bool, len(events))
	for _, ev := range events {
		ids[ev.ID] = true
	}
	return ids
}

// Pair record types.
const (
	ApplicabilityPairType       = "pair"
	ApplicabilityPairRevokeType = "revoke_pair"
	// ApplicabilityPairIDPrefix prefixes every content-derived pair id.
	ApplicabilityPairIDPrefix = "ap-"
)

// ApplicabilityPairEvent is one append-only line of applicability-pairs.jsonl:
// two same-text groups that are shown side by side, or the revoke of such a
// pair. A pair references the two groups only; neither entry nor its evidence
// is touched. A and B are kept in sorted order so the id does not depend on
// input order.
type ApplicabilityPairEvent struct {
	V       int                       `json:"v"`
	ID      string                    `json:"id"`
	At      string                    `json:"at"`
	Type    string                    `json:"type"`
	A       string                    `json:"a,omitempty"`
	B       string                    `json:"b,omitempty"`
	Revokes string                    `json:"revokes,omitempty"`
	By      settle.ApplicabilityLogBy `json:"by"`
	Basis   settle.ApplicabilityBasis `json:"basis"`
	Reason  string                    `json:"reason,omitempty"`
}

// ApplicabilityPairEventID derives the content id from every field except id
// and at.
func ApplicabilityPairEventID(ev ApplicabilityPairEvent) string {
	ev.ID = ""
	ev.At = ""
	if ev.V == 0 {
		ev.V = settle.ApplicabilityLogVersion
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return ApplicabilityPairIDPrefix + hex.EncodeToString(sum[:16])
}

// FinalizeApplicabilityPairEvent sorts the pair, fills the version and the
// content id.
func FinalizeApplicabilityPairEvent(ev ApplicabilityPairEvent) ApplicabilityPairEvent {
	if ev.V == 0 {
		ev.V = settle.ApplicabilityLogVersion
	}
	ev.A, ev.B = strings.TrimSpace(ev.A), strings.TrimSpace(ev.B)
	if ev.B < ev.A {
		ev.A, ev.B = ev.B, ev.A
	}
	ev.ID = ApplicabilityPairEventID(ev)
	return ev
}

// ValidateApplicabilityPairEvent checks the line format of a pair line. It
// returns a reason, or "" when valid.
func ValidateApplicabilityPairEvent(ev ApplicabilityPairEvent) string {
	switch {
	case ev.V == 0:
		return "missing required field: v"
	case ev.V < 0 || ev.V > settle.ApplicabilityLogVersion:
		return fmt.Sprintf("unsupported version %d", ev.V)
	}
	if !strings.HasPrefix(ev.ID, ApplicabilityPairIDPrefix) {
		return fmt.Sprintf("id must start with %q", ApplicabilityPairIDPrefix)
	}
	if strings.TrimSpace(ev.At) == "" {
		return "missing required field: at"
	}
	if ev.By != settle.ApplicabilityByUser && ev.By != settle.ApplicabilityByReading {
		return fmt.Sprintf("unknown or unwritable by %q", ev.By)
	}
	if reason := settle.ValidateApplicabilityBasis(ev.By, ev.Basis); reason != "" {
		return reason
	}
	if n := utf8.RuneCountInString(ev.Reason); n > settle.MaxApplicabilityReasonRunes {
		return fmt.Sprintf("reason exceeds %d runes (got %d)", settle.MaxApplicabilityReasonRunes, n)
	}
	switch ev.Type {
	case ApplicabilityPairType:
		if ev.A == "" || ev.B == "" {
			return "a pair names two groups"
		}
		if ev.A == ev.B {
			return "a pair names two different groups"
		}
		if ev.B < ev.A {
			return "a pair keeps its groups in sorted order"
		}
		if ev.Revokes != "" {
			return "only revoke_pair carries revokes"
		}
	case ApplicabilityPairRevokeType:
		if strings.TrimSpace(ev.Revokes) == "" {
			return "revoke_pair requires revokes"
		}
		if ev.A != "" || ev.B != "" {
			return "revoke_pair names no groups"
		}
	default:
		return fmt.Sprintf("unknown type %q", ev.Type)
	}
	return ""
}

// DecodeApplicabilityPairs parses applicability-pairs.jsonl tolerantly: valid
// lines in file order plus one issue per unreadable line.
func DecodeApplicabilityPairs(r io.Reader) ([]ApplicabilityPairEvent, []settle.ApplicabilityLogIssue) {
	events := make([]ApplicabilityPairEvent, 0)
	issues := make([]settle.ApplicabilityLogIssue, 0)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var ev ApplicabilityPairEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			issues = append(issues, settle.ApplicabilityLogIssue{Line: lineNo, Reason: "invalid JSON: " + err.Error()})
			continue
		}
		if reason := ValidateApplicabilityPairEvent(ev); reason != "" {
			issues = append(issues, settle.ApplicabilityLogIssue{Line: lineNo, Reason: reason})
			continue
		}
		events = append(events, ev)
	}
	if err := scanner.Err(); err != nil {
		issues = append(issues, settle.ApplicabilityLogIssue{Line: lineNo + 1, Reason: "scanner error: " + err.Error()})
	}
	return events, issues
}

// AppendApplicabilityPairs validates every pair line first, then appends the
// ones whose id is not yet present, like AppendApplicabilityCorrections.
func AppendApplicabilityPairs(dir string, evs []ApplicabilityPairEvent) (written, skipped []string, err error) {
	written, skipped = []string{}, []string{}
	if len(evs) == 0 {
		return written, skipped, nil
	}
	ids := make([]string, len(evs))
	lines := make([][]byte, len(evs))
	for i, ev := range evs {
		if reason := ValidateApplicabilityPairEvent(ev); reason != "" {
			return written, skipped, fmt.Errorf("store: applicability pair %d invalid: %s", i, reason)
		}
		if want := ApplicabilityPairEventID(ev); ev.ID != want {
			return written, skipped, fmt.Errorf("store: applicability pair %d id does not match its content", i)
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return written, skipped, fmt.Errorf("store: encode applicability pair %d: %w", i, err)
		}
		ids[i] = ev.ID
		lines[i] = append(b, '\n')
	}
	return appendJSONLDedup(dir, ApplicabilityPairsFile, ids, lines, applicabilityPairIDs)
}

// LoadApplicabilityPairs reads the pair record in append order. A missing file
// returns empty slices without error.
func LoadApplicabilityPairs(dir string) ([]ApplicabilityPairEvent, []settle.ApplicabilityLogIssue, error) {
	f, err := os.Open(ApplicabilityPairsPath(dir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []ApplicabilityPairEvent{}, []settle.ApplicabilityLogIssue{}, nil
		}
		return nil, nil, fmt.Errorf("store: open %s: %w", ApplicabilityPairsFile, err)
	}
	defer f.Close()
	events, issues := DecodeApplicabilityPairs(f)
	return events, issues, nil
}

// ActiveApplicabilityPairs folds the pair record: pair lines minus the ones a
// later revoke_pair names, deduplicated by id, in first-appearance order.
func ActiveApplicabilityPairs(evs []ApplicabilityPairEvent) []ApplicabilityPairEvent {
	revoked := map[string]bool{}
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == ApplicabilityPairRevokeType {
			revoked[strings.TrimSpace(evs[i].Revokes)] = true
		}
	}
	seen := map[string]bool{}
	out := make([]ApplicabilityPairEvent, 0)
	for _, ev := range evs {
		if ev.Type != ApplicabilityPairType || revoked[ev.ID] || seen[ev.ID] {
			continue
		}
		seen[ev.ID] = true
		out = append(out, ev)
	}
	return out
}

func applicabilityPairIDs(r io.Reader) map[string]bool {
	events, _ := DecodeApplicabilityPairs(r)
	ids := make(map[string]bool, len(events))
	for _, ev := range events {
		ids[ev.ID] = true
	}
	return ids
}

// appendJSONLDedup appends lines whose id is neither earlier in the batch nor
// already in the file. The in-process mutex (keyed by the absolute file path)
// and an advisory flock on the file serialize writers, so concurrent appends
// never lose or interleave lines and the id check sees every earlier write.
func appendJSONLDedup(dir, name string, ids []string, lines [][]byte, existing func(io.Reader) map[string]bool) (written, skipped []string, err error) {
	written, skipped = []string{}, []string{}
	if strings.TrimSpace(dir) == "" {
		return written, skipped, errors.New("store: state directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return written, skipped, fmt.Errorf("store: resolve state dir %q: %w", dir, err)
	}
	path := filepath.Join(abs, name)
	mu := correctionsLockFor(path)
	mu.Lock()
	defer mu.Unlock()

	if err := os.MkdirAll(abs, 0o700); err != nil {
		return written, skipped, fmt.Errorf("store: create state dir %q: %w", abs, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return written, skipped, fmt.Errorf("store: open %s for append: %w", name, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return written, skipped, fmt.Errorf("store: chmod %s: %w", name, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return written, skipped, fmt.Errorf("store: lock %s: %w", name, err)
	}
	defer func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}()

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return written, skipped, fmt.Errorf("store: rewind %s: %w", name, err)
	}
	present := existing(f)

	var out bytes.Buffer
	for i, id := range ids {
		if present[id] {
			skipped = append(skipped, id)
			continue
		}
		present[id] = true
		out.Write(lines[i])
		written = append(written, id)
	}
	if out.Len() == 0 {
		return written, skipped, nil
	}
	if _, err := f.Write(out.Bytes()); err != nil {
		return []string{}, skipped, fmt.Errorf("store: append %s: %w", name, err)
	}
	if err := f.Sync(); err != nil {
		return written, skipped, fmt.Errorf("store: sync %s: %w", name, err)
	}
	return written, skipped, nil
}
