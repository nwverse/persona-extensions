package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// BackfillColdClaimsCLIOptions configures RunBackfillColdClaimsCLI.
type BackfillColdClaimsCLIOptions struct {
	StateDir string
	DryRun   bool
	Force    bool
	JSON     bool
	Out      io.Writer
}

func backfillColdClaimsCmd(args []string) error {
	fs := flag.NewFlagSet("backfill-cold-claims", flag.ContinueOnError)
	stateDir := fs.String("state", "", "state directory holding state.json and optional cold/ segments")
	dryRun := fs.Bool("dry-run", false, "check and report required ColdClaims updates without writing state.json")
	dryAlias := fs.Bool("dry", false, "alias for -dry-run")
	checkAlias := fs.Bool("check", false, "alias for -dry-run (read-only check)")
	force := fs.Bool("force", false, "recompute ColdClaims even for containers already at the current schema version")
	asJSON := fs.Bool("json", false, "emit content-free JSON report")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return errors.New("-state is required")
	}
	_, err := RunBackfillColdClaimsCLI(BackfillColdClaimsCLIOptions{
		StateDir: *stateDir,
		DryRun:   *dryRun || *dryAlias || *checkAlias,
		Force:    *force,
		JSON:     *asJSON,
		Out:      os.Stdout,
	})
	return err
}

// RunBackfillColdClaimsCLI runs an idempotent MemberSummary.ColdClaims backfill
// against StateDir without altering cold-tier partitioning or cold segment files.
// In DryRun mode it loads state.json strictly read-only via store.LoadHotReadOnly
// with zero directory creation or disk writes. When applying, state.json is
// atomically rewritten only if at least one container changed (0 writes on
// re-run). Output is strictly content-free counts and schema versions.
func RunBackfillColdClaimsCLI(opts BackfillColdClaimsCLIOptions) (store.BackfillColdClaimsReport, error) {
	var rep store.BackfillColdClaimsReport
	if opts.StateDir == "" {
		return rep, errors.New("state directory is required")
	}
	if opts.Out == nil {
		opts.Out = io.Discard
	}

	bfOpts := store.BackfillColdClaimsOptions{
		DryRun: opts.DryRun,
		Force:  opts.Force,
	}
	if opts.DryRun {
		st, err := store.LoadHotReadOnly(filepath.Join(opts.StateDir, "state.json"))
		if err != nil {
			return rep, fmt.Errorf("load state: %w", err)
		}
		rep = store.BackfillColdClaimsState(st, bfOpts)
	} else {
		stStore, err := store.Open(opts.StateDir)
		if err != nil {
			return rep, fmt.Errorf("open state: %w", err)
		}
		defer stStore.Close()
		stStore.Lock()
		rep, err = stStore.BackfillColdClaims(bfOpts)
		stStore.Unlock()
		if err != nil {
			return rep, fmt.Errorf("backfill cold claims: %w", err)
		}
	}

	if opts.JSON {
		enc := json.NewEncoder(opts.Out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return rep, err
		}
		return rep, nil
	}
	mode := "apply"
	if rep.DryRun {
		mode = "dry-run"
	}
	fmt.Fprintf(opts.Out,
		"backfill-cold-claims (%s): target_v=%d has_cold=%v scanned=%d eligible=%d already_ready=%d updated=%d empty=%d cleared=%d nodes=%d written=%v\n",
		mode, rep.TargetVersion, rep.HasColdStore, rep.HotEntriesScanned,
		rep.ContainersEligible, rep.ContainersAlreadyReady, rep.ContainersUpdated,
		rep.ContainersEmptyColdClaims, rep.ContainersCleared, rep.ColdMembersSummarized,
		rep.StateWritten,
	)
	return rep, nil
}
