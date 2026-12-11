package voice

import (
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// The insertion gate's waits are measured for a person and a model (gate.go); a test's model is a script that
	// answers at once. The tests of the gate set them back.
	delegationQuiet, speechQuiet, replyAudioIn = 50*time.Millisecond, 50*time.Millisecond, 50*time.Millisecond
	// A test's model says nothing it is not scripted to, so it would owe answers (nudge.go); a nudge, which the tests
	// of other things do not expect, is the tests of nudges' to bring on (nudge_test.go sets it back).
	nudgeAfter = time.Hour
	os.Exit(m.Run())
}

// slow skips t unless PERSONA_SLOW_TESTS=1: the module's own copy of testkit.Slow (server/internal/testkit), which a
// module may not import (archguard's TestModulesUseOnlyTheSPI). reason says in one line what makes the test slow
// (docs/operations/testing.md "Slow server tests").
func slow(t *testing.T, reason string) {
	t.Helper()
	if os.Getenv("PERSONA_SLOW_TESTS") != "1" {
		t.Skipf("slow, %s: runs per release and on the test machine (PERSONA_SLOW_TESTS=1 runs it here)", reason)
	}
}
