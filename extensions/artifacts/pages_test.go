package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Pages read side by side give every line once and in order, however the lines are spread, also those written meanwhile.
func TestPagesReadSideBySideMissNothing(t *testing.T) {
	for seed := range uint64(60) {
		rnd := rand.New(rand.NewPCG(seed, 1))
		var lines []int
		for at, n := 0, rnd.IntN(9000); len(lines) < n; {
			at += 1 + rnd.IntN(1+rnd.IntN(12))
			lines = append(lines, at)
		}
		from, last := 0, 0
		if len(lines) > 0 {
			from, last = lines[len(lines)/5], lines[len(lines)-1]*rnd.IntN(3)/2 // told too much or too little
		}
		if seed%3 == 0 {
			from = 0
		}
		size := 100
		if seed%7 == 0 {
			size = 0 // a computer that gives everything each time
		}
		var most, now atomic.Int32
		var got []int
		left, came := -1, 0
		err := readPages(context.Background(), from, last, func(_ context.Context, after int) (page[[]int], error) {
			most.Store(max(most.Load(), now.Add(1)))
			defer now.Add(-1)
			time.Sleep(time.Duration((after*7919)%5) * 100 * time.Microsecond)
			body, more := pageAfter(lines, after, size, func(n int) int { return n })
			out := page[[]int]{body: body, more: more}
			if more {
				out.upto = body[len(body)-1]
			}
			return out, nil
		}, func(body []int, remaining int) {
			came, left = came+1, remaining
		}, func(body []int) error {
			for _, n := range body {
				if len(got) == 0 || n > got[len(got)-1] {
					got = append(got, n)
				}
			}
			came--
			return nil
		})
		if want := lines[min(len(lines), func() int {
			i, ok := slices.BinarySearch(lines, from)
			if ok {
				i++
			}
			return i
		}()):]; err != nil || !slices.Equal(got, want) || left != 0 || came != 0 {
			t.Fatalf("seed %d: %d of %d lines, %d left, err %v", seed, len(got), len(want), left, err)
		}
		if most.Load() > readersMost {
			t.Errorf("%d pages at the same time", most.Load())
		}
	}
	bad := errors.New("offline")
	if err := readPages(context.Background(), 0, 90000, func(_ context.Context, after int) (page[int], error) {
		return page[int]{more: true, upto: after + 500}, map[bool]error{true: bad}[after > 40000]
	}, func(int, int) {}, func(int) error { return nil }); !errors.Is(err, bad) {
		t.Errorf("a page that failed: %v", err)
	}
}

// longSource takes a while for each page, and counts.
type longSource struct {
	*fakeHubSource
	asks, pages, now, most, starts atomic.Int32
	breaks                         atomic.Int32 // so many times, on a page in the middle
}

func (s *longSource) MayRead(ctx context.Context, id string, after int) error {
	s.asks.Add(1)
	return s.fakeHubSource.MayRead(ctx, id, after)
}

func (s *longSource) SessionItems(ctx context.Context, mid, sid string, after int) (itemsPage, error) {
	s.pages.Add(1)
	s.most.Store(max(s.most.Load(), s.now.Add(1)))
	defer s.now.Add(-1)
	time.Sleep(20 * time.Millisecond)
	if after == 0 {
		s.starts.Add(1)
	}
	if after < 47020 && after+1000 >= 47020 && s.breaks.Load() > 0 {
		s.breaks.Add(-1)
		return itemsPage{}, errors.New("offline")
	}
	return s.fakeHubSource.SessionItems(ctx, mid, sid, after)
}

// A long conversation is read to its very end at once, several pages at a time, with one question whether it may be
// read; meanwhile the panel tells how far it is. A copy in one page of a file made in another is still found.
func TestLongConversationIsReadSideBySide(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	var items []hubSessionItem
	command := func(line string) {
		items = append(items, hubSessionItem{Seq: 10 * (len(items) + 1), TS: now, Kind: "tool_use", ToolName: "Bash", ToolInput: []byte(fmt.Sprintf(`{"command":%q}`, line))})
	}
	command("draw --out /work/trip/route.png")
	for i := range 7000 {
		command(map[bool]string{true: "draw --out /work/trip/middle.png", false: "date"}[i == 4700])
	}
	command("cp /work/trip/route.png /work/trip/final.png")
	command("cp /work/agent/theirs.png /work/trip/theirs.png")
	fake := &fakeHubSource{pageSize: 100, machines: []hubMachine{{ID: "hub", Kind: "local"}}, items: map[string][]hubSessionItem{"hub/conv": items},
		msgs: map[string][]wire.AssistantMessage{"conv": {{Seq: 35000, At: now, Role: "assistant", Text: "file: /work/trip/route.png\nfile: /work/trip/middle.png\nfile: /work/trip/theirs.png"},
			{Seq: 70020, At: now, Role: "assistant", Text: "file: /work/trip/final.png"}}}}
	src := &longSource{fakeHubSource: fake}
	c := NewCollector(src, "/home/alex-example", func() time.Time { return now })
	changed := make(chan struct{}, 9)
	c.firstWait, c.changed = 10*time.Millisecond, func() { changed <- struct{}{} }
	app := &App{Collector: c, Now: func() time.Time { return now }}

	told := false
	for reading := true; reading; time.Sleep(5 * time.Millisecond) {
		first := panel(t, app, tripChat, pageState{}, "", nil).Sections[0].Items[0]
		reading = first.Type == wire.ComponentLoading || first.Type == wire.ComponentProgress
		told = told || first.Type == wire.ComponentProgress && first.Label == enTexts.reading && *first.Ratio > 0 && strings.HasSuffix(first.Detail, "%")
	}
	if !told {
		t.Error("the panel never told how far the reading is")
	}
	<-changed
	if got := rowTitles(panel(t, app, tripChat, pageState{}, "", nil)); got != "final.png middle.png route.png" {
		t.Errorf("lists %q", got)
	}
	defer func() { // a reading that broke off leaves no gap
		src.breaks.Store(int32(1 + len(readAgainAfter)))
		again := NewCollector(src, "/home/alex-example", func() time.Time { return now })
		again.firstWait = 30 * time.Second
		focus := Focus{ID: "conv"}
		if _, _, err := again.Show(context.Background(), focus, false); err == nil || src.breaks.Load() != 0 {
			t.Fatalf("the reading did not break off: %v", err)
		}
		src.starts.Store(0)
		now = now.Add(time.Hour)
		if files, done, err := again.Show(context.Background(), focus, false); len(files) != 3 || !done || err != nil || src.starts.Load() == 0 {
			t.Errorf("after a reading that broke off: %d files, done %v, err %v", len(files), done, err)
		}
	}()
	if src.asks.Load() != 1 || src.most.Load() < 2 || src.most.Load() > readersMost || src.pages.Load() > 71+4*readersMost {
		t.Errorf("asked %d times whether it may, for %d pages, %d at a time", src.asks.Load(), src.pages.Load(), src.most.Load())
	}
}
