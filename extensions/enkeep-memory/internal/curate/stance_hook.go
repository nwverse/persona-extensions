package curate

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// stancesSnapCache memoizes the immutable stance export slice in Publish()
// keyed by stances-state.json metadata so serving paths never touch disk or
// live maps, and unchanged files incur only a single os.Stat on Publish().
type stancesSnapCache struct {
	mu      sync.Mutex
	inited  bool
	dir     string
	exists  bool
	size    int64
	modNano int64
	gen     uint64
	views   []entry.StanceExportView
}

// buildStancesSnapshotLocked builds or reuses the immutable StanceExportView
// slice under the store lock during Publish(). When stance_layer is "off", it
// returns (nil, 0) without reading stances-state.json.
func (c *Curator) buildStancesSnapshotLocked() ([]entry.StanceExportView, uint64) {
	if c == nil || c.St == nil {
		return nil, 0
	}
	if c.Config().StanceLayerMode() == StanceLayerOff {
		return nil, 0
	}
	dir := strings.TrimSpace(c.St.Dir)
	if dir == "" {
		return nil, 0
	}
	size, modNano, exists := stance.Stat(dir)

	c.stancesSnap.mu.Lock()
	defer c.stancesSnap.mu.Unlock()

	if c.stancesSnap.inited &&
		c.stancesSnap.dir == dir &&
		c.stancesSnap.exists == exists &&
		c.stancesSnap.size == size &&
		c.stancesSnap.modNano == modNano {
		return c.stancesSnap.views, c.stancesSnap.gen
	}

	var views []entry.StanceExportView
	if exists {
		st, err := stance.Load(dir)
		if err != nil {
			c.logf("enkeep-memory: load stances-state.json for snapshot failed: %v", err)
			// Keep previously published immutable views if available rather than dropping them on transient error.
			if c.stancesSnap.inited && c.stancesSnap.dir == dir {
				return c.stancesSnap.views, c.stancesSnap.gen
			}
			return nil, 0
		}
		views = stance.ExportViews(st)
	}
	c.stancesSnap.inited = true
	c.stancesSnap.dir = dir
	c.stancesSnap.exists = exists
	c.stancesSnap.size = size
	c.stancesSnap.modNano = modNano
	c.stancesSnap.gen++
	c.stancesSnap.views = views
	return views, c.stancesSnap.gen
}

// StancesSnapshot returns the immutable stance export slice and generation
// captured on the current published Live snapshot. Serving paths read only
// this published snapshot and never touch stances-state.json or live maps.
func (c *Curator) StancesSnapshot() ([]entry.StanceExportView, uint64) {
	if c == nil || c.Live == nil {
		return nil, 0
	}
	if snap := c.Live.Snapshot(); snap != nil {
		return snap.Stances, snap.StancesGen
	}
	return nil, 0
}

// resolveStanceRoute builds a filtered non-GPT model.Route for stance extraction.
// If the configured route has no permitted non-GPT models, it falls back cleanly
// to stance.DefaultNoGPTRoute() (Gemini Flash -> Claude Sonnet / Haiku) so GPT
// models are never invoked.
func (c *Curator) resolveStanceRoute() *model.Route {
	cfg := c.Config()
	if rt := cfg.Route(); rt != nil {
		rt.Logf = c.Logf
		if clean, err := stance.SanitizeNoGPTRoute(rt); err == nil {
			return clean
		}
	}
	def := stance.DefaultNoGPTRoute()
	def.Logf = c.Logf
	return def
}

