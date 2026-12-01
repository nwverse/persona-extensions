package norm

import "testing"

func TestUserWord(t *testing.T) {
	for lang, want := range map[string]string{"zh-Hans": "用户", "zh_CN": "用户", "en-US": "the user", "ja": "ユーザー", "xx": "the user", "": "用户"} {
		if got := UserWord(lang); got != want {
			t.Errorf("%s: %q", lang, got)
		}
	}
}

func TestInLanguage(t *testing.T) {
	for _, c := range []struct {
		lang, text string
		ok         bool
	}{
		{"zh-Hans", "用户要求给选项时写清楚每个选项是什么", true},
		{"zh-Hans", "连测试机用 jump-dev 别名，用 model-x-1.0 跑 tool-x --provider provider-x", true},
		{"zh-Hans", "派 Agent 时带上 project-x 的 deploy checklist", true},
		{"zh-Hans", "The user wants every option spelled out", false},
		{"zh-Hans", "ユーザーは選択肢を全部書いてほしい", false},
		{"en", "The user wants every option spelled out, as in 「不要只写代号」", true},
		{"en", "Ask Alex Park before merging into project-x", true},
		{"en", "用户要求给选项时写清楚每个选项是什么", false},
		{"ja", "ユーザーは選択肢を全部書いてほしい", true},
		{"ja", "用户要求给选项时写清楚", false},
		{"en", "OK", true}, // too little to judge
	} {
		if got := InLanguage(c.text, c.lang); got != c.ok {
			t.Errorf("%s %q: %v", c.lang, c.text, got)
		}
	}
}

func TestSelfReference(t *testing.T) {
	for _, c := range []struct {
		lang, text string
		bad        bool
	}{
		{"zh-Hans", "我要求选项写全称", true},
		{"zh-Hans", "主人不喜欢被打断", true},
		{"zh-Hans", "用户的 owner 身份", true},
		{"zh-Hans", "用户说「我最近很忙」，这周少打扰", false},
		{"zh-Hans", "用户做自我介绍时先讲项目", false},
		{"en", "I prefer options spelled out", true},
		{"en", "Remind me before the deadline", true},
		{"en", "The owner wants options spelled out", true},
		{"en", "Ask the owner of the repository first", false},
		{"en", "The user said \"I am swamped\"", false},
		{"en", "The user wants options spelled out", false},
	} {
		if got := SelfReference(c.text, c.lang); got != c.bad {
			t.Errorf("%s %q: %v", c.lang, c.text, got)
		}
	}
}

func TestHasScriptContamination(t *testing.T) {
	cases := []struct {
		name string
		lang string
		text string
		want bool
	}{
		// 0.4.3 real-world failure pattern: Cyrillic token bleed inside Chinese prose.
		{"zh_cyrillic_fused_word", "zh-Hans", "用户在配置构建工具时不област跳过验证步骤", true},
		{"zh_cyrillic_word", "zh-Hans", "常用工具包括 Docker 与 область 监控脚本", true},
		{"zh_cyrillic_homoglyph", "zh-Hans", "排查 аpi 限流错误时先看响应头", true}, // Cyrillic U+0430 'а'
		{"zh_cyrillic_default_lang", "", "系统迁移前先做область快照备份", true},
		// Other alien script bleed in Chinese output.
		{"zh_arabic_bleed", "zh-Hans", "处理长文本时优先核对البيانات再汇总", true},
		{"zh_thai_bleed", "zh-Hans", "任务调度需要覆盖ภาษาไทย超时分支", true},
		{"zh_hangul_bleed", "zh-Hans", "团队沟通偏好한국어直接给核心结论", true},
		{"zh_devanagari_bleed", "zh-Hans", "评估指标需避免परिणाम统计偏差", true},
		{"zh_hebrew_bleed", "zh-Hans", "发布前检查שלום配置项", true},
		{"zh_katakana_bleed_with_prolonged_mark", "zh-Hans", "数据整理使用データ增量同步", true},
		{"zh_hiragana_bleed", "zh-Hans", "判断边界条件的时候する校验", true},
		{"zh_greek_word_bleed", "zh-Hans", "模型输出出现περιοχή异常词", true},
		// Alien script bleed in English output.
		{"en_cyrillic_bleed", "en-US", "The user prefers running fast checks without область shortcuts.", true},
		{"en_thai_bleed", "en", "Summarize key points before ภาษาไทย deep dives.", true},
		{"en_hangul_bleed", "en", "Keep answers concise and 한국어 structured.", true},
		// Normal mixed Chinese + English technical prose must NOT false-positive.
		{"zh_mixed_tech_prose", "zh-Hans", "使用 Go 1.25、Docker Compose、GitHub Actions 和 REST API 跑 fast 门禁，检查 JSON/UTF-8 编码", false},
		{"zh_cli_flags_and_paths", "zh-Hans", "通过 ssh -T 和 gofmt -w 检查 internal/norm/lang.go，避免本机执行 go test -race", false},
		{"zh_acronyms_numbers_punct", "zh-Hans", "目标 P99 < 100ms（OAuth2/JWT + HTTP 200），预算 16 KB，占比 45%～60%。", false},
		{"zh_greek_math_symbols", "zh-Hans", "实验关注 α=0.05、β=0.8、延迟 Δt<50μs、3σ 阈值、λ 衰减与 Ω 复杂度", false},
		{"zh_latin_diacritics", "zh-Hans", "评审 résumé 模板和 naïve 方案，在 café 场景下保持简洁", false},
		{"zh_foreign_url_allowed", "zh-Hans", "参考文档 https://ru.wikipedia.org/wiki/Тест 了解协议细节", false},
		{"zh_empty_and_whitespace", "zh-Hans", "   \t\n ", false},
		// Target-language native scripts must pass cleanly.
		{"en_with_zh_quote_allowed", "en", "The user wants every option spelled out, as in 「不要只写代号」", false},
		{"ru_native_cyrillic", "ru-RU", "Пользователь предпочитает сначала проверять факты по API.", false},
		{"ko_native_hangul", "ko", "사용자는 Go 및 Docker 설정 전에 근거를 확인한다.", false},
		{"ja_native_kana_and_han", "ja", "ユーザーはデータ処理前に根拠を確認する。", false},
		{"ar_native_arabic", "ar", "يفضل المستخدم التحقق من البيانات أولا.", false},
		{"th_native_thai", "th", "ผู้ใช้ต้องการตรวจสอบข้อมูลก่อนสรุป", false},
		{"hi_native_devanagari", "hi", "उपयोगकर्ता पहले तथ्य की जांच पसंद करता है।", false},
		{"el_native_greek", "el", "Ο χρήστης προτιμά έλεγχο στην περιοχή πριν την αλλαγή.", false},
	}

	for _, tc := range cases {
		if got := HasScriptContamination(tc.text, tc.lang); got != tc.want {
			t.Errorf("%s (%s %q): HasScriptContamination = %v, want %v", tc.name, tc.lang, tc.text, got, tc.want)
		}
	}
}
