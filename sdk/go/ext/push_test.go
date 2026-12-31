package ext

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestPushesRingBufferEvictionAndConcurrency(t *testing.T) {
	var p pushes

	// Fill exactly 512 entries: first entry is still retained.
	for i := 1; i <= 512; i++ {
		id := p.put(wire.Push{UI: "detail", State: strconv.Itoa(i)})
		wantID := pushPrefix + strconv.Itoa(i)
		if id != wantID {
			t.Fatalf("put %d returned %q, want %q", i, id, wantID)
		}
	}
	if got, ok := p.get(pushPrefix + "1"); !ok || got.State != "1" {
		t.Fatalf("entry 1 at capacity 512 = %+v, %v", got, ok)
	}

	// Entry 513 evicts entry 1, keeping 2..513.
	id513 := p.put(wire.Push{UI: "detail", State: "513"})
	if id513 != pushPrefix+"513" {
		t.Fatalf("entry 513 id = %q", id513)
	}
	if _, ok := p.get(pushPrefix + "1"); ok {
		t.Fatal("entry 1 was not evicted after 513th put")
	}
	if got, ok := p.get(pushPrefix + "2"); !ok || got.State != "2" {
		t.Fatalf("entry 2 after eviction = %+v, %v", got, ok)
	}
	if got, ok := p.get(id513); !ok || got.State != "513" {
		t.Fatalf("entry 513 = %+v, %v", got, ok)
	}

	// Concurrent puts and gets under -race.
	var cp pushes
	const workers = 16
	const perWorker = 50
	ids := make(chan string, workers*perWorker)
	var wg sync.WaitGroup
	for w := range workers {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := range perWorker {
				id := cp.put(wire.Push{UI: "page", State: strconv.Itoa(worker*1000 + j)})
				ids <- id
				_, _ = cp.get(id)
			}
		}(w)
	}
	wg.Wait()
	close(ids)

	seen := make(map[string]struct{}, workers*perWorker)
	for id := range ids {
		if !strings.HasPrefix(id, pushPrefix) {
			t.Fatalf("concurrent push id %q missing prefix %q", id, pushPrefix)
		}
		if _, dup := seen[id]; dup {
			t.Fatalf("duplicate concurrent push id %q", id)
		}
		seen[id] = struct{}{}
	}
	if len(seen) != workers*perWorker {
		t.Fatalf("unique ids = %d, want %d", len(seen), workers*perWorker)
	}
	if len(cp.byID) != 512 || len(cp.order) != 512 {
		t.Fatalf("ring buffer size = byID:%d order:%d, want 512/512", len(cp.byID), len(cp.order))
	}
}

func TestOlderUIVersionBoundary(t *testing.T) {
	tests := []struct {
		version int
		want    bool
	}{
		{-1, false},
		{0, false},
		{1, true},
		{2, true},
		{3, false},
		{4, false},
		{7, false},
	}
	for _, tc := range tests {
		if got := older(&UIRequest{UIParams: wire.UIParams{UIVersion: tc.version}}); got != tc.want {
			t.Errorf("older(UIVersion=%d) = %v, want %v", tc.version, got, tc.want)
		}
	}
}

func TestForOlderComponentWithBothActionAndButton(t *testing.T) {
	s := &server{}
	nonPushButton := &wire.EmptyButton{Title: "Plain", Action: wire.Action{ID: "plain-btn"}}
	pushAction := Open("act", "", "row-state", "Row")
	pushButton := &wire.EmptyButton{Title: "Open", Action: *Open("btn", "other", "btn-state", "Btn")}
	v := &wire.View{
		Title: "Mix",
		Sections: []wire.Section{
			{Items: []wire.Component{
				{Type: wire.ComponentEmpty, Title: "No push", Button: nonPushButton},
			}},
			{Items: []wire.Component{
				{Type: wire.ComponentRow, Title: "Both", Action: pushAction, Button: pushButton},
			}},
		},
	}

	got := s.forOlder(v, "home")
	if got == v {
		t.Fatal("expected view copy when pushes exist")
	}
	if &got.Sections[0].Items[0] != &v.Sections[0].Items[0] || got.Sections[0].Items[0].Button != nonPushButton {
		t.Fatal("section with only non-push button should not be copied")
	}
	item := got.Sections[1].Items[0]
	if !strings.HasPrefix(item.Action.ID, pushPrefix) || !strings.HasPrefix(item.Button.Action.ID, pushPrefix) {
		t.Fatalf("expected rewritten push ids, got action=%q button=%q", item.Action.ID, item.Button.Action.ID)
	}
	if item.Action.ID == item.Button.Action.ID {
		t.Fatalf("action and button got identical push id %q", item.Action.ID)
	}
	actPush, ok := s.pushes.get(item.Action.ID)
	if !ok || actPush.UI != "home" || actPush.State != `"row-state"` {
		t.Fatalf("stored action push = %+v, %v", actPush, ok)
	}
	btnPush, ok := s.pushes.get(item.Button.Action.ID)
	if !ok || btnPush.UI != "other" || btnPush.State != `"btn-state"` {
		t.Fatalf("stored button push = %+v, %v", btnPush, ok)
	}
	// Original view and actions must stay untouched.
	if pushAction.ID != "act" || pushAction.Push.UI != "" || pushButton.Action.ID != "btn" {
		t.Fatalf("original actions mutated: %+v / %+v", pushAction, pushButton)
	}
}

