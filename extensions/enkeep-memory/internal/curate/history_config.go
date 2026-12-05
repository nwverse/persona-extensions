package curate

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// HistoryLaneConfig is the H0 configuration block for the opt-in KB history backfill lane
// (the "History Lane" design: periodic unattended digestion of older KB chats such as
// imported message histories). PR-H0 ships only the configuration shape, defaults and
// validation; discovery, the persistent queue and the run executor land in later PRs.
//
// Zero behaviour change for existing installs: Defaults sets Enabled=false, and nothing in
// the scheduling path reads the block yet. The block is registered in persona-extension.json
// as the single nested "history_lane" configuration object because the hub's configuration
// form subset allows one level of object fields with scalar or string-array values.
type HistoryLaneConfig struct {
	// Enabled turns the lane on. Default false: the lane is delivered dark first.
	Enabled bool `json:"enabled"`
	// Shadow, when Enabled, makes the lane discover and enqueue dirty (chat, day) pairs
	// without any model calls or writes to memory. Default true for the observation period.
	Shadow bool `json:"shadow"`
	// Sources filters the KB chats sources the lane covers (source ids as reported by the
	// KB layer, e.g. "lark" or "openwechat"). Empty or ["*"] covers every chats source.
	// There is deliberately no chat-group allow/deny list here: group selection and any
	// per-chat policy stay with the upstream KB selection layer (kb/selection).
	Sources []string `json:"sources"`
	// HistoryHorizon is the epoch boundary day "YYYY-MM-DD" (UTC calendar day). Evidence
	// dated before it is historical-era. Empty means no boundary is configured; the public
	// extension ships no personal epoch date, so deployments set their own.
	HistoryHorizon string `json:"history_horizon"`
	// Windows are local wall-clock low-peak execution windows as "HH:MM-HH:MM"; the lane
	// only starts inside one. Empty list means no automatic window.
	Windows []string `json:"windows"`
	// MaxConcurrency is the lane's own model-call concurrency sub-limit (default 2), kept
	// at or below the process-wide model concurrency.
	MaxConcurrency int `json:"max_concurrency"`
	// MaxRPM is the lane's own calls-per-minute sub-limit (default 8), kept at or below
	// the process-wide rate limit.
	MaxRPM int `json:"max_rpm"`
	// MaxCallsPerNight, MaxBytesPerNight and MaxDaysPerNight are the per-night budgets;
	// zero means that budget is unlimited. The lane stops at the first budget reached.
	MaxCallsPerNight int `json:"max_calls_per_night"`
	MaxBytesPerNight int `json:"max_bytes_per_night"`
	MaxDaysPerNight  int `json:"max_days_per_night"`
}

const (
	// HistoryDayLayout is the accepted calendar-day format for history_horizon.
	HistoryDayLayout = "2006-01-02"
	// HistoryWindowLayout is the "HH:MM" wall-clock format used inside windows.
	HistoryWindowLayout = "15:04"

	// Default low-peak windows from the History Lane design (§5.4): after the 03:30 daily
	// run's buffer, and the afternoon low-peak block.
	DefaultHistoryWindowNight   = "00:30-02:45"
	DefaultHistoryWindowAfter   = "13:00-17:00"
	DefaultHistoryMaxWindows    = 8
	DefaultHistoryConcurrency   = 2
	DefaultHistoryRPM           = 8
	DefaultHistoryCallsPerNight = 800
	DefaultHistoryBytesPerNight = 30 << 20 // 30 MiB of KB text read per night
	DefaultHistoryDaysPerNight  = 60

	// Hard caps keep the sub-limits inside the process-wide model guardrails
	// (≤4 concurrent, ≤20 calls/min) and bound the budget fields.
	HistoryConcurrencyCap   = 4
	HistoryRPMCap           = 20
	HistoryCallsBudgetCap   = 10000
	HistoryBytesBudgetCap   = 1 << 30 // 1 GiB
	HistoryDaysBudgetCap    = 1000
	HistorySourceNameMaxLen = 64
)

var historySourceNameRe = regexp.MustCompile(`^[A-Za-z0-9_.*-]+$`)

// DefaultHistoryLane returns the H0 defaults. The horizon is intentionally empty: the
// mechanism is generic and the epoch date is a deployment decision, not a public default.
func DefaultHistoryLane() HistoryLaneConfig {
	return HistoryLaneConfig{
		Enabled:          false,
		Shadow:           true,
		Sources:          nil,
		HistoryHorizon:   "",
		Windows:          []string{DefaultHistoryWindowNight, DefaultHistoryWindowAfter},
		MaxConcurrency:   DefaultHistoryConcurrency,
		MaxRPM:           DefaultHistoryRPM,
		MaxCallsPerNight: DefaultHistoryCallsPerNight,
		MaxBytesPerNight: DefaultHistoryBytesPerNight,
		MaxDaysPerNight:  DefaultHistoryDaysPerNight,
	}
}

// ParseHistoryWindow parses one "HH:MM-HH:MM" low-peak window and returns the start and
// end minutes since midnight. Overnight windows (end <= start) are rejected in H0; the
// default windows are both same-day ranges.
func ParseHistoryWindow(w string) (startMin, endMin int, ok bool) {
	w = strings.TrimSpace(w)
	start, end, found := strings.Cut(w, "-")
	if !found {
		return 0, 0, false
	}
	s, err1 := time.Parse(HistoryWindowLayout, strings.TrimSpace(start))
	e, err2 := time.Parse(HistoryWindowLayout, strings.TrimSpace(end))
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	sm := s.Hour()*60 + s.Minute()
	em := e.Hour()*60 + e.Minute()
	if em <= sm {
		return 0, 0, false
	}
	return sm, em, true
}

