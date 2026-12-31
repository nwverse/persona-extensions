package ext

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestUIStateEncodeDecode(t *testing.T) {
	type pageState struct {
		Tab    string `json:"tab"`
		Offset int    `json:"offset"`
	}

	encoded := EncodeState(pageState{Tab: "inbox", Offset: 20})
	if encoded != `{"tab":"inbox","offset":20}` {
		t.Fatalf("EncodeState = %q", encoded)
	}

	var decoded pageState
	req := &UIRequest{UIParams: wire.UIParams{State: encoded}}
	if err := req.DecodeState(&decoded); err != nil {
		t.Fatalf("DecodeState: %v", err)
	}
	if decoded != (pageState{Tab: "inbox", Offset: 20}) {
		t.Fatalf("decoded = %+v", decoded)
	}

	// Empty state leaves destination intact and returns nil.
	keep := pageState{Tab: "default", Offset: 5}
	if err := (&UIRequest{}).DecodeState(&keep); err != nil {
		t.Fatalf("DecodeState empty: %v", err)
	}
	if keep != (pageState{Tab: "default", Offset: 5}) {
		t.Fatalf("empty state overwrote destination: %+v", keep)
	}

	// Malformed state returns an error.
	if err := (&UIRequest{UIParams: wire.UIParams{State: `{bad`}}).DecodeState(&decoded); err == nil {
		t.Fatal("DecodeState accepted invalid JSON")
	}

	// Nil encodes to JSON null; unmarshalable value degrades to empty string.
	if got := EncodeState(nil); got != "null" {
		t.Fatalf("EncodeState(nil) = %q, want null", got)
	}
	if got := EncodeState(func() {}); got != "" {
		t.Fatalf("EncodeState(func) = %q, want empty string", got)
	}
}

func TestUIDispatchErrorsAndMissingHandlers(t *testing.T) {
	c := start(t, Program{
		ID:      "ui-errors",
		Version: "1.0.0",
		UI: map[string]Page{
			"empty": {},
			"failing": {
				Render: func(_ context.Context, r *UIRequest) (*wire.View, error) {
					if r.Hub == nil {
						return nil, errors.New("missing hub")
					}
					return nil, &Error{Code: "unavailable", Message: "render failed"}
				},
				Action: func(_ context.Context, r *UIRequest) (*ActionResult, error) {
					if r.Hub == nil {
						return nil, errors.New("missing hub")
					}
					return nil, &Error{Code: "conflict", Message: "action failed"}
				},
				Query: func(_ context.Context, r *QueryRequest) (*wire.UIQueryResult, error) {
					if r.Hub == nil {
						return nil, errors.New("missing hub")
					}
					return nil, &Error{Code: "invalid", Message: "query failed"}
				},
				Image: func(_ context.Context, r *ImageRequest) (*wire.UIImage, error) {
					if r.Hub == nil {
						return nil, errors.New("missing hub")
					}
					return nil, &Error{Code: "not_found", Message: "image missing"}
				},
			},
		},
	})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	// Invalid JSON payloads for every UI method return code "invalid".
	for _, method := range []string{"ui.render", "ui.action", "ui.query", "ui.image"} {
		f := c.call(method, json.RawMessage(`"not-an-object"`))
		if f.Error == nil || f.Error.Code != "invalid" {
			t.Fatalf("%s invalid JSON = %+v, want code invalid", method, f.Error)
		}
	}

	// Unknown method under ui namespace.
	if f := c.call("ui.refresh", wire.UIParams{Contribution: "empty"}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("ui.refresh = %+v, want unknown_method", f.Error)
	}

	// Unknown contribution across all UI methods.
	for _, tc := range []struct {
		method string
		params any
	}{
		{"ui.render", wire.UIParams{Contribution: "ghost"}},
		{"ui.action", wire.UIParams{Contribution: "ghost", Action: "tap"}},
		{"ui.query", wire.UIQueryParams{Contribution: "ghost", Query: "list"}},
		{"ui.image", wire.UIImageParams{Contribution: "ghost", Ref: "a"}},
	} {
		if f := c.call(tc.method, tc.params); f.Error == nil || f.Error.Code != wire.ErrorCodeNoContribution {
			t.Fatalf("%s ghost contribution = %+v, want no_contribution", tc.method, f.Error)
		}
	}

	// Missing handler callbacks return unknown_method (except ui.action with nil Action & nil Render, which returns empty ActionResult).
	if f := c.call("ui.render", wire.UIParams{Contribution: "empty"}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("ui.render with nil Render = %+v, want unknown_method", f.Error)
	}
	if f := c.call("ui.query", wire.UIQueryParams{Contribution: "empty", Query: "q"}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("ui.query with nil Query = %+v, want unknown_method", f.Error)
	}
	if f := c.call("ui.image", wire.UIImageParams{Contribution: "empty", Ref: "x"}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("ui.image with nil Image = %+v, want unknown_method", f.Error)
	}
	if f := c.call("ui.action", wire.UIParams{Contribution: "empty", Action: "noop"}); f.Error != nil || string(f.Result) != "{}" {
		t.Fatalf("ui.action with nil Action & nil Render = %s / %+v, want {}", f.Result, f.Error)
	}

	// Error propagation from Render, Action, Query, Image.
	if f := c.call("ui.render", wire.UIParams{Contribution: "failing"}); f.Error == nil || f.Error.Code != "unavailable" {
		t.Fatalf("failing render = %+v", f.Error)
	}
	if f := c.call("ui.action", wire.UIParams{Contribution: "failing", Action: "go"}); f.Error == nil || f.Error.Code != "conflict" {
		t.Fatalf("failing action = %+v", f.Error)
	}
	if f := c.call("ui.query", wire.UIQueryParams{Contribution: "failing", Query: "q"}); f.Error == nil || f.Error.Code != "invalid" {
		t.Fatalf("failing query = %+v", f.Error)
	}
	if f := c.call("ui.image", wire.UIImageParams{Contribution: "failing", Ref: "r"}); f.Error == nil || f.Error.Code != "not_found" {
		t.Fatalf("failing image = %+v", f.Error)
	}
}

