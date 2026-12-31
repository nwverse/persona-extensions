package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The hub refuses a whole page that exceeds the view limits, so every size a real library or file can have must fit.
func TestViewsStayWithinHubLimits(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "trip")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var paths []string
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	for _, chars := range []string{"a", "行"} {
		write("long-"+fmt.Sprint(len(chars))+".md", strings.Repeat(chars, 60000))
	}
	write("own-links.md", "[Top](#top) ![map](map.png) [notes](../notes.md) [site](https://example.com/a) [old](http://example.com)\n```\n[a](b)\n```\n")
	write("reference-links.md", "See [the notes][n].\n\n[n]: ../notes.md\n<b>bold</b>\n")
	write("unfinished.md", "a [link](\n#top) and `code\n")
	write("wide.csv", strings.Repeat("name,", 21)+"last\n"+strings.Repeat(strings.Repeat("1,", 21)+"2\n", 200))
	write("one-huge-cell.csv", "name\n\""+strings.Repeat("a", 60000))
	write("header-only.csv", "name,price\n")
	write("empty.md", "")
	write("empty.csv", "")
	write("blank-lines.csv", "\n\n")
	previews := len(paths)
	for i := range 150 {
		write(fmt.Sprintf("photo-%03d.png", i), string(makeSamplePNG(t)))
	}

	src := messagesNaming(now, paths...)
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollector(src, dir, clock), HomeDir: dir, Now: clock}
	if got := strings.Count(viewJSON(t, app, pageState{}), `"type":"row"`); got != len(paths) {
		t.Errorf("the list shows %d rows, want all %d", got, len(paths))
	}
	for _, a := range filesOf(t, app.Collector) {
		if a.Kind != KindImage {
			t.Run(a.Title, func(t *testing.T) { viewJSON(t, app, pageState{SelectedID: a.ID}) })
			previews--
		}
	}
	if previews != 0 {
		t.Errorf("%d previews were not checked", previews)
	}
}

func TestVeryLongListStaysWithinHubLimit(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	var files []Artifact
	for i := range 400 {
		p := fmt.Sprintf("/home/alex-example/trip/plan-%d.md", i)
		files = append(files, Artifact{ID: MakeArtifactID("", p), Title: fmt.Sprintf("plan-%d.md", i), Path: p, CanonicalPath: p, Kind: KindDoc, Extension: ".md", UpdatedAt: now.Add(-time.Duration(i) * time.Minute)})
	}
	view := (&App{}).renderListView(enTexts, now, files, "hub", Prefs{Hidden: map[string]time.Time{files[0].ID: now}}, pageState{})
	assertValidExtensionView(t, view)
}

// A picture past what the hub takes has its icon in the list, not a thumbnail that cannot load.
func TestHeavyPictureHasNoThumbnail(t *testing.T) {
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	small, heavy := filepath.Join(dir, "small.png"), filepath.Join(dir, "heavy.png")
	for p, size := range map[string]int{small: 0, heavy: maxImageFileBytes} {
		if err := os.WriteFile(p, append(makeSamplePNG(t), make([]byte, size)...), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	clock := func() time.Time { return now }
	app := &App{Collector: NewCollector(messagesNaming(now, small, heavy), dir, clock), HomeDir: dir, Now: clock}
	for _, row := range panel(t, app, tripChat, pageState{}, "", nil).Sections[0].Items {
		if (row.Thumbnail != nil) != (row.Title == "small.png") {
			t.Errorf("%s: thumbnail=%v", row.Title, row.Thumbnail != nil)
		}
	}
}
