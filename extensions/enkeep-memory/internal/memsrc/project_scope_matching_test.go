package memsrc

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are synthetic English placeholders.

func syntheticProjectRegistryState() *store.State {
	return &store.State{
		Entries: map[string]*entry.Entry{},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{
				{
					ID:      "orchard-app",
					Name:    "Orchard App",
					Aliases: []string{"orchard-legacy", "orchard-old"},
				},
				{
					ID:      "kiln-service",
					Name:    "Kiln Service",
					Aliases: []string{"kiln-legacy"},
				},
				{
					ID:      "velvet-loom",
					Name:    "Velvet Loom",
					Aliases: []string{"loom-synth"},
				},
			},
		},
	}
}

func projectMarkersIn(subjs []string) []string {
	var out []string
	for _, s := range subjs {
		if strings.HasPrefix(strings.ToLower(s), ProjectScopePrefix) {
			out = append(out, s)
		}
	}
	return out
}

func TestNormalizeProjectSlugCollapsesInternalWhitespace(t *testing.T) {
	cases := map[string]string{
		"  Orchard   App \t ":                  "orchard app",
		"project:  Orchard\t\tApp  ":           "orchard app",
		"scope:project:  Velvet \n  Loom  ":    "velvet loom",
		"project:scope:project:  Kiln   Svc  ": "kiln svc",
		"  \t\n  ":                             "",
		"  WORKSPACE  ":                        "",
		"project:  repositories  ":             "",
	}
	for raw, want := range cases {
		if got := NormalizeProjectSlug(raw); got != want {
			t.Errorf("NormalizeProjectSlug(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestScopeProjectAndLedgerAliasCanonicalization(t *testing.T) {
	st := syntheticProjectRegistryState()

	// Registered alias on explicit ScopeProject resolves to canonical slug without emitting alias tag.
	aliasedEntry := &entry.Entry{
		ID:     "e-alias-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Text:   "Run smoke tests before packaging orchard-legacy.",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-legacy"}},
	}
	st.Entries[aliasedEntry.ID] = aliasedEntry
	got := Subjects(st, aliasedEntry)
	if !slices.Contains(got, "scope:project:orchard-app") {
		t.Fatalf("aliased ScopeProject subjects = %v, want scope:project:orchard-app", got)
	}
	if slices.Contains(got, "scope:project:orchard-legacy") {
		t.Fatalf("aliased ScopeProject leaked non-canonical alias marker: %v", got)
	}
	if !slices.Contains(got, "orchard-legacy") {
		t.Fatalf("aliased ScopeProject dropped bare name: %v", got)
	}

	// Internal whitespace and display-name form map to canonical slug as well.
	spacedEntry := &entry.Entry{
		ID:     "e-spaced-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "  Orchard   App \t "}},
	}
	gotSpaced := Subjects(st, spacedEntry)
	if !slices.Contains(gotSpaced, "scope:project:orchard-app") {
		t.Fatalf("spaced ScopeProject subjects = %v, want scope:project:orchard-app", gotSpaced)
	}

	// Unregistered project name must never be remapped to another registered project.
	unregistered := &entry.Entry{
		ID:     "e-unreg-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "copper-kettle"}},
	}
	gotUnreg := Subjects(st, unregistered)
	if markers := projectMarkersIn(gotUnreg); !slices.Equal(markers, []string{"scope:project:copper-kettle"}) {
		t.Fatalf("unregistered ScopeProject markers = %v, want [scope:project:copper-kettle]", markers)
	}

	// Empty registry keeps backward-compatible normalized ScopeProject behavior.
	emptyState := &store.State{Entries: map[string]*entry.Entry{}}
	gotEmpty := Subjects(emptyState, aliasedEntry)
	if markers := projectMarkersIn(gotEmpty); !slices.Equal(markers, []string{"scope:project:orchard-legacy"}) {
		t.Fatalf("empty-registry ScopeProject markers = %v, want [scope:project:orchard-legacy]", markers)
	}

	// Generic workspace word on ScopeProject still yields no project marker.
	genericEntry := &entry.Entry{
		ID:     "e-generic-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "workspace"}},
	}
	if markers := projectMarkersIn(Subjects(st, genericEntry)); len(markers) != 0 {
		t.Fatalf("generic ScopeProject emitted markers %v, want empty", markers)
	}

	// Ledger project:<alias> resolves to canonical slug and rewrites stale alias markers in r.Subjects.
	t.Setenv(ledger.RecallTier1Env, "1")
	items := []entry.ResidentLedgerItem{
		{
			ID:              "lr-alias-project",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:orchard-legacy",
			Text:            "Verify synthetic checksums before orchard-legacy release.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			Subjects:        []string{"orchard-legacy", "scope:project:orchard-legacy"},
		},
		{
			ID:              "lr-unreg-project",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:copper-kettle",
			Text:            "Verify synthetic checksums before copper-kettle release.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
		},
	}
	pool := ledgerPoolItems(st, items, nil, map[string]bool{})
	aliasedRule := poolEntryByID(t, pool, "lr-alias-project")
	if markers := projectMarkersIn(aliasedRule.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("aliased ledger rule markers = %v, want [scope:project:orchard-app]", markers)
	}
	unregRule := poolEntryByID(t, pool, "lr-unreg-project")
	if markers := projectMarkersIn(unregRule.Subjects); !slices.Equal(markers, []string{"scope:project:copper-kettle"}) {
		t.Fatalf("unregistered ledger rule markers = %v, want [scope:project:copper-kettle]", markers)
	}

	// Ledger rule under empty registry preserves its own normalized slug.
	emptyPool := ledgerPoolItems(emptyState, items[:1], nil, map[string]bool{})
	emptyRule := poolEntryByID(t, emptyPool, "lr-alias-project")
	if markers := projectMarkersIn(emptyRule.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-legacy"}) {
		t.Fatalf("empty-registry ledger rule markers = %v, want [scope:project:orchard-legacy]", markers)
	}
}

func TestCompoundObjectMatchingPositiveAndFailClosedNegativeCases(t *testing.T) {
	st := syntheticProjectRegistryState()
	// Add a short project name and an overlapping prefix project to test strict boundary rules.
	st.Exits.Projects = append(st.Exits.Projects,
		entry.KBProject{ID: "art", Name: "Art"},
		entry.KBProject{ID: "orchard", Name: "Orchard"},
	)

	positive := []struct {
		name string
		raw  string
		want string
	}{
		{name: "org_repo", raw: "acme/orchard-app", want: "scope:project:orchard-app"},
		{name: "org_repo_git_suffix", raw: "github.com/acme/orchard-app.git", want: "scope:project:orchard-app"},
		{name: "proj_subpath", raw: "orchard-app/docs", want: "scope:project:orchard-app"},
		{name: "proj_deep_subpath", raw: "orchard-app/internal/api/handler", want: "scope:project:orchard-app"},
		{name: "org_proj_subpath", raw: "acme/orchard-app/docs", want: "scope:project:orchard-app"},
		{name: "space_module", raw: "orchard-app worker", want: "scope:project:orchard-app"},
		{name: "space_multiword_proj", raw: "Orchard App release pipeline", want: "scope:project:orchard-app"},
		{name: "space_paren_env", raw: "orchard-app (staging)", want: "scope:project:orchard-app"},
		{name: "hyphen_suffix", raw: "orchard-app-cli", want: "scope:project:orchard-app"},
		{name: "hyphen_prefix", raw: "staging-orchard-app", want: "scope:project:orchard-app"},
		{name: "underscore_suffix", raw: "orchard-app_worker", want: "scope:project:orchard-app"},
		{name: "colon_suffix", raw: "orchard-app:deploy", want: "scope:project:orchard-app"},
		{name: "colon_prefix", raw: "deploy:orchard-app", want: "scope:project:orchard-app"},
		{name: "space_hyphen_variant", raw: "kiln service", want: "scope:project:kiln-service"},
		{name: "underscore_variant", raw: "kiln_service", want: "scope:project:kiln-service"},
		{name: "alias_in_org_repo", raw: "acme/orchard-legacy", want: "scope:project:orchard-app"},
		{name: "alias_in_subpath", raw: "orchard-legacy/docs", want: "scope:project:orchard-app"},
		{name: "same_project_alias_and_canonical", raw: "orchard-legacy/orchard-app", want: "scope:project:orchard-app"},
		{name: "short_proj_with_slash_boundary", raw: "acme/art", want: "scope:project:art"},
		{name: "short_proj_with_hyphen_boundary", raw: "art-cli", want: "scope:project:art"},
	}
	for _, tc := range positive {
		t.Run("positive_"+tc.name, func(t *testing.T) {
			e := &entry.Entry{
				ID:     "e-pos-" + tc.name,
				Facet:  entry.Tools,
				Status: entry.Stable,
				Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: tc.raw}},
			}
			got := projectMarkersIn(Subjects(st, e))
			if !slices.Equal(got, []string{tc.want}) {
				t.Fatalf("ScopeObject(%q) markers = %v, want [%s]", tc.raw, got, tc.want)
			}
		})
	}

	negative := []struct {
		name string
		raw  string
	}{
		// Multi-project intersection must fail closed.
		{name: "multi_slash", raw: "orchard-app/kiln-service"},
		{name: "multi_colon", raw: "orchard-app:kiln-service"},
		{name: "multi_hyphen", raw: "orchard-app-kiln-service"},
		{name: "multi_space", raw: "orchard-app kiln-service"},
		{name: "multi_conjunction", raw: "orchard-app and kiln-service"},
		{name: "multi_arrow", raw: "orchard-app -> kiln-service"},
		{name: "multi_org_slash", raw: "acme/orchard-app/kiln-service"},
		{name: "multi_prefix_and_longer", raw: "orchard/orchard-app"},
		{name: "multi_slash_and_tail", raw: "orchard-app/docs for kiln-service"},
		{name: "multi_alias_cross", raw: "orchard-legacy/kiln-legacy"},

		// Non-boundary substrings must never match short project "art".
		{name: "substring_startup", raw: "startup"},
		{name: "substring_cart", raw: "cart"},
		{name: "substring_partial", raw: "partial"},
		{name: "substring_artifact_subpath", raw: "artifact/docs"},
		{name: "substring_startup_worker", raw: "startup-worker"},

		// Generic workspace words must never match.
		{name: "generic_workspace_repo", raw: "acme/workspace"},
		{name: "generic_project_default", raw: "project/default"},
		{name: "generic_runtime_worker", raw: "runtime-worker"},
		{name: "generic_system_tools", raw: "system:tools"},

		// Ordinary free text must never match.
		{name: "free_text_middle", raw: "work inside orchard-app today"},
		{name: "free_text_after_colon", raw: "note: work inside orchard-app today"},
	}
	for _, tc := range negative {
		t.Run("negative_"+tc.name, func(t *testing.T) {
			e := &entry.Entry{
				ID:     "e-neg-" + tc.name,
				Facet:  entry.Tools,
				Status: entry.Stable,
				Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: tc.raw}},
			}
			if got := projectMarkersIn(Subjects(st, e)); len(got) != 0 {
				t.Fatalf("ScopeObject(%q) unexpectedly emitted markers %v, want empty", tc.raw, got)
			}
		})
	}
}

