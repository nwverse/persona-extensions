package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeSamplePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 40, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode sample png: %v", err)
	}
	return buf.Bytes()
}

func TestPreviewRejectsArbitraryUnindexedPaths(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "public-notes.md")
	if err := os.WriteFile(docPath, []byte("# Hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	emptyCatalog := map[string]Artifact{}
	res, err := ReadArtifactPreview(emptyCatalog, docPath, dir)
	if !errors.Is(err, errNotIndexed) || res.Kind != PreviewBlocked {
		t.Fatalf("raw path as ID = (%+v, %v), want (PreviewBlocked, errNotIndexed)", res, err)
	}
	res, err = ReadArtifactPreview(emptyCatalog, "/etc/hosts", dir)
	if !errors.Is(err, errNotIndexed) || res.Kind != PreviewBlocked {
		t.Fatalf("/etc/hosts as ID = (%+v, %v), want (PreviewBlocked, errNotIndexed)", res, err)
	}
	if _, _, err := ReadArtifactImageBytes(emptyCatalog, "artifact:"+docPath, dir); !errors.Is(err, errNotIndexed) {
		t.Fatalf("ReadArtifactImageBytes raw path err = %v, want errNotIndexed", err)
	}
	if _, _, err := ReadArtifactImageBytes(emptyCatalog, docPath, dir); !errors.Is(err, errNotIndexed) {
		t.Fatalf("ReadArtifactImageBytes missing prefix err = %v, want errNotIndexed", err)
	}
}

func TestPreviewAllowsPersonaAndProjectScratchButBlocksEscapesAndNestedHidden(t *testing.T) {
	// Set up symlinked home alias: <tmp>/home/alex -> <tmp>/data00/home/alex
	tmp := t.TempDir()
	realHome := filepath.Join(tmp, "data00", "home", "alex")
	linkParent := filepath.Join(tmp, "home")
	linkHome := filepath.Join(linkParent, "alex")

	assistantDir := filepath.Join(realHome, ".persona", "assistant")
	assistantScratch := filepath.Join(assistantDir, ".scratch", "report")
	personaScratch := filepath.Join(realHome, ".persona", "scratch")
	projectScratch := filepath.Join(realHome, "projects", "trip", ".scratch")
	nestedHidden := filepath.Join(assistantScratch, ".hidden")
	otherPersonaData := filepath.Join(realHome, ".persona", "data")

	for _, d := range []string{assistantScratch, personaScratch, projectScratch, nestedHidden, otherPersonaData, linkParent} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}

	// Legitimate files in allowed Persona & project scratch locations.
	fAssistant := filepath.Join(linkHome, ".persona", "assistant", "summary.md")
	fAssistantScratch := filepath.Join(linkHome, ".persona", "assistant", ".scratch", "report", "brief.md")
	fPersonaScratch := filepath.Join(realHome, ".persona", "scratch", "budget.csv")
	fProjectScratch := filepath.Join(linkHome, "projects", "trip", ".scratch", "chart.png")

	if err := os.WriteFile(fAssistant, []byte("# Assistant Summary"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fAssistantScratch, []byte("# Scratch Brief"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fPersonaScratch, []byte("Item,Cost\nTrain,200\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fProjectScratch, makeSamplePNG(t), 0o600); err != nil {
		t.Fatal(err)
	}

	// Blocked files & symlink escapes inside allowed locations.
	fHubJSON := filepath.Join(realHome, ".persona", "hub.json")
	fOtherPersona := filepath.Join(otherPersonaData, "private.md")
	fNestedHidden := filepath.Join(nestedHidden, "secret.md")
	fCredInScratch := filepath.Join(assistantScratch, "api_token.md")
	if err := os.WriteFile(fHubJSON, []byte(`{"token":"redacted"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fOtherPersona, []byte("private data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fNestedHidden, []byte("nested hidden"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fCredInScratch, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkEscapeHub := filepath.Join(assistantScratch, "escape-hub.md")
	linkEscapeData := filepath.Join(projectScratch, "escape-data.md")
	linkEscapeNested := filepath.Join(assistantScratch, "escape-nested.md")
	if err := os.Symlink(fHubJSON, linkEscapeHub); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fOtherPersona, linkEscapeData); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fNestedHidden, linkEscapeNested); err != nil {
		t.Fatal(err)
	}

	cat := map[string]Artifact{
		"ok_assistant":   {ID: "ok_assistant", Title: "summary.md", Path: fAssistant, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"ok_as_scratch":  {ID: "ok_as_scratch", Title: "brief.md", Path: fAssistantScratch, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"ok_p_scratch":   {ID: "ok_p_scratch", Title: "budget.csv", Path: fPersonaScratch, Kind: KindSheet, Extension: ".csv", IsLocal: true},
		"ok_prj_scratch": {ID: "ok_prj_scratch", Title: "chart.png", Path: fProjectScratch, Kind: KindImage, Extension: ".png", IsLocal: true},
		"bad_hub":        {ID: "bad_hub", Title: "hub.json", Path: fHubJSON, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_data":       {ID: "bad_data", Title: "private.md", Path: fOtherPersona, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_nested":     {ID: "bad_nested", Title: "secret.md", Path: fNestedHidden, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_cred":       {ID: "bad_cred", Title: "api_token.md", Path: fCredInScratch, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_link_hub":   {ID: "bad_link_hub", Title: "escape-hub.md", Path: linkEscapeHub, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_link_data":  {ID: "bad_link_data", Title: "escape-data.md", Path: linkEscapeData, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"bad_link_nest":  {ID: "bad_link_nest", Title: "escape-nested.md", Path: linkEscapeNested, Kind: KindDoc, Extension: ".md", IsLocal: true},
	}

	// Verify all allowed locations preview cleanly.
	if res, _ := ReadArtifactPreview(cat, "ok_assistant", linkHome); res.Kind != PreviewMarkdown || !strings.Contains(res.Markdown, "Assistant Summary") {
		t.Errorf("~/.persona/assistant/summary.md preview failed: %+v", res)
	}
	if res, _ := ReadArtifactPreview(cat, "ok_as_scratch", linkHome); res.Kind != PreviewMarkdown || !strings.Contains(res.Markdown, "Scratch Brief") {
		t.Errorf("~/.persona/assistant/.scratch/report/brief.md preview failed: %+v", res)
	}
	if res, _ := ReadArtifactPreview(cat, "ok_p_scratch", linkHome); res.Kind != PreviewTable || len(res.Rows) != 1 {
		t.Errorf("~/.persona/scratch/budget.csv preview failed: %+v", res)
	}
	if res, _ := ReadArtifactPreview(cat, "ok_prj_scratch", linkHome); res.Kind != PreviewImage {
		t.Errorf("project/.scratch/chart.png preview failed: %+v", res)
	}

	// Verify every blocked target & symlink escape is refused with PreviewBlocked.
	for _, id := range []string{"bad_hub", "bad_data", "bad_nested", "bad_cred", "bad_link_hub", "bad_link_data", "bad_link_nest"} {
		if res, _ := ReadArtifactPreview(cat, id, linkHome); res.Kind != PreviewBlocked {
			t.Errorf("blocked case %q got Kind=%q, want PreviewBlocked", id, res.Kind)
		}
	}
}

func TestPreviewBlocksSymlinkEscapeHiddenDirsCredentialsAndOversized(t *testing.T) {
	base := t.TempDir()
	docsDir := filepath.Join(base, "Documents")
	hiddenDir := filepath.Join(base, ".persona")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hiddenDir, 0o700); err != nil {
		t.Fatal(err)
	}

	hiddenNote := filepath.Join(hiddenDir, "note.md")
	hubCred := filepath.Join(hiddenDir, "hub.json")
	plainSecret := filepath.Join(docsDir, "my_secret_notes.md")
	pemFile := filepath.Join(docsDir, "cert.pem")
	if err := os.WriteFile(hiddenNote, []byte("private"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hubCred, []byte(`{"token":"redacted"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainSecret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pemFile, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}

	linkToHidden := filepath.Join(docsDir, "report.md")
	linkToCred := filepath.Join(docsDir, "summary.md")
	linkToHosts := filepath.Join(docsDir, "hosts-copy.md")
	if err := os.Symlink(hiddenNote, linkToHidden); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(hubCred, linkToCred); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", linkToHosts); err != nil {
		t.Fatal(err)
	}

	dirAsFile := filepath.Join(docsDir, "folder.md")
	if err := os.Mkdir(dirAsFile, 0o700); err != nil {
		t.Fatal(err)
	}

	hugeMD := filepath.Join(docsDir, "huge.md")
	if err := os.WriteFile(hugeMD, bytes.Repeat([]byte("a"), maxTextFileBytes+128), 0o600); err != nil {
		t.Fatal(err)
	}
	fakePNG := filepath.Join(docsDir, "fake.png")
	if err := os.WriteFile(fakePNG, []byte("this is not a png"), 0o600); err != nil {
		t.Fatal(err)
	}

	blockedPaths := []struct {
		name string
		path string
		ext  string
	}{
		{"symlink to hidden dir", linkToHidden, ".md"},
		{"symlink to hub.json", linkToCred, ".md"},
		{"symlink to /etc/hosts", linkToHosts, ".md"},
		{"direct hidden file", hiddenNote, ".md"},
		{"credential filename", plainSecret, ".md"},
		{"pem extension", pemFile, ".pem"},
		{"directory named .md", dirAsFile, ".md"},
	}

	for _, tc := range blockedPaths {
		id := "art_test"
		cat := map[string]Artifact{
			id: {
				ID:        id,
				Title:     filepath.Base(tc.path),
				Path:      tc.path,
				Kind:      KindDoc,
				Extension: tc.ext,
				IsLocal:   true,
			},
		}
		res, err := ReadArtifactPreview(cat, id, base)
		if err != nil {
			t.Fatalf("%s: unexpected error %v", tc.name, err)
		}
		if res.Kind != PreviewBlocked {
			t.Errorf("%s: got PreviewKind=%q (markdown=%q), want PreviewBlocked", tc.name, res.Kind, res.Markdown)
		}
	}

	hugeCat := map[string]Artifact{
		"art_huge": {ID: "art_huge", Title: "huge.md", Path: hugeMD, Kind: KindDoc, Extension: ".md", IsLocal: true},
	}
	hugeRes, err := ReadArtifactPreview(hugeCat, "art_huge", base)
	if err != nil || hugeRes.Kind != PreviewUnsupported || hugeRes.Markdown != "" {
		t.Fatalf("oversized md = (%+v, %v), want PreviewUnsupported with empty body", hugeRes, err)
	}

	fakeCat := map[string]Artifact{
		"art_fake": {ID: "art_fake", Title: "fake.png", Path: fakePNG, Kind: KindImage, Extension: ".png", IsLocal: true},
	}
	fakeRes, err := ReadArtifactPreview(fakeCat, "art_fake", base)
	if err != nil || fakeRes.Kind != PreviewUnsupported {
		t.Fatalf("fake png preview = (%+v, %v), want PreviewUnsupported", fakeRes, err)
	}
	if _, _, err := ReadArtifactImageBytes(fakeCat, "artifact:art_fake", base); !errors.Is(err, errInvalidImageData) {
		t.Fatalf("fake png ui.image err = %v, want errInvalidImageData", err)
	}
}

func TestPreviewAllowsValidLocalDeliverablesAndHandlesRemoteOrUnsupported(t *testing.T) {
	base := t.TempDir()
	docsDir := filepath.Join(base, "Documents")
	if err := os.MkdirAll(docsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	mdPath := filepath.Join(docsDir, "travel-plan.md")
	csvPath := filepath.Join(docsDir, "budget.csv")
	pngPath := filepath.Join(docsDir, "route-map.png")
	pdfPath := filepath.Join(docsDir, "tickets.pdf")
	htmlPath := filepath.Join(docsDir, "prototype.html")

	if err := os.WriteFile(mdPath, []byte("# Kyoto Plan\n\nDay 1: Arashiyama"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(csvPath, []byte("Item,Cost\nHotel,1200\nRail Pass,350\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pngBytes := makeSamplePNG(t)
	if err := os.WriteFile(pngPath, pngBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.7 sample"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(htmlPath, []byte("<html><body><script>alert(1)</script></body></html>"), 0o600); err != nil {
		t.Fatal(err)
	}

	cat := map[string]Artifact{
		"art_md":     {ID: "art_md", Title: "travel-plan.md", Path: mdPath, Kind: KindDoc, Extension: ".md", IsLocal: true},
		"art_csv":    {ID: "art_csv", Title: "budget.csv", Path: csvPath, Kind: KindSheet, Extension: ".csv", IsLocal: true},
		"art_png":    {ID: "art_png", Title: "route-map.png", Path: pngPath, Kind: KindImage, Extension: ".png", IsLocal: true},
		"art_pdf":    {ID: "art_pdf", Title: "tickets.pdf", Path: pdfPath, Kind: KindPDF, Extension: ".pdf", IsLocal: true},
		"art_html":   {ID: "art_html", Title: "prototype.html", Path: htmlPath, Kind: KindWeb, Extension: ".html", IsLocal: true},
		"art_remote": {ID: "art_remote", Title: "travel-plan.md", Path: mdPath, Kind: KindDoc, Extension: ".md", IsLocal: false, MachineID: "laptop-1", MachineName: "Work Laptop"},
	}

	mdRes, err := ReadArtifactPreview(cat, "art_md", base)
	if err != nil || mdRes.Kind != PreviewMarkdown || !strings.Contains(mdRes.Markdown, "Arashiyama") {
		t.Fatalf("md preview = (%+v, %v)", mdRes, err)
	}

	csvRes, err := ReadArtifactPreview(cat, "art_csv", base)
	if err != nil || csvRes.Kind != PreviewTable || len(csvRes.Columns) != 2 || len(csvRes.Rows) != 2 {
		t.Fatalf("csv preview = (%+v, %v)", csvRes, err)
	}

	pngRes, err := ReadArtifactPreview(cat, "art_png", base)
	if err != nil || pngRes.Kind != PreviewImage || pngRes.ImageRef != "artifact:art_png" {
		t.Fatalf("png preview = (%+v, %v)", pngRes, err)
	}
	gotImg, mime, err := ReadArtifactImageBytes(cat, "artifact:art_png", base)
	if err != nil || mime != "image/png" || !bytes.Equal(gotImg, pngBytes) {
		t.Fatalf("ReadArtifactImageBytes = (len=%d, mime=%q, err=%v)", len(gotImg), mime, err)
	}

	pdfRes, err := ReadArtifactPreview(cat, "art_pdf", base)
	if err != nil || pdfRes.Kind != PreviewUnsupported {
		t.Fatalf("pdf preview = (%+v, %v), want PreviewUnsupported", pdfRes, err)
	}

	htmlRes, err := ReadArtifactPreview(cat, "art_html", base)
	if err != nil || htmlRes.Kind != PreviewUnsupported || htmlRes.Markdown != "" {
		t.Fatalf("html preview = (%+v, %v), want PreviewUnsupported without inline HTML", htmlRes, err)
	}

	remRes, err := ReadArtifactPreview(cat, "art_remote", base)
	if err != nil || remRes.Kind != PreviewRemote || remRes.Markdown != "" {
		t.Fatalf("remote preview = (%+v, %v), want PreviewRemote", remRes, err)
	}
}
