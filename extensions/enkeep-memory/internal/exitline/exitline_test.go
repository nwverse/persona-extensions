package exitline

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func synthAboutGlobalEntry(id, body string) *entry.Entry {
	return &entry.Entry{
		ID:     id,
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.SelfReport,
		Choice: body,
		Count:  1,
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/garden-notes",
			Day:    "2026-11-10",
			N:      1,
		}},
	}
}

func synthProjectEntry(id, body, project, sit, exc string) *entry.Entry {
	return &entry.Entry{
		ID:        id,
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    body,
		Situation: sit,
		Exception: exc,
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeProject, Name: project}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/log-" + id,
			Day:          "2026-11-12",
			N:            1,
			Workspace:    project,
			SessionClass: entry.SessionDirectHuman,
		}},
	}
}

func synthUnstatedEntry(id, body, space, project, sit, exc string) *entry.Entry {
	return &entry.Entry{
		ID:        id,
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    body,
		Situation: sit,
		Exception: exc,
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/log-" + id,
			Day:          "2026-11-15",
			N:            1,
			Space:        space,
			Workspace:    project,
			SessionClass: entry.SessionCodingAgent,
		}},
	}
}

func TestFormatLinePartsAndOrder(t *testing.T) {
	e := synthUnstatedEntry(
		"garden-1",
		"浇水前先读湿度计刻度",
		"garden",
		"greenhouse-a",
		"晴天午后巡检时",
		"刚移栽的幼苗盆除外",
	)
	e.Leverage = &entry.Leverage{Horizon: entry.HorizonWeeks}
	e.Vt = &entry.ValidTime{F: "2026-11-20", T: "2026-12-31"}
	r := ReadingFromEntry(e, settle.ClaimsContext{})

	res := FormatLine(Item{
		ID:              e.ID,
		Prefix:          "[硬] ",
		Body:            e.Choice,
		Situation:       e.Situation,
		Exception:       e.Exception,
		ExceptionOrigin: "greenhouse-a",
		Poles: []Pole{
			{Context: "土壤干燥", Choice: "缓慢喷雾"},
			{Context: "土壤湿润", Choice: "暂停浇水"},
		},
		SideBySideNote: "花房备忘录另记：冬季改为隔日检查",
		Reading:        &r,
	}, Options{
		Now: "2026-12-01",
	})

	if res.Dropped {
		t.Fatalf("unexpected drop: %s", res.DropReason)
	}
	if !res.Cite {
		t.Fatalf("expected citation tail for unstated entry, got Text=%q", res.Text)
	}

	// Verify strict ordering: prefix -> body -> protected clauses -> citation tail at the very end.
	idxPrefix := strings.Index(res.Text, "[硬] ")
	idxBody := strings.Index(res.Text, "浇水前先读湿度计刻度")
	idxApplies := strings.Index(res.Text, "适用：")
	idxPoles := strings.Index(res.Text, "两端：土壤干燥时→缓慢喷雾；土壤湿润时→暂停浇水")
	idxExc := strings.Index(res.Text, "例外：刚移栽的幼苗盆除外〔此例外出自greenhouse-a〕")
	idxNote := strings.Index(res.Text, "并排：花房备忘录另记：冬季改为隔日检查")
	idxTail := strings.Index(res.Text, "〔出自")

	if idxPrefix != 0 || idxBody <= idxPrefix || idxApplies <= idxBody || idxPoles <= idxApplies ||
		idxExc <= idxPoles || idxNote <= idxExc || idxTail <= idxNote {
		t.Fatalf("parts out of order in %q", res.Text)
	}
	if !strings.HasSuffix(res.Text, "〕") {
		t.Fatalf("citation tail must be last in %q", res.Text)
	}
	if !strings.Contains(res.Text, "2026-11-20至2026-12-31前") {
		t.Fatalf("expected time window in %q", res.Text)
	}
	if !strings.Contains(res.Text, "短期（数周）") {
		t.Fatalf("expected rough horizon wording in %q", res.Text)
	}

	// English copy check.
	en := FormatLine(Item{
		ID:             "lib-1",
		Body:           "Sort returned books by call number",
		Situation:      "during evening shelving",
		Exception:      "oversize atlases go on the flat cart",
		SideBySideNote: "basement stacks keep periodicals separate",
		Reading:        &r,
	}, Options{
		Now:  "2026-12-01",
		Lang: "en",
	})
	if en.Dropped || !strings.Contains(en.Text, "Applies:") || !strings.Contains(en.Text, "Except:") ||
		!strings.Contains(en.Text, "Note:") || !strings.Contains(en.Text, " [From ") {
		t.Fatalf("unexpected en formatting: dropped=%v text=%q", en.Dropped, en.Text)
	}
}

