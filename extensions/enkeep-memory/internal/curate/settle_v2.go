package curate

// WP-1.4 wiring bridge (master plan §6 WP-1.4, locked final plan §4.1–§4.4):
// the switchable orchestration layer between the persisted entry model and the
// zero-I/O pure settler in internal/settle (WP-1.2) plus the WP-1.1 envelope
// and WP-1.3 contract-v2 fields.
//
//   - Config.SettleV2Mode resolves off|shadow|on with ENKEEP_SETTLE_V2 env
//     precedence; unknown values normalize to off (config.go holds the field).
//   - ResolveEntrySlot is the single deterministic entry -> slot-key inference
//     shared by the daily bridge, the fast correction detector and the
//     mark-wrong tombstone writer, so the same entry always yields the same
//     slot key and value fingerprint (invariant I-5).
//   - RunSettleV2 runs once per daily pass after consolidation: off is a total
//     no-op; shadow only computes the old-vs-new StructuredReport and writes a
//     sanitized latest summary; on persists the settler's closures and current
//     statuses through c.mutateEntry (COW + cold dirty tracking) and retires
//     W0 transition seeds once the regular pipeline owns a core slot.
//
// The package never calls a model and never reads the clock except for event
// timestamps; settlement AsOf is the run's day so replay is deterministic.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Settle v2 switch values and the environment override (same convention as
// StandingProfile / ENKEEP_STANDING_PROFILE).
const (
	SettleV2Off    = "off"
	SettleV2Shadow = "shadow"
	SettleV2On     = "on"
	SettleV2Env    = "ENKEEP_SETTLE_V2"

	// SettleShadowSummaryFile is the latest sanitized old-vs-new summary in the
	// state directory. It never contains quotes or evidence text.
	SettleShadowSummaryFile = "settle-v2-shadow.json"

	// flagSettleV2W0Retired marks a W0 transition seed retired by the v2 pass.
	flagSettleV2W0Retired = "settle_v2:w0_seed_retired"

	// slotFlagPrefix is an explicit deterministic slot marker an entry may carry
	// in Flags ("slot:self|career.level" or "slot:career.level"). It is the
	// highest-priority inference layer for tests and future slot-aware ingestion.
	slotFlagPrefix = "slot:"
)

// NormalizeSettleV2 canonicalizes a switch value; empty or unknown values fall
// back to off (the locked default and the safe rollback position).
func NormalizeSettleV2(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SettleV2Shadow:
		return SettleV2Shadow
	case SettleV2On:
		return SettleV2On
	default:
		return SettleV2Off
	}
}

// SettleV2Mode resolves the effective mode: the ENKEEP_SETTLE_V2 environment
// override (offline/shadow evaluation) wins over the saved Persona setting.
func (c Config) SettleV2Mode() string {
	if env := strings.TrimSpace(os.Getenv(SettleV2Env)); env != "" {
		return NormalizeSettleV2(env)
	}
	return NormalizeSettleV2(c.SettleV2)
}

// SettleV2Active reports whether the bridge runs at all (shadow or on). In off
// the daily hook returns before touching anything and the fast path skips the
// fact-cue expansion, so non-correction traffic pays zero extra cost.
func (c Config) SettleV2Active() bool {
	m := c.SettleV2Mode()
	return m == SettleV2Shadow || m == SettleV2On
}

// SettleV2ManagesEntry reports whether the on-mode legacy frequency promotion
// must skip an entry because the v2 settler owns its state. rule/trait keep the
// old promotion channel; non-slot and untyped ordinary entries stay legacy.
func SettleV2ManagesEntry(e *entry.Entry, mode string) bool {
	if mode != SettleV2On || e == nil {
		return false
	}
	if e.Kind == entry.KindRule || e.Kind == entry.KindTrait {
		return false
	}
	res, ok := ResolveEntrySlot(e)
	if !ok {
		return false
	}
	return res.Core || e.Kind == entry.KindState || e.Kind == entry.KindEvent || e.Kind == entry.KindPlan
}

// SlotResolution is the deterministic slot projection of one entry.
type SlotResolution struct {
	// Slot is the canonical fully-qualified key, e.g. "self|career.level".
	Slot string
	// Value is the normalized slot value used for grouping and fingerprints.
	Value string
	// Core reports whether the slot is one of the locked 15 core rows.
	Core bool
	// Spec is the resolved core row, or a zero-cardinality generic multi spec
	// for off-table slots (the settler's SpecForSlot would resolve the same).
	Spec settle.SlotSpec
}

// coreSlotAlias is one deterministic text/type hint mapping a stable surface
// token to a locked core slot. The table is static contract data (like
// settle.CoreSlots): changing it only requires re-settlement, zero model calls.
// CJK tokens are matched as substrings; Latin tokens require word boundaries.
type coreSlotAlias struct {
	token string
	slot  string
	cjk   bool
}

