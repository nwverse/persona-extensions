package memguard

import (
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// YieldProfile identifies a background workload's incremental memory profile so
// live-RSS yield thresholds stay aligned with the process's actual soft memory
// limit and container cgroup ceiling without starving post-daily incremental
// work or risking OOM in tight zero-swap containers.
type YieldProfile string

const (
	// YieldProfileStance is the sequential single-unit daily stance pass (small
	// per-unit incremental heap footprint and isolated sidecar persistence).
	YieldProfileStance YieldProfile = "stance"
	// YieldProfileHistory is the concurrent history-backfill executor (multi-unit
	// batches, large structured replies, and primary state commits).
	YieldProfileHistory YieldProfile = "history"

	// YieldMinMiB and YieldMaxMiB bound explicit and adaptive yield thresholds.
	YieldMinMiB int64 = 128
	YieldMaxMiB int64 = 1024

	// StanceYieldSoftRatio allows a small non-heap RSS allowance above GOMEMLIMIT
	// because Linux VmRSS includes binary text, shared libraries, and partially
	// occupied spans that sit outside Go's soft-limit accounting, while cgroup
	// hard-ceiling guards below still enforce strict OOM headroom.
	StanceYieldSoftRatio         = 1.05
	StanceCgroupReserveMiB int64 = 48
	StanceCgroupMaxRatio         = 0.88

	// HistoryYieldSoftRatio keeps the heavier concurrent backfill lane slightly
	// below the active soft memory limit and reserves a wider cushion below any
	// container cgroup hard wall.
	HistoryYieldSoftRatio         = 0.975
	HistoryCgroupReserveMiB int64 = 72
	HistoryCgroupMaxRatio         = 0.82

	// EnvStanceMemoryYieldMiB optionally overrides the daily stance pass yield
	// threshold in whole MiB (accepted range YieldMinMiB..YieldMaxMiB; still
	// capped by the cgroup hard safety ceiling inside memory-limited containers).
	EnvStanceMemoryYieldMiB = "ENKEEP_STANCE_MEMORY_YIELD_MIB"
)

// YieldBudget captures the runtime memory bounds used to compute a safe live-RSS
// yield threshold in whole MiB.
type YieldBudget struct {
	// SoftLimitMiB is the active Go soft memory limit (GOMEMLIMIT) in MiB.
	// Zero means unknown and resolves from CgroupLimitMiB or DefaultLimitMiB.
	SoftLimitMiB int64
	// CgroupLimitMiB is the hard Linux container cgroup memory limit in MiB
	// (zero when unlimited or on non-Linux hosts).
	CgroupLimitMiB int64
	// ExplicitMiB is an optional operator-configured threshold in MiB (zero
	// selects adaptive calculation).
	ExplicitMiB int64
}

func clampYieldMiB(v int64) int64 {
	if v < YieldMinMiB {
		return YieldMinMiB
	}
	if v > YieldMaxMiB {
		return YieldMaxMiB
	}
	return v
}

func yieldProfileParams(profile YieldProfile) (softRatio float64, reserveMiB int64, maxRatio float64) {
	switch profile {
	case YieldProfileStance:
		return StanceYieldSoftRatio, StanceCgroupReserveMiB, StanceCgroupMaxRatio
	default:
		return HistoryYieldSoftRatio, HistoryCgroupReserveMiB, HistoryCgroupMaxRatio
	}
}

func cgroupYieldCeiling(cgroupMiB, reserveMiB int64, maxRatio float64) int64 {
	if cgroupMiB <= 0 {
		return 0
	}
	byReserve := cgroupMiB - reserveMiB
	byRatio := int64(math.Floor(float64(cgroupMiB) * maxRatio))
	ceil := min(byReserve, byRatio)
	if ceil < 1 {
		ceil = max(cgroupMiB/2, 1)
	}
	return ceil
}

// ComputeYieldThreshold deterministically derives a live-RSS yield threshold in
// whole MiB for profile from budget.
//
// When budget.ExplicitMiB > 0, it is clamped to [YieldMinMiB, YieldMaxMiB] and
// bounded by the container cgroup hard safety ceiling whenever CgroupLimitMiB > 0.
// When budget.ExplicitMiB <= 0, the threshold adapts to SoftLimitMiB (or the
// cgroup/default soft limit when SoftLimitMiB <= 0), clamped to [YieldMinMiB,
// YieldMaxMiB] and bounded by the container cgroup hard safety ceiling.
func ComputeYieldThreshold(budget YieldBudget, profile YieldProfile) int64 {
	softRatio, reserveMiB, maxRatio := yieldProfileParams(profile)
	cgCeil := cgroupYieldCeiling(budget.CgroupLimitMiB, reserveMiB, maxRatio)

	var target int64
	if budget.ExplicitMiB > 0 {
		target = clampYieldMiB(budget.ExplicitMiB)
	} else {
		softMiB := budget.SoftLimitMiB
		if softMiB <= 0 {
			if budget.CgroupLimitMiB > 0 {
				limBytes, _ := ComputeLimit(0, 0, budget.CgroupLimitMiB*MiB)
				softMiB = limBytes / MiB
			} else {
				softMiB = int64(DefaultLimitMiB)
			}
		}
		target = clampYieldMiB(int64(math.Floor(float64(softMiB) * softRatio)))
	}
	if cgCeil > 0 && target > cgCeil {
		target = cgCeil
	}
	return target
}

// ResolveRuntimeBudget inspects the active memguard status, environment
// override (ENKEEP_MEMORY_LIMIT_MIB), Go runtime GOMEMLIMIT, and Linux cgroup
// memory limit to build the current process's YieldBudget.
func ResolveRuntimeBudget() YieldBudget {
	mu.Lock()
	st := active
	baseLim := baseLimitBytes
	baseSrc := baseSource
	mu.Unlock()

	envMiB := int64(readEnvMiB())
	var softMiB, cgMiB int64
	if st.LimitBytes > 0 {
		softMiB = st.LimitBytes / MiB
		cgMiB = st.CgroupBytes / MiB
		// Honor ENKEEP_MEMORY_LIMIT_MIB if newly set or changed after Apply
		// (e.g. in tests), while preserving headroom expansion when Apply
		// already absorbed the same env value.
		if envMiB >= int64(MinLimitMiB) && (baseSrc != "env" || envMiB != baseLim/MiB) {
			softMiB = envMiB
		}
	} else {
		cgBytes := ReadCgroupMemoryLimit()
		cgMiB = cgBytes / MiB
		if envMiB >= int64(MinLimitMiB) {
			softMiB = envMiB
		} else if goLim := debug.SetMemoryLimit(-1); goLim > 0 && goLim < math.MaxInt64 {
			softMiB = goLim / MiB
		} else {
			limBytes, _ := ComputeLimit(0, 0, cgBytes)
			softMiB = limBytes / MiB
		}
	}
	return YieldBudget{
		SoftLimitMiB:   softMiB,
		CgroupLimitMiB: cgMiB,
	}
}

func readStanceYieldEnvMiB() int64 {
	raw := strings.TrimSpace(os.Getenv(EnvStanceMemoryYieldMiB))
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < YieldMinMiB || n > YieldMaxMiB {
		return 0
	}
	return n
}

// CgroupYieldCeiling returns the hard container cgroup yield ceiling in MiB for
// profile under the current runtime budget, or 0 when no cgroup memory limit is
// active. Callers that allow high explicit CLI thresholds outside containers
// (such as offline backfill or -race test binaries) still cap against this wall.
func CgroupYieldCeiling(profile YieldProfile) int64 {
	_, reserveMiB, maxRatio := yieldProfileParams(profile)
	return cgroupYieldCeiling(ResolveRuntimeBudget().CgroupLimitMiB, reserveMiB, maxRatio)
}

// ResolveYieldThreshold computes the effective live-RSS yield threshold in MiB
// for profile against the current runtime memory budget. A positive explicitMiB
// overrides the adaptive target (still subject to [YieldMinMiB, YieldMaxMiB] and
// any container cgroup safety ceiling). For YieldProfileStance with explicitMiB
// <= 0, ENKEEP_STANCE_MEMORY_YIELD_MIB is honored when set within the valid range.
func ResolveYieldThreshold(profile YieldProfile, explicitMiB int64) int64 {
	budget := ResolveRuntimeBudget()
	if explicitMiB > 0 {
		budget.ExplicitMiB = explicitMiB
	} else if profile == YieldProfileStance {
		budget.ExplicitMiB = readStanceYieldEnvMiB()
	}
	return ComputeYieldThreshold(budget, profile)
}
