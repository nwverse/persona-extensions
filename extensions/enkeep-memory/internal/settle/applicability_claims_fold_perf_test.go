package settle

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestNormCoordFastPathParityAndZeroAllocs(t *testing.T) {
	samples := []string{
		"",
		"persona",
		"project-alpha",
		"space work",
		"agents/task-001",
		"\x00unrelated",
		"\x00other-space",
		"  Project  Alpha  ",
		"UPPER_CASE",
		"tab\there",
		"line\nbreak",
		"multi   space   inside",
		"leading ",
		" trailing",
		"   ",
		"Cafe\u00a0Latte",
		"ÜBER",
	}
	for _, s := range samples {
		want := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
		if got := normCoord(s); got != want {
			t.Fatalf("normCoord(%q) = %q, want %q", s, got, want)
		}
	}

	alreadyNorm := []string{"", "persona", "project-alpha", "space work", "agents/task-001", "\x00unrelated"}
	for _, s := range alreadyNorm {
		allocs := testing.AllocsPerRun(100, func() {
			if got := normCoord(s); got != s {
				t.Fatalf("normCoord(%q) = %q", s, got)
			}
		})
		if allocs != 0 {
			t.Fatalf("normCoord(%q) allocs = %.1f, want 0", s, allocs)
		}
	}
}

func TestClaimSupersededFastPathAndCondGrouping(t *testing.T) {
	// 1. Default reading (supersede=false) returns nil with zero allocations.
	rNoSup := readOne(t, buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-sup-1", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-sup-2", day: "2026-12-05", chg: true, rows: []entry.ClaimCoord{wsRow("project-alpha")}},
	), ClaimsContext{ID: "synth-sup-off", KnownProjects: []string{"project-alpha"}})
	sessBeta := sessionPlaceNode(sessProject("project-beta", now15))
	if got := claimSuperseded(rNoSup, sessBeta, now15); got != nil {
		t.Fatalf("claimSuperseded with supersede=false = %v, want nil", got)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = claimSuperseded(rNoSup, sessBeta, now15)
	}); allocs != 0 {
		t.Fatalf("claimSuperseded fast-path allocs = %.1f, want 0", allocs)
	}

	// 2. supersede=true but no direct TriLimited group with ChangeDay returns nil.
	rNoLimited := readClaims(buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-sup-3", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
		obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true}, unit: "chats/synth-sup-4", day: "2026-12-05", chg: true, rows: []entry.ClaimCoord{wsRow("project-alpha")}},
	), ClaimsContext{ID: "synth-sup-nolim"}, true)
	if got := claimSuperseded(rNoLimited, sessBeta, now15); got != nil {
		t.Fatalf("claimSuperseded without TriLimited direct group = %v, want nil", got)
	}

	// 3. supersede=true with multiple conditions (K.C) only supersedes matching condition.
	cMultiCond := buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, sit: "when deploying release builds", unit: "chats/synth-sup-c1", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, sit: "when reviewing documentation", unit: "chats/synth-sup-c2", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, D: true}, sit: "when deploying release builds", unit: "chats/synth-sup-c3", day: "2026-12-05", chg: true, rows: []entry.ClaimCoord{wsRow("project-alpha")}},
	)
	rMultiCond := readClaims(cMultiCond, ClaimsContext{ID: "synth-sup-cond", KnownProjects: []string{"project-alpha"}}, true)
	var deployCond string
	for _, g := range rMultiCond.Groups {
		if g.App.Place.Value == TriLimited {
			deployCond = g.Group.K.C
			break
		}
	}
	if deployCond == "" {
		t.Fatal("expected non-empty condition key on limited group")
	}
	supBeta := claimSuperseded(rMultiCond, sessBeta, now15)
	if supBeta == nil {
		t.Fatal("expected supersession at project-beta for matching condition")
	}
	supCount := 0
	for i, s := range supBeta {
		if s {
			supCount++
			if rMultiCond.Groups[i].Group.K.C != deployCond || rMultiCond.Groups[i].App.Place.Value != TriUnlimited {
				t.Fatalf("unexpected superseded group %d: K.C=%q place=%s", i, rMultiCond.Groups[i].Group.K.C, rMultiCond.Groups[i].App.Place.Value)
			}
		}
	}
	if supCount != 1 {
		t.Fatalf("superseded group count = %d, want 1", supCount)
	}
	// On the limited line (project-alpha), nothing is superseded.
	sessAlpha := sessionPlaceNode(sessProject("project-alpha", now15))
	if got := claimSuperseded(rMultiCond, sessAlpha, now15); got != nil {
		t.Fatalf("claimSuperseded on limited line = %v, want nil", got)
	}
}

