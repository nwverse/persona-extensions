package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

func TestArtworkPrewarmBatchesTheRecentAndWishlistAndSurvivesRestart(t *testing.T) {
	f := newFakeSteam(t, 10*time.Second)
	dir := t.TempDir()
	now, _ := syntheticClock()
	cfg := fmt.Sprintf(`{"steam_id":%q,"country_code":"US"}`, fixtureID)
	assetIDs, release := make(chan []uint32, 4), make(chan struct{})
	defer syncClose(release)()
	f.handle(storeBrowsePath, func(w http.ResponseWriter, r *http.Request) {
		input := fixtureBrowseInput(t, r)
		var ids []uint32
		for _, app := range input.IDs {
			ids = append(ids, app.AppID)
		}
		prewarm := input.DataRequest["include_assets"] == true && input.DataRequest["include_best_purchase_option"] == false
		if prewarm {
			assetIDs <- ids
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		var games []map[string]any
		for _, id := range ids {
			game := map[string]any{"appid": id, "success": 1, "name": "Modern cover fixture"}
			if prewarm {
				game["assets"] = map[string]string{
					"asset_url_format": "steam/apps/" + appIDText(id) + "/${FILENAME}",
					"header":           "c0ffee123/header.jpg",
					"small_capsule":    "c0ffee123/capsule_231x87.jpg",
				}
			}
			games = append(games, game)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"response": map[string]any{"store_items": games}})
	})
	cover := syntheticJPEG(t, 24, 12, color.RGBA{R: 120, G: 80, B: 130, A: 255})
	cdn := newFakeCDN(t, time.Second, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-Original-Host") == avatarCDNHost || strings.Contains(r.URL.Path, "/c0ffee123/") {
			_, _ = w.Write(cover)
			return
		}
		http.NotFound(w, r)
	})
	client := steamImageClient(f, cdn)
	seed := &app{}
	startCacheHost(t, seed, client, f.key, dir, cfg, now)
	seed.snapshot(t.Context(), "english", false, true)
	seed.work.close()

	first := &app{}
	h := startCacheHost(t, first, client, f.key, dir, cfg, now)
	nav := wire.UIParams{Contribution: extensionID, Locale: "en", UIVersion: 12, Placement: wire.PlacementNavPage, Size: wire.SizeFull}
	view := viewAnswer(t, h, nav)
	if !slices.Contains(wire.ImageRefs(&view), appHeaderRef(firstApp)) {
		t.Fatal("first paint waited for artwork metadata")
	}
	if ids := receiveCache(t, assetIDs); !slices.Equal(ids, []uint32{firstApp, secondApp, thirdApp}) {
		t.Fatalf("expected one exact-ID artwork batch for both datasets, got %v", ids)
	}
	close(release)
	waitForCache(t, func() bool { return slices.Equal(invalidatedIDs(h), []string{extensionID}) })

	renderWithArt := viewAnswer(t, h, nav)
	var resolvedRef string
	for _, ref := range wire.ImageRefs(&renderWithArt) {
		if strings.HasPrefix(ref, appHeaderRef(firstApp)+":") {
			resolvedRef = ref
			break
		}
	}
	if resolvedRef == "" {
		t.Fatal("updated view did not ask the frontend to load a new cover reference")
	}

	indexPath := filepath.Join(dir, cacheDirName, artworkFile)
	waitForCache(t, func() bool {
		raw, _ := os.ReadFile(indexPath)
		var index []artworkRecord
		return json.Unmarshal(raw, &index) == nil && len(index) == 3
	})
	for _, ref := range []string{resolvedRef, avatarRef(fixtureAvatarHex)} {
		img, err := first.images.serve(t.Context(), ref)
		checked, validation := wire.CheckImage(img)
		if err != nil || validation != nil || !bytes.Equal(checked.Data, cover) {
			t.Fatalf("image %q did not resolve via the official CDN: %v / %v", ref, err, validation)
		}
	}
	first.work.close()
	if f.hit(storeBrowsePath) != 2 || len(assetIDs) != 0 {
		t.Fatalf("expected one wishlist read and one artwork batch, got %d StoreBrowse calls", f.hit(storeBrowsePath))
	}

	offline := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("persisted artwork or image unexpectedly needed the network")
		return nil, fmt.Errorf("offline")
	})}
	restarted := &app{}
	h = startCacheHost(t, restarted, offline, f.key, dir, cfg, now)
	view = viewAnswer(t, h, nav)
	if !slices.Contains(wire.ImageRefs(&view), resolvedRef) {
		t.Fatal("the cover reference changed across the restart")
	}
	for _, ref := range []string{resolvedRef, avatarRef(fixtureAvatarHex)} {
		img, err := restarted.images.serve(t.Context(), ref)
		checked, validation := wire.CheckImage(img)
		if err != nil || validation != nil || !bytes.Equal(checked.Data, cover) {
			t.Fatalf("disk image %q did not survive restart", ref)
		}
	}
	if stats := restarted.storageBreakdown(); stats.Cache[imageCacheDir].Items != 2 || stats.Cache[artworkCacheGroup].Items != 3 {
		t.Fatalf("image or artwork counts are incorrect: %+v", stats.Cache)
	}
}

