package main

import (
	"testing"
	"time"
)

func TestClassifyPathDeliverablesAndExclusions(t *testing.T) {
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
	}
	for _, tc := range accepted {
		kind, _, _, ok := ClassifyPath(tc.path, tc.explicit)
		if !ok || kind != tc.wantKind {
			t.Errorf("ClassifyPath(%q, explicit=%v) = (%q, ok=%v), want (%q, true)", tc.path, tc.explicit, kind, ok, tc.wantKind)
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
		{"/home/alex/.persona/hub.json", true, "hidden dir and credential"},
		{"/home/alex/.ssh/id_rsa.pub", true, "hidden ssh dir"},
		{"/home/alex/work/hub.json", true, "hub credential filename"},
		{"/home/alex/work/operator.json", true, "operator credential filename"},
		{"/home/alex/work/.env", true, "env secret"},
		{"/home/alex/work/api_secret_notes.md", true, "secret filename"},
		{"/home/alex/work/prod_token.pdf", true, "token filename"},
		{"/etc/passwd", true, "system path"},
	}
	for _, tc := range rejected {
		kind, _, _, ok := ClassifyPath(tc.path, tc.explicit)
		if ok {
			t.Errorf("ClassifyPath(%q, explicit=%v) accepted as %q; must reject (%s)", tc.path, tc.explicit, kind, tc.reason)
		}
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

	merged := MergeArtifacts([]Artifact{
		{
			Title:         "kyoto-plan.pdf",
			Path:          "/home/alex/Documents/kyoto-plan.pdf",
			CanonicalPath: "/home/alex/Documents/kyoto-plan.pdf",
			Kind:          KindPDF,
			Extension:     ".pdf",
			SourceTitle:   "Plan Kyoto trip",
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
	if len(merged) != 2 {
		t.Fatalf("len(merged) = %d, want 2", len(merged))
	}
	if merged[0].Title != "packing-list.md" || merged[1].Title != "kyoto-plan.pdf" {
		t.Fatalf("unexpected newest-first order: %+v", merged)
	}
	if merged[1].UpdateCount != 2 || !merged[1].UpdatedAt.Equal(t2) || merged[1].SourceTitle != "Plan Kyoto trip" {
		t.Fatalf("deduplicated item lost update count or metadata: %+v", merged[1])
	}
}
