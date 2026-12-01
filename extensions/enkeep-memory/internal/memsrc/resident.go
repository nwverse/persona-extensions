package memsrc

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/recall"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// The v0.5 four-section + dynamic hot-slot standing set (§6.1, §6.2):
//
//   - Band 0 (Hot Slot): dynamic 0%–10% at 4 KB (<=400 B, <=2 entries) and 0%–8% at 16 KB (<=1,000 B, <=4 entries)
//     for genuinely user-owned Pinned entries, active 7-day non-ops Fast-Path corrections, and ledger rules with
//     RecentViol14d >= 2. Unused hot-slot bytes return to the main bands.
//   - Band 1A (Anti-Misread Guardrail Floor, [界]): guaranteed floor (4 KB <=450 B / <=4 lines; 16 KB <=1,200 B / <=8
//     lines) packed first after Band 0 so anti-misread guardrails can never be crowded out by principles or regular
//     contracts. Unused bytes return to the remaining bands.
//   - Band 1B (Core Profile & Cognitive Patterns, [画]): user core positioning (identity_stage) and top-level
//     communication/cognitive patterns (4 KB ~22%–25%; 16 KB ~8% capped at <=1,200 B / <=7 lines so trivia never bloats
//     the standing block).
//   - Band 2 (Ledger Rules & Universal Contracts, [硬]/[契]): locked BEFORE Band 3 so specific [硬] hard rules can
//     never be contradicted or overridden by generic principles (4 KB ~35% with <=3 [硬]; 16 KB ~48% with <=10 [硬]).
//     Enforces polarity balance (check <=45%, act <=35%, communicate <=30%, route <=30%) and non-generic group cap.
//   - Band 3 (Cross-Event Cognitive Principles, [原]): reconciled L1 principles with Poles/Exception (4 KB ~43%–47%;
//     16 KB ~30%), filtered by the anti-contradiction guard against locked Band 0 / Band 2 [硬] rules.
//
// L1 Semantic Coverage Contract (§6.1):
//   - Primary L1 / Ledger candidates always pack ahead of L0 entries.
//   - When a band still has remaining budget, uncovered high-priority entries (UserOwned, SeedConfirmed, active/hard
//     Ledger rules, GuardrailExempt, or ViolationCount >= 2) are checked for explicit CoveredIDs and semantic coverage
//     (Jaccard >= 0.45 or Overlap >= 0.60) against already-chosen standing items; uncovered ones legitimately supplement
//     the band rather than being silently dropped just because one L1 pattern exists.
//
// Hard invariants enforced in code:
//   - 0 ops_runbook entries (entry.IsOpsRunbookEntry) in global standing.
//   - 0 S6 assistant_note pass-through entries (entry.IsAssistantNote) in global standing.
//   - 0 ephemeral entries (entry.IsEphemeral) in global standing.
//   - 0 sensitive or restricted-space entries in global standing (unless pure interaction GuardrailExempt=true).
//   - 0 person portraits or subjective person evaluations in global standing.
//   - 0 untrusted agent-only persona entries (entry.IsUntrustedAgentOnly) in global standing.
const (
	ResidentBytes = 1400
	ResidentMost  = 12

	// HotSlotShare, HotSlotMaxBytes, HotSlotMax, HotSlotTTLDays bound Band 0 (Hot Slot) at 4 KB.
	HotSlotShare    = 0.10
	HotSlotMaxBytes = 400
	HotSlotMax      = 2
	HotSlotTTLDays  = 7

	// 16 KB Band 0 scaling (§6.2).
	HotSlotShare16K    = 0.08
	HotSlotMaxBytes16K = 1000
	HotSlotMax16K      = 4

	// Band 1A ([界] Anti-Misread Guardrail) guaranteed floor limits (§4.5, §6.2).
	GuardrailMaxBytes4K  = 450
	GuardrailMax4K       = 4
	GuardrailMaxBytes16K = 1200
	GuardrailMax16K      = 8

	// Band 1B ([画] Core Profile) 16 KB cap to prevent diet/sleep trivia bloat (§6.2).
	ProfileMaxBytes16K = 1200
	ProfileMax16K      = 7

	// Main section shares at 4 KB (0.22 + 0.43 + 0.35 = 1.00).
	ProfileShare      = 0.22
	PrincipleShare    = 0.43
	ContractShare     = 0.35
	ProfileShareMax   = 0.25
	PrincipleShareMax = 0.47

	// MinResidentBytes and MaxResidentBytes bound the resident_bytes setting (persona-extension.json): the hub's
	// standing room is 4, 8 or 16 KB.
	MinResidentBytes = 800
	MaxResidentBytes = 16384

	// HardContractLimit caps [硬] lines at 4 KB; HardContractLimit16K relaxes the cap to 10 at 16 KB (§6.2).
	HardContractLimit    = 3
	HardContractLimit16K = 10

	// PolarityShare is the default cap for an unspecified contract polarity; specific polarities use polarityShareOf
	// (check <= 45%, act <= 35%, communicate <= 30%, route <= 30%).
	PolarityShare = 0.35
	// GroupShare caps any single non-generic occasion/type class ("<facet>:<type>") within a section's effective room.
	GroupShare = 0.20

	// Per-line maximum lengths in bytes by section.
	HotTextMost       = 260
	GuardrailTextMost = 240
	ProfileTextMost   = 240
	PrincipleTextMost = 340
	ContractTextMost  = 360
	residentTextMost  = 340

	// sameRule is the bigram Jaccard threshold above which two standing lines are treated as duplicates.
	sameRule = 0.45
	// sameCoverageOverlap / sameCoverageShared define L1 semantic coverage overlap (§6.1: Overlap >= 0.60).
	sameCoverageOverlap = 0.60
	sameCoverageShared  = 6
	// sameColdRule / sameColdShared catch near-duplicate cold-start L0 lines.
	sameColdRule   = 0.45
	sameColdShared = 12
	// coldDedupTop is how many of a cold-start section's best lines are clustered (more never fit in 16 KB).
	coldDedupTop = 240
	// rankHot is the first hot-slot rank (995..992); rankStand is the first main-section rank (989 down).
	rankHot   = 995
	rankStand = 989
	// residentOverhead is what the hub adds to each line ("- " and a line end).
	residentOverhead = 3

	hardTagPrefix = "[硬]"
)

// Short section tags prepended to standing lines (5 bytes each).
const (
	GuardrailTag = "[界]"
	ProfileTag   = "[画]"
	PrincipleTag = "[原]"
	HardTag      = hardTagPrefix
)

// ClampResidentBytes bounds a resident_bytes setting to [MinResidentBytes, MaxResidentBytes]; 0 or less means the
// default ResidentBytes.
func ClampResidentBytes(n int) int {
	if n <= 0 {
		return ResidentBytes
	}
	return max(MinResidentBytes, min(MaxResidentBytes, n))
}

// HardContractLimitFor returns the maximum number of [硬] tagged contracts allowed for a standing room size:
// 3 at <=4 KB, scaling linearly to 10 at >=12 KB (16 KB primary spec, §6.2).
func HardContractLimitFor(total int) int {
	if total <= 4096 {
		return HardContractLimit
	}
	if total >= 12288 {
		return HardContractLimit16K
	}
	return min(HardContractLimit16K, max(HardContractLimit, HardContractLimit+(total-4096)*(HardContractLimit16K-HardContractLimit)/8192))
}

