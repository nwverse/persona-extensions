package history

import (
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
)

func TestDirtySetMergeAndCompact(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := s.DirtySet()
	records := []DirtyRecord{
		{Chat: "chat-a", What: "messages", SeenAt: "2026-12-05T01:00:00Z"},
		{Chat: "chat-b", What: "messages", SeenAt: "2026-12-05T01:01:00Z"},
		{Chat: "chat-a", Source: "openwechat", What: "messages", SeenAt: "2026-12-05T01:02:00Z"},
		{Chat: "  chat-c  ", SeenAt: "2026-12-05T01:03:00Z"},
	}
	for _, rec := range records {
		if err := d.Append(rec); err != nil {
			t.Fatal(err)
		}
	}
	merged, err := d.Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 {
		t.Fatalf("merged ids = %d, want 3: %+v", len(merged), merged)
	}
	a := merged["chat-a"]
	if a.Source != "openwechat" || a.SeenAt != "2026-12-05T01:02:00Z" {
		t.Fatalf("latest chat-a record should win and keep source: %+v", a)
	}
	if _, ok := merged["chat-c"]; !ok {
		t.Fatal("chat id should be trimmed")
	}

	// Consume chat-b and chat-c; chat-a survives.
	kept, removed, err := d.Compact(map[string]bool{"chat-b": true, "chat-c": true})
	if err != nil {
		t.Fatal(err)
	}
	if kept != 1 || removed != 2 {
		t.Fatalf("compact kept=%d removed=%d, want 1/2", kept, removed)
	}
	merged, err = d.Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged["chat-a"].Chat != "chat-a" {
		t.Fatalf("after compact only chat-a must remain: %+v", merged)
	}
	// Appends after compaction land in the rewritten file and merge correctly.
	if err := d.Append(DirtyRecord{Chat: "chat-d", SeenAt: "2026-12-05T02:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	merged, _ = d.Merged()
	if len(merged) != 2 {
		t.Fatalf("append after compact: %+v", merged)
	}
}

func TestDirtySetRepairTornTail(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history", "dirty.jsonl")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := s.DirtySet()
	if err := d.Append(DirtyRecord{Chat: "good-1", SeenAt: "2026-12-05T01:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash mid-append: a partial JSON line without newline.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(`{"chat":"torn","seen_at":"2026-12-05T01:0`)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	repaired, err := d.RepairTornTail()
	if err != nil || !repaired {
		t.Fatalf("repair = %v, %v; want true,nil", repaired, err)
	}
	merged, err := d.Merged()
	if err != nil {
		t.Fatalf("merge after repair must not see torn line: %v", err)
	}
	if _, ok := merged["torn"]; ok {
		t.Fatal("torn partial record must be truncated away")
	}
	if _, ok := merged["good-1"]; !ok {
		t.Fatal("good record before torn tail must survive")
	}
	// Repair again is a no-op.
	repaired, err = d.RepairTornTail()
	if err != nil || repaired {
		t.Fatalf("second repair = %v, %v; want false,nil", repaired, err)
	}
}

func TestDirtySetConcurrentAppendCompact(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	d := s.DirtySet()
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := "chat-" + string(rune('a'+g)) + "-" + strconv.Itoa(i)
				if err := d.Append(DirtyRecord{Chat: id, SeenAt: "2026-12-05T01:00:00Z"}); err != nil {
					t.Errorf("append: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	merged, err := d.Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 400 {
		t.Fatalf("merged concurrent ids = %d, want 400", len(merged))
	}
	// Concurrent compaction against appends is exercised by the race detector in the
	// queue test; here a final compact with nothing consumed must preserve all ids.
	kept, removed, err := d.Compact(map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	if kept != 400 || removed != 0 {
		t.Fatalf("compact kept=%d removed=%d", kept, removed)
	}
}
