package entry

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	xnorm "golang.org/x/text/unicode/norm"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
)

// This file is the claims v1 store: every sighting of an entry is kept in a
// group keyed by how it was said, so the three applicability readings can be
// computed at read time per group instead of being merged into one entry-level
// value. It holds only pure data operations: types, normalization, the
// canonical key and group id, the sighting digest, applying one observation
// (the same function replays the event-log patch), forgetting one unit, and
// merging two stores. Nothing here is wired into the curator yet; the
// Entry.Claims field, the event-log patch fields and every caller belong to a
// later change.
//
// Layout (two layers per group):
//   - p, the coordinate layer: distinct evidence coordinates with line counts
//     and first/last days. Readings only ever look at p, and p always stays on
//     the entry.
//   - u, the unit layer: one record per unit (Evidence.Ref) with its sighting
//     count and the coordinates it touched. Only forgetting and counting use it;
//     a later version may move it out of the state file (Claims.UX) without
//     changing any reading.

// Claims format constants.
const (
	// ClaimsVersion is the claims format version this code reads and writes.
	ClaimsVersion = 1
	// ClaimGroupIDPrefix prefixes every group id.
	ClaimGroupIDPrefix = "g1-"
	// ClaimsSeenPrefix prefixes the evidence digest stored in Claims.Seen.
	ClaimsSeenPrefix = "e1-"
)

// Scope-statement values of ClaimKey.Ss.
const (
	// ClaimStated: the scope was written by the extraction (daily/21 and later),
	// or it holds no global.
	ClaimStated = "stated"
	// ClaimDefaulted: daily/21 or later left the scope empty and code filled it.
	ClaimDefaulted = "defaulted"
	// ClaimPre21: the birth sighting came from a daily/20 or older answer and
	// its scope holds a global, which may have been the old code default.
	ClaimPre21 = "pre21"
	// ClaimLegacy: a group frozen from entry-level fields.
	ClaimLegacy = "legacy"
)

// Raw birth channels of ClaimKey.B. They carry no condition; the reading
// decides what a channel is worth.
const (
	ClaimBornAboutMe       = "about_me"
	ClaimBornOnboarding    = "onboarding"
	ClaimBornSeedConfirmed = "seed_confirmed"
	ClaimBornSeedOther     = "seed_other"
)

// Reasons ReadableFor gives for not trusting the stored groups.
const (
	ClaimsUnreadableAbsent  = "absent"
	ClaimsUnreadableVersion = "version"
	ClaimsUnreadableSeen    = "seen_mismatch"
	// ClaimsUnreadableRejected: a sighting of the entry was refused because a
	// key value was out of its domain (see ClaimsSeenRejected).
	ClaimsUnreadableRejected = "key_rejected"
	// ClaimsUnreadableGroups: the groups are not in strict id order, repeat an
	// id, or carry an id that is not the hash of their key.
	ClaimsUnreadableGroups = "groups_corrupt"
)

// ClaimsSeenRejected is the sticky value of Claims.Seen once a sighting was
// refused: the entry is read through the legacy adapter from then on, and the
// exit audit counts it by ClaimsUnreadableRejected. It never equals a digest.
const ClaimsSeenRejected = "rejected"

// ErrClaimKeyDomain is returned for a key value outside its domain: a
// statement status other than the four values (the empty string included), a
// date that is not YYYY, YYYY-MM or YYYY-MM-DD (a date-time is cut to its
// date), or a condition digest that is not empty or 16 lower-case hex digits.
// Such a sighting joins no group; the writer marks the store with Reject.
var ErrClaimKeyDomain = errors.New("claims: key value out of domain")

// ErrClaimsNil is returned by a write to a nil store.
var ErrClaimsNil = errors.New("claims: nil store")

// ErrClaimsVersion is returned by a write to a store of a version this code
// does not know: it is never rewritten.
var ErrClaimsVersion = errors.New("claims: store version not supported")

// ErrClaimUnitsExternal is returned when an operation needs the unit layer
// while it lives outside the state file (Claims.UX set and not loaded).
var ErrClaimUnitsExternal = errors.New("claims: unit layer is externalized and not loaded")

// Claims is the per-entry group store.
type Claims struct {
	V    int          `json:"v"`
	Seen string       `json:"seen"`
	G    []ClaimGroup `json:"g"`
	// UX is reserved for the address of an externalized unit layer. v1 never
	// writes it.
	UX string `json:"ux,omitempty"`
}

// ClaimGroup is every sighting said the same way.
type ClaimGroup struct {
	ID string   `json:"id"`
	K  ClaimKey `json:"k"`
	// SN holds the original spelling of each K.Sc name (first seen), parallel
	// to K.Sc; empty for a global. Omitted when every name equals its key form.
	SN  []string     `json:"sn,omitempty"`
	Sit string       `json:"sit,omitempty"`
	Exc string       `json:"exc,omitempty"`
	P   []ClaimCoord `json:"p"`
	U   []ClaimUnit  `json:"u"`
	// Cg is the earliest unit Cg (derived; recomputed on forget).
	Cg string `json:"cg,omitempty"`
	// Tr counts legacy sightings truncated before the freeze (no unit known).
	Tr int `json:"tr,omitempty"`
	// Dg marks a legacy group that lost a unit to forgetting.
	Dg bool `json:"dg,omitempty"`
}

// ClaimScope is one scope of a key: K is one of the four entry.Scope kinds,
// N the normalized name (empty for a global).
type ClaimScope struct {
	K string `json:"k"`
	N string `json:"n,omitempty"`
}

