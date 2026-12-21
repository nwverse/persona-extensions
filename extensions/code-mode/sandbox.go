package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"strconv"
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
	MaxBatchTasks         = 32
	MaxConcurrency        = 6
	DefaultMaxOutputBytes = 8192
	MinOutputBytes        = 512
	MaxOutputBytesCap     = 8192
	MaxCodeBytes          = 64 * 1024
	MaxArgsBytes          = 64 * 1024
	MaxCallStackSize      = 256

	// Bounded JS-to-Go export limits to prevent sparse-array allocation or
	// unbounded object traversal inside the in-process VM.
	MaxExportDepth       = 16
	MaxExportElements    = 2000
	MaxExportTotalNodes  = 10000
	MaxExportStringBytes = 256 * 1024
	MaxExportTotalBytes  = 1024 * 1024
)

var (
	errExecTimeout = errors.New("execution timed out or cancelled")
	byteSliceType  = reflect.TypeOf([]byte(nil))
	timeType       = reflect.TypeOf(time.Time{})
)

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
	Code  string `json:"code,omitempty"`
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

func (r *sandboxRun) recordError(api, code, msg string) {
	if msg == "" {
		return
	}
	r.failedCalls.Add(1)
	r.errMu.Lock()
	defer r.errMu.Unlock()
	if len(r.errors) < 64 {
		r.errors = append(r.errors, CallError{API: api, Code: code, Error: msg})
	}
}

func (r *sandboxRun) acquireCallSlot() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	for {
		cur := r.callsUsed.Load()
		if int(cur) >= r.maxCalls {
			return &sanitizedErr{code: "budget_exceeded", msg: fmt.Sprintf("hub call budget exceeded (limit: %d)", r.maxCalls)}
		}
		if r.callsUsed.CompareAndSwap(cur, cur+1) {
			return nil
		}
	}
}

type sanitizedErr struct {
	code string
	msg  string
}

func (e *sanitizedErr) Error() string { return e.msg }

func sanitizePublicText(s, fallback string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "://") || strings.Contains(s, "\n") || strings.Contains(s, "\r") {
		return fallback
	}
	return truncateUTF8(s, maxRunes)
}

// sanitizeError maps backend/transport errors to whitelisted error codes and
// controlled messages. Unknown Go/network/URL errors never leak raw err.Error()
// strings (which may contain internal URLs, host addresses, or stack details).
func sanitizeError(err error) (code, msg string) {
	if err == nil {
		return "", ""
	}
	var se *sanitizedErr
	if errors.As(err, &se) {
		return se.code, truncateUTF8(se.msg, 200)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout", "request timed out"
	}
	if errors.Is(err, context.Canceled) {
		return "cancelled", "request cancelled"
	}
	var httpErr *ext.HubHTTPError
	if errors.As(err, &httpErr) {
		fallbackCode := fmt.Sprintf("http_%d", httpErr.StatusCode)
		if httpErr.StatusCode <= 0 {
			fallbackCode = "hub_http_error"
		}
		c := sanitizePublicText(httpErr.Code, fallbackCode, 64)
		fallbackMsg := http.StatusText(httpErr.StatusCode)
		if fallbackMsg == "" {
			fallbackMsg = "hub HTTP request failed"
		}
		m := sanitizePublicText(httpErr.Message, fallbackMsg, 200)
		return c, m
	}
	var rpcErr *ext.Error
	if errors.As(err, &rpcErr) {
		c := sanitizePublicText(rpcErr.Code, "hub_error", 64)
		m := sanitizePublicText(rpcErr.Message, c, 200)
		return c, m
	}
	return "hub_transport_error", "hub request failed"
}

func newJSError(vm *goja.Runtime, code, msg string) *goja.Object {
	if ctor, ok := goja.AssertConstructor(vm.Get("Error")); ok {
		if obj, err := ctor(nil, vm.ToValue(msg)); err == nil && obj != nil {
			_ = obj.Set("code", code)
			return obj
		}
	}
	obj := vm.NewObject()
	_ = obj.Set("name", "Error")
	_ = obj.Set("message", msg)
	_ = obj.Set("code", code)
	return obj
}