// buildStanceUnitsFromDaily converts daily curate.Unit items into stance.Unit
// inputs while preserving Contract 1 completeness metadata (IsMetadataOnly / IsStale)
// and speaker verifiability provenance.
func buildStanceUnitsFromDaily(day string, units []Unit) []stance.Unit {
	if len(units) == 0 {
		return nil
	}
	out := make([]stance.Unit, 0, len(units))
	for _, u := range units {
		ref := strings.TrimSpace(u.Ref)
		if ref == "" {
			continue
		}
		meta := u.Meta
		var bodyBuf strings.Builder
		var selfLines, totalLines, reportedLines int
		var ownerLines []string
		for _, ln := range u.Lines {
			txt := strings.TrimSpace(ln.Body)
			if txt == "" {
				continue
			}
			totalLines++
			isOwnerLine := false
			if u.Who != nil && u.Who[ln.N] == entry.WhoSelf {
				auth := entry.SpeakerAuthority("")
				if u.WhoAuthority != nil {
					auth = u.WhoAuthority[ln.N]
				}
				if auth == entry.AuthReportedByOther {
					reportedLines++
				} else if auth != entry.AuthAIInferred && auth != entry.AuthAutomatedDispatch {
					selfLines++
					isOwnerLine = true
					ownerLines = append(ownerLines, txt)
				}
			} else if u.WhoAuthority != nil && u.WhoAuthority[ln.N] == entry.AuthReportedByOther {
				reportedLines++
			}
			if bodyBuf.Len() > 0 {
				bodyBuf.WriteByte('\n')
			}
			if len(u.Who) > 0 {
				if isOwnerLine {
					bodyBuf.WriteString("[OWNER] ")
				} else {
					bodyBuf.WriteString("[OTHER] ")
				}
			}
			if ln.Time != "" {
				bodyBuf.WriteString(ln.Time)
				bodyBuf.WriteByte(' ')
			}
			if ln.Speaker != "" {
				bodyBuf.WriteString(ln.Speaker)
				bodyBuf.WriteString(": ")
			}
			bodyBuf.WriteString(txt)
		}

		body := bodyBuf.String()
		isRec := strings.HasPrefix(ref, "recordings/") || strings.EqualFold(meta.Kind, "recording")

		// Determine speaker epistemic provenance conservatively:
		// never mark unattributed recaps or reported speech as verified_self.
		speakerStatus := stance.SpeakerUnverifiedRecap
		speakerVerified := false
		if u.SelfOff != "" {
			speakerStatus = stance.SpeakerUnverifiedRecap
			speakerVerified = false
		} else if selfLines > 0 {
			speakerStatus = stance.SpeakerVerifiedSelf
			speakerVerified = true
		} else if reportedLines > 0 {
			speakerStatus = stance.SpeakerReported
			speakerVerified = false
		} else if !isRec && totalLines > 0 && u.OwnerRecently && len(u.Who) == 0 {
			// Without explicit speaker resolution, remain conservative.
			speakerStatus = stance.SpeakerUnverifiedRecap
			speakerVerified = false
		}

		uDay := strings.TrimSpace(u.Day)
		if uDay == "" {
			uDay = day
		}
		sourceCode := strings.TrimSpace(meta.Code)
		if sourceCode == "" {
			sourceCode = sourceCodeForRef(ref, meta.Kind)
		}
		title := strings.TrimSpace(meta.Title)
		if title == "" {
			title = strings.TrimSpace(meta.Name)
		}
		metaCopy := meta
		out = append(out, stance.Unit{
			Source:           sourceCode,
			Ref:              ref,
			Day:              uDay,
			Title:            title,
			Body:             body,
			HasSummaryOrBody: strings.TrimSpace(body) != "",
			Meta:             &metaCopy,
			SpeakerStatus:    speakerStatus,
			SpeakerVerified:  speakerVerified,
			StaleFetchedAt:   strings.TrimSpace(u.StaleFetchedAt),
			OriginSpace:      strings.TrimSpace(meta.Space),
			Projects:         slices.Clone(meta.Projects),
			OwnerLines:       ownerLines,
		})
	}
	return out
}

func sourceCodeForRef(ref, kind string) string {
	switch {
	case strings.HasPrefix(ref, "recordings/"), strings.EqualFold(kind, "recording"):
		return "S11"
	case strings.HasPrefix(ref, "docs/"), strings.EqualFold(kind, "doc"), strings.EqualFold(kind, "document"):
		return "docs"
	case strings.HasPrefix(ref, "mail/"), strings.EqualFold(kind, "mail"):
		return "S8"
	case strings.HasPrefix(ref, "spaces/"), strings.EqualFold(kind, "space"):
		return "space_note"
	case strings.HasPrefix(ref, "chats/"):
		return "S2"
	default:
		return "S1"
	}
}

// runDailyStancePass runs incremental stance extraction for the day's units
// whenever stance_layer is "shadow" or "on" and writes exclusively to
// <dataDir>/stances-state.json (never mutating state.json or ledger-state.json).
func (c *Curator) runDailyStancePass(ctx context.Context, day string, units []Unit, m model.Model, dry bool, run *store.Run) {
	if c == nil || c.St == nil || dry || m == nil {
		return
	}
	mode := c.Config().StanceLayerMode()
	if mode != StanceLayerShadow && mode != StanceLayerOn {
		return
	}
	if len(units) == 0 {
		return
	}
	dir := strings.TrimSpace(c.St.Dir)
	if dir == "" {
		return
	}
	sUnits := buildStanceUnitsFromDaily(day, units)
	if len(sUnits) == 0 {
		return
	}
	st, err := stance.Load(dir)
	if err != nil {
		c.logf("daily %s stance load failed: %v", day, err)
		return
	}
	rt := c.resolveStanceRoute()
	rep, err := stance.ApplyUnits(ctx, st, m, rt, sUnits, stance.RunOptions{
		SkipProcessed: true,
		DryRun:        false,
		Logf:          c.Logf,
	})
	if rep.StateDirty {
		if serr := stance.SaveAtomic(dir, st); serr != nil {
			c.logf("daily %s stance save failed: %v", day, serr)
		}
	}
	if err != nil {
		c.logf("daily %s stance pass error (mode=%s): %v", day, mode, err)
	}
	if run != nil && run.Counts != nil {
		run.Counts["stance_scanned"] = rep.Scanned
		run.Counts["stance_extracted"] = rep.Extracted
		run.Counts["stance_inserted"] = rep.Inserted
		run.Counts["stance_updated"] = rep.Updated
		run.Counts["stance_superseded"] = rep.Superseded
		run.Counts["stance_rejected"] = rep.Rejected
		run.Counts["stance_skipped_metadata_only"] = rep.SkippedMetadataOnly
	}
	if rep.Inserted > 0 || rep.Updated > 0 || rep.Superseded > 0 || rep.Rejected > 0 {
		c.logf("daily %s stance pass (mode=%s): scanned=%d extracted=%d inserted=%d updated=%d superseded=%d rejected=%d skipped_meta=%d",
			day, mode, rep.Scanned, rep.Extracted, rep.Inserted, rep.Updated, rep.Superseded, rep.Rejected, rep.SkippedMetadataOnly)
	}
}
