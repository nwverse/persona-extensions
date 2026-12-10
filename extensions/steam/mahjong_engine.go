package main

import (
	"cmp"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"unicode"
)

const (
	mahjongTileTypes = 34
	mahjongCopies    = 4
	mahjongHandSize  = 14
	mahjongSuits     = "mpsz"
)

// MahjongTile indexes 1m–9m, 1p–9p, 1s–9s and 1z–7z in that order.
type MahjongTile uint8

func (t MahjongTile) String() string {
	return string([]byte{'1' + byte(t%9), mahjongSuits[t/9]})
}

func (t MahjongTile) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

type MahjongHand [mahjongTileTypes]uint8

func ParseMahjongHand(code string) (MahjongHand, error) {
	hand, count, err := parseMahjongTiles(code)
	if err != nil {
		return MahjongHand{}, err
	}
	if count != mahjongHandSize-1 && count != mahjongHandSize {
		return MahjongHand{}, fmt.Errorf("expected 13 or 14 tiles, got %d", count)
	}
	return hand, nil
}

func parseMahjongTiles(code string) (MahjongHand, int, error) {
	var hand MahjongHand
	var digits [mahjongTileTypes * mahjongCopies]byte
	count, pending := 0, 0
	for _, r := range code {
		if unicode.IsSpace(r) {
			continue
		}
		if r >= '0' && r <= '9' {
			if count+pending == len(digits) {
				return MahjongHand{}, 0, errors.New("too many Mahjong tiles")
			}
			digits[pending] = byte(r - '0')
			pending++
			continue
		}
		suit := strings.IndexRune(mahjongSuits, r)
		if suit < 0 || pending == 0 {
			return MahjongHand{}, 0, fmt.Errorf("unexpected %q in MPSZ tile code", r)
		}
		for _, digit := range digits[:pending] {
			if suit == 3 && (digit == 0 || digit > 7) {
				return MahjongHand{}, 0, errors.New("honors must be numbered 1z–7z")
			}
			if digit == 0 {
				digit = 5
			}
			tile := suit*9 + int(digit) - 1
			hand[tile]++
			if hand[tile] > mahjongCopies {
				return MahjongHand{}, 0, fmt.Errorf("more than four copies of %s", MahjongTile(tile))
			}
		}
		count += pending
		pending = 0
	}
	if pending != 0 {
		return MahjongHand{}, 0, errors.New("missing suit after MPSZ digits")
	}
	return hand, count, nil
}

func (h MahjongHand) MPSZ() string {
	var code strings.Builder
	for suit := range mahjongSuits {
		start := code.Len()
		offset := suit * 9
		for rank, count := range h[offset:min(offset+9, len(h))] {
			for range count {
				code.WriteByte('1' + byte(rank))
			}
		}
		if code.Len() > start {
			code.WriteByte(mahjongSuits[suit])
		}
	}
	return code.String()
}

type MahjongUkeire struct {
	Tile      MahjongTile `json:"tile"`
	Remaining int         `json:"remaining"`
}

type MahjongDiscard struct {
	Discard     MahjongTile     `json:"discard"`
	Shanten     int             `json:"shanten"`
	UkeireCount int             `json:"ukeire_count"`
	UkeireTiles []MahjongUkeire `json:"ukeire_tiles"`
	Best        bool            `json:"best"`
}

type MahjongAnalysis struct {
	Hand     string           `json:"hand"`
	Shanten  int              `json:"shanten"`
	Discards []MahjongDiscard `json:"discards"`
}

// MahjongShanten returns the minimum shanten of a parsed 13- or 14-tile closed hand.
func MahjongShanten(hand MahjongHand) int {
	solver := make(mahjongSolver)
	return solver.shanten(hand)
}

// A standard hand needs missing tiles from four melds and a pair. Solve each
// suit for all allocations of those groups, then combine the cheapest ones.
// Counting missing tiles in legal target shapes rules out fifth-copy waits.
type mahjongShape [5][2]mahjongDistance // melds, pair

type mahjongDistance struct {
	missing   uint8
	improving uint64
}

func (d *mahjongDistance) consider(candidate mahjongDistance) {
	if candidate.missing < d.missing {
		*d = candidate
	} else if candidate.missing == d.missing {
		d.improving |= candidate.improving
	}
}

