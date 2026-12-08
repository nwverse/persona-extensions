package portrait

import (
	"slices"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ExportOptions configures optional unified exit-line formatting for portrait
// exports. Its zero value (UnifiedLine == false) runs the legacy ExportView
// path byte-identically.
type ExportOptions struct {
	UnifiedLine bool
	LineOptions exitline.Options
	ClaimsCtx   settle.ClaimsContext
	Audit       *exitline.AuditStats
}

// FormatClaimLine formats one PortraitClaim through the shared exitline
// formatter using the legacy applicability adapter over its backing entries in st.
func FormatClaimLine(st *store.State, cl PortraitClaim, ctx settle.ClaimsContext, opts exitline.Options) exitline.LineResult {
	return exitline.FormatLine(claimToExitItem(st, cl, ctx), opts)
}

// ExportViewWithOptions exports the portrait view. When opts.UnifiedLine is
// false it delegates to ExportView unchanged.
func (p *Portrait) ExportViewWithOptions(st *store.State, opts ExportOptions) entry.PortraitExportView {
	if !opts.UnifiedLine {
		return p.ExportView()
	}
	if p == nil {
		return entry.PortraitExportView{}
	}
	view := entry.PortraitExportView{
		GeneratedAt: p.GeneratedAt,
		DataThrough: p.DataThrough,
		BioOverview: cleanLine(p.BioOverview),
	}
	for _, sec := range p.Sections {
		spec, ok := DimSpecOf(sec.Dimension)
		if !ok {
			continue
		}
		var kept []PortraitClaim
		items := make([]exitline.Item, 0, len(sec.Claims))
		byID := make(map[string]PortraitClaim, len(sec.Claims))
		for _, cl := range sec.Claims {
			if cl.Status == entry.PortraitStatusRejected {
				continue
			}
			shown := cleanLine(cl.Shown())
			if shown == "" {
				continue
			}
			kept = append(kept, cl)
			byID[cl.ID] = cl
			items = append(items, claimToExitItem(st, cl, opts.ClaimsCtx))
		}
		if len(kept) == 0 {
			continue
		}
		results, stats := exitline.FormatLines(items, opts.LineOptions)
		if opts.Audit != nil {
			opts.Audit.Merge(stats)
		}
		for _, res := range results {
			if res.Dropped || res.Text == "" {
				continue
			}
			cl, ok := byID[res.ID]
			if !ok {
				continue
			}
			evIDs := slices.Clone(cl.EvidenceIDs)
			if len(res.MergedIDs) > 1 {
				seen := make(map[string]bool, len(evIDs))
				for _, id := range evIDs {
					seen[id] = true
				}
				for _, mid := range res.MergedIDs {
					if mid == cl.ID {
						continue
					}
					if mcl, exists := byID[mid]; exists {
						for _, id := range mcl.EvidenceIDs {
							if id != "" && !seen[id] {
								seen[id] = true
								evIDs = append(evIDs, id)
							}
						}
					}
				}
			}
			ec := entry.PortraitExportClaim{
				ID:              cl.ID,
				Dimension:       spec.Key,
				Text:            res.Text,
				Status:          cl.Status,
				SourceKind:      cl.SourceKind,
				Confidence:      cl.Confidence,
				GuardrailExempt: spec.Group == GroupGuardrails,
				OriginSpace:     cl.OriginSpace,
				EvidenceIDs:     evIDs,
				Subjects:        exportSubjects(spec, cl),
				UpdatedAt:       cl.UpdatedAt,
			}
			switch spec.Group {
			case GroupGuardrails:
				ec.GuardrailExempt = true
				ec.Categories = nil
				if !p.PreserveGuardrailOrigin {
					ec.OriginSpace = ""
				}
			case GroupGeneral:
				ec.GuardrailExempt = false
				ec.Categories = nil
			case GroupSensitive:
				ec.GuardrailExempt = false
				ec.Categories = normalizeSensitiveCategories(spec.Key, cl.Categories)
			}
			view.Claims = append(view.Claims, ec)
		}
	}
	return view
}

func claimToExitItem(st *store.State, cl PortraitClaim, ctx settle.ClaimsContext) exitline.Item {
	item := exitline.Item{
		ID:   cl.ID,
		Body: cleanLine(cl.Shown()),
	}
	if backing := portraitBackingEntries(st, cl.EvidenceIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(cl.ID, backing, ctx)
		item.Reading = &reading
	}
	return item
}

func portraitBackingEntries(st *store.State, ids []string) []*entry.Entry {
	if st == nil || len(ids) == 0 {
		return nil
	}
	out := make([]*entry.Entry, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if e := st.Entries[id]; e != nil && e.Live() {
			out = append(out, e)
		}
	}
	return out
}
