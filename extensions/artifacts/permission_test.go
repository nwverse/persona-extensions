package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// askedSource answers whether a conversation may be read with answer, and notes what else it is asked for meanwhile.
type askedSource struct {
	*fakeHubSource
	mu     sync.Mutex
	answer func() error
	allows bool
	early  []string // asked for without a yes
	asks   int
}

func (s *askedSource) note(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.allows {
		s.early = append(s.early, what)
	}
}

func (s *askedSource) MayRead(context.Context, string, int) error {
	s.mu.Lock()
	s.allows, s.asks = false, s.asks+1
	s.mu.Unlock()
	time.Sleep(20 * time.Millisecond) // whatever does not wait for the answer is asked for by now
	err := s.answer()
	s.mu.Lock()
	s.allows = err == nil
	s.mu.Unlock()
	return err
}

func (s *askedSource) SessionInfo(ctx context.Context, mid, sid string) (sessionInfo, error) {
	s.note("info")
	return s.fakeHubSource.SessionInfo(ctx, mid, sid)
}

func (s *askedSource) SessionEnd(ctx context.Context, mid, sid string) (int, error) {
	s.note("last line")
	return s.fakeHubSource.SessionEnd(ctx, mid, sid)
}

func (s *askedSource) SessionItems(ctx context.Context, mid, sid string, after int) (itemsPage, error) {
	s.note("lines")
	return s.fakeHubSource.SessionItems(ctx, mid, sid, after)
}

// Nothing of a Persona conversation is asked for before the hub says that it may be read: not on a first reading, not
// after a restart, when its computer is known already, and not when it was allowed before.
func TestNothingIsAskedBeforeTheConversationMayBeRead(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	chat := Focus{ID: "chat"}
	yes := func() error { return nil }
	for name, no := range map[string]error{
		"not allowed": errGone, "the question fails": errors.New("HTTP 500"), "no answer in time": context.DeadlineExceeded,
	} {
		for _, when := range []string{"first", "after a restart", "taken back"} {
			t.Run(name+", "+when, func(t *testing.T) {
				src := &askedSource{answer: yes, fakeHubSource: &fakeHubSource{history: "a", cwd: "/work", wroteAll: "m1",
					msgs: map[string][]wire.AssistantMessage{"chat": {{Seq: 1, At: now, Role: "assistant", Text: "file: /work/trip/plan.md"}}}}}
				dir := filepath.Join(t.TempDir(), "cache", savedFolder)
				start := func() *Collector {
					c := NewCollector(src, "/home/alex-example", func() time.Time { return now })
					c.saved.dir, c.firstWait = dir, 5*time.Second
					return c
				}
				c := start()
				if when != "first" {
					if files, _, err := c.Show(context.Background(), chat, false); err != nil || len(files) != 1 {
						t.Fatalf("allowed: %v %v", files, err)
					}
				}
				if when == "after a restart" {
					c = start()
				}
				src.mu.Lock()
				src.answer, src.allows, src.early, src.asks = func() error { return no }, false, nil, 0
				src.mu.Unlock()
				if _, _, err := c.Show(context.Background(), chat, when == "taken back"); !errors.Is(err, no) {
					t.Errorf("err %v, want %v", err, no)
				}
				src.mu.Lock()
				early, asks := slices.Clone(src.early), src.asks
				src.mu.Unlock()
				if len(early) > 0 || asks == 0 {
					t.Errorf("asked %d times whether it may be read, and without a yes for %v", asks, early)
				}
				src.mu.Lock()
				src.answer = yes
				src.mu.Unlock()
				if files, _, err := c.Show(context.Background(), chat, true); err != nil || len(files) != 1 {
					t.Errorf("allowed again: %v %v", files, err)
				}
			})
		}
	}
}
