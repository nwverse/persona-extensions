package convsrc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestHubAdmitsSupervisorSpaceAndHealthTaskConversations(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 10, h, m, 0, 0, time.UTC) }
	msgsByID := map[string][]wire.AssistantMessage{
		"c-sup-human": {
			{Seq: 1, At: at(10, 0), Role: "user", Text: "本周先优先完成覆盖率补齐，长尾等案例够了再看"},
			{Seq: 2, At: at(10, 1), Role: "assistant", Text: "收到，按这个优先级排期。"},
		},
		"c-sup-relay": {
			{Seq: 1, At: at(10, 5), Role: "user", Text: "（占位主管经主对话转）自动同步日报"},
			{Seq: 2, At: at(10, 6), Role: "user", Text: "[scheduled] 定时巡检任务，汇总节点状态"},
			{Seq: 3, At: at(10, 7), Role: "assistant", Text: "巡检已完成，无异常。"},
		},
		"c-space-ext": {
			{Seq: 1, At: at(11, 0), Role: "user", Text: "核对一下本月固定订阅周期"},
			{Seq: 2, At: at(11, 1), Role: "assistant", Text: "已整理 4 项周期订阅。"},
		},
		"workout-20261110": {
			{Seq: 1, At: at(12, 0), Role: "user", Text: "开始本次训练复盘任务，请按模板询问用户训练部位和体感"},
			{Seq: 2, At: at(12, 1), Role: "assistant", Text: "今天练了什么？体感如何？"},
			{Seq: 3, At: at(12, 2), Role: "user", Text: "今天跑了 5 公里，左膝有点紧，接下来两天改低强度恢复"},
		},
		"workout-20261111": {
			{Seq: 1, At: at(12, 10), Role: "user", Text: "开始本次训练复盘任务，请按模板询问用户训练部位和体感"},
			{Seq: 2, At: at(12, 11), Role: "assistant", Text: "等待用户回复。"},
		},
	}

	hub := hubFor(t, map[string]func(json.RawMessage) (any, error){
		"assistant.conversations": func(json.RawMessage) (any, error) {
			return map[string]any{
				"items": []map[string]any{
					{"id": "c-main", "title": "主对话", "main": true, "origin": "user", "updated": at(9, 0)},
					{"id": "c-sup-human", "title": "占位岗位甲对话", "origin": "spawned", "updated": at(10, 2)},
					{"id": "c-sup-relay", "title": "后台自动中继", "origin": "spawned", "updated": at(10, 8)},
					{"id": "c-space-ext", "title": "空间讨论", "origin": "extension", "space": "finance", "updated": at(11, 2)},
					{"id": "workout-20261110", "title": "SPACE:health 训练复盘", "origin": "task", "space": "health", "updated": at(12, 5)},
					{"id": "workout-20261111", "title": "SPACE:health 无回复任务", "origin": "task", "space": "health", "updated": at(12, 12)},
					{"id": "c-task-plain", "title": "常规巡检任务", "origin": "task", "updated": at(13, 0)},
				},
				"total": 7,
			}, nil
		},
		"assistant.messages": func(raw json.RawMessage) (any, error) {
			var p wire.AssistantMessagesParams
			_ = json.Unmarshal(raw, &p)
			return wire.AssistantMessagesResult{Messages: msgsByID[p.ID]}, nil
		},
	})

	src := With(emptySource{}, Hub{H: hub}, time.UTC)
	ctx := context.Background()
	since := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	es, err := src.Recent(ctx, since, time.Time{})
	if err != nil {
		t.Fatalf("Recent: %v", err)
	}
	var gotIDs []string
	for _, e := range es {
		gotIDs = append(gotIDs, e.ID)
	}
	slices.Sort(gotIDs)
	wantIDs := []string{"persona-c-main", "persona-c-space-ext", "persona-c-sup-human", "persona-workout-20261110"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("admitted conversations = %v, want %v", gotIDs, wantIDs)
	}

	if sp := src.SpaceOf("persona-c-main"); sp != "" {
		t.Errorf("main space = %q, want empty", sp)
	}
	if sp := src.SpaceOf("persona-c-space-ext"); sp != "finance" {
		t.Errorf("extension space = %q, want finance", sp)
	}
	if sp := src.SpaceOf("persona-workout-20261110"); sp != "health" {
		t.Errorf("workout space = %q, want health", sp)
	}

	// Verify automated task launch prompt was stripped from workout-20261110 while keeping human input.
	dayRes, err := src.Day(ctx, "persona-workout-20261110", "2026-11-10")
	if err != nil {
		t.Fatalf("Day(workout-20261110): %v", err)
	}
	if len(dayRes.Messages) != 2 {
		t.Fatalf("workout messages = %+v, want 2 (assistant question + human reply)", dayRes.Messages)
	}
}