// The suffix mask starts one rank after the tile being placed.
func (d mahjongDistance) withRank(missing uint8) mahjongDistance {
	d.missing += missing
	d.improving <<= 1
	if missing > 0 {
		d.improving |= 1
	}
	return d
}

func emptyMahjongShape() mahjongShape {
	none := mahjongDistance{missing: mahjongHandSize + 1}
	return mahjongShape{
		{none, none}, {none, none}, {none, none}, {none, none}, {none, none},
	}
}

type mahjongSuitKey struct {
	counts   uint32
	ranks    uint8
	incoming uint8
	next     uint8
	numbered bool
}

type mahjongSolver map[mahjongSuitKey]mahjongShape

// Backtrack rank by rank. Sequences started at earlier ranks reserve copies
// at the current and next ranks. Memoize the remaining suffix across discards.
func (s mahjongSolver) suit(key mahjongSuitKey) mahjongShape {
	if cost, ok := s[key]; ok {
		return cost
	}
	cost := emptyMahjongShape()
	if key.ranks == 0 {
		cost[0][0] = mahjongDistance{}
		return cost
	}
	maxStarts := 0
	if key.numbered && key.ranks >= 3 {
		maxStarts = mahjongCopies - int(key.incoming)
	}
	available := int(key.counts & 7)
	for starts := 0; starts <= maxStarts; starts++ {
		suffix := s.suit(mahjongSuitKey{
			counts: key.counts >> 3, ranks: key.ranks - 1, numbered: key.numbered,
			incoming: key.next + uint8(starts), next: uint8(starts),
		})
		used := int(key.incoming) + starts
		missing := uint8(max(0, used-available))
		pairCost := uint8(max(0, used+2-available))
		tripletCost := uint8(max(0, used+3-available))
		for m := 0; m+starts <= 4; m++ {
			best := &cost[m+starts]
			best[0].consider(suffix[m][0].withRank(missing))
			best[1].consider(suffix[m][1].withRank(missing))
			if used+2 <= mahjongCopies {
				best[1].consider(suffix[m][0].withRank(pairCost))
			}
			if used+3 <= mahjongCopies && m+starts < 4 {
				withTriplet := &cost[m+starts+1]
				withTriplet[0].consider(suffix[m][0].withRank(tripletCost))
				withTriplet[1].consider(suffix[m][1].withRank(tripletCost))
			}
		}
	}
	s[key] = cost
	return cost
}

func (s mahjongSolver) standard(hand MahjongHand) mahjongDistance {
	total := emptyMahjongShape()
	total[0][0] = mahjongDistance{}
	for suit := range mahjongSuits {
		start := suit * 9
		ranks := hand[start:min(start+9, len(hand))]
		var counts uint32
		for i, n := range ranks {
			counts |= uint32(n) << (3 * i)
		}
		local := s.suit(mahjongSuitKey{counts: counts, ranks: uint8(len(ranks)), numbered: suit < 3})
		next := emptyMahjongShape()
		for m := range total {
			for add := 0; add <= 4-m; add++ {
				for p := range total[m] {
					for q := 0; q <= 1-p; q++ {
						prior, group := total[m][p], local[add][q]
						next[m+add][p+q].consider(mahjongDistance{
							missing:   prior.missing + group.missing,
							improving: prior.improving | group.improving<<start,
						})
					}
				}
			}
		}
		total = next
	}
	return total[4][1]
}

func (s mahjongSolver) shanten(hand MahjongHand) int {
	return min(int(s.standard(hand).missing)-1, mahjongSpecialShanten(hand))
}

func mahjongSpecialShanten(hand MahjongHand) int {
	pairs, kinds, orphans, orphanPair := 0, 0, 0, 0
	for tile, count := range hand {
		if count == 0 {
			continue
		}
		kinds++
		if count >= 2 {
			pairs++
		}
		if tile >= 27 || tile%9 == 0 || tile%9 == 8 {
			orphans++
			if count >= 2 {
				orphanPair = 1
			}
		}
	}
	sevenPairs := 6 - pairs + max(0, 7-kinds)
	thirteenOrphans := 13 - orphans - orphanPair
	return min(sevenPairs, thirteenOrphans)
}

