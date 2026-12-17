package curate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
)

type fastPrivacyLine struct {
	self bool
	text string
}

type fastPrivacyRecorder struct {
	stub.Model

	mu          sync.Mutex
	dailyInputs []schema.DailyInput
}

func (m *fastPrivacyRecorder) Complete(ctx context.Context, req model.Request) (model.Response, error) {
	if req.Step == "daily" {
		var in schema.DailyInput
		if err := json.Unmarshal([]byte(req.User), &in); err != nil {
			return model.Response{}, fmt.Errorf("decode synthetic daily request: %w", err)
		}
		m.mu.Lock()
		m.dailyInputs = append(m.dailyInputs, in)
		m.mu.Unlock()
	}
	return m.Model.Complete(ctx, req)
}

func (m *fastPrivacyRecorder) dailyLines() []schema.MsgLine {
	m.mu.Lock()
	defer m.mu.Unlock()
	var lines []schema.MsgLine
	for _, in := range m.dailyInputs {
		lines = append(lines, in.Lines...)
	}
	return lines
}

func newFastPrivacyCurator(t *testing.T, lines []fastPrivacyLine, private []string) (*Curator, *fastPrivacyRecorder) {
	t.Helper()

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/sample")); err != nil {
		t.Fatal(err)
	}
	conv := filepath.Join(dir, "chats", "persona-synthetic-privacy")
	if err := os.MkdirAll(filepath.Join(conv, "messages"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"source":"persona","kind":"assistant","name":"Synthetic Privacy Assistant","id":"persona-synthetic-privacy"}`
	if err := os.WriteFile(filepath.Join(conv, "meta.json"), []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}

	var day strings.Builder
	day.WriteString("# 2026-11-09\n\n")
	for i, line := range lines {
		speaker := "Synthetic Assistant"
		if line.self {
			speaker = "我"
		}
		fmt.Fprintf(&day, "- 09:%02d %s: %s\n", i, speaker, line.text)
	}
	if err := os.WriteFile(filepath.Join(conv, "messages", "2026-11-09.md"), []byte(day.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	fx, err := kbsrc.LoadFixture(dir)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recorder := &fastPrivacyRecorder{}
	now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	cfg := Defaults()
	cfg.PrivateKeywords = append([]string(nil), private...)
	c := &Curator{
		Src: fx, Model: recorder, St: st, Cfg: cfg, Loc: time.UTC,
		Now: func() time.Time { return now },
	}
	return c, recorder
}

func requireFastPrivacyTexts(t *testing.T, lines []schema.MsgLine, want, forbidden []string) {
	t.Helper()
	var input strings.Builder
	for _, line := range lines {
		input.WriteString(line.Text)
		input.WriteByte('\n')
	}
	got := input.String()
	for _, text := range want {
		if !strings.Contains(got, text) {
			t.Errorf("daily model input missing ordinary line %q; got %q", text, got)
		}
	}
	for _, text := range forbidden {
		if strings.Contains(got, text) {
			t.Errorf("private text %q leaked into daily model input; got %q", text, got)
		}
	}
}

// TestRunFastLinePrivacy exercises the fast path's raw-line admission. The
// fast path bypasses ordinary triage, so privacy matches must be excluded from
// cue matching, Shown, and the daily request even when every other line is
// admitted.
func TestRunFastLinePrivacy(t *testing.T) {
	private := []string{syntheticPrivacyMarker}

	t.Run("partially private unit hides matched lines and keeps ordinary lines", func(t *testing.T) {
		ordinaryContext := "synthetic ordinary context alpha for the watering routine"
		privateCue := "I already told you that " + syntheticPrivacyMarker + " must stay hidden"
		ordinaryCue := "I already told you to water the synthetic ferns at dusk"
		ordinaryClosing := "synthetic ordinary closing context omega"
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: ordinaryContext},
			{self: true, text: privateCue},
			{self: true, text: ordinaryCue},
			{self: false, text: syntheticPrivacyMarker + " appears in this assistant note too"},
			{self: false, text: ordinaryClosing},
		}, private)

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 1 {
			t.Fatalf("RunFast admitted %d unit(s), want 1", n)
		}
		lines := recorder.dailyLines()
		if len(lines) == 0 {
			t.Fatal("fast path made no daily model request")
		}
		requireFastPrivacyTexts(t, lines,
			[]string{ordinaryContext, ordinaryCue, ordinaryClosing},
			[]string{syntheticPrivacyMarker, privateCue},
		)
	})

	t.Run("cue on a private line cannot admit an otherwise quiet unit", func(t *testing.T) {
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: "synthetic ordinary context before the private correction"},
			{self: true, text: "I already told you to hide " + syntheticPrivacyMarker + " from the model"},
			{self: false, text: "synthetic ordinary acknowledgement after the private correction"},
		}, private)

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 0 {
			t.Fatalf("private cue admitted %d unit(s), want 0", n)
		}
		if lines := recorder.dailyLines(); len(lines) != 0 {
			t.Fatalf("private-only cue triggered %d daily line(s): %+v", len(lines), lines)
		}
		if len(c.St.S.Entries) != 0 {
			t.Fatalf("private-only cue left %d staged/primary entries, want 0", len(c.St.S.Entries))
		}
	})

	t.Run("fully private unit is skipped without a model call", func(t *testing.T) {
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: "I already told you this first line is " + syntheticPrivacyMarker},
			{self: false, text: "this second line also carries " + syntheticPrivacyMarker},
		}, private)

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 0 {
			t.Fatalf("fully private unit was read %d time(s), want 0", n)
		}
		if lines := recorder.dailyLines(); len(lines) != 0 {
			t.Fatalf("fully private unit reached the model with %d line(s): %+v", len(lines), lines)
		}
	})

	t.Run("ordinary unit is unchanged when privacy keywords are configured", func(t *testing.T) {
		ordinaryCue := "I already told you to label the synthetic seed trays"
		ordinaryReply := "synthetic assistant reply confirming the labels"
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: ordinaryCue},
			{self: false, text: ordinaryReply},
		}, private)

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 1 {
			t.Fatalf("ordinary unit was read %d time(s), want 1", n)
		}
		requireFastPrivacyTexts(t, recorder.dailyLines(),
			[]string{ordinaryCue, ordinaryReply}, nil,
		)
	})

	t.Run("empty privacy list preserves existing admission verbatim", func(t *testing.T) {
		visibleMarkerLine := "I already told you that " + syntheticPrivacyMarker + " is ordinary when no keyword is configured"
		ordinaryReply := "synthetic assistant reply with the same " + syntheticPrivacyMarker
		c, recorder := newFastPrivacyCurator(t, []fastPrivacyLine{
			{self: true, text: visibleMarkerLine},
			{self: false, text: ordinaryReply},
		}, nil)

		n, err := c.RunFast(context.Background())
		if err != nil {
			t.Fatalf("RunFast: %v", err)
		}
		if n != 1 {
			t.Fatalf("empty-privacy unit was read %d time(s), want 1", n)
		}
		requireFastPrivacyTexts(t, recorder.dailyLines(),
			[]string{visibleMarkerLine, ordinaryReply}, nil,
		)
	})
}
