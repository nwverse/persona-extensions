package memsrc

import (
	"fmt"
	"slices"
	"sort"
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

func TestGenericProjectBlocklistMatchesLedgerExport(t *testing.T) {
	want := make([]string, 0, len(genericProjectSlugs))
	for k := range genericProjectSlugs {
		want = append(want, k)
	}
	sort.Strings(want)
	got := ledger.GenericProjectScopeNames()
	if !slices.Equal(got, want) {
		t.Fatalf("ledger.GenericProjectScopeNames() = %v, want %v", got, want)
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

	// Live entry persisted in st.Entries with separator variant "orchard_app" still canonicalizes
	// against the authoritative KB project "orchard-app" instead of being shadowed by self-registration.
	underscoreEntry := &entry.Entry{
		ID:     "e-underscore-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Text:   "Check synthetic valve calibration in orchard_app.",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard_app"}},
	}
	st.Entries[underscoreEntry.ID] = underscoreEntry
	if markers := projectMarkersIn(Subjects(st, underscoreEntry)); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("persisted separator-variant ScopeProject markers = %v, want [scope:project:orchard-app]", markers)
	}
	compoundUnderscore := &entry.Entry{
		ID:     "e-underscore-compound",
		Facet:  entry.Tools,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: "orchard_app/docs"}},
	}
	if markers := projectMarkersIn(Subjects(st, compoundUnderscore)); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("compound separator-variant markers = %v, want [scope:project:orchard-app]", markers)
	}

	// Internal whitespace and display-name form map to canonical slug as well.
	spacedEntry := &entry.Entry{
		ID:     "e-spaced-scope",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "  Orchard   App \t "}},
	}
	st.Entries[spacedEntry.ID] = spacedEntry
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

func TestRegistrySamePriorityAmbiguityFailsClosedAndFallsBack(t *testing.T) {
	// 1. KB duplicate Name conflict: two KB rows share display name "Catalog".
	kbNameConflict := &store.State{
		Entries: map[string]*entry.Entry{},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{
				{ID: "catalog-alpha", Name: "Catalog"},
				{ID: "catalog-beta", Name: "Catalog"},
				{ID: "catalog-gamma", Name: "Catalog"},
			},
		},
	}
	explicitDupName := &entry.Entry{
		ID:     "e-dup-name",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "Catalog"}},
	}
	if markers := projectMarkersIn(Subjects(kbNameConflict, explicitDupName)); !slices.Equal(markers, []string{"scope:project:catalog"}) {
		t.Fatalf("KB duplicate-name ScopeProject markers = %v, want fallback [scope:project:catalog]", markers)
	}
	for _, raw := range []string{"Catalog", "acme/catalog", "catalog/docs", "catalog-cli"} {
		e := &entry.Entry{
			ID:     "e-dup-obj-" + raw,
			Facet:  entry.Tools,
			Status: entry.Stable,
			Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: raw}},
		}
		if markers := projectMarkersIn(Subjects(kbNameConflict, e)); len(markers) != 0 {
			t.Fatalf("KB duplicate-name ScopeObject(%q) unexpectedly locked: %v", raw, markers)
		}
	}

	// 2. KB alias conflict: three KB rows share alias "shared-legacy" (never revives after conflict).
	kbAliasConflict := &store.State{
		Entries: map[string]*entry.Entry{},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{
				{ID: "orchard-app", Name: "Orchard App", Aliases: []string{"shared-legacy"}},
				{ID: "kiln-service", Name: "Kiln Service", Aliases: []string{"shared-legacy"}},
				{ID: "velvet-loom", Name: "Velvet Loom", Aliases: []string{"shared-legacy"}},
			},
		},
	}
	explicitDupAlias := &entry.Entry{
		ID:     "e-dup-alias",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "shared-legacy"}},
	}
	if markers := projectMarkersIn(Subjects(kbAliasConflict, explicitDupAlias)); !slices.Equal(markers, []string{"scope:project:shared-legacy"}) {
		t.Fatalf("KB conflicting-alias ScopeProject markers = %v, want fallback [scope:project:shared-legacy]", markers)
	}
	for _, raw := range []string{"shared-legacy", "acme/shared-legacy", "shared-legacy/docs"} {
		e := &entry.Entry{
			ID:     "e-dup-alias-obj-" + raw,
			Facet:  entry.Tools,
			Status: entry.Stable,
			Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: raw}},
		}
		if markers := projectMarkersIn(Subjects(kbAliasConflict, e)); len(markers) != 0 {
			t.Fatalf("KB conflicting-alias ScopeObject(%q) unexpectedly locked: %v", raw, markers)
		}
	}

	// 3. Graph alias conflict: two project nodes share "graph-shared".
	graphConflict := &store.State{
		Entries: map[string]*entry.Entry{},
		Graph: &store.Graph{Nodes: map[string]*store.Node{
			"node-a": {Type: entry.ScopeProject, Name: "alpha-studio", Aliases: []store.Alias{{Name: "graph-shared"}}},
			"node-b": {Type: entry.ScopeProject, Name: "bravo-studio", Aliases: []store.Alias{{Name: "graph-shared"}}},
		}},
	}
	explicitGraphAlias := &entry.Entry{
		ID:     "e-graph-alias",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "graph-shared"}},
	}
	if markers := projectMarkersIn(Subjects(graphConflict, explicitGraphAlias)); !slices.Equal(markers, []string{"scope:project:graph-shared"}) {
		t.Fatalf("graph conflicting-alias ScopeProject markers = %v, want fallback [scope:project:graph-shared]", markers)
	}
	if markers := projectMarkersIn(Subjects(graphConflict, &entry.Entry{
		ID: "e-graph-compound", Facet: entry.Tools, Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeObject, Name: "acme/graph-shared"}},
	})); len(markers) != 0 {
		t.Fatalf("graph conflicting-alias compound unexpectedly locked: %v", markers)
	}

	// Stronger priority (KB priority 0) cleanly overrides lower-priority graph ambiguity (priority 2).
	graphConflict.Exits = &entry.Exits{
		Projects: []entry.KBProject{{ID: "kb-winner", Name: "KB Winner", Aliases: []string{"graph-shared"}}},
	}
	if markers := projectMarkersIn(Subjects(graphConflict, explicitGraphAlias)); !slices.Equal(markers, []string{"scope:project:kb-winner"}) {
		t.Fatalf("KB priority-0 override over graph conflict = %v, want [scope:project:kb-winner]", markers)
	}
}

