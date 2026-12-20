package curate

import "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"

// holdCold loads the store's cold tier for a pass that reads or changes every entry (matching, merging, settling,
// forgetting) and returns the release. The outermost release re-tiers: what is cold now moves back to the segment
// files and the published snapshot is taken again without it, so the pages and exits keep reading the hot tier only.
// Call both with the store's lock held. A failed load leaves the pass on the hot tier only, which the caller reports.
func (c *Curator) holdCold() (func(), error) {
	if c == nil || c.St == nil {
		return func() {}, nil
	}
	rel, err := c.St.AcquireCold()
	if err != nil {
		return func() {}, err
	}
	return func() {
		rel()
		if err := c.St.ColdErr(); err != nil {
			c.logf("cold tier: re-tier: %v", err)
		}
		if c.St.HasColdTier() && !c.St.ColdLoaded() {
			c.Publish()
		}
	}, nil
}

// holdLedgers acquires on-demand leases for the named historical ledger domains.
// Call both acquire and release with c.St.Lock() held.
func (c *Curator) holdLedgers(domains ...store.LedgerDomain) (func(), error) {
	if c == nil || c.St == nil || len(domains) == 0 {
		return func() {}, nil
	}
	if err := c.St.AcquireLedger(domains...); err != nil {
		return func() {}, err
	}
	released := false
	return func() {
		if released {
			return
		}
		released = true
		c.St.ReleaseLedger(domains...)
	}, nil
}

// holdAllLedgers acquires on-demand leases for every lazy historical ledger domain.
// Call both acquire and release with c.St.Lock() held.
func (c *Curator) holdAllLedgers() (func(), error) {
	return c.holdLedgers(store.AllLazyLedgerDomains()...)
}

