package opsterms

import (
	"testing"
)

func TestMatchPrefilter_DifferentialParity(t *testing.T) {
	prev := Swap(nil)
	defer Swap(prev)

	termSets := [][]string{
		{
			"relay-alpha", "orchard-box", "gate.local", "k-tool", "s-helper",
			"desk-node", "bakery-box", "node-b", "v1.2+beta", "【合成样例】部署机", "合成网关",
		},
		// Includes an accented non-ASCII letter whose Unicode SimpleFold differs
		// so the prefilter safely falls back to the compiled RE2 regex.
		{
			"café-node", "relay-alpha",
		},
		// Includes literal U+FFFD so invalid UTF-8 inputs fall back to RE2.
		{
			"a\ufffdb", "relay-alpha",
		},
	}

	inputs := []string{
		"",
		"x",
		"Synthetic greenhouse note: keep tomato seedlings watered before noon.",
		"Run relay-alpha sync after closing the lid.",
		"RELAY-ALPHA should match case-insensitively.",
		"relay-alpha2 should NOT match because of trailing word boundary.",
		"xrelay-alpha should NOT match because of leading word boundary.",
		"node-b matches, while node-b2 does not.",
		"node-b2 only appears with a trailing digit.",
		"gate.local matches literally, not gateXlocal.",
		"gateXlocal must not match escaped dot.",
		"v1.2+beta matches literal plus sign.",
		"Check \u212a-tool (Kelvin sign folding to K).",
		"Check \u017f-helper (long s folding to s).",
		"Check de\u017fk-node (long s mid-word folding to s).",
		"Check ba\u212aery-box (Kelvin sign mid-word folding to k).",
		"CAFÉ-NODE uppercase accented match.",
		"Invalid UTF-8 sequence a\xffb matching replacement rune.",
		"【合成样例】今日图书馆盘点记录无异常。",
		"【合成样例】请重启合成网关后再次验证。",
		"【合成样例】检查【合成样例】部署机磁盘余量。",
	}

	for si, terms := range termSets {
		re := Compile(terms)
		Install(terms)
		if Active() == nil {
			t.Fatalf("set %d: Active() returned nil", si)
		}
		for _, s := range inputs {
			got := Match(s)
			want := re.MatchString(s)
			if got != want {
				t.Fatalf("set %d Match(%q) = %v, want %v", si, s, got, want)
			}
		}
		if si == 0 {
			for _, pos := range []string{
				"Check de\u017fk-node (long s mid-word folding to s).",
				"Check ba\u212aery-box (Kelvin sign mid-word folding to k).",
			} {
				if !Match(pos) {
					t.Fatalf("expected mid-word Unicode folding input %q to match", pos)
				}
			}
		}
		if si == 2 {
			if !Match("Invalid UTF-8 sequence a\xffb matching replacement rune.") {
				t.Fatal("expected literal U+FFFD term to match invalid UTF-8 byte sequence")
			}
		}
	}

	// Clearing via Install(nil) resets Match to false.
	Install(nil)
	if Active() != nil || Match("relay-alpha") {
		t.Fatal("Install(nil) did not clear active matcher")
	}

	// Swap installs a custom regex directly without stale prefilter state.
	reCustom := Compile([]string{"lighthouse-beacon"})
	old := Swap(reCustom)
	if old != nil {
		t.Fatalf("expected nil previous matcher after clear, got %v", old)
	}
	if !Match("turn on lighthouse-beacon") || Match("turn on relay-alpha") {
		t.Fatal("Swap did not replace matcher cleanly")
	}
}

func TestMatchPrefilter_MissZeroAllocs(t *testing.T) {
	prev := Swap(nil)
	defer Swap(prev)

	terms := []string{
		"relay-alpha", "relay-beta", "orchard-box", "bakery-node", "library-gate",
		"greenhouse-ctl", "lighthouse-ops", "harbor-proxy", "meadow-runner", "creek-db",
		"【合成样例】部署机", "合成网关",
	}
	Install(terms)

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	miss := "Synthetic cooking preference: use olive oil and low heat for morning omelettes in the kitchen."
	allocs := testing.AllocsPerRun(500, func() {
		if Match(miss) {
			t.Fatal("unexpected match on synthetic non-ops text")
		}
	})
	if allocs != 0 {
		t.Fatalf("opsterms.Match(miss) allocs = %.1f, want 0", allocs)
	}
}
