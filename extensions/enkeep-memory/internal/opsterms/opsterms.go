// Package opsterms holds the deployment-local list of operational terms (host names, private services, internal
// tools) that mark a memory entry as an environment/tool runbook rather than a reusable rule.
//
// The extension ships no such list: which names are "ops" depends entirely on the deployment, so the default is
// empty and matches nothing. A deployment supplies its own list, merged from (in order):
//
//   - the ENKEEP_AUDIT_OPS_TERMS environment variable (comma or newline separated);
//   - the file named by ENKEEP_AUDIT_OPS_TERMS_FILE;
//   - audit-ops-terms.local.txt in the extension's data directory;
//   - terms passed on a command line (review-bundle -audit-ops-terms).
//
// A file holds one or more terms per line, separated by commas; a '#' starts a comment. A missing file is skipped
// silently. Terms match literally (regular-expression metacharacters are escaped), case-insensitively, and an ASCII
// edge of a term only matches at a word boundary, so "node-b" does not match "node-b2".
package opsterms

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

const (
	// EnvTerms is an inline comma-separated term list.
	EnvTerms = "ENKEEP_AUDIT_OPS_TERMS"
	// EnvTermsFile names a term-list file.
	EnvTermsFile = "ENKEEP_AUDIT_OPS_TERMS_FILE"
	// LocalFileName is the term-list file looked up in the data directory.
	LocalFileName = "audit-ops-terms.local.txt"
)

// Parse splits a term list: commas and newlines separate terms, '#' starts a comment, blanks are dropped.
func Parse(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		for _, raw := range strings.Split(line, ",") {
			if t := strings.TrimSpace(raw); t != "" {
				out = append(out, t)
			}
		}
	}
	return out
}

// Load merges the terms from the environment, the env-named file, dataDir's local file (when dataDir is not empty)
// and extra (each a comma-separated list), dropping case-insensitive duplicates. A file that does not exist is
// skipped; any other read error is returned together with the terms read so far.
func Load(dataDir string, extra ...string) ([]string, error) {
	var lists []string
	var errs []error
	lists = append(lists, os.Getenv(EnvTerms))
	readFile := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			return
		}
		lists = append(lists, string(raw))
	}
	if p := strings.TrimSpace(os.Getenv(EnvTermsFile)); p != "" {
		readFile(p)
	}
	if strings.TrimSpace(dataDir) != "" {
		readFile(filepath.Join(dataDir, LocalFileName))
	}
	lists = append(lists, extra...)
	return Dedup(lists...), errors.Join(errs...)
}

// Dedup parses each list and keeps the first spelling of every case-insensitively distinct term.
func Dedup(lists ...string) []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range lists {
		for _, t := range Parse(l) {
			k := strings.ToLower(t)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, t)
		}
	}
	return out
}

func isASCIIWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

// Compile builds a case-insensitive literal matcher for terms, or nil when there are none.
func Compile(terms []string) *regexp.Regexp {
	var pats []string
	for _, t := range terms {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		p := regexp.QuoteMeta(t)
		if isASCIIWordByte(t[0]) {
			p = `\b` + p
		}
		if isASCIIWordByte(t[len(t)-1]) {
			p += `\b`
		}
		pats = append(pats, p)
	}
	if len(pats) == 0 {
		return nil
	}
	return regexp.MustCompile(`(?i)(?:` + strings.Join(pats, `|`) + `)`)
}

func asciiLowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

type acEdge struct {
	b    byte
	next uint32
}

type acNode struct {
	edges  []acEdge
	fail   uint32
	accept bool
}

// termPrefilter is an immutable, ASCII-case-insensitive Aho-Corasick automaton
// over the literal terms installed via Install. Whenever mayMatch returns false,
// no installed term can appear as a case-insensitive substring of s (with or
// without ASCII word boundaries), avoiding RE2 execution on the 95%+ miss path.
type termPrefilter struct {
	rootNext [256]uint32
	nodes    []acNode
	minLen   int
}

