package signals

import (
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/hubapi"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestSignalsDemoteNonOwnerCorrectionsInsteadOfDropping(t *testing.T) {
	st := &store.State{
		Switches: map[string]entry.SwitchSetting{
			entry.K8AutoEffective: {Value: "on"},
		},
		SeenSessions: map[string]*store.SeenSession{
			"host-a/ses-disp": {
				ByPersona:    true,
				SessionClass: entry.SessionDispatchedTask,
			},
		},
	}
	var observed []*entry.Entry
	l := &ledger{
		o: &Options{
			Run: "test-run",
			Observe: func(e *entry.Entry, _ string) string {
				cp := *e
				observed = append(observed, &cp)
				return "obs-1"
			},
		},
		st:  st,
		sd:  &side{Issues: map[string]*Issue{}},
		day: "2026-12-12",
	}
	at1 := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	at2 := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)

	c1 := l.keep(msg{
		Source:       entry.SrcAgent,
		Ref:          "agents/host-a/ses-disp",
		Session:      "agents/host-a/ses-disp",
		Seq:          1,
		At:           at1,
		Text:         "Always verify the synthetic checksum before uploading",
		Relayed:      true,
		SessionClass: entry.SessionDispatchedTask,
		Authority:    entry.AuthAutomatedDispatch,
	}, verdict{Correction: true, IssueKey: "checksum-check", IssueText: "Verify checksum before upload"}, nil)

	c2 := l.keep(msg{
		Source:       entry.SrcAgent,
		Ref:          "agents/host-a/ses-disp",
		Session:      "agents/host-a/ses-disp-2",
		Seq:          2,
		At:           at2,
		Text:         "Verify the synthetic checksum before every upload",
		SessionClass: entry.SessionDispatchedTask,
	}, verdict{Correction: true, IssueKey: "checksum-check", IssueText: "Verify checksum before upload"}, nil)

	if !c1.Demoted || c1.DemoteReason != "relayed_quote" {
		t.Fatalf("c1 should be demoted as relayed_quote: %+v", c1)
	}
	if !c2.Demoted || c2.DemoteReason != "dispatched_session" {
		t.Fatalf("c2 should be demoted as dispatched_session: %+v", c2)
	}
	if len(st.Corrections) != 2 {
		t.Fatalf("demoted corrections must be retained for audit, got %d", len(st.Corrections))
	}

	made := l.fileIssues()
	if len(made) != 1 || len(observed) != 1 {
		t.Fatalf("demoted issue must be downgraded to observation rather than silently dropped: made=%v observed=%d", made, len(observed))
	}
	e := observed[0]
	if e.Type != "observation" {
		t.Fatalf("demoted issue Type = %q, want observation", e.Type)
	}
	if e.Status == entry.Stable {
		t.Fatalf("demoted issue must not auto-promote under K8")
	}
	for _, ev := range e.Evidence {
		if ev.Authority == entry.AuthDirectSelfCorrection {
			t.Fatalf("demoted evidence must never carry AuthDirectSelfCorrection: %+v", ev)
		}
	}
	if !slices.Contains(e.Flags, "demoted:relayed_quote") {
		t.Fatalf("expected demoted flag on observation entry, got flags=%v", e.Flags)
	}
}

func TestDigToEntryDemotesAutomatedCorrectionToObservation(t *testing.T) {
	st := &store.State{
		SeenSessions: map[string]*store.SeenSession{
			"host-a/ses-auto": {
				ByPersona:    true,
				SessionClass: entry.SessionDispatchedTask,
			},
		},
	}
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	s := &session{
		Session:      hubapi.Session{ID: "ses-auto", Machine: "host-a", ByPersona: true},
		Ref:          "agents/host-a/ses-auto",
		Source:       entry.SrcAgent,
		SessionClass: entry.SessionDispatchedTask,
	}
	shown := map[int]hubapi.Item{
		3: {Seq: 3, At: at, Kind: kUser, Text: "Do not skip unit tests in CI"},
	}
	rec := &entry.Dig{ID: "dig-1", Day: "2026-12-12", Signal: entry.SigRepeat}
	e, why := toEntry(&Options{Lang: "en"}, st, s, rec, mined{
		Facet: string(entry.Interaction),
		Type:  "correction",
		Text:  "Run unit tests before opening a pull request",
		Seq:   3,
		Quote: "Do not skip unit tests in CI",
	}, shown)
	if e == nil || why != "" {
		t.Fatalf("toEntry dropped demoted correction instead of downgrading: e=%+v why=%q", e, why)
	}
	if e.Type != "observation" {
		t.Fatalf("toEntry Type = %q, want observation", e.Type)
	}
	if len(e.Evidence) != 1 || e.Evidence[0].Authority != entry.AuthAutomatedDispatch {
		t.Fatalf("toEntry Evidence = %+v, want AuthAutomatedDispatch", e.Evidence)
	}
}