func (r *sandboxRun) invoke(api string, params map[string]any) (any, string, string) {
	if !isKnownAPI(api) {
		code, msg := "unknown_api", fmt.Sprintf("unknown read-only API %q", api)
		r.recordError(api, code, msg)
		return nil, code, msg
	}
	if err := r.acquireCallSlot(); err != nil {
		code, msg := sanitizeError(err)
		r.recordError(api, code, msg)
		return nil, code, msg
	}
	out, err := r.dispatch(api, params)
	if err != nil {
		code, msg := sanitizeError(err)
		r.recordError(api, code, msg)
		return nil, code, msg
	}
	plain, err := toPlainJSONValue(out)
	if err != nil {
		code, msg := "encode_error", "failed to decode hub response"
		r.recordError(api, code, msg)
		return nil, code, msg
	}
	return plain, "", ""
}

func (r *sandboxRun) dispatch(api string, params map[string]any) (any, error) {
	if r.backend == nil {
		return nil, &sanitizedErr{code: "unavailable", msg: "hub backend is unavailable"}
	}
	switch api {
	case "kb.search":
		var p wire.KBSearchParams
		if err := decodeParams(params, &p); err != nil {
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid kb.search params"}
		}
		if strings.TrimSpace(p.Query) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "kb.search requires a non-empty query"}
		}
		return r.backend.KBSearch(r.ctx, p)

	case "kb.get":
		var p wire.KBGetParams
		if err := decodeParams(params, &p); err != nil {
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid kb.get params"}
		}
		if strings.TrimSpace(p.Kind) == "" || strings.TrimSpace(p.ID) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "kb.get requires kind and id"}
		}
		return r.backend.KBGet(r.ctx, p)

	case "kb.list":
		var p wire.KBListParams
		if err := decodeParams(params, &p); err != nil {
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid kb.list params"}
		}
		if strings.TrimSpace(p.Kind) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "kb.list requires kind"}
		}
		return r.backend.KBList(r.ctx, p)

	case "kb.recent":
		var p wire.KBRecentParams
		if err := decodeParams(params, &p); err != nil {
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid kb.recent params"}
		}
		if strings.TrimSpace(p.Since) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "kb.recent requires since (RFC 3339)"}
		}
		return r.backend.KBRecent(r.ctx, p)

	case "kb.day":
		var p wire.KBDayParams
		if err := decodeParams(params, &p); err != nil {
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid kb.day params"}
		}
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Day) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "kb.day requires id and day (YYYY-MM-DD)"}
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
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid todos.list params"}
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
			return nil, &sanitizedErr{code: "invalid_params", msg: "invalid todos.get params"}
		}
		if strings.TrimSpace(raw.ID) == "" {
			return nil, &sanitizedErr{code: "invalid_params", msg: "todos.get requires id"}
		}
		return r.backend.GetTodo(r.ctx, raw.ID)

	default:
		return nil, &sanitizedErr{code: "unknown_api", msg: fmt.Sprintf("unknown read-only API %q", api)}
	}
}

// runBatch executes up to MaxBatchTasks items using a fixed worker pool of at
// most MaxConcurrency goroutines. Workers stop pulling new tasks as soon as
// ctx is cancelled or the Hub call budget is exhausted.
func (r *sandboxRun) runBatch(tasks []batchTask) []batchItemResult {
	n := len(tasks)
	results := make([]batchItemResult, n)
	if n == 0 {
		return results
	}

	var next atomic.Int64
	workers := min(n, MaxConcurrency)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if err := r.ctx.Err(); err != nil {
					return
				}
				if int(r.callsUsed.Load()) >= r.maxCalls {
					return
				}
				idx := int(next.Add(1) - 1)
				if idx >= n {
					return
				}
				t := tasks[idx]
				api := strings.TrimSpace(t.API)
				params := t.Params
				if params == nil && t.Args != nil {
					params = t.Args
				}
				data, code, errMsg := r.invoke(api, params)
				if errMsg != "" {
					results[idx] = batchItemResult{OK: false, API: api, Code: code, Error: errMsg}
				} else {
					results[idx] = batchItemResult{OK: true, API: api, Data: data}
				}
			}
		}()
	}
	wg.Wait()

	for i := range results {
		if results[i].API != "" || results[i].OK || results[i].Error != "" {
			continue
		}
		api := strings.TrimSpace(tasks[i].API)
		if err := r.ctx.Err(); err != nil {
			code, msg := sanitizeError(err)
			r.recordError(api, code, msg)
			results[i] = batchItemResult{OK: false, API: api, Code: code, Error: msg}
			continue
		}
		code := "budget_exceeded"
		msg := fmt.Sprintf("hub call budget exceeded (limit: %d)", r.maxCalls)
		r.recordError(api, code, msg)
		results[i] = batchItemResult{OK: false, API: api, Code: code, Error: msg}
	}
	return results
}