func TestTranscriptsSpawnedExtensionAndSpaceTask(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "proj-a")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	writeRecs := func(sid string, lines ...string) {
		t.Helper()
		var out []string
		for _, l := range lines {
			out = append(out, l)
		}
		if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(joinLines(out)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkRec := func(sid, typ, at, content string) string {
		m := map[string]any{
			"type":      typ,
			"timestamp": at,
			"sessionId": sid,
			"message":   map[string]any{"role": typ, "content": content},
		}
		b, _ := json.Marshal(m)
		return string(b)
	}

	const (
		sidRelay  = "aaaa1111-0000-0000-0000-000000000001"
		sidHealth = "workout-20261110"
		sidExt    = "bbbb2222-0000-0000-0000-000000000002"
	)
	// Automated-only spawned transcript (no real human user input).
	writeRecs(sidRelay,
		mkRec(sidRelay, "user", "2026-11-10T08:00:00Z", "[scheduled] 定时巡检开始"),
		mkRec(sidRelay, "assistant", "2026-11-10T08:01:00Z", "巡检完成"),
	)
	// Health space task transcript with real human reply.
	writeRecs(sidHealth,
		mkRec(sidHealth, "user", "2026-11-10T09:00:00Z", "开始本次训练复盘任务，请按模板询问"),
		mkRec(sidHealth, "assistant", "2026-11-10T09:01:00Z", "今天训练状态如何？"),
		mkRec(sidHealth, "user", "2026-11-10T09:02:00Z", "深蹲五组完成，睡眠质量比前两天好"),
	)
	// Extension space transcript.
	writeRecs(sidExt,
		mkRec(sidExt, "user", "2026-11-10T10:00:00Z", "整理本月账单提醒周期"),
		mkRec(sidExt, "assistant", "2026-11-10T10:01:00Z", "好的。"),
	)

	tr := &Transcripts{
		Dir: dir,
		Origins: map[string]string{
			sidRelay:  "spawned",
			sidHealth: "task",
			sidExt:    "extension",
		},
		Spaces: map[string]string{
			sidHealth: "health",
			sidExt:    "finance",
		},
	}
	src := With(emptySource{}, tr, time.UTC)
	es, err := src.Recent(context.Background(), time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC), time.Time{})
	if err != nil {
		t.Fatalf("Recent: %v", err)
	}
	var gotIDs []string
	for _, e := range es {
		gotIDs = append(gotIDs, e.ID)
	}
	slices.Sort(gotIDs)
	wantIDs := []string{"persona-bbbb2222", "persona-workout-"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("transcripts admitted = %v, want %v", gotIDs, wantIDs)
	}
	if sp := src.SpaceOf("persona-workout-"); sp != "health" {
		t.Errorf("health task space = %q, want health", sp)
	}
	if sp := src.SpaceOf("persona-bbbb2222"); sp != "finance" {
		t.Errorf("extension space = %q, want finance", sp)
	}
}

func TestInferSpace(t *testing.T) {
	for _, tc := range []struct {
		id, title, want string
	}{
		{"c-1", "SPACE:health 训练复盘", "health"},
		{"c-2", "[space:finance] 月度对账", "finance"},
		{"workout-20261130", "晨跑复盘", "health"},
		{"c-3", "普通工作讨论", ""},
	} {
		if got := InferSpace(tc.id, tc.title); got != tc.want {
			t.Errorf("InferSpace(%q, %q) = %q, want %q", tc.id, tc.title, got, tc.want)
		}
	}
}

func joinLines(ss []string) string {
	out := ""
	for _, s := range ss {
		out += s + "\n"
	}
	return out
}

// A2 regression: assistant.conversations is asked with include_archived=true, and an archived user-opened
// conversation is read exactly like a live one (the flag is what makes the hub list archived conversations).
func TestHubConversationsIncludesArchived(t *testing.T) {
	var params wire.AssistantConversationsParams
	hub := hubFor(t, map[string]func(json.RawMessage) (any, error){
		"assistant.conversations": func(raw json.RawMessage) (any, error) {
			if err := json.Unmarshal(raw, &params); err != nil {
				t.Fatal(err)
			}
			var rawMap map[string]any
			if err := json.Unmarshal(raw, &rawMap); err != nil {
				t.Fatal(err)
			}
			if rawMap["include_archived"] != true {
				t.Errorf("request payload %s must carry include_archived=true", string(raw))
			}
			return wire.AssistantConversationsResult{Items: []wire.AssistantConversation{
				{ID: "c-archived", Title: "archived placeholder ops chat", Origin: "user", Archived: true,
					Updated: time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)},
				{ID: "c-live", Title: "live placeholder chat", Origin: "user",
					Updated: time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC)},
			}, Total: 2}, nil
		},
	})
	since := time.Date(2026, 11, 12, 0, 0, 0, 0, time.UTC)
	cs, err := (Hub{H: hub}).Conversations(context.Background(), since, time.Time{})
	if err != nil {
		t.Fatalf("Conversations: %v", err)
	}
	if !params.IncludeArchived {
		t.Fatalf("parsed params %+v: IncludeArchived must be true", params)
	}
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	slices.Sort(ids)
	if want := []string{"c-archived", "c-live"}; !slices.Equal(ids, want) {
		t.Fatalf("conversations = %v, want %v (archived one must not be dropped)", ids, want)
	}
}
