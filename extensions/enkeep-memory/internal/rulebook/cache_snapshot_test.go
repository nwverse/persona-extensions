package rulebook

import (
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/hubapi"
)

// Pure synthetic neutral tests for Cache.ActiveSnapshot and Cache.Version (v0.6 P0-4, 12-01 V8①).
func TestCacheActiveSnapshotReadOnlyAndInvalidation(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	c := NewCache(DefaultCacheTTL)
	c.now = func() time.Time { return now }

	if snaps, ver := c.ActiveSnapshot(); len(snaps) != 0 || ver != 0 {
		t.Fatalf("empty cache snapshot = (%v, %d), want empty & version 0", snaps, ver)
	}

	expiredAt := now.Add(-time.Hour)
	futureAt := now.Add(24 * time.Hour)
	entries := []hubapi.LedgerEntry{
		{
			ID:     "e-superseded",
			Type:   "rule",
			Text:   "Old build policy superseded by newer head.",
			Status: "active",
			Tags:   []string{"rulebook:lead-common"},
			Rule:   &hubapi.LedgerRule{Rulebook: "lead-common", Key: "ci.build", Group: "ci"},
		},
		{
			ID:         "e-active-head",
			Type:       "rule",
			Text:       "Offload heavy compilation to the remote build runner.",
			Supersedes: "e-superseded",
			Status:     "active",
			Tags:       []string{"rulebook:lead-common", "ci"},
			ExtID:      "ext-ci-build",
			ExpiresAt:  &futureAt,
			Rule: &hubapi.LedgerRule{
				Rulebook:    "lead-common",
				Key:         "ci.build",
				Group:       "ci",
				CompactText: "Use remote build runner for heavy compiles.",
			},
		},
		{
			ID:        "e-expired",
			Type:      "rule",
			Text:      "Expired temporary freeze rule.",
			Status:    "active",
			ExpiresAt: &expiredAt,
			Tags:      []string{"rulebook:lead-common"},
			Rule:      &hubapi.LedgerRule{Rulebook: "lead-common", Key: "ops.expired", Group: "ops"},
		},
		{
			ID:     "e-wrong",
			Type:   "rule",
			Text:   "Wrong marked rule.",
			Status: "wrong",
			Tags:   []string{"rulebook:lead-common"},
			Rule:   &hubapi.LedgerRule{Rulebook: "lead-common", Key: "ops.wrong", Group: "ops"},
		},
		{
			ID:     "e-probe",
			Type:   "rule",
			Text:   "Synthetic probe entry.",
			Status: "active",
			Tags:   []string{"rulebook:lead-common", "probe"},
			Rule:   &hubapi.LedgerRule{Rulebook: "lead-common", Key: "ops.probe", Group: "ops"},
		},
	}

	c.SetEntries("lead-common", "all", entries)
	snaps, ver1 := c.ActiveSnapshot()
	if ver1 == 0 {
		t.Fatal("expected Cache.Version to bump after SetEntries")
	}
	if len(snaps) != 1 || snaps[0].ID != "e-active-head" || snaps[0].Rulebook != "lead-common" ||
		snaps[0].Key != "ci.build" || snaps[0].ExtID != "ext-ci-build" ||
		snaps[0].CompactText != "Use remote build runner for heavy compiles." {
		t.Fatalf("unexpected ActiveSnapshot: %+v", snaps)
	}

	// Snapshot stays defensively isolated if caller mutates Tags.
	snaps[0].Tags[0] = "mutated"
	snapsAgain, verAgain := c.ActiveSnapshot()
	if verAgain != ver1 || snapsAgain[0].Tags[0] != "rulebook:lead-common" {
		t.Fatalf("ActiveSnapshot did not clone Tags defensively: %+v", snapsAgain)
	}

	// Invalidate immediately drops the cached rulebook snapshot and bumps Version.
	c.Invalidate("lead-common")
	snapsAfter, ver2 := c.ActiveSnapshot()
	if ver2 <= ver1 || len(snapsAfter) != 0 {
		t.Fatalf("post-invalidate snapshot = (%+v, ver=%d), want empty & ver > %d", snapsAfter, ver2, ver1)
	}
}
