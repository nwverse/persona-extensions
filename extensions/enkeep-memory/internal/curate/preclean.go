package curate

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/relay"
	srcs "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/sources"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// PrecleanStats reports what deterministic pre-model cleaning removed before triage and L0 extraction.
type PrecleanStats struct {
	LinesBefore            int
	LinesAfter             int
	BytesBefore            int
	BytesAfter             int
	BoilerplateLines       int
	TemplateLines          int
	CronLines              int
	SupervisorForwardLines int
	S3UnitsDropped         int
	CronUnitsDropped       int
}

var (
	// cronStrongRe detects explicit cron schedules, scheduled-job markers, batch patrol/export directives, and
	// third-person automated "send summary to user" prompts (0.4.0 §1.2 T3 automation filter).
	cronStrongRe = regexp.MustCompile(`(?i)` +
		`\bcron(\s+(expression|job|trigger|schedule|task))?\b|\bcrontab\b|\[scheduled\]|\[cron\]|` +
		`\bscheduled\s+(run|trigger|job|task|patrol|export|check)\b|定时触发|定时任务触发|` +
		`(?:^|\s)(?:\*|\d+(?:-\d+)?(?:/\d+)?)\s+(?:\*|\d+(?:-\d+)?(?:/\d+)?)\s+(?:\*|\d+)\s+(?:\*|\d+)\s+(?:\*|\d+)(?:\s|$)|` +
		`(把|将).{0,24}(摘要|结果|报告|汇总|清单|文本|统计).{0,12}(发给|发送给|推送给|汇报给)用户|` +
		`(摘要|报告|结果)(文本)?(直接)?(发给|发送给|推送给)用户|` +
		`\bsend\s+(the\s+)?(summary|digest|report)\s+(text\s+)?to\s+(the\s+)?user\b|` +
		`(每日|每天|每小时|每周|定时|定期|自动).{0,16}(导出|采集|拉取|同步|巡检|扫描|抓取|备份|清理).{0,24}(先.{0,12}再|增量拉取|校验|写入|落盘|推送|汇总|发给用户|脚本|任务)|` +
		`(增量拉取|全量拉取|批量巡检|定时巡检|定时导出|自动巡检|每日导出用量|用量数据导出|自动化巡检)`)

	cronFreqRe     = regexp.MustCompile(`(?i)每日|每天|每小时|每周|定时|定期|自动执行|\b(daily|hourly|weekly|scheduled|periodic)\b`)
	cronPipelineRe = regexp.MustCompile(`(?i)先采集|再校验|批量导出|自动同步|健康检查|导出用量|落库|写入文件|静默执行|无需打扰|\b(batch\s+(check|export|sync)|incremental\s+pull|health\s*check)\b`)
	cronOutputRe   = regexp.MustCompile(`(?i)无异常则静默|无变化则跳过|仅异常时通知|严格按以下格式输出|stdout|exit\s*code`)

	scheduledMetaNameRe = regexp.MustCompile(`(?i)\bcron\b|\bscheduled\s+(job|task|run)\b|定时(任务|巡检|导出|拉取|同步|汇总|播报|推送)|每日(导出|巡检|拉取|同步|汇总|用量)`)

	// supervisorForwardRe matches supervisor-to-supervisor conversation_send/a2a forwarding templates and
	// scheduled/heartbeat patrol notices (v0.5 §1.3, audit P0-3). Purely structural, zero personal names.
	supervisorForwardRe = regexp.MustCompile(`(?i)` +
		`\[conversation_send\]|\bconversation_send\b.{0,32}(转发|发送|发给|同步|通知|转交|forward|relay)|` +
		`\[a2a_send\]|\[supervisor[-_ ]?(forward|relay|patrol|handoff)\]|\[heartbeat\]|` +
		`【(主管转发|主管同步|主管转交|定时巡检|巡检通报|自动巡检|心跳巡检)】|` +
		`(主管间转发|来自[^。\n]{0,16}主管转发|由[^。\n]{0,16}主管通过\s*conversation_send\s*转发)|` +
		`\bforwarded\s+from\s+(another\s+)?supervisor\b|\bheartbeat\s+(check|ping|patrol)\b|心跳巡检触发`)

	// unitMetaDevRe detects agent/extension/prompt meta-development context (pure structural file/artifact names).
	unitMetaDevRe = regexp.MustCompile(`(?i)\b(persona-extension\.json|SKILL\.md|AGENTS\.md|CLAUDE\.md|daily\.md|daily\.schema\.json|v05_types\.go)\b|prompts/[a-z0-9._-]+\.(md|json)`)
	// unitBuildCmdRe detects concrete engineering build/git/test/container commands in S3 text lines.
	unitBuildCmdRe = regexp.MustCompile(`(?i)\b(go\s+(test|build|vet|run)|npm\s+(run|test|install)|pnpm\s+|cargo\s+(test|build)|pytest\b|xcodebuild\b|docker(\s+compose)?\b|git\s+(commit|push|rebase|merge|checkout)|gh\s+pr\b|make\b)|跑构建|跑单测|跑门禁`)
	// workCallsRe extracts tool-call counts from formatted S3 folded work lines ("N 次工具调用").
	workCallsRe = regexp.MustCompile(`(\d+)\s*次工具调用`)
)

