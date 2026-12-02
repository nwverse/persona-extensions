// Package portrait builds, synthesizes, persists, and exports the user's 10-dimension "Who I Am" self-portrait
// (v0.5 §4, portrait.json).
//
// Architectural invariants:
//   - Strictly separates 10 canonical dimensions into three groups:
//     1. Pinned anti-misread guardrails (guardrails, Clock A, GuardrailExempt=true, zero sensitive categories);
//     2. Five general portrait dimensions (identity_stage, values_beliefs, thinking_decision,
//     communication_cognition, non_work_interests; zero sensitive categories);
//     3. Four controlled private dimensions (emotion_stress, relationships_family, health_lifestyle, finance_legal;
//     exact sensitive categories preserved; NEVER enter BioOverview, general synthesis prompts, or standing exits).
//   - BioOverview (3–5 sentences) describes 100% "who the user is" and never mixes in AI collaboration rules,
//     ops runbooks, tool commands, or private sensitive facts.
//   - Single high-confidence direct self-statements (AuthDirectSelfStatement) enter status="proposed" for
//     one-click user confirmation rather than being dropped by one-off filters or flooding confirmed traits.
//   - Model-generated text is checked with norm.HasScriptContamination; contaminated outputs trigger a retry
//     and deterministically fall back if contamination persists.
//   - Persisted independently in portrait.json beside state.json using atomic writes; missing files initialize smoothly.
package portrait

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
)

const (
	// FileName is the persisted file name inside the extension's data directory.
	FileName = "portrait.json"
	// CurrentVersion is the schema version of portrait.json.
	CurrentVersion = 1

	// Synthesis modes.
	ModeDeterministic = "deterministic"
	ModeModel         = "model"

	// Dimension groups.
	GroupGuardrails = "guardrails"
	GroupGeneral    = "general"
	GroupSensitive  = "sensitive"

	// PortraitClaim.SourceKind values.
	SourceSelfStatement  = "self_statement"
	SourceSeedConfirmed  = "seed_confirmed"
	SourceSeedHypothesis = "seed_hypothesis"
	SourceMultiScene     = "multi_scene"
	SourceUserEdited     = "user_edited"
	SourceLedgerSynced   = "ledger_synced"

	// PortraitClaim.Confidence values.
	ConfidenceHigh   = "high"
	ConfidenceMedium = "medium"

	// Limits per dimension.
	MaxClaimsPerDim   = 16
	MaxQuotesPerClaim = 3
)

// GeneralDims lists the five general (non-sensitive, non-guardrail) portrait dimensions in canonical display order.
var GeneralDims = []string{
	entry.PortraitDimIdentityStage,
	entry.PortraitDimValuesBeliefs,
	entry.PortraitDimThinkingDecision,
	entry.PortraitDimCommunicationCognition,
	entry.PortraitDimNonWorkInterests,
}

// SensitiveDims lists the four controlled private portrait dimensions in canonical display order.
var SensitiveDims = []string{
	entry.PortraitDimEmotionStress,
	entry.PortraitDimRelationshipsFamily,
	entry.PortraitDimHealthLifestyle,
	entry.PortraitDimFinanceLegal,
}

// DimSpec describes metadata for one of the 10 canonical portrait dimensions.
type DimSpec struct {
	Key        string
	Group      string // GroupGuardrails | GroupGeneral | GroupSensitive
	TitleZH    string
	TitleEN    string
	Sensitive  bool
	Categories []string // default sensitive categories for private dimensions
	Clock      entry.ClockKind
}