// coreSlotAliases is deliberately high-precision: every token names one of the
// 15 locked slots. It is the fallback inference for WP-1.3 envelope entries
// and W0 transition seeds whose slot identity lives in their text/type rather
// than in structured Subject/Predicate fields.
var coreSlotAliases = []coreSlotAlias{
	{"姓名", "identity.name", true}, {"全名", "identity.name", true}, {"真实姓名", "identity.name", true},
	{"real name", "identity.name", false}, {"my name is", "identity.name", false},
	{"别名", "identity.aliases", true}, {"昵称", "identity.aliases", true}, {"曾用名", "identity.aliases", true}, {"英文名", "identity.aliases", true},
	{"alias", "identity.aliases", false}, {"nickname", "identity.aliases", false},
	{"出生年份", "bio.birth_year", true}, {"出生年", "bio.birth_year", true}, {"出生于", "bio.birth_year", true}, {"出生年月", "bio.birth_year", true},
	{"birth year", "bio.birth_year", false}, {"born in", "bio.birth_year", false},
	{"家乡", "bio.hometown", true}, {"老家", "bio.hometown", true}, {"籍贯", "bio.hometown", true}, {"故乡", "bio.hometown", true},
	{"hometown", "bio.hometown", false},
	{"最高学历", "edu.highest", true}, {"学历", "edu.highest", true}, {"学位", "edu.highest", true}, {"毕业于", "edu.highest", true},
	{"highest education", "edu.highest", false}, {"education level", "edu.highest", false},
	{"雇主", "career.employer", true}, {"就职公司", "career.employer", true}, {"所在公司", "career.employer", true}, {"任职公司", "career.employer", true},
	{"employer", "career.employer", false},
	{"职级", "career.level", true}, {"级别", "career.level", true}, {"职称", "career.level", true}, {"职业等级", "career.level", true},
	{"job level", "career.level", false}, {"career level", "career.level", false},
	{"岗位", "career.role", true}, {"职位", "career.role", true}, {"职务", "career.role", true}, {"担任", "career.role", true},
	{"job title", "career.role", false},
	{"所在团队", "career.team", true}, {"团队", "career.team", true}, {"部门", "career.team", true},
	{"team", "career.team", false}, {"department", "career.team", false},
	{"所在城市", "loc.city", true}, {"居住城市", "loc.city", true}, {"现居", "loc.city", true}, {"住在", "loc.city", true}, {"城市", "loc.city", true},
	{"live in", "loc.city", false}, {"based in", "loc.city", false},
	{"母语", "lang.primary", true}, {"主要语言", "lang.primary", true}, {"第一语言", "lang.primary", true},
	{"native language", "lang.primary", false}, {"primary language", "lang.primary", false},
	{"婚姻状态", "family.partner_status", true}, {"婚姻状况", "family.partner_status", true}, {"婚恋状态", "family.partner_status", true},
	{"已婚", "family.partner_status", true}, {"未婚", "family.partner_status", true}, {"伴侣状态", "family.partner_status", true},
	{"partner status", "family.partner_status", false}, {"marital status", "family.partner_status", false},
	{"子女", "family.dependents", true}, {"孩子", "family.dependents", true}, {"小孩", "family.dependents", true},
	{"dependents", "family.dependents", false}, {"children", "family.dependents", false},
	{"主要项目", "work.primary_project", true}, {"核心项目", "work.primary_project", true}, {"主项目", "work.primary_project", true}, {"负责的项目", "work.primary_project", true},
	{"primary project", "work.primary_project", false}, {"main project", "work.primary_project", false},
	{"主要联系渠道", "contact.primary_channel", true}, {"联系渠道", "contact.primary_channel", true}, {"常用联系方式", "contact.primary_channel", true}, {"首选联系方式", "contact.primary_channel", true},
	{"primary channel", "contact.primary_channel", false}, {"contact channel", "contact.primary_channel", false},
}

// slotNamespace maps an Entry.Subject value to the settle namespace prefix.
// Empty/self markers mean the user's own "self" core table; typed ids such as
// "person:…" / "project:…" and bare names stay their own namespace (G12).
func slotNamespace(subject string) string {
	s := strings.ToLower(strings.TrimSpace(subject))
	switch s {
	case "", "self", "me", "myself", "i", "我", "本人", "自己", "用户":
		return "self"
	default:
		return settle.CanonicalSlotKey(s)
	}
}

// slotValueOf returns the normalized slot value carried by an entry. Structured
// slot entries carry it in Target; text-only envelope/seed entries fall back to
// the full statement text so grouping and fingerprints stay deterministic and
// consistent between the bridge and the mark-wrong writer.
func slotValueOf(e *entry.Entry) string {
	if v := strings.TrimSpace(e.Target); v != "" {
		return settle.NormalizeValue(v, nil)
	}
	return settle.NormalizeValue(e.Text, nil)
}

func finalizeSlotResolution(key string, e *entry.Entry) SlotResolution {
	canon := settle.CanonicalSlotKey(key)
	// A bare core attribute name (e.g. the explicit "slot:career.team" marker)
	// denotes the user's self table; qualify it so the canonical key matches the
	// locked "self|<bare>" contract and tombstone fingerprints.
	if !strings.Contains(canon, "|") {
		if _, ok := settle.CoreSlot(canon); ok {
			canon = "self|" + canon
		}
	}
	res := SlotResolution{Slot: canon, Value: slotValueOf(e)}
	// Core-table membership is namespace-aware exactly like settle.SpecForSlot:
	// the locked 15 rows are the user's "self" table; a "person:…|career.level"
	// key must stay an isolated generic slot even though its bare attribute name
	// happens to match a core row (G12).
	ns, bare := "", canon
	if i := strings.Index(canon, "|"); i >= 0 {
		ns, bare = canon[:i], canon[i+1:]
	}
	if ns == "" || ns == "self" {
		if spec, ok := settle.CoreSlot(bare); ok {
			res.Core = true
			res.Spec = spec
			return res
		}
	}
	res.Spec = settle.SlotSpec{Slot: bare, Cardinality: settle.CardinalityMulti}
	return res
}

