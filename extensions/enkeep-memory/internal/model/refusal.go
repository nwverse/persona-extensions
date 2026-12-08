package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// RefusalError wraps ErrRefused with the candidate models and per-candidate attempts recorded before the call failed.
type RefusalError struct {
	Message  string
	Models   []string
	Attempts []Attempt
}

func (e *RefusalError) Error() string {
	if e.Message == "" {
		return ErrRefused.Error()
	}
	return ErrRefused.Error() + ": " + e.Message
}

func (e *RefusalError) Unwrap() error { return ErrRefused }

// RefusedModels returns a copy of the candidate models carried by a RefusalError in err's chain.
func RefusedModels(err error) []string {
	var re *RefusalError
	if !errors.As(err, &re) || len(re.Models) == 0 {
		return nil
	}
	return slices.Clone(re.Models)
}

// RefusalAttempts returns a copy of the per-candidate attempts carried by a RefusalError in err's chain.
func RefusalAttempts(err error) []Attempt {
	var re *RefusalError
	if !errors.As(err, &re) || len(re.Attempts) == 0 {
		return nil
	}
	return slices.Clone(re.Attempts)
}

func newRefusalError(attempts []Attempt, fallback string) *RefusalError {
	return &RefusalError{
		Message:  refusalChainMessage(attempts, fallback),
		Models:   attemptedModels(attempts),
		Attempts: slices.Clone(attempts),
	}
}

func refusalChainMessage(attempts []Attempt, fallback string) string {
	if len(attempts) == 1 {
		return cmpOr(strings.TrimSpace(fallback), cmpOr(strings.TrimSpace(attempts[0].Message), "stop_reason refusal"))
	}
	if len(attempts) > 1 {
		parts := make([]string, 0, len(attempts))
		for _, a := range attempts {
			parts = append(parts, fmt.Sprintf("%s: %s", cmpOr(strings.TrimSpace(a.Model), "unknown"), cmpOr(strings.TrimSpace(a.Reason), ReasonError)))
		}
		return strings.Join(parts, "; ")
	}
	return cmpOr(strings.TrimSpace(fallback), "stop_reason refusal")
}

// RefusalReason strips the common refusal and RPC prefixes from err, leaving only the short hub reason.
func RefusalReason(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimPrefix(err.Error(), ErrRefused.Error())
	msg = strings.TrimSpace(strings.TrimPrefix(msg, ":"))
	msg = strings.TrimSpace(strings.TrimPrefix(msg, "model.complete:"))
	if msg == "" {
		return "模型拒答"
	}
	return msg
}

// SplitOutcome describes what SplitOnRefusal did with a refused batch.
type SplitOutcome string

const (
	SplitOutcomeSplit   SplitOutcome = "split"
	SplitOutcomeSkipped SplitOutcome = "skipped"
)

// SplitPolicy bounds how SplitOnRefusal and ResolveSplit halve a batch.
// MinBatch is the largest batch size that is not split further (<=1 splits down to single items).
// MaxDepth caps how many times a batch may be halved:
//   - >0: split at most MaxDepth levels
//   - 0: unlimited (split until len(items) <= MinBatch)
//   - <0: never split (skip immediately on refusal)
type SplitPolicy struct {
	MinBatch int
	MaxDepth int
}

// CanSplit reports whether a batch of length n at depth may be halved under policy.
func (p SplitPolicy) CanSplit(n, depth int) bool {
	minBatch := p.MinBatch
	if minBatch < 1 {
		minBatch = 1
	}
	return n > minBatch && p.MaxDepth >= 0 && (p.MaxDepth == 0 || depth < p.MaxDepth)
}

// Halve splits items in order using the exact cut point shared by SplitOnRefusal and ResolveSplit.
func Halve[T any](items []T) (left, right []T) {
	half := len(items) / 2
	return items[:half], items[half:]
}

// SplitLeaf is one leaf produced by ResolveSplit: either an existing batch that already has a stored
// answer (Matched == true) or an unanswered batch to send to the model at Depth (Matched == false).
type SplitLeaf[T any] struct {
	Items   []T
	Depth   int
	Matched bool
}

// ResolveSplit walks the exact deterministic binary split tree of SplitOnRefusal for items under policy:
//   - If matched(items) is true, it returns the single matched batch without descending.
//   - If matched(items) is false and any descendant in the split tree is matched, it returns the minimal
//     ordered list of matched sub-batches and unmatched leaves so matched work can be replayed and only
//     never-answered leaves are sent to the model.
//   - If neither items nor any descendant is matched, it collapses back to the single original batch
//     (Matched: false, Depth: 0) so an unsplit batch is not broken up unnecessarily.
func ResolveSplit[T any](items []T, policy SplitPolicy, matched func(batch []T) bool) []SplitLeaf[T] {
	leaves, _ := resolveSplit(items, 0, policy, matched)
	return leaves
}

func resolveSplit[T any](items []T, depth int, policy SplitPolicy, matched func(batch []T) bool) ([]SplitLeaf[T], bool) {
	if matched(items) {
		return []SplitLeaf[T]{{Items: items, Depth: depth, Matched: true}}, true
	}
	if !policy.CanSplit(len(items), depth) {
		return []SplitLeaf[T]{{Items: items, Depth: depth, Matched: false}}, false
	}
	left, right := Halve(items)
	ll, lAny := resolveSplit(left, depth+1, policy, matched)
	rl, rAny := resolveSplit(right, depth+1, policy, matched)
	if !lAny && !rAny {
		return []SplitLeaf[T]{{Items: items, Depth: depth, Matched: false}}, false
	}
	out := make([]SplitLeaf[T], 0, len(ll)+len(rl))
	out = append(out, ll...)
	out = append(out, rl...)
	return out, true
}

// SplitOnRefusal calls fn on items; when fn returns an error matching ErrRefused it halves items in order and retries
// each half until len(items) <= max(1, policy.MinBatch) or policy.MaxDepth is reached. Every refused batch is reported
// to onRefused (when non-nil) with SplitOutcomeSplit before halving or SplitOutcomeSkipped when no further split is
// allowed. Any non-refusal error stops immediately and is returned to the caller.
func SplitOnRefusal[T any](
	items []T,
	policy SplitPolicy,
	fn func(batch []T) error,
	onRefused func(batch []T, outcome SplitOutcome, err error),
) error {
	return splitOnRefusal(items, 0, policy, fn, onRefused)
}

func splitOnRefusal[T any](
	items []T,
	depth int,
	policy SplitPolicy,
	fn func(batch []T) error,
	onRefused func(batch []T, outcome SplitOutcome, err error),
) error {
	err := fn(items)
	if !errors.Is(err, ErrRefused) {
		return err
	}
	if !policy.CanSplit(len(items), depth) {
		if onRefused != nil {
			onRefused(items, SplitOutcomeSkipped, err)
		}
		return nil
	}
	if onRefused != nil {
		onRefused(items, SplitOutcomeSplit, err)
	}
	left, right := Halve(items)
	if err := splitOnRefusal(left, depth+1, policy, fn, onRefused); err != nil {
		return err
	}
	return splitOnRefusal(right, depth+1, policy, fn, onRefused)
}

func attemptedModels(attempts []Attempt) []string {
	var out []string
	for _, a := range attempts {
		m := strings.TrimSpace(a.Model)
		if m == "" || slices.Contains(out, m) {
			continue
		}
		out = append(out, m)
	}
	return out
}