func hotSlotLimits(total int) (maxBytes, maxCount int) {
	switch {
	case total >= 12288:
		return min(int(float64(total)*HotSlotShare16K), HotSlotMaxBytes16K), HotSlotMax16K
	case total > 4096:
		return min(int(float64(total)*0.09), 700), 3
	default:
		return min(int(float64(total)*HotSlotShare), HotSlotMaxBytes), HotSlotMax
	}
}

func guardrailLimits(total int) (maxBytes, maxCount int) {
	switch {
	case total >= 12288:
		return GuardrailMaxBytes16K, GuardrailMax16K
	case total > 4096:
		return 800, 6
	default:
		return min(int(float64(total)*0.18), GuardrailMaxBytes4K), GuardrailMax4K
	}
}

// Bucket names for four-section + hot-slot standing selection.
const (
	BucketHot       = "hot"
	BucketGuardrail = "guardrail"
	BucketProfile   = "profile"
	BucketPrinciple = "principle"
	BucketContract  = "contract"
)

// Candidate is one entry that may stand: a hot-slot entry (Pinned, Fast-Path, or high-violation ledger rule),
// an anti-misread guardrail, an L1/Ledger/Portrait item, or an uncovered/cold-start L0 entry.
type Candidate struct {
	ID    string
	Text  string
	Kind  string // entry.KindRules or entry.KindUnderstanding
	Score int
	// Days (independent quotes/evidence count) and Last (newest evidence day) break ties in score.
	Days int
	Last string
	// Bucket is BucketHot, BucketGuardrail, BucketProfile, BucketPrinciple, or BucketContract
	// (inferred from Kind/Facet when empty).
	Bucket string
	// L1 marks an L1 overview pattern or curated ledger/portrait standing item (false for raw L0 entries).
	L1 bool
	// UserOwned marks a genuinely user-sovereign T0 entry (SelfReport, FromOnboarding, Pinned, or user-edited).
	UserOwned bool
	// Pinned marks a user-pinned entry (ranks first inside the hot slot).
	Pinned bool
	// Hard marks a hard contract candidate (at most HardContractLimitFor(total) receive [硬] in Band 2).
	Hard bool
	// Polarity is a contract's action direction (act/check/communicate/route).
	Polarity string
	// Facet is the source facet ("persona", "judgement", "workflow", "interaction", ...).
	Facet string
	// Dimension is a principle's cognitive dimension (decision/thinking/reaction/attention/communication).
	Dimension string
	// Group is the non-generic class GroupShare caps ("<facet>:<type>"); "" is uncapped.
	Group string

	// v0.5 semantic coverage, ledger priority, guardrail, and ExitTrace metadata (all optional).
	CoveredIDs      []string // L0/seed IDs explicitly covered by this L1 pattern or ledger rule
	ViolationCount  int      // cumulative recorded violation count
	RecentViol14d   int      // violations in the last 14 days (promotes to Band 0 when >= 2)
	SeedConfirmed   bool     // user-confirmed seed (eligible for uncovered L1 fallback)
	FromLedger      bool     // compiled from ledger-state.json (ResidentLedgerItem)
	GuardrailExempt bool     // pure anti-misread guardrail exempt from sensitive eviction
	HardReason      string   // user_confirmed | seed_hard | violation_promoted
	TraceKind       string   // ExitTraceItem.Kind hint: entry | ledger_rule | guardrail | portrait_claim
}

// polarityShareOf returns the anti-monopoly polarity cap within Band 2:
// check <= 45%, act <= 35%, communicate <= 30%, route <= 30%.
func polarityShareOf(pol string) float64 {
	switch pol {
	case "check":
		return 0.45
	case "act":
		return 0.35
	case "communicate":
		return 0.30
	case "route":
		return 0.30
	default:
		return PolarityShare
	}
}

// StandingPrefix returns the lightweight semantic tier tag prepended to standing lines:
//   - BucketGuardrail: GuardrailTag "[界]"
//   - BucketProfile: ProfileTag "[画]"
//   - BucketPrinciple: PrincipleTag "[原]"
//   - BucketContract: "" (the [硬] tags are applied deterministically inside ResidentWithin)
func StandingPrefix(bucket string, hard bool, polarity string) string {
	switch bucket {
	case BucketGuardrail:
		return GuardrailTag
	case BucketProfile:
		return ProfileTag
	case BucketPrinciple:
		return PrincipleTag
	default:
		return ""
	}
}

// StripStandingTag removes a leading section tag (current or pre-0.5 form) from a standing line.
func StripStandingTag(s string) string {
	for _, t := range []string{GuardrailTag, ProfileTag, PrincipleTag, HardTag, "[契]", "[热]", "【边界】", "【护栏】", "【画像】", "【原则】", "【硬】"} {
		if rest, ok := strings.CutPrefix(s, t); ok {
			return rest
		}
	}
	return s
}

func (c Candidate) bucket() string {
	if c.Bucket != "" {
		return c.Bucket
	}
	if c.GuardrailExempt {
		return BucketGuardrail
	}
	if c.Facet == string(entry.Persona) {
		return BucketProfile
	}
	if c.Kind == entry.KindRules {
		return BucketContract
	}
	return BucketPrinciple
}

func (c Candidate) isPrimary() bool {
	return c.L1 || c.FromLedger
}

func (c Candidate) isHighPriorityFallback() bool {
	return c.UserOwned || c.SeedConfirmed || c.FromLedger || c.ViolationCount >= 2 || c.GuardrailExempt
}

// Resident picks the standing set from cands in the default ResidentBytes room.
func Resident(cands []Candidate) []Candidate {
	return ResidentWithin(cands, ResidentBytes, ResidentMost)
}

// ResidentWithin picks the standing set from cands in total bytes, at most most entries (most <= 0 means no count cap
// beyond HotSlotMax/GuardrailMax and total bytes).
func ResidentWithin(cands []Candidate, total, most int) []Candidate {
	out, _ := residentWithinWithTrace(cands, total, most, false)
	return out
}

// ResidentWithinWithTrace is ResidentWithin returning deterministic ExitTraceItems for every candidate evaluated.
func ResidentWithinWithTrace(cands []Candidate, total, most int) ([]Candidate, []entry.ExitTraceItem) {
	return residentWithinWithTrace(cands, total, most, true)
}

