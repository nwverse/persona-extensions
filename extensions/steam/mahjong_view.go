package main

import (
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	mahjongSoulAppID uint32 = 1329410

	mahjongModeTrainer  = "trainer"
	mahjongModeAnalyzer = "analyzer"

	openMahjongAction           = "open-mahjong-trainer"
	mahjongModeAction           = "mahjong-mode"
	mahjongModeField            = "mahjong_mode"
	mahjongNextHandAction       = "mahjong-next-hand"
	mahjongOpenInAnalyzerAction = "mahjong-open-in-analyzer"
	mahjongAskAIAction          = "mahjong-ask-ai"
	mahjongAnalyzeSubmitAction  = "mahjong-analyze-submit"
	mahjongAnalyzeClearAction   = "mahjong-analyze-clear"
	mahjongHandField            = "mahjong_hand"
	mahjongVisibleField         = "mahjong_visible"
	mahjongDiscardPrefix        = "mahjong-discard-"
	mahjongRetryMissedPrefix    = "mahjong-retry-"
	mahjongPresetPrefix         = "mahjong-preset-"

	mahjongFallbackDrillHand = "456m24p45s1122233z"
	mahjongMaxMissedDisplay  = 8

	// Prompt ID and text MUST match extensions/steam/persona-extension.json
	// contributes.prompts character-for-character for Persona Core checkOpenURL compliance.
	mahjongReviewPromptID   = "steam-mahjong-review"
	mahjongReviewPromptText = "请用 steam_topic_context 读取 mahjong_review 的手牌，先用 steam_mahjong_analyze 核对向听和有效进张，再结合已知局面说明何切建议。"
)

type mahjongPreset struct {
	id      string
	hand    string
	visible string
}

var mahjongClassicPresets = []mahjongPreset{
	{
		id:   "shape",
		hand: "456m24p45s1122233z",
	},
	{
		id:   "chiitoi",
		hand: "405667m2246p3344s",
	},
	{
		id:   "kokushi",
		hand: "129m19p19s1234567z",
	},
}

func validMahjongMode(v string) bool {
	return v == mahjongModeTrainer || v == mahjongModeAnalyzer
}

func normalizedMahjongMode(v string) string {
	if validMahjongMode(v) {
		return v
	}
	return mahjongModeTrainer
}

func parseSingleMahjongTile(code string) (MahjongTile, bool) {
	hand, count, err := parseMahjongTiles(strings.TrimSpace(code))
	if err != nil || count != 1 {
		return 0, false
	}
	for tile, n := range hand {
		if n == 1 {
			return MahjongTile(tile), true
		}
	}
	return 0, false
}

func (a *app) nextMahjongDrill(st *pageState) MahjongAnalysis {
	seed := st.MahjongSeed
	if seed == 0 {
		seed = a.clock().UnixNano()
		if seed == 0 {
			seed = 1609
		}
	} else {
		seed++
	}
	for attempt := int64(0); attempt < 8; attempt++ {
		trySeed := seed + attempt
		if drill, err := GenerateMahjongDrill(rand.New(rand.NewSource(trySeed))); err == nil {
			st.MahjongSeed = trySeed
			st.MahjongHand = drill.Hand
			st.MahjongPick = ""
			return drill
		}
	}
	st.MahjongSeed = seed
	st.MahjongHand = mahjongFallbackDrillHand
	st.MahjongPick = ""
	fallback, _ := AnalyzeMahjongHand(mahjongFallbackDrillHand, "")
	return fallback
}

func mahjongSuitIconColor(suit int) string {
	switch suit {
	case 0:
		return "red"
	case 1:
		return "blue"
	case 2:
		return "green"
	default:
		return "indigo"
	}
}

func mahjongShantenTone(shanten int) string {
	switch {
	case shanten <= 0:
		return wire.TonePositive
	case shanten == 1:
		return wire.ToneCaution
	default:
		return wire.ToneNeutral
	}
}

func formatMahjongShanten(t *text, shanten int) string {
	m := t.mahjong
	switch shanten {
	case -1:
		return m.shantenAgari
	case 0:
		return m.shantenTenpai
	case 1:
		return m.shanten1
	case 2:
		return m.shanten2
	case 3:
		return m.shanten3
	default:
		return fmt.Sprintf(m.nShantenFmt, shanten)
	}
}

func formatMahjongShantenShort(t *text, shanten int) string {
	m := t.mahjong
	switch shanten {
	case -1:
		return m.shantenAgariShort
	case 0:
		return m.shantenTenpaiShort
	case 1:
		return m.shanten1
	case 2:
		return m.shanten2
	case 3:
		return m.shanten3
	default:
		return fmt.Sprintf(m.nShantenFmt, shanten)
	}
}

