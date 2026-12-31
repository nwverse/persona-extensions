package main

import (
	"cmp"
	"context"
	"math"
	"slices"
)

const (
	readersMost = 8   // pages asked for at the same time
	pageLines   = 500 // how many lines a page spans, until pages have shown it
)

// page is what the hub answers for the lines after one: up to the line upto, with more after it or not.
type page[P any] struct {
	body P
	upto int
	more bool
}

// readPages reads the lines after from to the end. When the conversation is known to go on to about line last, several
// parts of it are read at the same time. early is given every page as it comes, in any order, with how many lines are
// still to read; take is given them in the order of the lines. The first lines of a page may be the last ones of the
// page before. Neither is called while another call goes on.
func readPages[P any](ctx context.Context, from, last int, get func(ctx context.Context, after int) (page[P], error), early func(body P, left int), take func(body P) error) error {
	// part is a stretch of lines still to read. The last part has no end: end is only where it is expected.
	type part struct {
		at, end          int
		open, busy, done bool
	}
	type answer struct {
		page[P]
		part  *part
		after int
		err   error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan answer, readersMost)
	parts := []*part{{at: from, end: max(from, last), open: true}}
	running, span, reach := 0, pageLines, from
	var held []answer // pages read before those ahead of them

	next := func() *part { // a part nobody reads, or the second half of the longest one
		var longest *part
		for _, p := range parts {
			switch {
			case p.done:
			case !p.busy:
				return p
			case longest == nil || p.end-p.at > longest.end-longest.at:
				longest = p
			}
		}
		if longest == nil || longest.end-longest.at <= 2*span {
			return nil
		}
		half := &part{at: longest.at + (longest.end-longest.at)/2, end: longest.end, open: longest.open}
		longest.end, longest.open = half.at, false
		parts = append(parts, half)
		return half
	}
	for {
		for running < readersMost {
			p := next()
			if p == nil {
				break
			}
			p.busy = true
			running++
			go func(after int) {
				got, err := get(ctx, after)
				answers <- answer{page: got, part: p, after: after, err: err}
			}(p.at)
		}
		if running == 0 {
			return nil
		}
		got := <-answers
		running--
		if got.err != nil {
			return got.err
		}
		p := got.part
		p.busy = false
		if got.more && got.upto > got.after {
			span = (span + got.upto - got.after) / 2
			p.at = got.upto
			p.done = !p.open && p.at >= p.end
		} else { // nothing is left after this page, in the parts behind it either
			got.upto = math.MaxInt
			for _, behind := range parts {
				behind.done = behind.done || behind.at >= p.at
			}
		}
		left := 0
		for _, p := range parts {
			if !p.done {
				left += max(p.end-p.at, 0)
			}
		}
		early(got.body, left)
		held = append(held, got)
		slices.SortFunc(held, func(a, b answer) int { return cmp.Compare(a.after, b.after) })
		for len(held) > 0 && held[0].after <= reach {
			if err := take(held[0].body); err != nil {
				return err
			}
			reach = max(reach, held[0].upto)
			held = held[1:]
		}
	}
}