// ClaimTime is the time stance of a key.
type ClaimTime struct {
	F    string `json:"f,omitempty"`
	U    string `json:"u,omitempty"`
	Todo string `json:"todo,omitempty"`
	Lt   bool   `json:"lt,omitempty"`
	H    string `json:"h,omitempty"`
}

// ClaimKey is how one sighting was said. Field order is the canonical order.
type ClaimKey struct {
	Sc []ClaimScope `json:"sc,omitempty"`
	Ss string       `json:"ss,omitempty"`
	D  bool         `json:"d,omitempty"`
	B  string       `json:"b,omitempty"`
	R  string       `json:"r,omitempty"`
	To []string     `json:"to,omitempty"`
	T  *ClaimTime   `json:"t,omitempty"`
	C  string       `json:"c,omitempty"`
}

// ClaimCoord is one distinct evidence coordinate of a group. The fields up to
// Era form the coordinate key; A, Z and L are its aggregates.
type ClaimCoord struct {
	S   string `json:"s,omitempty"`
	RK  string `json:"rk,omitempty"`
	T   string `json:"t,omitempty"`
	Sp  string `json:"sp,omitempty"`
	Ws  string `json:"ws,omitempty"`
	Cls string `json:"cls,omitempty"`
	Au  string `json:"au,omitempty"`
	Ro  string `json:"ro,omitempty"`
	Era string `json:"era,omitempty"`
	A   string `json:"a,omitempty"`
	Z   string `json:"z,omitempty"`
	L   int    `json:"l,omitempty"`
}

// ClaimUnit is one unit's share of a group.
type ClaimUnit struct {
	R string `json:"r"`
	O int    `json:"o"`
	// X lists [coordinate index, line count] pairs, ascending by index.
	X  [][2]int `json:"x"`
	A  string   `json:"a,omitempty"`
	Z  string   `json:"z,omitempty"`
	Cg string   `json:"cg,omitempty"`
}

// ClaimObs is one sighting, and also the event-log increment that replays it.
// K, SN, Sit and Exc are present only when the sighting opens its group.
type ClaimObs struct {
	G    string       `json:"g"`
	K    *ClaimKey    `json:"k,omitempty"`
	SN   []string     `json:"sn,omitempty"`
	Sit  string       `json:"sit,omitempty"`
	Exc  string       `json:"exc,omitempty"`
	R    string       `json:"r"`
	Day  string       `json:"day"`
	Cg   string       `json:"cg,omitempty"`
	Rows []ClaimCoord `json:"rows"`
}

// ClaimUnitStore loads and stores the unit layer. The inline implementation
// keeps it in Claims.G[].U; an externalized implementation can resolve
// Claims.UX. Readings never need it: they use the coordinate layer only.
type ClaimUnitStore interface {
	// LoadUnits makes every group's U present in memory.
	LoadUnits(c *Claims) error
	// StoreUnits prepares c for persisting (inline: nothing to do).
	StoreUnits(c *Claims) error
}

// InlineClaimUnits is the v1 unit store: units live inline.
type InlineClaimUnits struct{}

// LoadUnits implements ClaimUnitStore.
func (InlineClaimUnits) LoadUnits(c *Claims) error {
	if c != nil && c.UX != "" {
		return ErrClaimUnitsExternal
	}
	return nil
}

// StoreUnits implements ClaimUnitStore.
func (InlineClaimUnits) StoreUnits(c *Claims) error {
	if c != nil && c.UX != "" {
		return ErrClaimUnitsExternal
	}
	return nil
}

// NewClaims returns an empty v1 store.
func NewClaims() *Claims {
	return &Claims{V: ClaimsVersion, G: []ClaimGroup{}}
}

// ClaimName is the key form of a scope name: NFC, then trimmed, lower-cased
// and inner white space collapsed (the same steps as settle.normCoord, which
// the applicability readings use for coordinates).
func ClaimName(s string) string {
	s = xnorm.NFC.String(s)
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

// ClaimCond is the condition digest of a situation/exception pair: the first
// 16 hex digits of SHA-256 over norm.Q(sit) + "\x1f" + norm.Q(exc), or "" when
// both cells are empty after normalization.
func ClaimCond(sit, exc string) string {
	a, b := norm.Q(sit), norm.Q(exc)
	if a == "" && b == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(a + "\x1f" + b))
	return hex.EncodeToString(sum[:])[:16]
}

// ClaimRefKind is the reference prefix kept on a coordinate, lower-cased: the
// first path segment, or "seed/<origin>" for a seed reference. Every reading
// of the prefix (SystemOfSource and the birth channel test) ignores case, so
// "Chats/x" and "chats/x" share one coordinate.
func ClaimRefKind(ref string) string {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return ""
	}
	parts := strings.SplitN(ref, "/", 3)
	if parts[0] == "seed" && len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// ClaimsSeenDigest digests the evidence rows of an entry: "e1-" plus the first
