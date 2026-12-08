package entry

import "strings"

// BirthChannelOf maps an entry's persisted Origin and TrustLevel to the raw
// birth channel expected by LegacyClaims and settle.ReadEntryClaims.
func BirthChannelOf(e *Entry) string {
	if e == nil {
		return ""
	}
	switch e.Origin {
	case SelfReport:
		return ClaimBornAboutMe
	case FromOnboarding:
		return ClaimBornOnboarding
	case Seed:
		if strings.EqualFold(strings.TrimSpace(e.TrustLevel), SeedTrustUserConfirmed) {
			return ClaimBornSeedConfirmed
		}
		return ClaimBornSeedOther
	default:
		return ""
	}
}