func residentWithinWithTrace(cands []Candidate, total, most int, wantTrace bool) ([]Candidate, []entry.ExitTraceItem) {
	if total <= 0 {
		total = ResidentBytes
	}
	var (
		hotPool                            []Candidate
		guardPool                          []Candidate
		profPrimary, profHigh, profCold    []Candidate
		contPrimary, contHigh, contCold    []Candidate
		princPrimary, princHigh, princCold []Candidate
		allInput                           []Candidate
	)
	for _, c := range cands {
		if strings.TrimSpace(c.Text) == "" {
			continue
		}
		b := c.bucket()
		c.Bucket = b
		if wantTrace {
			allInput = append(allInput, c)
		}
		switch b {
		case BucketHot:
			hotPool = append(hotPool, c)
		case BucketGuardrail:
			guardPool = append(guardPool, c)
		case BucketProfile:
			switch {
			case c.isPrimary():
				profPrimary = append(profPrimary, c)
			case c.isHighPriorityFallback():
				profHigh = append(profHigh, c)
			default:
				profCold = append(profCold, c)
			}
		case BucketContract:
			switch {
			case c.isPrimary():
				contPrimary = append(contPrimary, c)
			case c.isHighPriorityFallback():
				contHigh = append(contHigh, c)
			default:
				contCold = append(contCold, c)
			}
		default:
			c.Bucket = BucketPrinciple
			switch {
			case c.isPrimary():
				princPrimary = append(princPrimary, c)
			case c.isHighPriorityFallback():
				princHigh = append(princHigh, c)
			default:
				princCold = append(princCold, c)
			}
		}
	}

	profHasPrimary := len(profPrimary) > 0
	contHasPrimary := len(contPrimary) > 0
	princHasPrimary := len(princPrimary) > 0

	sortHot(hotPool)
	sortGuardrails(guardPool)
	sortPrinciples(profPrimary)
	sortPrinciples(profHigh)
	sortPrinciples(profCold)
	sortContracts(contPrimary)
	sortContracts(contHigh)
	sortContracts(contCold)
	sortPrinciples(princPrimary)
	sortPrinciples(princHigh)
	sortPrinciples(princCold)

	if !profHasPrimary {
		profCold = dedupCold(append(profHigh, profCold...))
		profHigh = nil
	}
	if !contHasPrimary {
		contCold = dedupCold(append(contHigh, contCold...))
		contHigh = nil
	}
	if !princHasPrimary {
		princCold = dedupCold(append(princHigh, princCold...))
		princHigh = nil
	}

	taken := map[string]bool{}
	chosenSlot := map[string]string{}
	suppressedByHard := map[string]string{}
	var allChosen []Candidate

	alike := func(c Candidate) bool {
		for _, x := range allChosen {
			tx, tc := StripStandingTag(x.Text), StripStandingTag(c.Text)
			if norm.Jaccard(tx, tc) >= sameRule {
				return true
			}
			if !c.isPrimary() && !x.isPrimary() && x.Bucket == c.Bucket && coldAlike(x.Text, c.Text) {
				return true
			}
		}
		return false
	}
	atMost := func() bool { return most > 0 && len(allChosen) >= most }

	// Step 1: Band 0 (Hot Slot).
	hotCap, hotMax := hotSlotLimits(total)
	var hotChosen []Candidate
	hotUsed := 0
	for _, c := range hotPool {
		if len(hotChosen) >= hotMax || atMost() {
			break
		}
		if taken[c.ID] || alike(c) {
			continue
		}
		size := len(c.Text) + residentOverhead
		if hotUsed+size > hotCap || hotUsed+size > total {
			continue
		}
		hotUsed += size
		taken[c.ID] = true
		chosenSlot[c.ID] = SlotBand0Hot
		hotChosen = append(hotChosen, c)
		allChosen = append(allChosen, c)
	}

	// Step 2: Band 1A ([界] Anti-Misread Guardrail Guaranteed Floor) — packed before all other main sections so
	// guardrails can never be crowded out by principles, profile trivia, or regular contracts.
	guardCap, guardMax := guardrailLimits(total)
	var guardChosen []Candidate
	guardUsed := 0
	for _, c := range guardPool {
		if len(guardChosen) >= guardMax || atMost() {
			break
		}
		if taken[c.ID] || alike(c) {
			continue
		}
		txt := c.Text
		if !strings.HasPrefix(txt, GuardrailTag) {
			txt = GuardrailTag + StripStandingTag(txt)
		}
		size := len(txt) + residentOverhead
		if guardUsed+size > guardCap || hotUsed+guardUsed+size > total {
			continue
		}
		c.Text = txt
		guardUsed += size
		taken[c.ID] = true
		chosenSlot[c.ID] = SlotBand1Guardrail
		guardChosen = append(guardChosen, c)
		allChosen = append(allChosen, c)
	}

	rem := total - hotUsed - guardUsed
	if rem < 0 {
		rem = 0
	}

	// Compute section budgets for 4 KB compatibility vs 8/16 KB four-section layout (§6.2).
	hardLimit := HardContractLimitFor(total)
	profMaxCount := 0
	profCapMax := int(float64(rem) * ProfileShareMax)
	var profBase, princBase, contBase int
	switch {
	case total >= 12288:
		profBase = min(int(float64(rem)*0.08), ProfileMaxBytes16K)
		profCapMax = ProfileMaxBytes16K
		profMaxCount = ProfileMax16K
		remMain := max(0, rem-profBase)
		contBase = int(float64(remMain) * 0.60) // ~48% of 16 KB (~7,500 B)
		princBase = remMain - contBase          // ~30% of 16 KB (~4,800 B)
	case total > 4096:
		profBase = min(int(float64(rem)*0.15), ProfileMaxBytes16K)
		profCapMax = ProfileMaxBytes16K
		profMaxCount = ProfileMax16K
		remMain := max(0, rem-profBase)
		contBase = int(float64(remMain) * 0.55)
		princBase = remMain - contBase
	default:
		profBase = int(float64(rem) * ProfileShare)
		princBase = int(float64(rem) * PrincipleShare)
		contBase = rem - profBase - princBase
	}

	var profChosen, contChosen, princChosen []Candidate
	profUsed, contUsed, princUsed := 0, 0, 0
	princGroups := map[string]int{}
	contPols, contGroups := map[string]int{}, map[string]int{}
	hardTagged := 0

	usedTotal := func() int { return hotUsed + guardUsed + profUsed + contUsed + princUsed }

	fillProfilePool := func(pool []Candidate, budget int, checkCoverage bool) {
		for _, c := range pool {
			if atMost() || (profMaxCount > 0 && len(profChosen) >= profMaxCount) {
				return
			}
			if taken[c.ID] || alike(c) {
				continue
			}
			if checkCoverage {
				if cov, _ := coveredByStanding(c, allChosen); cov {
					continue
				}
			}
			size := len(c.Text) + residentOverhead
			if profUsed+size > budget || usedTotal()+size > total {
				continue
			}
			profUsed += size
			taken[c.ID] = true
			chosenSlot[c.ID] = SlotBand1Profile
			profChosen = append(profChosen, c)
			allChosen = append(allChosen, c)
		}
	}

	fillContractsPool := func(pool []Candidate, budget int, checkCoverage bool) {
		grpCap := int(float64(budget) * GroupShare)
		for _, c := range pool {
			if atMost() {
				return
			}
			if taken[c.ID] || alike(c) {
				continue
			}
			if checkCoverage {
				if cov, _ := coveredByStanding(c, allChosen); cov {
					continue
				}
			}
			addHardPrefix := c.Hard && hardTagged < hardLimit && !strings.HasPrefix(c.Text, hardTagPrefix)
			txt := c.Text
			if addHardPrefix {
				txt = hardTagPrefix + txt
			}
			size := len(txt) + residentOverhead
			if contUsed+size > budget || usedTotal()+size > total {
				continue
			}
			if c.Polarity != "" {
				polCap := int(float64(budget) * polarityShareOf(c.Polarity))
				if polCap > 0 && contPols[c.Polarity]+size > polCap {
					continue
				}
			}
			if c.Group != "" && grpCap > 0 && contGroups[c.Group]+size > grpCap {
				continue
			}
			c.Text = txt
			slot := SlotBand2Contract
			if addHardPrefix || strings.HasPrefix(c.Text, hardTagPrefix) {
				if addHardPrefix {
					hardTagged++
				}
				slot = SlotBand2Hard
			}
			contUsed += size
			if c.Polarity != "" {
				contPols[c.Polarity] += size
			}
			if c.Group != "" {
				contGroups[c.Group] += size
			}
			taken[c.ID] = true
			chosenSlot[c.ID] = slot
			contChosen = append(contChosen, c)
			allChosen = append(allChosen, c)
		}
	}

	var lockedHard []Candidate
	refreshLockedHard := func() {
		lockedHard = lockedHard[:0]
		for _, c := range hotChosen {
			if c.Hard || strings.HasPrefix(c.Text, hardTagPrefix) {
				lockedHard = append(lockedHard, c)
			}
		}
		for _, c := range contChosen {
			if c.Hard || strings.HasPrefix(c.Text, hardTagPrefix) {
				lockedHard = append(lockedHard, c)
			}
		}
	}

	fillPrinciplesPool := func(pool []Candidate, budget int, relaxGroup, checkCoverage bool) {
		grpCap := int(float64(budget) * GroupShare)
		for _, c := range pool {
			if atMost() {
				return
			}
			if taken[c.ID] || alike(c) {
				continue
			}
			if checkCoverage {
				if cov, _ := coveredByStanding(c, allChosen); cov {
					continue
				}
			}
			// Anti-contradiction guard (§6.1 #3): specific [硬] rules locked in Band 0 / Band 2 must never be
			// contradicted or silenced by an unconditional opposing generic principle.
			if bad, hardID := contradictsHardRule(c, lockedHard); bad {
				if _, exists := suppressedByHard[c.ID]; !exists {
					suppressedByHard[c.ID] = hardID
				}
				continue
			}
			size := len(c.Text) + residentOverhead
			if princUsed+size > budget || usedTotal()+size > total {
				continue
			}
			if !relaxGroup && c.Group != "" && grpCap > 0 && princGroups[c.Group]+size > grpCap {
				continue
			}
			princUsed += size
			if c.Group != "" {
				princGroups[c.Group] += size
			}
			taken[c.ID] = true
			chosenSlot[c.ID] = SlotBand3Principle
			princChosen = append(princChosen, c)
			allChosen = append(allChosen, c)
		}
	}

	// Step 3 (Pass A · Band 1B Profile): pack primary first, then uncovered high-priority fallback (or cold start).
	if profHasPrimary {
		fillProfilePool(profPrimary, profBase, false)
		if total <= 4096 {
			fillProfilePool(profPrimary, profCapMax, false)
		}
		fillProfilePool(profHigh, min(profCapMax, max(profBase, profUsed)), true)
	} else {
		fillProfilePool(profCold, profBase, false)
	}

	// Step 4 (Pass A · Band 2 Contracts — LOCKED BEFORE Band 3 Principles!):
	// Reserve Band 3's fair budget (capped by actual principle pool demand so unused Band 3 room flows cleanly into
	// Band 2 without breaking polarity percentages), then lock Band 2 first so [硬] rules govern Band 3.
	princDemand := sumPoolBytes(princPrimary)
	if princHasPrimary {
		princDemand += sumPoolBytes(princHigh)
	} else {
		princDemand = sumPoolBytes(princCold)
	}
	var princReserve int
	if total <= 4096 {
		maxPrinc := princBase
		if princHasPrimary {
			maxPrinc = int(float64(rem) * PrincipleShareMax)
		}
		princReserve = min(maxPrinc, princDemand)
	} else {
		princReserve = min(princBase, princDemand)
	}
	contEff := max(0, rem-profUsed-princReserve)
	if total <= 4096 && contHasPrimary {
		contFloor := int(float64(rem) * 0.28)
		if contEff < contFloor {
			contEff = min(rem-profUsed, contFloor)
		}
	}
	if contHasPrimary {
		fillContractsPool(contPrimary, contEff, false)
		fillContractsPool(contHigh, contEff, true)
	} else {
		fillContractsPool(contCold, contEff, false)
	}
	refreshLockedHard()

	// Step 5 (Pass A · Band 3 Principles — checked against locked [硬] rules):
	princEff := max(0, rem-profUsed-contUsed)
	if princHasPrimary {
		fillPrinciplesPool(princPrimary, princEff, false, false)
		fillPrinciplesPool(princHigh, princEff, false, true)
	} else {
		fillPrinciplesPool(princCold, princEff, false, false)
	}

	// Step 6 (Pass B · Spillover): distribute any unused bytes without breaking polarity caps, 16 KB profile cap,
	// or anti-contradiction guard.
	if remLeft := total - usedTotal(); remLeft > 0 {
		if contHasPrimary {
			fillContractsPool(contPrimary, contUsed+remLeft, false)
			fillContractsPool(contHigh, contUsed+remLeft, true)
		} else if !profHasPrimary && !princHasPrimary {
			fillContractsPool(contCold, contUsed+remLeft, false)
		}
		refreshLockedHard()
	}
	if remLeft := total - usedTotal(); remLeft > 0 {
		if princHasPrimary {
			eff := princUsed + remLeft
			fillPrinciplesPool(princPrimary, eff, false, false)
			fillPrinciplesPool(princHigh, eff, false, true)
			if princUsed < eff {
				fillPrinciplesPool(princPrimary, eff, true, false)
				fillPrinciplesPool(princHigh, eff, true, true)
			}
		} else if !profHasPrimary && !contHasPrimary {
			eff := princUsed + remLeft
			fillPrinciplesPool(princCold, eff, false, false)
			if princUsed < eff {
				fillPrinciplesPool(princCold, eff, true, false)
			}
		}
	}
	if remLeft := total - usedTotal(); remLeft > 0 {
		profSpillCap := profUsed + remLeft
		if total > 4096 {
			profSpillCap = min(profSpillCap, ProfileMaxBytes16K)
		}
		if profSpillCap > profUsed {
			if profHasPrimary {
				fillProfilePool(profPrimary, profSpillCap, false)
				fillProfilePool(profHigh, profSpillCap, true)
			} else if !princHasPrimary && !contHasPrimary {
				fillProfilePool(profCold, profSpillCap, false)
			}
		}
	}

	// Output order (§6.2): Band 0 (Hot) -> Band 1A ([界]) -> Band 1B ([画]) -> Band 2 ([硬]/[契]) -> Band 3 ([原]).
	out := make([]Candidate, 0, len(hotChosen)+len(guardChosen)+len(profChosen)+len(contChosen)+len(princChosen))
	out = append(out, hotChosen...)
	out = append(out, guardChosen...)
	for _, sec := range [][]Candidate{profChosen, contChosen, princChosen} {
		for _, c := range sec {
			if c.isPrimary() {
				out = append(out, c)
			}
		}
		for _, c := range sec {
			if !c.isPrimary() {
				out = append(out, c)
			}
		}
	}

	if !wantTrace {
		return out, nil
	}

	traces := make([]entry.ExitTraceItem, 0, len(allInput))
	tracedID := map[string]bool{}
	for _, c := range allInput {
		if c.ID == "" || tracedID[c.ID] {
			continue
		}
		tracedID[c.ID] = true
		kind := c.TraceKind
		if kind == "" {
			switch {
			case c.Bucket == BucketGuardrail || c.GuardrailExempt:
				kind = TraceKindGuardrail
			case c.FromLedger:
				kind = TraceKindLedgerRule
			default:
				kind = TraceKindEntry
			}
		}
		preview := tracePreview(c.Text)
		if taken[c.ID] {
			traces = append(traces, entry.ExitTraceItem{
				ID:          c.ID,
				Kind:        kind,
				Text:        preview,
				Disposition: entry.ExitDispStanding,
				Slot:        chosenSlot[c.ID],
			})
			continue
		}
		if hardID := suppressedByHard[c.ID]; hardID != "" {
			traces = append(traces, entry.ExitTraceItem{
				ID:            c.ID,
				Kind:          kind,
				Text:          preview,
				Disposition:   entry.ExitDispExcluded,
				CoveredBy:     hardID,
				ExcludeReason: entry.ExitReasonSupersededByHard,
			})
			continue
		}
		if cov, covID := coveredByStanding(c, allChosen); cov {
			traces = append(traces, entry.ExitTraceItem{
				ID:          c.ID,
				Kind:        kind,
				Text:        preview,
				Disposition: entry.ExitDispCoveredByStanding,
				CoveredBy:   covID,
			})
			continue
		}
		traces = append(traces, entry.ExitTraceItem{
			ID:            c.ID,
			Kind:          kind,
			Text:          preview,
			Disposition:   entry.ExitDispRecallOnly,
			ExcludeReason: entry.ExitReasonBudgetFull,
		})
	}
	return out, traces
}