func TestUIActionFallthroughOlderRewriteAndPrecedence(t *testing.T) {
	renderCalls := 0
	failRender := false
	c := start(t, Program{
		ID:      "ui-flow",
		Version: "1.0.0",
		UI: map[string]Page{
			"fallthrough": {
				Render: func(_ context.Context, r *UIRequest) (*wire.View, error) {
					renderCalls++
					if failRender {
						return nil, &Error{Code: "unavailable", Message: "redraw failed"}
					}
					return &wire.View{
						Title: "drawn:" + r.State,
						Sections: []wire.Section{{Items: []wire.Component{
							{Type: wire.ComponentRow, Title: "Go", Action: Open("open", "", "next", "Go")},
						}}},
					}, nil
				},
				Action: func(_ context.Context, r *UIRequest) (*ActionResult, error) {
					switch r.Action {
					case "empty-struct":
						r.State = "after-empty"
						return &ActionResult{}, nil
					case "nil-result":
						r.State = "after-nil"
						return nil, nil
					case "open-url":
						return &ActionResult{OpenURL: "https://example.com"}, nil
					case "items":
						return &ActionResult{Items: []wire.Component{{Type: wire.ComponentText, Text: "updated"}}}, nil
					default:
						return nil, nil
					}
				},
			},
			"action-only": {
				Action: func(_ context.Context, _ *UIRequest) (*ActionResult, error) {
					return &ActionResult{}, nil
				},
			},
			"bundle-precedence": {
				BundleAction: func(_ context.Context, r *UIRequest) (*wire.UIBundleActionResult, error) {
					if r.Hub == nil {
						return nil, errors.New("missing hub")
					}
					return &wire.UIBundleActionResult{Toast: "bundle:" + r.Action}, nil
				},
				Action: func(_ context.Context, _ *UIRequest) (*ActionResult, error) {
					return nil, errors.New("Action should not run when BundleAction is set")
				},
			},
		},
	})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	// Empty ActionResult falls through to Render, and for UIVersion < 3 rewrites push IDs.
	renderCalls = 0
	f := c.call("ui.action", wire.UIParams{Contribution: "fallthrough", Action: "empty-struct", UIVersion: 2})
	if f.Error != nil {
		t.Fatalf("empty-struct action: %+v", f.Error)
	}
	var res wire.ActionResult
	if err := json.Unmarshal(f.Result, &res); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if renderCalls != 1 || res.View == nil || res.View.Title != "drawn:after-empty" {
		t.Fatalf("fallthrough render = calls:%d view:%+v", renderCalls, res.View)
	}
	if id := res.View.Sections[0].Items[0].Action.ID; !strings.HasPrefix(id, pushPrefix) {
		t.Fatalf("older fallthrough did not rewrite push id: %q", id)
	}

	// Render error during fallthrough propagates to caller.
	failRender = true
	if f := c.call("ui.action", wire.UIParams{Contribution: "fallthrough", Action: "nil-result"}); f.Error == nil || f.Error.Code != "unavailable" {
		t.Fatalf("fallthrough render error = %+v, want unavailable", f.Error)
	}
	failRender = false

	// Non-empty results (OpenURL, Items) do NOT fall through to Render.
	for _, action := range []string{"open-url", "items"} {
		renderCalls = 0
		f := c.call("ui.action", wire.UIParams{Contribution: "fallthrough", Action: action, UIVersion: 5})
		if f.Error != nil || renderCalls != 0 {
			t.Fatalf("%s fell through to render: calls=%d err=%+v", action, renderCalls, f.Error)
		}
	}

	// Action returning empty struct when Render is nil returns {} cleanly.
	if f := c.call("ui.action", wire.UIParams{Contribution: "action-only", Action: "ok"}); f.Error != nil || string(f.Result) != "{}" {
		t.Fatalf("action-only empty result = %s / %+v, want {}", f.Result, f.Error)
	}

	// BundleAction takes precedence over Action.
	if f := c.call("ui.action", wire.UIParams{Contribution: "bundle-precedence", Action: "save"}); f.Error != nil || string(f.Result) != `{"toast":"bundle:save"}` {
		t.Fatalf("bundle precedence = %s / %+v", f.Result, f.Error)
	}
}