// 16 hex digits of SHA-256 over one line per row (source, ref and day trimmed,
// n, seq, joined by "\x1f"), the lines sorted bytewise and joined by "\n".
// Reordering the rows or padding a field with white space keeps the digest.
func ClaimsSeenDigest(ev []Evidence) string {
	lines := make([]string, 0, len(ev))
	for _, e := range ev {
		lines = append(lines, strings.TrimSpace(e.Source)+"\x1f"+strings.TrimSpace(e.Ref)+"\x1f"+
			strings.TrimSpace(e.Day)+"\x1f"+strconv.Itoa(e.N)+"\x1f"+strconv.Itoa(e.Seq))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return ClaimsSeenPrefix + hex.EncodeToString(sum[:])[:16]
}

// ReadableFor reports whether the stored groups may be read for an entry with
// these evidence rows. A false result means the caller reads the entry through
// the legacy adapter and reports the reason.
func (c *Claims) ReadableFor(ev []Evidence) (bool, string) {
	if c == nil {
		return false, ClaimsUnreadableAbsent
	}
	if c.Seen == ClaimsSeenRejected {
		return false, ClaimsUnreadableRejected
	}
	if c.V < 1 || c.V > ClaimsVersion {
		return false, ClaimsUnreadableVersion
	}
	if c.Seen != ClaimsSeenDigest(ev) {
		return false, ClaimsUnreadableSeen
	}
	for i, g := range c.G {
		if i > 0 && c.G[i-1].ID >= g.ID {
			return false, ClaimsUnreadableGroups
		}
		if g.ID != ClaimGroupID(g.K) {
			return false, ClaimsUnreadableGroups
		}
	}
	return true, ""
}

// Reject marks the store after a refused sighting. The mark is sticky:
// SetSeen and MergeClaims keep it, so the entry stays on the legacy adapter.
func (c *Claims) Reject() {
	if c != nil {
		c.Seen = ClaimsSeenRejected
	}
}

// Rejected reports whether a sighting of the entry was ever refused.
func (c *Claims) Rejected() bool { return c != nil && c.Seen == ClaimsSeenRejected }

// SetSeen records the digest of the entry's evidence rows after a write,
// unless the store was rejected.
func (c *Claims) SetSeen(ev []Evidence) {
	if c != nil && !c.Rejected() {
		c.Seen = ClaimsSeenDigest(ev)
	}
}

// claimKeyDate checks a key date: "" stays empty; YYYY, YYYY-MM and
// YYYY-MM-DD are kept; a YYYY-MM-DD followed by 'T' or a space (a date-time)
// is cut to its date; anything else is out of the domain.
func claimKeyDate(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	if len(s) > 10 && (s[10] == 'T' || s[10] == ' ') && claimDateShape(s[:10]) {
		return s[:10], true
	}
	if claimDateShape(s) {
		return s, true
	}
	return "", false
}

func claimDateShape(s string) bool {
	digits := func(t string) bool {
		for i := 0; i < len(t); i++ {
			if t[i] < '0' || t[i] > '9' {
				return false
			}
		}
		return true
	}
	switch len(s) {
	case 4:
		return digits(s)
	case 7:
		return digits(s[:4]) && s[4] == '-' && digits(s[5:]) && s[5:] >= "01" && s[5:] <= "12"
	case 10:
		return claimDateShape(s[:7]) && s[7] == '-' && digits(s[8:]) && s[8:] >= "01" && s[8:] <= "31"
	}
	return false
}

func claimCondShape(c string) bool {
	if c == "" {
		return true
	}
	if len(c) != 16 {
		return false
	}
	for i := 0; i < len(c); i++ {
		if !(c[i] >= '0' && c[i] <= '9' || c[i] >= 'a' && c[i] <= 'f') {
			return false
		}
	}
	return true
}

func claimStatusKnown(ss string) bool {
	switch ss {
	case ClaimStated, ClaimDefaulted, ClaimPre21, ClaimLegacy:
		return true
	}
	return false
}

// claimDay keeps a date at day precision: longer values are cut to 10
// characters; "YYYY" and "YYYY-MM" stay as they are.
func claimDay(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 10 {
		s = s[:10]
	}
	return s
}

func claimScopeKindKnown(k string) bool {
	switch k {
	case ScopeGlobal, ScopeRuntime, ScopeProject, ScopeObject:
		return true
	}
	return false
}

// NormalizeClaimKey returns the key form of k for a sighting on day, and the
// original spelling of each kept scope name (trimmed, otherwise as written;
// nil when all equal their key form). It is idempotent. A value outside its
// domain is refused with an error wrapping ErrClaimKeyDomain; nothing is
// guessed or dropped from ss, t.f, t.u or c.
func NormalizeClaimKey(k ClaimKey, day string) (ClaimKey, []string, error) {
	out := ClaimKey{
		Ss: strings.ToLower(strings.TrimSpace(k.Ss)),
		D:  k.D,
		C:  strings.TrimSpace(k.C),
	}
	if !claimStatusKnown(out.Ss) {
		return ClaimKey{}, nil, fmt.Errorf("%w: ss %q", ErrClaimKeyDomain, k.Ss)
	}
	if !claimCondShape(out.C) {
		return ClaimKey{}, nil, fmt.Errorf("%w: c %q", ErrClaimKeyDomain, k.C)
	}
	switch b := strings.ToLower(strings.TrimSpace(k.B)); b {
	case ClaimBornAboutMe, ClaimBornOnboarding, ClaimBornSeedConfirmed, ClaimBornSeedOther:
		out.B = b
	}
	switch r := ClaimName(k.R); r {
	case ReachOneOff, ReachProject:
		out.R = r
	}

	type named struct {
		s    ClaimScope
		orig string
	}
	var scopes []named
	seen := map[ClaimScope]bool{}
	for _, sc := range k.Sc {
		kind := ClaimName(sc.K)
		if !claimScopeKindKnown(kind) {
			continue
		}
		s := ClaimScope{K: kind}
		orig := ""
		if kind != ScopeGlobal {
			s.N = ClaimName(sc.N)
			if s.N == "" {
				continue
			}
			orig = strings.TrimSpace(sc.N)
		}
		if seen[s] {
			continue
		}
		seen[s] = true
		scopes = append(scopes, named{s, orig})
	}
	sort.SliceStable(scopes, func(i, j int) bool {
		if scopes[i].s.K != scopes[j].s.K {
			return scopes[i].s.K < scopes[j].s.K
		}
		return scopes[i].s.N < scopes[j].s.N
	})
	var names []string
	differs := false
	for _, n := range scopes {
		out.Sc = append(out.Sc, n.s)
		names = append(names, n.orig)
		if n.orig != n.s.N {
			differs = true
		}
	}
	if !differs {
		names = nil
	}

	roles := map[string]bool{}
	for _, r := range k.To {
		switch v := ClaimName(r); v {
		case "main", "leader", "worker", "background":
			roles[v] = true
		}
	}
	for r := range roles {
		out.To = append(out.To, r)
	}
	sort.Strings(out.To)

	if k.T != nil {
		f, okF := claimKeyDate(k.T.F)
		u, okU := claimKeyDate(k.T.U)
		if !okF || !okU {
			return ClaimKey{}, nil, fmt.Errorf("%w: t %q..%q", ErrClaimKeyDomain, k.T.F, k.T.U)
		}
		t := ClaimTime{
			F:    f,
			U:    u,
			Todo: strings.TrimSpace(k.T.Todo),
			Lt:   k.T.Lt,
		}
		if d := claimDay(day); t.F != "" && d != "" && t.F <= d {
			t.F = ""
		}
		switch h := ClaimName(k.T.H); h {
		case "days", "weeks", "months", "lasting":
			t.H = h
		}
		if t != (ClaimTime{}) {
			out.T = &t
		}
	}
	return out, names, nil
}

// CanonicalClaimKey is the canonical JSON of a normalized key, written by hand
// so that no library's escaping choices reach the id (design 68 2.2): fields
// in canonical order, empty values omitted, no white space; strings escaped
// by writeClaimString.
func CanonicalClaimKey(k ClaimKey) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	n := 0
	field := func(name string) {
		if n > 0 {
			b.WriteByte(',')
		}
		n++
		writeClaimString(&b, name)
		b.WriteByte(':')
	}
	str := func(name, v string) {
		if v != "" {
			field(name)
			writeClaimString(&b, v)
		}
	}
	if len(k.Sc) > 0 {
		field("sc")
		b.WriteByte('[')
		for i, sc := range k.Sc {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`{"k":`)
			writeClaimString(&b, sc.K)
			if sc.N != "" {
				b.WriteString(`,"n":`)
				writeClaimString(&b, sc.N)
			}
			b.WriteByte('}')
		}
		b.WriteByte(']')
	}
	str("ss", k.Ss)
	if k.D {
		field("d")
		b.WriteString("true")
	}
	str("b", k.B)
	str("r", k.R)
	if len(k.To) > 0 {
		field("to")
		b.WriteByte('[')
		for i, r := range k.To {
			if i > 0 {
				b.WriteByte(',')
			}
			writeClaimString(&b, r)
		}
		b.WriteByte(']')
	}
	if k.T != nil {
		field("t")
		b.WriteByte('{')
		tn := 0
		tstr := func(name, v string) {
			if v == "" {
				return
			}
			if tn > 0 {
				b.WriteByte(',')
			}
			tn++
			writeClaimString(&b, name)
			b.WriteByte(':')
			writeClaimString(&b, v)
		}
		tstr("f", k.T.F)
		tstr("u", k.T.U)
		tstr("todo", k.T.Todo)
		if k.T.Lt {
			if tn > 0 {
				b.WriteByte(',')
			}
			tn++
			b.WriteString(`"lt":true`)
		}
		tstr("h", k.T.H)
		b.WriteByte('}')
	}
	str("c", k.C)
	b.WriteByte('}')
	return b.Bytes()
}