var (
	zhRankDigits = [...]string{"一", "二", "三", "四", "五", "六", "七", "八", "九"}
	zhSuitNames  = [...]string{"万", "筒", "索"}
	enHonorNames = [...]string{"East", "South", "West", "North", "Haku", "Hatsu", "Chun"}
	enHonorShort = [...]string{"E", "S", "W", "N", "Wh", "Gr", "Rd"}
	zhHonorNames = [...]string{"东", "南", "西", "北", "白", "发", "中"}
)

func formatMahjongTile(t *text, tile MahjongTile) string {
	suit := int(tile) / 9
	rank := int(tile) % 9
	code := tile.String()
	if t.storeLanguage == "schinese" {
		if suit == 3 && rank < len(zhHonorNames) {
			return fmt.Sprintf("%s (%s)", zhHonorNames[rank], code)
		}
		if suit < 3 && rank < len(zhRankDigits) {
			return fmt.Sprintf("%s%s (%s)", zhRankDigits[rank], zhSuitNames[suit], code)
		}
		return code
	}
	if suit == 3 && rank < len(enHonorNames) {
		return fmt.Sprintf("%s (%s)", code, enHonorNames[rank])
	}
	return code
}

func formatMahjongTileCompact(t *text, tile MahjongTile) string {
	suit := int(tile) / 9
	rank := int(tile) % 9
	code := tile.String()
	if t.storeLanguage == "schinese" {
		if suit == 3 && rank < len(zhHonorNames) {
			return zhHonorNames[rank]
		}
		if suit < 3 && rank < len(zhRankDigits) {
			return zhRankDigits[rank] + zhSuitNames[suit]
		}
		return code
	}
	if suit == 3 && rank < len(enHonorShort) {
		return fmt.Sprintf("%s(%s)", code, enHonorShort[rank])
	}
	return code
}

func formatMahjongSuitDisplay(t *text, hand MahjongHand, suit int) (display, mpsz string) {
	start := suit * 9
	end := min(start+9, mahjongTileTypes)
	var tiles []string
	var digits strings.Builder
	for rank := 0; rank < end-start; rank++ {
		n := hand[start+rank]
		if n == 0 {
			continue
		}
		tile := MahjongTile(start + rank)
		label := formatMahjongTileCompact(t, tile)
		for range n {
			tiles = append(tiles, label)
			digits.WriteByte('1' + byte(rank))
		}
	}
	if len(tiles) == 0 {
		return "", ""
	}
	digits.WriteByte(mahjongSuits[suit])
	return strings.Join(tiles, " "), digits.String()
}

func mahjongHandSuitRows(t *text, keyPrefix string, hand MahjongHand) []wire.Component {
	suitLabels := [4]string{
		t.mahjong.suitMan,
		t.mahjong.suitPin,
		t.mahjong.suitSou,
		t.mahjong.suitHonors,
	}
	rows := make([]wire.Component, 0, 4)
	for suit := range 4 {
		display, mpsz := formatMahjongSuitDisplay(t, hand, suit)
		if display == "" {
			continue
		}
		rows = append(rows, wire.Component{
			Type:      wire.ComponentRow,
			Key:       fmt.Sprintf("%s-suit-%c", keyPrefix, mahjongSuits[suit]),
			Title:     suitLabels[suit],
			Subtitle:  mpsz,
			Value:     truncateRunes(display, 180),
			Icon:      wire.NavIconList,
			IconColor: mahjongSuitIconColor(suit),
		})
	}
	return rows
}

func formatMahjongUkeireTiles(tiles []MahjongUkeire) string {
	if len(tiles) == 0 {
		return "—"
	}
	parts := make([]string, 0, len(tiles))
	for _, u := range tiles {
		parts = append(parts, fmt.Sprintf("%s(%d)", u.Tile.String(), u.Remaining))
	}
	return truncateRunes(strings.Join(parts, " "), 200)
}

func formatBestDiscardsList(t *text, discards []MahjongDiscard) string {
	var best []string
	for _, d := range discards {
		if d.Best {
			best = append(best, formatMahjongTile(t, d.Discard))
		}
	}
	return strings.Join(best, " / ")
}

