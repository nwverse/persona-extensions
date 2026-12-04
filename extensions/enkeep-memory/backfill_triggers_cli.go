package main

// backfill-triggers compiles budgeted DNF situational triggers (Opus v0.8 P0-1/P0-2/P0-3/D5/D8/D9)
// over an existing state directory using the exact same RuleTriggerCompiler (curate.CompileRuleTriggers)
// and Basis cache as incremental compilation:
//
//	enkeep-memory backfill-triggers -state DIR [-ledger FILE] [-dry-run] [-det-only] [-as-of YYYY-MM-DD]
//	    [-resident-bytes 4096] [-promote-mode shadow|active] [-out REPORT.json] [-export-triggers TRIGGERS.json]
//
// -dry-run never modifies any file on disk. -det-only runs strictly 0 model calls (det_fallback only,
// zero momentWords). -as-of YYYY-MM-DD enforces strict < cutoff temporal slicing for offline evaluation.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type backfillTriggersConfig struct {
	StateArg       string
	LedgerPath     string
	DryRun         bool
	DetOnly        bool
	AsOfDay        string
	ResidentBytes  int
	PromoteMode    string
	MaxPopulation  int
	MaxRuleRate    float64
	MaxTotalRate   float64
	ForceRecompile bool
	OutPath        string
	ExportTriggers string
	Model          model.Model // nil in offline CLI unless supplied in tests
	Quiet          bool
}

func resolveBackfillPaths(stateArg, ledgerArg string) (stateDir, stateFile, ledgerFile string, err error) {
	stateArg = strings.TrimSpace(stateArg)
	if stateArg == "" {
		return "", "", "", errors.New("-state is required")
	}
	fi, statErr := os.Stat(stateArg)
	if statErr != nil {
		return "", "", "", fmt.Errorf("stat -state %s: %w", stateArg, statErr)
	}
	if fi.IsDir() {
		stateDir = stateArg
		stateFile = filepath.Join(stateDir, "state.json")
	} else {
		stateFile = stateArg
		stateDir = filepath.Dir(stateArg)
	}
	ledgerFile = strings.TrimSpace(ledgerArg)
	if ledgerFile == "" {
		cand := filepath.Join(stateDir, ledger.File)
		if _, err := os.Stat(cand); err == nil {
			ledgerFile = cand
		}
	}
	return stateDir, stateFile, ledgerFile, nil
}

// buildStandingIDsForTriggerCompile computes the exact standing ID set for stateDir/st/ls as of asOfDay
// (matching memsrc.StandingIDs / serve standing selection so standing rules are excluded from 2A triggers).
func buildStandingIDsForTriggerCompile(
	stateDir string,
	st *store.State,
	ls *ledger.State,
	asOfDay string,
	residentBytes int,
	pol ledger.Policy,
) map[string]bool {
	if st == nil {
		return nil
	}
	if residentBytes <= 0 {
		residentBytes = memsrc.BudgetTier4K
	}
	var extras []memsrc.Extra
	if stateDir != "" {
		if oh, err := overview.Open(stateDir); err == nil && oh != nil {
			if ov := oh.Snapshot(); ov != nil {
				extras = append(extras, overview.Exits(ov)...)
			}
		}
	}
	var carrier memsrc.Extra
	if ls != nil {
		carrier.LedgerItems = ls.ExportResidentWithPolicy(st, asOfDay, pol)
	}
	if stateDir != "" {
		if pt, err := portrait.LoadExisting(stateDir); err == nil && pt != nil {
			pv := pt.ExportView()
			if pv.BioOverview != "" || len(pv.Claims) > 0 {
				carrier.Portrait = &pv
			}
		}
	}
	if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil {
		extras = append(extras, carrier)
	}
	ids := memsrc.StandingIDs(st, extras, residentBytes, asOfDay)
	memsrc.ClearPagePoolCache()
	return ids
}

func compiledRulesToBoundarySpecs(compiled []curate.CompiledTriggerRule) []TriggerRuleSpec {
	out := make([]TriggerRuleSpec, 0, len(compiled))
	for i, c := range compiled {
		if c.Spec == nil || c.Wire == nil || len(c.Wire.Clauses) == 0 {
			continue
		}
		out = append(out, TriggerRuleSpec{
			RuleID:    c.RuleID,
			FirstSeen: c.FirstSeen,
			Rank:      c.Rank,
			Order:     i + 1,
			Facet:     c.Facet,
			TextBytes: c.TextBytes,
			Basis:     c.Spec.Basis,
			Triggers: entry.TriggerSpec{
				V:            c.Wire.V,
				Priority:     c.Wire.Priority,
				Clauses:      c.Wire.Clauses,
				Basis:        c.Spec.Basis,
				Source:       c.Spec.Source,
				EstRate:      c.Spec.EstRate,
				Demoted:      c.Spec.Demoted,
				DemoteReason: c.Spec.DemoteReason,
			},
		})
	}
	return out
}