// coreSlotHint applies the static alias table to machine-readable entry
// signals. It only considers self-facing facets (Persona/World): the core table
// is the user's self table, and work-method facets must not be pulled into it
// by coincidental vocabulary (e.g. "编程语言").
func coreSlotHint(e *entry.Entry) (string, bool) {
	if e.Facet != entry.Persona && e.Facet != entry.World {
		return "", false
	}
	var signal strings.Builder
	signal.WriteString(" ")
	signal.WriteString(strings.ToLower(e.Type))
	signal.WriteString(" ")
	for _, c := range e.Categories {
		signal.WriteString(" ")
		signal.WriteString(strings.ToLower(c.Name))
	}
	for _, f := range e.Flags {
		if strings.HasPrefix(f, "portrait_dim:") {
			signal.WriteString(" ")
			signal.WriteString(strings.ToLower(strings.TrimPrefix(f, "portrait_dim:")))
		}
	}
	signal.WriteString(" ")
	signal.WriteString(strings.ToLower(e.Text))
	sig := signal.String()
	for _, a := range coreSlotAliases {
		token := strings.ToLower(a.token)
		if a.cjk {
			if strings.Contains(sig, token) {
				return a.slot, true
			}
			continue
		}
		if latinTokenMatch(sig, token) {
			return a.slot, true
		}
	}
	return "", false
}

// latinTokenMatch is a small word-boundary matcher for ASCII alias tokens.
func latinTokenMatch(signal, token string) bool {
	idx := 0
	for {
		i := strings.Index(signal[idx:], token)
		if i < 0 {
			return false
		}
		start := idx + i
		end := start + len(token)
		beforeOK := start == 0 || !isLatinWordChar(signal[start-1])
		afterOK := end >= len(signal) || !isLatinWordChar(signal[end])
		if beforeOK && afterOK {
			return true
		}
		idx = end
	}
}

func isLatinWordChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b == '-'
}

// ResolveEntrySlot derives the slot resolution for one entry. The boolean is
// false when the entry carries no deterministic slot identity (callers keep it
// on the legacy promotion channel).
func ResolveEntrySlot(e *entry.Entry) (SlotResolution, bool) {
	if e == nil {
		return SlotResolution{}, false
	}
	for _, f := range e.Flags {
		if strings.HasPrefix(f, slotFlagPrefix) {
			key := strings.TrimSpace(strings.TrimPrefix(f, slotFlagPrefix))
			if key != "" {
				return finalizeSlotResolution(key, e), true
			}
		}
	}
	if p := strings.TrimSpace(e.Predicate); p != "" {
		key := p
		if !strings.Contains(p, "|") {
			key = slotNamespace(e.Subject) + "|" + p
		}
		return finalizeSlotResolution(key, e), true
	}
	if bare, ok := coreSlotHint(e); ok {
		return finalizeSlotResolution("self|"+bare, e), true
	}
	return SlotResolution{}, false
}

// primaryEvidenceCoord returns the first evidence line carrying a coordinate
// (the locked "主证据坐标 Ref/Day/N" for correction events). Evidence order is
// append-stable, so mark and unmark derive the identical double-key coordinate.
func primaryEvidenceCoord(e *entry.Entry) (settle.CorrectionRef, *entry.Evidence) {
	for i := range e.Evidence {
		ev := &e.Evidence[i]
		if strings.TrimSpace(ev.Ref) != "" && strings.TrimSpace(ev.Day) != "" {
			return settle.CorrectionRef{Source: ev.Source, Ref: ev.Ref, Day: ev.Day, N: ev.N}, ev
		}
	}
	return settle.CorrectionRef{}, nil
}

// clipCorrectionQuote truncates a quote to the locked 120-rune short-quote
// limit (settle.ValidateCorrection rejects longer quotes).
func clipCorrectionQuote(q string) string {
	q = strings.TrimSpace(q)
	if utf8.RuneCountInString(q) <= settle.MaxCorrectionQuoteRunes {
		return q
	}
	runes := []rune(q)
	return string(runes[:settle.MaxCorrectionQuoteRunes])
}

// NewCorrectionEventID returns a unique append-event id with a kind prefix and
// UTC timestamp plus 8 random hex bytes.
func NewCorrectionEventID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s-%s", prefix, time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(b[:]))
}