func buildLargeSyntheticContainer(t *testing.T, totalGroups, distinctTasks int, opts struct {
	addTimedSame   bool
	addTimedDiff   bool
	addMultiActors bool
	addCorrections bool
	narrowingFlip  bool
}) (ClaimsReading, []ClaimsCorrection) {
	t.Helper()
	var specs []obsSpec
	knownProjects := []string{"project-core", "project-timed", "project-ops", "project-beta"}

	for i := 0; i < totalGroups; i++ {
		taskID := fmt.Sprintf("agents/synth-task-%04d", i%distinctTasks)
		day := fmt.Sprintf("2026-11-%02d", (i%28)+1)
		key := entry.ClaimKey{
			Ss: entry.ClaimStated,
		}
		sit := fmt.Sprintf("synthetic workflow condition %04d", i)
		coord := entry.ClaimCoord{
			S:   "S3",
			T:   taskID,
			RK:  "agents",
			Cls: string(entry.SessionCodingAgent),
			Ro:  "user",
		}
		if opts.addMultiActors && i%50 == 0 {
			key.To = []string{string(ActorWorker)}
		}
		if opts.addTimedSame && i == 0 {
			key.D = true
			key.T = &entry.ClaimTime{F: "2026-12-01", U: "2026-12-31"}
			coord = mainRow()
		}
		if opts.addTimedDiff && i == 1 {
			key.D = true
			key.Sc = scProject("project-timed")
			key.T = &entry.ClaimTime{U: "2026-12-20"}
			coord = wsRow("project-timed")
		}
		if opts.addTimedDiff && i == 2 {
			key.D = true
			key.Sc = scProject("project-core")
			key.T = &entry.ClaimTime{U: "2026-12-25"}
			coord = wsRow("project-core")
		}
		specs = append(specs, obsSpec{
			key:  key,
			sit:  sit,
			unit: fmt.Sprintf("agents/synth-unit-%04d", i),
			day:  day,
			rows: []entry.ClaimCoord{coord},
		})
	}

	var corrs []ClaimsCorrection
	if opts.addCorrections {
		corrs = append(corrs,
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-lc-1",
				At:    "2026-12-02T00:00:00Z",
				Type:  ApplicabilityNotHere,
				Place: &Place{System: SystemPersona, Project: "project-ops"},
			}},
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-lc-2",
				At:    "2026-12-03T00:00:00Z",
				Type:  ApplicabilityHereToo,
				Place: &Place{System: SystemPersona, Project: "project-ops", Task: "agents/synth-reopen"},
			}},
		)
	}
	if opts.narrowingFlip {
		corrs = append(corrs,
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-nf-1",
				At:    "2026-12-02T00:00:00Z",
				Type:  ApplicabilityNotHere,
				Place: &Place{System: SystemPersona, Space: "space-ops"},
			}},
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-nf-2",
				At:    "2026-12-03T00:00:00Z",
				Type:  ApplicabilityHereToo,
				Place: &Place{System: SystemPersona, Space: "space-ops", Project: "project-beta"},
			}},
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-nf-3",
				At:    "2026-12-04T00:00:00Z",
				Type:  ApplicabilityNotHere,
				Place: &Place{System: SystemPersona, Space: "space-other", Project: "project-beta"},
			}},
			ClaimsCorrection{Event: ApplicabilityCorrection{
				ID:    "corr-nf-4",
				At:    "2026-12-05T00:00:00Z",
				Type:  ApplicabilityHereToo,
				Place: &Place{System: SystemPersona, Space: "space-other", Project: "project-beta", Task: "agents/synth-other-reopen"},
			}},
		)
	}

	c := buildClaims(t, specs...)
	r := ReadClaims(c, ClaimsContext{
		ID:            "synth-large-container",
		KnownProjects: knownProjects,
		Corrections:   corrs,
	})
	if len(r.Groups) != totalGroups {
		t.Fatalf("buildLargeSyntheticContainer produced %d groups, want %d", len(r.Groups), totalGroups)
	}
	return r, corrs
}

