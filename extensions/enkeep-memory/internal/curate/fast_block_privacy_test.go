package curate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
)

func TestRunFastBlockChats(t *testing.T) {
	lines := []fastPrivacyLine{
		{self: true, text: "I already told you to label the synthetic seed trays"},
		{self: false, text: "synthetic assistant acknowledgement"},
	}
	cases := []struct {
		name  string
		block []string
	}{
		{name: "chat id", block: []string{"persona-synthetic-privacy"}},
		{name: "chat display name", block: []string{"Synthetic Privacy Assistant"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder := newFastPrivacyCurator(t, lines, nil)
			c.Cfg.BlockChats = append([]string(nil), tc.block...)

			n, err := c.RunFast(context.Background())
			if err != nil {
				t.Fatalf("RunFast: %v", err)
			}
			if n != 0 {
				t.Fatalf("blocked chat was read %d time(s), want 0", n)
			}
			if raws := recorder.rawDailyRequests(); len(raws) != 0 {
				t.Fatalf("blocked chat reached the model with %d request(s)", len(raws))
			}
			requireNoFastObserve(t, c)
			requireFastSeenProgress(t, c)
		})
	}
}

func TestRunFastBlockSenders(t *testing.T) {
	const blockedSpeaker = "Synthetic Blocked Sender"
	const blockedContext = "synthetic blocked sender context sentence"
	const blockedReply = "synthetic blocked sender acknowledgement sentence"
	const ordinaryCue = "I already told you to water the synthetic ferns at dusk"

	t.Run("blocked sender lines never enter the request", func(t *testing.T) {
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{speaker: blockedSpeaker, text: blockedContext},
			{self: true, text: ordinaryCue},
			{speaker: blockedSpeaker, text: blockedReply},
		}, nil)
		c.Cfg.BlockSenders = []string{"blocked sender"}

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 1 {
			t.Fatalf("visible ordinary unit was read %d time(s), want 1", n)
		}
		requireFastPrivacyTexts(t, recorder.dailyLines(),
			[]string{ordinaryCue},
			[]string{blockedContext, blockedReply},
		)
		requireFastCursorToLastLine(t, c)
		requireFastReads(t, c, 1)
	})

	t.Run("a cue from a blocked sender cannot admit the unit", func(t *testing.T) {
		const ownerSpeaker = "Synthetic Owner"
		const ownerCue = "I already told you to keep the synthetic ferns dry"
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{speaker: ownerSpeaker, text: ownerCue},
		}, nil)
		c.Cfg.BlockSenders = []string{ownerSpeaker}

		u := loadSyntheticPrivacyUnit(t, c)
		selfLine := 0
		for _, l := range u.Lines {
			if l.Speaker == ownerSpeaker {
				selfLine = l.N
			}
		}
		if selfLine == 0 {
			t.Fatal("synthetic owner line not found")
		}
		if got := u.Who[selfLine]; got != entry.WhoSelf {
			t.Fatalf("synthetic owner line resolved to %q, want %q; test cannot prove cue suppression", got, entry.WhoSelf)
		}

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 0 {
			t.Fatalf("blocked sender cue admitted %d unit(s), want 0", n)
		}
		if raws := recorder.rawDailyRequests(); len(raws) != 0 {
			t.Fatalf("blocked sender reached the model with %d request(s)", len(raws))
		}
		requireNoFastObserve(t, c)
		requireFastSeenProgress(t, c)
	})

	t.Run("empty block lists preserve all lines", func(t *testing.T) {
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: ordinaryCue},
			{speaker: blockedSpeaker, text: blockedReply},
		}, nil)
		c.Cfg.BlockChats = []string{""}
		c.Cfg.BlockSenders = []string{""}

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 1 {
			t.Fatalf("unit with empty block lists was read %d time(s), want 1", n)
		}
		requireFastPrivacyTexts(t, recorder.dailyLines(),
			[]string{ordinaryCue, blockedReply}, nil,
		)
	})
}

func TestRunFastPrivateFactCue(t *testing.T) {
	text := "my title is now " + syntheticPrivacyMarker
	if !MatchesFastFactCue(text) {
		t.Fatal("synthetic fact cue does not match the fact matcher")
	}
	c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{{self: true, text: text}}, []string{syntheticPrivacyMarker})
	c.Cfg.SettleV2 = SettleV2Shadow

	n, err := c.RunFast(context.Background())
	if err != nil {
		t.Fatalf("RunFast: %v", err)
	}
	if n != 0 {
		t.Fatalf("private fact cue admitted %d unit(s), want 0", n)
	}
	if raws := recorder.rawDailyRequests(); len(raws) != 0 {
		t.Fatalf("private fact cue reached the model with %d request(s)", len(raws))
	}
	requireNoFastObserve(t, c)
	requireFastSeenProgress(t, c)

	scan := scanFastUnitCues(loadSyntheticPrivacyUnit(t, c), 0, false, true, true, true, c.Config())
	if scan.factCueHits != 0 || scan.hitFact {
		t.Fatalf("private fact line incremented fast_fact_cue_hits=%d hitFact=%v, want 0/false", scan.factCueHits, scan.hitFact)
	}
}

