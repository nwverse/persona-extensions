package stancev2

import (
	"slices"
	"sort"
	"strings"
)

const (
	anchorPreContextLines  = 6
	anchorPostContextLines = 2
)

// anchorStanceCues lists high-signal owner rebuttal, veto, condition, decision,
// and retraction cues used to prioritize anchor windows in long transcripts.
var anchorStanceCues = []string{
	// English cues
	"disagree", "reject", "veto", "won't", "cannot", "can't", "shouldn't",
	"don't", "do not", "hold off", "defer", "postpone", "instead", "only if",
	"unless", "provided that", "on condition", "i decide", "we decide", "decided",
	"i retract", "take back", "changing my mind", "no longer", "absolutely not",
	"hard no", "nope", "not doing", "drop this", "keep it", "must not",
	// CJK cues
	"不行", "不同意", "反对", "否决", "暂缓", "不要", "不能", "不行吧",
	"不赞成", "改用", "决定", "拍板", "前提", "除非", "条件是", "只要",
	"撤回", "收回", "改口", "推翻", "算了", "先别", "必须", "绝不",
}

// UnitSignalScore computes a deterministic signal-to-noise priority score so
// high-density owner decision sources (authored docs, 1:1 / small recordings,
// direct messages) are prioritized ahead of noisy large group chats under the
// per-day unit quota.
func UnitSignalScore(u Unit) int {
	score := 0
	kind := effectiveUnitKind(u)
	ownerLines := u.OwnerLineCount
	if ownerLines == 0 && len(u.OwnerLines) > 0 {
		ownerLines = len(u.OwnerLines)
	}
	totalLines := u.TotalLineCount
	if totalLines == 0 {
		totalLines = len(u.OwnerLines) + len(u.OtherLines)
		if totalLines == 0 && len(u.BodyLines) > 0 {
			totalLines = len(u.BodyLines)
		}
	}

	switch kind {
	case "doc", "space_note":
		score += 100
	case "recording":
		score += 95
		if u.MemberCount > 0 && u.MemberCount <= 4 {
			score += 15 // 1-on-1 or small discussion recording
		}
	case "dm":
		score += 92
	case "mail":
		score += 75
	case "group":
		switch {
		case u.MemberCount > 0 && u.MemberCount <= 10:
			score += 65
		case u.MemberCount > 10 && u.MemberCount <= 30:
			score += 45
		case u.MemberCount > 30:
			score += 15
		default:
			score += 40
		}
	default:
		score += 50
	}

	// Verified owner participation boosts signal substantially.
	if u.SpeakerVerified && normalizeEpistemicAuth(u.SpeakerStatus) == AuthVerifiedSelf {
		score += 25
	}
	if ownerLines > 0 {
		score += 20
		if ownerLines > 10 {
			score += 10
		} else {
			score += ownerLines
		}
		// Bonus for owner density when total lines are known.
		if totalLines > 0 {
			densityPct := (ownerLines * 100) / totalLines
			score += densityPct / 5 // up to +20
		}
	} else {
		// Units with zero owner utterances rank behind owner-participating units.
		score -= 40
	}

	// Bonus when owner lines contain rebuttal/decision cues (exchange-pair density).
	cueHits := 0
	for _, ln := range u.OwnerLines {
		if hasAnchorCue(ln) {
			cueHits++
			if cueHits >= 5 {
				break
			}
		}
	}
	score += cueHits * 6

	// Penalize noisy large groups further when owner density is low.
	if kind == "group" && u.MemberCount >= 50 && ownerLines <= 1 {
		score -= 35
	}
	return score
}

func effectiveUnitKind(u Unit) string {
	k := strings.ToLower(strings.TrimSpace(u.UnitKind))
	if k != "" {
		return k
	}
	switch {
	case strings.HasPrefix(u.Ref, "recordings/") || strings.EqualFold(u.Source, "S11"):
		return "recording"
	case strings.HasPrefix(u.Ref, "docs/") || strings.EqualFold(u.Source, "docs"):
		return "doc"
	case strings.HasPrefix(u.Ref, "spaces/") || strings.EqualFold(u.Source, "space_note"):
		return "space_note"
	case strings.HasPrefix(u.Ref, "mail/") || strings.EqualFold(u.Source, "S8"):
		return "mail"
	case u.Meta != nil && strings.TrimSpace(u.Meta.Kind) != "":
		return strings.ToLower(strings.TrimSpace(u.Meta.Kind))
	default:
		return "group"
	}
}

