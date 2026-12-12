package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitaudit"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

const (
	hardReviewCatLegacyGrandfathered     = "legacy_grandfathered"
	hardReviewCatAutoHardBlocked         = "auto_hard_blocked"
	hardReviewCatMissingCarrierSituation = "missing_carrier_situation"
	hardReviewCatHardProtectedTrimmed    = "hard_protected_trimmed"
	hardReviewCatMonthlyEraClosePending  = "monthly_era_close_pending"

	hardReviewActionConfirmOrUnhard = "confirm_hard_or_unhard"
	hardReviewActionUnhard          = "unhard"
	hardReviewActionAddSituation    = "add_situation"
	hardReviewActionTrimClauses     = "trim_clauses"
	hardReviewActionReviewEraClose  = "review_era_close"

	hardReviewDecisionConfirmHard = "confirm_hard"
	hardReviewDecisionUnhard      = "unhard"
	hardReviewDecisionEraClose    = "era_close"
	hardReviewDecisionKeep        = "keep"
)

type hardReviewItem struct {
	ID              string `json:"id"`
	Layer           string `json:"layer"`
	Category        string `json:"category"`
	Reason          string `json:"reason,omitempty"`
	Summary         string `json:"summary,omitempty"`
	SuggestedAction string `json:"suggested_action"`
	Selected        bool   `json:"selected"`
	Decision        string `json:"decision,omitempty"`
}

type hardReviewPlanFile struct {
	Version     int              `json:"version"`
	GeneratedAt string           `json:"generated_at"`
	DefaultRule string           `json:"default_rule"`
	Items       []hardReviewItem `json:"items"`
}

type hardReviewPlanSummary struct {
	Mode       string              `json:"mode"`
	StateDir   string              `json:"state_dir"`
	PlanFile   string              `json:"plan_file"`
	Total      int                 `json:"total"`
	ByCategory map[string]int      `json:"by_category"`
	IDsByCat   map[string][]string `json:"ids_by_category"`
}

type hardReviewApplySummary struct {
	Mode                 string   `json:"mode"`
	StateDir             string   `json:"state_dir"`
	PlanFile             string   `json:"plan_file"`
	OverviewBackupFile   string   `json:"overview_backup_file,omitempty"`
	LedgerBackupFile     string   `json:"ledger_backup_file,omitempty"`
	OverviewSHA256Before string   `json:"overview_sha256_before,omitempty"`
	OverviewSHA256After  string   `json:"overview_sha256_after,omitempty"`
	LedgerSHA256Before   string   `json:"ledger_sha256_before,omitempty"`
	LedgerSHA256After    string   `json:"ledger_sha256_after,omitempty"`
	AppliedIDs           []string `json:"applied_ids"`
	SkippedIDs           []string `json:"skipped_ids"`
	MissingIDs           []string `json:"missing_ids"`
	AppliedCount         int      `json:"applied_count"`
}

func hardReviewCmd(args []string) error {
	return hardReviewCmdWithWriter(args, os.Stdout)
}