// CorrectionEventForVerdict builds the corrections.jsonl event for a page/tool
// verdict transition on one slot-identifiable entry:
//   - ActWrong  -> CorrectionTombstone with ValueFP=Fingerprint(slot,value)
//     and the primary evidence coordinate (the I-5 double key), By=tool;
//   - ActRight  -> CorrectionUntombstone carrying the same two keys so the
//     earlier tombstone is revoked in append order.
//
// Entries without a slot or without a usable ref/day coordinate yield ok=false
// (nothing to persist; the mark itself still succeeds).
func CorrectionEventForVerdict(e *entry.Entry, mark, at string, by settle.CorrectionBy) (settle.CorrectionEvent, bool) {
	res, ok := ResolveEntrySlot(e)
	if !ok {
		return settle.CorrectionEvent{}, false
	}
	coord, row := primaryEvidenceCoord(e)
	if strings.TrimSpace(coord.Ref) == "" || strings.TrimSpace(coord.Day) == "" {
		return settle.CorrectionEvent{}, false
	}
	ev := settle.CorrectionEvent{
		ID:      NewCorrectionEventID("ct"),
		At:      at,
		Slot:    res.Slot,
		ValueFP: settle.Fingerprint(res.Slot, res.Value),
		Ref:     coord,
		By:      by,
	}
	switch mark {
	case ActWrong:
		ev.Type = settle.CorrectionTombstone
		if row != nil {
			ev.Quote = clipCorrectionQuote(row.Quote)
		}
	case ActRight:
		ev.Type = settle.CorrectionUntombstone
	default:
		return settle.CorrectionEvent{}, false
	}
	if reason := settle.ValidateCorrection(ev); reason != "" {
		return settle.CorrectionEvent{}, false
	}
	return ev, true
}

// EntryToSettleRecord is the pure entry -> settle.Record projection. The
// Evidence slice and the ValidTime block are copied so the settler's read-only
// adjudication never aliases persisted state.
func EntryToSettleRecord(e *entry.Entry, res SlotResolution) settle.Record {
	rec := settle.Record{
		ID:    e.ID,
		Slot:  res.Slot,
		Value: res.Value,
		Kind:  e.Kind,
		Qual:  e.Qual,
		Evs:   slices.Clone(e.Evidence),
	}
	if e.Vt != nil {
		vt := *e.Vt
		rec.Vt = &vt
	}
	return rec
}

// SettleV2CurrentSnapshot is the legacy-pipeline incumbent used as the Old
// side of the shadow diff. It is a deterministic proxy: the old pipeline has no
// slot projection, so the incumbent is the highest-ranked live entry resolving
// to the slot (user-owned/confirmed first, then status rank, then recency).
type SettleV2CurrentSnapshot struct {
	EntryID string `json:"entry_id"`
	Value   string `json:"value"`
	Status  string `json:"status"`
	Kind    string `json:"kind,omitempty"`
	Pinned  bool   `json:"pinned,omitempty"`
}

// SettleV2SlotReport is one slot's structured old-vs-new comparison.
type SettleV2SlotReport struct {
	Slot       string                   `json:"slot"`
	Core       bool                     `json:"core"`
	Records    int                      `json:"records"`
	OldCurrent *SettleV2CurrentSnapshot `json:"old_current,omitempty"`
	NewCurrent []settle.CurrentValue    `json:"new_current"`
	Flipped    bool                     `json:"flipped"`
	Filled     bool                     `json:"filled"`
	Disputed   []settle.DisputedValue   `json:"disputed"`
	Closed     []settle.ClosedInterval  `json:"closed"`
	Dropped    []settle.DroppedRecord   `json:"dropped"`
}

// SettleV2Totals aggregates the per-slot report.
type SettleV2Totals struct {
	Slots            int `json:"slots"`
	CoreSlots        int `json:"core_slots"`
	Records          int `json:"records"`
	Flips            int `json:"flips"`
	Filled           int `json:"filled"`
	Disputed         int `json:"disputed"`
	Closed           int `json:"closed"`
	Dropped          int `json:"dropped"`
	AppliedClosed    int `json:"applied_closed,omitempty"`
	W0Retired        int `json:"w0_retired,omitempty"`
	SkippedUserOwned int `json:"skipped_user_owned,omitempty"`
	CorrectionIssues int `json:"correction_issues,omitempty"`
}

// SettleV2Report is the structured ShadowReport for one daily pass.
type SettleV2Report struct {
	Mode   string               `json:"mode"`
	AsOf   string               `json:"as_of"`
	RanAt  string               `json:"ran_at"`
	Slots  []SettleV2SlotReport `json:"slots"`
	Totals SettleV2Totals       `json:"totals"`
}

type settleSlotGroup struct {
	slot    string
	res     SlotResolution
	entries []*entry.Entry
	recs    []settle.Record
}

// legacySlotIncumbent picks the old-pipeline incumbent for a slot group.
func legacySlotIncumbent(es []*entry.Entry) *entry.Entry {
	var best *entry.Entry
	bestRank := -1
	for _, e := range es {
		if e == nil || !e.Live() {
			continue
		}
		rank := 0
		switch e.Status {
		case entry.Stable:
			rank = 4
		case entry.Shifting:
			rank = 3
		case entry.Candidate:
			rank = 2
		case entry.Dormant:
			rank = 1
		}
		if e.Pinned {
			rank += 10
		}
		if userConfirmed(e) {
			rank += 5
		}
		if e.Origin == entry.Seed && strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustUserConfirmed) {
			rank += 5
		}
		if best == nil || rank > bestRank ||
			(rank == bestRank && (e.Last > best.Last || (e.Last == best.Last && e.ID < best.ID))) {
			best, bestRank = e, rank
		}
	}
	return best
}

