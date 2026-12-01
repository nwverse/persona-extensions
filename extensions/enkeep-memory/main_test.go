package main

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// The program speaks the protocol and draws every UI contribution in its slot (with no hub data yet).
func TestConformance(t *testing.T) {
	exttest.Check(t, manifest, exttest.Serve(t, program(newApp())))
}

type updateErrorSource struct {
	kbsrc.Source
	err     error
	called  chan struct{}
	release chan struct{}
}

func (s *updateErrorSource) Update(context.Context, wire.KBUpdateParams) (map[string]json.RawMessage, error) {
	if s.called != nil {
		close(s.called)
	}
	if s.release != nil {
		<-s.release
	}
	return nil, s.err
}

func TestInitDoesNotWaitForProposalRecovery(t *testing.T) {
	fx, err := kbsrc.LoadFixture("testdata/sample")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	updateErr := errors.New("knowledge base is not ready")
	next := 5
	change, _ := json.Marshal(curate.Change{Update: &wire.KBUpdateParams{Kind: "projects", ID: "atlas", Relevance: &next}})
	p := &store.Proposal{ID: "K-0001", Kind: "mail_downgrade", Risk: "low", Status: "pending", Change: change}
	st.S.Proposals = append(st.S.Proposals, p)
	st.S.NextProp = 1
	cfg := curate.Defaults()
	cfg.Mode = "review"
	c := &curate.Curator{Src: &updateErrorSource{Source: fx, err: updateErr}, St: st, Cfg: cfg, Loc: time.UTC}
	if _, err := c.Decide(t.Context(), p.ID, "accept", ""); !errors.Is(err, updateErr) {
		t.Fatalf("WAL setup: %v", err)
	}

	called := make(chan struct{})
	release := make(chan struct{})
	released := false
	defer func() {
		if !released {
			close(release)
		}
	}()
	a := newApp()
	t.Cleanup(a.Close)
	a.source = &updateErrorSource{Source: fx, err: updateErr, called: called, release: release}
	in := &ext.Init{InitializeParams: wire.InitializeParams{
		Extension: &wire.ExtensionInfo{ID: "enkeep-memory", DataDir: dir},
		Hub:       wire.HubInfo{Role: wire.HubRoleMember, Timezone: "UTC"},
	}}
	initDone := make(chan error, 1)
	go func() {
		_, err := a.init(t.Context(), in, nil)
		initDone <- err
	}()
	select {
	case err := <-initDone:
		if err != nil {
			t.Fatalf("init with unavailable recovery source: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("init waited for proposal recovery")
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("background recovery did not run")
	}
	close(release)
	released = true

	// Recovery held the store lock across Update. Taking it here waits for the failed attempt to finish.
	a.c.St.Lock()
	wal, err := a.c.St.ReadProposalWAL(p.ID)
	a.c.Src = fx
	a.c.St.Unlock()
	if err != nil || wal == nil {
		t.Fatalf("failed startup WAL was not retained: %+v, %v", wal, err)
	}
	a.recover(t.Context())
	wal, err = a.c.St.ReadProposalWAL(p.ID)
	if err != nil || wal != nil {
		t.Fatalf("successful later recovery did not clear WAL: %+v, %v", wal, err)
	}
	if got := a.c.St.S.Proposal(p.ID); got == nil || got.Status != "accepted" || len(a.c.St.S.Applied) != 1 {
		t.Fatalf("later recovery: %+v, applied %+v", got, a.c.St.S.Applied)
	}
}

// The manifest's configuration defaults are the ones the curator falls back to.
func TestManifestDefaults(t *testing.T) {
	var m struct {
		Version       string `json:"version"`
		Configuration struct {
			Properties map[string]struct {
				Default any    `json:"default"`
				Pattern string `json:"pattern"`
			} `json:"properties"`
		} `json:"configuration"`
		Contributes struct {
			Connectors []struct {
				AgentTools []string `json:"agent_tools"`
			} `json:"connectors"`
		} `json:"contributes"`
		Permissions struct {
			Hub []string `json:"hub"`
		} `json:"permissions"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "0.5.3" {
		t.Errorf("manifest version = %q, want 0.5.3", m.Version)
	}
	for _, wantScope := range []string{"assistant.entries.read", "assistant.entries.write"} {
		if !slices.Contains(m.Permissions.Hub, wantScope) {
			t.Errorf("manifest permissions.hub missing %q: %v", wantScope, m.Permissions.Hub)
		}
	}
	for _, k := range []string{"daily_at", "weekly_at"} {
		if got := m.Configuration.Properties[k].Pattern; got != "^$|^[0-2][0-9]:[0-5][0-9]$" {
			t.Errorf("%s pattern = %q, want ^$|^[0-2][0-9]:[0-5][0-9]$", k, got)
		}
	}
	for _, k := range []string{"daily_budget_usd", "weekly_budget_usd", "graph_sources"} {
		if _, ok := m.Configuration.Properties[k]; ok {
			t.Errorf("%s is gone: no budget caps, no per-source pipelines", k)
		}
	}
	if d := m.Configuration.Properties["mode"].Default; d != "auto" {
		t.Errorf("mode default %v", d)
	}
	// The model route's and v0.5 Option A defaults are the curator's.
	d := curate.Defaults()
	want := map[string]any{
		"pause_background":             d.PauseBackground,
		"model_route":                  d.ModelRoute,
		"model_primary":                []any{},
		"model_long":                   d.ModelLong,
		"model_short":                  d.ModelShort,
		"model_long_above":             float64(d.ModelLongAbove),
		"model_timeout":                float64(d.ModelTimeout),
		"auto_apply_kinds":             []any{"person_card"},
		"focus_people_limit":           float64(d.FocusPeopleLimit),
		"people_portrait_dual_channel": d.PeoplePortraitDualChannel,
	}
	if len(d.ModelPrimary) != 0 {
		t.Errorf("model_primary default %v", d.ModelPrimary)
	}
	for k, v := range want {
		if got := m.Configuration.Properties[k].Default; !reflect.DeepEqual(got, v) {
			t.Errorf("%s default %#v, the curator's %#v", k, got, v)
		}
	}
	if len(m.Contributes.Connectors) == 0 {
		t.Fatal("missing connector declaration")
	}
	agentTools := m.Contributes.Connectors[0].AgentTools
	for _, required := range []string{"enkeep_people_manage", "enkeep_rule_list", "enkeep_rulebook_render"} {
		if !slices.Contains(agentTools, required) {
			t.Errorf("manifest agent_tools missing %s: %v", required, agentTools)
		}
	}
	for _, forbidden := range []string{"enkeep_rule_upsert", "enkeep_rule_retire"} {
		if slices.Contains(agentTools, forbidden) {
			t.Errorf("manifest agent_tools must not expose write action %s: %v", forbidden, agentTools)
		}
	}
}

// The migrate command moves the old judgement layer into entries, backs the state up once, and does nothing the second
// time.
func TestMigrateCommand(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.S.Rules["r-1"] = &store.Rule{ID: "r-1", Text: "rule-x for project-x", Scope: "global", Status: "active", FirstSeen: "2026-11-01", LastSeen: "2026-11-01",
		Evidence: []store.Evidence{{Chat: "chats/persona-a", Day: "2026-11-01", N: 1, Speaker: "我", Role: "user", Quote: "quote-x"}}}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrate([]string{"-state", dir}); err != nil {
			t.Fatal(err)
		}
	}
	st, err = store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.S.Entries) != 1 {
		t.Fatalf("entries %d", len(st.S.Entries))
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "state.json.bak-migrate-*"))
	if len(backups) != 1 {
		t.Errorf("backups %v", backups)
	}
	if err := migrate(nil); err == nil {
		t.Fatal("missing -state accepted")
	}
}