func TestFoldForWireOnlineVsFullSelfCheckParity(t *testing.T) {
	type parityCase struct {
		name              string
		reading           ClaimsReading
		corrections       []ClaimsCorrection
		now               string
		expectNarrowFlip  bool
		expectNoSend      bool
		expectNoSendCause string
	}

	// Build over-32 user exclusions case.
	var user33 []ClaimsCorrection
	for i := 0; i < 33; i++ {
		p := Place{System: SystemPersona, Project: fmt.Sprintf("project-excl-%02d", i)}
		user33 = append(user33, ClaimsCorrection{Event: ApplicabilityCorrection{
			ID:    fmt.Sprintf("u33-%02d", i),
			At:    fmt.Sprintf("2026-12-02T00:%02d:00Z", i),
			Type:  ApplicabilityNotHere,
			Place: &p,
		}})
	}
	cGlobal := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true},
		unit: "chats/synth-p-g", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
	})

	// Build mixed 30 user + 5 reading exclusions (drops reading, stays sendable).
	var mixed35 []ClaimsCorrection
	for i := 0; i < 30; i++ {
		p := Place{System: SystemPersona, Project: fmt.Sprintf("project-u-%02d", i)}
		mixed35 = append(mixed35, ClaimsCorrection{Event: ApplicabilityCorrection{
			ID: fmt.Sprintf("mu-%02d", i), At: fmt.Sprintf("2026-12-02T00:%02d:00Z", i),
			Type: ApplicabilityNotHere, Place: &p,
		}})
	}
	for i := 0; i < 5; i++ {
		p := Place{System: SystemPersona, Project: fmt.Sprintf("project-r-%02d", i)}
		mixed35 = append(mixed35, ClaimsCorrection{
			Event: ApplicabilityCorrection{
				ID: fmt.Sprintf("mr-%02d", i), At: fmt.Sprintf("2026-12-02T01:%02d:00Z", i),
				Type: ApplicabilityNotHere, Place: &p,
			},
			Reading: true,
		})
	}
	cIndirectGlobal := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Ss: entry.ClaimStated},
		unit: "chats/synth-p-ig", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
	})

	// Reincluded without narrowing downgrade.
	corrReincClean := []ClaimsCorrection{
		{Event: ApplicabilityCorrection{ID: "rc-1", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Project: "project-beta"}}},
		{Event: ApplicabilityCorrection{ID: "rc-2", At: "2026-12-03T00:00:00Z", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Project: "project-beta", Task: "agents/synth-reopen"}}},
	}

	// Reincluded WITH narrowing downgrade (cross-space same project name collides on wire
	// under hubReincluded=true; both exclusions have reopened descendants so hubReincluded=false
	// drops both cleanly with zero violations).
	corrReincNarrow := []ClaimsCorrection{
		{Event: ApplicabilityCorrection{ID: "rn-1", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Space: "space-ops"}}},
		{Event: ApplicabilityCorrection{ID: "rn-2", At: "2026-12-03T00:00:00Z", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Space: "space-ops", Project: "project-beta"}}},
		{Event: ApplicabilityCorrection{ID: "rn-3", At: "2026-12-04T00:00:00Z", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Space: "space-other", Project: "project-beta"}}},
		{Event: ApplicabilityCorrection{ID: "rn-4", At: "2026-12-05T00:00:00Z", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Space: "space-other", Project: "project-beta", Task: "agents/synth-other-reopen"}}},
	}

	// ExcludeAll with no widening -> FoldNoSendExcludedEverywhere.
	corrExclAll := []ClaimsCorrection{
		{Event: ApplicabilityCorrection{ID: "ea-1", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere, All: true}},
	}

	// Actor exclusion + multi-actor coupled groups.
	corrActorExcl := []ClaimsCorrection{
		{Event: ApplicabilityCorrection{ID: "ae-1", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere, Actor: ActorBackground}},
	}

	// Large 350-group container with 250 distinct UsedAt tasks + differing deadlines.
	largeDiffR, largeDiffCorrs := buildLargeSyntheticContainer(t, 350, 250, struct {
		addTimedSame   bool
		addTimedDiff   bool
		addMultiActors bool
		addCorrections bool
		narrowingFlip  bool
	}{addTimedDiff: true, addMultiActors: true, addCorrections: true})

	// Large 320-group container with narrowing downgrade under hubReincluded.
	largeNarrowR, largeNarrowCorrs := buildLargeSyntheticContainer(t, 320, 220, struct {
		addTimedSame   bool
		addTimedDiff   bool
		addMultiActors bool
		addCorrections bool
		narrowingFlip  bool
	}{addTimedSame: true, narrowingFlip: true})

	cases := []parityCase{
		{
			name: "single_unstated_project",
			reading: readOne(t, buildClaims(t, obsSpec{
				key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: "chats/synth-p1", day: "2026-12-01",
				rows: []entry.ClaimCoord{wsRow("project-alpha")},
			}), ClaimsContext{ID: "synth-p1", KnownProjects: []string{"project-alpha"}}),
			now: now15,
		},
		{
			name: "single_limited_project_in_space",
			reading: readOne(t, buildClaims(t, obsSpec{
				key: entry.ClaimKey{Ss: entry.ClaimStated, D: true, R: entry.ReachProject}, unit: "chats/synth-p2", day: "2026-12-01",
				rows: []entry.ClaimCoord{{S: "S1", Sp: "space-work", Ws: "project-alpha", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
			}), ClaimsContext{ID: "synth-p2", KnownProjects: []string{"project-alpha"}}),
			now: now15,
		},
		{
			name: "multi_differing_deadlines_with_todo_end",
			reading: readOne(t, buildClaims(t,
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-a"), Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-20"}}, unit: "chats/synth-p3a", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-a")}},
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-b"), Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{Todo: "todo-open-1"}}, unit: "chats/synth-p3b", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-b")}},
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-c"), Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{Todo: "todo-done-2"}}, unit: "chats/synth-p3c", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-c")}},
			), ClaimsContext{
				ID:            "synth-p3",
				KnownProjects: []string{"project-a", "project-b", "project-c"},
				TodoClosed:    map[string]string{"todo-done-2": "2026-12-18"},
			}),
			now: now15,
		},
		{
			name: "timed_with_later_direct_restart",
			reading: readOne(t, buildClaims(t,
				obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}}, unit: "chats/synth-p4a", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
				obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true}, unit: "chats/synth-p4b", day: "2026-12-12", rows: []entry.ClaimCoord{wsRow("project-reopen")}},
				obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true}, unit: "chats/synth-p4c", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-older")}},
			), ClaimsContext{ID: "synth-p4", KnownProjects: []string{"project-reopen", "project-older"}}),
			now: now15,
		},
		{
			name:        "reincluded_no_narrowing_downgrade",
			reading:     ReadClaims(cGlobal, ClaimsContext{ID: "synth-p5", Corrections: corrReincClean}),
			corrections: corrReincClean,
			now:         now15,
		},
		{
			name:             "reincluded_triggers_narrowing_downgrade",
			reading:          ReadClaims(cGlobal, ClaimsContext{ID: "synth-p6", Corrections: corrReincNarrow}),
			corrections:      corrReincNarrow,
			now:              now15,
			expectNarrowFlip: true,
		},
		{
			name: "multi_actor_coupled_with_exclusion",
			reading: readOne(t, buildClaims(t,
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-a"), Ss: entry.ClaimStated, D: true, To: []string{string(ActorMain)}}, unit: "chats/synth-p7a", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-a")}},
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-b"), Ss: entry.ClaimStated, D: true, To: []string{string(ActorWorker), string(ActorLeader)}, T: &entry.ClaimTime{U: "2026-12-28"}}, unit: "agents/synth-p7b", day: "2026-12-02", rows: []entry.ClaimCoord{agentRow("project-b")}},
			), ClaimsContext{ID: "synth-p7", KnownProjects: []string{"project-a", "project-b"}, Corrections: corrActorExcl}),
			corrections: corrActorExcl,
			now:         now15,
		},
		{
			name:              "no_groups_empty",
			reading:           ClaimsReading{ID: "synth-p8-empty"},
			now:               now15,
			expectNoSend:      true,
			expectNoSendCause: FoldNoSendNoGroups,
		},
		{
			name:              "no_group_user_rejected",
			reading:           ClaimsReading{ID: "synth-p8-rej", NoGroupReason: NoGroupUserRejected},
			now:               now15,
			expectNoSend:      true,
			expectNoSendCause: NoGroupUserRejected,
		},
		{
			name:              "no_group_expired",
			reading:           ClaimsReading{ID: "synth-p8-exp", NoGroupReason: NoGroupExpired},
			now:               now15,
			expectNoSend:      true,
			expectNoSendCause: NoGroupExpired,
		},
		{
			name:    "no_group_unstated_synthesizes",
			reading: ClaimsReading{ID: "synth-p8-uns", NoGroupReason: NoGroupUnstated},
			now:     now15,
		},
		{
			name:              "excluded_everywhere_no_live_groups",
			reading:           ReadClaims(cGlobal, ClaimsContext{ID: "synth-p9", Corrections: corrExclAll}),
			corrections:       corrExclAll,
			now:               now15,
			expectNoSend:      true,
			expectNoSendCause: FoldNoSendExcludedEverywhere,
		},
		{
			name:              "over_32_user_exclusions_nosend",
			reading:           ReadClaims(cGlobal, ClaimsContext{ID: "synth-p10", Corrections: user33}),
			corrections:       user33,
			now:               now15,
			expectNoSend:      true,
			expectNoSendCause: FoldNoSendUserExclusionsOver32,
		},
		{
			name:        "mixed_30_user_5_reading_exclusions_drops_reading",
			reading:     ReadClaims(cIndirectGlobal, ClaimsContext{ID: "synth-p11", Corrections: mixed35}),
			corrections: mixed35,
			now:         now15,
		},
		{
			name: "supersession_enabled",
			reading: readClaims(buildClaims(t,
				obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-p12a", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
				obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-p12b", day: "2026-12-05", chg: true, rows: []entry.ClaimCoord{wsRow("project-alpha")}},
			), ClaimsContext{ID: "synth-p12", KnownProjects: []string{"project-alpha"}}, true),
			now: now15,
		},
		{
			name: "external_system_and_space_project_mixed",
			reading: readOne(t, buildClaims(t,
				obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: "threads/synth-p13a", day: "2026-12-01", rows: []entry.ClaimCoord{{S: "legacy-tracker", Ws: "project-old"}}},
				obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: "chats/synth-p13b", day: "2026-12-02", rows: []entry.ClaimCoord{{S: "S1", Sp: "space-work", Ws: "project-new", Cls: string(entry.SessionDirectHuman), Ro: "user"}}},
			), ClaimsContext{ID: "synth-p13", KnownProjects: []string{"project-new"}}),
			now: now15,
		},
		{
			name:        "large_350_groups_250_tasks_differing_deadlines_and_corrections",
			reading:     largeDiffR,
			corrections: largeDiffCorrs,
			now:         now15,
		},
		{
			name:             "large_320_groups_220_tasks_narrowing_downgrade",
			reading:          largeNarrowR,
			corrections:      largeNarrowCorrs,
			now:              now15,
			expectNarrowFlip: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, hubReinc := range []bool{false, true} {
				got := FoldForWire(tc.reading, tc.corrections, tc.now, hubReinc)
				want := FoldForWireWithFullSelfCheck(tc.reading, tc.corrections, tc.now, hubReinc)

				if !reflect.DeepEqual(got.Where, want.Where) {
					t.Fatalf("hubReinc=%v Where mismatch:\ngot:  %+v\nwant: %+v", hubReinc, got.Where, want.Where)
				}
				if !reflect.DeepEqual(got.Who, want.Who) {
					t.Fatalf("hubReinc=%v Who mismatch:\ngot:  %+v\nwant: %+v", hubReinc, got.Who, want.Who)
				}
				if !reflect.DeepEqual(got.When, want.When) {
					t.Fatalf("hubReinc=%v When mismatch:\ngot:  %+v\nwant: %+v", hubReinc, got.When, want.When)
				}
				if !reflect.DeepEqual(got.Deadlines, want.Deadlines) {
					t.Fatalf("hubReinc=%v Deadlines mismatch:\ngot:  %+v\nwant: %+v", hubReinc, got.Deadlines, want.Deadlines)
				}
				if got.NoSend != want.NoSend || got.NoSendReason != want.NoSendReason {
					t.Fatalf("hubReinc=%v NoSend mismatch: got (%v, %q), want (%v, %q)",
						hubReinc, got.NoSend, got.NoSendReason, want.NoSend, want.NoSendReason)
				}
				if !reflect.DeepEqual(got.ReadingExcluded, want.ReadingExcluded) ||
					!reflect.DeepEqual(got.ReadingReincluded, want.ReadingReincluded) ||
					!reflect.DeepEqual(got.ReincludedParents, want.ReincludedParents) {
					t.Fatalf("hubReinc=%v sidecars mismatch:\ngot:  excl=%+v reinc=%+v parents=%+v\nwant: excl=%+v reinc=%+v parents=%+v",
						hubReinc, got.ReadingExcluded, got.ReadingReincluded, got.ReincludedParents,
						want.ReadingExcluded, want.ReadingReincluded, want.ReincludedParents)
				}
				if len(got.Violations) != 0 || len(want.Violations) != 0 {
					t.Fatalf("hubReinc=%v unexpected violations: got=%v want=%v", hubReinc, got.Violations, want.Violations)
				}

				// Verify CheckFoldNoSend matches FoldForWire 100%.
				ns, nsReason := CheckFoldNoSend(tc.reading, tc.corrections, hubReinc)
				if ns != got.NoSend || nsReason != got.NoSendReason {
					t.Fatalf("hubReinc=%v CheckFoldNoSend = (%v, %q), want (%v, %q)",
						hubReinc, ns, nsReason, got.NoSend, got.NoSendReason)
				}
				if tc.expectNoSend && (!ns || nsReason != tc.expectNoSendCause) {
					t.Fatalf("hubReinc=%v expected NoSend (%q), got (%v, %q)", hubReinc, tc.expectNoSendCause, ns, nsReason)
				}
			}

			if tc.expectNarrowFlip {
				// Narrowing downgrade under hubReincluded=true must fall back to
				// hubReincluded=false (dropping Reincluded and recording ExclusionDrop).
				wTrue := FoldForWire(tc.reading, tc.corrections, tc.now, true)
				wFalse := FoldForWire(tc.reading, tc.corrections, tc.now, false)
				if len(wTrue.Where.Reincluded) != 0 {
					t.Fatalf("expected narrowing downgrade to drop Reincluded, got %+v", wTrue.Where.Reincluded)
				}
				if !reflect.DeepEqual(wTrue.Where, wFalse.Where) {
					t.Fatalf("narrowing downgrade must match hubReincluded=false Where:\ntrue:  %+v\nfalse: %+v", wTrue.Where, wFalse.Where)
				}
			}
		})
	}
}

