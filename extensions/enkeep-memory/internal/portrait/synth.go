package portrait

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

const synthMaxTokens = 3200

//go:embed synth.md
var synthPrompt string

//go:embed synth.schema.json
var synthSchema json.RawMessage

// RefreshOptions configures Refresh.
type RefreshOptions struct {
	Model            model.Model
	Tier             model.Tier // defaults to model.Medium (Sonnet class)
	Lang             string
	DataThrough      string
	LedgerItems      []entry.ResidentLedgerItem
	RejectedLineages []entry.LineageTombstone
	Now              func() time.Time
	Logf             func(format string, args ...any)
	SkipModel        bool
	Force            bool
}

type synthInput struct {
	Language    string             `json:"language"`
	Dimensions  []synthInDimension `json:"dimensions"`
	RetryNotice string             `json:"retry_notice,omitempty"`
}

type synthInDimension struct {
	Dimension string   `json:"dimension"`
	Claims    []string `json:"claims"`
}

type synthOutput struct {
	BioOverview        string            `json:"bio_overview"`
	DimensionSummaries map[string]string `json:"dimension_summaries"`
}

// Refresh rebuilds the 10-dimension Portrait from st, optionally synthesizes BioOverview and general dimension
// summaries with the model when BasisHash changed, guards against foreign-script contamination and ops-rule bleed,
// and atomically saves portrait.json.
func Refresh(ctx context.Context, st *store.State, dir string, o RefreshOptions) (*Portrait, error) {
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	var existing *Portrait
	if dir != "" {
		prev, err := LoadExisting(dir)
		if err != nil {
			// portrait.json is there but unreadable: never replace it with a fresh deterministic build.
			return nil, err
		}
		existing = prev
	}

	base := Build(st, BuildOptions{
		Now:              now,
		Lang:             o.Lang,
		DataThrough:      o.DataThrough,
		LedgerItems:      o.LedgerItems,
		Existing:         existing,
		RejectedLineages: o.RejectedLineages,
	})

	if !o.Force && existing != nil && existing.BasisHash == base.BasisHash {
		if existing.Mode == ModeModel || o.SkipModel || o.Model == nil {
			return existing, nil
		}
	}
	// A model portrait already merged with this very deterministic basis: nothing new to keep.
	if existing != nil && existing.Mode == ModeModel && existing.DeterministicBasisHash == base.BasisHash &&
		(o.SkipModel || o.Model == nil) {
		return existing, nil
	}

	out := base
	if !o.SkipModel && o.Model != nil && hasConfirmedGeneralClaims(base) {
		if polished, contaminated, err := synthesize(ctx, o.Model, o.Tier, base, base.Lang); err == nil && polished != nil {
			out = polished
			out.ScriptContaminated += contaminated
		} else {
			out.ScriptContaminated += contaminated
			if err != nil && o.Logf != nil {
				o.Logf("portrait synth fell back to deterministic: %v", err)
			}
		}
	}

	// Never downgrade: a deterministic result (light refresh at start-up or hot swap, a skipped or failed model
	// pass) does not replace a model portrait on disk. It is merged into it instead, keeping the model's
	// confirmed claims, guardrails, bio_overview and summaries until the next model refresh.
	if out.Mode != ModeModel && existing != nil && existing.Mode == ModeModel {
		out = PreserveModel(existing, base)
	}

	if err := Save(dir, out); err != nil {
		return out, err
	}
	return out, nil
}

