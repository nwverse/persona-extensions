package history

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"
)

// DirtyRecord is one durable kb.changed hint appended to history/dirty.jsonl (design §5.2).
// The event payload only carries {kind, id, what}; Source is populated when the event itself
// carries a source hint (future/extended payloads) and is empty for the current Hub events,
// in which case the discovery layer resolves the authoritative source from kb metadata.
type DirtyRecord struct {
	Chat   string `json:"chat"`
	Source string `json:"source,omitempty"`
	What   string `json:"what,omitempty"`
	SeenAt string `json:"seen_at"`
}

// DirtySet is the typed, concurrency-safe view over the H1 DirtyLog primitive
// (history/dirty.jsonl). Every hint is appended as one DirtyRecord; Merged collapses repeated
// ids (the Hub already coalesces identical event triples, but restarts and repeated bursts
// still append duplicates); Compact removes the ids a reconciliation round has consumed and
// rewrites the remaining merged hints atomically.
type DirtySet struct {
	log *AppendOnlyLog
	mu  sync.Mutex
}

// NewDirtySet wraps an H1 AppendOnlyLog rooted at dirty.jsonl.
func NewDirtySet(log *AppendOnlyLog) *DirtySet {
	return &DirtySet{log: log}
}

// DirtySet returns the typed dirty set rooted at <history>/dirty.jsonl.
func (s *Store) DirtySet() *DirtySet {
	return NewDirtySet(s.DirtyLog())
}

// Log exposes the underlying append log (path/repair/count).
func (d *DirtySet) Log() *AppendOnlyLog { return d.log }

// Append persists one dirty hint. SeenAt defaults to now (UTC RFC3339Nano) when empty.
// The call is serialized with compaction so a rewrite never races an append.
func (d *DirtySet) Append(rec DirtyRecord) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec.Chat = strings.TrimSpace(rec.Chat)
	if rec.SeenAt == "" {
		rec.SeenAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return d.log.AppendJSON(rec)
}

// RepairTornTail removes a partial final line left by a crashed append.
func (d *DirtySet) RepairTornTail() (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.log.RepairTornTail()
}

// Merged returns the latest record per chat id in file order. A later record missing the
// optional source/what inherits the earlier value so a source-less event never erases a
// source hint carried by an earlier event for the same chat.
func (d *DirtySet) Merged() (map[string]DirtyRecord, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.mergedLocked()
}

func (d *DirtySet) mergedLocked() (map[string]DirtyRecord, error) {
	out := map[string]DirtyRecord{}
	err := d.log.Stream(func(line []byte) error {
		var rec DirtyRecord
		if err := json.Unmarshal(line, &rec); err != nil {
			return err
		}
		rec.Chat = strings.TrimSpace(rec.Chat)
		if rec.Chat == "" {
			return nil
		}
		if prev, ok := out[rec.Chat]; ok {
			if rec.Source == "" {
				rec.Source = prev.Source
			}
			if rec.What == "" {
				rec.What = prev.What
			}
			if rec.SeenAt == "" {
				rec.SeenAt = prev.SeenAt
			}
		}
		out[rec.Chat] = rec
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Compact rewrites dirty.jsonl keeping the merged latest record for every chat id NOT in
// consumed. It returns the number of kept ids and the number of consumed (removed) ids.
// Consumed ids are exactly those the round fully reconciled (including source-filtered and
// not-found chats); ids that were never checked because of a budget cap or a transient error
// must not be passed in consumed and therefore survive for the next round.
func (d *DirtySet) Compact(consumed map[string]bool) (kept int, removed int, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	merged, err := d.mergedLocked()
	if err != nil {
		return 0, 0, err
	}
	ids := make([]string, 0, len(merged))
	for id := range merged {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	lines := make([][]byte, 0, len(ids))
	for _, id := range ids {
		rec := merged[id]
		if consumed[id] {
			removed++
			continue
		}
		b, merr := json.Marshal(rec)
		if merr != nil {
			return kept, removed, merr
		}
		lines = append(lines, b)
		kept++
	}
	if err := rewriteJSONLAtomic(d.log.Path(), lines); err != nil {
		return kept, removed, err
	}
	return kept, removed, nil
}