// Dimensions lists metadata for all 10 canonical portrait dimensions in display order.
var Dimensions = []DimSpec{
	{
		Key:     entry.PortraitDimGuardrails,
		Group:   GroupGuardrails,
		TitleZH: "防误读边界",
		TitleEN: "Anti-misread guardrails",
		Clock:   entry.ClockGuardrail,
	},
	{
		Key:     entry.PortraitDimIdentityStage,
		Group:   GroupGeneral,
		TitleZH: "身份与转型处境",
		TitleEN: "Identity & stage",
		Clock:   entry.ClockDeclaration,
	},
	{
		Key:     entry.PortraitDimValuesBeliefs,
		Group:   GroupGeneral,
		TitleZH: "价值观与信念",
		TitleEN: "Values & beliefs",
		Clock:   entry.ClockDeclaration,
	},
	{
		Key:     entry.PortraitDimThinkingDecision,
		Group:   GroupGeneral,
		TitleZH: "思维与决策风格",
		TitleEN: "Thinking & decision style",
		Clock:   entry.ClockDeclaration,
	},
	{
		Key:     entry.PortraitDimCommunicationCognition,
		Group:   GroupGeneral,
		TitleZH: "沟通与认知模式",
		TitleEN: "Communication & cognition",
		Clock:   entry.ClockGuardrail,
	},
	{
		Key:     entry.PortraitDimNonWorkInterests,
		Group:   GroupGeneral,
		TitleZH: "非工作特质与兴趣",
		TitleEN: "Non-work traits & interests",
		Clock:   entry.ClockDeclaration,
	},
	{
		Key:        entry.PortraitDimEmotionStress,
		Group:      GroupSensitive,
		TitleZH:    "情绪与压力模式",
		TitleEN:    "Emotion & stress patterns",
		Sensitive:  true,
		Categories: []string{entry.CatEmotion},
		Clock:      entry.ClockDeclaration,
	},
	{
		Key:        entry.PortraitDimRelationshipsFamily,
		Group:      GroupSensitive,
		TitleZH:    "关系与家庭",
		TitleEN:    "Relationships & family",
		Sensitive:  true,
		Categories: []string{entry.CatRelationships},
		Clock:      entry.ClockDeclaration,
	},
	{
		Key:        entry.PortraitDimHealthLifestyle,
		Group:      GroupSensitive,
		TitleZH:    "健康与作息",
		TitleEN:    "Health & lifestyle",
		Sensitive:  true,
		Categories: []string{entry.CatHealth},
		Clock:      entry.ClockDeclaration,
	},
	{
		Key:        entry.PortraitDimFinanceLegal,
		Group:      GroupSensitive,
		TitleZH:    "财务与身份事务",
		TitleEN:    "Finance & legal identity",
		Sensitive:  true,
		Categories: []string{entry.CatFinance, entry.CatLegalID},
		Clock:      entry.ClockDeclaration,
	},
}

// DimSpecOf returns the DimSpec for a canonical portrait dimension key.
func DimSpecOf(dim string) (DimSpec, bool) {
	k := strings.ToLower(strings.TrimSpace(dim))
	for _, d := range Dimensions {
		if d.Key == k {
			return d, true
		}
	}
	return DimSpec{}, false
}

// ValidDimension reports whether dim is one of the 10 canonical portrait dimensions.
func ValidDimension(dim string) bool {
	_, ok := DimSpecOf(dim)
	return ok
}

// IsGeneralDim reports whether dim is one of the five general portrait dimensions (excluding guardrails and sensitive dims).
func IsGeneralDim(dim string) bool {
	return slices.Contains(GeneralDims, strings.ToLower(strings.TrimSpace(dim)))
}

// PortraitQuote anchors a portrait claim to an original quote for one-click provenance inspection.
type PortraitQuote struct {
	Text   string `json:"text"`
	Ref    string `json:"ref,omitempty"`
	Day    string `json:"day,omitempty"`
	Source string `json:"source,omitempty"`
}

// PortraitClaim is one structured claim inside one of the 10 portrait dimensions (v0.5 §4.2).
type PortraitClaim struct {
	ID              string          `json:"id"`
	Dimension       string          `json:"dimension"`
	Text            string          `json:"text"`
	Status          string          `json:"status"` // confirmed | proposed | rejected
	SourceKind      string          `json:"source_kind"`
	Confidence      string          `json:"confidence"` // high | medium
	GuardrailExempt bool            `json:"guardrail_exempt,omitempty"`
	Categories      []string        `json:"categories,omitempty"`
	OriginSpace     string          `json:"origin_space,omitempty"`
	EvidenceIDs     []string        `json:"evidence_ids,omitempty"`
	Subjects        []string        `json:"subjects,omitempty"`
	Quotes          []PortraitQuote `json:"quotes,omitempty"`
	UserEdit        *entry.UserEdit `json:"user_edit,omitempty"`
	UpdatedAt       string          `json:"updated_at"`
}

// Shown returns the user's edited wording when set, otherwise Text.
func (c PortraitClaim) Shown() string {
	if c.UserEdit != nil && strings.TrimSpace(c.UserEdit.Text) != "" {
		return strings.TrimSpace(c.UserEdit.Text)
	}
	return strings.TrimSpace(c.Text)
}

// DimensionSection groups a dimension's optional synthesized summary and claims.
type DimensionSection struct {
	Dimension string          `json:"dimension"`
	Group     string          `json:"group"` // guardrails | general | sensitive
	Summary   string          `json:"summary,omitempty"`
	Claims    []PortraitClaim `json:"claims,omitempty"`
}