type pristineBuiltins struct {
	setProto      *goja.Object
	setSizeGetter goja.Callable
	setForEach    goja.Callable
	mapProto      *goja.Object
	mapSizeGetter goja.Callable
	mapForEach    goja.Callable
	byteLenGetter goja.Callable
}

func capturePristineBuiltins(vm *goja.Runtime) *pristineBuiltins {
	b := &pristineBuiltins{}
	if vm == nil {
		return b
	}
	getProto := func(name string) *goja.Object {
		ctor := vm.Get(name)
		if ctor == nil || goja.IsUndefined(ctor) || goja.IsNull(ctor) {
			return nil
		}
		p := ctor.ToObject(vm).Get("prototype")
		if p == nil || goja.IsUndefined(p) || goja.IsNull(p) {
			return nil
		}
		obj, _ := p.(*goja.Object)
		return obj
	}
	getPropGetter := func(proto *goja.Object, prop string) goja.Callable {
		if proto == nil {
			return nil
		}
		objCtor := vm.Get("Object")
		if objCtor == nil || goja.IsUndefined(objCtor) {
			return nil
		}
		getOwnDesc, ok := goja.AssertFunction(objCtor.ToObject(vm).Get("getOwnPropertyDescriptor"))
		if !ok {
			return nil
		}
		desc, err := getOwnDesc(goja.Undefined(), proto, vm.ToValue(prop))
		if err != nil || desc == nil || goja.IsUndefined(desc) || goja.IsNull(desc) {
			return nil
		}
		fn, _ := goja.AssertFunction(desc.ToObject(vm).Get("get"))
		return fn
	}

	b.setProto = getProto("Set")
	if b.setProto != nil {
		b.setSizeGetter = getPropGetter(b.setProto, "size")
		b.setForEach, _ = goja.AssertFunction(b.setProto.Get("forEach"))
	}
	b.mapProto = getProto("Map")
	if b.mapProto != nil {
		b.mapSizeGetter = getPropGetter(b.mapProto, "size")
		b.mapForEach, _ = goja.AssertFunction(b.mapProto.Get("forEach"))
	}
	if u8Proto := getProto("Uint8Array"); u8Proto != nil {
		if typedArrayProto := u8Proto.Prototype(); typedArrayProto != nil {
			b.byteLenGetter = getPropGetter(typedArrayProto, "byteLength")
		}
	}
	return b
}

func hasPrototype(obj, target *goja.Object) bool {
	if obj == nil || target == nil {
		return false
	}
	for p, depth := obj.Prototype(), 0; p != nil && depth < MaxExportDepth; p, depth = p.Prototype(), depth+1 {
		if p == target {
			return true
		}
	}
	return false
}

type exportBudget struct {
	ctx        context.Context
	nodes      int
	totalBytes int
	visited    map[*goja.Object]bool
	builtins   *pristineBuiltins
}

func newExportBudget(ctx context.Context, builtins *pristineBuiltins) *exportBudget {
	return &exportBudget{
		ctx:      ctx,
		visited:  map[*goja.Object]bool{},
		builtins: builtins,
	}
}