func TestOlderActionExpiredOrMissingPushIDAndErrors(t *testing.T) {
	actionCalled := false
	c := start(t, Program{ID: "example", Version: "1.0.0", UI: map[string]Page{
		"home": {
			Render: func(_ context.Context, r *UIRequest) (*wire.View, error) {
				// olderAction clears Action and Values before re-rendering.
				if r.Action != "" || r.Values != nil {
					return nil, errors.New("render received stale action or values")
				}
				return &wire.View{
					Title: "re-rendered:" + r.Contribution + ":" + r.State,
					Sections: []wire.Section{{Items: []wire.Component{
						{Type: wire.ComponentRow, Title: "Row", Action: Open("open", "missing-target", "s", "Row")},
					}}},
				}, nil
			},
			Action: func(_ context.Context, _ *UIRequest) (*wire.ActionResult, error) {
				actionCalled = true
				return &wire.ActionResult{Toast: "normal"}, nil
			},
		},
		"no-render": {
			Action: func(_ context.Context, _ *UIRequest) (*wire.ActionResult, error) {
				return &wire.ActionResult{Push: &wire.Push{UI: "no-render"}}, nil
			},
		},
	}})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	// An unknown ext.push.* ID (simulating program restart or ring eviction) re-renders the current page
	// without invoking Page.Action, and rewrites push actions in the returned view.
	f := c.call("ui.action", wire.UIParams{
		Contribution: "home",
		UIVersion:    2,
		Action:       pushPrefix + "999999",
		State:        `"saved"`,
		Values:       map[string]string{"k": "v"},
	})
	if f.Error != nil {
		t.Fatalf("expired push id action failed: %+v", f.Error)
	}
	if actionCalled {
		t.Fatal("Page.Action should not run for ext.push.* actions on older apps")
	}
	var res wire.ActionResult
	if err := json.Unmarshal(f.Result, &res); err != nil {
		t.Fatalf("decode ActionResult: %v", err)
	}
	if res.View == nil || res.View.Title != `re-rendered:home:"saved"` {
		t.Fatalf("unexpected fallback view: %+v", res.View)
	}
	rewrittenID := res.View.Sections[0].Items[0].Action.ID
	if !strings.HasPrefix(rewrittenID, pushPrefix) {
		t.Fatalf("fallback render did not rewrite push action id: %q", rewrittenID)
	}

	// Tapping a push pointing to an undeclared contribution returns no_contribution.
	if f := c.call("ui.action", wire.UIParams{
		Contribution: "home",
		UIVersion:    2,
		Action:       rewrittenID,
	}); f.Error == nil || f.Error.Code != wire.ErrorCodeNoContribution {
		t.Fatalf("push to missing contribution = %+v, want no_contribution", f.Error)
	}

	// Pushing to a page whose Render is nil also returns no_contribution.
	if f := c.call("ui.action", wire.UIParams{
		Contribution: "no-render",
		UIVersion:    2,
		Action:       "go",
	}); f.Error == nil || f.Error.Code != wire.ErrorCodeNoContribution {
		t.Fatalf("push to nil Render page = %+v, want no_contribution", f.Error)
	}
}

func TestOlderResultNilAndUnmodifiedAndRenderErrors(t *testing.T) {
	s := &server{prog: Program{UI: map[string]Page{
		"fail": {Render: func(context.Context, *UIRequest) (*wire.View, error) {
			return nil, &Error{Code: "unavailable", Message: "backend down"}
		}},
	}}}
	r := &UIRequest{UIParams: wire.UIParams{Contribution: "fail", UIVersion: 2}}

	if got, err := s.olderResult(context.Background(), r, nil); got != nil || err != nil {
		t.Fatalf("olderResult(nil) = %+v, %v; want nil, nil", got, err)
	}

	plainRes := &wire.ActionResult{
		View:  &wire.View{Title: "Plain", Sections: []wire.Section{}},
		Toast: "ok",
	}
	if got, err := s.olderResult(context.Background(), r, plainRes); err != nil || got != plainRes {
		t.Fatalf("olderResult with no pushes should return original result pointer, got %p vs %p (%v)", got, plainRes, err)
	}

	if _, err := s.olderResult(context.Background(), r, &wire.ActionResult{Push: &wire.Push{State: "1"}}); err == nil {
		t.Fatal("olderResult push render error was not propagated")
	} else {
		var wireErr *Error
		if !errors.As(err, &wireErr) || wireErr.Code != "unavailable" {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	if _, err := s.olderResult(context.Background(), r, &wire.ActionResult{Pop: true}); err == nil {
		t.Fatal("olderResult pop render error was not propagated")
	}
}

func TestOpenEncodesState(t *testing.T) {
	type state struct {
		Page int    `json:"page"`
		Tag  string `json:"tag"`
	}
	a := Open("next", "detail", state{Page: 2, Tag: "inbox"}, "Next Page")
	if a.ID != "next" || a.Push == nil || a.Push.UI != "detail" || a.Push.Title != "Next Page" {
		t.Fatalf("Open = %+v", a)
	}
	if a.Push.State != `{"page":2,"tag":"inbox"}` {
		t.Fatalf("Open state = %q", a.Push.State)
	}

	// Unmarshalable state degrades to empty state string rather than panicking.
	bad := Open("bad", "", make(chan int), "Bad")
	if bad.Push == nil || bad.Push.State != "" {
		t.Fatalf("Open with unmarshalable state = %+v", bad.Push)
	}
}
