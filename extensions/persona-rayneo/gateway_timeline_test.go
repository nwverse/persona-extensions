package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestGatewayTimelinePreview(t *testing.T) {
	const first = "上午核对了场地。"
	const second = "下午检查了灯光。"
	long := strings.Repeat("场地布置", 40)
	for _, tc := range []struct{ text, want string }{
		{first + second + "晚间收尾。", first + second},
		{first + long, first + "…"},
		{long, short(long, 120)},
		{first + second + "更正，活动已取消。", recordDisplayV2LongFactHint},
		{long + "活动已改期。", recordDisplayV2LongFactHint},
	} {
		if got := gatewayClipPreview(tc.text, 120); got != tc.want {
			t.Errorf("preview = %q, want %q", got, tc.want)
		}
	}
	decision := recordDisplayV2Fact{text: "确定场地。"}
	followup := recordDisplayV2Fact{text: "复核场地。"}
	for _, tc := range []struct {
		p             recordDisplayV2Prepared
		preview, hint string
	}{
		{recordDisplayV2Prepared{decisions: []recordDisplayV2Fact{decision}}, "决定：确定场地。", ""},
		{recordDisplayV2Prepared{followups: []recordDisplayV2Fact{followup}}, "后续：复核场地。", ""},
		{recordDisplayV2Prepared{summary: &recordDisplayV2Fact{text: first}, followups: []recordDisplayV2Fact{followup}}, first, "后续：复核场地。"},
		{recordDisplayV2Prepared{topics: []recordDisplayV2Fact{{text: first}}, decisions: []recordDisplayV2Fact{decision}}, "要点：" + first, "决定：确定场地。"},
	} {
		preview, hint := gatewayPreview(tc.p)
		if preview != tc.preview || hint != tc.hint {
			t.Fatalf("preview %q, hint %q", preview, hint)
		}
	}
}

func TestGatewayTimelineFullDayAndInterval(t *testing.T) {
	z := zoneOf("Asia/Shanghai")
	day := todayInZone(z)
	date := day.Format(time.DateOnly)
	var entries []gatewayEntry
	for i := range 80 {
		at := day.Add(time.Duration(4+i) * time.Hour)
		if i >= 20 {
			at = day.Add(time.Hour*23 + time.Duration(i-20)*time.Second)
		}
		id := hashID(fmt.Sprint("session-", i))
		x := rdLine(rdClipKey(id, "first"), "场地布置已核对。", at)
		x.End = at.Add(58 * time.Minute).UnixMilli()
		keys := []string{x.Key}
		fact := digestFact{Text: x.Text, Evidence: keys}
		p, ok := recordDisplayV2Prepare(recordDisplayV2Input{
			Key: id, GeneratedAt: x.End, Lines: []digestLine{{ID: x.Key, Text: x.Text, At: x.At, End: x.End}},
			Digest:   recordDigest{Title: fmt.Sprintf("场地布置%d", i+1), Summary: fact, Followups: []digestFact{{Text: "复核场地。", Evidence: keys}}},
			Chapters: []recordDisplayV2Chapter{{Title: "场地布置", Summary: fact, Lines: keys}},
		}, recordDisplayV2Options{summaryEvidenceMost: 2, evidencePerFact: 2})
		if !ok || len(p.chapters) != 1 {
			t.Fatal("invalid synthetic digest")
		}
		entries = append(entries, gatewayEntry{group: segment{Key: id, From: x.At, To: x.End, Scene: "meeting", Lines: []line{x}}, digest: p})
	}
	for _, platform := range rdJournalPlatforms {
		t.Run(platform, func(t *testing.T) {
			render := func(st readerState, count int) *wire.View {
				t.Helper()
				v := &wire.View{Title: "智记", Filter: calendar(day, day)}
				gatewayDayPage(v, entries[:count], nil, z, &st, "今天 · "+day.Format("2006年1月2日")+" · UTC+8", date)
				fitJournal(v, platform)
				if v.Tabs != nil {
					t.Fatal("gateway day view kept duplicate week tabs")
				}
				checkVisualView(t, v)
				return v
			}
			v := render(readerState{}, 20)
			if len(v.Sections[1].Items) != 6 || len(v.Sections[0].Items[2].Series[0].Points) > 12 {
				t.Fatal("review or chart overflow")
			}
			rows := detailRows(v)
			if len(rows) != 20 || firstMore(v) != nil || rows[0].Value != "" || !strings.HasPrefix(rows[0].Subtitle, "04:00 – 04:58 · ") || rows[0].Title != "场地布置1" || rows[19].Value != "" || !strings.HasPrefix(rows[19].Subtitle, "23:00 – 23:58 · ") || rows[19].Title != "场地布置20" || v.Sections[len(v.Sections)-1].Footer != gatewayTimelineBoundary {
				t.Fatal("the first batch must reach the last digest of the day")
			}
			seen := 0
			for _, sec := range v.Sections {
				for i, row := range sec.Items {
					if !strings.HasSuffix(row.Key, "-topic") {
						continue
					}
					items := sec.Items[i:]
					want := gatewaySpan(entries[seen].group, z) + " · 58 分钟 · 1 章 · 1 条原文"
					if row.Subtitle != want || row.Value != "" ||
						row.Badge == nil || row.Badge.Text != "1 项后续" || len(items) < 3 || items[1].Text != "场地布置已核对。" || items[2].Text != "> **待核对后续** · 复核场地。" || items[2].Type != wire.ComponentMarkdown {
						t.Fatalf("wrong full card %s: %+v", row.Key, row)
					}
					seen++
				}
			}
			if seen != 20 {
				t.Fatal("timeline rows", seen)
			}
			v = render(readerState{Page: 100}, len(entries))
			var tail readerState
			if json.Unmarshal([]byte(jump(t, v, "interval")), &tail) != nil || !tail.valid() || tail.Day != date || tail.Offset != len(detailRows(v)) || tail.Offset < 20 {
				t.Fatal("bad digest interval")
			}
			last := render(tail, len(entries))
			if last.Sections[2].Key == "highlights" {
				t.Fatal("repeated highlights")
			}
			t.Logf("interval at %d, nodes including management %d / %d", tail.Offset, 3+journalCost(v.Sections...), 3+journalCost(last.Sections...))
			keys := append(detailRowKeys(v), detailRowKeys(last)...)
			if len(keys) != len(entries) || rdButtonByKey(last, "t-continue") != nil {
				t.Fatal("missing interval tail")
			}
			for i, entry := range entries {
				if keys[i] != timeKey(entry.group.Key, i)+"-topic" {
					t.Fatalf("wrong digest index %d", i)
				}
			}
		})
	}
}