func TestScopeRuntimeAndWorldSubjectTargetProjection(t *testing.T) {
	st := syntheticProjectRegistryState()

	// ScopeRuntime exact, alias, and single-project compound resolve to canonical marker.
	rtCases := []struct {
		name        string
		runtimeName string
		want        []string
	}{
		{name: "exact", runtimeName: "orchard-app", want: []string{"scope:project:orchard-app"}},
		{name: "alias_prefixed", runtimeName: "runtime:orchard-legacy", want: []string{"scope:project:orchard-app"}},
		{name: "compound_subpath", runtimeName: "orchard-app/worker", want: []string{"scope:project:orchard-app"}},
		{name: "unregistered", runtimeName: "batch-daemon", want: nil},
		{name: "generic_runtime", runtimeName: "runtime", want: nil},
		{name: "multi_project_fail_closed", runtimeName: "orchard-app/kiln-service", want: nil},
	}
	for _, tc := range rtCases {
		t.Run("runtime_"+tc.name, func(t *testing.T) {
			e := &entry.Entry{
				ID:     "e-rt-" + tc.name,
				Facet:  entry.Tools,
				Status: entry.Stable,
				Scopes: []entry.Scope{{Kind: entry.ScopeRuntime, Name: tc.runtimeName}},
			}
			got := projectMarkersIn(Subjects(st, e))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("ScopeRuntime(%q) markers = %v, want %v", tc.runtimeName, got, tc.want)
			}
		})
	}

	// World entry Subject / Target projection and cross-project isolation.
	worldCases := []struct {
		name    string
		subject string
		target  string
		scopes  []entry.Scope
		want    []string
	}{
		{
			name:    "subject_single_project",
			subject: "orchard-app",
			target:  "postgres-primary",
			want:    []string{"scope:project:orchard-app"},
		},
		{
			name:    "target_compound_repo",
			subject: "build-pipeline",
			target:  "acme/kiln-service",
			want:    []string{"scope:project:kiln-service"},
		},
		{
			name:    "person_subject_ignored_target_matched",
			subject: "person:orchard-app",
			target:  "kiln-service",
			want:    []string{"scope:project:kiln-service"},
		},
		{
			name:    "compound_multi_project_subject_fail_closed",
			subject: "orchard-app/kiln-service",
			target:  "shared-bus",
			want:    nil,
		},
		{
			name:    "global_world_entry_stays_unscoped",
			subject: "orchard-app",
			target:  "postgres-primary",
			scopes:  []entry.Scope{{Kind: entry.ScopeGlobal, Name: "global"}},
			want:    nil,
		},
		{
			name:    "two_endpoint_relation_tags_both_endpoints_not_third",
			subject: "orchard-app",
			target:  "kiln-service",
			want:    []string{"scope:project:orchard-app", "scope:project:kiln-service"},
		},
	}
	for _, tc := range worldCases {
		t.Run("world_"+tc.name, func(t *testing.T) {
			e := &entry.Entry{
				ID:      "w-" + tc.name,
				Facet:   entry.World,
				Type:    "fact",
				Status:  entry.Stable,
				Subject: tc.subject,
				Target:  tc.target,
				Scopes:  tc.scopes,
			}
			got := projectMarkersIn(Subjects(st, e))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("World(%q -> %q) markers = %v, want %v", tc.subject, tc.target, got, tc.want)
			}
		})
	}
}