// RankAndQuotaUnits returns a signal-to-noise prioritized copy of units capped
// at maxUnits (when maxUnits > 0). Input slice is never mutated.
func RankAndQuotaUnits(units []Unit, maxUnits int) []Unit {
	if len(units) == 0 {
		return nil
	}
	type scored struct {
		unit  Unit
		score int
		idx   int
	}
	items := make([]scored, len(units))
	for i, u := range units {
		items[i] = scored{
			unit:  u,
			score: UnitSignalScore(u),
			idx:   i,
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		oi, oj := items[i].unit.OwnerLineCount, items[j].unit.OwnerLineCount
		if oi == 0 {
			oi = len(items[i].unit.OwnerLines)
		}
		if oj == 0 {
			oj = len(items[j].unit.OwnerLines)
		}
		if oi != oj {
			return oi > oj
		}
		if items[i].unit.Ref != items[j].unit.Ref {
			return items[i].unit.Ref < items[j].unit.Ref
		}
		return items[i].idx < items[j].idx
	})
	limit := len(items)
	if maxUnits > 0 && limit > maxUnits {
		limit = maxUnits
	}
	out := make([]Unit, limit)
	for i := 0; i < limit; i++ {
		out[i] = items[i].unit
	}
	return out
}

type windowLine struct {
	text    string
	isOwner bool
	isOther bool
	runes   int
}

type lineSpan struct {
	start int // inclusive
	end   int // exclusive
}

// BuildAnchorWindowedBody returns a body bounded by maxRunes. When the unit's
// body fits within maxRunes it is returned verbatim. When it exceeds maxRunes
// (such as long recordings or busy threads), it opens context windows around
// owner rebuttal/decision anchor lines—always pulling preceding lines forward
// so the non-owner stimulus preceding each owner turn is preserved—instead of
// naively truncating from the head.
func BuildAnchorWindowedBody(u Unit, maxRunes int) (string, bool) {
	if maxRunes <= 0 {
		maxRunes = DefaultMaxBodyRunes
	}
	trimmed := strings.TrimSpace(u.Body)
	if trimmed == "" {
		return "", false
	}
	if len([]rune(trimmed)) <= maxRunes {
		return trimmed, false
	}

	lines := buildWindowLines(u, trimmed)
	if len(lines) == 0 {
		return truncateRunesHard(trimmed, maxRunes), true
	}

	type anchorCand struct {
		idx   int
		score int
	}
	var anchors []anchorCand
	for i, ln := range lines {
		if !ln.isOwner {
			continue
		}
		sc := 10
		if hasAnchorCue(ln.text) {
			sc += 50
		}
		// Preceding non-owner turn strongly indicates a Stimulus-Response exchange.
		if i > 0 && lines[i-1].isOther {
			sc += 35
		} else if i > 1 && lines[i-2].isOther {
			sc += 20
		}
		// Slight preference for later turns where decisions often crystallize.
		sc += (i * 10) / max(1, len(lines))
		anchors = append(anchors, anchorCand{idx: i, score: sc})
	}

	if len(anchors) == 0 {
		// No owner anchors identified: preserve head + tail context within budget.
		return headTailWindow(trimmed, maxRunes), true
	}

	// Prioritize highest-signal owner anchors first when budget is tight.
	sort.SliceStable(anchors, func(i, j int) bool {
		if anchors[i].score != anchors[j].score {
			return anchors[i].score > anchors[j].score
		}
		return anchors[i].idx < anchors[j].idx
	})

	selected := make([]bool, len(lines))
	usedRunes := 0
	sepReserve := 6 // "\n...\n"

	tryIncludeLine := func(idx int) bool {
		if idx < 0 || idx >= len(lines) || selected[idx] {
			return true
		}
		need := lines[idx].runes + 1 // +1 for newline
		if usedRunes+need > maxRunes {
			return false
		}
		selected[idx] = true
		usedRunes += need
		return true
	}

	for _, a := range anchors {
		// Always try the anchor line itself first, then pull preceding stimulus
		// lines backward (closest preceding lines first), then trailing context.
		if !tryIncludeLine(a.idx) {
			continue
		}
		for off := 1; off <= anchorPreContextLines; off++ {
			if a.idx-off < 0 {
				break
			}
			if !tryIncludeLine(a.idx - off) {
				break
			}
		}
		for off := 1; off <= anchorPostContextLines; off++ {
			if a.idx+off >= len(lines) {
				break
			}
			if !tryIncludeLine(a.idx + off) {
				break
			}
		}
		if usedRunes+sepReserve >= maxRunes {
			break
		}
	}

	// Collect contiguous selected spans in chronological order.
	var spans []lineSpan
	for i := 0; i < len(lines); {
		if !selected[i] {
			i++
			continue
		}
		j := i + 1
		for j < len(lines) && selected[j] {
			j++
		}
		spans = append(spans, lineSpan{start: i, end: j})
		i = j
	}
	if len(spans) == 0 {
		// Single anchor line exceeded maxRunes: take a slice centered around the best anchor.
		return truncateRunesHard(lines[anchors[0].idx].text, maxRunes), true
	}

	var b strings.Builder
	for si, sp := range spans {
		if si > 0 {
			b.WriteString("\n...\n")
		}
		for i := sp.start; i < sp.end; i++ {
			if i > sp.start {
				b.WriteByte('\n')
			}
			b.WriteString(lines[i].text)
		}
	}
	res := b.String()
	if len([]rune(res)) > maxRunes {
		res = truncateRunesHard(res, maxRunes)
	}
	return res, true
}