// writeClaimString writes one JSON string by the escape table of design 68
// 2.2: '"', '\\', newline, carriage return, tab, backspace and form feed as
// short escapes; every other U+0000-U+001F as \u00xx in lower-case hex;
// U+2028 and U+2029 as \u2028 and \u2029; a byte that is not valid UTF-8 as
// U+FFFD written as it is; everything else (HTML characters, DEL, non-ASCII)
// as it is.
func writeClaimString(b *bytes.Buffer, s string) {
	const hexDigits = "0123456789abcdef"
	b.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteString("\uFFFD")
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[r>>4])
			b.WriteByte(hexDigits[r&0xf])
		case r == '\u2028':
			b.WriteString(`\u2028`)
		case r == '\u2029':
			b.WriteString(`\u2029`)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	b.WriteByte('"')
}

// ClaimGroupID is the id of a normalized key.
func ClaimGroupID(k ClaimKey) string {
	sum := sha256.Sum256(CanonicalClaimKey(k))
	return ClaimGroupIDPrefix + hex.EncodeToString(sum[:])[:16]
}

func cleanClaimCoord(c ClaimCoord) ClaimCoord {
	return ClaimCoord{
		S:   strings.TrimSpace(c.S),
		RK:  strings.ToLower(strings.TrimSpace(c.RK)),
		T:   strings.TrimSpace(c.T),
		Sp:  strings.TrimSpace(c.Sp),
		Ws:  strings.TrimSpace(c.Ws),
		Cls: strings.TrimSpace(c.Cls),
		Au:  strings.TrimSpace(c.Au),
		Ro:  strings.TrimSpace(c.Ro),
		Era: strings.TrimSpace(c.Era),
	}
}