// isW0TransitionSeed identifies a user-confirmed imported seed on a core slot:
// the W0 stopgap entries (master plan §3.3) that the v2 pipeline retires once
// regular extracted evidence deterministically owns the slot.
func isW0TransitionSeed(e *entry.Entry) bool {
	return e != nil && e.Origin == entry.Seed && e.Seed != nil &&
		strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustUserConfirmed) &&
		e.Kind != entry.KindRule && e.Kind != entry.KindTrait
}

// regularSupportsCurrent reports whether at least one non-seed record in the
// slot group asserts one of the adjudicated current values. This is the
// "the regular pipeline recovered the slot" gate for W0 seed retirement: a
// seed whose only support is itself stays in place (recovery failed -> retain,
// master plan §3.3), and a stale closed challenger does not count.
func regularSupportsCurrent(g *settleSlotGroup, d settle.Decision) bool {
	current := map[string]bool{}
	for _, cv := range d.Current {
		current[settle.NormalizeValue(cv.Value, nil)] = true
	}
	for _, e := range g.entries {
		if e == nil || e.Origin == entry.Seed {
			continue
		}
		res, ok := ResolveEntrySlot(e)
		if !ok {
			continue
		}
		if current[settle.NormalizeValue(res.Value, nil)] {
			return true
		}
	}
	return false
}

// RunSettleV2 runs the WP-1.4 bridge over the current hot state. It is invoked
// from RunDaily after consolidation while the store lock and run mutex are held.
// mode off returns (nil, nil) with zero side effects. shadow is strictly
// read-only on entries; on applies decisions through the COW entry API. The
// returned report is the structured ShadowReport; telemetry is merged into run.
func (c *Curator) RunSettleV2(day string, run *store.Run) (*SettleV2Report, error) {
	mode := c.Cfg.SettleV2Mode()
	if mode == SettleV2Off {
		return nil, nil
	}
	if c == nil || c.St == nil || c.St.S == nil {
		return nil, nil
	}
	// The correction log and shadow summary are durable state-dir artifacts;
	// a store without a directory (ephemeral staging) has nothing to wire.
	if strings.TrimSpace(c.St.Dir) == "" {
		return nil, nil
	}
	if strings.TrimSpace(day) == "" {
		day = c.now().Format("2006-01-02")
	}
	ranAt := c.now().UTC().Format(time.RFC3339)
	rep := &SettleV2Report{Mode: mode, AsOf: day, RanAt: ranAt, Slots: []SettleV2SlotReport{}}

	corrections, corrIssues, err := store.LoadCorrections(c.St.Dir)
	if err != nil {
		c.logf("settle_v2: load corrections.jsonl: %v", err)
		corrections, corrIssues = nil, 0
	}
	rep.Totals.CorrectionIssues = corrIssues

	// Deterministic slot groups over the hot entry map (sorted IDs).
	groups := map[string]*settleSlotGroup{}
	var slotOrder []string
	for _, id := range sortedKeys(c.St.S.Entries) {
		e := c.St.S.Entries[id]
		if e == nil {
			continue
		}
		// rule/trait keep the legacy promotion channel entirely.
		if e.Kind == entry.KindRule || e.Kind == entry.KindTrait {
			continue
		}
		res, ok := ResolveEntrySlot(e)
		if !ok {
			continue
		}
		// Population rule (WP-1.4): core-slot entries, or explicitly typed
		// state/event/plan entries; non-core untyped ordinary entries stay legacy.
		if !res.Core && e.Kind != entry.KindState && e.Kind != entry.KindEvent && e.Kind != entry.KindPlan {
			continue
		}
		g, ok := groups[res.Slot]
		if !ok {
			g = &settleSlotGroup{slot: res.Slot, res: res}
			groups[res.Slot] = g
			slotOrder = append(slotOrder, res.Slot)
		}
		g.entries = append(g.entries, e)
		g.recs = append(g.recs, EntryToSettleRecord(e, res))
	}
	sort.Strings(slotOrder)

	addCount := func(key string, n int) {
		if run != nil && run.Counts != nil && n > 0 {
			run.Counts[key] += n
		}
	}

	for _, slot := range slotOrder {
		g := groups[slot]
		rep.Totals.Slots++
		if g.res.Core {
			rep.Totals.CoreSlots++
		}
		rep.Totals.Records += len(g.recs)

		sr := SettleV2SlotReport{
			Slot:       slot,
			Core:       g.res.Core,
			Records:    len(g.recs),
			NewCurrent: []settle.CurrentValue{},
			Disputed:   []settle.DisputedValue{},
			Closed:     []settle.ClosedInterval{},
			Dropped:    []settle.DroppedRecord{},
		}
		if old := legacySlotIncumbent(g.entries); old != nil {
			ores, _ := ResolveEntrySlot(old)
			sr.OldCurrent = &SettleV2CurrentSnapshot{
				EntryID: old.ID, Value: ores.Value, Status: string(old.Status),
				Kind: string(old.Kind), Pinned: old.Pinned,
			}
		}

		d := settle.Settle(settle.Input{
			Slot:        slot,
			Spec:        g.res.Spec,
			Records:     g.recs,
			Corrections: corrections,
			AsOf:        day,
		})
		sr.NewCurrent = d.Current
		sr.Disputed = d.Disputed
		sr.Closed = d.Closed
		sr.Dropped = d.Dropped

		// Old-vs-new flip/fill marker. Single-cardinality slots have exactly one
		// current; multi slots compare the sorted value sets.
		if len(d.Current) > 0 {
			if g.res.Spec.IsSingle() {
				newValue := d.Current[0].Value
				switch {
				case sr.OldCurrent == nil:
					sr.Filled = true
					rep.Totals.Filled++
				case settle.NormalizeValue(sr.OldCurrent.Value, nil) != settle.NormalizeValue(newValue, nil):
					sr.Flipped = true
					rep.Totals.Flips++
				}
			} else if sr.OldCurrent != nil {
				oldSet := map[string]bool{settle.NormalizeValue(sr.OldCurrent.Value, nil): true}
				for _, cv := range d.Current {
					if !oldSet[settle.NormalizeValue(cv.Value, nil)] {
						sr.Flipped = true
						rep.Totals.Flips++
						break
					}
				}
			} else {
				sr.Filled = true
				rep.Totals.Filled++
			}
		}

		rep.Totals.Disputed += len(d.Disputed)
		rep.Totals.Closed += len(d.Closed)
		rep.Totals.Dropped += len(d.Dropped)
		for _, dr := range d.Dropped {
			addCount("settle_v2_dropped_"+string(dr.Reason), 1)
		}

		if mode == SettleV2On {
			c.applySettleDecision(g, d, day, run, rep)
		}
		rep.Slots = append(rep.Slots, sr)
	}

	if run != nil && run.Counts != nil {
		run.Counts["settle_v2_mode_"+mode] = 1
		run.Counts["settle_v2_slots"] = rep.Totals.Slots
		run.Counts["settle_v2_core_slots"] = rep.Totals.CoreSlots
		run.Counts["settle_v2_records"] = rep.Totals.Records
		run.Counts["settle_v2_flips"] = rep.Totals.Flips
		run.Counts["settle_v2_filled"] = rep.Totals.Filled
		run.Counts["settle_v2_disputed"] = rep.Totals.Disputed
		run.Counts["settle_v2_closed"] = rep.Totals.Closed
		run.Counts["settle_v2_dropped"] = rep.Totals.Dropped
		if rep.Totals.AppliedClosed > 0 {
			run.Counts["settle_v2_applied_closed"] = rep.Totals.AppliedClosed
		}
		if rep.Totals.W0Retired > 0 {
			run.Counts["settle_v2_w0_seed_retired"] = rep.Totals.W0Retired
		}
		if rep.Totals.SkippedUserOwned > 0 {
			run.Counts["settle_v2_closure_skipped_user_owned"] = rep.Totals.SkippedUserOwned
		}
		if corrIssues > 0 {
			run.Counts["settle_v2_correction_issues"] = corrIssues
		}
	}

	if err := WriteSettleShadowSummary(c.St.Dir, rep); err != nil {
		c.logf("settle_v2: write %s: %v", SettleShadowSummaryFile, err)
	}
	return rep, nil
}