func sumPoolBytes(pool []Candidate) int {
	sum := 0
	for _, c := range pool {
		sum += len(c.Text) + residentOverhead
	}
	return sum
}

// coveredByStanding implements the v0.5 L1 semantic coverage contract (§6.1 #1):
// c is covered by an already-chosen standing item x iff:
//  1. c.ID appears in x.CoveredIDs (or equals x.ID), OR
//  2. bigram Jaccard(core(x), core(c)) >= 0.45, OR
//  3. bigram Overlap(core(x), core(c)) >= 0.60 with at least sameCoverageShared shared bigrams
//     (or full canonical containment for very short lines).
func coveredByStanding(c Candidate, chosen []Candidate) (bool, string) {
	tc := coldCore(c.Text)
	tcStripped := StripStandingTag(strings.TrimSpace(c.Text))
	for _, x := range chosen {
		if c.ID != "" && (x.ID == c.ID || slices.Contains(x.CoveredIDs, c.ID)) {
			return true, x.ID
		}
		txStripped := StripStandingTag(strings.TrimSpace(x.Text))
		if norm.Jaccard(txStripped, tcStripped) >= sameRule {
			return true, x.ID
		}
		tx := coldCore(x.Text)
		if norm.Jaccard(tx, tc) >= sameRule {
			return true, x.ID
		}
		if norm.Shared(tx, tc) >= sameCoverageShared && norm.Overlap(tx, tc) >= sameCoverageOverlap {
			return true, x.ID
		}
		if utf8.RuneCountInString(norm.Q(tc)) >= 4 && norm.Contains(tx, tc) {
			return true, x.ID
		}
	}
	return false, ""
}

