// Package pressure makes background work give way to the host's foreground: it reads the hub's advised pressure
// tier (the read-only Host RPC host.pressure) and, at the safe points of a pass, slows it down or parks it until
// the host has room again. A wait too long to sit out in place suspends the pass, to be run again later.
//
// Reading fails open: a hub without the method, a failed or slow call and a tier this build does not know all read
// as L0, so a pass never stops because the pressure could not be read.
package pressure

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

// Method is the Host RPC that answers the current pressure.
const Method = "host.pressure"

// Tier is the hub's advised level; the hub debounces it, so it is taken as it comes.
type Tier int

const (
	L0 Tier = iota // normal
	L1             // light pressure: fewer model calls at once, longer gaps
	L2             // high pressure: batch reading, new model calls and batch writes wait
)

func (t Tier) String() string {
	switch t {
	case L1:
		return "L1"
	case L2:
		return "L2"
	}
	return "L0"
}

// Snapshot is the answer of host.pressure as the hub sends it. Every number is decoded as a float so that a
// ratio where a count was expected (or the reverse) never turns a good answer into a decode error.
type Snapshot struct {
	Tier                     string   `json:"tier"`
	Reasons                  []string `json:"reasons"`
	ForegroundActive         float64  `json:"foreground_active"`
	DBFgWaiting              float64  `json:"db_fg_waiting"`
	DBFgUtilization          float64  `json:"db_fg_utilization"`
	ManagerMemBytes          float64  `json:"manager_mem_bytes"`
	ManagerMemSoftLimitBytes float64  `json:"manager_mem_soft_limit_bytes"`
	ManagerMemRatio          float64  `json:"manager_mem_ratio"`
	IOSomeAvg10              float64  `json:"io_some_avg10"`
	IOFullAvg10              float64  `json:"io_full_avg10"`
	CPUSomeAvg10             float64  `json:"cpu_some_avg10"`
	LoadPerCPU               float64  `json:"load_per_cpu"`
	RetryAfterMS             float64  `json:"retry_after_ms"`
}

// Reading is what a pass acts on. The zero value is L0.
type Reading struct {
	Tier       Tier
	Reasons    []string
	RetryAfter time.Duration // the hub's hint; 0: none
}

// Source gives the current reading. It never fails: what cannot be read is L0.
type Source interface {
	Read(ctx context.Context) Reading
}

// CallFunc is the hub's RPC (ext.Hub.Call).
type CallFunc func(ctx context.Context, method string, params, out any) error

// Defaults of a Client.
const (
	DefaultTTL      = 1500 * time.Millisecond // a reading is reused this long
	DefaultTimeout  = time.Second             // a slower answer reads as L0
	DefaultCooldown = 5 * time.Minute         // a hub without the method is asked again only after this
)

// Bounds on what is kept of an answer.
const (
	maxReasons      = 8
	maxReasonBytes  = 32
	maxRetryAfterMS = float64(time.Hour / time.Millisecond)
)

// Client reads host.pressure with a short cache; concurrent readers share one call. Safe for concurrent use.
type Client struct {
	Call     CallFunc
	Logf     func(format string, args ...any)
	Now      func() time.Time
	TTL      time.Duration // ≤0: DefaultTTL
	Timeout  time.Duration // ≤0: DefaultTimeout
	Cooldown time.Duration // ≤0: DefaultCooldown

	mu          sync.Mutex
	last        Reading
	lastAt      time.Time
	unsupported time.Time // no call before this: the hub does not have the method
	quiet       time.Time // no failure log before this
	inflight    *flight
}

type flight struct {
	done    chan struct{}
	reading Reading
}