func mahjongDiscardTable(t *text, key string, analysis MahjongAnalysis, picked *MahjongTile, visibleCount int) wire.Component {
	rows := make([][]string, 0, len(analysis.Discards))
	for _, opt := range analysis.Discards {
		label := formatMahjongTile(t, opt.Discard)
		if opt.Best {
			label = "★ " + label
		}
		if picked != nil && opt.Discard == *picked {
			label += " (" + t.mahjong.yourPickTag + ")"
		}
		rows = append(rows, []string{
			truncateRunes(label, 120),
			formatMahjongShantenShort(t, opt.Shanten),
			fmt.Sprintf(t.mahjong.ukeireCountFmt, opt.UkeireCount, len(opt.UkeireTiles)),
			formatMahjongUkeireTiles(opt.UkeireTiles),
		})
	}
	caption := t.mahjong.analyzerTableCaption
	if visibleCount > 0 {
		caption = fmt.Sprintf(t.mahjong.analyzerVisibleCaption, visibleCount)
	}
	return wire.Component{
		Type: wire.ComponentTable,
		Key:  key,
		Columns: []wire.TableColumn{
			{Title: t.mahjong.colDiscard, Align: wire.TableAlignStart},
			{Title: t.mahjong.colShanten, Align: wire.TableAlignStart},
			{Title: t.mahjong.colUkeire, Align: wire.TableAlignEnd},
			{Title: t.mahjong.colUkeireTiles, Align: wire.TableAlignStart},
		},
		Rows:    rows,
		Caption: caption,
	}
}

func analyzeMahjong13TileHand(hand, visible MahjongHand) (shanten int, ukeireCount int, ukeireTiles []MahjongUkeire) {
	solver := make(mahjongSolver)
	shanten = solver.shanten(hand)
	ukeireTiles = []MahjongUkeire{}
	for tile, count := range hand {
		copies := mahjongCopies - int(count) - int(visible[tile])
		if copies <= 0 {
			continue
		}
		hand[tile]++
		if solver.shanten(hand) < shanten {
			ukeireCount += copies
			ukeireTiles = append(ukeireTiles, MahjongUkeire{
				Tile:      MahjongTile(tile),
				Remaining: copies,
			})
		}
		hand[tile]--
	}
	return shanten, ukeireCount, ukeireTiles
}

func (a *app) mahjongPage(d *steamData, t *text, st pageState, analyzeAttempted bool) *wire.View {
	mode := normalizedMahjongMode(st.MahjongMode)
	st.MahjongMode = mode
	m := t.mahjong

	var stats MahjongPracticeStats
	if d != nil && d.stores.topics != nil {
		stats, _ = d.stores.topics.MahjongStats()
	}

	headerSection := wire.Section{
		Key: "mahjong-header-section",
		Items: []wire.Component{
			{
				Type:     wire.ComponentHeader,
				Key:      "mahjong-header",
				Title:    m.pageTitle,
				Subtitle: m.pageSubtitle,
				Badges:   []wire.Badge{{Text: t.topics.localBadge, Tone: wire.TonePositive}},
			},
			{
				Type:   wire.ComponentButton,
				Key:    "mahjong-back",
				Title:  t.back,
				Action: &wire.Action{ID: "back"},
			},
			{
				Type:   wire.ComponentSegmented,
				Key:    "mahjong-mode",
				Name:   mahjongModeField,
				Value:  mode,
				Action: &wire.Action{ID: mahjongModeAction},
				Choices: []wire.Choice{
					{Value: mahjongModeTrainer, Title: m.modeTrainer},
					{Value: mahjongModeAnalyzer, Title: m.modeAnalyzer},
				},
			},
		},
	}

	sections := []wire.Section{headerSection}
	if mode == mahjongModeAnalyzer {
		sections = append(sections, mahjongAnalyzerSections(t, st, analyzeAttempted)...)
	} else {
		sections = append(sections, a.mahjongTrainerSections(t, &st, stats)...)
	}

	return &wire.View{
		Title:    m.pageTitle,
		State:    ext.EncodeState(st),
		Sections: sections,
	}
}

