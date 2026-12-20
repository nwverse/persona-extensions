package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestDigestTrialRepeatedCredential(t *testing.T) {
	for name, repeat := range map[string]string{
		"plain": "BluePond987", "case": "bluepond987", "spaced": "Blue Pond 987", "width": "ＢｌｕｅＰｏｎｄ９８７",
	} {
		t.Run(name, func(t *testing.T) {
			s, h, clock := rdDigestEnv(t)
			_, clips := rdNewRecord(t, s, "trial", []string{"密码是“BluePond987”。", "再念一遍 " + repeat + "。", "整理合成记录。"}, clock.now().Add(-time.Hour))
			h.reply = func(_ int, p wire.ModelCompleteParams) (string, error) {
				return rdProposalJSON(t, recordDigest{Title: "合成记录", Summary: digestFact{Text: "整理合成记录。", Evidence: []string{clips[2].Key}}}), nil
			}
			result, err := s.action(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{
				Contribution: "rayneo", Placement: "extension_page", Action: "record_digest_trial",
			}})
			if err != nil {
				t.Fatal(err)
			}
			check := func(where, text string) {
				if strings.Contains(text, repeat) || strings.Contains(text, "BluePond987") {
					t.Errorf("known credential reached %s", where)
				}
			}
			for _, p := range h.captured() {
				check("model input", rdPromptText(p))
			}
			check("trial display", string(encode(result)))
		})
	}
}

func TestDigestKnownCredentialInTrialReply(t *testing.T) {
	s, h, clock := rdDigestEnv(t)
	_, clips := rdNewRecord(t, s, "echo", []string{"密码是“BluePond987”。", "整理合成记录。"}, clock.now().Add(-time.Hour))
	h.reply = func(_ int, p wire.ModelCompleteParams) (string, error) {
		if strings.Contains(rdPromptText(p), "BluePond987") {
			t.Error("original credential reached model")
		}
		return rdProposalJSON(t, recordDigest{Title: "blue pond９８７", Summary: digestFact{
			Text: "整理合成记录。", Evidence: []string{clips[1].Key},
		}}), nil
	}
	result, err := s.action(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{
		Contribution: "rayneo", Placement: "extension_page", Action: "record_digest_trial",
	}})
	if err != nil || h.callCount() != 1 {
		t.Fatal("a redacted trial with safe evidence must reach the fake model once")
	}
	if strings.Contains(string(encode(result)), "blue pond９８７") {
		t.Error("credential variant reached the trial display")
	}
}

func digestDue(t *testing.T) (*importer, *rdModelHub, *rdClock, string) {
	t.Helper()
	s, h, clock := rdTagDigestEnv(t)
	at := time.Now().Add(-20 * time.Minute).UnixMilli()
	id := rdRecordID("scope")
	contextPoll(t, s, syntheticItem("scope", "one", "整理合成记录。", at))
	clock.add(16 * time.Minute)
	h.reply = func(_ int, p wire.ModelCompleteParams) (string, error) {
		return rdProposalJSON(t, recordDigest{Title: "合成记录", Summary: digestFact{
			Text: "整理合成记录。", Evidence: []string{rdClipKey(id, "one")},
		}}), nil
	}
	return s, h, clock, id
}

func checkDigestDelivery(t *testing.T, s *importer, id string, want int) {
	t.Helper()
	rows := tagCollect(t, s).Things
	requireFixedSetupRow(t, rows)
	got := realRows(rows)
	if len(got) != want || want == 1 && got[0].Thread != recordDisplayThread(id) {
		t.Errorf("got %d real cards, want %d on the digest thread", len(got), want)
	}
}

func TestDigestDeliveryNeedsFirstPoll(t *testing.T) {
	s, h, clock := rdTagDigestEnv(t)
	id, clips := rdNewStampedRecord(t, s, "first", []string{"合成记录。"}, clock.now().Add(-time.Minute))
	rdObserve(t, s)
	clock.add(16 * time.Minute)
	h.reply = func(_ int, _ wire.ModelCompleteParams) (string, error) {
		return rdProposalJSON(t, recordDigest{Title: "合成记录", Summary: digestFact{
			Text: "合成记录。", Evidence: []string{clips[0].Key},
		}}), nil
	}
	rdRunAction(t, s)
	checkDigestDelivery(t, s, id, 0)
	contextPoll(t, s)
	checkDigestDelivery(t, s, id, 1)
}