// applySettleDecision persists one slot's adjudication in on mode. Every write
// goes through c.mutateEntry (COW snapshot isolation + cold dirty tracking) and
// is recorded as a v2 event for replay consistency.
func (c *Curator) applySettleDecision(g *settleSlotGroup, d settle.Decision, day string, run *store.Run, rep *SettleV2Report) {
	runID := "settle-v2-" + day

	// 1. Closures implied by the fold and by active tombstones (I-4: intervals
	//    end; records are never deleted).
	for _, ci := range d.Closed {
		if c.applySettleClosure(ci, runID, "", run) {
			rep.Totals.AppliedClosed++
		}
	}

	// 2. Current winners map to status. Promote every input record asserting
	//    the same winning value (a value group can merge several entries, e.g.
	//    the W0 seed and the regular line that now corroborates it). A C3-only
	//    unconfirmed candidate stays Candidate (it must not reach the self card).
	for _, cv := range d.Current {
		target := entry.Stable
		if !cv.Confirmed {
			target = entry.Candidate
		}
		for _, rec := range g.recs {
			if settle.NormalizeValue(rec.Value, nil) != settle.NormalizeValue(cv.Value, nil) {
				continue
			}
			e := c.St.S.Entries[rec.ID]
			if e == nil || e.Status == target {
				continue
			}
			c.setStatusWithPatch(e, target, "settle_v2 adjudicated current", runID, nil)
			addRunCount(run, "settle_v2_status_"+string(target))
		}
	}

	// 3. W0 transition seed retirement: once the slot has a deterministic
	//    current that regular (non-seed) evidence also asserts, the
	//    user-confirmed W0 seed's transition job is done; close its interval at
	//    the as-of day and keep the record (I-4). If regular evidence never
	//    corroborates the adjudicated value, the seed stays (recovery failed).
	if len(d.Current) > 0 && regularSupportsCurrent(g, d) {
		for _, e := range g.entries {
			if !isW0TransitionSeed(e) {
				continue
			}
			ci := settle.ClosedInterval{ID: e.ID, ValidTo: day}
			if c.applySettleClosure(ci, runID, flagSettleV2W0Retired, run) {
				rep.Totals.W0Retired++
				addRunCount(run, "settle_v2_w0_seed_retired")
			}
		}
	}
}

