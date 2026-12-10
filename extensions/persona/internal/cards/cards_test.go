package cards

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/persona/internal/i18n"
)

func TestCompileWritesScopeSinceAndBaseline(t *testing.T) {
	d := Draft{Key: AsOwnerCasual, Lang: "zh-Hans", Baseline: true, Rules: []Rule{
		{Text: "先说结论", Surface: "voice"},
		{Text: "不用表格", Since: "2026-12-08", Previously: "对比时用表格"},
		{Text: "随口一点", Setting: "familiar", Language: "zh"},
	}}
	got := Compile(d)
	for _, want := range []string{"- 先说结论（只在语音里）", "- 不用表格（2026-12-08 起；之前：对比时用表格）", "- 随口一点（只在对熟人、用中文时）", "熟人场合写法底线：", "- 短，像随手打的。不加解释性或客套的尾巴。"} {
		if !strings.Contains(got, want) {
			t.Errorf("compiled card lacks %q:\n%s", want, got)
		}
	}
	en := Compile(Draft{Key: ToOwner, Lang: "en", Rules: []Rule{{Text: "Lead with the answer", Surface: "voice"}}})
	if en != "- Lead with the answer (only in voice)" {
		t.Errorf("en: %q", en)
	}
}

func TestCompileStaysUnderTheHubLimit(t *testing.T) {
	var rules []Rule
	for i := 0; i < 8; i++ {
		rules = append(rules, Rule{Text: strings.Repeat("长", 400)})
	}
	got := Compile(Draft{Key: AsOwnerFormal, Lang: "zh-Hans", Rules: rules, Baseline: true})
	if n := utf8.RuneCountInString(got); n > MaxRulesRunes || n == 0 {
		t.Fatalf("length %d", n)
	}
	if !strings.Contains(got, "正式场合写法底线") {
		t.Fatal("the baseline stays; rules go first")
	}
}

func TestEditedTextKeepsTheBaseline(t *testing.T) {
	d := Draft{Key: AsOwnerCasual, Lang: "en", Baseline: true, RulesText: "- Short.\n- No emoji."}
	got := d.Text()
	title := BaselineTitle(AsOwnerCasual, i18n.En)
	if !strings.HasPrefix(got, "- Short.\n- No emoji.") || !strings.Contains(got, title) || strings.Contains(got, BaselineTitle(AsOwnerFormal, i18n.En)) {
		t.Fatalf("edited text: %q", got)
	}
	d.RulesText += "\n" + title + "\n- my own"
	if strings.Count(d.Text(), title) != 1 {
		t.Fatal("the baseline is not added twice")
	}
	toMe := Draft{Key: ToOwner, Lang: "en", RulesText: "- Short."}
	if toMe.Text() != "- Short." {
		t.Fatalf("to me has no baseline: %q", toMe.Text())
	}
}

func TestCleanExamples(t *testing.T) {
	var in []Example
	for i := 0; i < 20; i++ {
		in = append(in, Example{Lang: "zh", Text: strings.Repeat("例", 700+i)})
	}
	in = append(in, Example{Lang: "klingon", Text: "x"}, Example{Lang: "en", Text: ""})
	out := CleanExamples(in)
	if len(out) != MaxExamples {
		t.Fatalf("%d examples", len(out))
	}
	for _, e := range out {
		if e.Lang != "zh-Hans" || utf8.RuneCountInString(e.Text) > MaxExampleRunes {
			t.Fatalf("example %q %d", e.Lang, utf8.RuneCountInString(e.Text))
		}
	}
}

func TestNames(t *testing.T) {
	if NameOf(ToOwner, i18n.ZhHans) != "对我" || NameOf(AsOwnerCasual, i18n.ZhHans) != "我的语气·熟人" || NameOf(AsOwnerFormal, i18n.ZhHans) != "我的语气·正式" ||
		NameOf(AsOwnerCasual, i18n.En) != "My voice · casual" {
		t.Fatal("card names")
	}
	if DefaultUseOf(ToOwner) != "owner" || DefaultUseOf(AsOwnerCasual) != "outward_casual" || DefaultUseOf(AsOwnerFormal) != "outward_formal" {
		t.Fatal("default uses")
	}
	if TierOf(AsOwnerCasual) != "familiar" || TierOf(AsOwnerFormal) != "formal" || TierOf(ToOwner) != "" {
		t.Fatal("tiers")
	}
}

func TestExpand(t *testing.T) {
	got, bad := Expand([]string{"as_owner", "to_owner", "as_owner_formal", "nope"})
	if strings.Join(got, ",") != "as_owner_casual,as_owner_formal,to_owner" || len(bad) != 1 || bad[0] != "nope" {
		t.Fatalf("got %v bad %v", got, bad)
	}
}
