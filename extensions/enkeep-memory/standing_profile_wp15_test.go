package main

// WP-1.5 standing_profile switch wiring tests. The manifest declares the switch (default legacy,
// enum legacy|core15); the app resolver follows the extension's env-override convention until the
// shared curate.Config projection carries the field (the WP-1.5 file boundary keeps internal/curate
// untouched in this PR). All values here are synthetic.

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
)

func TestWP15StandingProfileResolver(t *testing.T) {
	a := &app{}

	t.Setenv(memsrc.StandingProfileEnv, "")
	if got := a.standingProfile(); got != memsrc.StandingProfileLegacy {
		t.Fatalf("empty env profile = %q, want legacy", got)
	}
	if got := a.standingAllocMode(); got != "" {
		t.Fatalf("legacy alloc mode = %q, want empty (default v06 path)", got)
	}

	t.Setenv(memsrc.StandingProfileEnv, "core15")
	if got := a.standingProfile(); got != memsrc.StandingProfileCore15 {
		t.Fatalf("env core15 profile = %q, want core15", got)
	}
	if got := a.standingAllocMode(); got != memsrc.StandingProfileCore15 {
		t.Fatalf("core15 alloc mode = %q, want %q", got, memsrc.StandingProfileCore15)
	}

	t.Setenv(memsrc.StandingProfileEnv, "CORE15")
	if got := a.standingProfile(); got != memsrc.StandingProfileCore15 {
		t.Fatalf("case-insensitive env profile = %q, want core15", got)
	}

	t.Setenv(memsrc.StandingProfileEnv, "bogus")
	if got := a.standingProfile(); got != memsrc.StandingProfileLegacy {
		t.Fatalf("unknown env profile = %q, want legacy", got)
	}
}

func TestWP15ManifestStandingProfileSwitch(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatalf("parse embedded manifest: %v", err)
	}
	cfg, ok := m["configuration"].(map[string]any)
	if !ok {
		t.Fatal("manifest missing configuration object")
	}
	props, ok := cfg["properties"].(map[string]any)
	if !ok {
		t.Fatal("configuration missing properties")
	}
	sp, ok := props["standing_profile"].(map[string]any)
	if !ok {
		t.Fatal("configuration.properties.standing_profile missing")
	}
	if sp["default"] != memsrc.StandingProfileLegacy {
		t.Fatalf("standing_profile default = %v, want %q", sp["default"], memsrc.StandingProfileLegacy)
	}
	enumRaw, ok := sp["enum"].([]any)
	if !ok || len(enumRaw) != 2 {
		t.Fatalf("standing_profile enum = %#v, want [legacy core15]", sp["enum"])
	}
	got := map[string]bool{}
	for _, v := range enumRaw {
		if s, ok := v.(string); ok {
			got[s] = true
		}
	}
	if !got[memsrc.StandingProfileLegacy] || !got[memsrc.StandingProfileCore15] {
		t.Fatalf("standing_profile enum %v must contain legacy and core15", enumRaw)
	}
	if sp["type"] != "string" {
		t.Fatalf("standing_profile type = %v, want string", sp["type"])
	}
}
