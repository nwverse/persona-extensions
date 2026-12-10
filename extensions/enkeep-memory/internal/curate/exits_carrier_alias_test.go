package curate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/hubapi"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestCompileExitsFollowsEntryMergeAlias(t *testing.T) {
	const (
		today   = "2026-12-10"
		project = "project-orchard"
		oldID   = "i-review-old"
		newID   = "i-review-new"
		unique  = "Verify the synthetic irrigation rating before the weekly inspection"
	)

	run := func(t *testing.T, withAlias bool) string {
		t.Helper()
		c, _ := newCurator(t, nil, "shadow")
		c.Src = nil
		c.Hub = hubapi.None{}
		c.Cfg.ClaimsRead = ClaimsReadOn
		c.Loc = time.UTC
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		c.Now = func() time.Time { return now }
		c.St.S.ActiveDays = []string{today}
		c.St.S.Entries = map[string]*entry.Entry{
			oldID: {ID: oldID, Status: entry.Retired, MergedInto: newID},
			newID: {
				ID: newID, Facet: entry.Interaction, Grain: entry.Action, Kind: entry.KindRule,
				Text: unique, Status: entry.Stable, Origin: entry.Behavior, Count: 5, Last: today,
				Export: &entry.ExportText{User: unique},
				Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: project}},
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/synth-review-static", Day: today,
					Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman,
				}},
			},
		}
		c.St.S.Exits = &entry.Exits{Projects: []entry.KBProject{{ID: project, Name: project}}}
		if c.St.S.Switches == nil {
			c.St.S.Switches = map[string]entry.SwitchSetting{}
		}
		c.St.S.Switches[entry.K6WorkflowSkill] = entry.SwitchSetting{Value: "on"}
		if got := c.kbProjects(context.Background()); len(got) != 1 || got[0].ID != project {
			t.Fatalf("kbProjects = %+v, want %s; exits=%+v", got, project, c.St.S.Exits)
		}
		if !export.Usable(c.St.S, c.St.S.Entries[newID]) {
			t.Fatalf("successor entry is not export-usable: %+v", c.St.S.Entries[newID])
		}
		claims := entry.NewClaims()
		obs, err := entry.NewClaimObs(
			entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: project}}, Ss: entry.ClaimStated, D: true},
			"", "", "chats/synth-review-static", today, false,
			[]entry.ClaimCoord{{S: entry.SrcAssistant, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user", Ws: project}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := claims.Observe(obs); err != nil {
			t.Fatal(err)
		}
		claims.SetSeen(c.St.S.Entries[newID].Evidence)
		c.St.S.Entries[newID].Claims = claims
		ev := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At: "2026-12-10T10:00:00Z", Type: settle.ApplicabilityNotHere, Group: oldID,
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Project: project},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-review-static-u", Day: today},
		})
		if _, _, err := store.AppendApplicabilityCorrections(c.St.Dir, []settle.ApplicabilityLogEvent{ev}); err != nil {
			t.Fatal(err)
		}

		previous := DefaultCarrierAliasAttacher
		if withAlias {
			DefaultCarrierAliasAttacher = func(src *exitline.ClaimsSource, _ string, _ *store.State, _ []settle.ApplicabilityLogEvent, _ bool) {
				src.AttachCarrierAliases(map[string][]settle.CorrectionAlias{
					newID: {{From: oldID, Kind: settle.CorrectionAliasMerged}},
				}, "")
			}
		} else {
			DefaultCarrierAliasAttacher = nil
		}
		defer func() { DefaultCarrierAliasAttacher = previous }()

		if err := c.compileExits(context.Background(), nil, &store.Run{ID: "review-alias", Counts: map[string]int{}}); err != nil {
			t.Fatalf("compileExits(withAlias=%v): %v", withAlias, err)
		}
		raw, err := os.ReadFile(filepath.Join(c.St.Dir, "agent", "projects", project+".md"))
		if err != nil {
			var files []string
			_ = filepath.WalkDir(c.St.Dir, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr == nil && !d.IsDir() {
					files = append(files, strings.TrimPrefix(path, c.St.Dir+string(os.PathSeparator)))
				}
				return nil
			})
			t.Fatalf("read project exit: %v; files=%v", err, files)
		}
		return string(raw)
	}

	withoutAlias := run(t, false)
	if !strings.Contains(withoutAlias, unique) {
		t.Fatalf("control run did not export the successor text:\n%s", withoutAlias)
	}
	withAlias := run(t, true)
	if strings.Contains(withAlias, unique) {
		t.Fatalf("alias-aware daily exit still contains the excluded successor:\n%s", withAlias)
	}
}