func hardReviewCmdWithWriter(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("hard-review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	planMode := fs.Bool("plan", false, "generate a human review checklist (default-keep, no deadline)")
	applyMode := fs.Bool("apply", false, "apply only explicitly selected decisions from a review checklist")
	stateDir := fs.String("state", "", "state directory containing overview-state.json and ledger-state.json")
	outPath := fs.String("out", "", "output review checklist JSON path (for -plan)")
	inPath := fs.String("in", "", "input review checklist JSON path (for -apply)")
	exitAuditPath := fs.String("exit-audit", "", "optional exitaudit JSON report path (for -plan)")
	backupDir := fs.String("backup-dir", "", "optional directory for 0600 pre-apply backups (defaults to -state)")
	todayFlag := fs.String("today", "", "as-of day YYYY-MM-DD (defaults to today UTC)")
	actorFlag := fs.String("actor", "hard_review_apply", "audit actor tag recorded on explicit user mutations")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *planMode == *applyMode {
		return errors.New("specify exactly one of -plan or -apply")
	}
	if *planMode {
		return hardReviewPlan(*stateDir, *outPath, *exitAuditPath, out)
	}
	return hardReviewApply(*stateDir, *inPath, *backupDir, *todayFlag, *actorFlag, out)
}

func hardReviewPlan(stateDir, outPath, exitAuditPath string, out io.Writer) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("-plan requires -state")
	}
	if fi, err := os.Stat(stateDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("-state %s must be an existing directory", stateDir)
	}
	if strings.TrimSpace(outPath) == "" {
		return errors.New("-plan requires -out")
	}

	ovHolder, err := overview.Open(stateDir)
	if err != nil {
		return fmt.Errorf("open overview: %w", err)
	}
	ovState := ovHolder.Snapshot()

	ledState, err := ledger.LoadState(stateDir)
	if err != nil {
		return fmt.Errorf("load ledger: %w", err)
	}

	var mainState *store.State
	mainStatePath := filepath.Join(stateDir, "state.json")
	if _, err := os.Stat(mainStatePath); err == nil {
		mainState, err = readState(mainStatePath)
		if err != nil {
			return fmt.Errorf("read state.json: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	auditRep, err := loadHardReviewExitAudit(stateDir, exitAuditPath)
	if err != nil {
		return err
	}

	var items []hardReviewItem

	// 1. Legacy grandfathered overview hard patterns.
	for _, p := range ovState.Sorted(nil) {
		if p == nil || p.Lifecycle == overview.Retired {
			continue
		}
		if p.HardSource == overview.HardSourceLegacyGrandfathered {
			items = append(items, hardReviewItem{
				ID:              p.ID,
				Layer:           "overview",
				Category:        hardReviewCatLegacyGrandfathered,
				Reason:          overview.HardSourceLegacyGrandfathered,
				Summary:         short(p.Text, 120),
				SuggestedAction: hardReviewActionConfirmOrUnhard,
				Selected:        false,
			})
		}
	}

	// 2. Auto-hard ledger rules and unconfirmed hard overview patterns blocked by safety gates or lacking direct user quote.
	for _, r := range ledState.Sorted(nil) {
		if r == nil || r.MergedInto != "" || !ledger.IsAutoHardRule(r) {
			continue
		}
		if reason := ledgerAutoHardBlockReason(ledState, r, mainState); reason != "" {
			items = append(items, hardReviewItem{
				ID:              r.ID,
				Layer:           "ledger",
				Category:        hardReviewCatAutoHardBlocked,
				Reason:          reason,
				Summary:         short(r.EffectiveText(), 120),
				SuggestedAction: hardReviewActionUnhard,
				Selected:        false,
			})
		}
	}
	for _, p := range ovState.Sorted(nil) {
		if p == nil || p.Lifecycle == overview.Retired {
			continue
		}
		if reason := overviewAutoHardBlockReason(mainState, p); reason != "" {
			items = append(items, hardReviewItem{
				ID:              p.ID,
				Layer:           "overview",
				Category:        hardReviewCatAutoHardBlocked,
				Reason:          reason,
				Summary:         short(p.Text, 120),
				SuggestedAction: hardReviewActionUnhard,
				Selected:        false,
			})
		}
	}

	// 3 & 4. Exit-audit missing carrier situation and trimmed protected hard clauses.
	if auditRep != nil {
		for _, id := range sortedUniqueStrings(auditRep.MissingCarrierSituationIDs) {
			layer, sum := resolveReviewItemInfo(id, ovState, ledState, mainState)
			items = append(items, hardReviewItem{
				ID:              id,
				Layer:           layer,
				Category:        hardReviewCatMissingCarrierSituation,
				Reason:          "missing_carrier_situation",
				Summary:         sum,
				SuggestedAction: hardReviewActionAddSituation,
				Selected:        false,
			})
		}
		for _, id := range sortedUniqueStrings(auditRep.HardProtectedTrimmedIDs) {
			layer, sum := resolveReviewItemInfo(id, ovState, ledState, mainState)
			items = append(items, hardReviewItem{
				ID:              id,
				Layer:           layer,
				Category:        hardReviewCatHardProtectedTrimmed,
				Reason:          "hard_protected_trimmed",
				Summary:         sum,
				SuggestedAction: hardReviewActionTrimClauses,
				Selected:        false,
			})
		}
	}

	// 5. Pending monthly era_closed candidates deferred by the batch circuit breaker.
	for _, id := range overview.PendingEraCloseIDs(ovState) {
		sum := ""
		if p := ovState.Patterns[id]; p != nil {
			sum = short(p.Text, 120)
		}
		items = append(items, hardReviewItem{
			ID:              id,
			Layer:           "overview",
			Category:        hardReviewCatMonthlyEraClosePending,
			Reason:          "era_close_breaker_tripped",
			Summary:         sum,
			SuggestedAction: hardReviewActionReviewEraClose,
			Selected:        false,
		})
	}

	catOrder := map[string]int{
		hardReviewCatLegacyGrandfathered:     0,
		hardReviewCatAutoHardBlocked:         1,
		hardReviewCatMissingCarrierSituation: 2,
		hardReviewCatHardProtectedTrimmed:    3,
		hardReviewCatMonthlyEraClosePending:  4,
	}
	sort.Slice(items, func(i, j int) bool {
		if catOrder[items[i].Category] != catOrder[items[j].Category] {
			return catOrder[items[i].Category] < catOrder[items[j].Category]
		}
		return items[i].ID < items[j].ID
	})

	plan := hardReviewPlanFile{
		Version:     1,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		DefaultRule: "keep_unchanged_no_deadline",
		Items:       items,
	}
	if plan.Items == nil {
		plan.Items = []hardReviewItem{}
	}
	planBytes, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	planBytes = append(planBytes, '\n')
	if err := writeHardRestoreAtomicBytes(outPath, planBytes); err != nil {
		return fmt.Errorf("write plan %s: %w", outPath, err)
	}

	byCat := map[string]int{
		hardReviewCatLegacyGrandfathered:     0,
		hardReviewCatAutoHardBlocked:         0,
		hardReviewCatMissingCarrierSituation: 0,
		hardReviewCatHardProtectedTrimmed:    0,
		hardReviewCatMonthlyEraClosePending:  0,
	}
	idsByCat := map[string][]string{
		hardReviewCatLegacyGrandfathered:     {},
		hardReviewCatAutoHardBlocked:         {},
		hardReviewCatMissingCarrierSituation: {},
		hardReviewCatHardProtectedTrimmed:    {},
		hardReviewCatMonthlyEraClosePending:  {},
	}
	for _, it := range items {
		byCat[it.Category]++
		idsByCat[it.Category] = append(idsByCat[it.Category], it.ID)
	}
	summary := hardReviewPlanSummary{
		Mode:       "plan",
		StateDir:   stateDir,
		PlanFile:   outPath,
		Total:      len(items),
		ByCategory: byCat,
		IDsByCat:   idsByCat,
	}
	b, _ := json.Marshal(summary)
	_, err = fmt.Fprintln(out, string(b))
	return err
}

func hardReviewApply(stateDir, inPath, backupDir, todayFlag, actorFlag string, out io.Writer) error {
	if strings.TrimSpace(stateDir) == "" {
		return errors.New("-apply requires -state")
	}
	if fi, err := os.Stat(stateDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("-state %s must be an existing directory", stateDir)
	}
	if strings.TrimSpace(inPath) == "" {
		return errors.New("-apply requires -in")
	}
	rawPlan, err := os.ReadFile(inPath)
	if err != nil {
		return fmt.Errorf("read plan %s: %w", inPath, err)
	}
	var plan hardReviewPlanFile
	if err := json.Unmarshal(rawPlan, &plan); err != nil {
		return fmt.Errorf("parse plan %s: %w", inPath, err)
	}

	today := strings.TrimSpace(todayFlag)
	if today == "" {
		today = time.Now().UTC().Format("2006-01-02")
	}
	actor := strings.TrimSpace(actorFlag)
	if actor == "" {
		actor = "hard_review_apply"
	}
	bkDir := strings.TrimSpace(backupDir)
	if bkDir == "" {
		bkDir = stateDir
	}

	type reviewAction struct {
		ID       string
		Layer    string
		Decision string
	}
	var (
		ovActions  []reviewAction
		ledActions []reviewAction
		skippedIDs []string
	)
	for _, it := range plan.Items {
		id := strings.TrimSpace(it.ID)
		if id == "" {
			continue
		}
		if !it.Selected {
			skippedIDs = append(skippedIDs, id)
			continue
		}
		dec, err := resolveHardReviewDecision(it)
		if err != nil {
			return fmt.Errorf("item %s: %w", id, err)
		}
		if dec == hardReviewDecisionKeep {
			skippedIDs = append(skippedIDs, id)
			continue
		}
		layer := inferReviewLayer(id, it.Layer)
		switch layer {
		case "overview":
			ovActions = append(ovActions, reviewAction{ID: id, Layer: layer, Decision: dec})
		case "ledger":
			ledActions = append(ledActions, reviewAction{ID: id, Layer: layer, Decision: dec})
		default:
			skippedIDs = append(skippedIDs, id)
		}
	}

	lock, err := acquireServeExclusiveLock(stateDir)
	if err != nil {
		return err
	}
	defer releaseServeLock(lock)

	stampStr := time.Now().UTC().Format("20060102T150405Z")
	nowRFC := time.Now().UTC().Format(time.RFC3339)
	summary := hardReviewApplySummary{
		Mode:       "apply",
		StateDir:   stateDir,
		PlanFile:   inPath,
		AppliedIDs: []string{},
		SkippedIDs: sortedUniqueStrings(skippedIDs),
		MissingIDs: []string{},
	}

	type ovLedgerSync struct {
		Pattern  *overview.Pattern
		WantHard bool
	}
	var syncToLedger []ovLedgerSync

	if len(ovActions) > 0 {
		ovPath := filepath.Join(stateDir, overview.File)
		origOvRaw, err := os.ReadFile(ovPath)
		if err != nil {
			return fmt.Errorf("read %s: %w", ovPath, err)
		}
		summary.OverviewSHA256Before = sha256Hex(origOvRaw)
		summary.OverviewSHA256After = summary.OverviewSHA256Before

		ovHolder, err := overview.Open(stateDir)
		if err != nil {
			return fmt.Errorf("open overview: %w", err)
		}
		selectedOvIDs := make([]string, 0, len(ovActions))
		for _, act := range ovActions {
			selectedOvIDs = append(selectedOvIDs, act.ID)
		}
		selectedOvIDs = sortedUniqueStrings(selectedOvIDs)

		var (
			ovChanged   bool
			ovApplied   []string
			ovMissing   []string
			ovAuditLogs []entry.HardAuditEvent
		)
		// Preview whether anything will change and write 0600 backup before persisting.
		snap := ovHolder.Snapshot()
		wouldMutate := false
		for _, act := range ovActions {
			if p := snap.Patterns[act.ID]; p != nil && p.Lifecycle != overview.Retired {
				wouldMutate = true
				break
			}
		}
		if wouldMutate {
			bp := filepath.Join(bkDir, fmt.Sprintf("overview-state.pre-hard-review-%s.json", stampStr))
			if err := writeHardRestoreAtomicBytes(bp, origOvRaw); err != nil {
				return fmt.Errorf("write overview backup %s: %w", bp, err)
			}
			summary.OverviewBackupFile = bp
		}

		err = ovHolder.UpdateExplicitUser(actor, selectedOvIDs, func(osState *overview.State) (bool, error) {
			for _, act := range ovActions {
				p := osState.Patterns[act.ID]
				if p == nil || p.Lifecycle == overview.Retired {
					ovMissing = append(ovMissing, act.ID)
					continue
				}
				lcBefore := p.Lifecycle
				hardBefore := p.Hard
				mutated := false
				switch act.Decision {
				case hardReviewDecisionConfirmHard:
					if !p.Hard || !p.Rooted || p.HardSource != overview.HardSourceUserConfirmed {
						p.Hard = true
						p.Rooted = true
						p.HardSource = overview.HardSourceUserConfirmed
						p.UpdatedAt = nowRFC
						mutated = true
					}
					cp := *p
					cp.EvidenceIDs = slices.Clone(p.EvidenceIDs)
					cp.Categories = slices.Clone(p.Categories)
					cp.Subjects = slices.Clone(p.Subjects)
					cp.Poles = slices.Clone(p.Poles)
					syncToLedger = append(syncToLedger, ovLedgerSync{Pattern: &cp, WantHard: true})
				case hardReviewDecisionUnhard:
					if p.Hard || p.HardSource != overview.HardSourceNone {
						p.Hard = false
						p.HardSource = overview.HardSourceNone
						p.UpdatedAt = nowRFC
						mutated = true
					}
					cp := *p
					cp.EvidenceIDs = slices.Clone(p.EvidenceIDs)
					cp.Categories = slices.Clone(p.Categories)
					cp.Subjects = slices.Clone(p.Subjects)
					cp.Poles = slices.Clone(p.Poles)
					syncToLedger = append(syncToLedger, ovLedgerSync{Pattern: &cp, WantHard: false})
				case hardReviewDecisionEraClose:
					if p.Used() {
						p.Lifecycle = overview.EraClosed
						p.Reason = "hard_review: user confirmed era_closed"
						p.UpdatedAt = nowRFC
						mutated = true
					}
				}
				if mutated {
					ovChanged = true
					ovApplied = append(ovApplied, act.ID)
					ovAuditLogs = append(ovAuditLogs, entry.HardAuditEvent{
						Layer:      "overview",
						ID:         act.ID,
						Op:         "hard_review_" + act.Decision,
						From:       lcBefore,
						To:         p.Lifecycle,
						HardBefore: hardBefore,
						HardAfter:  p.Hard,
						Reason:     actor,
					})
				}
			}
			return ovChanged, nil
		})
		if err != nil {
			return err
		}
		for _, ev := range ovAuditLogs {
			log.Print(entry.FormatHardAuditLog(ev))
		}
		summary.AppliedIDs = append(summary.AppliedIDs, ovApplied...)
		summary.MissingIDs = append(summary.MissingIDs, ovMissing...)
		if newRaw, err := os.ReadFile(ovPath); err == nil {
			summary.OverviewSHA256After = sha256Hex(newRaw)
		}
	}

	if len(ledActions) > 0 || len(syncToLedger) > 0 {
		ledPath := filepath.Join(stateDir, ledger.File)
		origLedRaw, readErr := os.ReadFile(ledPath)
		if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return fmt.Errorf("read %s: %w", ledPath, readErr)
		}
		if len(origLedRaw) > 0 {
			summary.LedgerSHA256Before = sha256Hex(origLedRaw)
			summary.LedgerSHA256After = summary.LedgerSHA256Before
		}
		ledHolder, err := ledger.Open(stateDir)
		if err != nil {
			return fmt.Errorf("open ledger: %w", err)
		}

		var (
			ledApplied   []string
			ledMissing   []string
			ledAuditLogs []entry.HardAuditEvent
		)

		applyLedgerMutations := func(ls *ledger.State, collect bool) bool {
			changed := false
			for _, act := range ledActions {
				r := ls.Resolve(act.ID)
				if r == nil || r.Status == ledger.StatusRetired {
					if collect {
						ledMissing = append(ledMissing, act.ID)
					}
					continue
				}
				fromSt := string(r.Status)
				hardBefore := r.Status == ledger.StatusHard
				ok := false
				switch act.Decision {
				case hardReviewDecisionConfirmHard:
					r.ConfirmedBy = "user"
					ok = ls.PromoteHard(r.ID, ledger.HardUserConfirmed, today)
				case hardReviewDecisionUnhard:
					ok = ls.StepDownHard(r.ID, today)
				}
				if ok {
					changed = true
					if collect {
						ledApplied = append(ledApplied, r.ID)
						ledAuditLogs = append(ledAuditLogs, entry.HardAuditEvent{
							Layer:      "ledger",
							ID:         r.ID,
							Op:         "hard_review_" + act.Decision,
							From:       fromSt,
							To:         string(r.Status),
							HardBefore: hardBefore,
							HardAfter:  r.Status == ledger.StatusHard,
							Reason:     actor,
						})
					}
				}
			}
			for _, syn := range syncToLedger {
				if _, ok := syncOverviewHardToLedger(ls, syn.Pattern, syn.WantHard, today); ok {
					changed = true
				}
			}
			return changed
		}

		if len(origLedRaw) > 0 && applyLedgerMutations(ledHolder.Snapshot().Clone(), false) {
			bp := filepath.Join(bkDir, fmt.Sprintf("ledger-state.pre-hard-review-%s.json", stampStr))
			if err := writeHardRestoreAtomicBytes(bp, origLedRaw); err != nil {
				return fmt.Errorf("write ledger backup %s: %w", bp, err)
			}
			summary.LedgerBackupFile = bp
		}

		err = ledHolder.Update(func(ls *ledger.State) (bool, error) {
			return applyLedgerMutations(ls, true), nil
		})
		if err != nil {
			return err
		}
		for _, ev := range ledAuditLogs {
			log.Print(entry.FormatHardAuditLog(ev))
		}
		summary.AppliedIDs = append(summary.AppliedIDs, ledApplied...)
		summary.MissingIDs = append(summary.MissingIDs, ledMissing...)
		if newRaw, err := os.ReadFile(ledPath); err == nil {
			summary.LedgerSHA256After = sha256Hex(newRaw)
		}
	}

	summary.AppliedIDs = sortedUniqueStrings(summary.AppliedIDs)
	summary.MissingIDs = sortedUniqueStrings(summary.MissingIDs)
	summary.AppliedCount = len(summary.AppliedIDs)
	b, _ := json.Marshal(summary)
	_, err = fmt.Fprintln(out, string(b))
	return err
}

func resolveHardReviewDecision(it hardReviewItem) (string, error) {
	dec := strings.ToLower(strings.TrimSpace(it.Decision))
	if dec == "" {
		switch it.SuggestedAction {
		case hardReviewActionUnhard:
			dec = hardReviewDecisionUnhard
		case hardReviewActionReviewEraClose:
			dec = hardReviewDecisionEraClose
		case hardReviewActionAddSituation, hardReviewActionTrimClauses:
			return hardReviewDecisionKeep, nil
		default:
			return "", fmt.Errorf("selected item requires explicit decision (confirm_hard, unhard, era_close, or keep)")
		}
	}
	switch dec {
	case hardReviewDecisionConfirmHard, hardReviewDecisionUnhard, hardReviewDecisionEraClose, hardReviewDecisionKeep:
		return dec, nil
	default:
		return "", fmt.Errorf("unsupported decision %q", dec)
	}
}

func inferReviewLayer(id, explicit string) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case "overview", "ledger", "entry":
		return strings.ToLower(strings.TrimSpace(explicit))
	}
	switch {
	case strings.HasPrefix(id, "ov:"):
		return "overview"
	case strings.HasPrefix(id, "lr-"), strings.HasPrefix(id, "lg-"), strings.HasPrefix(id, "lp-"):
		return "ledger"
	default:
		return "entry"
	}
}