func TestDigestDeliveryNeedsCurrentSync(t *testing.T) {
	for _, mode := range []string{"corrupt", "blocked", "missing", "rebuilding", "restart", "restart-rebuilding"} {
		t.Run(mode, func(t *testing.T) {
			s, _, clock, id := digestDue(t)
			contextPoll(t, s)
			checkDigestDelivery(t, s, id, 1)
			switch mode {
			case "corrupt":
				if err := os.WriteFile(s.statusPath(), []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := s.gatewayScheduled(t.Context(), nil, wire.ScheduleRunParams{}); err == nil {
					t.Fatal("corrupt health allowed sync")
				}
			case "blocked":
				if err := writePrivate(s.statusPath(), gatewayStatus{Blocked: true}); err != nil {
					t.Fatal(err)
				}
			case "missing":
				if err := os.Remove(s.statusPath()); err != nil {
					t.Fatal(err)
				}
			case "rebuilding", "restart-rebuilding":
				if err := s.beginContext(); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(mode, "restart") {
				s, _ = rdRestartDigestImporter(t, s, clock)
				if err := s.startOfficial(time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			checkDigestDelivery(t, s, id, 0)
			if mode == "corrupt" || mode == "blocked" {
				if err := os.Remove(s.statusPath()); err != nil {
					t.Fatal(err)
				}
			}
			contextPoll(t, s)
			checkDigestDelivery(t, s, id, 1)
		})
	}
}

func TestDigestOversizeIsolationAndRecovery(t *testing.T) {
	s, h, _, id := digestDue(t)
	at := time.Now().Add(-time.Minute).UnixMilli()
	var items []json.RawMessage
	for i := range 8 {
		items = append(items, syntheticItem("scope", fmt.Sprint(i), strings.Repeat("b", maxText), at))
	}
	if st := contextPoll(t, s, items...); st.Oversized != 1 {
		t.Fatal("expected oversize isolation")
	}
	if h.callCount() != 0 {
		t.Error("oversized session reached model")
	}
	checkDigestDelivery(t, s, id, 0)
	contextPoll(t, s)
	if h.callCount() != 1 {
		t.Fatal("an eligible record did not recover on a clean poll")
	}
	checkDigestDelivery(t, s, id, 1)
	contextPoll(t, s, items...)
	checkDigestDelivery(t, s, id, 0)
}

func TestDigestScopeSkipsExcludedSessionWithoutBlockingSibling(t *testing.T) {
	s, h, clock := rdTagDigestEnv(t)
	now := time.Now()
	old := rdRecordID("old")
	valid := rdRecordID("valid")
	contextPoll(t, s, syntheticItem("old", "one", "早期合成原文。", now.Add(-20*time.Minute).UnixMilli()))
	clock.add(time.Minute)
	contextPoll(t, s, syntheticItem("valid", "one", "整理合成记录。", now.Add(-time.Minute).UnixMilli()))
	clock.add(16 * time.Minute)
	h.reply = func(_ int, p wire.ModelCompleteParams) (string, error) {
		if rdPromptHas(p, rdClipKey(old, "one")) || !rdPromptHas(p, rdClipKey(valid, "one")) {
			t.Error("wrong session selected")
		}
		return rdProposalJSON(t, recordDigest{Title: "合成记录", Summary: digestFact{
			Text: "整理合成记录。", Evidence: []string{rdClipKey(valid, "one")},
		}}), nil
	}
	page := syntheticPage("")
	page.Window = encode(gatewayWindow{From: now.Add(-5 * time.Minute).UnixMilli(), To: now.UnixMilli()})
	installPages(t, s, page)
	gateRun(t, s)
	if h.callCount() != 1 {
		t.Fatal("excluded older session blocked eligible sibling")
	}
	checkDigestDelivery(t, s, valid, 1)
}

func TestDigestNarrowWindow(t *testing.T) {
	for _, mode := range []string{"due", "completed", "absent"} {
		t.Run(mode, func(t *testing.T) {
			s, h, _, id := digestDue(t)
			if mode == "completed" {
				contextPoll(t, s)
				checkDigestDelivery(t, s, id, 1)
			}
			name := filepath.Join(s.gatewayBase(), id+".json")
			before, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			calls := h.callCount()
			now := time.Now()
			p := syntheticPage("", syntheticItem("scope", "two", "另一段合成记录。", now.Add(-time.Minute).UnixMilli()))
			if mode == "absent" {
				p = syntheticPage("")
			}
			p.Window = encode(gatewayWindow{From: now.Add(-5 * time.Minute).UnixMilli(), To: now.UnixMilli()})
			installPages(t, s, p)
			st := gateRun(t, s)
			if mode != "absent" && st.Quarantined != 1 {
				t.Fatal("expected the older session to be quarantined")
			}
			if h.callCount() != calls {
				t.Error("automatic summary used an out-of-window record")
			}
			checkDigestDelivery(t, s, id, 0)
			if after, err := os.ReadFile(name); err != nil || !bytes.Equal(before, after) {
				t.Fatal("quarantined source changed")
			}
		})
	}
}