func TestFoldForWireLargeContainerPerfRegression(t *testing.T) {
	counting, selfCheck := withClaimPerfCounters(t)

	// 400 groups x 300 distinct UsedAt task IDs with TriLimited time + corrections + reincluded.
	rTimed, corrs := buildLargeSyntheticContainer(t, 400, 300, struct {
		addTimedSame   bool
		addTimedDiff   bool
		addMultiActors bool
		addCorrections bool
		narrowingFlip  bool
	}{addTimedSame: true, addTimedDiff: true, addCorrections: true})

	counting.Store(0)
	selfCheck.Store(0)
	start := time.Now()
	w := FoldForWire(rTimed, corrs, now15, true)
	elapsed := time.Since(start)

	if n := selfCheck.Load(); n != 0 {
		t.Fatalf("large container online FoldForWire full self-check calls = %d, want 0", n)
	}
	// With equivalence-class compression, claimCounting must stay orders of
	// magnitude below the uncompressed 300+ places x 5 actors matrix (1500+).
	if c := counting.Load(); c > 150 {
		t.Fatalf("large container FoldForWire claimCounting calls = %d, want <= 150 (compression failed)", c)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("large container FoldForWire took %v, want < 2s", elapsed)
	}
	if w.NoSend || len(w.Violations) != 0 {
		t.Fatalf("large container unexpected NoSend=%v Violations=%v", w.NoSend, w.Violations)
	}

	// Verify CheckFoldNoSend runs zero claimCounting calls and sub-millisecond.
	counting.Store(0)
	nsStart := time.Now()
	noSend, reason := CheckFoldNoSend(rTimed, corrs, true)
	nsElapsed := time.Since(nsStart)
	if noSend || reason != "" {
		t.Fatalf("CheckFoldNoSend on live large container = (%v, %q), want (false, \"\")", noSend, reason)
	}
	if c := counting.Load(); c != 0 {
		t.Fatalf("CheckFoldNoSend claimCounting calls = %d, want 0", c)
	}
	if nsElapsed > 500*time.Millisecond {
		t.Fatalf("CheckFoldNoSend took %v, want < 500ms", nsElapsed)
	}
}