func (a *app) mahjongTrainerSections(t *text, st *pageState, stats MahjongPracticeStats) []wire.Section {
	m := t.mahjong

	var analysis MahjongAnalysis
	var err error
	if st.MahjongHand != "" {
		analysis, err = AnalyzeMahjongHand(st.MahjongHand, "")
	}
	if st.MahjongHand == "" || err != nil {
		analysis = a.nextMahjongDrill(st)
	}
	hand, _ := ParseMahjongHand(analysis.Hand)

	hitRateStat := wire.Stat{Label: m.statHitRate, Value: "—"}
	if stats.TotalAttempts > 0 {
		pct := float64(stats.OptimalHits) * 100 / float64(stats.TotalAttempts)
		hitRateStat.Value = fmt.Sprintf("%.0f%%", pct)
		hitRateStat.Detail = fmt.Sprintf("%d / %d", stats.OptimalHits, stats.TotalAttempts)
		if pct >= 70 {
			hitRateStat.Tone = wire.TonePositive
		} else {
			hitRateStat.Tone = wire.ToneCaution
		}
	}
	streakStat := wire.Stat{Label: m.statStreak, Value: strconv.Itoa(stats.CurrentStreak)}
	if stats.CurrentStreak > 0 {
		streakStat.Tone = wire.TonePositive
	}
	statsSection := wire.Section{
		Key: "mahjong-stats-section",
		Items: []wire.Component{{
			Type: wire.ComponentStatGrid,
			Key:  "mahjong-stats",
			Stats: []wire.Stat{
				{Label: m.statAttempts, Value: strconv.Itoa(stats.TotalAttempts)},
				hitRateStat,
				streakStat,
				{Label: m.statBestStreak, Value: strconv.Itoa(stats.BestStreak)},
			},
		}},
	}

	handItems := []wire.Component{{
		Type:      wire.ComponentRow,
		Key:       "mahjong-hand-summary",
		Title:     formatMahjongShanten(t, analysis.Shanten),
		Subtitle:  m.mpszCodeLabel + ": " + analysis.Hand,
		Value:     analysis.Hand,
		Icon:      wire.NavIconExtension,
		IconColor: "indigo",
		Badge:     &wire.Badge{Text: m.tiles14Badge, Tone: mahjongShantenTone(analysis.Shanten)},
	}}
	handItems = append(handItems, mahjongHandSuitRows(t, "mahjong-trainer", hand)...)
	handSection := wire.Section{
		Key:   "mahjong-hand-section",
		Title: m.handSectionTitle,
		Icon:  wire.NavIconStar,
		Items: handItems,
	}

	out := []wire.Section{statsSection, handSection}

	var pickedTile *MahjongTile
	var pickedOpt *MahjongDiscard
	if st.MahjongPick != "" {
		if tile, ok := parseSingleMahjongTile(st.MahjongPick); ok {
			for i := range analysis.Discards {
				if analysis.Discards[i].Discard == tile {
					pickedTile = &tile
					pickedOpt = &analysis.Discards[i]
					break
				}
			}
		}
		if pickedOpt == nil {
			st.MahjongPick = ""
		}
	}

	if pickedOpt == nil {
		// Unanswered state: render clickable discard options in canonical tile order.
		pickItems := make([]wire.Component, 0, mahjongHandSize+1)
		for tileIdx, count := range hand {
			if count == 0 {
				continue
			}
			tile := MahjongTile(tileIdx)
			code := tile.String()
			title := fmt.Sprintf(m.discardChoiceFmt, formatMahjongTile(t, tile))
			val := code
			if count > 1 {
				title = fmt.Sprintf(m.discardChoiceMultiFmt, formatMahjongTile(t, tile), count)
				val = fmt.Sprintf("×%d", count)
			}
			pickItems = append(pickItems, wire.Component{
				Type:      wire.ComponentRow,
				Key:       "mahjong-pick-" + code,
				Title:     title,
				Value:     val,
				Icon:      wire.NavIconList,
				IconColor: mahjongSuitIconColor(tileIdx / 9),
				Action:    &wire.Action{ID: mahjongDiscardPrefix + code},
			})
		}
		pickItems = append(pickItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "mahjong-skip-hand",
			Title:  m.nextHandBtn,
			Action: &wire.Action{ID: mahjongNextHandAction},
		})
		out = append(out, wire.Section{
			Key:    "mahjong-picker-section",
			Title:  m.pickDiscardTitle,
			Icon:   wire.NavIconBolt,
			Footer: m.pickDiscardFooter,
			Items:  pickItems,
		})
	} else {
		// Answered state: vivid feedback callout + full ranked discard comparison table + action buttons.
		bestOpt := analysis.Discards[0]
		feedbackRow := wire.Component{
			Type: wire.ComponentRow,
			Key:  "mahjong-feedback",
		}
		if pickedOpt.Best {
			feedbackRow.Title = fmt.Sprintf(m.feedbackOptimalTitle, formatMahjongTile(t, pickedOpt.Discard))
			feedbackRow.Subtitle = fmt.Sprintf(m.feedbackOptimalDetail,
				formatMahjongShanten(t, pickedOpt.Shanten), pickedOpt.UkeireCount, len(pickedOpt.UkeireTiles))
			feedbackRow.Icon = wire.NavIconCheck
			feedbackRow.IconColor = "green"
			feedbackRow.Badge = &wire.Badge{Text: m.bestBadge, Tone: wire.TonePositive}
		} else {
			feedbackRow.Title = fmt.Sprintf(m.feedbackSuboptimalTitle,
				formatMahjongTile(t, pickedOpt.Discard), formatBestDiscardsList(t, analysis.Discards))
			feedbackRow.Subtitle = fmt.Sprintf(m.feedbackSuboptimalDetail,
				formatMahjongShantenShort(t, pickedOpt.Shanten), pickedOpt.UkeireCount,
				formatMahjongShantenShort(t, bestOpt.Shanten), bestOpt.UkeireCount)
			feedbackRow.Icon = wire.NavIconWarning
			feedbackRow.IconColor = "red"
			feedbackRow.Badge = &wire.Badge{Text: m.suboptimalBadge, Tone: wire.ToneDanger}
		}

		out = append(out, wire.Section{
			Key:   "mahjong-result-section",
			Title: m.resultSectionTitle,
			Icon:  wire.NavIconCheck,
			Items: []wire.Component{
				feedbackRow,
				mahjongDiscardTable(t, "mahjong-discard-table", analysis, pickedTile, 0),
				{
					Type:   wire.ComponentButton,
					Key:    "mahjong-next-hand",
					Title:  m.nextHandBtn,
					Action: &wire.Action{ID: mahjongNextHandAction},
				},
				{
					Type:   wire.ComponentButton,
					Key:    "mahjong-open-analyzer",
					Title:  m.analyzeInWWYDBtn,
					Action: &wire.Action{ID: mahjongOpenInAnalyzerAction},
				},
				{
					Type:   wire.ComponentButton,
					Key:    "mahjong-ask-ai",
					Title:  m.askAIBtn,
					Action: &wire.Action{ID: mahjongAskAIAction},
				},
			},
		})
	}

	if len(stats.RecentMissedHands) > 0 {
		missedItems := make([]wire.Component, 0, min(len(stats.RecentMissedHands), mahjongMaxMissedDisplay))
		seen := make(map[string]bool, len(stats.RecentMissedHands))
		for _, missedCode := range stats.RecentMissedHands {
			if len(missedItems) >= mahjongMaxMissedDisplay || seen[missedCode] {
				continue
			}
			parsed, parseErr := ParseMahjongHand(missedCode)
			if parseErr != nil {
				continue
			}
			seen[missedCode] = true
			shantenLabel := formatMahjongShanten(t, MahjongShanten(parsed))
			missedItems = append(missedItems, wire.Component{
				Type:      wire.ComponentRow,
				Key:       "mahjong-missed-" + missedCode,
				Title:     missedCode,
				Subtitle:  fmt.Sprintf(m.missedRowSubtitleFmt, shantenLabel),
				Value:     m.retryLabel,
				Icon:      wire.NavIconWarning,
				IconColor: "amber",
				Action:    &wire.Action{ID: mahjongRetryMissedPrefix + missedCode},
			})
		}
		if len(missedItems) > 0 {
			out = append(out, wire.Section{
				Key:   "mahjong-missed-section",
				Title: m.missedSectionTitle,
				Icon:  wire.NavIconClock,
				Items: missedItems,
			})
		}
	}

	return out
}

