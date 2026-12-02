package graph

import (
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are strictly synthetic placeholders.

func derivedTokensOf(list []entry.DerivedAlias) []string {
	out := make([]string, 0, len(list))
	for _, da := range list {
		out = append(out, da.Token)
	}
	return out
}

func TestPersonDerivedAliasesFromGraph_Filters(t *testing.T) {
	st := &store.State{
		Contacts: map[string]*entry.Contact{
			"person:p1": {Name: "Alice Lin", Aliases: nil},
			"person:p2": {Name: "David Cole", Aliases: nil},
		},
		Graph: &store.Graph{
			Nodes: map[string]*store.Node{
				"n-p1": {
					ID:     "n-p1",
					Type:   "person",
					Name:   "Alice Lin",
					Status: "active",
					Refs:   []string{"people/p1"},
					Aliases: []store.Alias{
						// Filter 1: NFKC + whitespace + case equal to own main name -> dropped
						{Name: "  ＡＬＩＣＥ   Ｌｉｎ ", From: "extract"},
						{Name: "alice lin", From: "extract"},
						{Name: "person:Alice Lin", From: "v04_prefix_strip"},
						// Filter 2: single char, 2-letter Latin, pure digits, generic titles, paths -> dropped
						{Name: "林", From: "extract"},
						{Name: "Al", From: "extract"},
						{Name: "10086", From: "extract"},
						{Name: "Manager", From: "extract"},
						{Name: "老板", From: "extract"},
						{Name: "同事", From: "extract"},
						{Name: "org/lead", From: "extract"},
						// Valid globally unique true aliases -> kept
						{Name: "Alix", From: "extract", Evidence: &store.Evidence{Chat: "chats/team", Day: "2026-11-28", N: 4}},
						{Name: "林星河", From: "owner"},
					},
				},
				// Merged node into n-p1 belongs to the SAME person -> does not self-collide, emits graph_merge.
				"n-p1-merged": {
					ID:         "n-p1-merged",
					Type:       "person",
					Name:       "Riven",
					Status:     "active",
					MergedInto: "n-p1",
				},
				"n-p2": {
					ID:     "n-p2",
					Type:   "person",
					Name:   "David Cole",
					Status: "active",
					Refs:   []string{"people/p2"},
					Aliases: []store.Alias{
						{Name: "Davy", From: "extract"},
					},
				},
			},
		},
	}

	got := PersonDerivedAliasesFromGraph(st)
	if len(got) != 2 {
		t.Fatalf("got derived alias map for %d persons, want 2: %+v", len(got), got)
	}

	p1 := got["person:p1"]
	toks := derivedTokensOf(p1)
	want := []string{"林星河", "Riven", "Alix"}
	if !slices.Equal(toks, want) {
		t.Fatalf("person:p1 derived tokens = %v, want %v (full=%+v)", toks, want, p1)
	}
	if p1[0].From != "graph_owner" || p1[1].From != "graph_merge" || p1[2].From != "graph_extract" {
		t.Fatalf("unexpected From priority order: %+v", p1)
	}
	if p1[2].Evidence == "" {
		t.Fatalf("expected non-empty Evidence on Alix: %+v", p1[2])
	}

	// Hard invariant: PersonDerivedAliasesFromGraph is strictly read-only and never touches Contact.Aliases.
	if len(st.Contacts["person:p1"].Aliases) != 0 || len(st.Contacts["person:p2"].Aliases) != 0 {
		t.Fatalf("Contact.Aliases was mutated: p1=%v p2=%v", st.Contacts["person:p1"].Aliases, st.Contacts["person:p2"].Aliases)
	}
}

func TestPersonDerivedAliasesFromGraph_I7SubstringCollision(t *testing.T) {
	st := &store.State{
		Contacts: map[string]*entry.Contact{
			"person:a":       {Name: "陈星宇"},
			"person:b":       {Name: "张明远"},
			"person:c":       {Name: "Daniel Park"},
			"person:d":       {Name: "Max"},
			"person:e":       {Name: "Li"},
			"person:removed": {Name: "凌霄", Manual: "removed"},
		},
		Graph: &store.Graph{
			Nodes: map[string]*store.Node{
				"n-a": {
					ID:     "n-a",
					Type:   "person",
					Name:   "陈星宇",
					Status: "active",
					Refs:   []string{"people/a"},
					Aliases: []store.Alias{
						// I-7 forward CJK substring collision: "明远" is a substring of active contact "张明远" -> EXCLUDE
						{Name: "明远", From: "extract"},
						// I-7 forward CJK substring collision against another node's alias "小星辰" -> EXCLUDE
						{Name: "星辰", From: "extract"},
						// I-7 forward short English substring collision: "Dan" is a substring of "Daniel Park" -> EXCLUDE
						{Name: "Dan", From: "extract"},
						// I-7 reverse substring collision: "MaxCarter" contains active person "Max" -> EXCLUDE
						{Name: "MaxCarter", From: "extract"},
						// Exact collision with another active node's alias "SharedNick" -> EXCLUDE
						{Name: "SharedNick", From: "extract"},
						// Non-substantive 2-letter contact "Li" must NOT falsely block unrelated valid alias "Alice" -> KEEP
						{Name: "Alice", From: "extract"},
						// Removed contact ("凌霄") and archived node ("Zed") must NOT block valid aliases -> KEEP
						{Name: "凌霄", From: "extract"},
						{Name: "Zed", From: "extract"},
					},
				},
				"n-b": {
					ID:     "n-b",
					Type:   "person",
					Name:   "张明远",
					Status: "active",
					Refs:   []string{"people/b"},
					Aliases: []store.Alias{
						{Name: "小星辰", From: "extract"},
						{Name: "SharedNick", From: "extract"},
					},
				},
				"n-c": {
					ID:     "n-c",
					Type:   "person",
					Name:   "Daniel Park",
					Status: "active",
					Refs:   []string{"people/c"},
				},
				"n-d": {
					ID:     "n-d",
					Type:   "person",
					Name:   "Max",
					Status: "active",
					Refs:   []string{"people/d"},
				},
				"n-archived": {
					ID:     "n-archived",
					Type:   "person",
					Name:   "Zed",
					Status: "archived",
				},
			},
		},
	}

	got := PersonDerivedAliasesFromGraph(st)
	toks := derivedTokensOf(got["person:a"])

	for _, forbidden := range []string{"明远", "星辰", "Dan", "MaxCarter", "SharedNick"} {
		if slices.Contains(toks, forbidden) {
			t.Errorf("I-7 collision token %q leaked into person:a DerivedAliases: %v", forbidden, toks)
		}
	}
	for _, required := range []string{"Alice", "凌霄", "Zed"} {
		if !slices.Contains(toks, required) {
			t.Errorf("valid non-colliding token %q missing from person:a DerivedAliases: %v", required, toks)
		}
	}
	// SharedNick must also be excluded from person:b.
	if slices.Contains(derivedTokensOf(got["person:b"]), "SharedNick") {
		t.Errorf("exact collision token SharedNick leaked into person:b DerivedAliases: %v", derivedTokensOf(got["person:b"]))
	}
}
