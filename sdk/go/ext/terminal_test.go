package ext

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestHandleTerminalLifecycleAndWireContracts(t *testing.T) {
	var (
		gotOpen  wire.TerminalOpenParams
		gotInput struct {
			sessionID string
			data      []byte
		}
		gotResize wire.TerminalResizeParams
		gotClose  wire.TerminalCloseParams
	)
	c := start(t, Program{
		ID:      "term-ext",
		Version: "1.0.0",
		Namespaces: map[string]Handler{
			TerminalNamespace: HandleTerminal(TerminalFuncs{
				OnOpen: func(_ context.Context, p wire.TerminalOpenParams) (wire.TerminalOpenResult, error) {
					gotOpen = p
					return wire.TerminalOpenResult{SessionID: p.SessionID, Title: "shell:" + p.Target}, nil
				},
				OnInput: func(_ context.Context, sessionID string, data []byte) error {
					gotInput.sessionID = sessionID
					gotInput.data = append([]byte(nil), data...)
					return nil
				},
				OnResize: func(_ context.Context, p wire.TerminalResizeParams) error {
					gotResize = p
					return nil
				},
				OnClose: func(_ context.Context, p wire.TerminalCloseParams) error {
					gotClose = p
					return nil
				},
			}),
		},
	})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	// terminal.open
	openParams := wire.TerminalOpenParams{SessionID: "ts_1", Target: "sandbox", Cols: 120, Rows: 40}
	f := c.call(wire.MethodTerminalOpen, openParams)
	if f.Error != nil {
		t.Fatalf("terminal.open error: %+v", f.Error)
	}
	var openRes wire.TerminalOpenResult
	if err := json.Unmarshal(f.Result, &openRes); err != nil {
		t.Fatalf("unmarshal TerminalOpenResult: %v", err)
	}
	if openRes.SessionID != "ts_1" || openRes.Title != "shell:sandbox" || gotOpen != openParams {
		t.Fatalf("open result=%+v params=%+v", openRes, gotOpen)
	}

	// terminal.input with raw binary + UTF-8 bytes
	payload := []byte{0x00, 0x1b, '[', 'A', 'o', 'k', '\n'}
	f = c.call(wire.MethodTerminalInput, wire.TerminalInputParams{
		SessionID: "ts_1",
		DataB64:   base64.StdEncoding.EncodeToString(payload),
	})
	if f.Error != nil || string(f.Result) != "{}" {
		t.Fatalf("terminal.input: result=%s err=%+v", f.Result, f.Error)
	}
	if gotInput.sessionID != "ts_1" || !bytes.Equal(gotInput.data, payload) {
		t.Fatalf("input decoded = (%q, %x), want (%q, %x)", gotInput.sessionID, gotInput.data, "ts_1", payload)
	}

	// terminal.input at exact 64 KiB boundary succeeds
	maxPayload := bytes.Repeat([]byte("A"), TerminalMaxFrameBytes)
	f = c.call(wire.MethodTerminalInput, wire.TerminalInputParams{
		SessionID: "ts_1",
		DataB64:   base64.StdEncoding.EncodeToString(maxPayload),
	})
	if f.Error != nil || len(gotInput.data) != TerminalMaxFrameBytes {
		t.Fatalf("exact 64 KiB input: len=%d err=%+v", len(gotInput.data), f.Error)
	}

	// terminal.resize
	resizeParams := wire.TerminalResizeParams{SessionID: "ts_1", Cols: 80, Rows: 24}
	f = c.call(wire.MethodTerminalResize, resizeParams)
	if f.Error != nil || string(f.Result) != "{}" || gotResize != resizeParams {
		t.Fatalf("terminal.resize: result=%s err=%+v got=%+v", f.Result, f.Error, gotResize)
	}

	// terminal.close
	closeParams := wire.TerminalCloseParams{SessionID: "ts_1", Reason: "user_closed"}
	f = c.call(wire.MethodTerminalClose, closeParams)
	if f.Error != nil || string(f.Result) != "{}" || gotClose != closeParams {
		t.Fatalf("terminal.close: result=%s err=%+v got=%+v", f.Result, f.Error, gotClose)
	}

	// Unknown method in terminal namespace
	if f := c.call("terminal.status", map[string]any{}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
		t.Fatalf("terminal.status error = %+v, want unknown_method", f.Error)
	}
}

