package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dop251/goja"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	DefaultTimeout        = 25 * time.Second
	MinTimeout            = 100 * time.Millisecond
	MaxTimeout            = 60 * time.Second
	DefaultMaxCalls       = 32
	MaxCallsCap           = 32
	MaxConcurrency        = 6
	DefaultMaxOutputBytes = 8192
	MinOutputBytes        = 512
	MaxOutputBytesCap     = 8192
	MaxCodeBytes          = 64 * 1024
	MaxCallStackSize      = 256
)

var errExecTimeout = errors.New("execution timed out or cancelled")

// ExecRequest is the input payload for codemode_exec.
type ExecRequest struct {
	Code           string         `json:"code"`
	Args           map[string]any `json:"args,omitempty"`
	TimeoutMS      int            `json:"timeout_ms,omitempty"`
	MaxCalls       int            `json:"max_calls,omitempty"`
	MaxOutputBytes int            `json:"max_output_bytes,omitempty"`
}

type batchTask struct {
	API    string         `json:"api"`
	Params map[string]any `json:"params,omitempty"`
	Args   map[string]any `json:"args,omitempty"`
}

type batchItemResult struct {
	OK    bool   `json:"ok"`
	API   string `json:"api"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

type sandboxRun struct {
	ctx      context.Context
	backend  HubBackend
	maxCalls int

	callsUsed   atomic.Int64
	failedCalls atomic.Int64

	errMu  sync.Mutex
	errors []CallError
}

func (r *sandboxRun) recordError(api string, err error) {
	if err == nil {
		return
	}
	r.failedCalls.Add(1)
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if len(r.errors) < 64 {
		r.errors = append(r.errors, CallError{API: api, Error: err.Error()})
	}
}

func (r *sandboxRun) acquireCallSlot() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	for {
		cur := r.callsUsed.Load()
		if int(cur) >= r.maxCalls {
			return fmt.Errorf("hub call budget exceeded (limit: %d)", r.maxCalls)
		}
		if r.callsUsed.CompareAndSwap(cur, cur+1) {
			return nil
		}
	}
}

func (r *sandboxRun) invoke(api string, params map[string]any) (any, error) {
	if !isKnownAPI(api) {
		err := fmt.Errorf("unknown read-only API %q", api)
		r.recordError(api, err)
		return nil, err
	}
	if err := r.acquireCallSlot(); err != nil {
		r.recordError(api, err)
		return nil, err
	}
	out, err := r.dispatch(api, params)
	if err != nil {
		r.recordError(api, err)
		return nil, err
	}
	plain, err := toPlainJSONValue(out)
	if err != nil {
		r.recordError(api, err)
		return nil, err
	}
	return plain, nil
}

func (r *sandboxRun) dispatch(api string, params map[string]any) (any, error) {
	if r.backend == nil {
		return nil, errors.New("hub backend is unavailable")
	}
	switch api {
	case "kb.search":
		var p wire.KBSearchParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Query) == "" {
			return nil, errors.New("kb.search requires a non-empty query")
		}
		return r.backend.KBSearch(r.ctx, p)

	case "kb.get":
		var p wire.KBGetParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.ID) == "" {
			return nil, errors.New("kb.get requires kind and id")
		}
		return r.backend.KBGet(r.ctx, p)

	case "kb.list":
		var p wire.KBListParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Kind) == "" {
			return nil, errors.New("kb.list requires kind")
		}
		return r.backend.KBList(r.ctx, p)

	case "kb.recent":
		var p wire.KBRecentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.Since) == "" {
			return nil, errors.New("kb.recent requires since (RFC 3339)")
		}
		return r.backend.KBRecent(r.ctx, p)

	case "kb.day":
		var p wire.KBDayParams
		if err := decodeParams(params, &p); err != nil {
			return nil, err
		}
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Day) == "" {
			return nil, errors.New("kb.day requires id and day (YYYY-MM-DD)")
		}
		return r.backend.KBDay(r.ctx, p)

	case "kb.owner":
		return r.backend.KBOwner(r.ctx)

	case "todos.list":
		var raw struct {
			Limit       int    `json:"limit"`
			Cursor      string `json:"cursor"`
			ClosedLimit int    `json:"closed_limit"`
		}
		if err := decodeParams(params, &raw); err != nil {
			return nil, err
		}
		return r.backend.ListTodos(r.ctx, ext.ListTodosOptions{
			Limit:       raw.Limit,
			Cursor:      raw.Cursor,
			ClosedLimit: raw.ClosedLimit,
		})

	case "todos.get":
		var raw struct {
			ID string `json:"id"`
		}
		if err := decodeParams(params, &raw); err != nil {
			return nil, err
		}
		if strings.TrimSpace(raw.ID) == "" {
			return nil, errors.New("todos.get requires id")
		}
		return r.backend.GetTodo(r.ctx, raw.ID)

	default:
		return nil, fmt.Errorf("unknown read-only API %q", api)
	}
}

func (r *sandboxRun) runBatch(tasks []batchTask) []batchItemResult {
	results := make([]batchItemResult, len(tasks))
	if len(tasks) == 0 {
		return results
	}
	sem := make(chan struct{}, MaxConcurrency)
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Add(1)
		go func(idx int, t batchTask) {
			defer wg.Done()
			api := strings.TrimSpace(t.API)
			params := t.Params
			if params == nil && t.Args != nil {
				params = t.Args
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-r.ctx.Done():
				err := r.ctx.Err()
				r.recordError(api, err)
				results[idx] = batchItemResult{OK: false, API: api, Error: err.Error()}
				return
			}

			data, err := r.invoke(api, params)
			if err != nil {
				results[idx] = batchItemResult{OK: false, API: api, Error: err.Error()}
				return
			}
			results[idx] = batchItemResult{OK: true, API: api, Data: data}
		}(i, task)
	}
	wg.Wait()
	return results
}

// executeSandbox runs req.Code inside a brand-new isolated goja runtime and
// returns a valid JSON payload bounded to req.MaxOutputBytes (default 8 KiB).
func executeSandbox(ctx context.Context, backend HubBackend, req ExecRequest) ([]byte, error) {
	start := time.Now()
	maxCalls := normalizeInt(req.MaxCalls, DefaultMaxCalls, 1, MaxCallsCap)
	maxOut := normalizeInt(req.MaxOutputBytes, DefaultMaxOutputBytes, MinOutputBytes, MaxOutputBytesCap)
	timeout := normalizeTimeout(req.TimeoutMS)

	code := strings.TrimSpace(req.Code)
	if code == "" {
		return marshalBounded(ExecResponse{
			OK:    false,
			Error: "code is required",
			Stats: ExecStats{MaxCalls: maxCalls, MaxOutputBytes: maxOut, DurationMS: time.Since(start).Milliseconds()},
		}, maxOut)
	}
	if len(req.Code) > MaxCodeBytes {
		return marshalBounded(ExecResponse{
			OK:    false,
			Error: fmt.Sprintf("code exceeds maximum size of %d bytes", MaxCodeBytes),
			Stats: ExecStats{MaxCalls: maxCalls, MaxOutputBytes: maxOut, DurationMS: time.Since(start).Milliseconds()},
		}, maxOut)
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	run := &sandboxRun{
		ctx:      execCtx,
		backend:  backend,
		maxCalls: maxCalls,
	}

	vm := goja.New()
	vm.SetMaxCallStackSize(MaxCallStackSize)

	// Expose only plain JSON-safe args and controlled read-only bindings.
	// No filesystem, network, env, process, or module loader exists in this VM.
	argsVal := any(map[string]any{})
	if req.Args != nil {
		if plainArgs, err := toPlainJSONValue(req.Args); err == nil {
			argsVal = plainArgs
		}
	}
	_ = vm.Set("args", argsVal)

	bindDirect := func(api string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			params, err := extractCallParams(api, call.Arguments)
			if err != nil {
				run.recordError(api, err)
				panic(vm.NewGoError(err))
			}
			res, err := run.invoke(api, params)
			if err != nil {
				panic(vm.NewGoError(err))
			}
			return vm.ToValue(res)
		}
	}

	kbObj := vm.NewObject()
	_ = kbObj.Set("search", bindDirect("kb.search"))
	_ = kbObj.Set("get", bindDirect("kb.get"))
	_ = kbObj.Set("list", bindDirect("kb.list"))
	_ = kbObj.Set("recent", bindDirect("kb.recent"))
	_ = kbObj.Set("day", bindDirect("kb.day"))
	_ = kbObj.Set("owner", bindDirect("kb.owner"))
	_ = vm.Set("kb", kbObj)

	todosObj := vm.NewObject()
	_ = todosObj.Set("list", bindDirect("todos.list"))
	_ = todosObj.Set("get", bindDirect("todos.get"))
	_ = vm.Set("todos", todosObj)

	batchFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
			return vm.ToValue([]any{})
		}
		tasks, err := decodeBatchTasks(call.Arguments[0].Export())
		if err != nil {
			panic(vm.NewGoError(err))
		}
		res := run.runBatch(tasks)
		plain, err := toPlainJSONValue(res)
		if err != nil {
			panic(vm.NewGoError(err))
		}
		return vm.ToValue(plain)
	}
	_ = vm.Set("batch", batchFn)
	_ = vm.Set("parallel", batchFn)

	done := make(chan struct{})
	go func() {
		select {
		case <-execCtx.Done():
			vm.Interrupt(errExecTimeout)
		case <-done:
		}
	}()

	wrapped := "(async function() {\n\"use strict\";\n" + req.Code + "\n})()"
	val, runErr := vm.RunString(wrapped)
	close(done)

	resp := ExecResponse{
		OK: true,
		Stats: ExecStats{
			Calls:          int(run.callsUsed.Load()),
			FailedCalls:    int(run.failedCalls.Load()),
			DurationMS:     time.Since(start).Milliseconds(),
			MaxCalls:       maxCalls,
			MaxOutputBytes: maxOut,
		},
	}

	run.errMu.Lock()
	if len(run.errors) > 0 {
		resp.Errors = append([]CallError(nil), run.errors...)
	}
	run.errMu.Unlock()

	if runErr != nil {
		resp.OK = false
		resp.Error = formatRunError(runErr, execCtx)
		return marshalBounded(resp, maxOut)
	}

	exported := val.Export()
	if p, ok := exported.(*goja.Promise); ok {
		switch p.State() {
		case goja.PromiseStateFulfilled:
			exported = p.Result().Export()
		case goja.PromiseStateRejected:
			resp.OK = false
			resp.Error = fmt.Sprintf("script rejected: %v", p.Result().String())
			return marshalBounded(resp, maxOut)
		default:
			resp.OK = false
			resp.Error = "script returned an unsettled promise"
			return marshalBounded(resp, maxOut)
		}
	}

	plainResult, err := toPlainJSONValue(exported)
	if err != nil {
		resp.OK = false
		resp.Error = fmt.Sprintf("script result is not JSON-serializable: %v", err)
		return marshalBounded(resp, maxOut)
	}
	resp.Result = plainResult
	return marshalBounded(resp, maxOut)
}

func formatRunError(err error, execCtx context.Context) string {
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
			return "execution timed out"
		}
		if errors.Is(execCtx.Err(), context.Canceled) {
			return "execution cancelled"
		}
		return fmt.Sprintf("execution interrupted: %v", interrupted.Value())
	}
	return err.Error()
}

func extractCallParams(api string, args []goja.Value) (map[string]any, error) {
	if len(args) == 0 || goja.IsUndefined(args[0]) || goja.IsNull(args[0]) {
		return map[string]any{}, nil
	}
	exp := args[0].Export()
	// Convenience shorthand: todos.get("todo_123") or kb.search("release").
	if s, ok := exp.(string); ok {
		switch api {
		case "todos.get":
			return map[string]any{"id": s}, nil
		case "kb.search":
			return map[string]any{"query": s}, nil
		}
	}
	m, ok := exp.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s expects an object parameter", api)
	}
	return m, nil
}

func decodeBatchTasks(exported any) ([]batchTask, error) {
	raw, err := json.Marshal(exported)
	if err != nil {
		return nil, fmt.Errorf("batch tasks must be an array of {api, params}: %w", err)
	}
	var tasks []batchTask
	if err := json.Unmarshal(raw, &tasks); err != nil {
		return nil, fmt.Errorf("batch tasks must be an array of {api, params}: %w", err)
	}
	return tasks, nil
}

func decodeParams(params map[string]any, dst any) error {
	if len(params) == 0 {
		return nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func toPlainJSONValue(v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeInt(val, def, minVal, maxVal int) int {
	if val <= 0 {
		return def
	}
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}

func normalizeTimeout(ms int) time.Duration {
	if ms <= 0 {
		return DefaultTimeout
	}
	d := time.Duration(ms) * time.Millisecond
	if d < MinTimeout {
		return MinTimeout
	}
	if d > MaxTimeout {
		return MaxTimeout
	}
	return d
}