func TestLedgerDefensiveScopeGuardsAndSlotPriority(t *testing.T) {
	t.Setenv(ledger.RecallTier1Env, "1")
	st := syntheticProjectRegistryState()

	// Backing entry scoped to kiln-service with enough subjects to saturate MaxSubjects.
	backing := &entry.Entry{
		ID:     "e-kiln-backing",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Run synthetic kiln diagnostics before rollout.",
		Object: "kiln-service",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "kiln-service"}},
	}
	for i := 0; i < MaxSubjects; i++ {
		backing.Scopes = append(backing.Scopes, entry.Scope{
			Kind: entry.ScopeObject,
			Name: fmt.Sprintf("backing-tag-%02d", i),
		})
	}
	st.Entries[backing.ID] = backing

	items := []entry.ResidentLedgerItem{
		{
			ID:              "lr-runtime-registered",
			Kind:            entry.LedgerKindRule,
			Scope:           "runtime:orchard-legacy",
			Text:            "Drain synthetic queue before restarting orchard-legacy.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
		},
		{
			ID:              "lr-object-compound",
			Kind:            entry.LedgerKindRule,
			Scope:           "object:acme/orchard-app",
			Text:            "Validate manifest schema for acme/orchard-app.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
		},
		{
			ID:              "lr-runtime-unregistered",
			Kind:            entry.LedgerKindRule,
			Scope:           "runtime:batch-daemon",
			Text:            "Check heartbeat file before restarting batch-daemon.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
		},
		{
			ID:              "lr-global-no-inherit",
			Kind:            entry.LedgerKindRule,
			Scope:           "global",
			Text:            "Always confirm synthetic rollback path before switching traffic.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backing.ID},
			Subjects:        []string{"rollback-check", "scope:project:kiln-service"},
		},
		{
			ID:              "lr-slot-priority",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:orchard-app",
			Text:            "Archive synthetic build logs before tagging orchard-app.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			ScenarioTags:    []string{entry.ScenarioVerifyGate},
			CoveredIDs:      []string{backing.ID},
		},
	}

	pool := ledgerPoolItems(st, items, nil, map[string]bool{})

	rtReg := poolEntryByID(t, pool, "lr-runtime-registered")
	if markers := projectMarkersIn(rtReg.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("runtime:<alias> ledger rule markers = %v, want [scope:project:orchard-app]", markers)
	}

	objComp := poolEntryByID(t, pool, "lr-object-compound")
	if markers := projectMarkersIn(objComp.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("object:<org/repo> ledger rule markers = %v, want [scope:project:orchard-app]", markers)
	}

	rtUnreg := poolEntryByID(t, pool, "lr-runtime-unregistered")
	if markers := projectMarkersIn(rtUnreg.Subjects); len(markers) != 0 {
		t.Fatalf("unregistered runtime ledger rule emitted markers %v, want empty", markers)
	}

	globalRule := poolEntryByID(t, pool, "lr-global-no-inherit")
	if markers := projectMarkersIn(globalRule.Subjects); len(markers) != 0 {
		t.Fatalf("global ledger rule inherited project scope markers %v, want empty", markers)
	}

	slotRule := poolEntryByID(t, pool, "lr-slot-priority")
	if len(slotRule.Subjects) > MaxSubjects {
		t.Fatalf("slot-priority subjects len = %d, want <= %d", len(slotRule.Subjects), MaxSubjects)
	}
	if !slices.Contains(slotRule.Subjects, "scope:project:orchard-app") {
		t.Fatalf("rule projectScopeTags crowded out by backingSubjects: %v", slotRule.Subjects)
	}
}