// coordKey drops the aggregates of a coordinate.
func coordKey(c ClaimCoord) ClaimCoord {
	c.A, c.Z, c.L = "", "", 0
	return c
}

// NewClaimObs builds one sighting from a raw key, the situation and exception
// texts, the unit, the day, whether a line carried the change mark, and the
// coordinates of its evidence lines (one per line; RK and T are filled here).
// The key's condition digest is computed from sit and exc.
func NewClaimObs(raw ClaimKey, sit, exc, unit, day string, chg bool, rows []ClaimCoord) (ClaimObs, error) {
	unit = strings.TrimSpace(unit)
	day = claimDay(day)
	if unit == "" {
		return ClaimObs{}, errors.New("claims: observation without a unit")
	}
	if day == "" {
		return ClaimObs{}, errors.New("claims: observation without a day")
	}
	if len(rows) == 0 {
		return ClaimObs{}, errors.New("claims: observation without evidence lines")
	}
	raw.C = ClaimCond(sit, exc)
	k, names, err := NormalizeClaimKey(raw, day)
	if err != nil {
		return ClaimObs{}, err
	}
	o := ClaimObs{G: ClaimGroupID(k), K: &k, SN: names, Sit: sit, Exc: exc, R: unit, Day: day}
	if chg {
		o.Cg = day
	}
	rk := ClaimRefKind(unit)
	for _, r := range rows {
		c := cleanClaimCoord(r)
		c.RK = rk
		c.T = ""
		if (c.Sp == "" && c.Ws == "") || k.R == ReachOneOff {
			c.T = unit
		}
		o.Rows = append(o.Rows, c)
	}
	return o, nil
}

// Group returns the group with this id, or nil.
func (c *Claims) Group(id string) *ClaimGroup {
	if c == nil {
		return nil
	}
	i := sort.Search(len(c.G), func(i int) bool { return c.G[i].ID >= id })
	if i < len(c.G) && c.G[i].ID == id {
		return &c.G[i]
	}
	return nil
}

// Sightings is the group's sighting count: unit sightings plus truncated ones.
func (g *ClaimGroup) Sightings() int {
	n := g.Tr
	for _, u := range g.U {
		n += u.O
	}
	return n
}

// Lines is the group's evidence line count.
func (g *ClaimGroup) Lines() int {
	n := 0
	for _, p := range g.P {
		n += p.L
	}
	return n
}

// LastDay is the latest coordinate day of the group ("" when it has none).
func (g *ClaimGroup) LastDay() string {
	z := ""
	for _, p := range g.P {
		if p.Z > z {
			z = p.Z
		}
	}
	return z
}

// FirstDay is the earliest coordinate day of the group ("" when it has none).
func (g *ClaimGroup) FirstDay() string {
	a := ""
	for _, p := range g.P {
		if p.A != "" && (a == "" || p.A < a) {
			a = p.A
		}
	}
	return a
}

func minDay(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	case b < a:
		return b
	}
	return a
}

func maxDay(a, b string) string {
	if b > a {
		return b
	}
	return a
}

// Observe applies one sighting and returns the patch that replays it: the
// opening fields are dropped when the group already exists.
//
// Observe and Apply accumulate: applying the same patch twice counts its
// sighting and lines twice. They are not idempotent; the caller applies each
// sighting at most once (the daily pass records the units it read before it
// writes, and a replay starts from the stored state, design 68 3.5).
func (c *Claims) Observe(o ClaimObs) (ClaimObs, error) {
	if c == nil {
		return ClaimObs{}, ErrClaimsNil
	}
	if c.Group(o.G) != nil {
		o.K, o.SN, o.Sit, o.Exc = nil, nil, "", ""
	}
	if err := c.Apply(o); err != nil {
		return ClaimObs{}, err
	}
	return o, nil
}