// IsSupervisorForwardPrompt reports whether text is a supervisor-to-supervisor conversation_send forwarding template
// or heartbeat/patrol envelope that should be stripped before triage and L0 extraction (v0.5 §1.3).
func IsSupervisorForwardPrompt(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	return supervisorForwardRe.MatchString(t)
}

func tagValue(tags []string, prefix string) string {
	for _, t := range tags {
		if v, ok := strings.CutPrefix(t, prefix); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func hasTag(tags []string, want string) bool {
	return slices.Contains(tags, want)
}

func setSessionClassTag(u *Unit, cls entry.SessionClass) {
	if u == nil || !cls.Valid() {
		return
	}
	if tagValue(u.Meta.Tags, "session_class:") != "" {
		return
	}
	u.Meta.Tags = append(u.Meta.Tags, "session_class:"+string(cls))
}

func unitWorkspace(u *Unit, st *store.State) string {
	if u == nil {
		return ""
	}
	if ws := tagValue(u.Meta.Tags, "workspace:"); ws != "" {
		return ws
	}
	if st != nil && st.SeenSessions != nil {
		if id, ok := strings.CutPrefix(u.Ref, srcs.KindAgents+"/"); ok {
			if seen := st.SeenSessions[id]; seen != nil && seen.Project != "" {
				p := strings.TrimRight(strings.TrimSpace(seen.Project), "/\\")
				if i := strings.LastIndexAny(p, "/\\"); i >= 0 {
					p = p[i+1:]
				}
				if p != "" && p != "." && p != ".." && p != "~" {
					return p
				}
			}
		}
	}
	return ""
}

// ClassifyUnitSession deterministically classifies a unit's interaction SessionClass using universal structural
// features only (never hardcoded personal workspace names; v0.5 §1.3).
func ClassifyUnitSession(u Unit, st *store.State) entry.SessionClass {
	if IsScheduledUnit(u) {
		return entry.SessionScheduled
	}
	if raw := tagValue(u.Meta.Tags, "session_class:"); raw != "" {
		if cls, ok := entry.ParseSessionClass(raw); ok {
			return cls
		}
	}
	src := unitCode(&u)
	if src == entry.SrcAssistant {
		if len(u.Lines) > 0 {
			allCron := true
			for _, l := range u.Lines {
				body := strings.TrimPrefix(l.Body, relay.RelayedMark)
				if !IsCronOrScheduledPrompt(body) {
					allCron = false
					break
				}
			}
			if allCron {
				return entry.SessionScheduled
			}
		}
		return entry.SessionDirectHuman
	}
	if src == entry.SrcTools || u.Meta.Kind == "segments" {
		return entry.SessionCodingAgent
	}
	if src != entry.SrcAgent && u.Meta.Kind != "agent" {
		return ""
	}
	var seen *store.SeenSession
	if st != nil && st.SeenSessions != nil {
		if id, ok := strings.CutPrefix(u.Ref, srcs.KindAgents+"/"); ok {
			seen = st.SeenSessions[id]
		}
	}
	if hasTag(u.Meta.Tags, "by_persona") || (seen != nil && seen.ByPersona) {
		return entry.SessionDispatchedTask
	}
	if seen != nil && seen.SessionClass.Valid() {
		return seen.SessionClass
	}
	var (
		userTurns       int
		humanProseChars int
		foldCalls       int
		fileEdits       int
		metaDevHits     int
		metaDevEdited   bool
		hasBuildCmd     bool
		hasRelayed      bool
		firstPromptSeen bool
		firstDispatched bool
		totalUserLike   int
		scheduledLines  int
	)
	for _, l := range u.Lines {
		relayed := strings.HasPrefix(l.Body, relay.RelayedMark)
		rawBody := strings.TrimPrefix(l.Body, relay.RelayedMark)
		if relayed {
			hasRelayed = true
		}
		switch l.Speaker {
		case srcs.SpeakerPersona:
			totalUserLike++
			if !firstPromptSeen {
				firstPromptSeen = true
				firstDispatched = true
			}
			if IsCronOrScheduledPrompt(rawBody) {
				scheduledLines++
			}
			if unitMetaDevRe.MatchString(rawBody) {
				metaDevHits++
			}
		case srcs.SpeakerWork:
			if m := workCallsRe.FindStringSubmatch(rawBody); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil {
					foldCalls += n
				}
			}
			if strings.Contains(rawBody, "改了 ") {
				fileEdits++
				if unitMetaDevRe.MatchString(rawBody) {
					metaDevEdited = true
					metaDevHits++
				}
			}
		case norm.Me:
			totalUserLike++
			if !firstPromptSeen {
				firstPromptSeen = true
				if !relayed && (relay.Classify(rawBody) == relay.Persona || IsSupervisorForwardPrompt(rawBody)) {
					firstDispatched = true
				}
			}
			if IsCronOrScheduledPrompt(rawBody) {
				scheduledLines++
			}
			if unitMetaDevRe.MatchString(rawBody) {
				metaDevHits++
			}
			if !relayed && relay.Classify(rawBody) == relay.None && !IsSupervisorForwardPrompt(rawBody) {
				clean := relay.StripBoilerplate(rawBody)
				if clean != "" {
					userTurns++
					humanProseChars += utf8.RuneCountInString(clean)
					if unitBuildCmdRe.MatchString(clean) {
						hasBuildCmd = true
					}
				}
			}
		default:
			if unitMetaDevRe.MatchString(rawBody) {
				metaDevHits++
			}
			if unitBuildCmdRe.MatchString(rawBody) {
				hasBuildCmd = true
			}
		}
	}
	if totalUserLike > 0 && scheduledLines == totalUserLike {
		return entry.SessionScheduled
	}
	if firstDispatched {
		return entry.SessionDispatchedTask
	}
	if metaDevEdited || (metaDevHits > 0 && foldCalls >= 3) {
		return entry.SessionMetaDev
	}
	if !hasRelayed && userTurns >= 2 && fileEdits == 0 && !hasBuildCmd && float64(foldCalls)/float64(userTurns) < 1.5 {
		avgLen := float64(humanProseChars) / float64(userTurns)
		if avgLen >= 15 || (userTurns >= 3 && humanProseChars >= 30) {
			return entry.SessionDirectHuman
		}
	}
	return entry.SessionCodingAgent
}

// UnitSessionClass returns the effective SessionClass for u, nil-safe on u and st.
func UnitSessionClass(u *Unit, st *store.State) entry.SessionClass {
	if u == nil {
		return ""
	}
	return ClassifyUnitSession(*u, st)
}

// IsCronOrScheduledPrompt reports whether text is a T3 automated cron/scheduled/batch-patrol script prompt that
// must be stripped before triage and L0 extraction so it never pollutes workflow or persona entries.
func IsCronOrScheduledPrompt(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return false
	}
	if cronStrongRe.MatchString(t) {
		return true
	}
	signals := 0
	if cronFreqRe.MatchString(t) {
		signals++
	}
	if cronPipelineRe.MatchString(t) {
		signals++
	}
	if cronOutputRe.MatchString(t) {
		signals++
	}
	return signals >= 2
}