func buildWindowLines(u Unit, body string) []windowLine {
	if len(u.BodyLines) > 0 {
		out := make([]windowLine, 0, len(u.BodyLines))
		for _, ln := range u.BodyLines {
			formatted := formatUnitLine(ln, len(u.OwnerLines) > 0 || len(u.OtherLines) > 0)
			if formatted == "" {
				continue
			}
			out = append(out, windowLine{
				text:    formatted,
				isOwner: ln.IsOwner,
				isOther: ln.IsOther,
				runes:   len([]rune(formatted)),
			})
		}
		if len(out) > 0 {
			return out
		}
	}

	rawLines := strings.Split(body, "\n")
	ownerNorms := make([]string, 0, len(u.OwnerLines))
	for _, ol := range u.OwnerLines {
		if n := normalizeMatchRunes(ol); len([]rune(n)) >= 2 {
			ownerNorms = append(ownerNorms, n)
		}
	}
	otherNorms := make([]string, 0, len(u.OtherLines))
	for _, ol := range u.OtherLines {
		if n := normalizeMatchRunes(ol); len([]rune(n)) >= 2 {
			otherNorms = append(otherNorms, n)
		}
	}

	out := make([]windowLine, 0, len(rawLines))
	for _, raw := range rawLines {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		isOwner := strings.HasPrefix(t, "[OWNER] ")
		isOther := strings.HasPrefix(t, "[OTHER] ")
		if !isOwner && !isOther && (len(ownerNorms) > 0 || len(otherNorms) > 0) {
			tn := normalizeMatchRunes(t)
			if tn != "" {
				if slices.ContainsFunc(ownerNorms, func(on string) bool { return strings.Contains(tn, on) }) {
					isOwner = true
				} else if slices.ContainsFunc(otherNorms, func(on string) bool { return strings.Contains(tn, on) }) {
					isOther = true
				}
			}
		}
		out = append(out, windowLine{
			text:    t,
			isOwner: isOwner,
			isOther: isOther,
			runes:   len([]rune(t)),
		})
	}
	return out
}

func formatUnitLine(ln UnitLine, hasSpeakerTags bool) string {
	txt := strings.TrimSpace(ln.Body)
	if txt == "" {
		return ""
	}
	var b strings.Builder
	if hasSpeakerTags {
		if ln.IsOwner {
			b.WriteString("[OWNER] ")
		} else if ln.IsOther {
			b.WriteString("[OTHER] ")
		}
	}
	if ln.Time != "" {
		b.WriteString(ln.Time)
		b.WriteByte(' ')
	}
	if ln.Speaker != "" {
		b.WriteString(ln.Speaker)
		b.WriteString(": ")
	}
	b.WriteString(txt)
	return b.String()
}

func hasAnchorCue(text string) bool {
	low := strings.ToLower(text)
	for _, cue := range anchorStanceCues {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func headTailWindow(s string, maxRunes int) string {
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	sep := "\n...\n"
	sepLen := len([]rune(sep))
	if maxRunes <= sepLen+2 {
		return string(rs[:maxRunes])
	}
	headLen := (maxRunes - sepLen) / 2
	tailLen := maxRunes - sepLen - headLen
	return strings.TrimSpace(string(rs[:headLen])) + sep + strings.TrimSpace(string(rs[len(rs)-tailLen:]))
}

func truncateRunesHard(s string, maxRunes int) string {
	rs := []rune(s)
	if maxRunes <= 0 || len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes])
}