// Apply replays one sighting patch (pure accumulation, see Observe). The unit
// is trimmed and the days cut to their date before they are stored.
func (c *Claims) Apply(o ClaimObs) error {
	if c == nil {
		return ErrClaimsNil
	}
	if c.V < 1 || c.V > ClaimsVersion {
		return ErrClaimsVersion
	}
	if c.UX != "" {
		return ErrClaimUnitsExternal
	}
	o.R, o.Day, o.Cg = strings.TrimSpace(o.R), claimDay(o.Day), claimDay(o.Cg)
	if o.R == "" || o.Day == "" || len(o.Rows) == 0 {
		return errors.New("claims: incomplete observation patch")
	}
	g := c.Group(o.G)
	if g == nil {
		if o.K == nil {
			return fmt.Errorf("claims: patch for unknown group %s carries no key", o.G)
		}
		if nk, _, err := NormalizeClaimKey(*o.K, ""); err != nil || ClaimGroupID(nk) != o.G {
			return fmt.Errorf("claims: patch key for %s is not a normalized key in its domain", o.G)
		}
		if id := ClaimGroupID(*o.K); id != o.G {
			return fmt.Errorf("claims: key hashes to %s, patch names %s", id, o.G)
		}
		ng := ClaimGroup{ID: o.G, K: *o.K, SN: o.SN, Sit: o.Sit, Exc: o.Exc, P: []ClaimCoord{}, U: []ClaimUnit{}}
		i := sort.Search(len(c.G), func(i int) bool { return c.G[i].ID >= o.G })
		c.G = append(c.G, ClaimGroup{})
		copy(c.G[i+1:], c.G[i:])
		c.G[i] = ng
		g = &c.G[i]
	}

	lines := map[int]int{}
	for _, r := range o.Rows {
		key := coordKey(cleanClaimCoord(r))
		idx := -1
		for i := range g.P {
			if coordKey(g.P[i]) == key {
				idx = i
				break
			}
		}
		if idx < 0 {
			nc := key
			nc.A, nc.Z = o.Day, o.Day
			g.P = append(g.P, nc)
			idx = len(g.P) - 1
		}
		g.P[idx].L++
		g.P[idx].A = minDay(g.P[idx].A, o.Day)
		g.P[idx].Z = maxDay(g.P[idx].Z, o.Day)
		lines[idx]++
	}

	ui := sort.Search(len(g.U), func(i int) bool { return g.U[i].R >= o.R })
	if ui == len(g.U) || g.U[ui].R != o.R {
		g.U = append(g.U, ClaimUnit{})
		copy(g.U[ui+1:], g.U[ui:])
		g.U[ui] = ClaimUnit{R: o.R, X: [][2]int{}}
	}
	u := &g.U[ui]
	u.O++
	u.A = minDay(u.A, o.Day)
	u.Z = maxDay(u.Z, o.Day)
	u.Cg = minDay(u.Cg, o.Cg)
	u.X = addUnitLines(u.X, lines)
	g.Cg = minDay(g.Cg, o.Cg)
	return nil
}