// hasConditionalPoles reports whether a principle line already states balanced two-sided conditions ("两端：" or
// "A时→X；B时→Y"), in which case it has been conditionally reconciled rather than making a blanket opposing claim.
func hasConditionalPoles(text string) bool {
	if strings.Contains(text, "两端：") || strings.Contains(text, "两端:") {
		return true
	}
	return strings.Contains(text, "→") && (strings.Contains(text, "；") || strings.Contains(text, ";"))
}

type conflictCluster struct {
	poleA *regexp.Regexp
	poleB *regexp.Regexp
}

// Generic AI-collaboration conflict clusters used by the anti-contradiction guard (§6.1 #3):
// when a one-sided generic principle hits one pole and a locked [硬] hard rule hits the opposite pole of the same
// cluster, the specific [硬] rule wins and the opposing generic principle is suppressed.
var hardConflictClusters = []conflictCluster{
	{
		// Cluster 1: Stop / defer / hand manual work back to user  VS  Proceed autonomously / do not push manual steps back.
		poleA: regexp.MustCompile(`(?i)(?:遇到?(?:卡点|阻塞|困难|问题|障碍).{0,10}(?:停下|暂停|停止|先停|先问|报告|交(?:给|由)?用户|等用户)|停下(?:来)?(?:报告|请示|询问|交(?:给|由)?用户|等(?:待)?(?:用户|批准|确认))|先停下|交(?:给|由)用户(?:处理|手工|手动|操作)|让用户(?:自己|手工|手动)|(?:\bstop\s+and\s+(?:ask|report|wait)\b|\bhand\s+back\s+to\s+(?:the\s+)?user\b|\bwait\s+for\s+approval\b))`),
		poleB: regexp.MustCompile(`(?i)(?:不要(?:把|将)?(?:手工|手动|操作|步骤)?(?:甩回|推回|丢回|交回)|不(?:把|将)(?:手工|手动|操作|步骤)?(?:甩回|推回|丢回|交回)|(?:手工|手动)(?:步骤|活|操作).{0,6}(?:不要|别|禁止|切勿|绝不).{0,4}(?:甩回|推回|丢回|交回|给用户)|(?:不要|别|禁止)停下|不停下|直接(?:自主)?推进|自主(?:推进|绕过|解决)|继续推进|(?:\bdo\s+not\s+stop\b|\bdon'?t\s+hand\s+back\b|\bproceed\s+autonomously\b))`),
	},
	{
		// Cluster 2: Brief / omit details  VS  Complete / full reply without omission.
		poleA: regexp.MustCompile(`(?i)(?:只给(?:简短|极简|一句话)?摘要|省略细节|越短越好|尽量简短|点到为止|(?:\bkeep\s+it\s+brief\b|\bomit\s+details\b))`),
		poleB: regexp.MustCompile(`(?i)(?:完整回复|不要省略|禁止省略|列出全部|逐条(?:列出|说明|给证据)|完整输出|不要截断|(?:\bcomplete\s+response\b|\bdo\s+not\s+omit\b|\bfull\s+details\b))`),
	},
	{
		// Cluster 3: Guess / answer fast from intuition  VS  Verify source / evidence first.
		poleA: regexp.MustCompile(`(?i)(?:直接(?:猜|凭经验|估算|回答即可)|不必每次(?:查|核实|验证)|先给推测|(?:\banswer\s+from\s+memory\b|\bguess\s+directly\b))`),
		poleB: regexp.MustCompile(`(?i)(?:先查证|先查原始|必须核实|先核对|不要猜测|禁止臆测|不许编造|先验证再|(?:\bverify\s+first\b|\bcheck\s+source\b|\bnever\s+guess\b))`),
	},
	{
		// Cluster 4: Agree / follow user passively  VS  Independent judgment / challenge / no flattery.
		poleA: regexp.MustCompile(`(?i)(?:顺着用户|不要反驳|照单全收|按用户说的直接附和|维持现状即可|(?:\bagree\s+with\s+(?:the\s+)?user\b|\bfollow\s+without\s+question\b))`),
		poleB: regexp.MustCompile(`(?i)(?:不要附和|禁止附和|不迎合|独立判断|直接指出问题|提出反方|不要交维持现状|(?:\bdo\s+not\s+flatter\b|\bindependent\s+judg(?:e)?ment\b|\bchallenge\s+assumptions\b))`),
	},
	{
		// Cluster 5: Use internal jargon / codes  VS  Plain language / no unexplained codes.
		poleA: regexp.MustCompile(`(?i)(?:使用内部代号|一律用代号|直接用编号简称|(?:\buse\s+internal\s+codes\b))`),
		poleB: regexp.MustCompile(`(?i)(?:大白话|不用(?:未解释的)?代号|禁止(?:使用)?代号|不要用(?:内部)?代号|(?:\bplain\s+language\b|\bno\s+unexplained\s+codes\b))`),
	},
}

var (
	prohibitiveCueRe = regexp.MustCompile(`(?i)(?:不要|别|禁止|切勿|绝不|严禁|不许|不得|避免|不能|不可|不把|不将|不再|\b(?:never|do\s+not|don'?t|avoid|forbid|prohibit|must\s+not)\b)`)
	affirmativeCueRe = regexp.MustCompile(`(?i)(?:必须|一律|始终|总是|务必|直接|优先|应该|应当|\b(?:always|must|strictly|directly)\b)`)
	negStripRe       = regexp.MustCompile(`(?i)(?:不要|禁止|切勿|绝不|严禁|不许|不得|避免|不能|不可|不把|不将|不再|必须|一律|始终|总是|务必|应该|应当|别|\b(?:never|do\s+not|don'?t|avoid|always|must|strictly)\b)`)
)

