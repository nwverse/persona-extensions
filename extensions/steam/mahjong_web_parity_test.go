package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

type jsParityRequest struct {
	Shanten13 []jsShantenCase `json:"shanten13"`
	Analyze14 []jsAnalyzeCase `json:"analyze14"`
	Invalid   []jsInvalidCase `json:"invalid"`
}

type jsShantenCase struct {
	Name    string `json:"name"`
	Hand    string `json:"hand"`
	Visible string `json:"visible"`
}

type jsAnalyzeCase struct {
	Name    string `json:"name"`
	Hand    string `json:"hand"`
	Visible string `json:"visible"`
}

type jsInvalidCase struct {
	Name    string `json:"name"`
	Hand    string `json:"hand"`
	Visible string `json:"visible"`
}

type jsParityResponse struct {
	Shanten13 []jsShanten13Result `json:"shanten13"`
	Analyze14 []jsAnalyze14Result `json:"analyze14"`
	Invalid   []bool              `json:"invalid"`
}

type jsUkeire struct {
	Tile      int    `json:"tile"`
	Code      string `json:"code"`
	Remaining int    `json:"remaining"`
}

type jsShanten13Result struct {
	Hand        string     `json:"hand"`
	Shanten     int        `json:"shanten"`
	UkeireCount int        `json:"ukeire_count"`
	UkeireTiles []jsUkeire `json:"ukeire_tiles"`
}

type jsDiscardResult struct {
	Discard     int        `json:"discard"`
	DiscardCode string     `json:"discard_code"`
	Shanten     int        `json:"shanten"`
	UkeireCount int        `json:"ukeire_count"`
	UkeireTiles []jsUkeire `json:"ukeire_tiles"`
	Best        bool       `json:"best"`
}

type jsAnalyze14Result struct {
	Hand     string            `json:"hand"`
	Shanten  int               `json:"shanten"`
	Discards []jsDiscardResult `json:"discards"`
}

