package history

import (
	"encoding/json"
	"sync"
)

// PrivacySkipRecord is a durable policy-skip marker for one queue identity and
// one exact input-filter guard. Markers are intentionally NOT queue terminal
// events: the item stays pending, but the executor can remove it before the
// bounded scan window until the content fingerprint or policy guard changes.
// The record contains only hashes/enums, never message text or configured
// privacy words.
type PrivacySkipRecord struct {
	Key    string `json:"key"`
	Guard  string `json:"guard"`
	Reason string `json:"reason"`
	At     string `json:"at"`
}

// PrivacySkipStore folds privacy-skip.jsonl into an exact
// (QueueKey, guardID) index. A new guard therefore automatically re-evaluates
// every previously skipped unit.
type PrivacySkipStore struct {
	log *AppendOnlyLog

	mu     sync.Mutex
	loaded bool
	cache  map[string]PrivacySkipRecord
}

func NewPrivacySkipStore(log *AppendOnlyLog) *PrivacySkipStore {
	return &PrivacySkipStore{log: log, cache: make(map[string]PrivacySkipRecord)}
}

// PrivacySkips opens the policy-skip sidecar log.
func (s *Store) PrivacySkips() *PrivacySkipStore {
	return NewPrivacySkipStore(NewAppendOnlyLog(s.Path("privacy-skip.jsonl")))
}

func privacySkipIdentity(queueKey, guardID string) string {
	return queueKey + "\x00" + guardID
}

// Load folds the log once. Malformed/torn individual lines are ignored; the
// caller repairs a torn tail before loading when possible.
func (s *PrivacySkipStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loaded {
		return nil
	}
	cache := make(map[string]PrivacySkipRecord)
	err := s.log.Stream(func(line []byte) error {
		var rec PrivacySkipRecord
		if err := json.Unmarshal(line, &rec); err != nil || rec.Key == "" || rec.Guard == "" {
			return nil
		}
		cache[privacySkipIdentity(rec.Key, rec.Guard)] = rec
		return nil
	})
	if err != nil {
		return err
	}
	s.cache = cache
	s.loaded = true
	return nil
}

// Match returns the persisted skip for this exact queue identity and guard.
// Callers load once at round start; an unloaded store simply has no matches.
func (s *PrivacySkipStore) Match(queueKey, guardID string) (PrivacySkipRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.cache[privacySkipIdentity(queueKey, guardID)]
	return rec, ok
}

// Append durably records a skip and updates the in-memory index. Concurrent
// workers may append through the same store.
func (s *PrivacySkipStore) Append(rec PrivacySkipRecord) error {
	if rec.At == "" {
		rec.At = nowRFC3339Nano()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.log.AppendJSON(rec); err != nil {
		return err
	}
	s.cache[privacySkipIdentity(rec.Key, rec.Guard)] = rec
	s.loaded = true
	return nil
}

// RepairTornTail preserves the append-only log's line framing after a crash.
func (s *PrivacySkipStore) RepairTornTail() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repaired, err := s.log.RepairTornTail()
	s.loaded = false
	s.cache = make(map[string]PrivacySkipRecord)
	return repaired, err
}