// exportBounded converts a goja.Value into plain JSON-safe Go values under
// strict depth, container-length, node-count, and byte-size limits without
// calling goja's unbounded Object.Export on arbitrary objects or arrays.
func exportBounded(vm *goja.Runtime, v goja.Value, depth int, b *exportBudget) (any, error) {
	if b.ctx != nil {
		if err := b.ctx.Err(); err != nil {
			return nil, err
		}
	}
	if depth > MaxExportDepth {
		return nil, fmt.Errorf("result nesting exceeds maximum depth (%d)", MaxExportDepth)
	}
	b.nodes++
	if b.nodes > MaxExportTotalNodes {
		return nil, fmt.Errorf("result exceeds maximum node count (%d)", MaxExportTotalNodes)
	}
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}

	switch x := v.(type) {
	case *goja.Object:
		if b.visited[x] {
			return nil, errors.New("result contains a circular reference")
		}
		b.visited[x] = true
		defer delete(b.visited, x)

		switch {
		case x.ClassName() == "Array":
			lenVal := x.Get("length")
			if lenVal == nil || goja.IsUndefined(lenVal) {
				return []any{}, nil
			}
			n := lenVal.ToInteger()
			if n < 0 || n > MaxExportElements {
				return nil, fmt.Errorf("array length %d exceeds maximum (%d)", n, MaxExportElements)
			}
			out := make([]any, n)
			for i := int64(0); i < n; i++ {
				if b.ctx != nil {
					if err := b.ctx.Err(); err != nil {
						return nil, err
					}
				}
				elem, err := exportBounded(vm, x.Get(strconv.FormatInt(i, 10)), depth+1, b)
				if err != nil {
					return nil, err
				}
				out[i] = elem
			}
			return out, nil

		case x.ExportType() == timeType:
			// Native goja Date only (ExportType == time.Time); Object.create(Date.prototype)
			// does not match and falls through to bounded plain-object traversal.
			if t, ok := x.Export().(time.Time); ok {
				if t.IsZero() {
					return nil, nil
				}
				s := t.Format(time.RFC3339Nano)
				b.totalBytes += len(s)
				if b.totalBytes > MaxExportTotalBytes {
					return nil, fmt.Errorf("result exceeds maximum export size (%d bytes)", MaxExportTotalBytes)
				}
				return s, nil
			}
			return nil, errors.New("invalid Date value in result")

		case b.builtins != nil && hasPrototype(x, b.builtins.setProto) && b.builtins.setSizeGetter != nil && b.builtins.setForEach != nil:
			sizeVal, err := b.builtins.setSizeGetter(x)
			if err == nil && sizeVal != nil && !goja.IsUndefined(sizeVal) {
				size := sizeVal.ToInteger()
				if size < 0 || size > MaxExportElements {
					return nil, fmt.Errorf("Set size %d exceeds maximum (%d)", size, MaxExportElements)
				}
				out := make([]any, 0, size)
				var iterErr error
				cb := vm.ToValue(func(call goja.FunctionCall) goja.Value {
					if iterErr != nil {
						return goja.Undefined()
					}
					if len(out) >= MaxExportElements {
						iterErr = fmt.Errorf("Set size exceeds maximum (%d)", MaxExportElements)
						return goja.Undefined()
					}
					var elemVal goja.Value
					if len(call.Arguments) > 0 {
						elemVal = call.Arguments[0]
					}
					elem, err := exportBounded(vm, elemVal, depth+1, b)
					if err != nil {
						iterErr = err
						return goja.Undefined()
					}
					out = append(out, elem)
					return goja.Undefined()
				})
				if _, err := b.builtins.setForEach(x, cb); err != nil {
					return nil, err
				}
				if iterErr != nil {
					return nil, iterErr
				}
				return out, nil
			}

		case b.builtins != nil && hasPrototype(x, b.builtins.mapProto) && b.builtins.mapSizeGetter != nil && b.builtins.mapForEach != nil:
			sizeVal, err := b.builtins.mapSizeGetter(x)
			if err == nil && sizeVal != nil && !goja.IsUndefined(sizeVal) {
				size := sizeVal.ToInteger()
				if size < 0 || size > MaxExportElements {
					return nil, fmt.Errorf("Map size %d exceeds maximum (%d)", size, MaxExportElements)
				}
				out := make([]any, 0, size)
				var iterErr error
				cb := vm.ToValue(func(call goja.FunctionCall) goja.Value {
					if iterErr != nil {
						return goja.Undefined()
					}
					if len(out) >= MaxExportElements {
						iterErr = fmt.Errorf("Map size exceeds maximum (%d)", MaxExportElements)
						return goja.Undefined()
					}
					var valArg, keyArg goja.Value
					if len(call.Arguments) > 0 {
						valArg = call.Arguments[0]
					}
					if len(call.Arguments) > 1 {
						keyArg = call.Arguments[1]
					}
					ek, err := exportBounded(vm, keyArg, depth+1, b)
					if err != nil {
						iterErr = err
						return goja.Undefined()
					}
					ev, err := exportBounded(vm, valArg, depth+1, b)
					if err != nil {
						iterErr = err
						return goja.Undefined()
					}
					out = append(out, []any{ek, ev})
					return goja.Undefined()
				})
				if _, err := b.builtins.mapForEach(x, cb); err != nil {
					return nil, err
				}
				if iterErr != nil {
					return nil, iterErr
				}
				return out, nil
			}

		case x.ExportType() == byteSliceType:
			return exportUint8Array(x, b)
		}

		keys := x.Keys()
		if len(keys) > MaxExportElements {
			return nil, fmt.Errorf("object key count %d exceeds maximum (%d)", len(keys), MaxExportElements)
		}
		out := make(map[string]any, len(keys))
		for _, k := range keys {
			if b.ctx != nil {
				if err := b.ctx.Err(); err != nil {
					return nil, err
				}
			}
			b.totalBytes += len(k)
			if b.totalBytes > MaxExportTotalBytes {
				return nil, fmt.Errorf("result exceeds maximum export size (%d bytes)", MaxExportTotalBytes)
			}
			val, err := exportBounded(vm, x.Get(k), depth+1, b)
			if err != nil {
				return nil, err
			}
			out[k] = val
		}
		return out, nil

	default:
		exp := v.Export()
		switch prim := exp.(type) {
		case nil, bool:
			return prim, nil
		case int64:
			return prim, nil
		case float64:
			if math.IsNaN(prim) || math.IsInf(prim, 0) {
				return nil, errors.New("result contains non-finite number (NaN/Infinity)")
			}
			return prim, nil
		case string:
			if len(prim) > MaxExportStringBytes {
				return nil, fmt.Errorf("string length %d exceeds maximum (%d bytes)", len(prim), MaxExportStringBytes)
			}
			b.totalBytes += len(prim)
			if b.totalBytes > MaxExportTotalBytes {
				return nil, fmt.Errorf("result exceeds maximum export size (%d bytes)", MaxExportTotalBytes)
			}
			return prim, nil
		default:
			return nil, fmt.Errorf("unsupported value type %T in result", exp)
		}
	}
}

