package history

import (
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// Typed queue event kinds persisted in history/queue.jsonl over the H1 Queue primitive.
// Every line is a QueueItem envelope; the Kind discriminates the lifecycle event. H2 only
// produces "enqueued" events (and the Ack/Skip operations the H3 executor will use); the
// replay below understands all three so the queue is a real event log from day one.
const (
	QueueKindEnqueued = "enqueued"
	QueueKindAcked    = "acked"
	QueueKindSkipped  = "skipped"
)

// Era labels stamped on every queued (chat, day) pair. The epoch boundary comes from
// history_lane.history_horizon via DiscoverConfig; H4 owns the lifecycle semantics.
const (
	EraHistory = "history"
	EraCurrent = "current"
)

// QueueItem is the typed queue envelope (design §5.1). The dedup identity is
// (Chat, Day, Fingerprint): the same content fingerprint already pending is never enqueued
// twice. Batch groups the items discovered in one RunDiscover round (H3 batch finalization
// will use it).
type QueueItem struct {
	Chat        string `json:"chat"`
	Day         string `json:"day"`
	Fingerprint string `json:"fingerprint"`
	Era         string `json:"era"`
	Source      string `json:"source,omitempty"`
	EnqueuedAt  string `json:"enqueued_at"`
	Batch       string `json:"batch"`
	// Kind is QueueKindEnqueued/QueueKindAcked/QueueKindSkipped.
	Kind string `json:"kind"`
	// Reason is carried by terminal events (skip reason / ack note), optional.
	Reason string `json:"reason,omitempty"`
	// EventAt is the terminal-event timestamp for acked/skipped records.
	EventAt string `json:"event_at,omitempty"`
}

// QueueKey is the stable dedup identity of a queue item.
func QueueKey(chat, day, fingerprint string) string {
	return chat + "\x00" + day + "\x00" + fingerprint
}

// TypedQueue wraps the H1 durable Queue JSONL with typed envelopes, idempotent enqueue,
// new-to-old scheduling, terminal Ack/Skip events and compaction. All mutating operations
// serialize on mu; the underlying AppendOnlyLog also has its own write lock, and reads are
// streaming so concurrent callers are safe under -race.
type TypedQueue struct {
	q  *Queue
	mu sync.Mutex
}

// NewTypedQueue wraps an H1 Queue (typically Store.QueueLog()).
func NewTypedQueue(q *Queue) *TypedQueue {
	return &TypedQueue{q: q}
}

// Queue returns the underlying H1 queue primitive.
func (t *TypedQueue) Queue() *Queue { return t.q }

// RepairTornTail self-heals a partial final append.
func (t *TypedQueue) RepairTornTail() (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.q.RepairTornTail()
}

// queueReplay is the derived pending state of the event log.
type queueReplay struct {
	items map[string]QueueItem // key -> latest enqueued item still pending
	order []string             // first-seen key order (may repeat across re-enqueue cycles)
}

// replayQueue streams the whole queue log and folds enqueue/ack/skip events. Acknowledged
// or skipped keys leave the pending set; a later enqueue re-adds them. Empty/unknown kinds
// are treated as enqueued so raw H1-era records remain readable.
func replayQueue(q *Queue) (*queueReplay, error) {
	r := &queueReplay{items: map[string]QueueItem{}}
	err := q.Range(func(raw json.RawMessage) error {
		var it QueueItem
		if err := json.Unmarshal(raw, &it); err != nil {
			return err
		}
		key := QueueKey(it.Chat, it.Day, it.Fingerprint)
		if key == "\x00\x00" || it.Chat == "" || it.Day == "" {
			return nil
		}
		switch it.Kind {
		case QueueKindAcked, QueueKindSkipped:
			delete(r.items, key)
		default: // enqueued (including records written without a kind)
			if _, exists := r.items[key]; !exists {
				r.order = append(r.order, key)
			}
			r.items[key] = it
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

// pendingList returns the pending items in stable enqueue order, de-duplicated by key.
func (r *queueReplay) pendingList() []QueueItem {
	out := make([]QueueItem, 0, len(r.items))
	seen := map[string]bool{}
	for _, key := range r.order {
		it, ok := r.items[key]
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, it)
	}
	return out
}

// EnqueueIfNew appends an enqueued event unless the same (chat, day, fingerprint) is already
// pending. It reports whether a new event was appended. The item's Kind is forced to
// enqueued and EnqueuedAt defaults to now.
func (t *TypedQueue) EnqueueIfNew(item QueueItem) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	replay, err := replayQueue(t.q)
	if err != nil {
		return false, err
	}
	key := QueueKey(item.Chat, item.Day, item.Fingerprint)
	if _, pending := replay.items[key]; pending {
		return false, nil
	}
	item.Kind = QueueKindEnqueued
	if item.EnqueuedAt == "" {
		item.EnqueuedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if err := t.q.Enqueue(item); err != nil {
		return false, err
	}
	return true, nil
}

// Pending returns all currently pending items in enqueue (oldest-first) order. The read
// takes the same mutex as mutations so a streaming replay never observes an append in
// flight or a compaction rename mid-read.
func (t *TypedQueue) Pending() ([]QueueItem, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pendingLocked()
}

// pendingLocked replays the log; callers must hold t.mu.
func (t *TypedQueue) pendingLocked() ([]QueueItem, error) {
	replay, err := replayQueue(t.q)
	if err != nil {
		return nil, err
	}
	return replay.pendingList(), nil
}

// PendingCount returns the number of pending (not acked/skipped) items.
func (t *TypedQueue) PendingCount() (int, error) {
	p, err := t.Pending()
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// DequeueBatch returns up to n pending items scheduled newest-day-first (design §5.1:
// stable dequeue from newest day to oldest). Equal days keep enqueue order (stable sort).
// n <= 0 returns all.
// Dequeue is a read-only view: the H3 executor claims items by processing them and then calls
// Ack/Skip, so a crash between dequeue and ack leaves the item pending for the next round.
func (t *TypedQueue) DequeueBatch(n int) ([]QueueItem, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	pending, err := t.pendingLocked()
	if err != nil {
		return nil, err
	}
	sort.SliceStable(pending, func(i, j int) bool {
		return pending[i].Day > pending[j].Day
	})
	if n > 0 && len(pending) > n {
		pending = pending[:n]
	}
	return pending, nil
}

// Ack appends a durable acked event for the item's identity.
func (t *TypedQueue) Ack(item QueueItem) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	ev := item
	ev.Kind = QueueKindAcked
	ev.EventAt = nowRFC3339Nano()
	return t.q.Enqueue(ev)
}

// Skip appends a durable skipped event with a short reason.
func (t *TypedQueue) Skip(item QueueItem, reason string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	ev := item
	ev.Kind = QueueKindSkipped
	ev.Reason = reason
	ev.EventAt = nowRFC3339Nano()
	return t.q.Enqueue(ev)
}

// Compact rewrites queue.jsonl as one enqueued record per currently pending key, dropping
// all terminal events and superseded duplicates. It returns the number of pending records
// kept. The pending set is preserved exactly; the rewrite is atomic and serialized against
// every typed mutation.
func (t *TypedQueue) Compact() (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	replay, err := replayQueue(t.q)
	if err != nil {
		return 0, err
	}
	pending := replay.pendingList()
	lines := make([][]byte, 0, len(pending))
	for _, it := range pending {
		it.Kind = QueueKindEnqueued
		it.Reason = ""
		it.EventAt = ""
		b, err := json.Marshal(it)
		if err != nil {
			return 0, err
		}
		lines = append(lines, b)
	}
	if err := rewriteJSONLAtomic(t.q.Log().Path(), lines); err != nil {
		return 0, err
	}
	return len(lines), nil
}

func nowRFC3339Nano() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}