func addRunCount(run *store.Run, key string) {
	if run != nil && run.Counts != nil {
		run.Counts[key]++
	}
}

// applySettleClosure ends one entry's interval via the legacy ValidTo field
// (which Entry.Live() and every exit already honor) plus Status=retired and a
// v2 EvInvalid patch. User-pinned or user-edited entries are never auto-closed
// by the curator (same guard as Curator.Invalidate); such skips are counted.
func (c *Curator) applySettleClosure(ci settle.ClosedInterval, runID, addFlag string, run *store.Run) bool {
	e := c.St.S.Entries[ci.ID]
	if e == nil {
		return false
	}
	if e.Pinned || e.User != nil {
		addRunCount(run, "settle_v2_closure_skipped_user_owned")
		return false
	}
	validTo := strings.TrimSpace(ci.ValidTo)
	if validTo == "" {
		validTo = c.now().Format("2006-01-02")
	}
	if e.ValidTo == validTo && e.Status == entry.Retired {
		return false
	}
	e = c.mutateEntry(ci.ID)
	if e == nil {
		return false
	}
	now := c.stamp()
	patch := &entry.EventPatch{
		ValidTo:  entry.StrPtr(validTo),
		Status:   entry.StatusPtr(entry.Retired),
		StatusAt: entry.StrPtr(now),
	}
	if addFlag != "" && !slices.Contains(e.Flags, addFlag) {
		e.Flags = append(e.Flags, addFlag)
		patch.FlagsAdd = []string{addFlag}
	}
	e.ValidTo = validTo
	e.Status = entry.Retired
	e.StatusAt = now
	e.Updated = now
	c.commitPatchAt(entry.EvInvalid, e, "", "settle_v2 closure", runID, now, patch)
	return true
}

// --- sanitized on-disk shadow summary -------------------------------------

type shadowSummaryValue struct {
	Value     string `json:"value"` // truncated display only
	ValueFP   string `json:"value_fp"`
	Channel   string `json:"channel,omitempty"`
	RecordID  string `json:"record_id,omitempty"`
	Confirmed bool   `json:"confirmed"`
}

type shadowSummaryDispute struct {
	Value     string   `json:"value"`
	ValueFP   string   `json:"value_fp"`
	Reason    string   `json:"reason"`
	Channel   string   `json:"channel"`
	RecordIDs []string `json:"record_ids"`
}

type shadowSummarySlot struct {
	Slot            string                 `json:"slot"`
	Core            bool                   `json:"core"`
	Records         int                    `json:"records"`
	Flipped         bool                   `json:"flipped"`
	Filled          bool                   `json:"filled"`
	OldValue        string                 `json:"old_value,omitempty"`
	OldValueFP      string                 `json:"old_value_fp,omitempty"`
	NewValues       []shadowSummaryValue   `json:"new_values"`
	Disputed        []shadowSummaryDispute `json:"disputed"`
	ClosedIDs       []string               `json:"closed_ids"`
	DroppedByReason map[string]int         `json:"dropped_by_reason"`
}

type shadowSummaryFile struct {
	Schema string              `json:"schema"`
	Mode   string              `json:"mode"`
	AsOf   string              `json:"as_of"`
	RanAt  string              `json:"ran_at"`
	Totals SettleV2Totals      `json:"totals"`
	Slots  []shadowSummarySlot `json:"slots"`
}

// shadowValueLimit runes for the truncated display value in the on-disk summary.
const shadowValueLimit = 48

func shadowDisplayValue(v string) string {
	v = strings.TrimSpace(v)
	if utf8.RuneCountInString(v) <= shadowValueLimit {
		return v
	}
	return string([]rune(v)[:shadowValueLimit]) + "…"
}