// NewClient is a client over the hub's RPC with the defaults.
func NewClient(call CallFunc, logf func(format string, args ...any)) *Client {
	return &Client{Call: call, Logf: logf}
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// Peek is the cached reading without a call; fresh is false when Read would have to ask the hub.
func (c *Client) Peek() (r Reading, fresh bool) {
	if c == nil || c.Call == nil {
		return Reading{}, true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if now.Before(c.unsupported) {
		return Reading{}, true
	}
	if !c.lastAt.IsZero() && now.Sub(c.lastAt) < orDefault(c.TTL, DefaultTTL) {
		return c.last, true
	}
	return Reading{}, false
}

// Read answers from the cache or asks the hub once for everyone waiting. A done ctx returns L0 at once.
func (c *Client) Read(ctx context.Context) Reading {
	if c == nil || c.Call == nil || ctx.Err() != nil {
		return Reading{}
	}
	c.mu.Lock()
	now := c.now()
	if now.Before(c.unsupported) {
		c.mu.Unlock()
		return Reading{}
	}
	if !c.lastAt.IsZero() && now.Sub(c.lastAt) < orDefault(c.TTL, DefaultTTL) {
		r := c.last
		c.mu.Unlock()
		return r
	}
	f := c.inflight
	if f == nil {
		f = &flight{done: make(chan struct{})}
		c.inflight = f
		// Detached from the asking context: one caller giving up must not spoil the answer for the others.
		go c.fetch(context.WithoutCancel(ctx), f)
	}
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.reading
	case <-ctx.Done():
		return Reading{}
	}
}

func (c *Client) fetch(ctx context.Context, f *flight) {
	ctx, cancel := context.WithTimeout(ctx, orDefault(c.Timeout, DefaultTimeout))
	defer cancel()
	s, err := c.ask(ctx)

	var r Reading
	problem, absent := "", false
	switch {
	case err != nil && unsupported(err):
		problem, absent = "the hub has no "+Method+": "+err.Error(), true
	case err != nil:
		problem = Method + " failed: " + err.Error()
	default:
		var known bool
		if r, known = reading(s); !known {
			problem = fmt.Sprintf("%s answered an unknown tier %q", Method, clip(s.Tier))
		}
	}

	c.mu.Lock()
	now := c.now()
	c.last, c.lastAt = r, now
	if absent {
		c.unsupported = now.Add(orDefault(c.Cooldown, DefaultCooldown))
	}
	logIt := problem != "" && !now.Before(c.quiet)
	if logIt {
		c.quiet = now.Add(orDefault(c.Cooldown, DefaultCooldown))
	}
	f.reading = r
	c.inflight = nil
	c.mu.Unlock()
	close(f.done)

	if logIt && c.Logf != nil {
		c.Logf("host pressure unavailable, running as L0: %s", problem)
	}
}

// ask makes the call. A panic in the transport is an error like any other: reading pressure must never take the
// process down.
func (c *Client) ask(ctx context.Context) (s Snapshot, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("call panicked: %v", p)
		}
	}()
	err = c.Call(ctx, Method, map[string]any{}, &s)
	return s, err
}

// unsupported says whether err means this hub does not serve the method (or does not serve it to extensions), so
// asking again soon is pointless.
func unsupported(err error) bool {
	var coded *ext.Error
	if errors.As(err, &coded) {
		switch coded.Code {
		case "unknown_method", "method_not_found", "unimplemented", "unsupported", "permission_denied":
			return true
		}
	}
	msg := strings.ToLower(err.Error())
	for _, m := range []string{"unknown_method", "unknown method", "method not found", "method_not_found", "unimplemented",
		"not implemented", "permission_denied", "permission denied"} {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// reading keeps what a pass acts on; known is false for a tier this build does not know (read as L0).
func reading(s Snapshot) (r Reading, known bool) {
	switch s.Tier {
	case "L0":
		r.Tier = L0
	case "L1":
		r.Tier = L1
	case "L2":
		r.Tier = L2
	default:
		return Reading{}, false
	}
	for _, reason := range s.Reasons {
		if reason = clip(reason); reason != "" && !slices.Contains(r.Reasons, reason) && len(r.Reasons) < maxReasons {
			r.Reasons = append(r.Reasons, reason)
		}
	}
	if s.RetryAfterMS > 0 {
		r.RetryAfter = time.Duration(min(s.RetryAfterMS, maxRetryAfterMS)) * time.Millisecond
	}
	return r, true
}

func clip(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxReasonBytes {
		s = strings.ToValidUTF8(s[:maxReasonBytes], "")
	}
	return s
}
