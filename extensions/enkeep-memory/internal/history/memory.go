package history

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
)

// W3 memory/yield discipline (locked master plan §6 W3 gate 4 and §7.3 red
// lines): the history lane runs only as a low-priority background pass. Before
// the run and before every unit it samples process peak memory; when the peak
// exceeds MemoryYieldMiB (locked 240 MiB) it stops dispatching new units and
// yields back to the daily lane. A separate injected YieldFunc carries the
// seamless daily-run / pause signal so the two heavy lanes never overlap.

// DefaultMemoryYieldMiB is the hard yield line for the history executor. The
// W3 gate target is a nightly peak ≤220 MiB; 240 MiB is the explicit
// "active yield" threshold from the task contract.
const DefaultMemoryYieldMiB int64 = 240

// MemorySampler returns the process peak resident memory in whole MiB.
type MemorySampler func() int64

// MemoryGuard evaluates the yield threshold against an injectable sampler.
type MemoryGuard struct {
	thresholdMiB int64
	sample       MemorySampler
}

// NewMemoryGuard builds a guard. A non-positive threshold falls back to the
// locked 240 MiB; a nil sampler uses DefaultPeakMemoryMiB.
func NewMemoryGuard(thresholdMiB int64, sample MemorySampler) *MemoryGuard {
	if thresholdMiB <= 0 {
		thresholdMiB = DefaultMemoryYieldMiB
	}
	if sample == nil {
		sample = DefaultPeakMemoryMiB
	}
	return &MemoryGuard{thresholdMiB: thresholdMiB, sample: sample}
}

// ShouldYield reports whether peak memory is strictly above the threshold and
// returns the sampled MiB value for the report.
func (g *MemoryGuard) ShouldYield() (bool, int64) {
	if g == nil {
		return false, 0
	}
	miB := g.sample()
	return miB > g.thresholdMiB, miB
}

// Threshold returns the configured yield threshold in MiB.
func (g *MemoryGuard) Threshold() int64 { return g.thresholdMiB }

// DefaultPeakMemoryMiB samples the process peak RSS: VmHWM from
// /proc/self/status on Linux (the CI gate and production Linux hosts),
// falling back to runtime MemStats.Sys on other platforms (macOS reports the
// OS-obtained footprint; tests inject their own sampler regardless).
func DefaultPeakMemoryMiB() int64 {
	if v, ok := procStatusPeakRSSMiB(); ok {
		return v
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return int64(ms.Sys / (1 << 20))
}

// procStatusPeakRSSMiB parses VmHWM (peak resident set size, kB) from
// /proc/self/status. It returns (0, false) when the file or field is absent.
func procStatusPeakRSSMiB() (int64, bool) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "VmHWM:") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return 0, false
		}
		kB, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kB <= 0 {
			return 0, false
		}
		return kB / 1024, true
	}
	return 0, false
}

// YieldFunc is the injected cooperation signal. It returns yield=true with a
// short machine-readable reason when the history run must stop for the daily
// lane, a background pause, or another heavy task. The production adapter
// wires it to the curator's background-pause/run state; tests inject a fake.
type YieldFunc func(ctx context.Context) (yield bool, reason string)

// yieldState is the run-scoped stop flag shared by worker goroutines.
type yieldState struct {
	stop   atomic.Bool
	reason atomic.Value // string
}

func (y *yieldState) trigger(reason string) {
	y.reason.Store(reason)
	y.stop.Store(true)
}

func (y *yieldState) stopped() bool { return y.stop.Load() }

func (y *yieldState) reasonOr(fallback string) string {
	if v := y.reason.Load(); v != nil {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return fallback
}