func TestMahjongWebSolverParityWithGo(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required to verify JS/Go Mahjong solver parity: %v", err)
	}

	solverPath, err := filepath.Abs(filepath.Join("web", "static", "mahjong-table", "solver.js"))
	if err != nil {
		t.Fatal(err)
	}

	shanten13Cases := []jsShantenCase{
		{Name: "ryanmen_tenpai_13", Hand: "12345m456p789s11z"},
		{Name: "kanchan_tenpai_13", Hand: "12346m456p789s11z"},
		{Name: "seven_pairs_tenpai_13", Hand: "1122m3344p5566s7z"},
		{Name: "quad_is_one_pair_13", Hand: "111122m3344p55s6z"},
		{Name: "kokushi_13_way_13", Hand: "19m19p19s1234567z"},
		{Name: "kokushi_single_wait_13", Hand: "119m19p19s123456z"},
		{Name: "fifth_copy_blocked_13", Hand: "1111m222p333s111z"},
		{Name: "four_copies_in_seq_13", Hand: "111123m456p789s1z"},
		{Name: "red_five_13_visible", Hand: "12340m456p789s11z", Visible: "33m666m"},
		{Name: "chinitsu_complex_13", Hand: "1112345678999m"},
	}

	analyze14Cases := []jsAnalyzeCase{
		{Name: "standard_win_14", Hand: "123m456p789s11122z"},
		{Name: "standard_win_visible_exhausted", Hand: "123m456p789s11122z", Visible: "22z"},
		{Name: "classic_iishanten_wwyd", Hand: "456m24p45s1122233z"},
		{Name: "seven_pairs_win_14", Hand: "1122m3344p5566s77z"},
		{Name: "seven_pairs_discard_to_tenpai", Hand: "1122m3344p5566s17z"},
		{Name: "kokushi_win_14", Hand: "119m19p19s1234567z"},
		{Name: "kokushi_discard_to_13_way", Hand: "129m19p19s1234567z"},
		{Name: "multiple_overlapping_sequences", Hand: "111122223333m11z"},
		{Name: "fifth_copy_14", Hand: "1111m222p333s1112z"},
		{Name: "visible_none", Hand: "12345m456p789s112z", Visible: ""},
		{Name: "visible_partial", Hand: "12345m456p789s112z", Visible: "33m666m"},
		{Name: "visible_exhausted", Hand: "12345m456p789s112z", Visible: "3336666m"},
		{Name: "red_fives_hand_and_visible", Hand: "12340m406p789s112z", Visible: "0s33m66m"},
		{Name: "red_fives_unsorted_input", Hand: " 721z 760s 540p 312m 21z\t", Visible: "0m 5p 1z"},
		{Name: "complex_pinfu_shape", Hand: "11235789m346p189s"},
		{Name: "ryanpeikou_shape", Hand: "455667m2246p3344s"},
		{Name: "chinitsu_14", Hand: "11223345678899m", Visible: "4m7m"},
		{Name: "honor_heavy_3_shanten", Hand: "19m28p37s12345677z"},
		{Name: "chiitoi_vs_standard", Hand: "223344m5566p78s11z"},
		{Name: "heavy_dead_wall_deductions", Hand: "23456m345p45678s2z", Visible: "111444777m22p336699s"},
	}

	// Add 12 deterministic Go-generated drills to cover >= 32 14-tile hands + 10 13-tile hands = 42 total vectors.
	for _, seed := range []int64{1, 4, 7, 42, 99, 256, 777, 1024, 1609, 1651, 2026, 9999} {
		drill, err := GenerateMahjongDrill(rand.New(rand.NewSource(seed)))
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		analyze14Cases = append(analyze14Cases, jsAnalyzeCase{
			Name: "go_drill_" + drill.Hand,
			Hand: drill.Hand,
		})
	}

	invalidCases := []jsInvalidCase{
		{Name: "empty", Hand: ""},
		{Name: "12_tiles", Hand: "123m456p789s112z"},
		{Name: "15_tiles", Hand: "123m456p789s112233z"},
		{Name: "bad_suit", Hand: "123m456p789x1122z"},
		{Name: "honor_8z", Hand: "123m456p789s11228z"},
		{Name: "honor_0z", Hand: "123m456p789s11220z"},
		{Name: "missing_suit", Hand: "123m456p789s1122"},
		{Name: "five_fives_with_reds", Hand: "00055m456p789s11z"},
		{Name: "visible_exceeds_four", Hand: "12345m456p789s112z", Visible: "3333m"},
		{Name: "visible_red_exceeds_four", Hand: "12345m456p789s112z", Visible: "0000m"},
	}

	reqBytes, err := json.Marshal(jsParityRequest{
		Shanten13: shanten13Cases,
		Analyze14: analyze14Cases,
		Invalid:   invalidCases,
	})
	if err != nil {
		t.Fatal(err)
	}

	driver := `
const fs = require('fs');
const solver = require(process.argv[1]);
const input = JSON.parse(fs.readFileSync(0, 'utf8'));
const out = { shanten13: [], analyze14: [], invalid: [] };
for (const c of input.shanten13) {
  out.shanten13.push(solver.analyzeHandFlexible(c.hand, c.visible || ''));
}
for (const c of input.analyze14) {
  out.analyze14.push(solver.analyzeHand(c.hand, c.visible || ''));
}
for (const c of input.invalid) {
  let rejected = false;
  try {
    solver.analyzeHand(c.hand, c.visible || '');
  } catch (_) {
    rejected = true;
  }
  out.invalid.push(rejected);
}
process.stdout.write(JSON.stringify(out));
`
	cmd := exec.Command(nodeBin, "-e", driver, solverPath)
	cmd.Stdin = bytes.NewReader(reqBytes)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node parity runner failed: %v\nstderr: %s", err, stderr.String())
	}

	var resp jsParityResponse
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("decode JS parity response: %v\nraw: %s", err, stdout.String())
	}

	// Verify 13-tile hands against Go MahjongShanten + Go trial draws.
	for i, tc := range shanten13Cases {
		hand, err := ParseMahjongHand(tc.Hand)
		if err != nil {
			t.Fatalf("%s: Go parse: %v", tc.Name, err)
		}
		vis, _, err := parseMahjongTiles(tc.Visible)
		if err != nil {
			t.Fatalf("%s: Go visible parse: %v", tc.Name, err)
		}
		goShanten := MahjongShanten(hand)
		wantTiles := []jsUkeire{}
		wantCount := 0
		solver := make(mahjongSolver)
		for tile := 0; tile < mahjongTileTypes; tile++ {
			copies := mahjongCopies - int(hand[tile]) - int(vis[tile])
			if copies <= 0 {
				continue
			}
			hand[tile]++
			if solver.shanten(hand) < goShanten {
				wantTiles = append(wantTiles, jsUkeire{
					Tile:      tile,
					Code:      MahjongTile(tile).String(),
					Remaining: copies,
				})
				wantCount += copies
			}
			hand[tile]--
		}
		got := resp.Shanten13[i]
		if got.Hand != hand.MPSZ() || got.Shanten != goShanten || got.UkeireCount != wantCount || !reflect.DeepEqual(got.UkeireTiles, wantTiles) {
			t.Errorf("13-tile parity mismatch (%s):\n  JS = %+v\n  Go = hand=%q shanten=%d count=%d tiles=%+v",
				tc.Name, got, hand.MPSZ(), goShanten, wantCount, wantTiles)
		}
	}

	// Verify 14-tile hands against Go AnalyzeMahjongHand.
	for i, tc := range analyze14Cases {
		goRes, err := AnalyzeMahjongHand(tc.Hand, tc.Visible)
		if err != nil {
			t.Fatalf("%s: Go AnalyzeMahjongHand: %v", tc.Name, err)
		}
		wantDiscards := make([]jsDiscardResult, len(goRes.Discards))
		for j, d := range goRes.Discards {
			tiles := make([]jsUkeire, len(d.UkeireTiles))
			for k, u := range d.UkeireTiles {
				tiles[k] = jsUkeire{Tile: int(u.Tile), Code: u.Tile.String(), Remaining: u.Remaining}
			}
			wantDiscards[j] = jsDiscardResult{
				Discard:     int(d.Discard),
				DiscardCode: d.Discard.String(),
				Shanten:     d.Shanten,
				UkeireCount: d.UkeireCount,
				UkeireTiles: tiles,
				Best:        d.Best,
			}
		}
		want := jsAnalyze14Result{
			Hand:     goRes.Hand,
			Shanten:  goRes.Shanten,
			Discards: wantDiscards,
		}
		got := resp.Analyze14[i]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("14-tile parity mismatch (%s):\n  JS = %+v\n  Go = %+v", tc.Name, got, want)
		}
	}

	// Verify invalid hands are rejected identically by both Go and JS.
	for i, tc := range invalidCases {
		if _, err := AnalyzeMahjongHand(tc.Hand, tc.Visible); err == nil {
			t.Errorf("invalid case %s unexpectedly accepted by Go", tc.Name)
		}
		if !resp.Invalid[i] {
			t.Errorf("invalid case %s unexpectedly accepted by JS", tc.Name)
		}
	}
}