func ledgerAutoHardBlockReason(ls *ledger.State, r *ledger.LedgerRule, st *store.State) string {
	if blocked, reason := ls.IsRuleBlockedBySafetyGates(r, st); blocked {
		return entry.ExitReasonAutoHardSafetyBlocked + ":" + reason
	}
	if ledger.UsesV07Provenance(r) {
		if st != nil {
			if ledger.CollectRuleProvenanceV07(r, st).Quotes < 1 {
				return entry.ExitReasonAutoHardNoUserQuote
			}
		} else if r.PromotionBasis == nil || len(r.PromotionBasis.QuoteIDs) < 1 {
			return entry.ExitReasonAutoHardNoUserQuote
		}
	} else if ledger.CollectRuleProvenance(r, st).NonS6UserQuotes < 1 {
		return entry.ExitReasonAutoHardNoUserQuote
	}
	return ""
}

func overviewAutoHardBlockReason(st *store.State, p *overview.Pattern) string {
	if p == nil || !p.Hard || p.HardSource != overview.HardSourceNone {
		return ""
	}
	if entry.IsAdhocIncidentShellText(p.Text) {
		return entry.ExitReasonAutoHardSafetyBlocked + ":adhoc_incident_shell"
	}
	if entry.IsAssistantReportingScriptText(p.Text) {
		return entry.ExitReasonAutoHardSafetyBlocked + ":assistant_reporting_script"
	}
	if entry.ClassifyPermissionPolarity(strings.TrimSpace(p.Text+" "+p.Exception), "") == entry.PermissionGrantOrRelax {
		return entry.ExitReasonAutoHardSafetyBlocked + ":permission_grant_or_relax"
	}
	if st != nil && !overviewHasDirectUserQuote(st, p) {
		return entry.ExitReasonAutoHardNoUserQuote
	}
	return ""
}