// PreserveModel merges a fresh deterministic build into an existing model-polished portrait without downgrading it.
// The result keeps Mode=model, the model's BioOverview and section summaries, and every confirmed claim of existing
// (guardrails included) unless the user rejected it since or a lineage tombstone now covers it. A claim the
// deterministic build also produced takes the build's copy (it carries the latest user decisions); claims only the
// build has are added after the kept ones, within MaxClaimsPerDim live claims per dimension. BasisHash stays the
// model's, so the next model refresh still sees a changed basis and polishes again; DeterministicBasisHash records
// the build merged here so later light refreshes on the same basis skip the rewrite.
func PreserveModel(existing, base *Portrait) *Portrait {
	if existing == nil || existing.Mode != ModeModel {
		return base
	}
	if base == nil {
		return existing
	}
	out := clonePortrait(base)
	out.Mode = ModeModel
	out.BasisHash = existing.BasisHash
	out.DeterministicBasisHash = base.BasisHash
	out.ScriptContaminated = existing.ScriptContaminated
	if existing.BioOverview != "" {
		out.BioOverview = existing.BioOverview
	}
	if out.DataThrough < existing.DataThrough {
		out.DataThrough = existing.DataThrough
	}
	out.MergeTombstones(existing.RejectedLineages)

	for i := range out.Sections {
		sec := &out.Sections[i]
		spec, _ := DimSpecOf(sec.Dimension)
		prev, ok := existing.Section(sec.Dimension)
		if !ok || prev == nil {
			continue
		}
		if prev.Summary != "" {
			sec.Summary = prev.Summary
		}
		built := sec.Claims
		used := make([]bool, len(built))
		builtByID := map[string]int{}
		for k, cl := range built {
			if cl.ID != "" {
				builtByID[cl.ID] = k
			}
		}
		var merged []PortraitClaim
		for _, old := range prev.Claims {
			if k, ok := builtByID[old.ID]; ok && !used[k] {
				used[k] = true
				merged = append(merged, built[k])
				continue
			}
			if old.Status != entry.PortraitStatusConfirmed || claimMatchesAnyTombstone(old, out.RejectedLineages) {
				continue
			}
			keepOld := true
			for k, cl := range built {
				if used[k] || claimMatchLevel(cl, old) == 0 {
					continue
				}
				used[k] = true
				if cl.Status == entry.PortraitStatusConfirmed || cl.Status == entry.PortraitStatusRejected {
					merged = append(merged, cl)
					keepOld = false
				}
				break
			}
			if keepOld {
				merged = append(merged, old)
			}
		}
		for k, cl := range built {
			if used[k] {
				continue
			}
			live, all := 0, len(merged)
			for _, m := range merged {
				if m.Status != entry.PortraitStatusRejected {
					live++
				}
			}
			if cl.Status != entry.PortraitStatusRejected && live >= MaxClaimsPerDim {
				continue
			}
			if cl.Status == entry.PortraitStatusRejected && all >= MaxClaimsPerDim*2 {
				continue
			}
			merged = append(merged, cl)
		}
		for k := range merged {
			merged[k] = enforceTombstoneOnClaim(merged[k], out)
			enforceClaimInvariants(&merged[k], spec)
		}
		sec.Claims = merged
	}
	out.recount()
	return out
}

func hasConfirmedGeneralClaims(p *Portrait) bool {
	if p == nil {
		return false
	}
	for _, dim := range GeneralDims {
		sec, ok := p.Section(dim)
		if !ok {
			continue
		}
		for _, cl := range sec.Claims {
			if cl.Status == entry.PortraitStatusConfirmed {
				return true
			}
		}
	}
	return false
}

// buildSynthInput constructs the model input strictly from confirmed claims of the 5 general dimensions.
// Sensitive dimensions (7–10), proposed/rejected claims, and guardrails NEVER enter this prompt.
func buildSynthInput(base *Portrait, lang, retryNotice string) synthInput {
	in := synthInput{
		Language:    lang,
		RetryNotice: retryNotice,
	}
	if in.Language == "" {
		in.Language = "zh-Hans"
	}
	for _, dim := range GeneralDims {
		sec, ok := base.Section(dim)
		if !ok {
			continue
		}
		var texts []string
		for _, cl := range sec.Claims {
			if cl.Status != entry.PortraitStatusConfirmed || len(cl.Categories) > 0 {
				continue
			}
			txt := cleanLine(cl.Shown())
			if txt == "" || looksLikeOpsOrCollabRule(txt) {
				continue
			}
			texts = append(texts, txt)
		}
		if len(texts) > 0 {
			in.Dimensions = append(in.Dimensions, synthInDimension{
				Dimension: dim,
				Claims:    texts,
			})
		}
	}
	return in
}