// contradictsHardRule reports whether a generic principle conflicts with any locked [硬] rule (§6.1 #3).
// Principles that already carry balanced two-sided Poles are treated as conditionally reconciled and allowed.
func contradictsHardRule(princ Candidate, hardRules []Candidate) (bool, string) {
	if len(hardRules) == 0 {
		return false, ""
	}
	pText := StripStandingTag(strings.TrimSpace(princ.Text))
	if pText == "" || hasConditionalPoles(pText) {
		return false, ""
	}
	pProhib := prohibitiveCueRe.MatchString(pText)
	pAffirm := affirmativeCueRe.MatchString(pText)
	pCore := strings.TrimSpace(negStripRe.ReplaceAllString(pText, ""))

	for _, h := range hardRules {
		hText := StripStandingTag(strings.TrimSpace(h.Text))
		if hText == "" {
			continue
		}
		// 1. Explicit opposing cluster match.
		for _, cl := range hardConflictClusters {
			pA, pB := cl.poleA.MatchString(pText), cl.poleB.MatchString(pText)
			hA, hB := cl.poleA.MatchString(hText), cl.poleB.MatchString(hText)
			if (pA && !pB && hB && !hA) || (pB && !pA && hA && !hB) {
				return true, h.ID
			}
		}
		// 2. Direct polarity flip on a closely overlapping topic (one prohibitive, the other purely affirmative).
		hProhib := prohibitiveCueRe.MatchString(hText)
		hAffirm := affirmativeCueRe.MatchString(hText)
		oppositePolarity := (hProhib && !pProhib && pAffirm) || (pProhib && !hProhib && hAffirm)
		if !oppositePolarity {
			continue
		}
		hCore := strings.TrimSpace(negStripRe.ReplaceAllString(hText, ""))
		if norm.Shared(pCore, hCore) >= 5 && norm.Overlap(pCore, hCore) >= 0.45 {
			return true, h.ID
		}
	}
	return false, ""
}

// coldAlike says whether two cold-start lines state the same rule: Jaccard misses a short sighting inside a longer
// one, so overlap (|A∩B| / min) counts, with enough shared bigrams that a short line is not a copy by chance.
func coldAlike(a, b string) bool {
	a, b = coldCore(a), coldCore(b)
	return norm.Shared(a, b) >= sameColdShared && norm.Overlap(a, b) >= sameColdRule
}

// dedupCold keeps the best line of each cluster of near-duplicate cold-start lines in a sorted pool.
func dedupCold(pool []Candidate) []Candidate {
	n := min(len(pool), coldDedupTop)
	if n < 2 {
		return pool
	}
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if coldAlike(pool[i].Text, pool[j].Text) {
				ri, rj := find(i), find(j)
				if ri != rj {
					parent[max(ri, rj)] = min(ri, rj)
				}
			}
		}
	}
	out := make([]Candidate, 0, len(pool))
	for i := 0; i < n; i++ {
		if find(i) == i {
			out = append(out, pool[i])
		}
	}
	return append(out, pool[n:]...)
}

func coldCore(s string) string {
	s = StripStandingTag(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "原则：")
	for _, lead := range []string{"用户要求助手", "用户要求", "用户希望助手", "用户希望", "助手应", "助手"} {
		if rest, ok := strings.CutPrefix(s, lead); ok {
			return rest
		}
	}
	return s
}

func hardReasonRank(reason string) int {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "user_confirmed":
		return 3
	case "seed_hard":
		return 2
	case "violation_promoted":
		return 1
	default:
		return 0
	}
}

func sortHot(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.Pinned != b.Pinned {
			return a.Pinned
		}
		// 7-day Fast-Path / transitional hot entries precede ledger recent-violation promotions (§6.2).
		aFast := !a.FromLedger
		bFast := !b.FromLedger
		if aFast != bFast {
			return aFast
		}
		if a.RecentViol14d != b.RecentViol14d {
			return a.RecentViol14d > b.RecentViol14d
		}
		if a.ViolationCount != b.ViolationCount {
			return a.ViolationCount > b.ViolationCount
		}
		if a.Last != b.Last {
			return a.Last > b.Last
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		return a.ID < b.ID
	})
}

func sortGuardrails(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		aSov := a.UserOwned || a.SeedConfirmed
		bSov := b.UserOwned || b.SeedConfirmed
		if aSov != bSov {
			return aSov
		}
		if a.FromLedger != b.FromLedger {
			return a.FromLedger
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Last != b.Last {
			return a.Last > b.Last
		}
		if a.Days != b.Days {
			return a.Days > b.Days
		}
		return a.ID < b.ID
	})
}

func sortContracts(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.Hard != b.Hard {
			return a.Hard
		}
		if a.Hard && b.Hard {
			if ra, rb := hardReasonRank(a.HardReason), hardReasonRank(b.HardReason); ra != rb {
				return ra > rb
			}
			if a.ViolationCount != b.ViolationCount {
				return a.ViolationCount > b.ViolationCount
			}
			if a.RecentViol14d != b.RecentViol14d {
				return a.RecentViol14d > b.RecentViol14d
			}
			aHardCheck := a.Polarity == "check"
			bHardCheck := b.Polarity == "check"
			if aHardCheck != bHardCheck {
				return aHardCheck
			}
		} else {
			aHighViol := a.ViolationCount >= 2
			bHighViol := b.ViolationCount >= 2
			if aHighViol != bHighViol {
				return aHighViol
			}
			if aHighViol && a.ViolationCount != b.ViolationCount {
				return a.ViolationCount > b.ViolationCount
			}
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.UserOwned != b.UserOwned {
			return a.UserOwned
		}
		if a.SeedConfirmed != b.SeedConfirmed {
			return a.SeedConfirmed
		}
		if a.Last != b.Last {
			return a.Last > b.Last
		}
		if a.Days != b.Days {
			return a.Days > b.Days
		}
		return a.ID < b.ID
	})
}

func sortPrinciples(cs []Candidate) {
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.UserOwned != b.UserOwned {
			return a.UserOwned
		}
		if a.SeedConfirmed != b.SeedConfirmed {
			return a.SeedConfirmed
		}
		if a.Last != b.Last {
			return a.Last > b.Last
		}
		if a.Days != b.Days {
			return a.Days > b.Days
		}
		return a.ID < b.ID
	})
}