// WriteSettleShadowSummary writes the latest sanitized comparison to
// <dir>/settle-v2-shadow.json (0600, atomic rename). It deliberately omits
// quotes, evidence text and source coordinates: the structured in-memory report
// and corrections.jsonl carry those for the manual gate-1 review, while this
// file is the privacy-safe artifact for per-slot human triage.
func WriteSettleShadowSummary(dir string, rep *SettleV2Report) error {
	if rep == nil || dir == "" {
		return nil
	}
	out := shadowSummaryFile{
		Schema: "enkeep-settle-v2-shadow/1", Mode: rep.Mode, AsOf: rep.AsOf, RanAt: rep.RanAt,
		Totals: rep.Totals, Slots: []shadowSummarySlot{},
	}
	for _, sr := range rep.Slots {
		ss := shadowSummarySlot{
			Slot: sr.Slot, Core: sr.Core, Records: sr.Records, Flipped: sr.Flipped, Filled: sr.Filled,
			NewValues:       []shadowSummaryValue{},
			Disputed:        []shadowSummaryDispute{},
			ClosedIDs:       []string{},
			DroppedByReason: map[string]int{},
		}
		if sr.OldCurrent != nil {
			ss.OldValue = shadowDisplayValue(sr.OldCurrent.Value)
			ss.OldValueFP = settle.Fingerprint(sr.Slot, sr.OldCurrent.Value)
		}
		for _, cv := range sr.NewCurrent {
			ss.NewValues = append(ss.NewValues, shadowSummaryValue{
				Value: shadowDisplayValue(cv.Value), ValueFP: settle.Fingerprint(sr.Slot, cv.Value),
				Channel: string(cv.Channel), RecordID: cv.RecordID, Confirmed: cv.Confirmed,
			})
		}
		for _, dp := range sr.Disputed {
			ss.Disputed = append(ss.Disputed, shadowSummaryDispute{
				Value: shadowDisplayValue(dp.Value), ValueFP: settle.Fingerprint(sr.Slot, dp.Value),
				Reason: dp.Reason, Channel: string(dp.Channel), RecordIDs: slices.Clone(dp.RecordIDs),
			})
		}
		for _, cl := range sr.Closed {
			ss.ClosedIDs = append(ss.ClosedIDs, cl.ID)
		}
		for _, dr := range sr.Dropped {
			ss.DroppedByReason[string(dr.Reason)]++
		}
		out.Slots = append(out.Slots, ss)
	}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal shadow summary: %w", err)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return err
	}
	final := filepath.Join(abs, SettleShadowSummaryFile)
	tmp := final + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("write shadow summary tmp: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename shadow summary: %w", err)
	}
	return nil
}

// --- fast-path fact correction detection -----------------------------------

// FastFactCorrectionEvents compares the pre-fast effective state (base) with
// the entries the isolated fast digest produced (staged) and emits one
// CorrectionCorrect event per core slot whose value a self-bound fast output
// conflicts with. The event tombstones the old value fingerprint and carries
// the new value as a C1-grade replay claim; the nightly settle replays the log
// and applies the fuse. Only core slots are considered here (the requirement's
// "现有核心槽当前值冲突"); non-core fact flow stays on the existing path.
func FastFactCorrectionEvents(base, staged *store.State, nowRFC string) []settle.CorrectionEvent {
	if base == nil || staged == nil {
		return []settle.CorrectionEvent{}
	}
	baseIncumbent := map[string]*entry.Entry{}
	for _, id := range sortedKeys(base.Entries) {
		e := base.Entries[id]
		if e == nil {
			continue
		}
		res, ok := ResolveEntrySlot(e)
		if !ok || !res.Core {
			continue
		}
		if cur := legacySlotIncumbent([]*entry.Entry{e}); cur != nil {
			// Merge per slot with the same ranking used by the daily report.
			if existing, ok := baseIncumbent[res.Slot]; !ok {
				baseIncumbent[res.Slot] = e
			} else if best := legacySlotIncumbent([]*entry.Entry{existing, e}); best != nil {
				baseIncumbent[res.Slot] = best
			}
		}
	}

	type pending struct {
		ev  settle.CorrectionEvent
		key string
	}
	var out []pending
	seenSlot := map[string]bool{}
	for _, id := range sortedKeys(staged.Entries) {
		e := staged.Entries[id]
		if e == nil {
			continue
		}
		res, ok := ResolveEntrySlot(e)
		if !ok || !res.Core || seenSlot[res.Slot] {
			continue
		}
		old := baseIncumbent[res.Slot]
		if old == nil {
			continue // empty core slot: the nightly fill path owns it
		}
		oldRes, _ := ResolveEntrySlot(old)
		if settle.NormalizeValue(oldRes.Value, nil) == settle.NormalizeValue(res.Value, nil) {
			continue // same value: no correction
		}
		var selfRow *entry.Evidence
		for i := range e.Evidence {
			ev := &e.Evidence[i]
			if ev.Who != entry.WhoSelf {
				continue
			}
			if selfRow == nil {
				selfRow = ev
			}
			if ev.Chg || entry.ChannelOf(*ev, entry.UnitMeta{}) == entry.ChannelCorrect {
				selfRow = ev
				break
			}
		}
		if selfRow == nil || strings.TrimSpace(selfRow.Ref) == "" || strings.TrimSpace(selfRow.Day) == "" {
			continue
		}
		ev := settle.CorrectionEvent{
			ID:       NewCorrectionEventID("fc"),
			At:       nowRFC,
			Type:     settle.CorrectionCorrect,
			Slot:     res.Slot,
			ValueFP:  settle.Fingerprint(res.Slot, oldRes.Value),
			NewValue: res.Value,
			Quote:    clipCorrectionQuote(selfRow.Quote),
			Ref: settle.CorrectionRef{
				Source: selfRow.Source, Ref: selfRow.Ref, Day: selfRow.Day, N: selfRow.N,
			},
			By: settle.CorrectionByUser,
		}
		if reason := settle.ValidateCorrection(ev); reason != "" {
			continue
		}
		seenSlot[res.Slot] = true
		out = append(out, pending{ev: ev, key: res.Slot})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	events := make([]settle.CorrectionEvent, 0, len(out))
	for _, p := range out {
		events = append(events, p.ev)
	}
	return events
}
