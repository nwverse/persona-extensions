// Package memguard enforces process-level Go 1.25 soft memory guardrails (GOMEMLIMIT + GOGC),
// coarse-grained OS memory reclamation with cooldown throttling, and lightweight RSS/heap sampling.
package memguard

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MiB int64 = 1 << 20

	// DefaultLimitMiB is the default soft memory limit for shared containers (> 768 MiB) or non-Linux hosts.
	DefaultLimitMiB = 320
	// MinLimitMiB is the minimum accepted explicit memory limit override.
	MinLimitMiB = 128
	// SmallContainerThresholdMiB distinguishes dedicated single-extension cgroups (e.g. 512 MiB) from shared containers.
	SmallContainerThresholdMiB = 768
	// SmallContainerShare is the fraction of a small dedicated cgroup granted to GOMEMLIMIT.
	SmallContainerShare = 0.72
	// DefaultGOGC converges steady-state heap overhead from 2.0x to 1.5x without thrashing GC.
	DefaultGOGC = 50
	// ReclaimCooldown prevents excessive runtime.GC + debug.FreeOSMemory bursts.
	ReclaimCooldown = 30 * time.Second
	// EnvMemoryLimitMiB overrides the soft memory limit when set to an integer >= MinLimitMiB.
	EnvMemoryLimitMiB = "ENKEEP_MEMORY_LIMIT_MIB"
	// LiveHeapTriggerRatio triggers headroom expansion when post-GC live heap exceeds 80% of active softLimit.
	LiveHeapTriggerRatio = 0.80
	// LiveHeapTargetFactor targets GOMEMLIMIT >= 1.35x post-GC live heap to prevent GC thrash livelocks.
	LiveHeapTargetFactor = 1.35
	// CgroupHardCapRatio caps headroom expansion at 85% of a tighter cgroup hard memory limit.
	CgroupHardCapRatio = 0.85
)

// Config configures process memory guardrails.
type Config struct {
	LimitMiB int // optional explicit limit from extension config; 0 = auto
	GOGC     int // optional GOGC override; <= 0 defaults to DefaultGOGC (50)
	Logf     func(format string, args ...any)
}

// Status describes the currently active guardrail settings.
type Status struct {
	LimitBytes  int64  `json:"limit_bytes"`
	LimitMiB    int    `json:"limit_mib"`
	GOGC        int    `json:"gogc"`
	Source      string `json:"source"`
	CgroupBytes int64  `json:"cgroup_bytes,omitempty"`
}

// RuntimeSample captures a point-in-time process memory snapshot (Linux /proc/self/status + runtime.MemStats).
type RuntimeSample struct {
	VmRSSBytes       int64  `json:"vm_rss_bytes,omitempty"`
	VmHWMBytes       int64  `json:"vm_hwm_bytes,omitempty"`
	VmSwapBytes      int64  `json:"vm_swap_bytes,omitempty"`
	HeapAllocBytes   uint64 `json:"heap_alloc_bytes"`
	HeapInuseBytes   uint64 `json:"heap_inuse_bytes"`
	HeapIdleBytes    uint64 `json:"heap_idle_bytes"`
	HeapReleasedByte uint64 `json:"heap_released_bytes"`
	SysBytes         uint64 `json:"sys_bytes"`
	NumGC            uint32 `json:"num_gc"`
	LimitBytes       int64  `json:"limit_bytes"`
	GOGC             int    `json:"gogc"`
	Source           string `json:"source,omitempty"`
}

var (
	mu          sync.Mutex
	active      Status
	activeLogf  func(format string, args ...any)
	lastReclaim time.Time
	nowFn       = time.Now
)

// ComputeLimit resolves the soft memory limit bytes and its provenance label from env, config, and cgroup bytes.
func ComputeLimit(envMiB, cfgMiB int, cgroupBytes int64) (limitBytes int64, source string) {
	if envMiB >= MinLimitMiB {
		return int64(envMiB) * MiB, "env"
	}
	if cfgMiB >= MinLimitMiB {
		return int64(cfgMiB) * MiB, "config"
	}
	if cgroupBytes > 0 && cgroupBytes <= int64(SmallContainerThresholdMiB)*MiB {
		share := int64(float64(cgroupBytes) * SmallContainerShare)
		capBytes := int64(DefaultLimitMiB) * MiB
		if share > capBytes {
			share = capBytes
		}
		minBytes := int64(MinLimitMiB) * MiB
		if share < minBytes && cgroupBytes >= minBytes {
			share = minBytes
		}
		if share > 0 {
			return share, "cgroup"
		}
	}
	return int64(DefaultLimitMiB) * MiB, "default"
}