func exportUint8Array(x *goja.Object, b *exportBudget) (any, error) {
	if b.builtins == nil || b.builtins.byteLenGetter == nil {
		return nil, errors.New("Uint8Array byteLength getter unavailable")
	}
	lenVal, err := b.builtins.byteLenGetter(x)
	if err != nil || lenVal == nil || goja.IsUndefined(lenVal) {
		return nil, errors.New("invalid Uint8Array in result")
	}
	byteLen := lenVal.ToInteger()
	if byteLen < 0 || byteLen > MaxExportStringBytes || base64.StdEncoding.EncodedLen(int(byteLen)) > MaxExportStringBytes {
		return nil, fmt.Errorf("Uint8Array base64 length exceeds maximum (%d bytes)", MaxExportStringBytes)
	}
	raw, ok := x.Export().([]byte)
	if !ok {
		return nil, errors.New("invalid Uint8Array backing buffer")
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	b.totalBytes += len(encoded)
	if b.totalBytes > MaxExportTotalBytes {
		return nil, fmt.Errorf("result exceeds maximum export size (%d bytes)", MaxExportTotalBytes)
	}
	return encoded, nil
}

// safeRejectionMessage returns a bounded rejection message using an explicit
// primitive whitelist (null/undefined/bool/number/bounded string) without ever
// calling String() on Symbol, BigInt, or JS objects.
func safeRejectionMessage(v goja.Value) string {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return "unknown error"
	}
	if _, isObj := v.(*goja.Object); isObj {
		return "promise rejected"
	}
	if _, isSym := v.(*goja.Symbol); isSym {
		return "promise rejected (symbol)"
	}
	if goja.IsBigInt(v) {
		return "promise rejected (bigint)"
	}
	if s, ok := v.(interface{ Length() int }); ok {
		if s.Length() > 512 {
			return "promise rejected (string exceeds 512 chars)"
		}
		return truncateUTF8(v.String(), 240)
	}
	switch exp := v.Export().(type) {
	case bool, int64, float64:
		return fmt.Sprintf("%v", exp)
	}
	return "promise rejected"
}