func mahjongAnalyzerSections(t *text, st pageState, analyzeAttempted bool) []wire.Section {
	m := t.mahjong

	formItems := []wire.Component{
		{
			Type:        wire.ComponentField,
			Key:         "mahjong-input-hand",
			Kind:        wire.FieldKindText,
			Name:        mahjongHandField,
			Label:       m.handInputLabel,
			Value:       st.MahjongAnalyzeHand,
			Placeholder: m.handInputPlaceholder,
			Detail:      m.handInputDetail,
		},
		{
			Type:        wire.ComponentField,
			Key:         "mahjong-input-visible",
			Kind:        wire.FieldKindText,
			Name:        mahjongVisibleField,
			Label:       m.visibleInputLabel,
			Value:       st.MahjongAnalyzeVis,
			Placeholder: m.visibleInputPlaceholder,
			Detail:      m.visibleInputDetail,
		},
		{
			Type:   wire.ComponentButton,
			Key:    "mahjong-analyze-submit",
			Title:  m.analyzeBtn,
			Action: &wire.Action{ID: mahjongAnalyzeSubmitAction, Submit: true},
		},
	}
	if st.MahjongAnalyzeHand != "" || st.MahjongAnalyzeVis != "" {
		formItems = append(formItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "mahjong-analyze-clear",
			Title:  m.clearBtn,
			Action: &wire.Action{ID: mahjongAnalyzeClearAction},
		})
	}

	formSection := wire.Section{
		Key:   "mahjong-analyzer-form",
		Title: m.analyzerFormTitle,
		Icon:  wire.NavIconSearch,
		Items: formItems,
	}

	presetTitles := [3]string{m.presetShapeTitle, m.presetChiitoiTitle, m.presetKokushiTitle}
	presetItems := make([]wire.Component, 0, len(mahjongClassicPresets))
	for i, preset := range mahjongClassicPresets {
		presetItems = append(presetItems, wire.Component{
			Type:   wire.ComponentButton,
			Key:    "mahjong-preset-" + preset.id,
			Title:  fmt.Sprintf(m.presetBtnFmt, presetTitles[i], preset.hand),
			Action: &wire.Action{ID: mahjongPresetPrefix + preset.id},
		})
	}
	presetsSection := wire.Section{
		Key:   "mahjong-presets-section",
		Title: m.presetsTitle,
		Icon:  wire.NavIconStar,
		Items: presetItems,
	}

	out := []wire.Section{formSection}
	if st.MahjongAnalyzeHand == "" && st.MahjongAnalyzeVis == "" && !analyzeAttempted {
		out = append(out, wire.Section{
			Key: "mahjong-analyzer-empty-section",
			Items: []wire.Component{{
				Type:   wire.ComponentEmpty,
				Key:    "mahjong-analyzer-empty",
				Title:  m.analyzerEmptyTitle,
				Detail: m.analyzerEmptyDetail,
				Icon:   wire.NavIconExtension,
			}},
		})
		return append(out, presetsSection)
	}

	hand, handCount, handErr := parseMahjongTiles(st.MahjongAnalyzeHand)
	if handErr == nil && handCount != mahjongHandSize-1 && handCount != mahjongHandSize {
		handErr = fmt.Errorf("expected 13 or 14 tiles, got %d", handCount)
	}
	var visible MahjongHand
	var visibleCount int
	if handErr == nil {
		visible, visibleCount, handErr = parseMahjongTiles(st.MahjongAnalyzeVis)
	}
	if handErr == nil {
		for tile, count := range hand {
			if count+visible[tile] > mahjongCopies {
				handErr = fmt.Errorf("hand and visible tiles exceed four copies of %s", MahjongTile(tile))
				break
			}
		}
	}

	if handErr != nil {
		out = append(out, wire.Section{
			Key:   "mahjong-analyzer-error-section",
			Title: m.analyzerResultTitle,
			Icon:  wire.NavIconWarning,
			Items: []wire.Component{{
				Type:      wire.ComponentRow,
				Key:       "mahjong-analyzer-error",
				Title:     m.invalidInputTitle,
				Subtitle:  fmt.Sprintf(m.invalidInputDetailFmt, handErr.Error()),
				Icon:      wire.NavIconWarning,
				IconColor: "red",
				Badge:     &wire.Badge{Text: m.invalidInputBadge, Tone: wire.ToneDanger},
			}},
		})
		return append(out, presetsSection)
	}

	if handCount == mahjongHandSize {
		analysis, err := AnalyzeMahjongHand(st.MahjongAnalyzeHand, st.MahjongAnalyzeVis)
		if err != nil {
			out = append(out, wire.Section{
				Key:   "mahjong-analyzer-error-section",
				Title: m.analyzerResultTitle,
				Icon:  wire.NavIconWarning,
				Items: []wire.Component{{
					Type:      wire.ComponentRow,
					Key:       "mahjong-analyzer-error",
					Title:     m.invalidInputTitle,
					Subtitle:  fmt.Sprintf(m.invalidInputDetailFmt, err.Error()),
					Icon:      wire.NavIconWarning,
					IconColor: "red",
					Badge:     &wire.Badge{Text: m.invalidInputBadge, Tone: wire.ToneDanger},
				}},
			})
			return append(out, presetsSection)
		}

		bestOpt := analysis.Discards[0]
		summaryStats := []wire.Stat{
			{Label: m.statShanten, Value: formatMahjongShantenShort(t, analysis.Shanten), Tone: mahjongShantenTone(analysis.Shanten)},
			{Label: m.statBestDiscard, Value: truncateRunes(formatBestDiscardsList(t, analysis.Discards), 40), Tone: wire.TonePositive},
			{Label: m.statBestUkeire, Value: fmt.Sprintf(m.ukeireCountFmt, bestOpt.UkeireCount, len(bestOpt.UkeireTiles))},
		}
		if visibleCount > 0 {
			summaryStats = append(summaryStats, wire.Stat{Label: m.statVisibleDeducted, Value: strconv.Itoa(visibleCount)})
		}

		resultItems := []wire.Component{
			{
				Type:  wire.ComponentStatGrid,
				Key:   "mahjong-analyzer-stats",
				Stats: summaryStats,
			},
			{
				Type:      wire.ComponentRow,
				Key:       "mahjong-analyzer-hand",
				Title:     analysis.Hand,
				Subtitle:  formatMahjongShanten(t, analysis.Shanten),
				Value:     m.tiles14Badge,
				Icon:      wire.NavIconExtension,
				IconColor: "indigo",
				Badge:     &wire.Badge{Text: formatMahjongShantenShort(t, analysis.Shanten), Tone: mahjongShantenTone(analysis.Shanten)},
			},
		}
		resultItems = append(resultItems, mahjongHandSuitRows(t, "mahjong-analyzer", hand)...)
		if visibleCount > 0 {
			resultItems = append(resultItems, wire.Component{
				Type:  wire.ComponentText,
				Key:   "mahjong-visible-note",
				Text:  fmt.Sprintf(m.visibleDeductedNote, visibleCount, visible.MPSZ()),
				Style: "secondary",
			})
		}
		resultItems = append(resultItems,
			mahjongDiscardTable(t, "mahjong-analyzer-table", analysis, nil, visibleCount),
			wire.Component{
				Type:   wire.ComponentButton,
				Key:    "mahjong-ask-ai",
				Title:  m.askAIBtn,
				Action: &wire.Action{ID: mahjongAskAIAction},
			},
		)

		out = append(out, wire.Section{
			Key:   "mahjong-analyzer-result",
			Title: m.analyzerResultTitle,
			Icon:  wire.NavIconCheck,
			Items: resultItems,
		})
		return append(out, presetsSection)
	}

	// 13-tile hand: compute exact shanten and improving draws (waits / ukeire).
	shanten, ukeireCount, ukeireTiles := analyzeMahjong13TileHand(hand, visible)
	summaryStats := []wire.Stat{
		{Label: m.statShanten, Value: formatMahjongShantenShort(t, shanten), Tone: mahjongShantenTone(shanten)},
		{Label: m.statBestUkeire, Value: fmt.Sprintf(m.ukeireCountFmt, ukeireCount, len(ukeireTiles)), Tone: wire.TonePositive},
	}
	if visibleCount > 0 {
		summaryStats = append(summaryStats, wire.Stat{Label: m.statVisibleDeducted, Value: strconv.Itoa(visibleCount)})
	}
	resultItems := []wire.Component{
		{
			Type:  wire.ComponentStatGrid,
			Key:   "mahjong-analyzer-stats",
			Stats: summaryStats,
		},
		{
			Type:      wire.ComponentRow,
			Key:       "mahjong-analyzer-hand",
			Title:     hand.MPSZ(),
			Subtitle:  formatMahjongShanten(t, shanten),
			Value:     m.tiles13Badge,
			Icon:      wire.NavIconExtension,
			IconColor: "indigo",
			Badge:     &wire.Badge{Text: formatMahjongShantenShort(t, shanten), Tone: mahjongShantenTone(shanten)},
		},
	}
	resultItems = append(resultItems, mahjongHandSuitRows(t, "mahjong-analyzer", hand)...)
	if visibleCount > 0 {
		resultItems = append(resultItems, wire.Component{
			Type:  wire.ComponentText,
			Key:   "mahjong-visible-note",
			Text:  fmt.Sprintf(m.visibleDeductedNote, visibleCount, visible.MPSZ()),
			Style: "secondary",
		})
	}
	rows13 := make([][]string, 0, len(ukeireTiles))
	for _, u := range ukeireTiles {
		rows13 = append(rows13, []string{
			formatMahjongTile(t, u.Tile),
			strconv.Itoa(u.Remaining),
		})
	}
	resultItems = append(resultItems,
		wire.Component{
			Type: wire.ComponentTable,
			Key:  "mahjong-analyzer-13-table",
			Columns: []wire.TableColumn{
				{Title: m.colUkeireTiles, Align: wire.TableAlignStart},
				{Title: m.colRemaining, Align: wire.TableAlignEnd},
			},
			Rows:    rows13,
			Caption: m.hand13Note,
		},
	)

	out = append(out, wire.Section{
		Key:   "mahjong-analyzer-result",
		Title: m.analyzerResultTitle,
		Icon:  wire.NavIconCheck,
		Items: resultItems,
	})
	return append(out, presetsSection)
}

