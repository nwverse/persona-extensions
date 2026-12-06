// Package settle is the Wave 1 / WP-1.2 pure-function settlement engine for
// enkeep-memory (locked final master plan 2026-12-05, §4.1–§4.4 and §6 WP-1.2).
//
// It turns extracted slot assertions (Records) plus the append-only correction
// log (Corrections) into one deterministic Decision: the current valid slot
// values at a caller-supplied AsOf time, the interval closures a flip produces,
// the contested challengers and the records rejected at the entry.
//
// Hard constraints (task contract):
//
//   - zero I/O in the core path: Settle, Valid, AsOf and Succeed never touch
//     the filesystem, network or any clock; the current moment is always the
//     AsOf parameter. The JSONL codec in corrections.go is allowed to speak
//     io.Reader/io.Writer and nothing else;
//   - zero model calls and zero self-reported trust: every write channel is
//     derived through entry.ChannelOf from source/authority/session metadata
//     (invariant I-1), and the speech floor keeps S11/transcript rows on C3
//     forever (I-9);
//   - one time structure (entry.ValidTime) and one set of primitives for all
//     six entry kinds (state/event/plan/rule/trait/relation); there are no
//     rank-specific or age-specific branches — age and tenure are generic
//     derive registry entries declared by the slot table's Derive column;
//   - records are never deleted: a accepted succession only reports
//     Closed{ID, ValidTo} for the orchestration layer to persist as the old
//     interval's vt.t (I-4).
//
// All fixtures under testdata/ and all values used by the tests are synthetic
// and desensitized.
package settle