// synthesize polishes BioOverview (3–5 sentences about "who I am") and the 5 general dimension summaries.
// Sensitive dimensions 7–10 are NEVER sent to the model.
// If the model output contains unexpected non-target script bleed (norm.HasScriptContamination) or ops/collab rule
// bleed, synthesize automatically retries once with an explicit purity reminder and falls back deterministically
// if contamination persists.
func synthesize(ctx context.Context, m model.Model, tier model.Tier, base *Portrait, lang string) (*Portrait, int, error) {
	if lang == "" {
		lang = "zh-Hans"
	}
	if tier == "" {
		tier = model.Medium
	}
	contaminatedCount := 0

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		retryNotice := ""
		if attempt > 0 {
			retryNotice = fmt.Sprintf(
				"Previous output contained unexpected foreign-script characters or operational rules. Rewrite strictly in %s with zero foreign script tokens, zero AI collaboration rules, and zero ops/tool commands.",
				lang,
			)
		}
		in := buildSynthInput(base, lang, retryNotice)
		if len(in.Dimensions) == 0 {
			return base, contaminatedCount, nil
		}
		rawIn, err := json.Marshal(in)
		if err != nil {
			return nil, contaminatedCount, err
		}
		resp, err := m.Complete(ctx, model.Request{
			Step:      "portrait_synth",
			Tier:      tier,
			System:    synthPrompt,
			User:      string(rawIn),
			MaxTokens: synthMaxTokens,
			Schema:    synthSchema,
		})
		if err != nil {
			return nil, contaminatedCount, err
		}

		var parsed synthOutput
		if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &parsed); err != nil {
			lastErr = err
			continue
		}

		contaminated, opsBleed := inspectSynthOutput(parsed, lang)
		if contaminated {
			contaminatedCount++
			lastErr = errors.New("script contamination detected in portrait synthesis output")
			continue
		}
		if opsBleed {
			lastErr = errors.New("ops or collaboration rule bleed detected in bio_overview")
			continue
		}

		out := clonePortrait(base)
		applied := false
		if ov := cleanLine(parsed.BioOverview); ov != "" {
			out.BioOverview = clipRunes(ov, 420)
			applied = true
		}
		for i := range out.Sections {
			sec := &out.Sections[i]
			if !IsGeneralDim(sec.Dimension) {
				continue
			}
			if s := cleanLine(parsed.DimensionSummaries[sec.Dimension]); s != "" && !norm.HasScriptContamination(s, lang) {
				sec.Summary = clipRunes(s, 280)
				applied = true
			}
		}
		if applied {
			out.Mode = ModeModel
		}
		return out, contaminatedCount, nil
	}

	return nil, contaminatedCount, lastErr
}

func inspectSynthOutput(parsed synthOutput, lang string) (contaminated bool, opsBleed bool) {
	ov := cleanLine(parsed.BioOverview)
	if norm.HasScriptContamination(ov, lang) {
		return true, false
	}
	for _, s := range parsed.DimensionSummaries {
		if norm.HasScriptContamination(cleanLine(s), lang) {
			return true, false
		}
	}
	if ov != "" && looksLikeOpsOrCollabRule(ov) {
		return false, true
	}
	return false, false
}

func clonePortrait(src *Portrait) *Portrait {
	if src == nil {
		return nil
	}
	cp := *src
	cp.Sections = make([]DimensionSection, len(src.Sections))
	for i, sec := range src.Sections {
		secCopy := sec
		secCopy.Claims = append([]PortraitClaim(nil), sec.Claims...)
		cp.Sections[i] = secCopy
	}
	if len(src.RejectedLineages) > 0 {
		cp.RejectedLineages = make([]entry.LineageTombstone, len(src.RejectedLineages))
		for i, ts := range src.RejectedLineages {
			cp.RejectedLineages[i] = ts.Canonical()
		}
	}
	return &cp
}