func TestHandleTerminalValidationAndErrorPropagation(t *testing.T) {
	called := false
	handlerErr := &Error{Code: "not_found", Message: "session missing"}
	c := start(t, Program{
		ID:      "term-ext",
		Version: "1.0.0",
		Namespaces: map[string]Handler{
			TerminalNamespace: HandleTerminal(TerminalFuncs{
				OnOpen: func(context.Context, wire.TerminalOpenParams) (wire.TerminalOpenResult, error) {
					called = true
					return wire.TerminalOpenResult{}, handlerErr
				},
				OnInput: func(context.Context, string, []byte) error {
					called = true
					return handlerErr
				},
				OnResize: func(context.Context, wire.TerminalResizeParams) error {
					called = true
					return handlerErr
				},
				OnClose: func(context.Context, wire.TerminalCloseParams) error {
					called = true
					return handlerErr
				},
			}),
		},
	})
	c.call("initialize", wire.InitializeParams{Protocol: Protocol})

	oversized := base64.StdEncoding.EncodeToString(make([]byte, TerminalMaxFrameBytes+1))
	invalidCases := []struct {
		name   string
		method string
		params any
	}{
		{"open missing session_id", wire.MethodTerminalOpen, wire.TerminalOpenParams{Target: "t", Cols: 80, Rows: 24}},
		{"open missing target", wire.MethodTerminalOpen, wire.TerminalOpenParams{SessionID: "s1", Cols: 80, Rows: 24}},
		{"open zero cols", wire.MethodTerminalOpen, wire.TerminalOpenParams{SessionID: "s1", Target: "t", Cols: 0, Rows: 24}},
		{"open negative rows", wire.MethodTerminalOpen, wire.TerminalOpenParams{SessionID: "s1", Target: "t", Cols: 80, Rows: -1}},
		{"input missing session_id", wire.MethodTerminalInput, wire.TerminalInputParams{DataB64: "QQ=="}},
		{"input invalid base64", wire.MethodTerminalInput, wire.TerminalInputParams{SessionID: "s1", DataB64: "%%%invalid%%%"}},
		{"input exceeds 64 KiB", wire.MethodTerminalInput, wire.TerminalInputParams{SessionID: "s1", DataB64: oversized}},
		{"resize missing session_id", wire.MethodTerminalResize, wire.TerminalResizeParams{Cols: 80, Rows: 24}},
		{"resize zero cols", wire.MethodTerminalResize, wire.TerminalResizeParams{SessionID: "s1", Cols: 0, Rows: 24}},
		{"resize zero rows", wire.MethodTerminalResize, wire.TerminalResizeParams{SessionID: "s1", Cols: 80, Rows: 0}},
		{"close missing session_id", wire.MethodTerminalClose, wire.TerminalCloseParams{Reason: "idle"}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			called = false
			f := c.call(tc.method, tc.params)
			if f.Error == nil || f.Error.Code != "invalid_params" {
				t.Fatalf("%s: error = %+v, want invalid_params", tc.name, f.Error)
			}
			if called {
				t.Fatalf("%s: handler should not be invoked for invalid params", tc.name)
			}
		})
	}

	// Malformed JSON params rejected before reaching handler.
	called = false
	if f := c.call(wire.MethodTerminalOpen, json.RawMessage(`"not-an-object"`)); f.Error == nil || called {
		t.Fatalf("malformed params: err=%+v called=%v", f.Error, called)
	}

	// Valid params propagate handler errors faithfully.
	validCases := []struct {
		method string
		params any
	}{
		{wire.MethodTerminalOpen, wire.TerminalOpenParams{SessionID: "s1", Target: "t", Cols: 80, Rows: 24}},
		{wire.MethodTerminalInput, wire.TerminalInputParams{SessionID: "s1", DataB64: ""}},
		{wire.MethodTerminalResize, wire.TerminalResizeParams{SessionID: "s1", Cols: 80, Rows: 24}},
		{wire.MethodTerminalClose, wire.TerminalCloseParams{SessionID: "s1"}},
	}
	for _, tc := range validCases {
		called = false
		f := c.call(tc.method, tc.params)
		if !called || f.Error == nil || f.Error.Code != "not_found" || f.Error.Message != "session missing" {
			t.Fatalf("%s error propagation: called=%v err=%+v", tc.method, called, f.Error)
		}
	}
}

