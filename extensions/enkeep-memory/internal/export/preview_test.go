package export

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// Preview gives the files a compile writes, line by line, and leaves the
// state as it was.
func TestPreviewMatchesCompileAndChangesNothing(t *testing.T) {
	st := fixture()
	before, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Preview(context.Background(), st, Options{Lang: "zh-Hans", Loc: time.UTC, Now: func() time.Time { return now }, Model: &echo{}})
	if err != nil {
		t.Fatal(err)
	}
	after, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("Preview changed the state")
	}

	dir := t.TempDir()
	compile(t, fixture(), dir, nil)
	seen := map[string]bool{}
	for _, f := range files {
		if got := read(t, dir, f.Path); got != f.Content {
			t.Errorf("%s: preview differs from the written file:\n%s\n---\n%s", f.Path, f.Content, got)
		}
		seen[f.Exit] = true
		for _, l := range f.Lines {
			if l.ID == "" {
				t.Errorf("%s: line without an id %+v", f.Path, l)
			}
		}
	}
	if !seen["A"] || !seen["D"] {
		t.Fatalf("exits previewed: %v", seen)
	}
	var a *PreviewFile
	for i := range files {
		if files[i].Path == InstructionsPath {
			a = &files[i]
		}
	}
	if a == nil || len(a.Lines) == 0 || a.Lines[0].Text == "" {
		t.Fatalf("instructions lines: %+v", a)
	}
}
