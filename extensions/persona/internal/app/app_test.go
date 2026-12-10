package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/persona/internal/cards"
	"github.com/nwverse/persona-extensions/extensions/persona/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestConformance(t *testing.T) {
	m := manifestBytes(t)
	exttest.Check(t, m, exttest.Serve(t, Program("0.1.0", m, New(nil))))
}

// TestMCPToolsConformance holds the tools to exttest.CheckMCPTools's rules on a host that has data to answer the
// hub reads the tools make (CheckMCPTools's own host answers them with nothing, which the schemas refuse): an
// unknown tool is no_contribution; every read tool answers {} with a result or a coded refusal; describe and do are
// refused for read tools.
func TestMCPToolsConformance(t *testing.T) {
	s := start(t, newWorld(t))
	codeOf := func(err error) string {
		var e *ext.Error
		if errors.As(err, &e) {
			return e.Code
		}
		return ""
	}
	if err := s.h.Call("mcp_tools.call", wire.MCPToolCallParams{Contribution: "no_such_tool"}, nil); codeOf(err) != wire.ErrorCodeNoContribution {
		t.Errorf("unknown tool: %v", err)
	}
	for _, tool := range []string{ToolGet, ToolScan, ToolPreview, ToolSave, ToolProposals} {
		var res wire.MCPToolCallResult
		err := s.h.Call("mcp_tools.call", wire.MCPToolCallParams{Contribution: wire.MCPToolName(tool), Args: wire.MCPToolArguments(json.RawMessage(`{}`))}, &res)
		if err != nil {
			if c := codeOf(err); c == "" || c == wire.ErrorCodeUnknownMethod || c == wire.ErrorCodeNoContribution {
				t.Errorf("%s {}: a refusal needs its own code: %v", tool, err)
			}
		} else if strings.TrimSpace(res.Text) == "" {
			t.Errorf("%s {}: empty answer", tool)
		}
		if err := s.h.Call("mcp_tools.describe", wire.MCPToolCallParams{Contribution: wire.MCPToolName(tool)}, nil); codeOf(err) != "unsupported" {
			t.Errorf("%s is a read tool: describe answers %v", tool, err)
		}
	}
}