func runBackfillTriggers(ctx context.Context, cfg backfillTriggersConfig) (*curate.TriggerCompileReport, error) {
	if d := strings.TrimSpace(cfg.AsOfDay); d != "" {
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return nil, fmt.Errorf("invalid -as-of %q (want YYYY-MM-DD): %w", d, err)
		}
	}
	stateDir, stateFile, ledgerFile, err := resolveBackfillPaths(cfg.StateArg, cfg.LedgerPath)
	if err != nil {
		return nil, err
	}
	if !cfg.DetOnly && cfg.Model == nil {
		return nil, errors.New("no model configured for offline backfill-triggers; pass -det-only for 0-model deterministic fallback")
	}

	pol := ledger.DefaultPolicy()
	if strings.TrimSpace(cfg.PromoteMode) != "" {
		mode, err := resolvePromoteMode(cfg.PromoteMode)
		if err != nil {
			return nil, err
		}
		pol.StandingAutoPromoteMode = mode
	}

	var (
		st      *store.State
		stStore *store.Store
		release func()
	)
	if cfg.DryRun {
		st, err = readState(stateFile)
		if err != nil {
			return nil, err
		}
	} else {
		stStore, err = store.Open(stateDir)
		if err != nil {
			return nil, err
		}
		release, err = stStore.AcquireCold()
		if err != nil {
			return nil, err
		}
		defer release()
		st = stStore.S
	}

	ls, err := loadLedgerFile(ledgerFile)
	if err != nil {
		return nil, err
	}

	standingIDs := buildStandingIDsForTriggerCompile(stateDir, st, ls, cfg.AsOfDay, cfg.ResidentBytes, pol)

	compileOpts := curate.TriggerCompileOptions{
		Model:          cfg.Model,
		DetOnly:        cfg.DetOnly,
		DryRun:         cfg.DryRun,
		AsOfDay:        cfg.AsOfDay,
		StandingIDs:    standingIDs,
		ResidentBytes:  cfg.ResidentBytes,
		LedgerPolicy:   &pol,
		MaxPopulation:  cfg.MaxPopulation,
		MaxRuleRate:    cfg.MaxRuleRate,
		MaxTotalRate:   cfg.MaxTotalRate,
		ForceRecompile: cfg.ForceRecompile,
	}
	if stStore != nil {
		compileOpts.MutateEntry = stStore.MutateEntry
	}

	rep, err := curate.NewRuleTriggerCompiler(compileOpts).Compile(ctx, st, ls)
	if err != nil {
		return nil, err
	}

	if !cfg.DryRun && (rep.PersistedUpdates > 0 || rep.StaleEntryTriggersCleared > 0) {
		if ls != nil && ledgerFile != "" {
			ls.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			if err := ledger.SaveState(filepath.Dir(ledgerFile), ls); err != nil {
				return nil, fmt.Errorf("save ledger-state.json: %w", err)
			}
		}
		if stStore != nil {
			if err := stStore.Save(); err != nil {
				return nil, fmt.Errorf("save state.json: %w", err)
			}
		}
	}

	rawReport, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	if !cfg.Quiet {
		fmt.Println(string(rawReport))
	}
	if p := strings.TrimSpace(cfg.OutPath); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, rawReport, 0o600); err != nil {
			return nil, fmt.Errorf("write -out: %w", err)
		}
	}
	if p := strings.TrimSpace(cfg.ExportTriggers); p != "" {
		exported := compiledRulesToBoundarySpecs(rep.Compiled)
		rawExp, err := json.MarshalIndent(exported, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(p, rawExp, 0o600); err != nil {
			return nil, fmt.Errorf("write -export-triggers: %w", err)
		}
	}
	return rep, nil
}

func backfillTriggersCmd(args []string) error {
	fs := flag.NewFlagSet("backfill-triggers", flag.ContinueOnError)
	stateArg := fs.String("state", "", "state directory or state.json path (required)")
	ledgerPath := fs.String("ledger", "", "optional ledger-state.json path (defaults to <stateDir>/ledger-state.json)")
	dryRun := fs.Bool("dry-run", false, "compile and report without modifying state.json or ledger-state.json")
	detOnly := fs.Bool("det-only", false, "0-model deterministic fallback only (zero momentWords)")
	asOf := fs.String("as-of", "", "optional strict as-of cutoff day (YYYY-MM-DD; admits only first_seen < as-of)")
	residentBytes := fs.Int("resident-bytes", memsrc.BudgetTier4K, "standing budget in bytes used to exclude standing rules")
	promoteMode := addPromoteModeFlag(fs)
	maxPop := fs.Int("max-pop", curate.DefaultTriggerMaxPopulation, "population hard cap (default 400)")
	maxRate := fs.Float64("max-rate", curate.DefaultTriggerMaxRuleRate, "per-rule max trigger rate p_hat_i (default 0.005)")
	maxTotalRate := fs.Float64("max-total-rate", curate.DefaultTriggerMaxTotalRate, "global max expected triggers per turn sum(p_hat_i) (default 2.5)")
	force := fs.Bool("force", false, "ignore Basis cache and recompile all admitted non-user rules")
	outPath := fs.String("out", "", "optional path (0600) to write privacy-safe JSON compile report")
	exportPath := fs.String("export-triggers", "", "optional path (0600) to write compiled TriggerRuleSpec JSON for hardeval trigger-boundary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:       *stateArg,
		LedgerPath:     *ledgerPath,
		DryRun:         *dryRun,
		DetOnly:        *detOnly,
		AsOfDay:        *asOf,
		ResidentBytes:  *residentBytes,
		PromoteMode:    *promoteMode,
		MaxPopulation:  *maxPop,
		MaxRuleRate:    *maxRate,
		MaxTotalRate:   *maxTotalRate,
		ForceRecompile: *force,
		OutPath:        *outPath,
		ExportTriggers: *exportPath,
	})
	return err
}