func TestCitationTailOnlyForUnstated(t *testing.T) {
	globalEntry := synthAboutGlobalEntry("kitchen-global", "关火后顺手检查燃气阀")
	globalReading := ReadingFromEntry(globalEntry, settle.ClaimsContext{})

	limitedEntry := synthProjectEntry("kitchen-limited", "烘焙前称量面粉克数", "bakery", "制作法棍时", "")
	limitedReading := ReadingFromEntry(limitedEntry, settle.ClaimsContext{KnownProjects: []string{"bakery"}})

	unstatedEntry := synthUnstatedEntry("kitchen-unstated", "煮汤盖子留一条缝", "kitchen", "soup-pot", "", "")
	unstatedReading := ReadingFromEntry(unstatedEntry, settle.ClaimsContext{})

	patioSession := &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "kitchen", Project: "patio-grill"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}
	soupSession := &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "kitchen", Project: "soup-pot"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}
	bakerySession := &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Project: "bakery"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}

	// Unlimited ("everywhere") NEVER adds a citation tail (static or session-bound).
	for _, opts := range []Options{{Now: "2026-12-05"}, {Session: patioSession}} {
		got := FormatLine(Item{ID: globalEntry.ID, Body: globalEntry.Choice, Reading: &globalReading}, opts)
		if got.Dropped || got.Cite || strings.Contains(got.Text, "〔出自") {
			t.Fatalf("unlimited entry must never get citation tail: %+v", got)
		}
	}

	// Limited NEVER adds a citation tail; it states its place bound in the condition clause.
	for _, opts := range []Options{{Now: "2026-12-05"}, {Session: bakerySession}} {
		got := FormatLine(Item{ID: limitedEntry.ID, Body: limitedEntry.Choice, Situation: limitedEntry.Situation, Reading: &limitedReading}, opts)
		if got.Dropped || got.Cite || strings.Contains(got.Text, "〔出自") {
			t.Fatalf("limited entry must never get citation tail: %+v", got)
		}
		if !strings.Contains(got.Text, "仅限bakery") {
			t.Fatalf("expected place bound in condition clause: %q", got.Text)
		}
	}

	// Unstated adds a citation tail in static mode and at an unrelated session,
	// and suppresses the tail when evidenced at the current session.
	staticUnstated := FormatLine(Item{ID: unstatedEntry.ID, Body: unstatedEntry.Choice, Reading: &unstatedReading}, Options{Now: "2026-12-05"})
	if staticUnstated.Dropped || !staticUnstated.Cite || !strings.Contains(staticUnstated.Text, "〔出自") {
		t.Fatalf("static unstated entry must carry citation tail: %+v", staticUnstated)
	}
	elsewhereUnstated := FormatLine(Item{ID: unstatedEntry.ID, Body: unstatedEntry.Choice, Reading: &unstatedReading}, Options{Session: patioSession})
	if elsewhereUnstated.Dropped || !elsewhereUnstated.Cite || !strings.Contains(elsewhereUnstated.Text, "〔出自") {
		t.Fatalf("unstated entry outside its origin must carry citation tail: %+v", elsewhereUnstated)
	}
	hereUnstated := FormatLine(Item{ID: unstatedEntry.ID, Body: unstatedEntry.Choice, Reading: &unstatedReading}, Options{Session: soupSession})
	if hereUnstated.Dropped || hereUnstated.Cite || strings.Contains(hereUnstated.Text, "〔出自") {
		t.Fatalf("unstated entry evidenced at current session must suppress tail: %+v", hereUnstated)
	}
}

