package export

import (
	"context"
	"sort"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// PreviewFile is one exit file as a compile would write it.
type PreviewFile struct {
	Path    string
	Exit    string
	Content string
	// Lines are the entries the file carries, in file order, each with the
	// line text the compile gave it.
	Lines []PreviewLine
}

// PreviewLine is one entry's line in an exit file.
type PreviewLine struct {
	ID   string
	Text string
}

// Preview returns the exit files a compile would write, without writing
// anything, calling a model or the hub, or changing the state: the same
// selection, lines and rendering as Compile, with o.Model, o.Hub and
// o.MutateEntry ignored (an entry the compile would update is updated on a
// copy). Lines already rewritten are reused; an entry without one carries
// its own text when it passes the check. Nil while the first-run replay is
// not done, as Compile then writes nothing either.
func Preview(ctx context.Context, st *store.State, o Options) ([]PreviewFile, error) {
	if st.Backfill != nil && st.Backfill.Finished == "" {
		return nil, nil
	}
	copies := map[string]*entry.Entry{}
	o.Model, o.Hub, o.Event = nil, nil, nil
	o.MutateEntry = func(id string) *entry.Entry {
		if e := copies[id]; e != nil {
			return e
		}
		cp := &entry.Entry{}
		if e := st.Entries[id]; e != nil {
			*cp = *e
		}
		copies[id] = cp
		return cp
	}
	c := &compiler{o: o, st: st, fw: fixed(o.Lang),
		rep: &Report{Files: map[string]FileReport{}, Sections: map[string]int{}, SecLines: map[string]int{}}}
	c.indexProjects()
	c.never = c.neverLines()
	p := c.plan()
	texts := c.texts(ctx, p.wants)
	if c.held != nil {
		return nil, c.held
	}
	files := c.render(p, texts)
	out := make([]PreviewFile, 0, len(files))
	for _, f := range files {
		pf := PreviewFile{Path: f.path, Exit: f.exit, Content: f.content}
		for _, id := range f.ids {
			t := oneLine(texts[id])
			if e := st.Entries[id]; t == "" && e != nil {
				// An open commitment goes out as its title, not as a rewritten line.
				if ls := c.commitmentLines([]*entry.Entry{e}); len(ls) > 0 {
					t = ls[0].text
				}
			}
			pf.Lines = append(pf.Lines, PreviewLine{ID: id, Text: t})
		}
		out = append(out, pf)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
