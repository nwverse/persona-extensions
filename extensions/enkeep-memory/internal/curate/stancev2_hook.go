package curate

import (
	"context"
	"strings"
	"sync"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memguard"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stancev2"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
)

// stanceV2HookState holds test-only hooks for deterministic RSS guard and
// unit-cap testing on the isolated stance-v2 post-daily shadow pass.
type stanceV2HookState struct {
	mu               sync.Mutex
	memSampler       history.MemorySampler
	maxUnitsOverride int
}

func (c *Curator) dailyStanceV2MaxUnits() int {
	if c == nil {
		return stancev2.DefaultDailyMaxUnits
	}
	c.stanceV2Hook.mu.Lock()
	maxUnits := c.stanceV2Hook.maxUnitsOverride
	c.stanceV2Hook.mu.Unlock()
	if maxUnits <= 0 {
		return stancev2.DefaultDailyMaxUnits
	}
	return maxUnits
}

// buildStanceV2UnitsFromAdmitted converts ONLY triage-admitted daily units
// (triage.Include / triage.Window) into stancev2.Unit inputs while enforcing
// d.Shown line filtering and defense-in-depth triage.PrivateLine scrubbing,
// preserving both OwnerLines and OtherLines plus structured BodyLines for
// owner-anchor windowing, and ranking by signal-to-noise before capping at
// maxUnits so noisy large group chats never crowd out DMs, 1:1 recordings,
// or authored documents.
func buildStanceV2UnitsFromAdmitted(
	day string,
	admitted []triage.Decision,
	byRef map[string]*Unit,
	maxUnits int,
	private []string,
) []stancev2.Unit {
	if len(admitted) == 0 || len(byRef) == 0 {
		return nil
	}
	candidates := make([]stancev2.Unit, 0, len(admitted))
	for _, d := range admitted {
		if d.Action != triage.Include && d.Action != triage.Window {
			continue
		}
		u := byRef[d.Chat]
		if u == nil {
			continue
		}
		ref := strings.TrimSpace(u.Ref)
		if ref == "" {
			continue
		}
		meta := u.Meta
		var bodyBuf strings.Builder
		var selfLines, totalLines, reportedLines int
		var ownerLines, otherLines []string
		bodyLines := make([]stancev2.UnitLine, 0, len(u.Lines))

		for _, ln := range u.Lines {
			if !d.Shown[ln.N] {
				continue
			}
			// Defense in depth: scrub any line matching privacy keywords so it
			// never reaches Body, BodyLines, OwnerLines, or OtherLines.
			if triage.PrivateLine(ln.Body, private) {
				continue
			}
			txt := strings.TrimSpace(ln.Body)
			if txt == "" {
				continue
			}
			totalLines++
			isOwnerLine := false
			isExplicitOther := false
			who := ""
			if u.Who != nil {
				who = strings.TrimSpace(u.Who[ln.N])
			}
			auth := entry.SpeakerAuthority("")
			if u.WhoAuthority != nil {
				auth = u.WhoAuthority[ln.N]
			}
			if who == entry.WhoSelf {
				if auth == entry.AuthReportedByOther {
					reportedLines++
					isExplicitOther = true
					otherLines = append(otherLines, strings.Clone(txt))
				} else if auth != entry.AuthAIInferred && auth != entry.AuthAutomatedDispatch {
					selfLines++
					isOwnerLine = true
					ownerLines = append(ownerLines, strings.Clone(txt))
				}
			} else if auth == entry.AuthReportedByOther {
				reportedLines++
				isExplicitOther = true
				otherLines = append(otherLines, strings.Clone(txt))
			} else if who != "" {
				isExplicitOther = true
				otherLines = append(otherLines, strings.Clone(txt))
			}

			bodyLines = append(bodyLines, stancev2.UnitLine{
				N:       ln.N,
				Time:    strings.Clone(ln.Time),
				Speaker: strings.Clone(ln.Speaker),
				Body:    strings.Clone(txt),
				IsOwner: isOwnerLine,
				IsOther: isExplicitOther,
			})

			if bodyBuf.Len() > 0 {
				bodyBuf.WriteByte('\n')
			}
			if len(u.Who) > 0 {
				if isOwnerLine {
					bodyBuf.WriteString("[OWNER] ")
				} else if isExplicitOther {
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
		if strings.TrimSpace(body) == "" {
			continue
		}
		isRec := strings.HasPrefix(ref, "recordings/") || strings.EqualFold(meta.Kind, "recording")

		// Conservative speaker epistemic provenance: never mark recaps or
		// reported speech as verified_self.
		speakerStatus := stancev2.AuthUnverifiedRecap
		speakerVerified := false
		if u.SelfOff != "" {
			speakerStatus = stancev2.AuthUnverifiedRecap
			speakerVerified = false
		} else if selfLines > 0 {
			speakerStatus = stancev2.AuthVerifiedSelf
			speakerVerified = true
		} else if reportedLines > 0 {
			speakerStatus = stancev2.AuthReported
			speakerVerified = false
		} else if !isRec && totalLines > 0 && u.OwnerRecently && len(u.Who) == 0 {
			speakerStatus = stancev2.AuthUnverifiedRecap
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
		if len(private) > 0 && triage.PrivateLine(title, private) {
			title = ""
		}

		unitKind := unitKindForStanceV2(ref, meta.Kind)
		memberCount := len(meta.People)
		if len(meta.Attendees) > memberCount {
			memberCount = len(meta.Attendees)
		}

		// Retain only the slim Contract 1 completeness-envelope fields so heavy
		// member/alias slices on kbsrc.Meta are never pinned across Stage 3/4/5.
		metaSlim := &kbsrc.Meta{
			Kind:                strings.Clone(meta.Kind),
			BodyState:           strings.Clone(meta.BodyState),
			BodyBytes:           meta.BodyBytes,
			BodyFetchedAt:       strings.Clone(meta.BodyFetchedAt),
			BodySourceUpdatedAt: strings.Clone(meta.BodySourceUpdatedAt),
			ModifiedAt:          strings.Clone(meta.ModifiedAt),
		}
		var projects []string
		if len(meta.Projects) > 0 {
			projects = make([]string, len(meta.Projects))
			for i, p := range meta.Projects {
				projects[i] = strings.Clone(p)
			}
		}

		candidates = append(candidates, stancev2.Unit{
			Source:           strings.Clone(sourceCode),
			Ref:              strings.Clone(ref),
			Day:              strings.Clone(uDay),
			Title:            strings.Clone(title),
			UnitKind:         unitKind,
			MemberCount:      memberCount,
			OwnerLineCount:   selfLines,
			TotalLineCount:   totalLines,
			Body:             body,
			BodyLines:        bodyLines,
			HasSummaryOrBody: strings.TrimSpace(body) != "",
			Meta:             metaSlim,
			SpeakerStatus:    speakerStatus,
			SpeakerVerified:  speakerVerified,
			StaleFetchedAt:   strings.Clone(strings.TrimSpace(u.StaleFetchedAt)),
			OriginSpace:      strings.Clone(strings.TrimSpace(meta.Space)),
			Projects:         projects,
			OwnerLines:       ownerLines,
			OtherLines:       otherLines,
		})
	}
	return stancev2.RankAndQuotaUnits(candidates, maxUnits)
}

func unitKindForStanceV2(ref, metaKind string) string {
	switch {
	case strings.HasPrefix(ref, "recordings/"), strings.EqualFold(metaKind, "recording"):
		return "recording"
	case strings.HasPrefix(ref, "docs/"), strings.EqualFold(metaKind, "doc"), strings.EqualFold(metaKind, "document"):
		return "doc"
	case strings.HasPrefix(ref, "spaces/"), strings.EqualFold(metaKind, "space"):
		return "space_note"
	case strings.HasPrefix(ref, "mail/"), strings.EqualFold(metaKind, "mail"):
		return "mail"
	case strings.EqualFold(metaKind, "dm"):
		return "dm"
	default:
		return "group"
	}
}

// runDailyStanceV2PostPassUnlocked handles the Stage 6 post-commit stance-v2
// shadow pass outside c.St.Lock(). It never touches state.json, stances-state.json,
// Live snapshots, or memory.entries caches.
func (c *Curator) runDailyStanceV2PostPassUnlocked(
	ctx context.Context,
	day, dir, mode string,
	units []stancev2.Unit,
	rt *model.Route,
	routeErr error,
	cfg Config,
) {
	if c == nil || dir == "" || len(units) == 0 {
		return
	}
	if routeErr != nil {
		c.logf("daily %s stance_v2 pass skipped (mode=%s): %v", day, mode, routeErr)
		if rel, lerr := stancev2.AcquireFileLock(dir); lerr == nil {
			_ = stancev2.AppendDailyMetricLocked(dir, stancev2.DailyMetric{
				Day:                 day,
				RecordedAt:          c.now().UTC().Format("2006-01-02T15:04:05Z07:00"),
				Mode:                mode,
				ForbiddenGPTBlocked: 1,
				Errors:              1,
			})
			rel()
		}
		return
	}
	rep, err := c.runDailyStanceV2PassUnlocked(ctx, day, dir, mode, units, c.Model, rt, cfg)
	if err != nil {
		c.logf("daily %s stance_v2 pass error (mode=%s): %v", day, mode, err)
	}
	if rep.ExchangeEvents > 0 || rep.GateRejected > 0 || rep.Yielded || rep.SilentSupersedeBlocked > 0 {
		c.logf("daily %s stance_v2 pass (mode=%s): scanned=%d attempted=%d events=%d short_rebut=%d other_blocked=%d ai_blocked=%d contested=%d silent_blocked=%d yielded=%v(%s)",
			day, mode, rep.UnitsScanned, rep.UnitsAttempted, rep.ExchangeEvents, rep.ShortRebuttalAccepted,
			rep.DualTrackOtherBlocked, rep.AIRuleBlocked, rep.LinkerContested, rep.SilentSupersedeBlocked,
			rep.Yielded, rep.YieldReason)
	}
}

// runDailyStanceV2PassUnlocked runs sequential stance-v2 extraction and
// decoupled linking OUTSIDE c.St.Lock() and OUTSIDE stance-v2.lock during model
// calls, bounded by BackgroundPaused, MemoryGuard (YieldProfileStance),
// ModelGate, and per-day unit quota.
func (c *Curator) runDailyStanceV2PassUnlocked(
	ctx context.Context,
	day, dir, mode string,
	units []stancev2.Unit,
	rawModel model.Model,
	rt *model.Route,
	cfg Config,
) (stancev2.BatchReport, error) {
	if c == nil || rawModel == nil || rt == nil || dir == "" || len(units) == 0 {
		return stancev2.BatchReport{}, nil
	}
	_ = cfg
	cleanRoute, err := stance.SanitizeNoGPTRoute(rt)
	if err != nil {
		return stancev2.BatchReport{ForbiddenGPTBlocked: 1}, err
	}
	gate := history.NewModelGate(1, history.DefaultExecRPM, c.now, nil)

	c.stanceV2Hook.mu.Lock()
	sampler := c.stanceV2Hook.memSampler
	c.stanceV2Hook.mu.Unlock()
	maxUnits := c.dailyStanceV2MaxUnits()
	yieldMiB := memguard.ResolveYieldThreshold(memguard.YieldProfileStance, 0)
	memGuard := history.NewMemoryGuard(yieldMiB, sampler)

	return stancev2.ApplyUnitsUnlocked(ctx, dir, rawModel, cleanRoute, units, stancev2.RunOptions{
		Day:           day,
		Mode:          mode,
		SkipProcessed: true,
		DryRun:        false,
		MaxUnits:      maxUnits,
		Gate:          gate,
		MemoryGuard:   memGuard,
		YieldFunc:     c.BackgroundPaused,
		Now:           c.now,
		Logf:          c.Logf,
	})
}

// forgetStanceV2Sidecar removes forgotten sources from <dir>/stance-shadow-v2/
// under stance-v2.lock without ever acquiring c.St.Lock().
func forgetStanceV2Sidecar(dir string, from func(ref string) bool) (int, error) {
	if strings.TrimSpace(dir) == "" || from == nil {
		return 0, nil
	}
	return stancev2.ForgetSources(dir, from)
}
