package main

// The state-rehydrate subcommand merges a split state directory back into one state.json that a binary predating the
// split layout reads:
//
//	enkeep-memory state-rehydrate -state DIR [-dry-run] [-report FILE]
//
// Every ledger sidecar and the complete evidence go back inline, min_reader_version returns to what the state had
// before it was split, the result is read back and must hold every entry the split state held (the fingerprints,
// live entries included, must be equal), and split-manifest.json, ledger/ and evidence/ are removed. -dry-run only
// reports. The serve lock is taken exclusively: the extension must not run on the directory meanwhile.

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func stateRehydrateCmd(args []string) error {
	fs := flag.NewFlagSet("state-rehydrate", flag.ContinueOnError)
	stateDir := fs.String("state", "", "state directory")
	dry := fs.Bool("dry-run", false, "report only; write nothing")
	report := fs.String("report", "", "write the report (JSON) here")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *stateDir == "" {
		return errors.New("-state is required")
	}
	if _, err := os.Stat(filepath.Join(*stateDir, "state.json")); err != nil {
		return err
	}
	if !*dry {
		lock, err := acquireServeExclusiveLock(*stateDir)
		if err != nil {
			return err
		}
		defer releaseServeLock(lock)
	}
	rep, err := store.RehydrateSplit(*stateDir, *dry)
	if rep != nil {
		b, merr := json.MarshalIndent(rep, "", "  ")
		if merr == nil {
			if *report != "" {
				if werr := os.WriteFile(*report, append(b, '\n'), 0o600); werr != nil && err == nil {
					err = werr
				}
			}
			fmt.Println(stateRehydrateSummary(rep))
		}
	}
	return err
}

func stateRehydrateSummary(rep *store.SplitRehydrateReport) string {
	switch {
	case !rep.Split:
		return "state-rehydrate: the state is a single state.json already; nothing to do"
	case rep.DryRun:
		n, live := 0, 0
		if rep.Before != nil {
			n, live = rep.Before.Entries, rep.Before.LiveEntries
		}
		return fmt.Sprintf("state-rehydrate (dry run): %d entries (%d live) would go back into one state.json", n, live)
	case rep.Rehydrated:
		n, live := 0, 0
		if rep.After != nil {
			n, live = rep.After.Entries, rep.After.LiveEntries
		}
		return fmt.Sprintf("state-rehydrate: one state.json again (%d -> %d bytes), %d entries (%d live), fingerprints equal, min_reader_version %d",
			rep.StateBytesBefore, rep.StateBytesAfter, n, live, rep.MinReaderVersion)
	}
	return "state-rehydrate: not completed"
}

// stateSplitMinBytesDefault is the state.json size from which a serving start moves to the split layout.
const stateSplitMinBytesDefault = 4 << 20

// maybeMigrateStateSplit moves a serving store to the split layout at start (ENKEEP_STATE_SPLIT: "off" never,
// "force" whatever the size; otherwise once state.json reaches ENKEEP_STATE_SPLIT_MIN_BYTES). A failed migration
// leaves the single state.json in use and is only logged.
func maybeMigrateStateSplit(st *store.Store, dir string) {
	if st == nil || dir == "" || st.SplitActive() {
		return
	}
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("ENKEEP_STATE_SPLIT")))
	if mode == "off" || mode == "0" || mode == "false" {
		return
	}
	if mode != "force" {
		minBytes := int64(stateSplitMinBytesDefault)
		if v := strings.TrimSpace(os.Getenv("ENKEEP_STATE_SPLIT_MIN_BYTES")); v != "" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
				minBytes = n
			}
		}
		fi, err := os.Stat(filepath.Join(dir, "state.json"))
		if err != nil || fi.Size() < minBytes {
			return
		}
	}
	st.Lock()
	rep, err := st.MigrateToSplit(store.SplitMigrateOptions{})
	st.Unlock()
	if err != nil {
		log.Printf("enkeep-memory: state split not applied, the single state.json stays in use: %v", err)
		return
	}
	if rep == nil || !rep.Migrated {
		return
	}
	entries, live := 0, 0
	if rep.Fingerprint != nil {
		entries, live = rep.Fingerprint.Entries, rep.Fingerprint.LiveEntries
	}
	log.Printf("enkeep-memory: state split: state.json %d -> %d bytes, %d entries (%d live), %d with external evidence, stances unchanged %v, %d ms",
		rep.StateBytesBefore, rep.StateBytesAfter, entries, live, rep.EvidenceEntries, rep.StancesUnchanged, rep.DurationMS)
}

// refuseSplitLayout stops a command that reads or rewrites state.json as one file when dir is in the split layout.
func refuseSplitLayout(dir, what string) error {
	if !store.SplitManifestExists(dir) {
		return nil
	}
	// A manifest beside a single-file state.json is what an interrupted migration leaves: still one file.
	if split, err := store.StateFileIsSplit(filepath.Join(dir, "state.json")); err == nil && split {
		return fmt.Errorf("%s works on a single state.json; this directory uses the split layout (run state-rehydrate first)", what)
	}
	return nil
}
