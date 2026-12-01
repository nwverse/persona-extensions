package memguard

import (
	"fmt"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestComputeLimitMatrix(t *testing.T) {
	cases := []struct {
		name       string
		envMiB     int
		cfgMiB     int
		cgroupMiB  int64
		wantMiB    int64
		wantSource string
	}{
		{"env_override_wins", 512, 256, 384, 512, "env"},
		{"env_below_min_ignored_falls_to_cfg", 64, 256, 384, 256, "config"},
		{"cfg_override_wins_over_cgroup", 0, 200, 512, 200, "config"},
		{"small_cgroup_512_capped_at_320", 0, 0, 512, 320, "cgroup"},
		{"small_cgroup_384_takes_72pct", 0, 0, 384, 276, "cgroup"}, // int64(384*MiB*0.72)/MiB == 276
		{"small_cgroup_256_takes_72pct", 0, 0, 256, 184, "cgroup"},
		{"small_cgroup_768_capped_at_320", 0, 0, 768, 320, "cgroup"},
		{"large_shared_cgroup_4096_defaults_320", 0, 0, 4096, 320, "default"},
		{"non_linux_no_cgroup_defaults_320", 0, 0, 0, 320, "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotBytes, gotSource := ComputeLimit(tc.envMiB, tc.cfgMiB, tc.cgroupMiB*MiB)
			if gotSource != tc.wantSource {
				t.Fatalf("source=%q, want %q (bytes=%d)", gotSource, tc.wantSource, gotBytes)
			}
			if gotMiB := gotBytes / MiB; gotMiB != tc.wantMiB {
				t.Fatalf("limit=%d MiB, want %d MiB", gotMiB, tc.wantMiB)
			}
		})
	}
}

func TestParseCgroupLimit(t *testing.T) {
	if n := parseCgroupLimit("max\n"); n != 0 {
		t.Fatalf("max -> %d, want 0", n)
	}
	if n := parseCgroupLimit("9223372036854771712\n"); n != 0 {
		t.Fatalf("unlimited v1 sentinel -> %d, want 0", n)
	}
	if n := parseCgroupLimit("536870912\n"); n != 512*MiB {
		t.Fatalf("512MiB -> %d", n)
	}
	if n := parseCgroupLimit("not-a-number"); n != 0 {
		t.Fatalf("invalid -> %d, want 0", n)
	}
}

func TestReclaimCooldown(t *testing.T) {
	origNow := nowFn
	t.Cleanup(func() {
		mu.Lock()
		nowFn = origNow
		lastReclaim = time.Time{}
		mu.Unlock()
	})

	cur := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	mu.Lock()
	lastReclaim = time.Time{}
	nowFn = func() time.Time { return cur }
	mu.Unlock()

	if !Reclaim("startup") {
		t.Fatal("first Reclaim should execute")
	}
	cur = cur.Add(10 * time.Second)
	if Reclaim("daily") {
		t.Fatal("Reclaim inside 30s cooldown should be skipped")
	}
	cur = cur.Add(21 * time.Second)
	if !Reclaim("weekly") {
		t.Fatal("Reclaim after 30s cooldown should execute")
	}
}

func TestParseProcStatusAndHeartbeat(t *testing.T) {
	raw := `Name:	enkeep-memory
VmPeak:	  400000 kB
VmHWM:	  196608 kB
VmRSS:	  131072 kB
VmSwap:	    4096 kB
Threads:	8
`
	rss, hwm, swap := ParseProcStatus(strings.NewReader(raw))
	if rss != 128*MiB || hwm != 192*MiB || swap != 4*MiB {
		t.Fatalf("got rss=%d hwm=%d swap=%d", rss, hwm, swap)
	}
	hb := FormatHeartbeat("daily", "5/10", RuntimeSample{
		VmRSSBytes:     rss,
		VmHWMBytes:     hwm,
		VmSwapBytes:    swap,
		HeapAllocBytes: 64 * uint64(MiB),
		LimitBytes:     320 * MiB,
	}, 12_500_000, 3_200_000, 4)
	for _, want := range []string{
		"stage=daily", "progress=5/10", "rss_mib=128", "hwm_mib=192", "swap_mib=4",
		"heap_mib=64", "limit_mib=320", "state_mb=12.5", "events_mb=3.2", "archives=4",
	} {
		if !strings.Contains(hb, want) {
			t.Errorf("heartbeat missing %q: %s", want, hb)
		}
	}
}

