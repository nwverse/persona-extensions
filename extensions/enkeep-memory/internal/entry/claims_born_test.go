package entry

import "testing"

func TestBirthChannelOf(t *testing.T) {
	cases := []struct {
		name string
		e    *Entry
		want string
	}{
		{name: "nil entry", e: nil, want: ""},
		{name: "self report", e: &Entry{Origin: SelfReport}, want: ClaimBornAboutMe},
		{name: "onboarding", e: &Entry{Origin: FromOnboarding}, want: ClaimBornOnboarding},
		{name: "confirmed seed", e: &Entry{Origin: Seed, TrustLevel: SeedTrustUserConfirmed}, want: ClaimBornSeedConfirmed},
		{name: "confirmed seed case and space", e: &Entry{Origin: Seed, TrustLevel: " USER_CONFIRMED "}, want: ClaimBornSeedConfirmed},
		{name: "hypothesis seed", e: &Entry{Origin: Seed, TrustLevel: SeedTrustHypothesis}, want: ClaimBornSeedOther},
		{name: "empty trust seed", e: &Entry{Origin: Seed}, want: ClaimBornSeedOther},
		{name: "behavior", e: &Entry{Origin: Behavior}, want: ""},
		{name: "assistant note", e: &Entry{Origin: OriginAssistantNote}, want: ""},
		{name: "legacy handwritten", e: &Entry{Origin: Handwritten}, want: ""},
		{name: "empty origin", e: &Entry{}, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := BirthChannelOf(tc.e); got != tc.want {
				t.Fatalf("BirthChannelOf(%+v) = %q, want %q", tc.e, got, tc.want)
			}
		})
	}
}