func compileTermPrefilter(terms []string) *termPrefilter {
	var clean []string
	minLen := 0
	for _, raw := range terms {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		// Any non-ASCII rune with a distinct Unicode case fold (e.g. 'é'/'É')
		// or literal U+FFFD (which RE2 also matches on invalid UTF-8 bytes)
		// bypasses the byte prefilter so RE2 handles full Unicode semantics.
		for _, r := range t {
			if r == utf8.RuneError || (r >= utf8.RuneSelf && unicode.SimpleFold(r) != r) {
				return nil
			}
		}
		if minLen == 0 || len(t) < minLen {
			minLen = len(t)
		}
		clean = append(clean, t)
	}
	if len(clean) == 0 {
		return nil
	}

	nodes := make([]acNode, 1, len(clean)*8+1)
	findEdge := func(state uint32, b byte) (uint32, bool) {
		for _, e := range nodes[state].edges {
			if e.b == b {
				return e.next, true
			}
		}
		return 0, false
	}

	for _, t := range clean {
		cur := uint32(0)
		for i := 0; i < len(t); i++ {
			b := asciiLowerByte(t[i])
			if nxt, ok := findEdge(cur, b); ok {
				cur = nxt
				continue
			}
			nxt := uint32(len(nodes))
			nodes = append(nodes, acNode{})
			nodes[cur].edges = append(nodes[cur].edges, acEdge{b: b, next: nxt})
			cur = nxt
		}
		nodes[cur].accept = true
	}

	for i := range nodes {
		if len(nodes[i].edges) > 1 {
			sort.Slice(nodes[i].edges, func(a, b int) bool {
				return nodes[i].edges[a].b < nodes[i].edges[b].b
			})
		}
	}

	pf := &termPrefilter{nodes: nodes, minLen: minLen}
	queue := make([]uint32, 0, len(nodes))
	for _, e := range nodes[0].edges {
		pf.rootNext[e.b] = e.next
		nodes[e.next].fail = 0
		queue = append(queue, e.next)
	}
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for _, e := range nodes[u].edges {
			v := e.next
			f := nodes[u].fail
			for f != 0 {
				if nxt, ok := findEdge(f, e.b); ok {
					f = nxt
					break
				}
				f = nodes[f].fail
			}
			if f == 0 {
				f = pf.rootNext[e.b]
			}
			nodes[v].fail = f
			if nodes[f].accept {
				nodes[v].accept = true
			}
			queue = append(queue, v)
		}
	}
	pf.nodes = nodes
	return pf
}

func (pf *termPrefilter) step(state uint32, b byte) uint32 {
	for state != 0 {
		edges := pf.nodes[state].edges
		if len(edges) <= 6 {
			for i := range edges {
				if edges[i].b == b {
					return edges[i].next
				}
				if edges[i].b > b {
					break
				}
			}
		} else {
			lo, hi := 0, len(edges)
			for lo < hi {
				mid := int(uint(lo+hi) >> 1)
				if edges[mid].b < b {
					lo = mid + 1
				} else {
					hi = mid
				}
			}
			if lo < len(edges) && edges[lo].b == b {
				return edges[lo].next
			}
		}
		state = pf.nodes[state].fail
	}
	return pf.rootNext[b]
}

// mayMatch reports whether s may match the compiled regex. Returning false
// guarantees the compiled regex cannot match s. Falls back to true if s
// contains Unicode characters (U+017F long s, U+212A Kelvin sign) that RE2
// (?i) folds onto ASCII letters.
func (pf *termPrefilter) mayMatch(s string) bool {
	n := len(s)
	if n < pf.minLen {
		return false
	}
	var state uint32
	for i := 0; i < n; i++ {
		b := s[i]
		// Guard Unicode (?i) ASCII-folding edge cases:
		//   U+017F (ſ) = 0xC5 0xBF -> folds to 's'/'S'
		//   U+212A (K) = 0xE2 0x84 0xAA -> folds to 'k'/'K'
		if b == 0xC5 && i+1 < n && s[i+1] == 0xBF {
			return true
		}
		if b == 0xE2 && i+2 < n && s[i+1] == 0x84 && s[i+2] == 0xAA {
			return true
		}
		lb := asciiLowerByte(b)
		if state == 0 {
			state = pf.rootNext[lb]
		} else {
			state = pf.step(state, lb)
		}
		if state != 0 && pf.nodes[state].accept {
			return true
		}
	}
	return false
}

type activeMatcher struct {
	re        *regexp.Regexp
	prefilter *termPrefilter
}

var active atomic.Pointer[activeMatcher]

// Install makes terms the process-wide list Match consults (nil or empty clears it).
func Install(terms []string) {
	re := Compile(terms)
	if re == nil {
		active.Store(nil)
		return
	}
	active.Store(&activeMatcher{
		re:        re,
		prefilter: compileTermPrefilter(terms),
	})
}

// Active returns the installed matcher, or nil when no terms are installed.
func Active() *regexp.Regexp {
	if m := active.Load(); m != nil {
		return m.re
	}
	return nil
}

// Swap replaces the process-wide active matcher with re and returns the
// previous matcher so callers and tests can restore prior state unconditionally.
func Swap(re *regexp.Regexp) *regexp.Regexp {
	var next *activeMatcher
	if re != nil {
		next = &activeMatcher{re: re}
	}
	if prev := active.Swap(next); prev != nil {
		return prev.re
	}
	return nil
}

// Match reports whether s contains an installed term; with none installed it is always false.
func Match(s string) bool {
	m := active.Load()
	if m == nil || m.re == nil {
		return false
	}
	if m.prefilter != nil && !m.prefilter.mayMatch(s) {
		return false
	}
	return m.re.MatchString(s)
}