func TestEvaluateHealthThresholds(t *testing.T) {
	origNow := nowFn
	t.Cleanup(func() {
		mu.Lock()
		nowFn = origNow
		rssHighSince = time.Time{}
		mu.Unlock()
	})
	cur := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	mu.Lock()
	rssHighSince = time.Time{}
	nowFn = func() time.Time { return cur }
	mu.Unlock()

	// Healthy baseline -> zero alerts.
	okHealth := EvaluateHealth(RuntimeSample{
		VmRSSBytes: 200 * MiB,
		LimitBytes: 320 * MiB,
		GOGC:       DefaultGOGC,
	}, 40*MiB, 8*MiB, 2, 4*MiB)
	if len(okHealth.Alerts) != 0 {
		t.Fatalf("healthy baseline got unexpected alerts: %+v", okHealth.Alerts)
	}

	// WARN tier: events > 32 MiB, state > 110 MiB, VmRSS > 85% of 320 MiB (280 MiB = 87.5%).
	warnHealth := EvaluateHealth(RuntimeSample{
		VmRSSBytes: 280 * MiB,
		LimitBytes: 320 * MiB,
		GOGC:       DefaultGOGC,
	}, 120*MiB, 40*MiB, 3, 12*MiB)
	if len(warnHealth.Alerts) != 3 {
		t.Fatalf("expected 3 WARN alerts, got %+v", warnHealth.Alerts)
	}
	for _, al := range warnHealth.Alerts {
		if al.Level != "WARN" {
			t.Errorf("expected WARN level, got %+v", al)
		}
	}

	// Sustained high RSS (> 2m) + ALERT tier for events (> 64 MiB) and state (> 150 MiB).
	cur = cur.Add(3 * time.Minute)
	alertHealth := EvaluateHealth(RuntimeSample{
		VmRSSBytes: 290 * MiB,
		LimitBytes: 320 * MiB,
		GOGC:       DefaultGOGC,
	}, 160*MiB, 70*MiB, 4, 20*MiB)
	if alertHealth.RSSHighSustained < 2*time.Minute {
		t.Fatalf("expected RSSHighSustained >= 2m, got %v", alertHealth.RSSHighSustained)
	}
	levels := map[string]string{}
	for _, al := range alertHealth.Alerts {
		levels[al.Metric] = al.Level
	}
	if levels["events"] != "ALERT" || levels["state"] != "ALERT" || levels["rss"] != "WARN" {
		t.Fatalf("unexpected alert levels: %+v (%+v)", levels, alertHealth.Alerts)
	}
}

func TestEnsureHeadroomForLiveHeap(t *testing.T) {
	// Pure calculation checks.
	if lim, adj, capCG := ComputeHeadroomLimit(200*MiB, 0, 150*uint64(MiB)); adj || capCG || lim != 200*MiB {
		t.Fatalf("below 80%% should be no-op: lim=%d adj=%v cap=%v", lim, adj, capCG)
	}
	if lim, adj, capCG := ComputeHeadroomLimit(200*MiB, 0, 220*uint64(MiB)); !adj || capCG || lim/MiB != 297 {
		t.Fatalf("no tighter cgroup should raise to 1.35x (~297 MiB): lim=%dMiB adj=%v cap=%v", lim/MiB, adj, capCG)
	}
	if lim, adj, capCG := ComputeHeadroomLimit(200*MiB, 300*MiB, 220*uint64(MiB)); !adj || !capCG || lim/MiB != 255 {
		t.Fatalf("tighter cgroup 300MiB should cap at 85%% (255 MiB): lim=%dMiB adj=%v cap=%v", lim/MiB, adj, capCG)
	}
	if lim, adj, capCG := ComputeHeadroomLimit(200*MiB, 220*MiB, 190*uint64(MiB)); adj || !capCG || lim != 200*MiB {
		t.Fatalf("cgroup ceiling below softLimit should not lower softLimit: lim=%dMiB adj=%v cap=%v", lim/MiB, adj, capCG)
	}

	// Stateful EnsureHeadroomForLiveHeap check: verify GOMEMLIMIT raised and structured WARN logged.
	mu.Lock()
	origActive := active
	origLogf := activeLogf
	mu.Unlock()
	origLimit := debug.SetMemoryLimit(-1)
	t.Cleanup(func() {
		debug.SetMemoryLimit(origLimit)
		mu.Lock()
		active = origActive
		activeLogf = origLogf
		mu.Unlock()
	})

	var logs []string
	mu.Lock()
	active = Status{LimitBytes: 200 * MiB, LimitMiB: 200, GOGC: DefaultGOGC, Source: "default", CgroupBytes: 0}
	activeLogf = func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	mu.Unlock()

	// Below 80% -> no adjustment, no WARN log.
	if lim, adj := EnsureHeadroomForLiveHeap(140 * uint64(MiB)); adj || lim != 200*MiB || len(logs) != 0 {
		t.Fatalf("below threshold unexpectedly adjusted: lim=%d adj=%v logs=%v", lim, adj, logs)
	}
	// Above 80% without tighter cgroup -> raised to 1.35x and WARN logged.
	lim, adj := EnsureHeadroomForLiveHeap(200 * uint64(MiB))
	if !adj || lim/MiB != 270 {
		t.Fatalf("expected headroom raise to 270 MiB, got lim=%dMiB adj=%v", lim/MiB, adj)
	}
	if cur := debug.SetMemoryLimit(-1); cur != lim {
		t.Fatalf("runtime GOMEMLIMIT=%d, want %d", cur, lim)
	}
	if len(logs) != 1 || !strings.Contains(logs[0], "WARN memguard:") {
		t.Fatalf("expected structured WARN log, got %v", logs)
	}
}
