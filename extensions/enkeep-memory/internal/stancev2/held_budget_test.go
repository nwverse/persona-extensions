package stancev2

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
)

// A pass held back for a busy host does not spend its wall-clock budget on the wait.
func TestApplyUnitsDoesNotCountHeldTimeAgainstTheBudget(t *testing.T) {
	unit := func(ref string) Unit {
		return Unit{Source: "S2", Ref: ref, Day: "2026-12-18", UnitKind: "dm", SpeakerStatus: AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines:      []string{"Never water the succulents every day."},
			Body:            "[OWNER] Owner: Never water the succulents every day."}
	}
	for _, held := range []bool{false, true} {
		now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
		var waited time.Duration
		m := &fakeV2Model{respModel: "gemini-2.5-flash", extractReply: `{"candidates":[]}`,
			onCall: func(model.Request) { // each call takes an hour of waiting
				now = now.Add(time.Hour)
				waited += time.Hour
			}}
		opts := RunOptions{Day: "2026-12-18", Mode: "shadow", SkipProcessed: true,
			WallClockBudget: time.Minute, Now: func() time.Time { return now }}
		if held {
			opts.Held = func() time.Duration { return waited }
		}
		rep, err := ApplyUnitsUnlocked(context.Background(), t.TempDir(), m, stance.DefaultNoGPTRoute(),
			[]Unit{unit("chats/meadow-a"), unit("chats/meadow-b")}, opts)
		if err != nil {
			t.Fatal(err)
		}
		if held && (rep.Yielded || rep.UnitsAttempted != 2) {
			t.Fatalf("held: yielded=%v(%s) attempted=%d", rep.Yielded, rep.YieldReason, rep.UnitsAttempted)
		}
		if !held && (rep.YieldReason != "wall_clock_budget" || rep.UnitsAttempted != 1) {
			t.Fatalf("not held: yielded=%v(%s) attempted=%d", rep.Yielded, rep.YieldReason, rep.UnitsAttempted)
		}
	}
}