func addUnitLines(x [][2]int, add map[int]int) [][2]int {
	m := map[int]int{}
	for _, p := range x {
		m[p[0]] += p[1]
	}
	for i, n := range add {
		m[i] += n
	}
	out := make([][2]int, 0, len(m))
	for i, n := range m {
		if n > 0 {
			out = append(out, [2]int{i, n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0] < out[j][0] })
	return out
}

// ForgetUnit removes every trace of one unit: its lines leave the coordinates
// they touched, emptied coordinates are dropped, the remaining coordinates'
// days are recomputed from the units still pointing at them, and a group with
// no unit and no truncated sighting is deleted. A legacy group that loses a
// unit is marked degraded.
func (c *Claims) ForgetUnit(unit string) (bool, error) {
	if c == nil {
		return false, nil
	}
	if c.V < 1 || c.V > ClaimsVersion {
		return false, ErrClaimsVersion
	}
	if c.UX != "" {
		return false, ErrClaimUnitsExternal
	}
	unit = strings.TrimSpace(unit)
	changed := false
	kept := c.G[:0]
	for _, g := range c.G {
		ui := -1
		for i := range g.U {
			if g.U[i].R == unit {
				ui = i
				break
			}
		}
		if ui < 0 {
			kept = append(kept, g)
			continue
		}
		changed = true
		gone := g.U[ui]
		g.U = append(g.U[:ui:ui], g.U[ui+1:]...)
		touched := map[int]bool{}
		for _, p := range gone.X {
			if p[0] < 0 || p[0] >= len(g.P) || p[1] <= 0 {
				continue // a malformed pair never adds lines back
			}
			g.P[p[0]].L -= p[1]
			if g.P[p[0]].L < 0 {
				g.P[p[0]].L = 0
			}
			touched[p[0]] = true
		}
		g = compactGroup(g, touched)
		if g.K.Ss == ClaimLegacy {
			g.Dg = true
		}
		if len(g.U) == 0 && g.Tr == 0 {
			continue
		}
		kept = append(kept, g)
	}
	c.G = kept
	return changed, nil
}

// compactGroup drops emptied coordinates and renumbers unit indexes. The days
// of a coordinate that lost lines are narrowed to the span of the units still
// pointing at it (never widened: a unit's span covers all its coordinates);
// untouched coordinates keep their days. The group change day is recomputed.
func compactGroup(g ClaimGroup, touched map[int]bool) ClaimGroup {
	remap := make([]int, len(g.P))
	np := make([]ClaimCoord, 0, len(g.P))
	for i, p := range g.P {
		if p.L <= 0 {
			remap[i] = -1
			continue
		}
		remap[i] = len(np)
		np = append(np, p)
	}
	spanA := make([]string, len(np))
	spanZ := make([]string, len(np))
	g.Cg = ""
	for ui := range g.U {
		u := &g.U[ui]
		nx := make([][2]int, 0, len(u.X))
		for _, x := range u.X {
			if x[0] < 0 || x[0] >= len(remap) || remap[x[0]] < 0 {
				continue
			}
			j := remap[x[0]]
			nx = append(nx, [2]int{j, x[1]})
			spanA[j] = minDay(spanA[j], u.A)
			spanZ[j] = maxDay(spanZ[j], u.Z)
		}
		u.X = nx
		g.Cg = minDay(g.Cg, u.Cg)
	}
	for i, p := range g.P {
		j := remap[i]
		if j < 0 || !touched[i] {
			continue
		}
		if spanA[j] != "" && spanA[j] > p.A {
			np[j].A = spanA[j]
		}
		if spanZ[j] != "" && spanZ[j] < p.Z {
			np[j].Z = spanZ[j]
		}
	}
	g.P = np
	return g
}

func cloneGroup(g ClaimGroup) ClaimGroup {
	out := g
	out.K = cloneClaimKey(g.K)
	out.SN = append([]string(nil), g.SN...)
	if g.SN == nil {
		out.SN = nil
	}
	out.P = append([]ClaimCoord{}, g.P...)
	out.U = make([]ClaimUnit, len(g.U))
	for i, u := range g.U {
		out.U[i] = u
		out.U[i].X = append([][2]int{}, u.X...)
	}
	return out
}

func cloneClaimKey(k ClaimKey) ClaimKey {
	out := k
	if k.Sc != nil {
		out.Sc = append([]ClaimScope{}, k.Sc...)
	}
	if k.To != nil {
		out.To = append([]string{}, k.To...)
	}
	if k.T != nil {
		t := *k.T
		out.T = &t
	}
	return out
}

// Clone returns a deep copy.
func (c *Claims) Clone() *Claims {
	if c == nil {
		return nil
	}
	out := &Claims{V: c.V, Seen: c.Seen, UX: c.UX, G: make([]ClaimGroup, len(c.G))}
	for i, g := range c.G {
		out.G[i] = cloneGroup(g)
	}
	return out
}

// MergeClaims unions two stores (dedup merge of two entries). Groups merge by
// id; within a group coordinates merge by key (b's new ones appended), units
// by reference with their indexes remapped, Tr adds up and Dg is or-ed; the
// opening texts and names come from a unless a has none. Groups are never
// compared or folded across ids. The result's Seen is empty: the caller sets
// it for the merged entry.
func MergeClaims(a, b *Claims) (*Claims, error) {
	for _, c := range []*Claims{a, b} {
		if c == nil {
			continue
		}
		if c.V < 1 || c.V > ClaimsVersion {
			return nil, fmt.Errorf("%w: cannot merge version %d", ErrClaimsVersion, c.V)
		}
		if c.UX != "" {
			return nil, ErrClaimUnitsExternal
		}
	}
	out := NewClaims()
	if a != nil {
		out = a.Clone()
		out.V = ClaimsVersion
		if out.G == nil {
			out.G = []ClaimGroup{}
		}
	}
	out.Seen = ""
	if a.Rejected() || b.Rejected() {
		out.Seen = ClaimsSeenRejected
	}
	if b == nil {
		return out, nil
	}
	for _, bg := range b.G {
		g := out.Group(bg.ID)
		if g == nil {
			ng := cloneGroup(bg)
			i := sort.Search(len(out.G), func(i int) bool { return out.G[i].ID >= bg.ID })
			out.G = append(out.G, ClaimGroup{})
			copy(out.G[i+1:], out.G[i:])
			out.G[i] = ng
			continue
		}
		mergeGroupInto(g, bg)
	}
	return out, nil
}

func mergeGroupInto(g *ClaimGroup, b ClaimGroup) {
	if g.Sit == "" && g.Exc == "" {
		g.Sit, g.Exc = b.Sit, b.Exc
	}
	if g.SN == nil && b.SN != nil {
		g.SN = append([]string(nil), b.SN...)
	}
	remap := make([]int, len(b.P))
	for i, bp := range b.P {
		key := coordKey(bp)
		idx := -1
		for j := range g.P {
			if coordKey(g.P[j]) == key {
				idx = j
				break
			}
		}
		if idx < 0 {
			g.P = append(g.P, bp)
			idx = len(g.P) - 1
		} else {
			g.P[idx].L += bp.L
			g.P[idx].A = minDay(g.P[idx].A, bp.A)
			g.P[idx].Z = maxDay(g.P[idx].Z, bp.Z)
		}
		remap[i] = idx
	}
	for _, bu := range b.U {
		add := map[int]int{}
		for _, x := range bu.X {
			if x[0] >= 0 && x[0] < len(remap) {
				add[remap[x[0]]] += x[1]
			}
		}
		ui := sort.Search(len(g.U), func(i int) bool { return g.U[i].R >= bu.R })
		if ui == len(g.U) || g.U[ui].R != bu.R {
			g.U = append(g.U, ClaimUnit{})
			copy(g.U[ui+1:], g.U[ui:])
			g.U[ui] = ClaimUnit{R: bu.R, X: [][2]int{}}
		}
		u := &g.U[ui]
		u.O += bu.O
		u.A = minDay(u.A, bu.A)
		u.Z = maxDay(u.Z, bu.Z)
		u.Cg = minDay(u.Cg, bu.Cg)
		u.X = addUnitLines(u.X, add)
	}
	g.Cg = minDay(g.Cg, b.Cg)
	g.Tr += b.Tr
	g.Dg = g.Dg || b.Dg
}

// ClaimBornRowsOnly reports whether every evidence row of an entry comes from
// the birth channel born (design 68 3.4): an about-me row has a unit ref under
// "about/" (or no ref and source S7), a first-run answer a ref under
// "onboarding/", a seed row a ref under "seed/" (or no ref and source "seed").
// History-era rows are judged the same way: a history row passes only when it
// is itself from the channel. It answers false for an entry without rows,
// when a row's channel cannot be told, and for an unknown channel, so a merged
// entry whose global may have come from a behaviour row never reads as a
// channel global.
func ClaimBornRowsOnly(born string, ev []Evidence) bool {
	if len(ev) == 0 {
		return false
	}
	for _, e := range ev {
		if !claimRowFromBorn(born, e) {
			return false
		}
	}
	return true
}

func claimRowFromBorn(born string, e Evidence) bool {
	ref := strings.ToLower(strings.TrimSpace(e.Ref))
	src := strings.TrimSpace(e.Source)
	switch born {
	case ClaimBornAboutMe:
		return strings.HasPrefix(ref, "about/") || (ref == "" && strings.EqualFold(src, SrcAbout))
	case ClaimBornOnboarding:
		return strings.HasPrefix(ref, "onboarding/")
	case ClaimBornSeedConfirmed, ClaimBornSeedOther:
		return strings.HasPrefix(ref, "seed/") || (ref == "" && strings.EqualFold(src, "seed"))
	}
	return false
}

// LegacyClaims freezes an entry's entry-level fields into one legacy group
// (design 68 3.4). born is the host's raw birth channel (one of the
// ClaimBorn* values, computed by the caller); it is written only when
// ClaimBornRowsOnly holds for the entry's evidence and no sighting was
// truncated. The result's Seen digests the entry's evidence. Entry.Count
// supplies the truncated sighting count.
func LegacyClaims(e *Entry, born string) (*Claims, error) {
	if e == nil {
		return nil, errors.New("claims: nil entry")
	}
	raw := ClaimKey{Ss: ClaimLegacy}
	for _, s := range e.Scopes {
		raw.Sc = append(raw.Sc, ClaimScope{K: s.Kind, N: s.Name})
	}
	if e.Leverage != nil {
		raw.R = e.Leverage.Reach
	}
	t := ClaimTime{}
	if e.Vt != nil {
		t.F, t.U = e.Vt.F, e.Vt.T
	} else {
		t.F, t.U = e.ValidFrom, e.ValidTo
	}
	if e.Leverage != nil {
		t.H = e.Leverage.Horizon
	}
	raw.T = &t
	raw.C = ClaimCond(e.Situation, e.Exception)

	firstDay := ""
	for _, ev := range e.Evidence {
		firstDay = minDay(firstDay, claimDay(ev.Day))
	}
	k, names, err := NormalizeClaimKey(raw, firstDay)
	if err != nil {
		// A legacy date outside the domain is not guessed; the caller reads
		// the entry's own fields as before.
		return nil, err
	}

	g := ClaimGroup{SN: names, Sit: e.Situation, Exc: e.Exception, P: []ClaimCoord{}, U: []ClaimUnit{}}
	days := map[string]map[string]bool{}
	liveDays := map[string]bool{}
	allBorn := ClaimBornRowsOnly(born, e.Evidence)
	skippedLive := false
	for _, ev := range e.Evidence {
		ref := strings.TrimSpace(ev.Ref)
		day := claimDay(ev.Day)
		live := ev.Era != EraHistory
		if ref == "" || day == "" {
			// A row without a unit or a day cannot be forgotten by unit. A
			// live one may be in Count while no unit holds it: the group
			// cannot prove it saw every sighting, so it keeps no channel.
			if live {
				skippedLive = true
			}
			continue
		}
		if live {
			liveDays[ref+"\x1f"+day] = true
		}
		row := cleanClaimCoord(ClaimCoord{
			S: ev.Source, Sp: ev.Space, Ws: ev.Workspace,
			Cls: string(ev.SessionClass), Au: string(ev.Authority), Ro: ev.Role, Era: ev.Era,
		})
		row.RK = ClaimRefKind(ref)
		if (row.Sp == "" && row.Ws == "") || k.R == ReachOneOff {
			row.T = ref
		}
		cg := ""
		if ev.Chg {
			cg = day
		}
		applyLegacyRow(&g, ref, day, cg, row)
		if days[ref] == nil {
			days[ref] = map[string]bool{}
		}
		days[ref][day] = true
	}
	for i := range g.U {
		g.U[i].O = len(days[g.U[i].R])
	}
	// Count holds the live (non-history) sightings only (curate's
	// HistoryFreeOccurrences), so only live unit-days answer for it: a history
	// row never hides a truncated live sighting.
	if sum := len(liveDays); e.Count > sum {
		g.Tr = e.Count - sum
	}
	if allBorn && g.Tr == 0 && !skippedLive {
		k.B = born
		k, _, _ = NormalizeClaimKey(k, firstDay)
	} else {
		k.B = ""
	}
	g.K = k
	g.ID = ClaimGroupID(k)
	return &Claims{V: ClaimsVersion, Seen: ClaimsSeenDigest(e.Evidence), G: []ClaimGroup{g}}, nil
}

func applyLegacyRow(g *ClaimGroup, ref, day, cg string, row ClaimCoord) {
	key := coordKey(row)
	idx := -1
	for i := range g.P {
		if coordKey(g.P[i]) == key {
			idx = i
			break
		}
	}
	if idx < 0 {
		nc := key
		nc.A, nc.Z = day, day
		g.P = append(g.P, nc)
		idx = len(g.P) - 1
	}
	g.P[idx].L++
	g.P[idx].A = minDay(g.P[idx].A, day)
	g.P[idx].Z = maxDay(g.P[idx].Z, day)

	ui := sort.Search(len(g.U), func(i int) bool { return g.U[i].R >= ref })
	if ui == len(g.U) || g.U[ui].R != ref {
		g.U = append(g.U, ClaimUnit{})
		copy(g.U[ui+1:], g.U[ui:])
		g.U[ui] = ClaimUnit{R: ref, X: [][2]int{}}
	}
	u := &g.U[ui]
	u.A = minDay(u.A, day)
	u.Z = maxDay(u.Z, day)
	u.Cg = minDay(u.Cg, cg)
	u.X = addUnitLines(u.X, map[int]int{idx: 1})
	g.Cg = minDay(g.Cg, cg)
}