func overviewHasDirectUserQuote(st *store.State, p *overview.Pattern) bool {
	if st == nil || p == nil {
		return false
	}
	visited := map[string]bool{}
	var walk func(id string, depth int) bool
	walk = func(id string, depth int) bool {
		if id == "" || visited[id] || depth > 4 {
			return false
		}
		visited[id] = true
		e := st.Entries[id]
		if e == nil || e.Deleted {
			return false
		}
		for _, ev := range e.Evidence {
			if entry.IsNonS6UserQuoteEvidence(ev) {
				return true
			}
		}
		for _, mid := range e.Members {
			if walk(mid, depth+1) {
				return true
			}
		}
		return false
	}
	for _, eid := range p.EvidenceIDs {
		if walk(eid, 0) {
			return true
		}
	}
	return false
}

func loadHardReviewExitAudit(stateDir, explicitPath string) (*exitaudit.Report, error) {
	path := strings.TrimSpace(explicitPath)
	optional := false
	if path == "" {
		path = filepath.Join(stateDir, "exit-audit.json")
		optional = true
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read exit-audit %s: %w", path, err)
	}
	var rep exitaudit.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		return nil, fmt.Errorf("parse exit-audit %s: %w", path, err)
	}
	return &rep, nil
}

func resolveReviewItemInfo(id string, ovState *overview.State, ledState *ledger.State, st *store.State) (layer, summary string) {
	if ledState != nil {
		if r := ledState.Resolve(id); r != nil {
			return "ledger", short(r.EffectiveText(), 120)
		}
	}
	if ovState != nil {
		if p := ovState.Patterns[id]; p != nil {
			return "overview", short(p.Text, 120)
		}
	}
	if st != nil {
		if e := st.Entries[id]; e != nil {
			return "entry", short(e.Shown(), 120)
		}
	}
	return inferReviewLayer(id, ""), ""
}

func sortedUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