// IsScheduledUnit reports whether u is marked as a scheduled/cron automation session by its metadata or ref.
func IsScheduledUnit(u Unit) bool {
	kind := strings.ToLower(strings.TrimSpace(u.Meta.Kind))
	switch kind {
	case "scheduled", "cron", "cronjob", "automation":
		return true
	}
	ref := strings.ToLower(strings.TrimSpace(u.Ref))
	if strings.HasPrefix(ref, "cron/") || strings.HasPrefix(ref, "scheduled/") {
		return true
	}
	return scheduledMetaNameRe.MatchString(strings.TrimSpace(u.Meta.Name))
}

// PrecleanUnits deterministically strips Persona platform boilerplate, T3 cron/scheduled automation prompts, and
// multi-session repeated S3 dispatch templates from units before they reach triage or L0 extraction models
// (0.4.0 §1.2; unified design §1.3). Historical S3 templates from st.Entries (when st is non-nil) and same-day S3
// verbatim repeats (>=3 sessions) are both stripped; exit-side TemplateOnly filtering remains as a secondary backstop.
func PrecleanUnits(units []Unit, st *store.State) ([]Unit, PrecleanStats) {
	var stats PrecleanStats
	tpl := map[string]bool{}
	if st != nil && len(st.Entries) > 0 {
		maps.Copy(tpl, entry.TemplateQuotesWith(st.Entries, st.QuoteOf))
	}
	s3Batch := map[string][]string{}
	for _, u := range units {
		if u.Entity != srcs.KindAgents || IsScheduledUnit(u) {
			continue
		}
		for _, l := range u.Lines {
			if l.Speaker == srcs.SpeakerPersona || l.Speaker == norm.Me || l.Speaker == srcs.SpeakerTest {
				body := strings.TrimPrefix(l.Body, relay.RelayedMark)
				if clean := relay.StripBoilerplate(body); clean != "" {
					s3Batch[u.Ref] = append(s3Batch[u.Ref], clean)
				}
			}
		}
	}
	maps.Copy(tpl, entry.BatchTemplateLines(s3Batch))

	out := make([]Unit, 0, len(units))
	for _, u := range units {
		if IsScheduledUnit(u) {
			for _, l := range u.Lines {
				stats.LinesBefore++
				stats.BytesBefore += len(l.Body)
				stats.CronLines++
			}
			stats.CronUnitsDropped++
			continue
		}
		// Classify before stripping lines so stripping dispatch headers never promotes a dispatched session.
		sessionCls := ClassifyUnitSession(u, st)
		isS3 := u.Entity == srcs.KindAgents
		kept := make([]norm.Line, 0, len(u.Lines))
		unitCronStripped := 0
		for _, l := range u.Lines {
			stats.LinesBefore++
			stats.BytesBefore += len(l.Body)

			relayed := strings.HasPrefix(l.Body, relay.RelayedMark)
			rawBody := strings.TrimPrefix(l.Body, relay.RelayedMark)
			clean := relay.StripBoilerplate(rawBody)
			if clean == "" {
				stats.BoilerplateLines++
				continue
			}
			if IsSupervisorForwardPrompt(clean) {
				stats.SupervisorForwardLines++
				continue
			}
			if IsCronOrScheduledPrompt(clean) {
				stats.CronLines++
				unitCronStripped++
				continue
			}
			if isS3 && (l.Speaker == srcs.SpeakerPersona || l.Speaker == norm.Me || l.Speaker == srcs.SpeakerTest) {
				if entry.IsTemplateLine(clean, tpl) {
					stats.TemplateLines++
					continue
				}
			}
			if relayed {
				l.Body = relay.RelayedMark + clean
			} else {
				l.Body = clean
			}
			kept = append(kept, l)
			stats.LinesAfter++
			stats.BytesAfter += len(l.Body)
		}
		if len(kept) == 0 {
			if unitCronStripped > 0 {
				stats.CronUnitsDropped++
				continue
			}
			if isS3 {
				stats.S3UnitsDropped++
				continue
			}
		}
		u.Lines = kept
		setSessionClassTag(&u, sessionCls)
		out = append(out, u)
	}
	return out, stats
}