func (a *app) mahjongDiscardAction(t *text, st pageState, rawTile string) (*wire.ActionResult, error) {
	if !st.Mahjong || st.MahjongHand == "" || a.stores.topics == nil {
		return nil, invalid(t.invalidAction)
	}
	st.MahjongMode = mahjongModeTrainer

	// Guard against double-recording if the active hand has already been answered.
	if st.MahjongPick != "" {
		return &wire.ActionResult{
			View: a.mahjongPage(a.steamData, t, st, false),
		}, nil
	}

	tile, ok := parseSingleMahjongTile(rawTile)
	if !ok {
		return nil, invalid(t.invalidAction)
	}
	analysis, err := AnalyzeMahjongHand(st.MahjongHand, "")
	if err != nil {
		return nil, invalid(t.invalidAction)
	}
	idx := slices.IndexFunc(analysis.Discards, func(d MahjongDiscard) bool { return d.Discard == tile })
	if idx < 0 {
		return nil, invalid(t.invalidAction)
	}
	if _, err := a.stores.topics.RecordMahjongAttempt(analysis, tile); err != nil {
		return nil, &ext.Error{Code: "internal", Message: t.mahjong.recordFailed}
	}
	st.MahjongPick = tile.String()
	toast := t.mahjong.suboptimalToast
	if analysis.Discards[idx].Best {
		toast = t.mahjong.optimalToast
	}
	return &wire.ActionResult{
		View:  a.mahjongPage(a.steamData, t, st, false),
		Toast: toast,
	}, nil
}

