package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// maxCarrierMergeHops bounds merge-chain resolution across curated entries,
// ledger rules, and overview patterns, matching ledger.State.Resolve's 5-hop
// bound while guarding against cycles with an explicit visited set.
const maxCarrierMergeHops = 5

type carrierTargetKind string

const (
	carrierTargetEntry    carrierTargetKind = "entry"
	carrierTargetLedger   carrierTargetKind = "ledger"
	carrierTargetOverview carrierTargetKind = "overview"
)

// carrierTarget is the single shared classification of an entry or carrier ID
// used by applicability-import, exit-audit, and runtime alias resolution.
//
// Reason precedence is strictly mutually exclusive:
// merge_cycle / merge_hop_limit > merged > tombstoned > retired > demoted >
// era_closed > inactive:<status> > not_exported >
// class_changed / category_changed > no_live_backing > missing.
type carrierTarget struct {
	id               string
	kind             carrierTargetKind
	entry            *entry.Entry
	backing          []*entry.Entry
	origBackingIDs   []string
	skipReason       string
	transitionReason string
	mergedInto       string
	successorLive    bool
	mergeChainBroken bool
	hasMergeHop      bool
	refuse           string
}

func (t carrierTarget) isActive() bool {
	return t.id != "" && t.refuse == "" && t.skipReason == "" && !t.mergeChainBroken && len(t.backing) > 0
}