func TestBudgetTrimsTailFirstNeverTruncatesConditionOrException(t *testing.T) {
	c1 := settle.Citation{System: settle.SystemPersona, Place: settle.Place{System: settle.SystemPersona, Space: "library", Project: "east-wing"}, Day: "2026-11-01", Ref: "chats/east-1"}
	c2 := settle.Citation{System: settle.SystemPersona, Place: settle.Place{System: settle.SystemPersona, Space: "library", Project: "west-wing"}, Day: "2026-11-02", Ref: "chats/west-2"}

	item := Item{
		ID:                "lib-budget",
		Body:              "借阅登记表按索书号升序排列",
		Situation:         "闭馆前盘点借还柜台时",
		Exception:         "古籍善本室单独手写登记簿",
		SideBySideNote:    "期刊阅览室周末不并入总表",
		UnstatedCitations: []settle.Citation{c1, c2},
	}

	full := FormatLine(item, Options{})
	if full.Dropped || !full.Cite {
		t.Fatalf("expected full line with tail: %+v", full)
	}
	tailIdx := strings.Index(full.Text, "〔出自")
	if tailIdx <= 0 {
		t.Fatalf("missing citation tail in %q", full.Text)
	}
	core := full.Text[:tailIdx]

	// 1. Budget smaller than full line but large enough for core + 1 complete citation -> tail trimmed first.
	oneCiteTail := formatCitationTail([]string{renderCitationParts([]settle.Citation{c1, c2})[0]}, true, "zh")
	trimCap := len(core) + len(oneCiteTail) + 2
	trimmed, statsTrim := FormatLines([]Item{item}, Options{MaxBytes: trimCap})
	if len(trimmed) != 1 || trimmed[0].Dropped || !trimmed[0].TailTrimmed || trimmed[0].TailDropped {
		t.Fatalf("expected tail-trimmed line: res=%+v stats=%+v", trimmed, statsTrim)
	}
	if !strings.HasPrefix(trimmed[0].Text, core) {
		t.Fatalf("core was altered during tail trim: got=%q want prefix=%q", trimmed[0].Text, core)
	}
	if len(trimmed[0].Text) > trimCap {
		t.Fatalf("trimmed line exceeded MaxBytes (%d > %d): %q", len(trimmed[0].Text), trimCap, trimmed[0].Text)
	}
	if statsTrim.TailTrimmed != 1 || statsTrim.OverBudgetDropped != 0 {
		t.Fatalf("unexpected trim audit stats: %+v", statsTrim)
	}

	// 2. Budget fits core alone (not even one complete citation) -> tail dropped, core untouched.
	dropTailCap := len(core) + 4
	droppedTail, statsDropTail := FormatLines([]Item{item}, Options{MaxBytes: dropTailCap})
	if len(droppedTail) != 1 || droppedTail[0].Dropped || !droppedTail[0].TailDropped {
		t.Fatalf("expected tail-dropped line: res=%+v stats=%+v", droppedTail, statsDropTail)
	}
	if droppedTail[0].Text != core {
		t.Fatalf("core must remain intact when tail drops: got=%q want=%q", droppedTail[0].Text, core)
	}
	if statsDropTail.TailDropped != 1 || statsDropTail.OverBudgetDropped != 0 {
		t.Fatalf("unexpected tail-drop audit stats: %+v", statsDropTail)
	}

	// 3. Budget smaller than core -> NEVER truncate condition/exception; omit whole line and count for exit audit.
	overCap := len(core) - 1
	omitted, statsOver := FormatLines([]Item{item}, Options{MaxBytes: overCap})
	if len(omitted) != 1 || !omitted[0].Dropped || omitted[0].DropReason != DropOverBudget || omitted[0].Text != "" {
		t.Fatalf("over-budget core must omit whole line: res=%+v", omitted)
	}
	if statsOver.OverBudgetDropped != 1 || statsOver.Emitted != 0 {
		t.Fatalf("expected OverBudgetDropped=1 Emitted=0, got %+v", statsOver)
	}
	if len(statsOver.DroppedIDs) != 1 || statsOver.DroppedIDs[0] != "lib-budget" {
		t.Fatalf("expected DroppedIDs=[lib-budget], got %v", statsOver.DroppedIDs)
	}
}