func TestDiskImageCacheEvictsLeastRecentlyUsedAndKeepsSeparateByteCap(t *testing.T) {
	dir := t.TempDir()
	now, _ := syntheticClock()
	p := newImageProxy(nil, now)
	p.disk = newCacheDisk(dir, config{}.cacheLimit())
	image := cachedImage{data: syntheticPNG(t, 8, 8, color.RGBA{A: 255}), mime: "image/png", fetchedAt: now()}
	for i := range imageDiskItems {
		p.saveImage(fmt.Sprint(i), 0, image)
	}
	first := keyedCacheName(imageCacheDir, "0")
	second := keyedCacheName(imageCacheDir, "1")
	if got := p.readDiskImage(first, 0); !bytes.Equal(got.data, image.data) {
		t.Fatal("old image was absent when touching it")
	}
	p.disk = newCacheDisk(dir, config{}.cacheLimit())
	p.saveImage("new", 0, image)
	if part := p.disk.breakdown()[imageCacheDir]; part.Files != imageDiskItems ||
		p.disk.read(first, 0) == nil || p.disk.read(second, 0) != nil {
		t.Fatalf("disk LRU did not survive restart: %+v", part)
	}

	big := make([]byte, maxImageBytes+8)
	for i := range 65 {
		p.disk.write(keyedCacheName(imageCacheDir, fmt.Sprintf("large-%d", i)), 0, big)
	}
	if part := p.disk.breakdown()[imageCacheDir]; part.Bytes > imageDiskBytes || part.Files != 63 {
		t.Fatalf("image byte budget was not enforced: %+v", part)
	}
}

func TestDiskImageStaleWhileRevalidateAfterThirtyDays(t *testing.T) {
	dir := t.TempDir()
	now, advance := syntheticClock()
	begin := now()
	before := syntheticJPEG(t, 12, 8, color.RGBA{R: 60, A: 255})
	after := syntheticJPEG(t, 12, 8, color.RGBA{G: 70, A: 255})
	started, release := make(chan struct{}), make(chan struct{})
	defer syncClose(release)()
	cdn := newFakeCDN(t, 10*time.Second, func(w http.ResponseWriter, r *http.Request) {
		if now().Sub(begin) < imageCacheTTL {
			_, _ = w.Write(before)
			return
		}
		close(started)
		select {
		case <-release:
			_, _ = w.Write(after)
		case <-r.Context().Done():
		}
	})
	first := newImageProxy(cdn.client, now)
	first.disk = newCacheDisk(dir, config{}.cacheLimit())
	ref := avatarRef(fixtureAvatarHex)
	if _, err := first.serve(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	advance(imageCacheTTL - time.Hour)
	var work cacheWork
	events := make(chan string, 4)
	work.init(t.Context(), func(id string) error { events <- id; return nil })
	t.Cleanup(work.close)
	second := newImageProxy(cdn.client, now)
	second.disk, second.work = newCacheDisk(dir, config{}.cacheLimit()), &work
	assertImage := func(img *wire.UIImage, err error, data []byte) {
		t.Helper()
		got, check := wire.CheckImage(img)
		if err != nil || check != nil || !bytes.Equal(got.Data, data) {
			t.Fatalf("wrong cached bytes: %v, %v", err, check)
		}
	}
	img, err := second.serve(t.Context(), ref)
	assertImage(img, err, before)
	advance(time.Hour)
	img, err = second.serve(t.Context(), ref)
	assertImage(img, err, before)
	if img.MaxAge == nil || *img.MaxAge != 0 {
		t.Fatal("stale response must allow the frontend to request refreshed bytes")
	}
	receiveCache(t, started)
	close(release)
	receiveCache(t, events)
	receiveCache(t, events)
	img, err = second.serve(t.Context(), ref)
	assertImage(img, err, after)
}