func TestBuildDigestRequestFiltersPrivateMetadata(t *testing.T) {
	const ordinaryPinned = "synthetic ordinary pinned watering schedule"
	const privatePinned = "synthetic private pinned fact " + syntheticPrivacyMarker
	const ordinaryName = "Synthetic Privacy Assistant"
	const privateName = "Synthetic Private Name " + syntheticPrivacyMarker

	unit := func(name, pinned string) *Unit {
		return &Unit{
			Ref:    fastPrivacyRef,
			Entity: "chats",
			Day:    fastPrivacyDay,
			Meta: kbsrc.Meta{
				ID:     "persona-synthetic-privacy",
				Source: "persona",
				Kind:   "assistant",
				Name:   name,
				Pinned: pinned,
			},
			Lines: []norm.Line{{N: 1, Time: "09:00", Speaker: norm.Me, Body: "synthetic ordinary line"}},
		}
	}
	decision := triage.Decision{
		Chat: fastPrivacyRef, Name: ordinaryName, Kind: "assistant",
		Action: triage.Include, Shown: map[int]bool{1: true},
	}

	cases := []struct {
		name         string
		chatName     string
		pinned       string
		wantChatName string
		wantPinned   []string
	}{
		{
			name:         "private pinned line is dropped",
			chatName:     ordinaryName,
			pinned:       ordinaryPinned + "\n" + privatePinned,
			wantChatName: ordinaryName,
			wantPinned:   []string{ordinaryPinned},
		},
		{
			name:         "private chat name is blanked everywhere",
			chatName:     privateName,
			pinned:       ordinaryPinned,
			wantChatName: "",
			wantPinned:   []string{ordinaryPinned},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			u := unit(tc.chatName, tc.pinned)
			k := &known{}
			snap := digestReqSnapshot{cfg: Config{PrivateKeywords: []string{syntheticPrivacyMarker}}, lang: "en"}
			req, key := buildDigestRequest(snap, u, decision, nil, k)

			if strings.Contains(req.User, syntheticPrivacyMarker) {
				t.Fatalf("private metadata remains in raw request JSON: %s", req.User)
			}
			var in schema.DailyInput
			if err := json.Unmarshal([]byte(req.User), &in); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if in.ChatName != tc.wantChatName {
				t.Errorf("ChatName = %q, want %q", in.ChatName, tc.wantChatName)
			}
			if len(in.Pinned) != len(tc.wantPinned) {
				t.Fatalf("Pinned = %q, want %q", in.Pinned, tc.wantPinned)
			}
			for i := range tc.wantPinned {
				if in.Pinned[i] != tc.wantPinned[i] {
					t.Errorf("Pinned[%d] = %q, want %q", i, in.Pinned[i], tc.wantPinned[i])
				}
			}
			for _, ent := range in.Known {
				if ent.Type == "chat" && ent.Name != tc.wantChatName {
					t.Errorf("known chat entity name = %q, want %q", ent.Name, tc.wantChatName)
				}
			}
			wantKey := dailyDoneKeyWithLang("en", u, decision, k)
			if key != wantKey {
				t.Errorf("request key = %s, want line-signature key %s", key, wantKey)
			}
		})
	}

	t.Run("empty privacy list preserves metadata verbatim", func(t *testing.T) {
		u := unit(privateName, ordinaryPinned+"\n"+privatePinned)
		snap := digestReqSnapshot{cfg: Config{}, lang: "en"}
		req, _ := buildDigestRequest(snap, u, decision, nil, &known{})
		if !strings.Contains(req.User, syntheticPrivacyMarker) {
			t.Fatal("control request lost the synthetic marker without privacy keywords")
		}
		var in schema.DailyInput
		if err := json.Unmarshal([]byte(req.User), &in); err != nil {
			t.Fatalf("decode control request: %v", err)
		}
		if in.ChatName != privateName {
			t.Errorf("ChatName = %q, want unchanged %q", in.ChatName, privateName)
		}
		if len(in.Pinned) != 2 || in.Pinned[0] != ordinaryPinned || in.Pinned[1] != privatePinned {
			t.Errorf("Pinned = %q, want both original lines", in.Pinned)
		}
	})
}