// ReadCgroupMemoryLimit detects the Linux cgroup v2 or v1 memory limit in bytes (0 if unavailable or unlimited).
func ReadCgroupMemoryLimit() int64 {
	// cgroup v2: /sys/fs/cgroup/memory.max
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory.max"); err == nil {
		if n := parseCgroupLimit(string(raw)); n > 0 {
			return n
		}
	}
	// cgroup v1: /sys/fs/cgroup/memory/memory.limit_in_bytes
	if raw, err := os.ReadFile("/sys/fs/cgroup/memory/memory.limit_in_bytes"); err == nil {
		if n := parseCgroupLimit(string(raw)); n > 0 {
			return n
		}
	}
	return 0
}

func parseCgroupLimit(raw string) int64 {
	s := strings.TrimSpace(raw)
	if s == "" || s == "max" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	// Kernel reports ~2^63-4096 (or > 1 PiB) for unlimited cgroup v1 hierarchies.
	if n >= 1<<50 {
		return 0
	}
	return n
}

func readEnvMiB() int {
	raw := strings.TrimSpace(os.Getenv(EnvMemoryLimitMiB))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}
	return n
}

// Apply computes and installs debug.SetMemoryLimit and debug.SetGCPercent for this process.
func Apply(cfg Config) Status {
	cg := ReadCgroupMemoryLimit()
	limitBytes, source := ComputeLimit(readEnvMiB(), cfg.LimitMiB, cg)
	gogc := cfg.GOGC
	if gogc <= 0 {
		gogc = DefaultGOGC
	}
	debug.SetMemoryLimit(limitBytes)
	debug.SetGCPercent(gogc)

	st := Status{
		LimitBytes:  limitBytes,
		LimitMiB:    int(limitBytes / MiB),
		GOGC:        gogc,
		Source:      source,
		CgroupBytes: cg,
	}
	mu.Lock()
	active = st
	activeLogf = cfg.Logf
	mu.Unlock()

	if cfg.Logf != nil {
		cfg.Logf("memguard: GOMEMLIMIT=%dMiB GOGC=%d source=%s", st.LimitMiB, st.GOGC, st.Source)
	}
	return st
}

// ComputeHeadroomLimit computes whether softLimit must be raised for liveBytes to avoid GC thrashing.
// When liveBytes > softLimit * 0.80:
//   - desired = max(softLimit, liveBytes * 1.35)
//   - if cgroupBytes > 0, desired is capped at cgroupBytes * 0.85 (never lowered below softLimit).
func ComputeHeadroomLimit(softLimit, cgroupBytes int64, liveBytes uint64) (newLimit int64, adjusted bool, cappedByCgroup bool) {
	if softLimit <= 0 || liveBytes == 0 {
		return softLimit, false, false
	}
	threshold := uint64(float64(softLimit) * LiveHeapTriggerRatio)
	if liveBytes <= threshold {
		return softLimit, false, false
	}
	desired := int64(float64(liveBytes) * LiveHeapTargetFactor)
	if desired <= softLimit {
		return softLimit, false, false
	}
	if cgroupBytes > 0 {
		capBytes := int64(float64(cgroupBytes) * CgroupHardCapRatio)
		if desired > capBytes {
			cappedByCgroup = true
			if capBytes > softLimit {
				desired = capBytes
			} else {
				return softLimit, false, true
			}
		}
	}
	if desired <= softLimit {
		return softLimit, false, cappedByCgroup
	}
	return desired, true, cappedByCgroup
}

