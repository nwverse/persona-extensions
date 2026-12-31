package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestClassifyPathDeliverablesAndExclusions(t *testing.T) {
	ha := HomeAliases{Home: "/home/alex", RealHome: "/data00/home/alex"}

	accepted := []struct {
		path     string
		explicit bool
		wantKind ArtifactKind
	}{
		{"/Users/alex/Documents/kyoto-itinerary.pdf", false, KindPDF},
		{"~/Reports/q3-budget.xlsx", false, KindSheet},
		{"/home/alex/work/weekly-summary.md", false, KindDoc},
		{"/home/alex/work/sales-2026.csv", false, KindSheet},
		{"/home/alex/work/roadmap-deck.pptx", false, KindSlide},
		{"/home/alex/work/floorplan-render.png", false, KindImage},
		{"/home/alex/work/dashboard-preview.html", false, KindWeb},
		{"/home/alex/work/demo-clip.mp4", false, KindMedia},
		{"/home/alex/work/handout-pack.zip", false, KindArchive},
		{"/home/alex/work/export-bundle.tar.gz", false, KindArchive},
		{"/home/alex/work/notes.txt", true, KindDoc},
		{"/home/alex/work/verify-final.png", true, KindImage},
		// Explicit Persona & project scratch deliverable locations must be accepted:
		{"~/.persona/assistant/weekly-brief.md", false, KindDoc},
		{"/home/alex/.persona/assistant/exports/summary.pdf", false, KindPDF},
		{"/data00/home/alex/.persona/assistant/.scratch/trip/plan.md", false, KindDoc},
		{"~/.persona/assistant/.scratch/charts/budget.png", false, KindImage},
		{"~/.persona/scratch/q4-report.csv", false, KindSheet},
		{"/data00/home/alex/.persona/scratch/slides/demo.pptx", false, KindSlide},
		{"/home/alex/projects/garden/.scratch/layout.png", false, KindImage},
		{"/data00/home/alex/projects/garden/.scratch/notes/plan.md", false, KindDoc},
	}
	for _, tc := range accepted {
		kind, _, _, ok := ClassifyPathWithHome(tc.path, tc.explicit, ha, true)
		if !ok || kind != tc.wantKind {
			t.Errorf("ClassifyPathWithHome(%q, explicit=%v) = (%q, ok=%v), want (%q, true)", tc.path, tc.explicit, kind, ok, tc.wantKind)
		}
	}

	rejected := []struct {
		path     string
		explicit bool
		reason   string
	}{
		{"https://example.com/guide.pdf", true, "external reference URL"},
		{"persona://session/m1/s1", true, "internal URI"},
		{"/home/alex/repo/main.go", true, "source code"},
		{"/home/alex/repo/app.tsx", true, "source code"},
		{"/home/alex/repo/README.md", true, "repo meta-doc"},
		{"/home/alex/repo/CLAUDE.md", true, "repo meta-doc"},
		{"/home/alex/repo/AGENTS.md", true, "repo meta-doc"},
		{"/home/alex/repo/SKILL.md", true, "repo meta-doc"},
		{"/home/alex/repo/docs/lessons/common.md", true, "internal lessons doc"},
		{"/home/alex/repo/docs/archive/old-plan.md", true, "archive doc"},
		{"/home/alex/repo/node_modules/pkg/guide.md", true, "node_modules"},
		{"/home/alex/repo/dist/report.html", true, "build dist"},
		{"/home/alex/repo/testdata/sample.csv", true, "testdata"},
		{"/home/alex/repo/app_test.md", true, "test file"},
		{"/home/alex/work/debug-screenshot.png", false, "process screenshot"},
		{"/home/alex/work/before-fix.png", false, "process screenshot"},
		{"/home/alex/work/build.log", true, "log file"},
		{"/home/alex/work/output.txt", true, "log-like txt"},
		{"/home/alex/work/plain.txt", false, "non-explicit txt"},
		// Blocked hidden locations, other ~/.persona dirs, nested hidden dirs, and credentials:
		{"/home/alex/.persona/hub.json", true, "hub credential"},
		{"/home/alex/.persona/operator.json", true, "operator credential"},
		{"/home/alex/.persona/data/private-notes.md", true, "other ~/.persona subdir"},
		{"/home/alex/.persona/config/settings.md", true, "other ~/.persona subdir"},
		{"/home/alex/.persona/other/.scratch/report.md", true, "scratch under blocked .persona subdir"},
		{"/home/alex/.persona/assistant/.hidden/report.md", true, "nested hidden dir in assistant"},
		{"/home/alex/.persona/assistant/.scratch/.cache/report.md", true, "nested hidden dir in assistant/.scratch"},
		{"/home/alex/.persona/assistant/.scratch/hub.json", true, "credential filename in allowed dir"},
		{"/home/alex/.persona/assistant/api_token.md", true, "token filename in allowed dir"},
		{"/home/alex/.persona/scratch/.secret/report.md", true, "nested hidden dir in scratch"},
		{"/home/alex/projects/garden/.scratch/.hidden/plan.md", true, "nested hidden dir in project .scratch"},
		{"/home/alex/projects/garden/.scratch/.env", true, "env file in project .scratch"},
		{"/home/alex/projects/garden/.scratch/secret_notes.md", true, "secret name in project .scratch"},
		{"/home/alex/.ssh/.scratch/key.md", true, "scratch inside blocked .ssh dir"},
		{"/.scratch/root-file.md", true, "root-level .scratch"},
		{"/home/alex/.ssh/id_rsa.pub", true, "hidden ssh dir"},
		{"/home/alex/work/hub.json", true, "hub credential filename"},
		{"/home/alex/work/operator.json", true, "operator credential filename"},
		{"/home/alex/work/.env", true, "env secret"},
		{"/home/alex/work/api_secret_notes.md", true, "secret filename"},
		{"/home/alex/work/prod_token.pdf", true, "token filename"},
		{"/etc/passwd", true, "system path"},
	}
	for _, tc := range rejected {
		kind, _, _, ok := ClassifyPathWithHome(tc.path, tc.explicit, ha, true)
		if ok {
			t.Errorf("ClassifyPathWithHome(%q, explicit=%v) accepted as %q; must reject (%s)", tc.path, tc.explicit, kind, tc.reason)
		}
	}
}