func TestTerminalFuncsDefaultsAndNilHandler(t *testing.T) {
	// Zero-value TerminalFuncs and HandleTerminal(nil) must never panic.
	for _, tc := range []struct {
		name    string
		handler Handler
	}{
		{"zero TerminalFuncs", HandleTerminal(TerminalFuncs{})},
		{"nil handler", HandleTerminal(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := start(t, Program{
				ID:         "term-nil",
				Version:    "1.0.0",
				Namespaces: map[string]Handler{TerminalNamespace: tc.handler},
			})
			c.call("initialize", wire.InitializeParams{Protocol: Protocol})

			if f := c.call(wire.MethodTerminalOpen, wire.TerminalOpenParams{SessionID: "s1", Target: "t", Cols: 80, Rows: 24}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
				t.Fatalf("open = %+v, want unknown_method", f.Error)
			}
			if f := c.call(wire.MethodTerminalInput, wire.TerminalInputParams{SessionID: "s1", DataB64: "YQ=="}); f.Error == nil || f.Error.Code != wire.ErrorCodeUnknownMethod {
				t.Fatalf("input = %+v, want unknown_method", f.Error)
			}
			if f := c.call(wire.MethodTerminalResize, wire.TerminalResizeParams{SessionID: "s1", Cols: 80, Rows: 24}); f.Error != nil {
				t.Fatalf("resize = %+v, want nil error", f.Error)
			}
			if f := c.call(wire.MethodTerminalClose, wire.TerminalCloseParams{SessionID: "s1"}); f.Error != nil {
				t.Fatalf("close = %+v, want nil error", f.Error)
			}
		})
	}
}