// executeSandbox runs req.Code inside a fresh in-process goja runtime and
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

	argsJSON := "{}"
	if req.Args != nil {
		rawArgs, err := json.Marshal(req.Args)
		if err != nil {
			return marshalBounded(ExecResponse{
				OK:    false,
				Error: "args must be valid JSON",
				Stats: ExecStats{MaxCalls: maxCalls, MaxOutputBytes: maxOut, DurationMS: time.Since(start).Milliseconds()},
			}, maxOut)
		}
		if len(rawArgs) > MaxArgsBytes {
			return marshalBounded(ExecResponse{
				OK:    false,
				Error: fmt.Sprintf("args exceed maximum size of %d bytes", MaxArgsBytes),
				Stats: ExecStats{MaxCalls: maxCalls, MaxOutputBytes: maxOut, DurationMS: time.Since(start).Milliseconds()},
			}, maxOut)
		}
		argsJSON = string(rawArgs)
	}

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	run := &sandboxRun{
		ctx:      execCtx,
		backend:  backend,
		maxCalls: maxCalls,
	}

	resultVal, execErr := runInVM(execCtx, run, argsJSON, req.Code)

	resp := ExecResponse{
		OK: execErr == nil,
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

	if execErr != nil {
		resp.Error = execErr.Error()
		return marshalBounded(resp, maxOut)
	}
	resp.Result = resultVal
	return marshalBounded(resp, maxOut)
}

// runInVM creates a fresh goja VM, keeps the cooperative timeout watchdog and
// panic recovery active across script execution, Promise resolution, error
// extraction, and bounded result export, and stops the watchdog only after the
// last VM touch completes. The recover() path never invokes any user JS code.
func runInVM(execCtx context.Context, run *sandboxRun, argsJSON string, code string) (result any, retErr error) {
	vm := goja.New()
	vm.SetMaxCallStackSize(MaxCallStackSize)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-execCtx.Done():
			vm.Interrupt(errExecTimeout)
		case <-done:
		}
	}()

	// Never invoke any JS accessor, Error(), String(), or Export() on recovered
	// values: classify strictly by Go context/type and return a fixed Go message.
	defer func() {
		if r := recover(); r != nil {
			if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				retErr = errors.New("execution timed out")
				return
			}
			if errors.Is(execCtx.Err(), context.Canceled) {
				retErr = errors.New("execution cancelled")
				return
			}
			if _, ok := r.(*goja.InterruptedError); ok {
				retErr = errors.New("execution interrupted")
				return
			}
			if _, ok := r.(*goja.Exception); ok {
				retErr = errors.New("script threw an exception")
				return
			}
			retErr = errors.New("script execution panic recovered")
		}
	}()

	// Capture pristine built-in prototypes and methods before any user code runs.
	builtins := capturePristineBuiltins(vm)

	// Parse args as pure native JS values via JSON.parse, deep-freeze them,
	// and bind `args` as non-writable and non-configurable on the global object.
	parseFn, ok := goja.AssertFunction(vm.Get("JSON").ToObject(vm).Get("parse"))
	if !ok {
		return nil, errors.New("JSON.parse unavailable in VM")
	}
	argsJS, err := parseFn(goja.Undefined(), vm.ToValue(argsJSON))
	if err != nil {
		return nil, errors.New(formatRunError(err, execCtx))
	}
	_ = vm.GlobalObject().DefineDataProperty("args", argsJS, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
	if _, err := vm.RunString(`(function deepFreeze(o) {
		if (o && typeof o === "object" && !Object.isFrozen(o)) {
			Object.freeze(o);
			for (const k of Object.keys(o)) { deepFreeze(o[k]); }
		}
	})(args);`); err != nil {
		return nil, errors.New(formatRunError(err, execCtx))
	}

	bindDirect := func(api string) func(goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			params, err := extractCallParams(execCtx, vm, builtins, api, call.Arguments)
			if err != nil {
				code, msg := sanitizeError(err)
				run.recordError(api, code, msg)
				panic(newJSError(vm, code, msg))
			}
			res, errCode, errMsg := run.invoke(api, params)
			if errMsg != "" {
				panic(newJSError(vm, errCode, errMsg))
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
		tasks, err := decodeBatchTasks(execCtx, vm, builtins, call.Arguments[0])
		if err != nil {
			code, msg := sanitizeError(err)
			panic(newJSError(vm, code, msg))
		}
		res := run.runBatch(tasks)
		plain, err := toPlainJSONValue(res)
		if err != nil {
			panic(newJSError(vm, "encode_error", "failed to encode batch result"))
		}
		return vm.ToValue(plain)
	}
	_ = vm.Set("batch", batchFn)
	_ = vm.Set("parallel", batchFn)

	wrapped := "(async function() {\n\"use strict\";\n" + code + "\n})()"
	val, runErr := vm.RunString(wrapped)
	if runErr != nil {
		return nil, errors.New(formatRunError(runErr, execCtx))
	}

	targetVal := val
	if val != nil && !goja.IsUndefined(val) && !goja.IsNull(val) {
		if p, ok := val.Export().(*goja.Promise); ok {
			switch p.State() {
			case goja.PromiseStateFulfilled:
				targetVal = p.Result()
			case goja.PromiseStateRejected:
				return nil, fmt.Errorf("script rejected: %s", safeRejectionMessage(p.Result()))
			default:
				return nil, errors.New("script returned an unsettled promise")
			}
		}
	}

	budget := newExportBudget(execCtx, builtins)
	exported, err := exportBounded(vm, targetVal, 0, budget)
	if err != nil {
		return nil, errors.New(formatRunError(err, execCtx))
	}
	return exported, nil
}

func formatRunError(err error, execCtx context.Context) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return "execution timed out"
	}
	if errors.Is(err, context.Canceled) || errors.Is(execCtx.Err(), context.Canceled) {
		return "execution cancelled"
	}
	var interrupted *goja.InterruptedError
	if errors.As(err, &interrupted) {
		return "execution interrupted"
	}
	var jsEx *goja.Exception
	if errors.As(err, &jsEx) {
		return safeRejectionMessage(jsEx.Value())
	}
	return truncateUTF8(err.Error(), 240)
}

