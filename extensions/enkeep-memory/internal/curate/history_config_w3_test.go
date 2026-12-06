package curate

// W3 History Lane configuration tests (0.7.5): the dedicated model/effort/max_tokens
// fields, the widened private-limiter caps (8/60), the mode enum and the execution
// gate. All values are synthetic; no deployment model id or personal data appears.

import (
	"strings"
	"testing"
)

func TestHistoryLaneW3Defaults(t *testing.T) {
	h := DefaultHistoryLane()
	if h.Mode != HistoryModeShadow {
		t.Errorf("default mode = %q, want %q", h.Mode, HistoryModeShadow)
	}
	if h.Effort != HistoryEffortLow {
		t.Errorf("default effort = %q, want %q", h.Effort, HistoryEffortLow)
	}
	if h.MaxTokens != DefaultHistoryMaxTokens || DefaultHistoryMaxTokens != 16384 {
		t.Errorf("default max_tokens = %d, want 16384", h.MaxTokens)
	}
	if h.Model != "" {
		t.Errorf("public default model must be empty (inherit main route), got %q", h.Model)
	}
	if h.MaxConcurrency != 2 || h.MaxRPM != 8 {
		t.Errorf("conservative default limits must stay 2/8, got %d/%d", h.MaxConcurrency, h.MaxRPM)
	}
	if HistoryConcurrencyCap != 8 || HistoryRPMCap != 60 {
		t.Errorf("widened caps = %d/%d, want 8/60", HistoryConcurrencyCap, HistoryRPMCap)
	}
	if h.HistoryExecutionEnabled() {
		t.Fatal("default config (enabled=false) must not execute")
	}
}