func TestHubTerminalFrameAndClosedEvents(t *testing.T) {
	h, hub := startWithHub(t, Program{ID: "term-ext", Version: "1.0.0"})

	// Validation failures return errors without writing any frame to the wire.
	if err := hub.TerminalFrame("", 1, []byte("hi")); err == nil || !strings.Contains(err.Error(), "session_id") {
		t.Fatalf("empty session_id err = %v", err)
	}
	if err := hub.TerminalFrame("s1", 0, []byte("hi")); err == nil || !strings.Contains(err.Error(), "seq") {
		t.Fatalf("zero seq err = %v", err)
	}
	if err := hub.TerminalFrame("s1", -5, []byte("hi")); err == nil {
		t.Fatalf("negative seq err = %v", err)
	}
	if err := hub.TerminalFrame("s1", 1, make([]byte, TerminalMaxFrameBytes+1)); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("oversized frame err = %v", err)
	}
	if err := hub.TerminalClosed("", nil, "eof"); err == nil || !strings.Contains(err.Error(), "session_id") {
		t.Fatalf("TerminalClosed empty session_id err = %v", err)
	}

	// Valid frame emits terminal.frame and round-trips through DecodeTerminalFrameData.
	wantBytes := []byte("hello\r\n\x1b[32mok\x1b[0m")
	if err := hub.TerminalFrame("sess_1", 1, wantBytes); err != nil {
		t.Fatalf("TerminalFrame: %v", err)
	}
	f := h.next()
	if f.Event != wire.EventTerminalFrame || f.ID != "" || f.Method != "" {
		t.Fatalf("frame header = %+v", f)
	}
	var ev wire.TerminalFrameEvent
	if err := json.Unmarshal(f.Params, &ev); err != nil {
		t.Fatalf("unmarshal TerminalFrameEvent: %v", err)
	}
	if ev.SessionID != "sess_1" || ev.Seq != 1 {
		t.Fatalf("TerminalFrameEvent = %+v", ev)
	}
	decoded, err := DecodeTerminalFrameData(f.Params)
	if err != nil || !bytes.Equal(decoded, wantBytes) {
		t.Fatalf("DecodeTerminalFrameData = %q, %v; want %q", decoded, err, wantBytes)
	}

	// Exact 64 KiB boundary frame succeeds and round-trips through DecodeTerminalFrameData.
	// Use an in-memory peer writer because startRaw's default bufio.Scanner caps lines at 64 KiB
	// while a 64 KiB base64 payload serializes to ~87.5 KiB on the wire.
	var bigBuf bytes.Buffer
	bigHub := &Hub{p: newPeer(&bigBuf)}
	fullChunk := bytes.Repeat([]byte("Z"), TerminalMaxFrameBytes)
	if err := bigHub.TerminalFrame("sess_1", 2, fullChunk); err != nil {
		t.Fatalf("TerminalFrame 64 KiB: %v", err)
	}
	var bigFrame frame
	if err := json.Unmarshal(bigBuf.Bytes(), &bigFrame); err != nil {
		t.Fatalf("unmarshal 64 KiB frame: %v", err)
	}
	if bigFrame.Event != wire.EventTerminalFrame {
		t.Fatalf("64 KiB frame event = %q", bigFrame.Event)
	}
	if got, err := DecodeTerminalFrameData(bigFrame.Params); err != nil || !bytes.Equal(got, fullChunk) {
		t.Fatalf("64 KiB round-trip len=%d err=%v", len(got), err)
	}

	// TerminalClosed with explicit exit_code=0 preserves zero pointer on wire.
	zero := 0
	if err := hub.TerminalClosed("sess_1", &zero, "exited"); err != nil {
		t.Fatalf("TerminalClosed(0): %v", err)
	}
	f = h.next()
	if f.Event != wire.EventTerminalClosed {
		t.Fatalf("closed event = %+v", f)
	}
	var closed wire.TerminalClosedEvent
	if err := json.Unmarshal(f.Params, &closed); err != nil {
		t.Fatalf("unmarshal TerminalClosedEvent: %v", err)
	}
	if closed.SessionID != "sess_1" || closed.ExitCode == nil || *closed.ExitCode != 0 || closed.Reason != "exited" {
		t.Fatalf("TerminalClosedEvent = %+v", closed)
	}

	// TerminalClosed with nil exit_code omits exit_code on wire.
	if err := hub.TerminalClosed("sess_2", nil, "signal"); err != nil {
		t.Fatalf("TerminalClosed(nil): %v", err)
	}
	f = h.next()
	if strings.Contains(string(f.Params), "exit_code") {
		t.Fatalf("nil exit_code should be omitted, got %s", f.Params)
	}

	// Concurrent TerminalFrame calls remain race-free and produce valid frames.
	const n = 20
	var wg sync.WaitGroup
	for i := 1; i <= n; i++ {
		wg.Add(1)
		go func(seq int) {
			defer wg.Done()
			if err := hub.TerminalFrame("sess_concurrent", seq, []byte("chunk")); err != nil {
				t.Errorf("concurrent TerminalFrame(%d): %v", seq, err)
			}
		}(i)
	}
	wg.Wait()
	seenSeqs := make(map[int]bool, n)
	for range n {
		cf := h.next()
		if cf.Event != wire.EventTerminalFrame {
			t.Fatalf("unexpected concurrent frame: %+v", cf)
		}
		var cev wire.TerminalFrameEvent
		if err := json.Unmarshal(cf.Params, &cev); err != nil {
			t.Fatalf("unmarshal concurrent frame: %v", err)
		}
		seenSeqs[cev.Seq] = true
	}
	if len(seenSeqs) != n {
		t.Fatalf("received %d distinct seqs, want %d", len(seenSeqs), n)
	}

	// Closed connection returns ErrClosed for both helpers.
	_ = h.in.Close()
	if err := <-h.done; !errors.Is(err, io.EOF) {
		t.Fatalf("Serve done = %v, want io.EOF", err)
	}
	if err := hub.TerminalFrame("sess_1", 3, []byte("x")); !errors.Is(err, ErrClosed) {
		t.Fatalf("TerminalFrame after close = %v, want ErrClosed", err)
	}
	if err := hub.TerminalClosed("sess_1", nil, "done"); !errors.Is(err, ErrClosed) {
		t.Fatalf("TerminalClosed after close = %v, want ErrClosed", err)
	}
}

func TestDecodeTerminalFrameData(t *testing.T) {
	// Empty data_b64 decodes cleanly to empty slice.
	got, err := DecodeTerminalFrameData(json.RawMessage(`{"session_id":"s1","seq":1,"data_b64":""}`))
	if err != nil || len(got) != 0 {
		t.Fatalf("empty data_b64 = %q, %v", got, err)
	}

	// Invalid JSON fails.
	if _, err := DecodeTerminalFrameData(json.RawMessage(`{broken`)); err == nil {
		t.Fatal("expected error for invalid JSON")
	}

	// Invalid base64 fails.
	if _, err := DecodeTerminalFrameData(json.RawMessage(`{"session_id":"s1","seq":1,"data_b64":"not!base64"}`)); err == nil {
		t.Fatal("expected error for invalid base64")
	}

	// Decoded payload > 64 KiB fails.
	tooBig, _ := json.Marshal(wire.TerminalFrameEvent{
		SessionID: "s1",
		Seq:       1,
		DataB64:   base64.StdEncoding.EncodeToString(make([]byte, TerminalMaxFrameBytes+1)),
	})
	if _, err := DecodeTerminalFrameData(tooBig); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatalf("oversized DecodeTerminalFrameData err = %v", err)
	}
}