func extractCallParams(ctx context.Context, vm *goja.Runtime, builtins *pristineBuiltins, api string, args []goja.Value) (map[string]any, error) {
	if len(args) == 0 || goja.IsUndefined(args[0]) || goja.IsNull(args[0]) {
		return map[string]any{}, nil
	}
	exp, err := exportBounded(vm, args[0], 0, newExportBudget(ctx, builtins))
	if err != nil {
		return nil, &sanitizedErr{code: "invalid_params", msg: err.Error()}
	}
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
		return nil, &sanitizedErr{code: "invalid_params", msg: fmt.Sprintf("%s expects an object parameter", api)}
	}
	return m, nil
}

func decodeBatchTasks(ctx context.Context, vm *goja.Runtime, builtins *pristineBuiltins, v goja.Value) ([]batchTask, error) {
	obj, ok := v.(*goja.Object)
	if !ok || obj.ClassName() != "Array" {
		return nil, &sanitizedErr{code: "invalid_params", msg: "batch tasks must be an array of {api, params}"}
	}
	lenVal := obj.Get("length")
	if lenVal == nil || goja.IsUndefined(lenVal) {
		return []batchTask{}, nil
	}
	n := lenVal.ToInteger()
	if n < 0 || n > MaxBatchTasks {
		return nil, &sanitizedErr{
			code: "batch_limit_exceeded",
			msg:  fmt.Sprintf("batch length %d exceeds maximum (%d)", n, MaxBatchTasks),
		}
	}
	exp, err := exportBounded(vm, v, 0, newExportBudget(ctx, builtins))
	if err != nil {
		return nil, &sanitizedErr{code: "invalid_params", msg: err.Error()}
	}
	raw, err := json.Marshal(exp)
	if err != nil {
		return nil, &sanitizedErr{code: "invalid_params", msg: "batch tasks must be an array of {api, params}"}
	}
	var tasks []batchTask
	if err := json.Unmarshal(raw, &tasks); err != nil {
		return nil, &sanitizedErr{code: "invalid_params", msg: "batch tasks must be an array of {api, params}"}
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