// Portrait is the persisted 10-dimension user self-portrait (portrait.json).
type Portrait struct {
	Version            int                `json:"version"`
	GeneratedAt        string             `json:"generated_at"`
	Day                string             `json:"day,omitempty"`
	DataThrough        string             `json:"data_through,omitempty"`
	Lang               string             `json:"lang,omitempty"`
	Mode               string             `json:"mode"`
	BasisHash          string             `json:"basis_hash"`
	BioOverview        string             `json:"bio_overview,omitempty"`
	Sections           []DimensionSection `json:"sections"`
	ConfirmedCount     int                `json:"confirmed_count"`
	GuardrailCount     int                `json:"guardrail_count"`
	ProposedCount      int                `json:"proposed_count"`
	SensitiveCount     int                `json:"sensitive_count"`
	ScriptContaminated int                `json:"script_contaminated,omitempty"`

	// v0.6 shared lineage rejection tombstones (omitempty; ignored by 0.5.4 readers).
	RejectedLineages []entry.LineageTombstone `json:"rejected_lineages,omitempty"`
}

// New initializes an empty 10-dimension Portrait with all canonical sections in fixed order.
func New(lang string) *Portrait {
	p := &Portrait{
		Version:  CurrentVersion,
		Lang:     lang,
		Mode:     ModeDeterministic,
		Sections: make([]DimensionSection, 0, len(Dimensions)),
	}
	for _, d := range Dimensions {
		p.Sections = append(p.Sections, DimensionSection{
			Dimension: d.Key,
			Group:     d.Group,
		})
	}
	return p
}

// Normalize ensures p has all 10 canonical sections in order, enforces dimension/sensitivity invariants,
// and recomputes summary counts.
func (p *Portrait) Normalize() {
	if p == nil {
		return
	}
	if p.Version == 0 {
		p.Version = CurrentVersion
	}
	if p.Mode == "" {
		p.Mode = ModeDeterministic
	}
	byDim := map[string]DimensionSection{}
	for _, sec := range p.Sections {
		if spec, ok := DimSpecOf(sec.Dimension); ok {
			sec.Dimension = spec.Key
			sec.Group = spec.Group
			for i := range sec.Claims {
				enforceClaimInvariants(&sec.Claims[i], spec)
			}
			byDim[spec.Key] = sec
		}
	}
	ordered := make([]DimensionSection, 0, len(Dimensions))
	for _, d := range Dimensions {
		if sec, ok := byDim[d.Key]; ok {
			ordered = append(ordered, sec)
		} else {
			ordered = append(ordered, DimensionSection{Dimension: d.Key, Group: d.Group})
		}
	}
	p.Sections = ordered
	p.recount()
}

func enforceClaimInvariants(c *PortraitClaim, spec DimSpec) {
	c.Dimension = spec.Key
	switch spec.Group {
	case GroupGuardrails:
		// Pure anti-misread guardrails are exempt from sensitive eviction and carry no sensitive categories.
		c.GuardrailExempt = true
		c.Categories = nil
		c.OriginSpace = ""
	case GroupGeneral:
		c.GuardrailExempt = false
		c.Categories = nil
	case GroupSensitive:
		c.GuardrailExempt = false
		c.Categories = normalizeSensitiveCategories(spec.Key, c.Categories)
	}
}

func normalizeSensitiveCategories(dim string, cats []string) []string {
	var out []string
	for _, raw := range cats {
		if cn := entry.CategoryOf(raw); cn != "" && !slices.Contains(out, cn) {
			out = append(out, cn)
		}
	}
	switch dim {
	case entry.PortraitDimEmotionStress:
		if !slices.Contains(out, entry.CatEmotion) {
			out = append([]string{entry.CatEmotion}, out...)
		}
	case entry.PortraitDimRelationshipsFamily:
		if !slices.Contains(out, entry.CatRelationships) {
			out = append([]string{entry.CatRelationships}, out...)
		}
	case entry.PortraitDimHealthLifestyle:
		if !slices.Contains(out, entry.CatHealth) {
			out = append([]string{entry.CatHealth}, out...)
		}
	case entry.PortraitDimFinanceLegal:
		if !slices.Contains(out, entry.CatFinance) && !slices.Contains(out, entry.CatLegalID) {
			out = append([]string{entry.CatFinance}, out...)
		}
	}
	slices.Sort(out)
	return out
}

func (p *Portrait) recount() {
	p.ConfirmedCount = 0
	p.GuardrailCount = 0
	p.ProposedCount = 0
	p.SensitiveCount = 0
	for _, sec := range p.Sections {
		for _, cl := range sec.Claims {
			if cl.Status == entry.PortraitStatusRejected {
				continue
			}
			if cl.Status == entry.PortraitStatusProposed {
				p.ProposedCount++
			}
			if cl.Status == entry.PortraitStatusConfirmed {
				p.ConfirmedCount++
				if sec.Dimension == entry.PortraitDimGuardrails {
					p.GuardrailCount++
				}
			}
			if sec.Group == GroupSensitive {
				p.SensitiveCount++
			}
		}
	}
}