// redundantExceptionSuffix reports whether suffix is an exception clause ("（例外：…）") whose core wording already
// overlaps heavily with body (Jaccard >= 0.45 or core phrase containment), so standing lines never repeat the same
// rule twice.
func redundantExceptionSuffix(body, suffix string) bool {
	inner := ""
	if s, ok := strings.CutPrefix(suffix, "（例外："); ok {
		inner = strings.TrimSpace(strings.TrimSuffix(s, "）"))
	} else if s, ok := strings.CutPrefix(suffix, "(exception:"); ok {
		inner = strings.TrimSpace(strings.TrimSuffix(s, ")"))
	}
	if inner == "" {
		return false
	}
	if strings.Contains(body, inner) {
		return true
	}
	qBody, qInner := norm.Q(body), norm.Q(inner)
	if qInner != "" && strings.Contains(qBody, qInner) {
		return true
	}
	if norm.Jaccard(body, inner) >= 0.45 || norm.Overlap(body, inner) >= 0.55 {
		return true
	}
	parts := strings.FieldsFunc(inner, func(r rune) bool {
		switch r {
		case '，', '。', '；', '、', '：', '！', '？', ',', '.', ';', ':', '!', '?':
			return true
		}
		return false
	})
	totalRunes, matchedRunes := 0, 0
	for _, part := range parts {
		p := strings.TrimSpace(part)
		n := utf8.RuneCountInString(p)
		if n == 0 {
			continue
		}
		totalRunes += n
		if n >= 6 && (strings.Contains(body, p) || (norm.Q(p) != "" && strings.Contains(qBody, norm.Q(p)))) {
			matchedRunes += n
		}
	}
	return totalRunes > 0 && matchedRunes*2 >= totalRunes
}

// trimToNaturalBoundary shortens s to at most maxBytes at a complete sentence or clause boundary without ever cutting
// mid-word or appending "…". Returns "" if not even the first complete sentence/clause fits within maxBytes.
func trimToNaturalBoundary(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	lastSentenceEnd := 0
	lastClauseEnd := 0
	for i, r := range s {
		end := i + utf8.RuneLen(r)
		if end > maxBytes {
			break
		}
		switch r {
		case '。', '！', '？', '；', '.', '!', '?', ';':
			lastSentenceEnd = end
		case '，', '、', ',':
			lastClauseEnd = i
		}
	}
	if lastSentenceEnd > 0 {
		return strings.TrimSpace(s[:lastSentenceEnd])
	}
	if lastClauseEnd > 0 {
		return strings.TrimSpace(s[:lastClauseEnd])
	}
	return ""
}

// FormatResidentLine formats a standing line as body+suffix within maxBytes, dropping redundant exception suffixes
// and never mid-word clipping with "…".
func FormatResidentLine(body, suffix string, maxBytes int) string {
	body = strings.TrimSpace(body)
	suffix = strings.TrimSpace(suffix)
	if maxBytes <= 0 {
		maxBytes = residentTextMost
	}
	if redundantExceptionSuffix(body, suffix) {
		suffix = ""
	}
	if len(body)+len(suffix) <= maxBytes {
		return body + suffix
	}
	const minBodyBytes = 30
	if suffix != "" && maxBytes-len(suffix) >= minBodyBytes {
		if trimmed := trimToNaturalBoundary(body, maxBytes-len(suffix)); len(trimmed) >= minBodyBytes {
			return trimmed + suffix
		}
	}
	if len(body) <= maxBytes {
		return body
	}
	if trimmed := trimToNaturalBoundary(body, maxBytes); trimmed != "" {
		return trimmed
	}
	return ""
}

// ResidentText is the standing line for an L0 entry (hot slot, uncovered high-priority fallback, or cold-start):
// for understanding, its principle first then the choice it shows; for a rule, what the assistant does.
func ResidentText(e *entry.Entry) string {
	line := strings.TrimSpace(recall.Head(e))
	if p := e.Principle(); p != "" && entry.KindOf(e) == entry.KindUnderstanding && e.User == nil && e.Facet != entry.Persona {
		ex := strings.TrimSpace(e.Choice)
		if s := strings.TrimSpace(e.Situation); s != "" && ex != "" {
			ex = s + "：" + ex
		}
		if ex == "" {
			ex = line
		}
		line = "原则：" + strings.TrimRight(p, "。.") + "（如 " + strings.TrimRight(ex, "。.") + "）"
	}
	return FormatResidentLine(line, recall.Exception(e), HotTextMost)
}

func isSeedConfirmedEntry(e *entry.Entry) bool {
	if e == nil || e.Origin != entry.Seed {
		return false
	}
	return entry.NormalizeSeedTrustLevel(e.TrustLevel) == entry.SeedTrustUserConfirmed
}

func isSeedHypothesisEntry(e *entry.Entry) bool {
	if e == nil || e.Origin != entry.Seed {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustHypothesis)
}

// standingForbidden enforces the v0.5 hard bans for any entry entering global standing:
// 0 ops_runbook, 0 S6 assistant_note, 0 ephemeral, 0 hypothesis seeds, 0 sensitive/restricted-space entries
// (except pure anti-misread guardrails with GuardrailExempt=true and CanExemptGuardrail).
func standingForbidden(st *store.State, e *entry.Entry) bool {
	if e == nil || !e.Live() || !Pool(st, e) {
		return true
	}
	if isSeedHypothesisEntry(e) {
		return true
	}
	if entry.IsOpsRunbookEntry(e) || entry.IsAssistantNote(e.Origin) || entry.IsEphemeral(e) {
		return true
	}
	if entry.IsGuardrailExempt(e) && entry.CanExemptGuardrail(e) {
		// Honor explicit user-authored sensitive labels, ignore auto/space labels on pure guardrails.
		for _, c := range e.Categories {
			if c.By == entry.ByUser && entry.CategoryOf(c.Name) != "" && !slices.Contains(e.CatsRemoved, entry.CategoryOf(c.Name)) {
				return true
			}
		}
		return false
	}
	cats, space, _ := Tags(st, e)
	if len(cats) > 0 {
		return true
	}
	if space != "" && !entry.IsWorkMethodFacet(e.Facet) {
		return true
	}
	// For non-work facets, also block if any live member is sensitive or space-confined.
	if st != nil && !entry.IsWorkMethodFacet(e.Facet) {
		for _, mid := range e.Members {
			if m := st.Entries[mid]; m != nil && m.Live() {
				if mc, ms, _ := Tags(st, m); len(mc) > 0 || ms != "" {
					return true
				}
			}
		}
	}
	return false
}

// CuratedCandidate converts e into an L0 standing Candidate for one of the bands (Hot, Guardrail, Profile,
// Principle, or Contract), or returns false when e is forbidden or ineligible for standing.
func CuratedCandidate(st *store.State, e *entry.Entry, tpl map[string]bool) (Candidate, bool) {
	if standingForbidden(st, e) {
		return Candidate{}, false
	}
	if e.Facet == entry.World || e.Facet == entry.People || e.Facet == entry.Tools {
		return Candidate{}, false
	}
	if e.Facet == entry.Persona && entry.IsUntrustedAgentOnly(e) {
		return Candidate{}, false
	}
	guardExempt := entry.IsGuardrailExempt(e) && entry.CanExemptGuardrail(e)
	k := entry.KindOf(e)
	if k == "" && (e.Pinned || guardExempt) {
		if k = entry.KindOfFacet(string(e.Facet)); k == "" {
			k = entry.KindUnderstanding
		}
	}
	if k == "" || !export.Usable(st, e) || (!e.Pinned && !guardExempt && entry.TemplateOnlyWith(e, tpl, st.QuoteOf)) ||
		(!e.Pinned && !guardExempt && entry.CoveredBy(e) != "" && coverLive(st, e)) {
		return Candidate{}, false
	}
	days := map[string]bool{}
	for _, ev := range e.Evidence {
		if ev.Day != "" {
			days[ev.Day] = true
		}
	}
	bucket := BucketPrinciple
	switch {
	case e.Pinned && entry.IsTrueUserOwned(e):
		bucket = BucketHot
	case guardExempt:
		bucket = BucketGuardrail
	case e.Facet == entry.Persona:
		bucket = BucketProfile
	case k == entry.KindRules:
		bucket = BucketContract
	}
	text := ResidentText(e)
	if bucket == BucketGuardrail && text != "" && !strings.HasPrefix(text, GuardrailTag) {
		text = FormatResidentLine(GuardrailTag+StripStandingTag(text), "", GuardrailTextMost)
	}
	if text == "" {
		return Candidate{}, false
	}
	dim := ""
	if e.Leverage != nil {
		dim = e.Leverage.Dimension
	}
	grp := GroupOf(st, e)
	if genericTypes[strings.ToLower(strings.TrimSpace(e.Type))] {
		grp = ""
	}
	seedConf := isSeedConfirmedEntry(e)
	hardReason := ""
	if seedConf && e.Seed != nil && e.Seed.Hard {
		hardReason = "seed_hard"
	} else if entry.IsTrueUserOwned(e) && entry.Hard(e) {
		hardReason = "user_confirmed"
	}
	traceKind := TraceKindEntry
	if guardExempt {
		traceKind = TraceKindGuardrail
	}
	return Candidate{
		ID:              e.ID,
		Text:            text,
		Kind:            k,
		Bucket:          bucket,
		Facet:           string(e.Facet),
		UserOwned:       entry.IsTrueUserOwned(e),
		Pinned:          e.Pinned,
		Hard:            entry.Hard(e),
		Score:           entry.Score(e),
		Days:            len(days),
		Last:            e.Last,
		Dimension:       dim,
		Group:           grp,
		SeedConfirmed:   seedConf,
		GuardrailExempt: guardExempt,
		HardReason:      hardReason,
		TraceKind:       traceKind,
	}, true
}