func TestMahjongWebBundleIntegrityAndSafety(t *testing.T) {
	bundleDir := filepath.Join("web", "static", "mahjong-table")
	manifestRaw, err := os.ReadFile(filepath.Join(bundleDir, "web-manifest.json"))
	if err != nil {
		t.Fatalf("read web-manifest.json: %v", err)
	}

	var webManifest struct {
		SchemaVersion int      `json:"schema_version"`
		ID            string   `json:"id"`
		Tier          string   `json:"tier"`
		Entry         string   `json:"entry"`
		Clients       []string `json:"clients"`
		FallbackUI    string   `json:"fallback_ui"`
		Files         []struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
			Bytes  int    `json:"bytes"`
		} `json:"files"`
	}
	if err := json.Unmarshal(manifestRaw, &webManifest); err != nil {
		t.Fatalf("parse web-manifest.json: %v", err)
	}
	if webManifest.SchemaVersion != 1 || webManifest.ID != "mahjong-table" || webManifest.Tier != "static" ||
		webManifest.Entry != "index.html" || !slices.Equal(webManifest.Clients, []string{"web"}) || webManifest.FallbackUI != "steam" {
		t.Fatalf("unexpected web-manifest metadata: %+v", webManifest)
	}

	var actualPaths []string
	err = filepath.WalkDir(bundleDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			t.Fatalf("symlink not allowed in web bundle: %s", path)
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(bundleDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "web-manifest.json" {
			return nil
		}
		actualPaths = append(actualPaths, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(actualPaths)

	if len(webManifest.Files) != len(actualPaths) {
		t.Fatalf("manifest lists %d files, disk has %d (%v)", len(webManifest.Files), len(actualPaths), actualPaths)
	}

	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:https?|wss?|ftp)://`),
		regexp.MustCompile(`\beval\s*\(`),
		regexp.MustCompile(`\bnew\s+Function\b`),
		regexp.MustCompile(`\bWebAssembly\b`),
		regexp.MustCompile(`(?i)<\s*form\b`),
		regexp.MustCompile(`(?i)<\s*input\b[^>]*\btype\s*=\s*['"]?password\b`),
		regexp.MustCompile(`\bdrawImage\s*\(`),
		regexp.MustCompile(`\b(?:getBoundingClientRect|offsetWidth|offsetHeight|clientWidth|clientHeight)\b`),
		regexp.MustCompile(`\b(?:innerHTML|outerHTML|insertAdjacentHTML|document\.write)\b`),
		regexp.MustCompile(`\bfetch\s*\(`),
	}

	for i, entry := range webManifest.Files {
		if entry.Path != actualPaths[i] {
			t.Fatalf("file order/path mismatch at %d: manifest=%q actual=%q", i, entry.Path, actualPaths[i])
		}
		data, err := os.ReadFile(filepath.Join(bundleDir, filepath.FromSlash(entry.Path)))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != entry.SHA256 || len(data) != entry.Bytes {
			t.Fatalf("digest/bytes mismatch for %s", entry.Path)
		}
		text := string(data)
		for _, re := range forbidden {
			if re.MatchString(text) {
				t.Errorf("forbidden pattern %q found in %s", re.String(), entry.Path)
			}
		}
	}

	// Verify all 38 embedded data:image/png sprites in tiles.js match mahjong_assets/*.png byte-for-byte.
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Fatalf("node is required to verify embedded tile sprites: %v", err)
	}
	tilesPath, err := filepath.Abs(filepath.Join(bundleDir, "tiles.js"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(nodeBin, "-e", "process.stdout.write(JSON.stringify(require(process.argv[1])))", tilesPath).Output()
	if err != nil {
		t.Fatalf("load tiles.js via node: %v", err)
	}
	var sprites map[string]string
	if err := json.Unmarshal(out, &sprites); err != nil {
		t.Fatalf("decode tiles.js output: %v", err)
	}
	if len(sprites) != len(mahjongAssetNames) {
		t.Fatalf("tiles.js exports %d sprites, want %d", len(sprites), len(mahjongAssetNames))
	}
	const prefix = "data:image/png;base64,"
	for _, name := range mahjongAssetNames {
		uri, ok := sprites[name]
		if !ok || !strings.HasPrefix(uri, prefix) {
			t.Fatalf("missing or invalid data URI for sprite %q", name)
		}
		gotBytes, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(uri, prefix))
		if err != nil {
			t.Fatalf("decode base64 for %q: %v", name, err)
		}
		wantBytes, err := mahjongAssetsFS.ReadFile("mahjong_assets/" + name + ".png")
		if err != nil {
			t.Fatalf("read embedded mahjong asset %q: %v", name, err)
		}
		if !bytes.Equal(gotBytes, wantBytes) {
			t.Errorf("sprite %q in tiles.js differs from mahjong_assets/%s.png", name, name)
		}
	}
}
