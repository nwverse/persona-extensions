package wa

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestStoreDedupSearchLIDMergeAndStorageCap(t *testing.T) {
	st, err := OpenStore("")
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer st.Close()

	base := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

	// 1. Insert live message and replay duplicate -> no duplicate row, unread incremented only once.
	m1 := Message{
		ChatJID:    "12025550101@s.whatsapp.net",
		ID:         "MSG001",
		SenderJID:  "12025550101@s.whatsapp.net",
		SenderName: "Alice",
		Type:       "TEXT",
		Text:       "Let's discuss the quarterly roadmap tomorrow",
		At:         base,
	}
	ins1, err := st.UpsertMessage(m1, Chat{Name: "Alice"}, true)
	if err != nil || !ins1 {
		t.Fatalf("first upsert: (%v, %v)", ins1, err)
	}
	ins2, err := st.UpsertMessage(m1, Chat{Name: "Alice"}, true)
	if err != nil || ins2 {
		t.Fatalf("duplicate upsert should return inserted=false: (%v, %v)", ins2, err)
	}
	ch, ok, err := st.GetChat("12025550101@s.whatsapp.net")
	if err != nil || !ok || ch.UnreadCount != 1 {
		t.Fatalf("chat unread count = %d (ok=%v err=%v), want 1", ch.UnreadCount, ok, err)
	}

	// 2. Insert an older history backfill message -> must NOT overwrite chat.LastMsgID.
	mOld := Message{
		ChatJID:    "12025550101@s.whatsapp.net",
		ID:         "MSG000",
		SenderJID:  "12025550101@s.whatsapp.net",
		SenderName: "Alice",
		Type:       "TEXT",
		Text:       "昨天发给你的发布计划请查收",
		At:         base.Add(-24 * time.Hour),
	}
	if _, err := st.UpsertMessage(mOld, Chat{Name: "Alice"}, false); err != nil {
		t.Fatalf("older upsert: %v", err)
	}
	ch, _, _ = st.GetChat("12025550101@s.whatsapp.net")
	if ch.LastMsgID != "MSG001" {
		t.Fatalf("older backfill overwrote LastMsgID: got %q, want MSG001", ch.LastMsgID)
	}

	// 3. FTS5 search for English AND CJK substring search for Chinese.
	hitsEN, err := st.SearchMessages("quarterly roadmap", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(hitsEN) != 1 || hitsEN[0].Message.ID != "MSG001" {
		t.Fatalf("English FTS5 search failed: hits=%+v err=%v", hitsEN, err)
	}
	hitsZH, err := st.SearchMessages("发布计划", "", time.Time{}, time.Time{}, 10)
	if err != nil || len(hitsZH) != 1 || hitsZH[0].Message.ID != "MSG000" {
		t.Fatalf("Chinese search failed: hits=%+v err=%v", hitsZH, err)
	}

	// 4. Edit updates text AND FTS5 index.
	if err := st.ApplyEdit("12025550101@s.whatsapp.net", "MSG001", "Updated milestone schedule"); err != nil {
		t.Fatalf("ApplyEdit: %v", err)
	}
	hitsOld, _ := st.SearchMessages("quarterly", "", time.Time{}, time.Time{}, 10)
	if len(hitsOld) != 0 {
		t.Fatalf("FTS5 still matched pre-edit text: %+v", hitsOld)
	}
	hitsNew, _ := st.SearchMessages("milestone", "", time.Time{}, time.Time{}, 10)
	if len(hitsNew) != 1 || !hitsNew[0].Message.Edited {
		t.Fatalf("FTS5 did not match edited text: %+v", hitsNew)
	}

	// 5. Reactions add and remove cleanly.
	if err := st.ApplyReaction("12025550101@s.whatsapp.net", "MSG001", "12025550199@s.whatsapp.net", "👍"); err != nil {
		t.Fatalf("ApplyReaction add: %v", err)
	}
	gotMsg, ok, _ := st.GetMessage("12025550101@s.whatsapp.net", "MSG001")
	if !ok || gotMsg.Reactions["12025550199@s.whatsapp.net"] != "👍" {
		t.Fatalf("reaction not stored: %+v", gotMsg.Reactions)
	}
	_ = st.ApplyReaction("12025550101@s.whatsapp.net", "MSG001", "12025550199@s.whatsapp.net", "")
	gotMsg, _, _ = st.GetMessage("12025550101@s.whatsapp.net", "MSG001")
	if len(gotMsg.Reactions) != 0 {
		t.Fatalf("reaction not removed: %+v", gotMsg.Reactions)
	}

	// 6. LID -> Phone JID merge consolidates chat, messages, and contact without duplication.
	lidJID := "44556677@lid"
	pnJID := "12025550122@s.whatsapp.net"
	_, _ = st.UpsertMessage(Message{ChatJID: lidJID, ID: "L1", SenderJID: lidJID, SenderName: "Bob", Text: "From LID", At: base}, Chat{Name: "Bob"}, true)
	_, _ = st.UpsertMessage(Message{ChatJID: pnJID, ID: "P1", SenderJID: pnJID, SenderName: "Bob", Text: "From PN", At: base.Add(time.Minute)}, Chat{Name: "Bob"}, true)
	_, _ = st.UpsertMessage(Message{ChatJID: lidJID, ID: "P1", SenderJID: lidJID, SenderName: "Bob", Text: "Duplicate P1", At: base.Add(time.Minute)}, Chat{Name: "Bob"}, false)

	if err := st.PutLIDMapping(lidJID, pnJID); err != nil {
		t.Fatalf("PutLIDMapping: %v", err)
	}
	if _, exists, _ := st.GetChat(lidJID); !exists {
		t.Fatal("GetChat(lid) should transparently resolve to merged PN chat")
	}
	mergedMsgs, _, err := st.ReadMessages(pnJID, "", time.Time{}, time.Time{}, 10)
	if err != nil || len(mergedMsgs) != 2 {
		t.Fatalf("expected 2 deduplicated merged messages, got %d (%v)", len(mergedMsgs), err)
	}
	if mergedMsgs[0].ID != "L1" || mergedMsgs[0].SenderJID != pnJID || mergedMsgs[1].ID != "P1" {
		t.Fatalf("unexpected merged messages: %+v", mergedMsgs)
	}

	// 7. Storage cap enforcement prunes oldest messages while keeping newest message per chat.
	for i := range 25 {
		_, err := st.UpsertMessage(Message{
			ChatJID:    "120363000000001@g.us",
			ID:         fmt.Sprintf("G%03d", i),
			SenderJID:  "12025550101@s.whatsapp.net",
			SenderName: "Alice",
			Text:       fmt.Sprintf("group message number %d", i),
			At:         base.Add(time.Duration(i) * time.Minute),
		}, Chat{Kind: "group", Name: "Alpha Group"}, false)
		if err != nil {
			t.Fatalf("insert group msg %d: %v", i, err)
		}
	}
	pruned, err := st.EnforceStorageCap(context.Background(), 0, 10)
	if err != nil || pruned == 0 {
		t.Fatalf("EnforceStorageCap: pruned=%d err=%v, want >0", pruned, err)
	}
	remaining, _ := st.MessageCount("")
	if remaining > 10 {
		t.Fatalf("remaining messages %d exceeded cap 10", remaining)
	}
	// Newest group message must survive pruning.
	if _, ok, _ := st.GetMessage("120363000000001@g.us", "G024"); !ok {
		t.Fatal("newest message G024 should be preserved during storage cap pruning")
	}

	// 8. Account switch wipes previous account's local index cleanly.
	if err := st.ResetForAccount("12025550199@s.whatsapp.net"); err != nil {
		t.Fatalf("ResetForAccount(A): %v", err)
	}
	if err := st.ResetForAccount("12025550188@s.whatsapp.net"); err != nil {
		t.Fatalf("ResetForAccount(B): %v", err)
	}
	if cnt, _ := st.MessageCount(""); cnt != 0 {
		t.Fatalf("expected index wiped on account switch, got %d messages", cnt)
	}
}

func TestEnforceStorageCapBackfillAndChatAnchors(t *testing.T) {
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

	t.Run("backfill_preserves_newest_by_ts_not_seq", func(t *testing.T) {
		st, err := OpenStore("")
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		defer st.Close()

		dmJID := "12025550131@s.whatsapp.net"
		// Insert live newest message first (gets the smallest seq).
		if _, err := st.UpsertMessage(Message{
			ChatJID:    dmJID,
			ID:         "NEWEST",
			SenderJID:  dmJID,
			SenderName: "Alice",
			Text:       "latest launch confirmation",
			At:         base.Add(2 * time.Hour),
		}, Chat{Name: "Alice"}, true); err != nil {
			t.Fatalf("upsert NEWEST: %v", err)
		}
		// Backfill older historical messages later (get larger seq values).
		for i := 1; i <= 5; i++ {
			if _, err := st.UpsertMessage(Message{
				ChatJID:    dmJID,
				ID:         fmt.Sprintf("BF%02d", i),
				SenderJID:  dmJID,
				SenderName: "Alice",
				Text:       fmt.Sprintf("archived backfill payload %d", i),
				At:         base.Add(-time.Duration(6-i) * time.Hour),
			}, Chat{Name: "Alice"}, false); err != nil {
				t.Fatalf("upsert BF%02d: %v", i, err)
			}
		}

		newestBefore, ok, err := st.GetMessage(dmJID, "NEWEST")
		if err != nil || !ok {
			t.Fatalf("GetMessage(NEWEST) before cap: ok=%v err=%v", ok, err)
		}
		backfillLatestSeq, ok, err := st.GetMessage(dmJID, "BF05")
		if err != nil || !ok {
			t.Fatalf("GetMessage(BF05) before cap: ok=%v err=%v", ok, err)
		}
		if newestBefore.Seq >= backfillLatestSeq.Seq {
			t.Fatalf("expected NEWEST seq (%d) < backfilled BF05 seq (%d)", newestBefore.Seq, backfillLatestSeq.Seq)
		}

		pruned, err := st.EnforceStorageCap(context.Background(), 0, 1)
		if err != nil {
			t.Fatalf("EnforceStorageCap: %v", err)
		}
		if pruned != 5 {
			t.Fatalf("pruned = %d, want 5", pruned)
		}

		if _, ok, _ := st.GetMessage(dmJID, "NEWEST"); !ok {
			t.Fatal("newest message NEWEST was pruned instead of older backfilled rows")
		}
		for i := 1; i <= 5; i++ {
			id := fmt.Sprintf("BF%02d", i)
			if _, ok, _ := st.GetMessage(dmJID, id); ok {
				t.Fatalf("older backfilled message %s should have been pruned", id)
			}
		}

		ch, ok, err := st.GetChat(dmJID)
		if err != nil || !ok || ch.LastMsgID != "NEWEST" {
			t.Fatalf("chat LastMsgID = %q (ok=%v err=%v), want NEWEST", ch.LastMsgID, ok, err)
		}
		if _, ok, _ := st.GetMessage(dmJID, ch.LastMsgID); !ok {
			t.Fatalf("chat LastMsgID %q is orphaned", ch.LastMsgID)
		}
		if hits, err := st.SearchMessages("launch confirmation", dmJID, time.Time{}, time.Time{}, 5); err != nil || len(hits) != 1 || hits[0].Message.ID != "NEWEST" {
			t.Fatalf("FTS search for NEWEST after prune = %+v (err=%v)", hits, err)
		}
		if hits, err := st.SearchMessages("archived backfill", dmJID, time.Time{}, time.Time{}, 5); err != nil || len(hits) != 0 {
			t.Fatalf("pruned backfill still searchable in FTS: %+v (err=%v)", hits, err)
		}
	})

	t.Run("prunes_oldest_by_ts_asc_seq_asc_and_breaks_ts_ties_by_seq", func(t *testing.T) {
		st, err := OpenStore("")
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		defer st.Close()

		chatJID := "12025550132@s.whatsapp.net"
		sameNewTS := base.Add(time.Hour)
		sameOldTS := base.Add(-2 * time.Hour)

		// Insert two messages sharing the newest timestamp: TIE_SECOND has higher seq.
		for _, id := range []string{"TIE_FIRST", "TIE_SECOND"} {
			if _, err := st.UpsertMessage(Message{
				ChatJID:    chatJID,
				ID:         id,
				SenderJID:  chatJID,
				SenderName: "Bob",
				Text:       "tie newest " + id,
				At:         sameNewTS,
			}, Chat{Name: "Bob"}, true); err != nil {
				t.Fatalf("upsert %s: %v", id, err)
			}
		}
		// Backfill two messages sharing an older timestamp (OLD_A gets smaller seq than OLD_B).
		for _, id := range []string{"OLD_A", "OLD_B"} {
			if _, err := st.UpsertMessage(Message{
				ChatJID:    chatJID,
				ID:         id,
				SenderJID:  chatJID,
				SenderName: "Bob",
				Text:       "tie old " + id,
				At:         sameOldTS,
			}, Chat{Name: "Bob"}, false); err != nil {
				t.Fatalf("upsert %s: %v", id, err)
			}
		}
		// Backfill the earliest message last so it has the highest seq overall.
		if _, err := st.UpsertMessage(Message{
			ChatJID:    chatJID,
			ID:         "OLDEST",
			SenderJID:  chatJID,
			SenderName: "Bob",
			Text:       "earliest backfilled row",
			At:         base.Add(-3 * time.Hour),
		}, Chat{Name: "Bob"}, false); err != nil {
			t.Fatalf("upsert OLDEST: %v", err)
		}

		// With 5 rows and maxRows=4, toDelete = 5 - 4 + max(4/10, 1) = 2:
		// must evict OLDEST (smallest ts) and OLD_A (same old ts, smaller seq) first.
		pruned, err := st.EnforceStorageCap(context.Background(), 0, 4)
		if err != nil || pruned != 2 {
			t.Fatalf("first EnforceStorageCap: pruned=%d err=%v, want 2", pruned, err)
		}
		for _, gone := range []string{"OLDEST", "OLD_A"} {
			if _, ok, _ := st.GetMessage(chatJID, gone); ok {
				t.Fatalf("expected %s to be pruned in (ts ASC, seq ASC) order", gone)
			}
		}
		for _, kept := range []string{"OLD_B", "TIE_FIRST", "TIE_SECOND"} {
			if _, ok, _ := st.GetMessage(chatJID, kept); !ok {
				t.Fatalf("expected %s to remain after partial prune", kept)
			}
		}

		// Prune down to 1 row: must evict OLD_B and TIE_FIRST, keeping TIE_SECOND (greatest (ts, seq)).
		pruned, err = st.EnforceStorageCap(context.Background(), 0, 1)
		if err != nil || pruned != 2 {
			t.Fatalf("second EnforceStorageCap: pruned=%d err=%v, want 2", pruned, err)
		}
		if _, ok, _ := st.GetMessage(chatJID, "TIE_SECOND"); !ok {
			t.Fatal("TIE_SECOND (largest seq at newest ts) should be preserved")
		}
		for _, gone := range []string{"OLD_B", "TIE_FIRST"} {
			if _, ok, _ := st.GetMessage(chatJID, gone); ok {
				t.Fatalf("expected %s to be pruned", gone)
			}
		}
		ch, ok, _ := st.GetChat(chatJID)
		if !ok || ch.LastMsgID != "TIE_SECOND" {
			t.Fatalf("chat LastMsgID = %q (ok=%v), want TIE_SECOND", ch.LastMsgID, ok)
		}
	})

	t.Run("protects_last_msg_id_and_last_mention_id_anchors", func(t *testing.T) {
		st, err := OpenStore("")
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		defer st.Close()

		groupJID := "120363000000002@g.us"
		senderJID := "12025550134@s.whatsapp.net"

		// Insert an active @mention, a newer middle message, and the newest message.
		for _, m := range []Message{
			{ChatJID: groupJID, ID: "G_MENTION", SenderJID: senderJID, SenderName: "Carol", Text: "@you please review", At: base.Add(10 * time.Minute), MentionedMe: true},
			{ChatJID: groupJID, ID: "G_MID", SenderJID: senderJID, SenderName: "Carol", Text: "follow up note", At: base.Add(20 * time.Minute)},
			{ChatJID: groupJID, ID: "G_NEWEST", SenderJID: senderJID, SenderName: "Carol", Text: "latest group update", At: base.Add(30 * time.Minute)},
			// Backfill older messages (including an older mention that must not replace LastMentionID).
			{ChatJID: groupJID, ID: "G_OLD_MENTION", SenderJID: senderJID, SenderName: "Carol", Text: "@you older ping", At: base.Add(-2 * time.Hour), MentionedMe: true},
			{ChatJID: groupJID, ID: "G_BF1", SenderJID: senderJID, SenderName: "Carol", Text: "backfill one", At: base.Add(-1 * time.Hour)},
			{ChatJID: groupJID, ID: "G_BF2", SenderJID: senderJID, SenderName: "Carol", Text: "backfill two", At: base.Add(-30 * time.Minute)},
		} {
			if _, err := st.UpsertMessage(m, Chat{Kind: "group", Name: "Beta Group"}, false); err != nil {
				t.Fatalf("upsert %s: %v", m.ID, err)
			}
		}

		// Also construct a DM where LastMsgID points to an earlier-seq tie message (via replay at equal ts).
		dmJID := "12025550133@s.whatsapp.net"
		sameTS := base.Add(40 * time.Minute)
		for _, m := range []Message{
			{ChatJID: dmJID, ID: "DM_TIE_1", SenderJID: dmJID, SenderName: "Dave", Text: "first tie", At: sameTS},
			{ChatJID: dmJID, ID: "DM_TIE_2", SenderJID: dmJID, SenderName: "Dave", Text: "second tie", At: sameTS},
			{ChatJID: dmJID, ID: "DM_TIE_1", SenderJID: dmJID, SenderName: "Dave", Text: "first tie updated", At: sameTS},
			{ChatJID: dmJID, ID: "DM_BF", SenderJID: dmJID, SenderName: "Dave", Text: "older dm backfill", At: base.Add(-4 * time.Hour)},
		} {
			if _, err := st.UpsertMessage(m, Chat{Name: "Dave"}, false); err != nil {
				t.Fatalf("upsert %s: %v", m.ID, err)
			}
		}

		pruned, err := st.EnforceStorageCap(context.Background(), 0, 1)
		if err != nil {
			t.Fatalf("EnforceStorageCap: %v", err)
		}
		if pruned != 5 {
			t.Fatalf("pruned = %d, want 5 (4 group + 1 dm)", pruned)
		}

		// Group chat: newest message and active LastMentionID must both survive; all other rows pruned.
		gChat, ok, err := st.GetChat(groupJID)
		if err != nil || !ok {
			t.Fatalf("GetChat(group): ok=%v err=%v", ok, err)
		}
		if gChat.LastMsgID != "G_NEWEST" || gChat.LastMentionID != "G_MENTION" {
			t.Fatalf("group anchors = (last=%q, mention=%q), want (G_NEWEST, G_MENTION)", gChat.LastMsgID, gChat.LastMentionID)
		}
		for _, kept := range []string{"G_NEWEST", "G_MENTION"} {
			if _, ok, _ := st.GetMessage(groupJID, kept); !ok {
				t.Fatalf("expected protected group anchor %s to survive", kept)
			}
		}
		for _, gone := range []string{"G_OLD_MENTION", "G_BF1", "G_BF2", "G_MID"} {
			if _, ok, _ := st.GetMessage(groupJID, gone); ok {
				t.Fatalf("expected older group message %s to be pruned", gone)
			}
		}
		gMsgs, _, err := st.ReadMessages(groupJID, "", time.Time{}, time.Time{}, 10)
		if err != nil || len(gMsgs) != 2 || gMsgs[0].ID != "G_MENTION" || gMsgs[1].ID != "G_NEWEST" {
			t.Fatalf("ReadMessages(group) after prune = %+v (err=%v)", gMsgs, err)
		}

		// DM chat: both newest (ts, seq) row DM_TIE_2 and LastMsgID anchor DM_TIE_1 must survive; DM_BF pruned.
		dmChat, ok, err := st.GetChat(dmJID)
		if err != nil || !ok || dmChat.LastMsgID != "DM_TIE_1" {
			t.Fatalf("GetChat(dm): last=%q ok=%v err=%v, want DM_TIE_1", dmChat.LastMsgID, ok, err)
		}
		for _, kept := range []string{"DM_TIE_1", "DM_TIE_2"} {
			if _, ok, _ := st.GetMessage(dmJID, kept); !ok {
				t.Fatalf("expected protected dm row %s to survive", kept)
			}
		}
		if _, ok, _ := st.GetMessage(dmJID, "DM_BF"); ok {
			t.Fatal("expected DM_BF to be pruned")
		}
	})
}

func TestUpsertChatPreservesSummaryOnMetadataHint(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("metadata_hint_does_not_wipe_existing_summary_or_cap_anchor", func(t *testing.T) {
		st, err := OpenStore("")
		if err != nil {
			t.Fatalf("OpenStore: %v", err)
		}
		defer st.Close()

		chatJID := "12025550141@s.whatsapp.net"
		tOld := base.Add(-10 * time.Minute)
		tReal := base
		tHint := base.Add(30 * time.Minute)

		// Insert an older message and a real latest message (establishing LastMsgID anchor).
		for _, m := range []Message{
			{ChatJID: chatJID, ID: "M_OLD", SenderJID: chatJID, SenderName: "Alice", Text: "older hello", At: tOld},
			{ChatJID: chatJID, ID: "M_REAL", SenderJID: chatJID, SenderName: "Alice", Text: "real preview", At: tReal},
		} {
			if _, err := st.UpsertMessage(m, Chat{Name: "Alice"}, false); err != nil {
				t.Fatalf("UpsertMessage(%s): %v", m.ID, err)
			}
		}

		// A metadata-only history-sync chatHint with a newer LastMsgTS and empty LastMsgID
		// must update chat metadata (e.g. Name/UnreadCount) without clearing LastMsg* fields.
		if err := st.UpsertChat(Chat{
			JID:         chatJID,
			Name:        "Alice Updated",
			UnreadCount: 3,
			LastMsgTS:   tHint,
		}); err != nil {
			t.Fatalf("UpsertChat(hint): %v", err)
		}

		chat, ok, err := st.GetChat(chatJID)
		if err != nil || !ok {
			t.Fatalf("GetChat: ok=%v err=%v", ok, err)
		}
		if chat.Name != "Alice Updated" || chat.UnreadCount != 3 {
			t.Fatalf("metadata not merged: name=%q unread=%d", chat.Name, chat.UnreadCount)
		}
		if chat.LastMsgID != "M_REAL" || !chat.LastMsgTS.Equal(tReal) || chat.LastMsgText != "real preview" || chat.LastMsgFrom != "Alice" || chat.LastMsgMine {
			t.Fatalf("summary overwritten by metadata hint: id=%q ts=%v text=%q from=%q mine=%v",
				chat.LastMsgID, chat.LastMsgTS, chat.LastMsgText, chat.LastMsgFrom, chat.LastMsgMine)
		}

		// EnforceStorageCap must still protect the LastMsgID anchor row while pruning older rows.
		pruned, err := st.EnforceStorageCap(context.Background(), 0, 1)
		if err != nil {
			t.Fatalf("EnforceStorageCap: %v", err)
		}
		if pruned != 1 {
			t.Fatalf("pruned = %d, want 1", pruned)
		}
		if _, ok, _ := st.GetMessage(chatJID, "M_REAL"); !ok {
			t.Fatal("expected LastMsgID anchor M_REAL to survive EnforceStorageCap")
		}
		if _, ok, _ := st.GetMessage(chatJID, "M_OLD"); ok {
			t.Fatal("expected older message M_OLD to be pruned")
		}

		// UpsertChat carrying a real LastMsgID and newer LastMsgTS must still update all summary fields.
		tNewer := base.Add(45 * time.Minute)
		if err := st.UpsertChat(Chat{
			JID:         chatJID,
			LastMsgID:   "M_EXPLICIT",
			LastMsgTS:   tNewer,
			LastMsgText: "explicit summary",
			LastMsgFrom: "me",
			LastMsgMine: true,
		}); err != nil {
			t.Fatalf("UpsertChat(explicit): %v", err)
		}
		chat, ok, err = st.GetChat(chatJID)
		if err != nil || !ok {
			t.Fatalf("GetChat after explicit upsert: ok=%v err=%v", ok, err)
		}
		if chat.LastMsgID != "M_EXPLICIT" || !chat.LastMsgTS.Equal(tNewer) || chat.LastMsgText != "explicit summary" || chat.LastMsgFrom != "me" || !chat.LastMsgMine {
			t.Fatalf("explicit summary not applied: id=%q ts=%v text=%q from=%q mine=%v",
				chat.LastMsgID, chat.LastMsgTS, chat.LastMsgText, chat.LastMsgFrom, chat.LastMsgMine)
		}
	})

	t.Run("empty_chat_hint_ts_advances_and_converges_on_real_messages", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			chatID string
			order  []Message
		}{
			{
				name:   "oldest_to_newest",
				chatID: "12025550142@s.whatsapp.net",
				order: []Message{
					{ChatJID: "12025550142@s.whatsapp.net", ID: "M_1", SenderJID: "12025550142@s.whatsapp.net", SenderName: "Bob", Text: "first", At: base.Add(-20 * time.Minute)},
					{ChatJID: "12025550142@s.whatsapp.net", ID: "M_2", SenderJID: "12025550142@s.whatsapp.net", SenderName: "Bob", Text: "second latest", At: base.Add(-5 * time.Minute)},
				},
			},
			{
				name:   "newest_to_oldest",
				chatID: "12025550143@s.whatsapp.net",
				order: []Message{
					{ChatJID: "12025550143@s.whatsapp.net", ID: "M_2", SenderJID: "12025550143@s.whatsapp.net", SenderName: "Bob", Text: "second latest", At: base.Add(-5 * time.Minute)},
					{ChatJID: "12025550143@s.whatsapp.net", ID: "M_1", SenderJID: "12025550143@s.whatsapp.net", SenderName: "Bob", Text: "first", At: base.Add(-20 * time.Minute)},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st, err := OpenStore("")
				if err != nil {
					t.Fatalf("OpenStore: %v", err)
				}
				defer st.Close()

				tHint1 := base.Add(10 * time.Minute)
				tHint2 := base.Add(25 * time.Minute)
				if err := st.UpsertChat(Chat{JID: tc.chatID, Name: "Bob", LastMsgTS: tHint1}); err != nil {
					t.Fatalf("UpsertChat(hint1): %v", err)
				}
				if err := st.UpsertChat(Chat{JID: tc.chatID, Name: "Bob", LastMsgTS: tHint2}); err != nil {
					t.Fatalf("UpsertChat(hint2): %v", err)
				}
				emptyChat, ok, err := st.GetChat(tc.chatID)
				if err != nil || !ok {
					t.Fatalf("GetChat(empty): ok=%v err=%v", ok, err)
				}
				if emptyChat.LastMsgID != "" || !emptyChat.LastMsgTS.Equal(tHint2) {
					t.Fatalf("empty chat sort ts = (%q, %v), want (%q, %v)", emptyChat.LastMsgID, emptyChat.LastMsgTS, "", tHint2)
				}

				for _, m := range tc.order {
					if _, err := st.UpsertMessage(m, Chat{Name: "Bob"}, false); err != nil {
						t.Fatalf("UpsertMessage(%s): %v", m.ID, err)
					}
				}
				got, ok, err := st.GetChat(tc.chatID)
				if err != nil || !ok {
					t.Fatalf("GetChat(after): ok=%v err=%v", ok, err)
				}
				wantTS := base.Add(-5 * time.Minute)
				if got.LastMsgID != "M_2" || !got.LastMsgTS.Equal(wantTS) || got.LastMsgText != "second latest" || got.LastMsgFrom != "Bob" || got.LastMsgMine {
					t.Fatalf("converged summary = (id=%q ts=%v text=%q from=%q mine=%v), want M_2 at %v",
						got.LastMsgID, got.LastMsgTS, got.LastMsgText, got.LastMsgFrom, got.LastMsgMine, wantTS)
				}
			})
		}
	})
}