func TestNormalizeHistoryMode(t *testing.T) {
	cases := map[string]string{
		"":        HistoryModeShadow,
		"shadow":  HistoryModeShadow,
		"SHADOW":  HistoryModeShadow,
		" off ":   HistoryModeOff,
		"pilot":   HistoryModePilot,
		"ACTIVE":  HistoryModeActive,
		"banana":  HistoryModeShadow, // unknown -> conservative shadow
		"shadow2": HistoryModeShadow,
	}
	for in, want := range cases {
		if got := NormalizeHistoryMode(in); got != want {
			t.Errorf("NormalizeHistoryMode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHistoryExecutionEnabledGate(t *testing.T) {
	base := DefaultHistoryLane()
	if base.HistoryExecutionEnabled() {
		t.Fatal("default disabled")
	}
	on := base
	on.Enabled = true
	on.Mode = HistoryModeOff
	if on.HistoryExecutionEnabled() {
		t.Error("enabled + mode=off must stay dark")
	}
	for _, mode := range []string{HistoryModeShadow, HistoryModePilot, HistoryModeActive, "weird"} {
		h := base
		h.Enabled = true
		h.Mode = mode
		if !h.HistoryExecutionEnabled() {
			t.Errorf("enabled + mode=%q should execute (unknown normalizes to shadow)", mode)
		}
	}
	disabled := base
	disabled.Enabled = false
	disabled.Mode = HistoryModeActive
	if disabled.HistoryExecutionEnabled() {
		t.Error("enabled=false must be dark even with mode=active")
	}
}

func TestHistoryLaneW3ValidateEnumsAndModel(t *testing.T) {
	base := DefaultHistoryLane()
	goodModels := []string{
		"synth-lane-model-2026",
		"synth-provider/synth-lane-model",
		"vendor/model.name:tag-1",
		"m",
	}
	for _, m := range goodModels {
		h := base
		h.Model = m
		if err := h.Validate(); err != nil {
			t.Errorf("model %q should validate: %v", m, err)
		}
	}
	badModels := []string{
		"bad model id",
		"model/with space",
		"bad\x00id",
		strings.Repeat("a", HistoryModelMaxLen+1),
		"-leading-dash", // regex requires an alphanumeric first
	}
	for _, m := range badModels {
		h := base
		h.Model = m
		if err := h.Validate(); err == nil {
			t.Errorf("model %q should fail validation", m)
		}
	}
	for _, effort := range []string{"", "low", "MEDIUM", "high"} {
		h := base
		h.Effort = effort
		if err := h.Validate(); err != nil {
			t.Errorf("effort %q should validate: %v", effort, err)
		}
	}
	h := base
	h.Effort = "ultra"
	if err := h.Validate(); err == nil {
		t.Error("effort=ultra must fail validation")
	}
	for _, mode := range []string{"off", "shadow", "pilot", "active", "  Pilot "} {
		hm := base
		hm.Mode = mode
		if err := hm.Validate(); err != nil {
			t.Errorf("mode %q should validate: %v", mode, err)
		}
	}
	h = base
	h.Mode = "review"
	if err := h.Validate(); err == nil {
		t.Error("mode=review must fail validation")
	}
	for _, mt := range []int{HistoryMaxTokensMin, HistoryMaxTokensFloor, DefaultHistoryMaxTokens, HistoryMaxTokensMax} {
		h := base
		h.MaxTokens = mt
		if err := h.Validate(); err != nil {
			t.Errorf("max_tokens=%d should validate: %v", mt, err)
		}
	}
	for _, mt := range []int{1, HistoryMaxTokensMin - 1, HistoryMaxTokensMax + 1} {
		h := base
		h.MaxTokens = mt
		if err := h.Validate(); err == nil {
			t.Errorf("max_tokens=%d must fail validation", mt)
		}
	}
}

func TestHistoryLaneW3NormalizeClampsNewFields(t *testing.T) {
	h := HistoryLaneConfig{
		Mode:           "PILOT",
		Model:          "  synth-lane-model-2026  ",
		Effort:         "LOW",
		MaxTokens:      4096, // below the 8192 contract floor -> raised
		MaxConcurrency: 99,
		MaxRPM:         999,
	}
	n := h.Normalize()
	if n.Mode != HistoryModePilot {
		t.Errorf("mode not canonicalized: %q", n.Mode)
	}
	if n.Model != "synth-lane-model-2026" {
		t.Errorf("model not trimmed: %q", n.Model)
	}
	if n.Effort != HistoryEffortLow {
		t.Errorf("effort not canonicalized: %q", n.Effort)
	}
	if n.MaxTokens != HistoryMaxTokensFloor {
		t.Errorf("max_tokens floor clamp = %d, want %d", n.MaxTokens, HistoryMaxTokensFloor)
	}
	if n.MaxConcurrency != HistoryConcurrencyCap || n.MaxRPM != HistoryRPMCap {
		t.Errorf("caps = %d/%d, want %d/%d", n.MaxConcurrency, n.MaxRPM, HistoryConcurrencyCap, HistoryRPMCap)
	}

	// Over-large max tokens clamps to the hard max; zero takes the default.
	big := (HistoryLaneConfig{MaxTokens: 99999}).Normalize()
	if big.MaxTokens != HistoryMaxTokensMax {
		t.Errorf("max_tokens high clamp = %d, want %d", big.MaxTokens, HistoryMaxTokensMax)
	}
	zero := (HistoryLaneConfig{}).Normalize()
	if zero.MaxTokens != DefaultHistoryMaxTokens {
		t.Errorf("zero max_tokens should default to %d, got %d", DefaultHistoryMaxTokens, zero.MaxTokens)
	}
	// An invalid effort on a direct Normalize call safely falls back to low.
	badEffort := (HistoryLaneConfig{Effort: "ultra"}).Normalize()
	if badEffort.Effort != HistoryEffortLow {
		t.Errorf("invalid effort normalize = %q, want low", badEffort.Effort)
	}
	// The staged ramp values the rollout plan uses are all accepted unchanged.
	for _, cc := range []int{2, 3, 4} {
		for _, rpm := range []int{8, 12, 20} {
			cfg := DefaultHistoryLane()
			cfg.MaxConcurrency, cfg.MaxRPM = cc, rpm
			got := cfg.Normalize()
			if got.MaxConcurrency != cc || got.MaxRPM != rpm {
				t.Errorf("ramp %d/%d clamped to %d/%d", cc, rpm, got.MaxConcurrency, got.MaxRPM)
			}
		}
	}
}

func TestHistoryLaneW3ParseConfigNewBlock(t *testing.T) {
	raw := []byte(`{"history_lane":{
		"enabled":true,"mode":"active","model":"synth-provider/synth-ssd",
		"effort":"medium","max_tokens":20000,"max_concurrency":4,"max_rpm":20}}`)
	cfg, err := ParseConfig(raw)
	if err != nil {
		t.Fatal(err)
	}
	h := cfg.HistoryLane
	if !h.HistoryExecutionEnabled() || h.Mode != HistoryModeActive ||
		h.Model != "synth-provider/synth-ssd" || h.Effort != HistoryEffortMedium ||
		h.MaxTokens != 20000 || h.MaxConcurrency != 4 || h.MaxRPM != 20 {
		t.Fatalf("W3 block not parsed/normalized: %+v", h)
	}
	// Omitted W3 fields take the locked defaults.
	def, err := ParseConfig([]byte(`{"history_lane":{"enabled":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	dh := def.HistoryLane
	if dh.Mode != HistoryModeShadow || dh.Effort != HistoryEffortLow ||
		dh.MaxTokens != DefaultHistoryMaxTokens || dh.MaxConcurrency != 2 || dh.MaxRPM != 8 {
		t.Fatalf("omitted W3 fields should default: %+v", dh)
	}
}