// Validate checks the human-authored shape of the block. Numeric out-of-range values are
// clamped by Normalize rather than rejected; malformed dates and windows are refused so a
// bad configuration cannot silently schedule the lane at the wrong time.
func (h HistoryLaneConfig) Validate() error {
	if horizon := strings.TrimSpace(h.HistoryHorizon); horizon != "" {
		t, err := time.Parse(HistoryDayLayout, horizon)
		if err != nil || t.Format(HistoryDayLayout) != horizon {
			return fmt.Errorf("history_lane.history_horizon: want YYYY-MM-DD, got %q", h.HistoryHorizon)
		}
	}
	if len(h.Windows) > DefaultHistoryMaxWindows {
		return fmt.Errorf("history_lane.windows: at most %d windows, got %d", DefaultHistoryMaxWindows, len(h.Windows))
	}
	for i, w := range h.Windows {
		if _, _, ok := ParseHistoryWindow(w); !ok {
			return fmt.Errorf("history_lane.windows[%d]: invalid window %q (want HH:MM-HH:MM with end after start)", i, w)
		}
	}
	for i, src := range h.Sources {
		s := strings.TrimSpace(src)
		if s == "" {
			return fmt.Errorf("history_lane.sources[%d]: empty source name", i)
		}
		if len(s) > HistorySourceNameMaxLen || !historySourceNameRe.MatchString(s) {
			return fmt.Errorf("history_lane.sources[%d]: invalid source id %q", i, src)
		}
	}
	return nil
}

// Normalize returns a copy with trimmed values, de-duplicated sources/windows and numeric
// sub-limits clamped into the safe ranges. It fills the default windows only when the
// field was absent (nil); an explicit empty list stays empty (no scheduled window).
func (h HistoryLaneConfig) Normalize() HistoryLaneConfig {
	h.HistoryHorizon = strings.TrimSpace(h.HistoryHorizon)

	if h.Sources != nil {
		seen := map[string]bool{}
		out := make([]string, 0, len(h.Sources))
		for _, s := range h.Sources {
			s = strings.TrimSpace(s)
			if s == "" || seen[strings.ToLower(s)] {
				continue
			}
			seen[strings.ToLower(s)] = true
			out = append(out, s)
		}
		h.Sources = out
	}

	if h.Windows == nil {
		h.Windows = []string{DefaultHistoryWindowNight, DefaultHistoryWindowAfter}
	} else {
		seen := map[string]bool{}
		out := make([]string, 0, len(h.Windows))
		for _, w := range h.Windows {
			w = strings.TrimSpace(w)
			if _, _, ok := ParseHistoryWindow(w); !ok || seen[w] {
				continue
			}
			seen[w] = true
			out = append(out, w)
		}
		h.Windows = out
	}

	h.MaxConcurrency = clampHistoryInt(h.MaxConcurrency, 1, HistoryConcurrencyCap, DefaultHistoryConcurrency)
	h.MaxRPM = clampHistoryInt(h.MaxRPM, 1, HistoryRPMCap, DefaultHistoryRPM)
	h.MaxCallsPerNight = clampHistoryInt(h.MaxCallsPerNight, 0, HistoryCallsBudgetCap, DefaultHistoryCallsPerNight)
	h.MaxBytesPerNight = clampHistoryInt(h.MaxBytesPerNight, 0, HistoryBytesBudgetCap, DefaultHistoryBytesPerNight)
	h.MaxDaysPerNight = clampHistoryInt(h.MaxDaysPerNight, 0, HistoryDaysBudgetCap, DefaultHistoryDaysPerNight)
	return h
}

func clampHistoryInt(v, lo, hi, _ int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Horizon returns the parsed epoch boundary and true when configured and valid.
func (h HistoryLaneConfig) Horizon() (time.Time, bool) {
	s := strings.TrimSpace(h.HistoryHorizon)
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(HistoryDayLayout, s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// IsHistoryDay reports whether day (YYYY-MM-DD) is strictly before the configured
// horizon. Per the History Lane design (§5.3/§5.7) and the manifest description, evidence
// dated earlier than the boundary is historical era; the horizon day itself is the first
// day of the current real-time period and is NOT historical. With no horizon configured
// it returns false: without an explicit boundary nothing is classified as historical era
// by the configuration layer.
func (h HistoryLaneConfig) IsHistoryDay(day string) bool {
	horizon, ok := h.Horizon()
	if !ok {
		return false
	}
	d, err := time.Parse(HistoryDayLayout, strings.TrimSpace(day))
	if err != nil {
		return false
	}
	return d.Before(horizon)
}

// SourceAllowed reports whether a KB chats source id is covered by the lane's source list.
// An empty list or a "*" entry covers every source; matching is case-insensitive.
func (h HistoryLaneConfig) SourceAllowed(source string) bool {
	if len(h.Sources) == 0 {
		return true
	}
	source = strings.TrimSpace(source)
	for _, s := range h.Sources {
		if strings.TrimSpace(s) == "*" || strings.EqualFold(strings.TrimSpace(s), source) {
			return true
		}
	}
	return false
}

// InWindow reports whether at falls inside one of the configured local windows in loc.
// A nil loc uses at's own location. Window boundaries are inclusive of the start minute
// and exclusive of the end minute.
func (h HistoryLaneConfig) InWindow(at time.Time, loc *time.Location) bool {
	if len(h.Windows) == 0 {
		return false
	}
	if loc == nil {
		loc = at.Location()
	}
	local := at.In(loc)
	cur := local.Hour()*60 + local.Minute()
	for _, w := range h.Windows {
		start, end, ok := ParseHistoryWindow(w)
		if !ok {
			continue
		}
		if cur >= start && cur < end {
			return true
		}
	}
	return false
}