// Section returns the DimensionSection for dim, if present.
func (p *Portrait) Section(dim string) (*DimensionSection, bool) {
	if p == nil {
		return nil, false
	}
	k := strings.ToLower(strings.TrimSpace(dim))
	for i := range p.Sections {
		if p.Sections[i].Dimension == k {
			return &p.Sections[i], true
		}
	}
	return nil, false
}

// AllClaims returns a flat slice of all claims across all 10 sections in canonical display order.
func (p *Portrait) AllClaims() []PortraitClaim {
	if p == nil {
		return nil
	}
	var out []PortraitClaim
	for _, sec := range p.Sections {
		out = append(out, sec.Claims...)
	}
	return out
}

// ClaimID deterministically hashes dimension + normalized text to a stable pt-<10 hex> ID.
func ClaimID(dim, text string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(dim)) + "|" + norm.Q(text)))
	return "pt-" + hex.EncodeToString(h[:5])
}

// ConfirmClaim transitions a claim to confirmed (T0 user confirmation).
func (p *Portrait) ConfirmClaim(id, now string) bool {
	if p == nil || id == "" {
		return false
	}
	for i := range p.Sections {
		for j := range p.Sections[i].Claims {
			cl := &p.Sections[i].Claims[j]
			if cl.ID == id {
				cl.Status = entry.PortraitStatusConfirmed
				cl.Confidence = ConfidenceHigh
				if now != "" {
					cl.UpdatedAt = now
				}
				p.recount()
				return true
			}
		}
	}
	return false
}

// RejectClaim marks a claim rejected so it does not surface in exits or BioOverview.
func (p *Portrait) RejectClaim(id, now string) bool {
	if p == nil || id == "" {
		return false
	}
	for i := range p.Sections {
		for j := range p.Sections[i].Claims {
			cl := &p.Sections[i].Claims[j]
			if cl.ID == id {
				cl.Status = entry.PortraitStatusRejected
				if now != "" {
					cl.UpdatedAt = now
				}
				p.recount()
				return true
			}
		}
	}
	return false
}

// EditClaim records a T0 user edit on a claim and promotes it to confirmed.
func (p *Portrait) EditClaim(id, newText, now string) bool {
	newText = cleanLine(newText)
	if p == nil || id == "" || newText == "" {
		return false
	}
	if now == "" {
		now = time.Now().UTC().Format(time.RFC3339)
	}
	for i := range p.Sections {
		for j := range p.Sections[i].Claims {
			cl := &p.Sections[i].Claims[j]
			if cl.ID == id {
				cl.UserEdit = &entry.UserEdit{Text: newText, At: now}
				cl.Status = entry.PortraitStatusConfirmed
				cl.SourceKind = SourceUserEdited
				cl.Confidence = ConfidenceHigh
				cl.UpdatedAt = now
				p.recount()
				return true
			}
		}
	}
	return false
}

// ConfirmAllHighConfidenceSelfStatements confirms every proposed high-confidence self-statement claim.
func (p *Portrait) ConfirmAllHighConfidenceSelfStatements(now string) int {
	if p == nil {
		return 0
	}
	n := 0
	for i := range p.Sections {
		for j := range p.Sections[i].Claims {
			cl := &p.Sections[i].Claims[j]
			if cl.Status == entry.PortraitStatusProposed && cl.SourceKind == SourceSelfStatement && cl.Confidence == ConfidenceHigh {
				cl.Status = entry.PortraitStatusConfirmed
				if now != "" {
					cl.UpdatedAt = now
				}
				n++
			}
		}
	}
	if n > 0 {
		p.recount()
	}
	return n
}

// Load reads portrait.json from dir. When the file is missing it smoothly initializes and returns an empty 10-dimension Portrait.
func Load(dir string) (*Portrait, error) {
	if dir == "" {
		return New(""), nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return New(""), nil
	}
	if err != nil {
		return nil, err
	}
	var p Portrait
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	p.Normalize()
	return &p, nil
}

// LoadExisting reads portrait.json from dir and returns (nil, nil) when the file does not exist.
func LoadExisting(dir string) (*Portrait, error) {
	if dir == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Portrait
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	p.Normalize()
	return &p, nil
}

// Save atomically persists p to portrait.json inside dir using a temporary file and rename.
func Save(dir string, p *Portrait) error {
	if dir == "" || p == nil {
		return nil
	}
	p.Normalize()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, FileName)
	tmp, err := os.CreateTemp(dir, ".portrait-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