// EnsureHeadroomForLiveHeap checks post-GC live heap against the active GOMEMLIMIT and smoothly raises
// GOMEMLIMIT to max(softLimit, liveHeap*1.35) (capped at cgroupLimit*0.85 when a tighter cgroup hard limit
// exists) whenever live heap exceeds 80% of softLimit, preventing live_heap > GOMEMLIMIT GC thrash livelocks.
// If liveBytes == 0, runtime.MemStats.HeapAlloc is sampled automatically.
func EnsureHeadroomForLiveHeap(liveBytes uint64) (newLimit int64, adjusted bool) {
	mu.Lock()
	st := active
	lf := activeLogf
	mu.Unlock()

	if st.LimitBytes <= 0 {
		return 0, false
	}
	if liveBytes == 0 {
		var ms runtime.MemStats
		runtime.ReadMemStats(&ms)
		liveBytes = ms.HeapAlloc
	}
	nextLimit, ok, capped := ComputeHeadroomLimit(st.LimitBytes, st.CgroupBytes, liveBytes)
	if !ok {
		if capped && lf != nil {
			lf("WARN memguard: live_heap=%dMiB exceeded 80%% of soft_limit=%dMiB but is capped by cgroup_limit=%dMiB (85%% ceiling)",
				liveBytes/uint64(MiB), st.LimitBytes/MiB, st.CgroupBytes/MiB)
		}
		return st.LimitBytes, false
	}
	debug.SetMemoryLimit(nextLimit)
	src := st.Source
	if src == "" {
		src = "headroom"
	} else if !strings.HasSuffix(src, "+headroom") {
		src += "+headroom"
	}
	mu.Lock()
	if nextLimit > active.LimitBytes {
		active.LimitBytes = nextLimit
		active.LimitMiB = int(nextLimit / MiB)
		active.Source = src
	} else {
		nextLimit = active.LimitBytes
	}
	mu.Unlock()

	if lf != nil {
		lf("WARN memguard: live_heap=%dMiB exceeded 80%% of soft_limit=%dMiB; raised GOMEMLIMIT=%dMiB cgroup_cap=%v",
			liveBytes/uint64(MiB), st.LimitBytes/MiB, nextLimit/MiB, capped)
	}
	return nextLimit, true
}

// Current returns the last applied Status.
func Current() Status {
	mu.Lock()
	defer mu.Unlock()
	return active
}

// Reclaim triggers a coarse-grained GC + FreeOSMemory cycle at major phase boundaries,
// subject to a 30-second cooldown so frequent calls never thrash CPU, and ensures GOMEMLIMIT
// retains safe headroom above post-GC live heap. Returns true when executed.
func Reclaim(phase string) bool {
	mu.Lock()
	now := nowFn()
	if !lastReclaim.IsZero() && now.Sub(lastReclaim) < ReclaimCooldown {
		mu.Unlock()
		return false
	}
	lastReclaim = now
	mu.Unlock()

	runtime.GC()
	debug.FreeOSMemory()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	EnsureHeadroomForLiveHeap(ms.HeapAlloc)
	return true
}

// ParseProcStatus extracts VmRSS, VmHWM, and VmSwap (in bytes) from Linux /proc/self/status text.
func ParseProcStatus(r io.Reader) (rss, hwm, swap int64) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			rss = parseProcKB(line[len("VmRSS:"):])
		case strings.HasPrefix(line, "VmHWM:"):
			hwm = parseProcKB(line[len("VmHWM:"):])
		case strings.HasPrefix(line, "VmSwap:"):
			swap = parseProcKB(line[len("VmSwap:"):])
		}
	}
	return rss, hwm, swap
}

func parseProcKB(val string) int64 {
	fields := strings.Fields(val)
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	if len(fields) >= 2 && strings.EqualFold(fields[1], "kB") {
		return n * 1024
	}
	return n
}

// Sample reads current Linux /proc/self/status (when available) and runtime.MemStats.
func Sample() RuntimeSample {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	st := Current()
	out := RuntimeSample{
		HeapAllocBytes:   ms.HeapAlloc,
		HeapInuseBytes:   ms.HeapInuse,
		HeapIdleBytes:    ms.HeapIdle,
		HeapReleasedByte: ms.HeapReleased,
		SysBytes:         ms.Sys,
		NumGC:            ms.NumGC,
		LimitBytes:       st.LimitBytes,
		GOGC:             st.GOGC,
		Source:           st.Source,
	}
	if f, err := os.Open("/proc/self/status"); err == nil {
		out.VmRSSBytes, out.VmHWMBytes, out.VmSwapBytes = ParseProcStatus(f)
		_ = f.Close()
	}
	return out
}

// FormatHeartbeat renders the structured health/telemetry heartbeat line for logs (design §2.4.3).
func FormatHeartbeat(stage, progress string, s RuntimeSample, stateBytes, eventsBytes int64, archives int) string {
	return fmt.Sprintf("stage=%s progress=%s rss_mib=%d hwm_mib=%d swap_mib=%d heap_mib=%d limit_mib=%d state_mb=%.1f events_mb=%.1f archives=%d",
		stage, progress,
		s.VmRSSBytes/MiB, s.VmHWMBytes/MiB, s.VmSwapBytes/MiB,
		int64(s.HeapAllocBytes)/MiB, s.LimitBytes/MiB,
		float64(stateBytes)/1e6, float64(eventsBytes)/1e6, archives)
}