func TestCompoundObjectMatchingPositiveAndFailClosedNegativeCases(t *testing.T) {
	st := syntheticProjectRegistryState()
	// Add short (<4 rune) "art", >=4 rune "loom", overlapping "orchard", and common technical words
	// ("docker", "linux", "prod", "docs", "api") to verify strict boundary, length, and stopword guards.
	st.Exits.Projects = append(st.Exits.Projects,
		entry.KBProject{ID: "art", Name: "Art"},
		entry.KBProject{ID: "loom", Name: "Loom"},
		entry.KBProject{ID: "orchard", Name: "Orchard"},
		entry.KBProject{ID: "docker", Name: "Docker"},
		entry.KBProject{ID: "linux", Name: "Linux"},
		entry.KBProject{ID: "prod", Name: "Prod"},
		entry.KBProject{ID: "docs", Name: "Docs"},
		entry.KBProject{ID: "api", Name: "API"},
	)
	// Also register a priority-1-only live ScopeProject (not in KB or Graph).
	st.Entries["e-self-only"] = &entry.Entry{
		ID:     "e-self-only",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "self-only-proj"}},
	}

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
		{name: "hyphen_prefix_anchored", raw: "orchard-app-cli", want: "scope:project:orchard-app"},
		{name: "hyphen_multipart_tail_anchored", raw: "staging-orchard-app", want: "scope:project:orchard-app"},
		{name: "underscore_suffix", raw: "orchard-app_worker", want: "scope:project:orchard-app"},
		{name: "colon_suffix", raw: "orchard-app:deploy", want: "scope:project:orchard-app"},
		{name: "colon_prefix", raw: "deploy:orchard-app", want: "scope:project:orchard-app"},
		{name: "space_hyphen_variant", raw: "kiln service", want: "scope:project:kiln-service"},
		{name: "underscore_variant", raw: "kiln_service", want: "scope:project:kiln-service"},
		{name: "alias_in_org_repo", raw: "acme/orchard-legacy", want: "scope:project:orchard-app"},
		{name: "alias_in_subpath", raw: "orchard-legacy/docs", want: "scope:project:orchard-app"},
		{name: "same_project_alias_and_canonical", raw: "orchard-legacy/orchard-app", want: "scope:project:orchard-app"},
		{name: "short_lt4_whole_slash_segment", raw: "acme/art", want: "scope:project:art"},
		{name: "short_ge4_hyphen_part0_anchored", raw: "loom-cli", want: "scope:project:loom"},
		{name: "exact_stopword_unaffected", raw: "docker", want: "scope:project:docker"},
		{name: "exact_self_registered_unaffected", raw: "self-only-proj", want: "scope:project:self-only-proj"},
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

		// Short (<4 rune) sub-fragments and unanchored hyphen/underscore compounds must never lock.
		{name: "short_lt4_state_of_the_art", raw: "state-of-the-art"},
		{name: "short_lt4_pop_art", raw: "pop-art"},
		{name: "short_lt4_smart_art", raw: "smart-art"},
		{name: "short_lt4_art_deco", raw: "art-deco"},
		{name: "short_lt4_art_cli", raw: "art-cli"},
		{name: "short_lt4_docs_art_history_notes", raw: "docs/art-history/notes"},
		{name: "unanchored_single_tail_loom", raw: "pop-loom"},
		{name: "unanchored_middle_loom", raw: "my-loom-worker"},
		{name: "unanchored_path_tail_loom", raw: "notes/pop-loom/draft"},
		{name: "unanchored_middle_multipart", raw: "my-orchard-app-cli"},

		// Compound stopwords must never lock compound objects even when registered in KB.
		{name: "stopword_docker_compose", raw: "docker-compose"},
		{name: "stopword_my_linux_notes", raw: "my-linux-notes"},
		{name: "stopword_prod_cutover", raw: "blue-green-prod-cutover"},
		{name: "stopword_acme_docs", raw: "acme/docs"},
		{name: "stopword_api_gateway", raw: "api-gateway"},

		// Priority-1 self-registered ScopeProject must not drive compound matching.
		{name: "self_registered_org_repo", raw: "acme/self-only-proj"},
		{name: "self_registered_hyphen_cli", raw: "self-only-proj-cli"},
		{name: "self_registered_space_worker", raw: "self-only-proj worker"},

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

		// Ordinary free text and >6 word phrases must never match.
		{name: "free_text_middle", raw: "work inside orchard-app today"},
		{name: "free_text_after_colon", raw: "note: work inside orchard-app today"},
		{name: "free_text_over_six_words", raw: "orchard-app release notes prepared for the whole quarterly team review"},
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
	backingKiln := &entry.Entry{
		ID:     "e-kiln-backing",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Run synthetic kiln diagnostics before rollout.",
		Object: "kiln-service",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "kiln-service"}},
	}
	for i := 0; i < MaxSubjects; i++ {
		backingKiln.Scopes = append(backingKiln.Scopes, entry.Scope{
			Kind: entry.ScopeObject,
			Name: fmt.Sprintf("backing-tag-%02d", i),
		})
	}
	backingOrchardA := &entry.Entry{
		ID:     "e-orchard-backing-a",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Check orchard-app calibration before batch start.",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-app"}},
	}
	backingOrchardB := &entry.Entry{
		ID:     "e-orchard-backing-b",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Archive orchard-app logs after batch end.",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-legacy"}},
	}
	backingUnscoped := &entry.Entry{
		ID:     "e-unscoped-backing",
		Facet:  entry.Tools,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Verify batch-daemon heartbeat file.",
		Object: "batch-daemon",
	}
	st.Entries[backingKiln.ID] = backingKiln
	st.Entries[backingOrchardA.ID] = backingOrchardA
	st.Entries[backingOrchardB.ID] = backingOrchardB
	st.Entries[backingUnscoped.ID] = backingUnscoped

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
			CoveredIDs:      []string{backingKiln.ID},
			Subjects:        []string{"rollback-check", "scope:project:kiln-service"},
		},
		{
			ID:              "lr-project-global-no-inherit",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:global",
			Text:            "Keep synthetic global rule independent of backing project tags.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingKiln.ID},
			Subjects:        []string{"scope:project:kiln-service"},
		},
		{
			ID:              "lr-scope-project-global-no-inherit",
			Kind:            entry.LedgerKindRule,
			Scope:           "scope:project:global",
			Text:            "Keep explicit global opt-out rule independent of backing project tags.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingKiln.ID},
			Subjects:        []string{"scope:project:kiln-service"},
		},
		{
			ID:              "lr-generic-project-no-inherit",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:workspace",
			Text:            "Generic workspace project scope must never inherit backing project markers.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingOrchardA.ID, backingKiln.ID},
		},
		{
			ID:              "lr-slot-priority-no-foreign",
			Kind:            entry.LedgerKindRule,
			Scope:           "project:orchard-app",
			Text:            "Archive synthetic build logs before tagging orchard-app.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			ScenarioTags:    []string{entry.ScenarioVerifyGate},
			CoveredIDs:      []string{backingKiln.ID},
			Subjects:        []string{"scope:project:kiln-service"},
		},
		{
			ID:              "lr-runtime-mixed-backing",
			Kind:            entry.LedgerKindRule,
			Scope:           "runtime:batch-daemon",
			Text:            "Inspect batch-daemon metrics across mixed backing entries.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingUnscoped.ID, backingKiln.ID},
			Subjects:        []string{"scope:project:kiln-service"},
		},
		{
			ID:              "lr-runtime-conflict-backing",
			Kind:            entry.LedgerKindRule,
			Scope:           "runtime:batch-daemon",
			Text:            "Inspect batch-daemon logs across two distinct projects.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingOrchardA.ID, backingKiln.ID},
		},
		{
			ID:              "lr-runtime-unanimous-backing",
			Kind:            entry.LedgerKindRule,
			Scope:           "runtime:batch-daemon",
			Text:            "Inspect batch-daemon logs when every backing entry belongs to one project.",
			Status:          entry.LedgerStatusProposed,
			RecallQualified: true,
			VisibilityTier:  int(ledger.VisibilityTier1RecallActive),
			CoveredIDs:      []string{backingOrchardA.ID, backingOrchardB.ID},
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

	for _, id := range []string{
		"lr-runtime-unregistered",
		"lr-global-no-inherit",
		"lr-project-global-no-inherit",
		"lr-scope-project-global-no-inherit",
		"lr-generic-project-no-inherit",
		"lr-runtime-mixed-backing",
		"lr-runtime-conflict-backing",
	} {
		got := poolEntryByID(t, pool, id)
		if markers := projectMarkersIn(got.Subjects); len(markers) != 0 {
			t.Errorf("%s unexpectedly carried project scope markers %v, want empty", id, markers)
		}
	}

	slotRule := poolEntryByID(t, pool, "lr-slot-priority-no-foreign")
	if len(slotRule.Subjects) > MaxSubjects {
		t.Fatalf("slot-priority subjects len = %d, want <= %d", len(slotRule.Subjects), MaxSubjects)
	}
	if markers := projectMarkersIn(slotRule.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("scoped rule markers = %v, want only [scope:project:orchard-app] without foreign backing marker", markers)
	}

	unanimousRule := poolEntryByID(t, pool, "lr-runtime-unanimous-backing")
	if markers := projectMarkersIn(unanimousRule.Subjects); !slices.Equal(markers, []string{"scope:project:orchard-app"}) {
		t.Fatalf("unanimous-backing runtime rule markers = %v, want [scope:project:orchard-app]", markers)
	}
}

func TestSharedPageRenderIndexMemoizesProjectMatchesBounded(t *testing.T) {
	st := syntheticProjectRegistryState()
	shared := &sharedPageRenderIndex{}
	if got := shared.matchProjectSlug(st, "acme/orchard-app"); got != "orchard-app" {
		t.Fatalf("first match = %q, want orchard-app", got)
	}
	if got := shared.matchProjectSlug(st, "acme/orchard-app"); got != "orchard-app" {
		t.Fatalf("memoized match = %q, want orchard-app", got)
	}
	if got := shared.matchProjectSlug(st, "orchard-app/kiln-service"); got != "" {
		t.Fatalf("multi-project match = %q, want empty", got)
	}
	for i := 0; i < maxProjectMatchMemo+32; i++ {
		_ = shared.matchProjectSlug(st, fmt.Sprintf("unregistered-item-%05d", i))
	}
	shared.matchMu.RLock()
	size := len(shared.matchMem)
	shared.matchMu.RUnlock()
	if size > maxProjectMatchMemo {
		t.Fatalf("shared match memo size = %d, exceeded cap %d", size, maxProjectMatchMemo)
	}
}