func TestManifest(t *testing.T) {
	var m struct {
		ID          string `json:"id"`
		Permissions struct {
			Hub []string `json:"hub"`
		} `json:"permissions"`
		Contributes struct {
			MCPTools []struct {
				ID     string `json:"id"`
				Access string `json:"access"`
			} `json:"mcp_tools"`
			Skills    []struct{ Dir string } `json:"skills"`
			Schedules []struct{ ID string }  `json:"schedules"`
			UI        []struct {
				ID, Placement string
			} `json:"ui"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(manifestBytes(t), &m); err != nil {
		t.Fatal(err)
	}
	want := []string{"assistant.read", "kb.read", "sent.read", "assistant.memory.read", "models", "style.read", "style.write"}
	if !slices.Equal(m.Permissions.Hub, want) {
		t.Errorf("scopes %v, want %v", m.Permissions.Hub, want)
	}
	var tools []string
	for _, tl := range m.Contributes.MCPTools {
		tools = append(tools, tl.ID)
		if tl.Access != "read" {
			t.Errorf("%s is %s: every write goes through the hub's own phone confirmation, not a second card", tl.ID, tl.Access)
		}
	}
	if !slices.Equal(tools, []string{ToolGet, ToolScan, ToolPreview, ToolSave, ToolProposals}) {
		t.Errorf("tools %v", tools)
	}
	if len(m.Contributes.UI) != 1 || m.Contributes.UI[0].Placement != "extension_page" || m.Contributes.UI[0].ID != Page {
		t.Errorf("one read-only extension page: %+v", m.Contributes.UI)
	}
	if len(m.Contributes.Schedules) != 1 || m.Contributes.Schedules[0].ID != WeeklyJob {
		t.Errorf("one weekly job: %+v", m.Contributes.Schedules)
	}
	skill, err := os.ReadFile(filepath.Join("..", "..", m.Contributes.Skills[0].Dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if !strings.Contains(string(skill), tool) {
			t.Errorf("the skill never mentions %s", tool)
		}
	}
	// Every language's l10n translates every tool, the page, the job and the settings.
	for _, lang := range []string{"en", "ja", "zh-Hans"} {
		var l struct {
			Name          string                       `json:"name"`
			Description   string                       `json:"description"`
			MCPTools      map[string]map[string]string `json:"mcp_tools"`
			UI            map[string]string            `json:"ui"`
			Schedules     map[string]string            `json:"schedules"`
			Configuration map[string]map[string]string `json:"configuration"`
		}
		raw, err := os.ReadFile(filepath.Join("..", "..", "l10n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatalf("%s: %v", lang, err)
		}
		if l.Name == "" || l.Description == "" || l.UI[Page] == "" || l.Schedules[WeeklyJob] == "" {
			t.Errorf("%s: name, description, page or job missing", lang)
		}
		for _, tool := range tools {
			if l.MCPTools[tool]["description"] == "" {
				t.Errorf("%s: %s untranslated", lang, tool)
			}
		}
		for _, k := range []string{"months", "read_chats", "max_chats", "max_batches", "cheap_models", "strong_models"} {
			if l.Configuration[k]["title"] == "" {
				t.Errorf("%s: setting %s untranslated", lang, k)
			}
		}
		if strings.Contains(string(raw), "http") {
			t.Errorf("%s: a link makes the hub drop the file", lang)
		}
	}
}

// scanned is a started program that has drafted both cards from the invented history.
func scanned(t *testing.T) *started {
	t.Helper()
	s := start(t, newWorld(t))
	text := s.call(t, ToolScan, map[string]any{"action": "start"})
	if !strings.Contains(text, "对我") || !strings.Contains(text, "我的语气") {
		t.Fatalf("the scan answers with both drafts:\n%s", text)
	}
	return s
}

func TestScanDraftsBothCardsWithEvidence(t *testing.T) {
	s := scanned(t)
	var toMe, mine cards.Draft
	s.load(t, store.Card(cards.ToOwner), &toMe)
	s.load(t, store.Card(cards.AsOwner), &mine)

	rules := map[string]cards.Rule{}
	for _, r := range toMe.Rules {
		rules[r.Text] = r
	}
	if _, ok := rules["不要用表格"]; !ok {
		t.Errorf("an explicit long-term instruction is a rule: %+v", toMe.Rules)
	}
	if _, ok := rules["回答短一点，先说结论"]; !ok {
		t.Errorf("corrections on two days are a rule: %+v", toMe.Rules)
	}
	if _, ok := rules["报错先说结论"]; !ok {
		t.Errorf("the owner's own words of a message with a paste count: %+v", toMe.Rules)
	}
	watching := map[string]string{}
	for _, w := range toMe.Watching {
		watching[w.Text] = w.Why
	}
	if watching["别说废话"] != "one_day_emotional" {
		t.Errorf("a one-day emotional statement waits on the watching list: %+v", toMe.Watching)
	}
	for _, d := range []cards.Draft{toMe, mine} {
		if len(d.Rules) > cards.MaxRules {
			t.Errorf("%s: %d rules", d.Key, len(d.Rules))
		}
		for _, r := range d.Rules {
			if len(r.Quotes) < 1 || len(r.Quotes) > cards.MaxQuotes {
				t.Errorf("%s %q: %d quotes", d.Key, r.Text, len(r.Quotes))
			}
			for _, q := range r.Quotes {
				if utf8.RuneCountInString(q.Text) > cards.MaxQuoteRunes || q.Date == "" || q.Source == "" {
					t.Errorf("%s %q: quote %+v", d.Key, r.Text, q)
				}
			}
		}
	}
	if len(toMe.Questions)+len(mine.Questions) > cards.MaxQuestions {
		t.Errorf("at most 3 questions: %d + %d", len(toMe.Questions), len(mine.Questions))
	}

	// "My voice": quotes only from real lines, examples never copied, the outward baseline carried.
	var mineRules []string
	for _, r := range mine.Rules {
		mineRules = append(mineRules, r.Text)
		if !strings.HasPrefix(r.Quotes[0].Source, "chat:") {
			t.Errorf("source type of %q: %s", r.Text, r.Quotes[0].Source)
		}
	}
	if !slices.Contains(mineRules, "熟人面前句尾带“哈”") || !slices.Contains(mineRules, "句子短，常不加标点，用空格断开") {
		t.Errorf("verified traits are rules: %v", mineRules)
	}
	if slices.Contains(mineRules, "爱用感叹号表达热情") {
		t.Error("a trait whose quote is not in the owner's lines is no rule")
	}
	short := rulesByText(mine.Rules)["句子短，常不加标点，用空格断开"]
	if short.Days != 2 || short.Strength != "repeated" {
		t.Errorf("counted by day: %+v", short)
	}
	for _, e := range mine.Examples {
		if strings.Contains(e.Text, "登录联调完了") {
			t.Errorf("an example that copies the owner's line is refused: %q", e.Text)
		}
	}
	if !mine.Baseline || !strings.Contains(mine.Text(), "对外写法底线") || !strings.Contains(mine.Text(), "不加解释性或客套的尾巴") {
		t.Errorf("my voice carries the outward baseline:\n%s", mine.Text())
	}
	// About one line in ten is held out of the drafting for the blind test, the same every run.
	var hold holdout
	s.load(t, store.Holdout, &hold)
	if len(hold.Lines) != 1 || hold.Lines[0].Text != "看了 有两处要改 我晚点标出来" || hold.Lines[0].Prev == "" {
		t.Errorf("held out: %+v", hold.Lines)
	}
	if strings.Contains(s.file(t, store.Evidence(cards.AsOwner)), "有两处要改") || strings.Contains(s.w.modelInputs(), "有两处要改") {
		t.Error("a held-out line takes no part in the drafting")
	}
	if mine.DefaultUse != "outward" || toMe.DefaultUse != "owner" || toMe.Source != "from_history" {
		t.Errorf("default uses and source: %q %q %q", toMe.DefaultUse, mine.DefaultUse, toMe.Source)
	}
}

func rulesByText(rs []cards.Rule) map[string]cards.Rule {
	out := map[string]cards.Rule{}
	for _, r := range rs {
		out[r.Text] = r
	}
	return out
}

// Nothing the owner did not type, and no fact, reaches a model, a draft, the evidence or the held-out lines.
func TestScanTakesStyleOnlyFromTheOwnersOwnWords(t *testing.T) {
	s := scanned(t)
	excluded := []string{voiceText, pastedPart, "以后注意：", aiLine, aiEdited, footerLine, forwardLine, voiceMsgLine, noProvLine, agentConvMsg}
	// What the owner said goes to the models as "said" (classify), statements (group) and lines (voice); Persona's
	// own previous reply goes along only as context ("prev"), as the design's prompt has it.
	inputs := s.w.ownerInputs(t)
	stored := ""
	for _, f := range []string{store.Card(cards.ToOwner), store.Card(cards.AsOwner), store.Evidence(cards.ToOwner), store.Evidence(cards.AsOwner), store.Holdout} {
		stored += s.file(t, f)
	}
	for _, x := range excluded {
		probe := firstRunes(x, 12)
		if strings.Contains(inputs, probe) {
			t.Errorf("a model was sent %q", probe)
		}
		if strings.Contains(stored, probe) {
			t.Errorf("the data directory keeps %q", probe)
		}
	}
	all := s.w.modelInputs()
	for _, x := range secrets {
		if strings.Contains(all, x) {
			t.Errorf("a model was sent the fact %q", x)
		}
		if strings.Contains(stored, x) {
			t.Errorf("the data directory keeps the fact %q", x)
		}
	}
	var rep scanReport
	s.load(t, store.Scan, &rep)
	for _, k := range []string{"dropped_voice", "dropped_ai_written", "dropped_ai_footer", "dropped_forward", "dropped_copied_back", "days_without_provenance", "conversations_skipped_origin", "chats_skipped_kind"} {
		if rep.Counts[k] == 0 {
			t.Errorf("report: %s = 0 (%v)", k, rep.Counts)
		}
	}
	if rep.Counts["dropped_ai_written"] != 2 {
		t.Errorf("both model-written lines (model and model_edited) are left out: %d", rep.Counts["dropped_ai_written"])
	}
	if rep.Phase != "done" {
		t.Errorf("phase %s: %s", rep.Phase, rep.Error)
	}
}

func TestSaveAsksTheOwnerOnThePhone(t *testing.T) {
	s := scanned(t)
	text := s.call(t, ToolSave, map[string]any{"drafts": []string{"to_owner", "as_owner"}, "reason": "从历史起草的两张卡"})
	if !strings.Contains(text, "手机") {
		t.Fatalf("the answer says it waits for the phone: %s", text)
	}
	if len(s.w.proposed) != 1 {
		t.Fatalf("one proposal: %d", len(s.w.proposed))
	}
	p := s.w.proposed[0]
	if p.Base != 0 || p.Bindings != nil || len(p.Cards) != 2 || p.RollbackTo != 0 {
		t.Fatalf("first save: base 0, two new cards, default bindings: %+v", p)
	}
	var mine cards.Draft
	s.load(t, store.Card(cards.AsOwner), &mine)
	if p.Cards[1].Rules != mine.Text() || p.Cards[1].DefaultUse != "outward" || p.Cards[1].Source != "from_history" || p.Cards[0].DefaultUse != "owner" {
		t.Fatalf("cards: %+v", p.Cards)
	}
	// Nothing changed yet: the hub still has revision 0, and the save is listed as waiting.
	if s.w.set.Revision != 0 {
		t.Fatal("nothing is saved before the owner allows it")
	}
	if got := s.call(t, ToolGet, map[string]any{}); !strings.Contains(got, "等你在手机上确认") {
		t.Fatalf("persona_get lists the waiting save:\n%s", got)
	}
	// The owner allows it: the version is logged, the drafts learn their card ids, the default bindings show.
	s.w.allow(t, 0)
	got := s.call(t, ToolGet, map[string]any{})
	if !strings.Contains(got, "第 1 版") || !strings.Contains(got, "对我 → 对我") || !strings.Contains(got, "给 Agent → 不用卡") {
		t.Fatalf("after Allow:\n%s", got)
	}
	var versions []versionEntry
	s.load(t, store.Versions, &versions)
	if len(versions) != 1 || versions[0].Revision != 1 || versions[0].How != "save" || len(versions[0].Cards) != 2 {
		t.Fatalf("version log: %+v", versions)
	}
	var toMe cards.Draft
	s.load(t, store.Card(cards.ToOwner), &toMe)
	if toMe.Saved == "" {
		t.Fatal("the draft knows its saved card")
	}

	// A plain-language edit of the saved card is its next version.
	s.call(t, ToolSave, map[string]any{"cards": []map[string]any{{"id": "to_owner", "rules": "- 更短，一两句就停"}}, "reason": "主人说再短一点"})
	if c := s.w.proposed[1].Cards; len(c) != 1 || string(c[0].ID) != toMe.Saved || c[0].Rules != "- 更短，一两句就停" {
		t.Fatalf("edit: %+v", c)
	}
	s.w.allow(t, 1)
	// A rollback comes alone and goes to an earlier revision.
	if _, err := s.try(ToolSave, map[string]any{"rollback_to": 1, "drafts": []string{"to_owner"}, "reason": "x"}); err == nil {
		t.Fatal("rollback_to with anything else is refused")
	}
	s.call(t, ToolSave, map[string]any{"rollback_to": 1, "reason": "回到上一个版本"})
	if p := s.w.proposed[2]; p.RollbackTo != 1 || p.Base != 2 || len(p.Cards) != 0 || p.Bindings != nil {
		t.Fatalf("rollback: %+v", p)
	}
	s.w.allow(t, 2)
	s.call(t, ToolGet, map[string]any{})
	s.load(t, store.Versions, &versions)
	if len(versions) != 3 || versions[2].How != "rollback" {
		t.Fatalf("versions after rollback: %+v", versions)
	}
	// Turning the persona off keeps the cards: no bindings at all.
	s.call(t, ToolSave, map[string]any{"bindings": []any{}, "reason": "先关掉人设"})
	if p := s.w.proposed[3]; p.Bindings == nil || len(p.Bindings.Bindings) != 0 || len(p.Cards) != 0 {
		t.Fatalf("off: %+v", p)
	}
}

func TestSaveWithoutToneCardsOnTheHub(t *testing.T) {
	w := newWorld(t)
	w.noStyle = true
	s := start(t, w)
	if _, err := s.try(ToolSave, map[string]any{"drafts": []string{"to_owner"}, "reason": "x"}); err == nil || !strings.Contains(err.Error(), "style") {
		t.Fatalf("an older hub cannot save: %v", err)
	}
	if len(w.proposed) != 0 {
		t.Fatal("nothing proposed")
	}
}

func TestInterviewCardIsSavedAsHandWritten(t *testing.T) {
	s := start(t, newWorld(t))
	s.call(t, ToolSave, map[string]any{"cards": []map[string]any{{"id": "to_owner", "name": "搭档", "rules": "- 干脆利落\n- 不用表情",
		"examples": []map[string]string{{"lang": "zh", "text": "好，十点见。"}}}}, "reason": "采访写的卡"})
	p := s.w.proposed[0]
	if len(p.Cards) != 1 || p.Cards[0].Name != "搭档" || p.Cards[0].Source != "hand_written" || p.Cards[0].DefaultUse != "owner" ||
		len(p.Cards[0].Examples) != 1 || p.Cards[0].Examples[0].Lang != "zh-Hans" {
		t.Fatalf("interview card: %+v", p.Cards)
	}
}

func TestPreviewAnswersEachPromptInACleanContext(t *testing.T) {
	s := scanned(t)
	text := s.call(t, ToolPreview, map[string]any{"card": "to_owner", "compare": true})
	calls := s.w.callsLabelled("persona.preview")
	if len(calls) != 10 {
		t.Fatalf("5 prompts with and 5 without the card: %d calls", len(calls))
	}
	with, english := 0, false
	for _, c := range calls {
		if len(c.Messages) != 1 {
			t.Fatalf("a clean context is one user turn: %+v", c.Messages)
		}
		if strings.Contains(c.System, "<tone-card") {
			with++
			if !strings.Contains(c.System, "不要用表格") {
				t.Errorf("the card's rules are in the harness:\n%s", c.System)
			}
		}
		if strings.Contains(c.Messages[0].Content, "mutex") {
			english = true
		}
		if !strings.Contains(c.System, "Nova") {
			t.Errorf("the assistant's own name is used: %s", c.System)
		}
	}
	if with != 5 || !english {
		t.Fatalf("with card %d, English prompt %v", with, english)
	}
	if !strings.Contains(text, "不用卡") || !strings.Contains(text, "早报的一段") {
		t.Fatalf("side by side:\n%s", text)
	}

	s.call(t, ToolPreview, map[string]any{"card": "as_owner", "rules": "- 很短\n- 不用感叹号"})
	out := s.w.callsLabelled("persona.preview")[10:]
	if len(out) != 5 {
		t.Fatalf("5 outward prompts: %d", len(out))
	}
	for _, c := range out {
		for _, lesson := range []string{"不加解释性或客套的尾巴", "因果不要讲得太顺", "大小写、标点和格式永远规范", "先一句结论，再列要点", "- 很短"} {
			if !strings.Contains(c.System, lesson) {
				t.Errorf("the outward harness lacks %q", lesson)
			}
		}
	}
}

func TestBlindTest(t *testing.T) {
	s := scanned(t)
	// The invented history holds out one line; a larger one holds out up to ten. Two invented ones here.
	hold := holdout{Lines: []holdLine{{Text: "行 我看看", Kind: "dm", Lang: "zh", Date: "2026-12-05", Prev: "能帮忙看个东西吗"},
		{Text: "收到 周四前给", Kind: "group", Lang: "zh", Date: "2026-12-04"}}}
	raw, _ := json.Marshal(hold)
	if err := os.WriteFile(filepath.Join(s.data, "evidence", "holdout.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.try(ToolPreview, map[string]any{"card": "to_owner", "blind": true}); err == nil {
		t.Fatal("the blind test is for my voice only")
	}
	text := s.call(t, ToolPreview, map[string]any{"card": "as_owner", "blind": true, "count": 2})
	id := regexp.MustCompile(`bt_[0-9a-f]+`).FindString(text)
	if id == "" {
		t.Fatalf("no test id:\n%s", text)
	}
	var bt blindTest
	s.load(t, store.Blind(id), &bt)
	reals := 0
	for _, it := range bt.Items {
		if it.Real {
			reals++
		}
	}
	if len(bt.Items) != 2*reals || reals == 0 {
		t.Fatalf("as many generated as real: %+v", bt.Items)
	}
	var picks []int
	for i, it := range bt.Items {
		if it.Real {
			picks = append(picks, i+1)
		}
	}
	res := s.call(t, ToolPreview, map[string]any{"blind_check": map[string]any{"test": id, "picks": picks}})
	if !strings.Contains(res, "100%") {
		t.Fatalf("all picked right: %s", res)
	}
	if _, err := os.Stat(filepath.Join(s.data, "blind", id+".json")); !os.IsNotExist(err) {
		t.Fatal("a checked test is removed")
	}
}

func TestWeeklyProposalsNeverEditSilently(t *testing.T) {
	s := scanned(t)
	s.call(t, ToolSave, map[string]any{"drafts": []string{"to_owner", "as_owner"}, "reason": "保存"})
	s.w.allow(t, 0)
	s.call(t, ToolGet, map[string]any{})
	rev := s.w.set.Revision

	// New evidence after the scan: the same new instruction on two days.
	s.w.mu.Lock()
	for i, day := range []string{"2026-12-11", "2026-12-12"} {
		s.w.msgs["conv-main"] = append(s.w.msgs["conv-main"], map[string]any{"seq": 900 + i, "at": at(day, 9).Format("2006-01-02T15:04:05Z07:00"),
			"role": "user", "text": "以后别加表情"})
	}
	s.w.mu.Unlock()
	s.pl.now = func() time.Time { return testNow.AddDate(0, 0, 7) }

	var res wire.ScheduleRunResult
	if err := s.h.Call("schedule.run", wire.ScheduleRunParams{Contribution: WeeklyJob, Run: "r1", Due: testNow, Attempt: 1, Language: "zh-Hans", TimeZone: "UTC"}, &res); err != nil {
		t.Fatal(err)
	}
	if s.w.set.Revision != rev || len(s.w.proposed) != 1 {
		t.Fatal("the weekly job changes nothing and asks nothing by itself")
	}
	list := s.call(t, ToolProposals, map[string]any{"action": "list"})
	if !strings.Contains(list, "不用表情") || !strings.Contains(list, "以后别加表情") {
		t.Fatalf("the proposal with its evidence:\n%s", list)
	}
	if strings.Contains(list, "不要用表格") {
		t.Fatalf("what the card already says is not proposed again:\n%s", list)
	}
	all := loadProposals(s.pl.st)
	if len(all.Items) != 1 {
		t.Fatalf("one proposal: %+v", all.Items)
	}
	id := all.Items[0].ID

	// Accepting asks the owner on the phone for the card's next version.
	s.call(t, ToolProposals, map[string]any{"action": "accept", "ids": []string{id}, "scope": "手机上"})
	p := s.w.proposed[1]
	var toMe cards.Draft
	s.load(t, store.Card(cards.ToOwner), &toMe)
	if len(p.Cards) != 1 || string(p.Cards[0].ID) != toMe.Saved || !strings.Contains(p.Cards[0].Rules, "不用表情（只在手机上）") ||
		!strings.Contains(p.Cards[0].Rules, "不要用表格") {
		t.Fatalf("accept: %+v", p.Cards)
	}
	if got := loadProposals(s.pl.st).Items[0]; got.Status != "accepted" {
		t.Fatalf("accepted, waiting for the phone: %+v", got)
	}
	s.w.allow(t, 1)
	s.call(t, ToolProposals, map[string]any{"action": "list"})
	if got := loadProposals(s.pl.st).Items[0]; got.Status != "applied" {
		t.Fatalf("applied once allowed: %+v", got)
	}
}

func TestDeclinedProposalStaysQuietFor30Days(t *testing.T) {
	all := proposals{}
	r := cards.Rule{Text: "不用表情"}
	if !addProposal(&all, proposal{Card: cards.ToOwner, Rule: r, Status: "pending"}, testNow) {
		t.Fatal("first time")
	}
	if addProposal(&all, proposal{Card: cards.ToOwner, Rule: r, Status: "pending"}, testNow) {
		t.Fatal("not twice while pending")
	}
	all.Items[0].Status, all.Items[0].Decided = "declined", testNow
	if addProposal(&all, proposal{Card: cards.ToOwner, Rule: r, Status: "pending"}, testNow.AddDate(0, 0, 10)) {
		t.Fatal("quiet within 30 days")
	}
	if !addProposal(&all, proposal{Card: cards.ToOwner, Rule: r, Status: "pending", LongTerm: true}, testNow.AddDate(0, 0, 10)) {
		t.Fatal("a new explicit instruction brings it back")
	}
	all.Items = all.Items[:1]
	if !addProposal(&all, proposal{Card: cards.ToOwner, Rule: r, Status: "pending"}, testNow.AddDate(0, 0, 31)) {
		t.Fatal("after 30 days it may come back")
	}
}

func TestWeeklyReadsNothingForSomeoneWhoNeverStarted(t *testing.T) {
	s := start(t, newWorld(t))
	var res wire.ScheduleRunResult
	if err := s.h.Call("schedule.run", wire.ScheduleRunParams{Contribution: WeeklyJob, Run: "r1", Due: testNow, Attempt: 1, Language: "zh-Hans", TimeZone: "UTC"}, &res); err != nil {
		t.Fatal(err)
	}
	if n := s.w.calls["assistant.messages"] + s.w.calls["kb.day"]; n != 0 {
		t.Fatalf("installing the extension reads no history on its own: %d calls", n)
	}
	if len(s.w.modelCalls) != 0 {
		t.Fatal("no model call")
	}
}

func TestPageIsReadOnly(t *testing.T) {
	s := scanned(t)
	s.call(t, ToolSave, map[string]any{"drafts": []string{"to_owner", "as_owner"}, "reason": "保存"})
	s.w.allow(t, 0)
	var raw json.RawMessage
	if err := s.h.Call("ui.render", wire.UIParams{Contribution: Page, Placement: "extension_page", Locale: "en"}, &raw); err != nil {
		t.Fatal(err)
	}
	if err := exttest.CheckView(raw, false); err != nil {
		t.Fatalf("view: %v", err)
	}
	var v wire.View
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, sec := range v.Sections {
		keys[sec.Key] = true
		for _, c := range sec.Items {
			if c.Action != nil || c.Type == "button" || c.Type == "field" {
				t.Errorf("a read-only page has no controls: %+v", c)
			}
		}
	}
	for _, k := range []string{"cards", "bindings", "versions", "drafts"} {
		if !keys[k] {
			t.Errorf("section %s missing", k)
		}
	}
	text, _ := json.Marshal(v)
	if !strings.Contains(string(text), "Current cards") || !strings.Contains(string(text), "to me") {
		t.Errorf("the page follows the caller's language: %s", text)
	}
}

func TestToolsRefuseUnknownArguments(t *testing.T) {
	s := start(t, newWorld(t))
	for _, tool := range []string{ToolGet, ToolScan, ToolPreview, ToolSave, ToolProposals} {
		if _, err := s.try(tool, map[string]any{"nope": 1}); err == nil || !strings.Contains(err.Error(), "nope") {
			t.Errorf("%s accepted an unknown field: %v", tool, err)
		}
	}
}

func TestScanStatusWhileRunning(t *testing.T) {
	old := scanWait
	scanWait = 50 * time.Millisecond
	t.Cleanup(func() { scanWait = old })
	w := newWorld(t)
	w.gate = make(chan struct{})
	s := start(t, w)
	if text := s.call(t, ToolScan, map[string]any{"action": "start"}); !strings.Contains(text, "还在整理") {
		t.Fatalf("a running scan answers with its phase: %s", text)
	}
	// Status calls while the scan counts (run with -race: the counts are published only at the end).
	for i := 0; i < 3; i++ {
		if text := s.call(t, ToolScan, map[string]any{"action": "status"}); !strings.Contains(text, "还在整理") {
			t.Fatalf("still running: %s", text)
		}
	}
	if text := s.call(t, ToolScan, map[string]any{"action": "start"}); !strings.Contains(text, "还在整理") {
		t.Fatalf("start joins the running scan: %s", text)
	}
	close(w.gate)
	scanWait = 5 * time.Second
	text := s.call(t, ToolScan, map[string]any{"action": "status"})
	if !strings.Contains(text, "完成") || !strings.Contains(text, "对我") {
		t.Fatalf("done: %s", text)
	}
	if n := len(w.callsLabelled("persona.voice")); n != 1 {
		t.Fatalf("one scan ran, not two: %d voice calls", n)
	}
}

func TestOneCardFailingKeepsTheOther(t *testing.T) {
	w := newWorld(t)
	w.kbDown = true
	s := start(t, w)
	text := s.call(t, ToolScan, map[string]any{"action": "start"})
	if !strings.Contains(text, "对我") || !strings.Contains(text, "kb_unavailable") && !strings.Contains(text, "not open") {
		t.Fatalf("to me is drafted and the failure is said: %s", text)
	}
	if d, _ := loadDraft(s.pl.st, cards.ToOwner); d == nil || len(d.Rules) == 0 {
		t.Fatal("to me is kept")
	}
	if d, _ := loadDraft(s.pl.st, cards.AsOwner); d != nil {
		t.Fatal("no my-voice draft without the archive")
	}
}