func AnalyzeMahjongHand(code, visibleCode string) (MahjongAnalysis, error) {
	hand, count, err := parseMahjongTiles(code)
	if err != nil {
		return MahjongAnalysis{}, err
	}
	if count != mahjongHandSize {
		return MahjongAnalysis{}, fmt.Errorf("discard analysis needs 14 tiles, got %d", count)
	}
	visible, _, err := parseMahjongTiles(visibleCode)
	if err != nil {
		return MahjongAnalysis{}, fmt.Errorf("visible tiles: %w", err)
	}
	for tile, count := range hand {
		if count+visible[tile] > mahjongCopies {
			return MahjongAnalysis{}, fmt.Errorf("hand and visible tiles exceed four copies of %s", MahjongTile(tile))
		}
	}
	solver := make(mahjongSolver)
	return solver.analyze(hand, visible, solver.shanten(hand)), nil
}

func (s mahjongSolver) analyze(hand, visible MahjongHand, shanten int) MahjongAnalysis {
	result := MahjongAnalysis{
		Hand: hand.MPSZ(), Shanten: shanten, Discards: make([]MahjongDiscard, 0, mahjongHandSize),
	}
	var remaining MahjongHand
	for tile, count := range hand {
		// The discarded tile stays visible, so the original hand determines availability.
		remaining[tile] = mahjongCopies - count - visible[tile]
	}
	for discard, count := range hand {
		if count == 0 {
			continue
		}
		hand[discard]--
		standard := s.standard(hand)
		standardShanten := int(standard.missing) - 1
		option := MahjongDiscard{
			Discard: MahjongTile(discard), Shanten: min(standardShanten, mahjongSpecialShanten(hand)), UkeireTiles: []MahjongUkeire{},
		}
		for tile, copies := range remaining {
			if copies == 0 {
				continue
			}
			hand[tile]++
			// A draw lowers standard shanten exactly when it fills a missing
			// tile in at least one closest legal completion.
			standardAfterDraw := standardShanten
			if standard.improving&(uint64(1)<<tile) != 0 {
				standardAfterDraw--
			}
			if min(standardAfterDraw, mahjongSpecialShanten(hand)) < option.Shanten {
				option.UkeireCount += int(copies)
				option.UkeireTiles = append(option.UkeireTiles, MahjongUkeire{MahjongTile(tile), int(copies)})
			}
			hand[tile]--
		}
		hand[discard]++
		result.Discards = append(result.Discards, option)
	}
	// The options start in tile order. Stable sorting leaves equally good
	// discards in that order and lets all such discards count as optimal.
	slices.SortStableFunc(result.Discards, compareMahjongDiscards)
	for i := range result.Discards {
		result.Discards[i].Best = compareMahjongDiscards(result.Discards[i], result.Discards[0]) == 0
	}
	return result
}

func compareMahjongDiscards(a, b MahjongDiscard) int {
	if order := cmp.Compare(a.Shanten, b.Shanten); order != 0 {
		return order
	}
	if order := cmp.Compare(b.UkeireCount, a.UkeireCount); order != 0 {
		return order
	}
	return cmp.Compare(len(b.UkeireTiles), len(a.UkeireTiles))
}

// GenerateMahjongDrill draws uniformly without replacement until it finds a
// 1–3 shanten hand with a meaningful difference between discard options.
func GenerateMahjongDrill(rng *rand.Rand) (MahjongAnalysis, error) {
	solver := make(mahjongSolver)
	for range 32 {
		var wall [mahjongTileTypes * mahjongCopies]MahjongTile
		for i := range wall {
			wall[i] = MahjongTile(i / mahjongCopies)
		}
		var hand MahjongHand
		for i := range mahjongHandSize {
			j := i + rng.Intn(len(wall)-i)
			wall[i], wall[j] = wall[j], wall[i]
			hand[wall[i]]++
		}
		clear(solver)
		shanten := solver.shanten(hand)
		if shanten < 1 || shanten > 3 {
			continue
		}
		result := solver.analyze(hand, MahjongHand{}, shanten)
		if !result.Discards[len(result.Discards)-1].Best {
			return result, nil
		}
	}
	return MahjongAnalysis{}, errors.New("could not draw a Mahjong drill in 32 attempts")
}