func TestGatewayChapterTranscriptUsesOnlyResolvedKeys(t *testing.T) {
	z := zoneOf("Asia/Shanghai")
	day := todayInZone(z)
	lines := []line{
		rdLine(hashID("first"), "开场。", day),
		rdLine(hashID("outside"), "分区外的原话。", day.Add(time.Second)),
		rdLine(hashID("last"), "结束。", day.Add(2*time.Second)),
	}
	g := segment{Key: hashID("chapter-session"), Lines: lines}
	c := recordDisplayV2ChapterOut{title: "场地布置", at: lines[0].At, end: lines[2].End, lineKeys: []string{lines[0].Key, lines[2].Key}}
	st := readerState{Day: day.Format(time.DateOnly), Key: g.Key, Mode: "chapter_raw", Chapter: lines[0].Key}
	for _, platform := range rdJournalPlatforms {
		v := &wire.View{}
		if err := gatewayChapterTranscript(v, g, []recordDisplayV2ChapterOut{c}, z, &st); err != nil {
			t.Fatal(err)
		}
		fitJournal(v, platform)
		if err := wire.CheckView(v); err != nil {
			t.Fatal(err)
		}
		checkVisualView(t, v)
		rdCheckTurns(t, v, []line{lines[0], lines[2]})
		if strings.Contains(allText(v), lines[1].Text) {
			t.Fatal("unresolved line shown")
		}
	}
	g.Lines = lines[:2]
	if err := gatewayChapterTranscript(&wire.View{}, g, []recordDisplayV2ChapterOut{c}, z, &st); err == nil {
		t.Fatal("partial chapter accepted")
	}
}

func TestGatewaySummaryStreamOversizedFactAndChapters(t *testing.T) {
	s, hub, _ := rdDigestEnv(t)
	z := zoneOf("Asia/Shanghai")
	day := todayInZone(z)
	g := segment{Key: hashID("oversize"), From: day.UnixMilli(), To: day.Add(time.Minute).UnixMilli(), Scene: "unknown"}
	// Stress the renderer beyond the production evidence cap. A single
	// block must split before it exceeds the native topology budget.
	fact := recordDisplayV2Fact{text: "确认场地。"}
	for i := range 310 {
		fact.evidence = append(fact.evidence, recordDisplayV2Evidence{at: g.From, quote: fmt.Sprintf("核对第%d项。", i+1)})
	}
	p := recordDisplayV2Prepared{title: "场地验收", decisions: []recordDisplayV2Fact{fact}}
	for i := range maxRecapChapters {
		p.chapters = append(p.chapters, recordDisplayV2ChapterOut{title: "场地验收", at: g.From, end: g.To, lineKeys: []string{hashID(fmt.Sprint(i))}})
	}
	for _, platform := range rdJournalPlatforms {
		var quotes, chapters int
		for page := range 4 {
			st := readerState{Day: day.Format(time.DateOnly), Key: g.Key, DigestPage: page}
			v := &wire.View{}
			s.episodeHeader(v, g, z, st, "", p)
			gatewaySummaryStream(v, g, p, z, &st)
			fitJournal(v, platform)
			checkVisualView(t, v)
			t.Logf("detail page %d nodes %d", page+1, 1+journalCost(v.Sections...))
			if (page > 0) != (rdButtonByKey(v, "rd-digest-prev") != nil) {
				t.Fatal("wrong previous page control")
			}
			if st.DigestPage != page || len(v.Sections) < 3 || len(v.Sections[1].Items) == 0 {
				t.Fatal("empty page or stale cursor")
			}
			for _, sec := range v.Sections {
				for _, item := range sec.Items {
					if strings.HasPrefix(item.Text, "> 原话（") {
						quotes++
						if !strings.HasSuffix(item.Text, fmt.Sprintf("：核对第%d项。", quotes)) {
							t.Fatal("out-of-order quote")
						}
					}
					if item.Action != nil && item.Action.ID == "chapter_raw" {
						chapters++
						if len(sec.Items) != 2 {
							t.Fatal("split chapter")
						}
					}
				}
			}
			if rdButtonByKey(v, "rd-digest-next") == nil {
				break
			}
		}
		if quotes != len(fact.evidence) || chapters != len(p.chapters) || hub.callCount() != 0 {
			t.Fatal("missing quotes or chapters, or model called")
		}
	}
}
