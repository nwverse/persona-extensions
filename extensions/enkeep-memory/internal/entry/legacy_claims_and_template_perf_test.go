package entry

import (
	"cmp"
	"fmt"
	"reflect"
	"strings"
	"testing"

	xnorm "golang.org/x/text/unicode/norm"
)

func refClaimRefKind(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return ""
	}
	parts := strings.SplitN(ref, "/", 3)
	if parts[0] == "seed" && len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func refClaimName(s string) string {
	s = xnorm.NFC.String(s)
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func TestClaimRefKindAndClaimName_ParityAndZeroAllocs(t *testing.T) {
	refs := []string{
		"",
		"   ",
		"chats/session-001",
		"Chats/Session-001",
		"  AGENTS/Task-002/Sub ",
		"seed/profile/entry-1",
		"SEED/Chat/entry-2",
		"seed/only",
		"seed/",
		"seed",
		"plainref",
		"notes/garden/log",
		"İ/unicode-prefix",
		"【合成样例】关于/synth-doc",
		"chats /x",
		"seed /a/b",
		"notes\u3000/x",
	}
	for _, r := range refs {
		if got, want := ClaimRefKind(r), refClaimRefKind(r); got != want {
			t.Fatalf("ClaimRefKind(%q) = %q, want %q", r, got, want)
		}
	}

	names := []string{
		"",
		"   ",
		"project",
		"orchard-north",
		"space work",
		"  Orchard   North  ",
		"tab\tname",
		"line\nname",
		"Café",
		"Cafe\u0301",
		"【合成样例】温室清单",
	}
	for _, s := range names {
		if got, want := ClaimName(s), refClaimName(s); got != want {
			t.Fatalf("ClaimName(%q) = %q, want %q", s, got, want)
		}
	}

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	for _, r := range []string{"chats/session-001", "agents/task-002/sub", "seed/profile/item-1", "notes/log"} {
		allocs := testing.AllocsPerRun(200, func() {
			if ClaimRefKind(r) == "" {
				t.Fatal("empty ClaimRefKind")
			}
		})
		if allocs != 0 {
			t.Fatalf("ClaimRefKind(%q) allocs = %.1f, want 0", r, allocs)
		}
	}
	for _, s := range []string{"project", "orchard-north", "space work", "global"} {
		allocs := testing.AllocsPerRun(200, func() {
			if ClaimName(s) != s {
				t.Fatalf("ClaimName(%q) changed", s)
			}
		})
		if allocs != 0 {
			t.Fatalf("ClaimName(%q) allocs = %.1f, want 0", s, allocs)
		}
	}
}

func TestCompareClaimCoordAndFillCoordLastDays_Parity(t *testing.T) {
	coords := []ClaimCoord{
		{},
		{S: "S1", RK: "chats", Ws: "orchard-north"},
		{S: "S1", RK: "chats", Ws: "orchard-south"},
		{S: "S1", RK: "chats", Sp: "main", Ws: "orchard-north"},
		{S: "S1", RK: "agents", T: "agents/t1", Cls: "subagent"},
		{S: "S1", RK: "chats", T: "a\x00b"},
		{S: "S1", RK: "chats", T: "a\x1fb"},
		{S: "S1\x1fchats", RK: "", Ws: "orchard-north"},
	}
	for _, a := range coords {
		for _, b := range coords {
			want := cmp.Compare(claimCoordSortKey(a), claimCoordSortKey(b))
			got := compareClaimCoord(a, b)
			if got != want {
				t.Fatalf("compareClaimCoord(%+v, %+v) = %d, want %d", a, b, got, want)
			}
		}
	}

	// Verify FillCoordLastDays matches CoordDays(i) on multi-coord, multi-unit groups.
	cl := NewClaims()
	for i := 0; i < 6; i++ {
		obs, err := NewClaimObs(
			ClaimKey{Ss: ClaimDefaulted},
			"", "",
			fmt.Sprintf("chats/u-%02d", i%3),
			fmt.Sprintf("2026-12-%02d", 1+i*2),
			false,
			[]ClaimCoord{
				{S: SrcAssistant, Ws: fmt.Sprintf("proj-%d", i%4)},
				{S: SrcAssistant, Ws: fmt.Sprintf("proj-%d", (i+1)%4)},
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cl.Observe(obs); err != nil {
			t.Fatal(err)
		}
	}
	g := cl.G[0]
	gotLast := make([]string, len(g.P))
	g.FillCoordLastDays(gotLast)
	for i := range g.P {
		_, wantLast := g.CoordDays(i)
		if gotLast[i] != wantLast {
			t.Fatalf("FillCoordLastDays[%d] = %q, want %q", i, gotLast[i], wantLast)
		}
	}
}

func TestLegacyClaims_DifferentialParityAndAllocCaps(t *testing.T) {
	cases := []struct {
		name string
		e    *Entry
		born string
	}{
		{
			name: "single_evidence_single_scope",
			e: &Entry{
				ID:       "synth-leg-1",
				Facet:    Workflow,
				Status:   Stable,
				Origin:   Behavior,
				Count:    1,
				Scopes:   []Scope{{Kind: ScopeProject, Name: "orchard-north"}},
				Evidence: []Evidence{{Source: SrcAssistant, Ref: "chats/synth-1", Day: "2026-12-10", Workspace: "orchard-north", SessionClass: SessionDirectHuman, Authority: AuthDirectSelfStatement, Role: "user"}},
			},
		},
		{
			name: "single_evidence_about_born_and_chg",
			e: &Entry{
				ID:       "synth-leg-2",
				Facet:    Persona,
				Status:   Stable,
				Origin:   SelfReport,
				Count:    1,
				Scopes:   []Scope{{Kind: ScopeGlobal}},
				Evidence: []Evidence{{Source: SrcAbout, Ref: "about/profile-1", Day: "2026-12-01", Chg: true}},
			},
			born: ClaimBornAboutMe,
		},
		{
			name: "multi_evidence_history_truncated_and_dup_days",
			e: &Entry{
				ID:        "synth-leg-3",
				Facet:     Workflow,
				Status:    Stable,
				Origin:    Behavior,
				Count:     7,
				Situation: "when sorting library books",
				Exception: "except reference manuals",
				Leverage:  &Leverage{Reach: ReachProject, Horizon: "months"},
				Vt:        &ValidTime{F: "2026-12-05", T: "2027-01-31"},
				Scopes:    []Scope{{Kind: ScopeProject, Name: "Library-East"}, {Kind: ScopeObject, Name: "Reading Room"}},
				Evidence: []Evidence{
					{Source: SrcAssistant, Ref: "chats/u1", Day: "2026-12-01", Workspace: "library-east", Space: "reading room"},
					{Source: SrcAssistant, Ref: "chats/u1", Day: "2026-12-01", Workspace: "library-east", Space: "reading room"},
					{Source: SrcAssistant, Ref: "chats/u1", Day: "2026-12-03", Workspace: "library-east", Chg: true},
					{Source: SrcAssistant, Ref: "chats/u2", Day: "2026-12-02", Workspace: "orchard-north", Era: EraHistory},
					{Source: SrcAssistant, Ref: "chats/u3", Day: "2026-12-04", Workspace: "orchard-south"},
					{Source: SrcAssistant, Ref: "chats/u4", Day: "2026-12-05", Workspace: "bakery-west"},
					{Source: SrcAssistant, Ref: "chats/u5", Day: "2026-12-06", Workspace: "greenhouse-east"},
					{Source: SrcAssistant, Ref: "", Day: "2026-12-07"},
				},
			},
			born: ClaimBornOnboarding,
		},
		{
			name: "zero_evidence",
			e: &Entry{
				ID:     "synth-leg-4",
				Facet:  Workflow,
				Status: Stable,
				Origin: Behavior,
				Count:  2,
			},
		},
		{
			name: "single_evidence_space_before_slash_chats",
			e: &Entry{
				ID:       "synth-leg-5",
				Facet:    Workflow,
				Status:   Stable,
				Origin:   Behavior,
				Count:    1,
				Evidence: []Evidence{{Source: SrcAssistant, Ref: "chats /x", Day: "2026-12-10", Workspace: "orchard-north"}},
			},
		},
		{
			name: "single_evidence_space_before_slash_seed",
			e: &Entry{
				ID:       "synth-leg-6",
				Facet:    Workflow,
				Status:   Stable,
				Origin:   Behavior,
				Count:    1,
				Evidence: []Evidence{{Source: SrcAssistant, Ref: "seed /a/b", Day: "2026-12-10", Workspace: "orchard-north"}},
			},
		},
		{
			name: "single_evidence_ideographic_space_before_slash",
			e: &Entry{
				ID:       "synth-leg-7",
				Facet:    Workflow,
				Status:   Stable,
				Origin:   Behavior,
				Count:    1,
				Evidence: []Evidence{{Source: SrcAssistant, Ref: "notes\u3000/x", Day: "2026-12-10", Workspace: "orchard-north"}},
			},
		},
		{
			name: "multi_evidence_space_before_slash_refs",
			e: &Entry{
				ID:     "synth-leg-8",
				Facet:  Workflow,
				Status: Stable,
				Origin: Behavior,
				Count:  3,
				Evidence: []Evidence{
					{Source: SrcAssistant, Ref: "chats /x", Day: "2026-12-10", Workspace: "orchard-north"},
					{Source: SrcAssistant, Ref: "seed /a/b", Day: "2026-12-11", Workspace: "orchard-south"},
					{Source: SrcAssistant, Ref: "notes\u3000/x", Day: "2026-12-12", Workspace: "library-east"},
				},
			},
		},
	}

	// Compare LegacyClaims against an independent reference built via addSighting + NormalizeClaimKey.
	refLegacy := func(e *Entry, born string) (*Claims, error) {
		raw := ClaimKey{Ss: ClaimLegacy}
		for _, s := range e.Scopes {
			raw.Sc = append(raw.Sc, ClaimScope{K: s.Kind, N: s.Name})
		}
		if e.Leverage != nil {
			raw.R = e.Leverage.Reach
		}
		t := ClaimTime{}
		if e.Vt != nil {
			t.F, t.U = e.Vt.F, e.Vt.T
		} else {
			t.F, t.U = e.ValidFrom, e.ValidTo
		}
		if e.Leverage != nil {
			t.H = e.Leverage.Horizon
		}
		raw.T = &t
		raw.C = ClaimCond(e.Situation, e.Exception)
		firstDay := ""
		for _, ev := range e.Evidence {
			firstDay = minDay(firstDay, claimDay(ev.Day))
		}
		k, names, err := NormalizeClaimKey(raw, firstDay)
		if err != nil {
			return nil, err
		}
		g := ClaimGroup{SN: cloneNames(names), Sit: e.Situation, Exc: e.Exception, P: []ClaimCoord{}, U: []ClaimUnit{}}
		liveDays := map[string]bool{}
		allBorn := ClaimBornRowsOnly(born, e.Evidence)
		skipped := false
		for _, ev := range e.Evidence {
			ref := strings.TrimSpace(ev.Ref)
			day := claimDay(ev.Day)
			dn, okDay := claimDayNum(day)
			if ref == "" || !okDay {
				skipped = true
				continue
			}
			if strings.TrimSpace(ev.Era) != EraHistory {
				liveDays[ref+"\x1f"+day] = true
			}
			row := cleanClaimCoord(ClaimCoord{
				S: ev.Source, Sp: ev.Space, Ws: ev.Workspace,
				Cls: string(ev.SessionClass), Au: string(ev.Authority), Ro: ev.Role, Era: ev.Era,
			})
			row.RK = refClaimRefKind(ref)
			if (row.Sp == "" && row.Ws == "") || k.R == ReachOneOff {
				row.T = ref
			}
			g.addSighting(ref, dn, ev.Chg, []ClaimCoord{row})
		}
		if sum := len(liveDays); e.Count > sum {
			g.Tr = e.Count - sum
		}
		if allBorn && g.Tr == 0 && !skipped {
			k.B = born
			k, _, _ = NormalizeClaimKey(k, firstDay)
		} else {
			k.B = ""
		}
		g.K = k
		g.ID = ClaimGroupID(k)
		return &Claims{V: ClaimsVersion, Seen: ClaimsSeenDigest(e.Evidence), G: []ClaimGroup{g}}, nil
	}

	for _, tc := range cases {
		got, err := LegacyClaims(tc.e, tc.born)
		want, werr := refLegacy(tc.e, tc.born)
		if (err != nil) != (werr != nil) {
			t.Fatalf("%s: err=%v wantErr=%v", tc.name, err, werr)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: LegacyClaims diverged:\ngot:  %+v\nwant: %+v", tc.name, got, want)
		}
		if !got.GroupsWellFormed() {
			t.Fatalf("%s: LegacyClaims output is not GroupsWellFormed", tc.name)
		}
	}

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	single := cases[0].e
	allocs := testing.AllocsPerRun(100, func() {
		c, err := LegacyClaims(single, "")
		if err != nil || c == nil {
			t.Fatal(err)
		}
	})
	if allocs > 22 {
		t.Fatalf("LegacyClaims(single evidence, single scope) allocs = %.1f, want <= 22", allocs)
	}
}

func TestTemplateKeyAndTemplateQuotesMerged_Parity(t *testing.T) {
	samples := []string{
		"",
		"short",
		"12345678901",
		"123456789012",
		"  hello   world\tfrom\n greenhouse  ",
		"【合成样例】温室每日巡检记录模板句子",
		"【合成样例】 温室 每日\u3000巡检\t记录",
		"no-spaces-template-line-here",
	}
	for _, s := range samples {
		want := strings.Join(strings.Fields(s), "")
		if len([]rune(want)) < templateRunes {
			want = ""
		}
		if got := TemplateKey(s); got != want {
			t.Fatalf("TemplateKey(%q) = %q, want %q", s, got, want)
		}
	}

	const tplQuote = "【合成样例】请按统一园艺清单核对每日浇水记录并登记"
	entries := map[string]*Entry{
		"e1": {
			ID: "e1",
			Evidence: []Evidence{
				{Source: SrcAgent, Who: WhoSelf, Ref: "agents/s1", Quote: tplQuote},
				{Source: SrcAgent, Who: WhoSelf, Ref: "agents/s2", QuoteRef: "qref-tpl"},
			},
		},
		"e2": {
			ID: "e2",
			Evidence: []Evidence{
				{Source: SrcAgent, Who: WhoSelf, Ref: "agents/s3", QuoteRef: "qref-other"},
			},
		},
	}
	quoteOf := func(ev Evidence) string {
		switch ev.QuoteRef {
		case "qref-tpl":
			return tplQuote
		case "qref-other":
			return "【合成样例】单次出现的普通句子样本内容"
		}
		return ""
	}
	extra := map[string][]string{
		TemplateKey(tplQuote): {"agents/s-cold-3"},
	}
	got := TemplateQuotesMerged(entries, quoteOf, extra)
	if !got[TemplateKey(tplQuote)] || len(got) != 1 {
		t.Fatalf("TemplateQuotesMerged = %+v, want only %q", got, TemplateKey(tplQuote))
	}
}