func buildMahjongReviewSummary(analysis MahjongAnalysis) string {
	var parts []string
	parts = append(parts, fmt.Sprintf("Shanten: %d", analysis.Shanten))
	limit := min(len(analysis.Discards), 5)
	candidates := make([]string, 0, limit)
	for i := 0; i < limit; i++ {
		opt := analysis.Discards[i]
		mark := ""
		if opt.Best {
			mark = "*"
		}
		candidates = append(candidates, fmt.Sprintf("%s%s (shanten %d, %d ukeire: %s)",
			mark, opt.Discard.String(), opt.Shanten, opt.UkeireCount, formatMahjongUkeireTiles(opt.UkeireTiles)))
	}
	if len(candidates) > 0 {
		parts = append(parts, "Top discards: "+strings.Join(candidates, "; "))
	}
	return cleanText(strings.Join(parts, " | "), 2000)
}

func (a *app) mahjongAskAIAction(t *text, st pageState) (*wire.ActionResult, error) {
	if !st.Mahjong || a.stores.topics == nil {
		return nil, invalid(t.invalidAction)
	}
	mode := normalizedMahjongMode(st.MahjongMode)
	handCode := st.MahjongHand
	visibleCode := ""
	picked := st.MahjongPick
	if mode == mahjongModeAnalyzer {
		handCode = st.MahjongAnalyzeHand
		visibleCode = st.MahjongAnalyzeVis
		picked = ""
	}
	analysis, err := AnalyzeMahjongHand(handCode, visibleCode)
	if err != nil {
		return nil, invalid(t.mahjong.reviewRequires14)
	}

	var notes []string
	if strings.TrimSpace(visibleCode) != "" {
		if vis, visCount, visErr := parseMahjongTiles(visibleCode); visErr == nil && visCount > 0 {
			notes = append(notes, "Visible tiles: "+vis.MPSZ())
		}
	}
	if strings.Contains(handCode, "0") {
		notes = append(notes, "Original input (with red fives): "+strings.TrimSpace(handCode))
	}
	if picked != "" {
		if tile, ok := parseSingleMahjongTile(picked); ok {
			if idx := slices.IndexFunc(analysis.Discards, func(d MahjongDiscard) bool { return d.Discard == tile }); idx >= 0 {
				opt := analysis.Discards[idx]
				notes = append(notes, fmt.Sprintf("User discard: %s (shanten %d, %d ukeire, optimal=%t)",
					opt.Discard.String(), opt.Shanten, opt.UkeireCount, opt.Best))
			}
		}
	}

	if err := a.stores.topics.SetContext(ActiveTopicContext{
		Kind:            "mahjong_review",
		AppID:           mahjongSoulAppID,
		GameName:        "Mahjong Soul",
		HandCode:        analysis.Hand,
		AnalysisSummary: buildMahjongReviewSummary(analysis),
		Notes:           cleanText(strings.Join(notes, " | "), 1000),
	}, a.clock()); err != nil {
		return nil, &ext.Error{Code: "internal", Message: t.topics.contextSaveFailed}
	}
	return &wire.ActionResult{
		OpenURL: topicComposeURL(mahjongReviewPromptID, mahjongReviewPromptText),
	}, nil
}

func mahjongHubEntryRow(t *text, stats MahjongPracticeStats) wire.Component {
	m := t.mahjong
	row := wire.Component{
		Type:      wire.ComponentRow,
		Key:       "topics-tool-mahjong",
		Title:     m.hubCardTitle,
		Subtitle:  m.hubCardSubtitle,
		Icon:      wire.NavIconExtension,
		IconColor: "indigo",
		Badge:     &wire.Badge{Text: t.topics.localBadge, Tone: wire.TonePositive},
		Action:    &wire.Action{ID: openMahjongAction},
	}
	if stats.TotalAttempts > 0 {
		pct := float64(stats.OptimalHits) * 100 / float64(stats.TotalAttempts)
		row.Value = fmt.Sprintf(m.hubStatsFmt, stats.TotalAttempts, pct)
	}
	return row
}