// resolveCarrierTarget resolves id across curated entries (hot and cold tiers),
// portrait carriers, exported overview exit IDs (all five ExitID shapes), and
// ledger rules using one shared set of predicates.
func resolveCarrierTarget(id string, st, ovSt *store.State, src offlineExitSources) carrierTarget {
	id = strings.TrimSpace(id)
	if id == "" {
		return carrierTarget{skipReason: "missing"}
	}
	lookup := store.EntryLookup(st)
	if lookup != nil {
		if e := lookup(id); e != nil {
			if e.Live() {
				return carrierTarget{
					id:             id,
					kind:           carrierTargetEntry,
					entry:          e,
					backing:        []*entry.Entry{e},
					origBackingIDs: []string{id},
				}
			}
			if strings.TrimSpace(e.MergedInto) != "" {
				target, live, broken := walkEntryMergeChain(lookup, id, e.MergedInto)
				if broken != "" {
					return carrierTarget{
						id:               id,
						kind:             carrierTargetEntry,
						skipReason:       broken,
						transitionReason: broken,
						mergeChainBroken: true,
						hasMergeHop:      true,
					}
				}
				return carrierTarget{
					id:               id,
					kind:             carrierTargetEntry,
					skipReason:       "merged",
					transitionReason: "merged",
					mergedInto:       target,
					successorLive:    live,
					hasMergeHop:      true,
				}
			}
			reason := inactiveEntryReason(e)
			return carrierTarget{id: id, kind: carrierTargetEntry, skipReason: reason, transitionReason: reason}
		}
	}
	if isPortraitCarrierID(id, src.Portrait) {
		return carrierTarget{
			id:     id,
			refuse: fmt.Sprintf("portrait carrier %q is not supported by applicability-import; record user-grade corrections on the backing curated entry IDs instead", id),
		}
	}
	if strings.HasPrefix(id, "ov:") {
		baseID, hasExitClass, valid := parseOverviewCarrierID(id)
		if !valid || src.Overview == nil {
			return carrierTarget{id: id, kind: carrierTargetOverview, skipReason: "missing"}
		}
		p := src.Overview.Patterns[baseID]
		if p == nil {
			return carrierTarget{id: id, kind: carrierTargetOverview, skipReason: "missing"}
		}
		origBacking := overviewCarrierBackingIDs(p)
		if p.Lifecycle == overview.Retired {
			if firstNext := extractOverviewMergeTarget(p.Reason); firstNext != "" {
				target, live, broken := walkOverviewMergeChain(st, ovSt, src.Overview, baseID, firstNext)
				if broken != "" {
					return carrierTarget{
						id:               id,
						kind:             carrierTargetOverview,
						origBackingIDs:   origBacking,
						skipReason:       broken,
						transitionReason: broken,
						mergeChainBroken: true,
						hasMergeHop:      true,
					}
				}
				return carrierTarget{
					id:               id,
					kind:             carrierTargetOverview,
					origBackingIDs:   origBacking,
					skipReason:       "merged",
					transitionReason: "merged",
					mergedInto:       target,
					successorLive:    live,
					hasMergeHop:      true,
				}
			}
			return carrierTarget{id: id, kind: carrierTargetOverview, origBackingIDs: origBacking, skipReason: "retired", transitionReason: "retired"}
		}
		if p.Lifecycle == overview.EraClosed {
			return carrierTarget{id: id, kind: carrierTargetOverview, origBackingIDs: origBacking, skipReason: "era_closed", transitionReason: "era_closed"}
		}
		if !p.Used() {
			reason := "inactive:" + strings.TrimSpace(p.Lifecycle)
			return carrierTarget{id: id, kind: carrierTargetOverview, origBackingIDs: origBacking, skipReason: reason, transitionReason: reason}
		}
		wantExitID := overview.ExitID(ovSt, p)
		if wantExitID == "" {
			return carrierTarget{id: id, kind: carrierTargetOverview, origBackingIDs: origBacking, skipReason: "not_exported", transitionReason: "not_exported"}
		}
		backing := liveEntriesByIDs(st, origBacking)
		if !hasExitClass || id != wantExitID {
			trReason := "class_changed"
			if hasExitClass && strings.HasPrefix(id, "ov:cat:") && strings.HasPrefix(wantExitID, "ov:cat:") {
				trReason = "category_changed"
			}
			return carrierTarget{
				id:               id,
				kind:             carrierTargetOverview,
				origBackingIDs:   origBacking,
				transitionReason: trReason,
				mergedInto:       wantExitID,
				successorLive:    len(backing) > 0,
				refuse:           fmt.Sprintf("overview carrier %q does not match its runtime exit ID %q (use the exported exit ID with its exit class)", id, wantExitID),
			}
		}
		if len(backing) == 0 {
			return carrierTarget{id: id, kind: carrierTargetOverview, origBackingIDs: origBacking, skipReason: "no_live_backing", transitionReason: "no_live_backing"}
		}
		return carrierTarget{id: id, kind: carrierTargetOverview, backing: backing, origBackingIDs: origBacking}
	}
	if src.Ledger != nil {
		if r := src.Ledger.Rules[id]; r != nil {
			baseIDs := r.BaseEvidenceIDs()
			if strings.TrimSpace(r.MergedInto) != "" {
				target, live, broken := walkLedgerMergeChain(st, src.Ledger, id, r.MergedInto)
				if broken != "" {
					return carrierTarget{
						id:               id,
						kind:             carrierTargetLedger,
						origBackingIDs:   baseIDs,
						skipReason:       broken,
						transitionReason: broken,
						mergeChainBroken: true,
						hasMergeHop:      true,
					}
				}
				return carrierTarget{
					id:               id,
					kind:             carrierTargetLedger,
					origBackingIDs:   baseIDs,
					skipReason:       "merged",
					transitionReason: "merged",
					mergedInto:       target,
					successorLive:    live,
					hasMergeHop:      true,
				}
			}
			if src.Ledger.IsLineageTombstoned(r.ID, baseIDs, r.Text) {
				return carrierTarget{id: id, kind: carrierTargetLedger, origBackingIDs: baseIDs, skipReason: "tombstoned", transitionReason: "tombstoned"}
			}
			if r.Status == ledger.StatusRetired {
				return carrierTarget{id: id, kind: carrierTargetLedger, origBackingIDs: baseIDs, skipReason: "retired", transitionReason: "retired"}
			}
			if r.Status == ledger.StatusDemoted {
				return carrierTarget{id: id, kind: carrierTargetLedger, origBackingIDs: baseIDs, skipReason: "demoted", transitionReason: "demoted"}
			}
			if !r.Status.Live() {
				reason := "inactive:" + string(r.Status)
				return carrierTarget{id: id, kind: carrierTargetLedger, origBackingIDs: baseIDs, skipReason: reason, transitionReason: reason}
			}
			backing := liveEntriesByIDs(st, baseIDs)
			if len(backing) == 0 {
				return carrierTarget{id: id, kind: carrierTargetLedger, origBackingIDs: baseIDs, skipReason: "no_live_backing", transitionReason: "no_live_backing"}
			}
			return carrierTarget{id: id, kind: carrierTargetLedger, backing: backing, origBackingIDs: baseIDs}
		}
	}
	return carrierTarget{id: id, skipReason: "missing"}
}