// HotSlotCandidate returns e as a Band 0 (Hot Slot) candidate when it is either genuinely user-owned Pinned or
// an active Fast-Path temporary hard contract within HotSlotTTLDays, enforcing all hard bans.
func HotSlotCandidate(st *store.State, e *entry.Entry, tpl map[string]bool, now time.Time) (Candidate, bool) {
	if e == nil {
		return Candidate{}, false
	}
	pinnedOwned := e.Pinned && entry.IsTrueUserOwned(e)
	if !pinnedOwned && !entry.IsFastHot(e, now, HotSlotTTLDays) {
		return Candidate{}, false
	}
	if standingForbidden(st, e) {
		return Candidate{}, false
	}
	if pinnedOwned {
		k := entry.KindOf(e)
		if k == "" {
			if k = entry.KindOfFacet(string(e.Facet)); k == "" {
				k = entry.KindUnderstanding
			}
		}
		return Candidate{
			ID:        e.ID,
			Text:      ResidentText(e),
			Kind:      k,
			Bucket:    BucketHot,
			Facet:     string(e.Facet),
			UserOwned: true,
			Pinned:    true,
			Score:     entry.Score(e),
			Last:      e.Last,
			TraceKind: TraceKindEntry,
		}, true
	}
	if entry.TemplateOnlyWith(e, tpl, st.QuoteOf) || (entry.CoveredBy(e) != "" && coverLive(st, e)) {
		return Candidate{}, false
	}
	return Candidate{
		ID:        e.ID,
		Text:      ResidentText(e),
		Kind:      entry.KindRules,
		Bucket:    BucketHot,
		Facet:     string(e.Facet),
		Hard:      true,
		Score:     entry.Score(e),
		Last:      entry.FastHotDay(e),
		TraceKind: TraceKindEntry,
	}, true
}

// UnabsorbedRuleHotCandidate promotes a high-certainty universal rule (UserOwned, Hard, or cross-month Abstract with
// Count >= 3) first seen strictly after the latest L1 build day (l1LatestDay, YYYY-MM-DD) into Band 0 (Hot Slot)
// within HotSlotTTLDays of now, excluding all ops_runbook, assistant_note, ephemeral, and sensitive entries.
func UnabsorbedRuleHotCandidate(st *store.State, e *entry.Entry, tpl map[string]bool, l1LatestDay string, now time.Time) (Candidate, bool) {
	if e == nil || l1LatestDay == "" || e.First == "" || e.First <= l1LatestDay {
		return Candidate{}, false
	}
	if firstTime, err := time.Parse("2006-01-02", e.First); err != nil || now.Sub(firstTime) > time.Duration(HotSlotTTLDays)*24*time.Hour {
		return Candidate{}, false
	}
	isUserOwned := entry.IsTrueUserOwned(e)
	highAbstract := e.Grain == entry.Abstract && e.Count >= 3 && e.Facet == entry.Interaction
	hard := entry.Hard(e)
	if !isUserOwned && !hard && !highAbstract {
		return Candidate{}, false
	}
	k := entry.KindOf(e)
	if k == "" {
		k = entry.KindOfFacet(string(e.Facet))
	}
	if k != entry.KindRules {
		return Candidate{}, false
	}
	if standingForbidden(st, e) {
		return Candidate{}, false
	}
	if !export.Usable(st, e) || entry.TemplateOnlyWith(e, tpl, st.QuoteOf) || (entry.CoveredBy(e) != "" && coverLive(st, e)) {
		return Candidate{}, false
	}
	return Candidate{
		ID:        e.ID,
		Text:      ResidentText(e),
		Kind:      k,
		Bucket:    BucketHot,
		Facet:     string(e.Facet),
		UserOwned: isUserOwned,
		Hard:      hard,
		Score:     entry.Score(e),
		Last:      e.Last,
		TraceKind: TraceKindEntry,
	}, true
}

// IsUserOwned delegates to entry.IsTrueUserOwned (single source of truth): only genuinely user-sovereign
// entries (SelfReport, FromOnboarding, Pinned, or non-empty User edit) qualify; S6 assistant notes never do.
func IsUserOwned(e *entry.Entry) bool {
	return entry.IsTrueUserOwned(e)
}

// coverLive: the rule that covers e is still there to stand in its place (when it went, e stands again).
func coverLive(st *store.State, e *entry.Entry) bool {
	x := st.Entries[entry.CoveredBy(e)]
	return x != nil && x.Live()
}

// GroupOf is the class an entry's line counts towards in the standing set: its facet and its type as the type table
// names it now (a renamed type under its new name); "" without a type.
func GroupOf(st *store.State, e *entry.Entry) string {
	name := strings.TrimSpace(e.Type)
	if name == "" {
		return ""
	}
	for i := 0; i < 8 && st != nil; i++ {
		j := slices.IndexFunc(st.Types[e.Facet], func(t entry.TypeDef) bool { return norm.Q(t.Name) == norm.Q(name) })
		if j < 0 || st.Types[e.Facet][j].Renamed == "" {
			break
		}
		name = st.Types[e.Facet][j].Renamed
	}
	return string(e.Facet) + ":" + norm.Q(name)
}

// Quote is a line of the user's own words behind e, for recall on demand ("原话：「…」（day）"); "" when it rests on
// no line of the user's.
func Quote(e *entry.Entry) string {
	return QuoteWith(nil, e)
}

// QuoteWith is like Quote, resolving externalized Evidence quotes via st when provided.
func QuoteWith(st *store.State, e *entry.Entry) string {
	for i := len(e.Evidence) - 1; i >= 0; i-- {
		ev := e.Evidence[i]
		if ev.Who != entry.WhoSelf || ev.Reported {
			continue
		}
		raw := st.QuoteOf(ev)
		if strings.TrimSpace(raw) == "" {
			continue
		}
		q := clip(strings.Join(strings.Fields(raw), " "), quoteMost)
		return "原话：「" + q + "」（" + ev.Day + "）"
	}
	return ""
}

// quoteMost is the longest quote a recalled line carries, in characters.
const quoteMost = 80