func TestSameBodyMergeSuppressesTailWhenAnyActiveNeedsNoCite(t *testing.T) {
	// Case A: Unlimited + Unstated with same normalized body (different trailing punctuation / tag) -> 1 line, NO tail.
	globalE := synthAboutGlobalEntry("g-1", "浇花后擦干窗台水渍。")
	globalR := ReadingFromEntry(globalE, settle.ClaimsContext{})
	unstatedE := synthUnstatedEntry("u-1", "浇花后擦干窗台水渍", "garden", "balcony", "", "")
	unstatedR := ReadingFromEntry(unstatedE, settle.ClaimsContext{})

	mergedA, statsA := FormatLines([]Item{
		{ID: unstatedE.ID, Body: unstatedE.Choice, Reading: &unstatedR},
		{ID: globalE.ID, Prefix: "[硬] ", Body: globalE.Choice, Reading: &globalR},
	}, Options{Now: "2026-12-05"})
	if len(mergedA) != 1 || mergedA[0].Dropped {
		t.Fatalf("expected 1 merged line, got %+v", mergedA)
	}
	if mergedA[0].Cite || strings.Contains(mergedA[0].Text, "〔出自") {
		t.Fatalf("merged line with unlimited member must not carry citation tail: %+v", mergedA[0])
	}
	if !strings.HasPrefix(mergedA[0].Text, "[硬] ") {
		t.Fatalf("expected higher-priority prefix preserved: %q", mergedA[0].Text)
	}
	if statsA.MergedGroups != 1 || statsA.MergedItems != 2 {
		t.Fatalf("unexpected merge stats: %+v", statsA)
	}

	// Case B: Limited(greenhouse) + Unstated(shed) with same body, checked across three sessions.
	limE := synthProjectEntry("lim-1", "种子袋开封后标上日期", "greenhouse", "播种育苗时", "")
	limR := ReadingFromEntry(limE, settle.ClaimsContext{KnownProjects: []string{"greenhouse"}})
	unE := synthUnstatedEntry("un-1", "种子袋开封后标上日期", "garden", "shed", "整理工具架时", "")
	unR := ReadingFromEntry(unE, settle.ClaimsContext{})
	pair := []Item{
		{ID: limE.ID, Body: limE.Choice, Situation: limE.Situation, Reading: &limR},
		{ID: unE.ID, Body: unE.Choice, Situation: unE.Situation, Reading: &unR},
	}

	// At greenhouse: limited item is active and needs no cite -> merged line has NO tail, both conditions side-by-side.
	atGH, _ := FormatLines(pair, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "garden", Project: "greenhouse"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if len(atGH) != 1 || atGH[0].Dropped || atGH[0].Cite || strings.Contains(atGH[0].Text, "〔出自") {
		t.Fatalf("at greenhouse: expected merged line without tail, got %+v", atGH)
	}
	if !strings.Contains(atGH[0].Text, "播种育苗时") || !strings.Contains(atGH[0].Text, "整理工具架时") {
		t.Fatalf("at greenhouse: expected both active conditions side-by-side, got %q", atGH[0].Text)
	}

	// At patio (unrelated): limited item is hidden; only unstated(shed) is active -> carries shed citation tail!
	atPatio, _ := FormatLines(pair, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "garden", Project: "patio"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if len(atPatio) != 1 || atPatio[0].Dropped || !atPatio[0].Cite || !strings.Contains(atPatio[0].Text, "shed") {
		t.Fatalf("at patio: expected shed citation tail, got %+v", atPatio)
	}
	if strings.Contains(atPatio[0].Text, "播种育苗时") {
		t.Fatalf("at patio: hidden greenhouse condition must not appear: %q", atPatio[0].Text)
	}

	// At shed: limited item is hidden; unstated(shed) is evidenced here -> NO citation tail!
	atShed, _ := FormatLines(pair, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "garden", Project: "shed"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if len(atShed) != 1 || atShed[0].Dropped || atShed[0].Cite || strings.Contains(atShed[0].Text, "〔出自") {
		t.Fatalf("at shed: evidenced unstated item must suppress tail, got %+v", atShed)
	}

	// Case C: Two unstated items both needing citations -> merged into 1 line with unioned citations.
	uA := synthUnstatedEntry("ov-a", "烤箱预热十分钟", "kitchen", "oven-east", "", "")
	uB := synthUnstatedEntry("ov-b", "烤箱预热十分钟", "kitchen", "oven-west", "", "")
	rA, rB := ReadingFromEntry(uA, settle.ClaimsContext{}), ReadingFromEntry(uB, settle.ClaimsContext{})
	mergedC, _ := FormatLines([]Item{
		{ID: uA.ID, Body: uA.Choice, Reading: &rA},
		{ID: uB.ID, Body: uB.Choice, Reading: &rB},
	}, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Space: "kitchen", Project: "pantry"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if len(mergedC) != 1 || !mergedC[0].Cite || !strings.Contains(mergedC[0].Text, "oven-east") || !strings.Contains(mergedC[0].Text, "oven-west") {
		t.Fatalf("expected unioned citation tail for two unstated items, got %+v", mergedC)
	}
}

func TestSameBodyMergeKeepsDifferingConditionsSideBySide(t *testing.T) {
	e1 := synthProjectEntry("tea-1", "先测水温再冲泡茶叶", "tearoom", "冲泡绿茶时", "冷泡茶除外")
	e2 := synthProjectEntry("tea-2", "先测水温再冲泡茶叶", "pavilion", "冲泡岩茶时", "煮老茶除外")
	ctx := settle.ClaimsContext{KnownProjects: []string{"tearoom", "pavilion"}}
	r1, r2 := ReadingFromEntry(e1, ctx), ReadingFromEntry(e2, ctx)

	out, stats := FormatLines([]Item{
		{ID: e1.ID, Body: e1.Choice, Situation: e1.Situation, Exception: e1.Exception, Reading: &r1},
		{ID: e2.ID, Body: e2.Choice, Situation: e2.Situation, Exception: e2.Exception, Reading: &r2},
	}, Options{
		Session: &settle.SessionFacts{
			Place:            settle.Place{System: settle.SystemPersona},
			MainConversation: true,
			Actor:            settle.ActorMain,
			Now:              "2026-12-05",
		},
	})

	if len(out) != 1 || out[0].Dropped || out[0].Cite {
		t.Fatalf("expected 1 merged line without tail, got %+v", out)
	}
	if stats.MergedGroups != 1 || stats.Emitted != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	line := out[0].Text
	for _, want := range []string{"先测水温再冲泡茶叶", "仅限tearoom", "冲泡绿茶时", "冷泡茶除外", "仅限pavilion", "冲泡岩茶时", "煮老茶除外", " ｜ "} {
		if !strings.Contains(line, want) {
			t.Fatalf("merged side-by-side line missing %q: %q", want, line)
		}
	}
}

func TestMultiGroupClaimsReadingAdapterAndDirectClaims(t *testing.T) {
	ev := []entry.Evidence{
		{Source: entry.SrcAssistant, Ref: "chats/g1", Day: "2026-11-10", N: 1, Workspace: "greenhouse", SessionClass: entry.SessionDirectHuman},
		{Source: entry.SrcAssistant, Ref: "chats/g2", Day: "2026-11-12", N: 1, Workspace: "nursery", SessionClass: entry.SessionCodingAgent},
	}
	e := &entry.Entry{
		ID:       "multi-1",
		Facet:    entry.Workflow,
		Status:   entry.Stable,
		Origin:   entry.Behavior,
		Choice:   "阴雨天调低滴灌流量",
		Count:    2,
		Evidence: ev,
	}

	// Build a two-group persisted Claims store: group 1 limited to greenhouse (deadline 2026-12-20),
	// group 2 unstated from nursery (deadline 2026-12-31).
	claims := entry.NewClaims()
	obs1, err := entry.NewClaimObs(
		entry.ClaimKey{
			Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "greenhouse"}},
			Ss: entry.ClaimStated,
			D:  true,
			T:  &entry.ClaimTime{U: "2026-12-20"},
			C:  entry.ClaimCond("连阴超过两天时", ""),
		},
		"连阴超过两天时", "", "chats/g1", "2026-11-10", false,
		[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: "greenhouse", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
	)
	if err != nil {
		t.Fatalf("NewClaimObs 1: %v", err)
	}
	if _, err := claims.Observe(obs1); err != nil {
		t.Fatalf("Observe 1: %v", err)
	}
	obs2, err := entry.NewClaimObs(
		entry.ClaimKey{
			Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}},
			Ss: entry.ClaimDefaulted,
			T:  &entry.ClaimTime{U: "2026-12-31"},
			C:  entry.ClaimCond("湿度高于八成时", "育苗箱除外"),
		},
		"湿度高于八成时", "育苗箱除外", "chats/g2", "2026-11-12", false,
		[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: "nursery", Cls: string(entry.SessionCodingAgent), Ro: "user"}},
	)
	if err != nil {
		t.Fatalf("NewClaimObs 2: %v", err)
	}
	if _, err := claims.Observe(obs2); err != nil {
		t.Fatalf("Observe 2: %v", err)
	}
	claims.SetSeen(ev)

	ctx := settle.ClaimsContext{KnownProjects: []string{"greenhouse"}}

	// Legacy adapter (c=nil) records Fallback="absent".
	legacyR := ReadingFromEntry(e, ctx)
	if legacyR.Fallback != entry.ClaimsUnreadableAbsent {
		t.Fatalf("expected legacy fallback absent, got %q", legacyR.Fallback)
	}

	// Direct claims reading (c=claims) has zero fallback and preserves both groups' conditions side-by-side.
	directR := ReadingFromEntryWithClaims(e, claims, ctx)
	if directR.Fallback != "" || len(directR.Groups) != 2 {
		t.Fatalf("expected 2 direct groups with empty fallback, got fallback=%q groups=%d", directR.Fallback, len(directR.Groups))
	}

	staticLine := FormatLine(Item{ID: e.ID, Body: e.Choice, Reading: &directR}, Options{Now: "2026-12-05"})
	if staticLine.Dropped || !staticLine.Cite {
		t.Fatalf("expected static line with unstated citation tail: %+v", staticLine)
	}
	for _, want := range []string{"仅限greenhouse", "截至2026-12-20前", "连阴超过两天时", "截至2026-12-31前", "湿度高于八成时", "育苗箱除外", "nursery"} {
		if !strings.Contains(staticLine.Text, want) {
			t.Fatalf("multi-group line missing %q: %q", want, staticLine.Text)
		}
	}
	if strings.Contains(staticLine.Text, "\x00") {
		t.Fatalf("internal sentinel leaked into formatted line: %q", staticLine.Text)
	}

	// At greenhouse session, the limited group counts (!Cite), suppressing the unstated group's citation tail!
	atGH := FormatLine(Item{ID: e.ID, Body: e.Choice, Reading: &directR}, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Project: "greenhouse"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if atGH.Dropped || atGH.Cite || strings.Contains(atGH.Text, "〔出自") {
		t.Fatalf("at greenhouse, limited group should suppress citation tail: %+v", atGH)
	}
}

func TestExpiredAndExcludedHidden(t *testing.T) {
	exp := synthAboutGlobalEntry("exp-1", "秋收前清理晒场排水沟")
	exp.Vt = &entry.ValidTime{F: "2026-09-01", T: "2026-10-01"}
	expR := ReadingFromEntry(exp, settle.ClaimsContext{})

	res, stats := FormatLines([]Item{{ID: exp.ID, Body: exp.Choice, Reading: &expR}}, Options{Now: "2026-12-05"})
	if len(res) != 1 || !res[0].Dropped || res[0].DropReason != string(settle.HideExpired) || stats.Hidden != 1 {
		t.Fatalf("expired item should be hidden: res=%+v stats=%+v", res, stats)
	}

	// Place-excluded by user correction.
	corr := settle.ClaimsCorrection{
		Event: settle.ApplicabilityCorrection{
			ID:    "c-1",
			Type:  settle.ApplicabilityNotHere,
			Place: &settle.Place{System: settle.SystemPersona, Project: "shed"},
			At:    "2026-12-01",
		},
	}
	exE := synthAboutGlobalEntry("ex-1", "工具用完挂回墙板")
	exR := ReadingFromEntry(exE, settle.ClaimsContext{Corrections: []settle.ClaimsCorrection{corr}})
	atShed := FormatLine(Item{ID: exE.ID, Body: exE.Choice, Reading: &exR}, Options{Session: &settle.SessionFacts{
		Place: settle.Place{System: settle.SystemPersona, Project: "shed"},
		Actor: settle.ActorWorker,
		Now:   "2026-12-05",
	}})
	if !atShed.Dropped || atShed.DropReason != string(settle.HidePlaceCorrected) {
		t.Fatalf("corrected-out item should be hidden at shed: %+v", atShed)
	}
}

func TestReadingFromEntriesUsesReadClaimsMembers(t *testing.T) {
	aboutE := synthAboutGlobalEntry("m-about", "温室夜间保持通风口半开")
	projE := synthProjectEntry("m-proj", "温室夜间保持通风口半开", "greenhouse", "秋季晴夜时", "")
	ctx := settle.ClaimsContext{KnownProjects: []string{"greenhouse"}}

	// ClaimsContextForEntry must not auto-populate PersonFact.
	coreE := &entry.Entry{
		ID:          "pf-1",
		Facet:       entry.Persona,
		MemoryClass: entry.ClassCoreProfile,
		Status:      entry.Stable,
		Origin:      entry.Behavior,
		Choice:      "常备备用温室钥匙",
		Count:       1,
	}
	if gotCtx := ClaimsContextForEntry(coreE, settle.ClaimsContext{}); gotCtx.PersonFact {
		t.Fatalf("ClaimsContextForEntry must not compute PersonFact, got true")
	}

	got := ReadingFromEntries("combo", []*entry.Entry{aboutE, projE}, ctx)
	want := settle.ReadClaimsMembers([]settle.ClaimsMember{
		{Entry: aboutE, Born: entry.ClaimBirthChannel(aboutE)},
		{Entry: projE, Born: entry.ClaimBirthChannel(projE)},
	}, settle.ClaimsContext{ID: "combo", KnownProjects: []string{"greenhouse"}})

	if len(got.Groups) != len(want.Groups) || len(got.Groups) != 2 {
		t.Fatalf("ReadingFromEntries groups mismatch: got=%d want=%d", len(got.Groups), len(want.Groups))
	}
	for i := range want.Groups {
		if got.Groups[i].App.Place.Value != want.Groups[i].App.Place.Value {
			t.Fatalf("group %d place mismatch: got=%s want=%s", i, got.Groups[i].App.Place.Value, want.Groups[i].App.Place.Value)
		}
	}
}

func TestSameBodyMergeRespectsLaneAndStrongestIdentity(t *testing.T) {
	// Verify canonical IdentityStronger ordering: Hard > Guardrail > Normal; Active > Proposed.
	hard := Identity{Tier: IdentityHard, Status: StatusActive}
	guard := Identity{Tier: IdentityGuardrail, Status: StatusActive}
	normalActive := Identity{Tier: IdentityNormal, Status: StatusActive}
	normalProposed := Identity{Tier: IdentityNormal, Status: StatusProposed}
	if !IdentityStronger(hard, guard) || !IdentityStronger(guard, normalActive) || !IdentityStronger(normalActive, normalProposed) {
		t.Fatalf("IdentityStronger ordering broken")
	}

	// 1. Different lanes with identical body must NOT merge.
	diffLane, statsDiff := FormatLines([]Item{
		{ID: "c-1", Lane: "contract", Identity: hard, Prefix: "[硬] ", Body: "离开花房前关闭滴灌总阀"},
		{ID: "p-1", Lane: "principle", Identity: normalActive, Prefix: "[原] ", Body: "离开花房前关闭滴灌总阀"},
	}, Options{})
	if len(diffLane) != 2 || statsDiff.MergedGroups != 0 {
		t.Fatalf("different lanes must not merge: len=%d stats=%+v", len(diffLane), statsDiff)
	}

	// 2. Same lane: normal item listed before Hard item -> Hard wins primary and keeps [硬] prefix.
	sameHard, statsHard := FormatLines([]Item{
		{ID: "n-1", Lane: "contract", Identity: normalActive, Body: "离开花房前关闭滴灌总阀", Situation: "冬季巡检时"},
		{ID: "h-1", Lane: "contract", Identity: hard, Prefix: "[硬] ", Body: "离开花房前关闭滴灌总阀", Exception: "自动喷淋测试除外"},
	}, Options{})
	if len(sameHard) != 1 || statsHard.MergedGroups != 1 {
		t.Fatalf("expected same-lane merge: len=%d stats=%+v", len(sameHard), statsHard)
	}
	if sameHard[0].ID != "h-1" || sameHard[0].Identity.Tier != IdentityHard || !strings.HasPrefix(sameHard[0].Text, "[硬] ") {
		t.Fatalf("hard rule must win primary identity and prefix: %+v", sameHard[0])
	}

	// 3. Same lane: Proposed listed before Active -> Active wins primary.
	sameStatus, _ := FormatLines([]Item{
		{ID: "prop-1", Lane: "rule", Identity: normalProposed, Body: "图书归还先消磁再上架"},
		{ID: "act-1", Lane: "rule", Identity: normalActive, Body: "图书归还先消磁再上架"},
	}, Options{})
	if len(sameStatus) != 1 || sameStatus[0].ID != "act-1" || sameStatus[0].Identity.Status != StatusActive {
		t.Fatalf("active rule must beat proposed on merge: %+v", sameStatus)
	}
}

func TestUnknownReadingDoesNotSuppressCitationTail(t *testing.T) {
	unstatedE := synthUnstatedEntry("u-kitchen", "烤盘出炉先置冷却架五分钟", "kitchen", "bakery-east", "", "")
	unstatedR := ReadingFromEntry(unstatedE, settle.ClaimsContext{})

	// Item with nil Reading and no UnstatedCitations must NOT suppress the citation tail of its same-body peer.
	out, _ := FormatLines([]Item{
		{ID: "unknown-1", Lane: "rule", Body: "烤盘出炉先置冷却架五分钟"},
		{ID: "u-kitchen", Lane: "rule", Body: "烤盘出炉先置冷却架五分钟", Reading: &unstatedR},
	}, Options{Now: "2026-12-05"})
	if len(out) != 1 || out[0].Dropped {
		t.Fatalf("expected 1 merged line, got %+v", out)
	}
	if !out[0].Cite || !strings.Contains(out[0].Text, "〔出自") || !strings.Contains(out[0].Text, "bakery-east") {
		t.Fatalf("item without reading must not suppress peer citation tail: %+v", out[0])
	}
}

func TestExceptionDedupNeverDropsUnrelatedCueOverlap(t *testing.T) {
	// Counterexample: body contains cue "除非" and substring "夜间", but "夜间" does NOT follow "除非".
	// The exception "夜间" must NOT be suppressed.
	res1 := FormatLine(Item{
		ID:        "exc-counterexample",
		Body:      "除非霜冻，不在夜间打开温室顶窗",
		Exception: "夜间",
	}, Options{})
	if !strings.Contains(res1.Text, "例外：夜间") {
		t.Fatalf("unrelated cue+substring overlap must not drop exception: %q", res1.Text)
	}

	// Partial match directly after cue without clause boundary must also be kept.
	res2 := FormatLine(Item{
		ID:        "exc-partial",
		Body:      "除非夜间结霜，才开启暖风机",
		Exception: "夜间",
	}, Options{})
	if !strings.Contains(res2.Text, "例外：夜间") {
		t.Fatalf("non-boundary match after cue must not drop exception: %q", res2.Text)
	}

	// Exact exception immediately following cue and ending on clause boundary is safely deduped.
	res3 := FormatLine(Item{
		ID:        "exc-exact-cue",
		Body:      "浇水前先查湿度计（例外：幼苗盆除外）",
		Exception: "幼苗盆除外",
	}, Options{})
	if strings.Count(res3.Text, "幼苗盆除外") != 1 {
		t.Fatalf("exact exception following cue should not duplicate: %q", res3.Text)
	}

	// Whole-sentence equality is safely deduped.
	res4 := FormatLine(Item{
		ID:        "exc-whole",
		Body:      "幼苗盆除外",
		Exception: "幼苗盆除外",
	}, Options{})
	if strings.Contains(res4.Text, "例外：") {
		t.Fatalf("whole-sentence equal exception should not duplicate: %q", res4.Text)
	}
}

func TestHumanScopeLabelStripsInternalPrefixes(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"global", ""},
		{"GLOBAL", ""},
		{"project:orchard-east", "orchard-east"},
		{"PROJECT:Bakery", "Bakery"},
		{"runtime:greenhouse-cli", "greenhouse-cli"},
		{"space:library", "library"},
		{"system:persona", "persona"},
		{"task:pruning-check", "pruning-check"},
		{"workspace:west-wing", "west-wing"},
		{"scene:tea-room", "tea-room"},
		{"project:", ""},
		{"project:global", ""},
		{"温室北翼", "温室北翼"},
	}
	for _, tc := range cases {
		if got := HumanScopeLabel(tc.in); got != tc.want {
			t.Fatalf("HumanScopeLabel(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
