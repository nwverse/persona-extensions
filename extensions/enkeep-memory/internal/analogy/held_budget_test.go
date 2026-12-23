package analogy

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stancev2"
)

// A pass held back for a busy host does not spend its wall-clock budget on the wait.
func TestDerivationDoesNotCountHeldTimeAgainstTheBudget(t *testing.T) {
	position := func(id, topic string) *stancev2.Position {
		return &stancev2.Position{PositionID: id, Domain: DomainWork, Topic: topic,
			Proposition:   "Keep the " + topic + " inside an owned rollback boundary for the audit trail.",
			EpistemicAuth: stancev2.AuthVerifiedSelf, Commitment: stancev2.CommitHardDecision, Status: stancev2.PosHeld,
			SourceRefs: []string{"chats/srca-" + id}, UpdatedAt: "2026-12-18T10:00:00Z"}
	}
	positions := map[string]*stancev2.Position{
		"pos2-a": position("pos2-a", "ingestion path"),
		"pos2-b": position("pos2-b", "billing path"),
	}
	cases := []struct {
		name      string
		held      func(waited time.Duration) time.Duration
		attempted int
		reason    string
	}{
		{"not held", nil, 1, "wall_clock_budget"},
		{"held", func(w time.Duration) time.Duration { return w }, 2, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Date(2026, 12, 19, 8, 0, 0, 0, time.UTC)
			var waited time.Duration
			fm := &synthAnalogyModel{frameReplyFn: func(model.Request) (model.Response, error) {
				now = now.Add(time.Hour) // each call takes an hour of waiting
				waited += time.Hour
				return model.Response{Text: `{"skip": true}`, Model: "gemini-2.5-flash"}, nil
			}}
			opts := DerivationOptions{Day: "2026-12-19", Mode: "shadow", WallClockBudget: time.Minute,
				Now: func() time.Time { return now }}
			if tc.held != nil {
				opts.Held = func() time.Duration { return tc.held(waited) }
			}
			rep, err := RunDailyDerivationUnlocked(context.Background(), t.TempDir(), fm, stance.DefaultNoGPTRoute(), positions, opts)
			if err != nil {
				t.Fatal(err)
			}
			if rep.PositionsAttempted != tc.attempted || rep.YieldReason != tc.reason {
				t.Fatalf("attempted=%d yielded=%v(%s)", rep.PositionsAttempted, rep.Yielded, rep.YieldReason)
			}
		})
	}
}