// collectActiveCarrierGroups returns the active ledger and exported overview
// carrier groups mapped to their declared backing entry IDs using the exact
// same resolveCarrierTarget predicates used by applicability-import.
func collectActiveCarrierGroups(st, ovSt *store.State, src offlineExitSources) map[string][]string {
	out := map[string][]string{}
	if src.Ledger != nil {
		ids := make([]string, 0, len(src.Ledger.Rules))
		for id := range src.Ledger.Rules {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			tgt := resolveCarrierTarget(id, st, ovSt, src)
			if tgt.kind == carrierTargetLedger && tgt.isActive() {
				out[tgt.id] = tgt.origBackingIDs
			}
		}
	}
	if src.Overview != nil {
		ids := make([]string, 0, len(src.Overview.Patterns))
		for id := range src.Overview.Patterns {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			p := src.Overview.Patterns[id]
			if p == nil || !p.Used() {
				continue
			}
			exitID := overview.ExitID(ovSt, p)
			if exitID == "" {
				continue
			}
			tgt := resolveCarrierTarget(exitID, st, ovSt, src)
			if tgt.kind == carrierTargetOverview && tgt.isActive() {
				out[tgt.id] = tgt.origBackingIDs
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func walkEntryMergeChain(lookup func(string) *entry.Entry, startID, firstNext string) (target string, live bool, broken string) {
	seen := map[string]bool{startID: true}
	cur := strings.TrimSpace(firstNext)
	for hop := 1; hop <= maxCarrierMergeHops; hop++ {
		if cur == "" {
			return "", false, ""
		}
		if seen[cur] {
			return "", false, "merge_cycle"
		}
		seen[cur] = true
		e := lookup(cur)
		if e == nil {
			return cur, false, ""
		}
		if next := strings.TrimSpace(e.MergedInto); next != "" {
			if hop == maxCarrierMergeHops {
				return "", false, "merge_hop_limit"
			}
			cur = next
			continue
		}
		return cur, e.Live(), ""
	}
	return "", false, "merge_hop_limit"
}

func walkLedgerMergeChain(st *store.State, s *ledger.State, startID, firstNext string) (target string, live bool, broken string) {
	seen := map[string]bool{startID: true}
	cur := strings.TrimSpace(firstNext)
	for hop := 1; hop <= maxCarrierMergeHops; hop++ {
		if cur == "" {
			return "", false, ""
		}
		if seen[cur] {
			return "", false, "merge_cycle"
		}
		seen[cur] = true
		r := s.Rules[cur]
		if r == nil {
			return cur, false, ""
		}
		if next := strings.TrimSpace(r.MergedInto); next != "" {
			if hop == maxCarrierMergeHops {
				return "", false, "merge_hop_limit"
			}
			cur = next
			continue
		}
		baseIDs := r.BaseEvidenceIDs()
		active := r.Status.Live() && !s.IsLineageTombstoned(r.ID, baseIDs, r.Text) && len(liveEntriesByIDs(st, baseIDs)) > 0
		return r.ID, active, ""
	}
	return "", false, "merge_hop_limit"
}

func walkOverviewMergeChain(st, ovSt *store.State, s *overview.State, startBaseID, firstNext string) (target string, live bool, broken string) {
	seen := map[string]bool{startBaseID: true}
	cur := strings.TrimSpace(firstNext)
	for hop := 1; hop <= maxCarrierMergeHops; hop++ {
		if cur == "" {
			return "", false, ""
		}
		if seen[cur] {
			return "", false, "merge_cycle"
		}
		seen[cur] = true
		p := s.Patterns[cur]
		if p == nil {
			return cur, false, ""
		}
		if p.Lifecycle == overview.Retired {
			if next := extractOverviewMergeTarget(p.Reason); next != "" {
				if hop == maxCarrierMergeHops {
					return "", false, "merge_hop_limit"
				}
				cur = next
				continue
			}
			return cur, false, ""
		}
		if p.Used() {
			if exitID := overview.ExitID(ovSt, p); exitID != "" {
				active := len(liveEntriesByIDs(st, overviewCarrierBackingIDs(p))) > 0
				return exitID, active, ""
			}
		}
		return cur, false, ""
	}
	return "", false, "merge_hop_limit"
}

// extractOverviewMergeTarget extracts the target pattern ID from overview
// merge reasons written by both overview/monthly.go ("merged into <id>") and
// overview/reconcile.go ("reconciled: merged into <id>").
func extractOverviewMergeTarget(reason string) string {
	r := strings.TrimSpace(reason)
	for _, prefix := range []string{"reconciled: merged into ", "merged into "} {
		if strings.HasPrefix(r, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(r, prefix))
		}
	}
	return ""
}

func overviewCarrierBackingIDs(p *overview.Pattern) []string {
	if p == nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]string{p.EvidenceIDs, p.CoveredIDs} {
		for _, eid := range list {
			eid = strings.TrimSpace(eid)
			if eid == "" || seen[eid] {
				continue
			}
			seen[eid] = true
			out = append(out, eid)
		}
	}
	return out
}

func inactiveEntryReason(e *entry.Entry) string {
	if e == nil {
		return "missing"
	}
	switch {
	case e.Deleted:
		return "deleted"
	case e.Status == entry.Retired:
		return "retired"
	case len(e.Verdicts) > 0 && e.Verdicts[len(e.Verdicts)-1].Mark == "wrong":
		return "marked_wrong"
	case e.ValidTo != "":
		return "expired_valid_to"
	default:
		return "inactive"
	}
}

func isPortraitCarrierID(id string, pt *portrait.Portrait) bool {
	if strings.HasPrefix(id, "pt-") || strings.HasPrefix(id, "portrait:") {
		return true
	}
	if pt == nil {
		return false
	}
	for _, sec := range pt.Sections {
		for _, cl := range sec.Claims {
			if strings.TrimSpace(cl.ID) == id {
				return true
			}
		}
	}
	return false
}

// parseOverviewCarrierID parses bare overview IDs (ov:<hex>) and all five
// overview.ExitID shapes: ov:pattern:<hex>, ov:guardrail:<hex>,
// ov:profile:<hex>, ov:runbook:<hex>, and ov:cat:<category>:<hex>.
func parseOverviewCarrierID(id string) (baseID string, hasExitClass bool, valid bool) {
	if !strings.HasPrefix(id, "ov:") {
		return "", false, false
	}
	rest := strings.TrimPrefix(id, "ov:")
	if rest == "" {
		return "", false, false
	}
	parts := strings.Split(rest, ":")
	switch len(parts) {
	case 1:
		if parts[0] == "" {
			return "", false, false
		}
		return "ov:" + parts[0], false, true
	case 2:
		switch parts[0] {
		case "pattern", "guardrail", "profile", "runbook":
			if parts[1] == "" {
				return "", false, false
			}
			return "ov:" + parts[1], true, true
		default:
			return "", false, false
		}
	case 3:
		if parts[0] == "cat" && parts[1] != "" && parts[2] != "" {
			return "ov:" + parts[2], true, true
		}
		return "", false, false
	default:
		return "", false, false
	}
}

func liveEntriesByIDs(st *store.State, idLists ...[]string) []*entry.Entry {
	lookup := store.EntryLookup(st)
	if lookup == nil {
		return nil
	}
	var out []*entry.Entry
	seen := map[string]bool{}
	for _, list := range idLists {
		for _, id := range list {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			if e := lookup(id); e != nil && e.Live() {
				out = append(out, e)
			}
		}
	}
	return out
}
