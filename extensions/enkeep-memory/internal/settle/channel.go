package settle

import "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"

// ChannelOf is the settle package's pure channel derivation (section surface).
// It is a thin, explicit pass-through to the the contract entry.ChannelOf so the
// settlement package's contract names the function the golden fixtures call,
// while the single implementation and its invariant/invariant guards live in internal/entry.
// Settle never accepts a caller-supplied trust level as a write channel.
func ChannelOf(ev entry.Evidence, meta entry.UnitMeta) entry.Channel {
	return entry.ChannelOf(ev, meta)
}