func TestHomeAliasDeduplication(t *testing.T) {
	// Simulate /home/alex -> /data00/home/alex symlink alias.
	tmp := t.TempDir()
	realHome := filepath.Join(tmp, "data00", "home", "alex")
	linkParent := filepath.Join(tmp, "home")
	linkHome := filepath.Join(linkParent, "alex")
	if err := os.MkdirAll(filepath.Join(realHome, ".persona", "assistant", ".scratch"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(linkParent, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}

	ha := NewHomeAliases(linkHome)
	p1 := filepath.Join(linkHome, ".persona", "assistant", ".scratch", "report.md")
	p2 := filepath.Join(realHome, ".persona", "assistant", ".scratch", "report.md")
	p3 := "~/.persona/assistant/.scratch/report.md"

	_, _, c1, ok1 := ClassifyPathWithHome(p1, true, ha, false)
	_, _, c2, ok2 := ClassifyPathWithHome(p2, true, ha, false)
	_, _, c3, ok3 := ClassifyPathWithHome(p3, true, ha, false)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("expected all three alias paths to classify ok, got %v %v %v", ok1, ok2, ok3)
	}
	if c1 != c2 || c2 != c3 {
		t.Fatalf("alias paths did not canonicalize identically: %q vs %q vs %q", c1, c2, c3)
	}

	t1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	list := merged([]Artifact{
		{CanonicalPath: c1, Path: c1, Kind: KindDoc, Extension: ".md", IsLocal: true, UpdatedAt: t1},
		{CanonicalPath: c2, Path: c2, Kind: KindDoc, Extension: ".md", IsLocal: true, UpdatedAt: t2},
	})
	if len(list) != 1 || list[0].UpdateCount != 2 || !list[0].UpdatedAt.Equal(t2) {
		t.Fatalf("home alias paths failed to deduplicate into 1 updated artifact: %+v", list)
	}
}

func TestExtractDeliverablePathsAndDeduplication(t *testing.T) {
	reply := `Here is your travel plan:
file: /home/alex/Documents/kyoto-plan.pdf
Also updated [Budget](file:///home/alex/Documents/kyoto-budget.csv) and ` + "`/home/alex/Documents/hotel-map.png`" + `.
Reference link: https://example.com/kyoto-pass
- Artifact: doc /home/alex/Documents/packing-list.md
`
	mentions := ExtractDeliverablePaths(reply)
	got := make(map[string]bool, len(mentions))
	for _, m := range mentions {
		got[m.Path] = m.Explicit
	}
	if !got["/home/alex/Documents/kyoto-plan.pdf"] {
		t.Fatalf("expected explicit kyoto-plan.pdf, got %#v", got)
	}
	if !got["/home/alex/Documents/packing-list.md"] {
		t.Fatalf("expected explicit packing-list.md, got %#v", got)
	}
	if _, ok := got["/home/alex/Documents/kyoto-budget.csv"]; !ok {
		t.Fatalf("expected cited kyoto-budget.csv, got %#v", got)
	}
	if _, ok := got["/home/alex/Documents/hotel-map.png"]; !ok {
		t.Fatalf("expected cited hotel-map.png, got %#v", got)
	}

	t1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)

	list := merged([]Artifact{
		{
			Title:         "kyoto-plan.pdf",
			Path:          "/home/alex/Documents/kyoto-plan.pdf",
			CanonicalPath: "/home/alex/Documents/kyoto-plan.pdf",
			Kind:          KindPDF,
			Extension:     ".pdf",
			UpdatedAt:     t1,
		},
		{
			Title:         "kyoto-plan.pdf",
			Path:          "/home/alex/Documents/kyoto-plan.pdf",
			CanonicalPath: "/home/alex/Documents/kyoto-plan.pdf",
			Kind:          KindPDF,
			Extension:     ".pdf",
			UpdatedAt:     t2,
		},
		{
			Title:         "packing-list.md",
			Path:          "/home/alex/Documents/packing-list.md",
			CanonicalPath: "/home/alex/Documents/packing-list.md",
			Kind:          KindDoc,
			Extension:     ".md",
			UpdatedAt:     t3,
		},
	})
	if len(list) != 2 {
		t.Fatalf("len(list) = %d, want 2", len(list))
	}
	if list[0].Title != "packing-list.md" || list[1].Title != "kyoto-plan.pdf" {
		t.Fatalf("unexpected newest-first order: %+v", list)
	}
	if list[1].UpdateCount != 2 || !list[1].UpdatedAt.Equal(t2) {
		t.Fatalf("deduplicated item lost update count or metadata: %+v", list[1])
	}
}

func merged(all []Artifact) []Artifact {
	files := map[string]Artifact{}
	for _, art := range all {
		art.ID, art.UpdateCount = MakeArtifactID(art.MachineID, art.CanonicalPath), 1
		addArtifact(files, art)
	}
	return sortedArtifacts(files)
}
