package store

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestBackfillSeenSessionsDryRunApplyCorrectionAndIdempotence(t *testing.T) {
	st := &State{
		Version: Version,
		SeenSessions: map[string]*SeenSession{
			// 1. Previously valid but mislabeled direct_human with ByPersona=true -> must correct to dispatched_task.
			"host-a/ses-mislabeled": {
				Title:        "Synthetic worker session",
				ByPersona:    true,
				SessionClass: entry.SessionDirectHuman,
			},
			// 2. Previously valid direct_human with strong relay first message -> must correct to dispatched_task.
			"host-a/ses-relay-strong": {
				Title:        "Synthetic task run",
				SessionClass: entry.SessionDirectHuman,
			},
			// 3. Previously dispatched_task/ByPersona revoked by authoritative platform origin -> direct_human.
			"host-a/ses-false-disp": {
				Title:              "Human debugging",
				ByPersona:          true,
				SessionClass:       entry.SessionDispatchedTask,
				SessionClassReason: "by_persona",
			},
			// 4. Legacy enkeep.ses_* mislabeled direct_human with no reason -> cleared when revoke enabled.
			"host-a/enkeep.ses_0007": {
				Title:        "Legacy session",
				SessionClass: entry.SessionDirectHuman,
			},
		},
		Entries: map[string]*entry.Entry{
			"e-1": {
				ID:     "e-1",
				Facet:  entry.Interaction,
				Grain:  entry.Action,
				Status: entry.Stable,
				Evidence: []entry.Evidence{
					{
						Source:       entry.SrcAgent,
						Ref:          "agents/host-a/ses-mislabeled",
						Day:          "2026-12-10",
						Who:          entry.WhoSelf,
						Role:         "user",
						Authority:    entry.AuthDirectSelfStatement,
						SessionClass: entry.SessionDirectHuman,
						Quote:        "Sensitive synthetic quote that must never be mutated or printed",
					},
					{
						Source:       entry.SrcAgent,
						Ref:          "agents/host-a/ses-false-disp",
						Day:          "2026-12-11",
						Who:          entry.WhoSelf,
						Role:         "user",
						Authority:    entry.AuthDirectSelfStatement,
						SessionClass: entry.SessionDirectHuman,
						Quote:        "Keep deploy steps atomic",
					},
					{
						Source: entry.SrcAgent,
						Ref:    "agents/host-a/enkeep.ses_0007",
						Day:    "2026-12-12",
						Who:    entry.WhoSelf,
						Role:   "user",
						Quote:  "Legacy unknown quote",
					},
				},
			},
		},
	}

	evBefore, err := json.Marshal(st.Entries)
	if err != nil {
		t.Fatal(err)
	}

	obs := map[string]SessionBackfillObservation{
		"host-a/ses-relay-strong": {
			FirstMsgOrigin: "user",
			FirstMsgText:   "<persona-context kind=\"task\">brief</persona-context>\nRun synthetic verification",
			Cwd:            "/workspace/_worktrees/task-todo_0099",
		},
		"host-a/ses-false-disp": {
			HasAuthoritativeOrigin: true,
			StartedByPersona:       false,
			FirstMsgOrigin:         "user",
			SuggestedClass:         entry.SessionDirectHuman,
		},
	}

	// 1. Dry-run must leave SeenSessions, SessionBackfillVersion, and Entries untouched.
	dryRep := BackfillSeenSessions(st, SessionBackfillOptions{
		DryRun:                      true,
		Observations:                obs,
		RevokeUnverifiedDirectHuman: true,
	})
	if dryRep.Updated != 4 || dryRep.CorrectedFromValid != 4 {
		t.Fatalf("dry-run report = %+v, want Updated=4 CorrectedFromValid=4", dryRep)
	}
	if st.SessionBackfillVersion != 0 || st.SeenSessions["host-a/ses-mislabeled"].SessionClass != entry.SessionDirectHuman {
		t.Fatalf("dry-run mutated state: version=%d class=%q", st.SessionBackfillVersion, st.SeenSessions["host-a/ses-mislabeled"].SessionClass)
	}
	if dryRep.OwnerQuotesDefault.Direct != 1 || dryRep.OwnerQuotesDefault.LegacyUnknown != 1 || dryRep.OwnerQuotesDefault.Automated != 1 {
		t.Fatalf("unexpected dry-run S4 buckets (default): %+v", dryRep.OwnerQuotesDefault)
	}
	if dryRep.OwnerQuotesStrict.Direct != 1 || dryRep.OwnerQuotesStrict.LegacyUnknown != 1 || dryRep.OwnerQuotesStrict.Automated != 1 {
		t.Fatalf("unexpected dry-run S4 buckets (strict): %+v", dryRep.OwnerQuotesStrict)
	}

	// 2. Apply updates SeenSessions only, never mutates Entries/Evidence or State.Version.
	applyRep := BackfillSeenSessions(st, SessionBackfillOptions{
		DryRun:                      false,
		Observations:                obs,
		RevokeUnverifiedDirectHuman: true,
	})
	if applyRep.Updated != 4 || applyRep.CorrectedFromValid != 4 {
		t.Fatalf("apply report = %+v", applyRep)
	}
	if st.Version != Version || st.SessionBackfillVersion != CurrentSessionBackfillVersion {
		t.Fatalf("unexpected versions: State.Version=%d BackfillVersion=%d", st.Version, st.SessionBackfillVersion)
	}
	if got := st.SeenSessions["host-a/ses-mislabeled"].SessionClass; got != entry.SessionDispatchedTask {
		t.Fatalf("ses-mislabeled = %q, want dispatched_task", got)
	}
	if got := st.SeenSessions["host-a/ses-relay-strong"].SessionClass; got != entry.SessionDispatchedTask {
		t.Fatalf("ses-relay-strong = %q, want dispatched_task", got)
	}
	if got := st.SeenSessions["host-a/ses-false-disp"]; got.ByPersona || got.SessionClass != entry.SessionDirectHuman {
		t.Fatalf("ses-false-disp not corrected: %+v", got)
	}
	if got := st.SeenSessions["host-a/enkeep.ses_0007"].SessionClass; got != "" {
		t.Fatalf("enkeep.ses_0007 = %q, want empty", got)
	}

	evAfter, err := json.Marshal(st.Entries)
	if err != nil {
		t.Fatal(err)
	}
	if string(evBefore) != string(evAfter) {
		t.Fatalf("BackfillSeenSessions mutated Entries/Evidence:\nbefore=%s\nafter=%s", evBefore, evAfter)
	}

	// 3. Re-running with the same inputs is strictly idempotent.
	rerunRep := BackfillSeenSessions(st, SessionBackfillOptions{
		DryRun:                      false,
		Observations:                obs,
		RevokeUnverifiedDirectHuman: true,
	})
	if rerunRep.Updated != 0 || len(rerunRep.Audits) != 0 {
		t.Fatalf("second run was not idempotent: %+v", rerunRep)
	}
}
