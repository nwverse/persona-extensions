package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	assetCDNHost  = "shared.fastly.steamstatic.com"
	avatarCDNHost = "avatars.steamstatic.com"
	assetCDNBase  = "https://" + assetCDNHost
	avatarCDNBase = "https://" + avatarCDNHost

	imageConcurrency     = 6
	imageReadTimeout     = 6 * time.Second
	maxImageBytes        = 1 << 20 // 1 MiB, well below wire.ImageBytesMost (4 MiB)
	imageCacheMaxItems   = 256
	imageCacheMaxBytes   = 16 << 20 // 16 MiB in-memory cache ceiling
	imageCacheTTL        = 24 * time.Hour
	imageMaxAge          = wire.ImageMaxAgeMost // 86400s for Hub persistence
	artworkRegistryCap   = 2048
	coverFallbackTimeout = 1500 * time.Millisecond
	coverMissTTL         = 30 * time.Second
	avatarHashHexLength  = 40

	refAppHeader  = "app-header"
	refAppCapsule = "app-capsule"
	refAvatar     = "avatar"
)

// appArtwork holds verified relative Steam CDN paths extracted from StoreBrowse assets.
type appArtwork struct {
	HeaderPath  string `json:"header_path,omitempty"`
	CapsulePath string `json:"capsule_path,omitempty"`
}

func (a appArtwork) path(capsule bool) string {
	if capsule {
		return a.CapsulePath
	}
	return a.HeaderPath
}

func appHeaderRef(appID uint32) string {
	return refAppHeader + ":" + appIDText(appID)
}

func appCapsuleRef(appID uint32) string {
	return refAppCapsule + ":" + appIDText(appID)
}

func avatarRef(hash string) string {
	if !validAvatarHash(hash) {
		return ""
	}
	return refAvatar + ":" + strings.ToLower(hash)
}

func validAvatarHash(s string) bool {
	if len(s) != avatarHashHexLength {
		return false
	}
	nonZero := false
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			if c != '0' {
				nonZero = true
			}
		case c >= 'a' && c <= 'f':
			nonZero = true
		case c >= 'A' && c <= 'F':
			nonZero = true
		default:
			return false
		}
	}
	return nonZero
}

// parseAvatarURL extracts a validated 40-hex SHA-1 avatar hash from official Steam avatar URLs.
func parseAvatarURL(raws ...string) string {
	for _, raw := range raws {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.User != nil || !isOfficialAvatarHost(strings.ToLower(u.Hostname())) {
			continue
		}
		base := path.Base(u.Path)
		lower := strings.ToLower(base)
		var candidate string
		switch {
		case strings.HasSuffix(lower, "_full.jpg"):
			candidate = lower[:len(lower)-len("_full.jpg")]
		case strings.HasSuffix(lower, "_medium.jpg"):
			candidate = lower[:len(lower)-len("_medium.jpg")]
		case strings.HasSuffix(lower, ".jpg"):
			candidate = lower[:len(lower)-len(".jpg")]
		default:
			continue
		}
		if validAvatarHash(candidate) {
			return candidate
		}
	}
	return ""
}

func isOfficialAvatarHost(host string) bool {
	switch host {
	case avatarCDNHost,
		"avatars.fastly.steamstatic.com",
		"avatars.akamai.steamstatic.com",
		"avatars.cloudflare.steamstatic.com",
		"steamcdn-a.akamaihd.net",
		"cdn.akamai.steamstatic.com",
		"cdn.cloudflare.steamstatic.com":
		return true
	default:
		return false
	}
}

// resolveStoreArtwork extracts verified Steam CDN asset paths from StoreBrowse storeAssets.
func resolveStoreArtwork(assets *storeAssets) *appArtwork {
	if assets == nil || assets.URLFormat == "" {
		return nil
	}
	header := buildStoreAssetPath(assets.URLFormat, assets.Header)
	if header == "" {
		header = buildStoreAssetPath(assets.URLFormat, assets.MainCapsule)
	}
	capsule := buildStoreAssetPath(assets.URLFormat, assets.SmallCapsule)
	if capsule == "" {
		capsule = buildStoreAssetPath(assets.URLFormat, assets.MainCapsule)
	}
	if capsule == "" {
		capsule = header
	}
	if header == "" && capsule == "" {
		return nil
	}
	return &appArtwork{HeaderPath: header, CapsulePath: capsule}
}

func buildStoreAssetPath(format, filename string) string {
	format = strings.TrimSpace(format)
	filename = strings.TrimSpace(filename)
	if format == "" || filename == "" || !strings.Contains(format, "${FILENAME}") {
		return ""
	}
	// Strip cache-busting query suffixes if present on the filename.
	if base, _, hasQuery := strings.Cut(filename, "?"); hasQuery {
		filename = base
	}
	combined := strings.ReplaceAll(format, "${FILENAME}", filename)
	if base, _, hasQuery := strings.Cut(combined, "?"); hasQuery {
		combined = base
	}
	combined = strings.TrimPrefix(combined, "/")
	if !strings.HasPrefix(combined, "store_item_assets/") {
		combined = "store_item_assets/" + combined
	}
	if !validStoreAssetPath(combined) {
		return ""
	}
	return combined
}

func validStoreAssetPath(p string) bool {
	if len(p) == 0 || len(p) > 256 {
		return false
	}
	if !strings.HasPrefix(p, "store_item_assets/steam/apps/") {
		return false
	}
	if strings.Contains(p, "..") || strings.Contains(p, "://") || strings.ContainsAny(p, "\\?#%@\r\n\t ") {
		return false
	}
	lower := strings.ToLower(p)
	if !strings.HasSuffix(lower, ".jpg") && !strings.HasSuffix(lower, ".jpeg") &&
		!strings.HasSuffix(lower, ".png") && !strings.HasSuffix(lower, ".webp") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		for i := range len(seg) {
			c := seg[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
				return false
			}
		}
	}
	return true
}

func standardHeaderPath(appID uint32) string {
	return "store_item_assets/steam/apps/" + appIDText(appID) + "/header.jpg"
}

func standardCapsulePath(appID uint32) string {
	return "store_item_assets/steam/apps/" + appIDText(appID) + "/capsule_231x87.jpg"
}

// imageProxy fetches, validates, and caches Steam static artwork and player avatars
// for Persona UI v6 ui.image requests without sharing API or Store concurrency slots.
type imageProxy struct {
	http  *http.Client
	slots chan struct{}
	now   func() time.Time

	mu              sync.Mutex
	artwork         map[uint32]cachedArtwork
	artOrder        []uint32
	artworkInFlight map[uint32]*artworkFlight
	cache           map[string]cachedImage
	order           []string // oldest first for LRU eviction
	bytes           int
	inFlight        map[string]*imageFlight
}

type cachedArtwork struct {
	art     appArtwork
	retryAt time.Time // set for negative metadata lookups
}

type artworkFlight struct {
	done chan struct{}
	art  appArtwork
}

type cachedImage struct {
	data      []byte
	mime      string
	fetchedAt time.Time
	miss      error
}

type imageFlight struct {
	done chan struct{}
	img  *wire.UIImage
	err  error
}

func newImageProxy(baseClient *http.Client, now func() time.Time) *imageProxy {
	if now == nil {
		now = time.Now
	}
	var transport http.RoundTripper
	if baseClient != nil && baseClient.Transport != nil {
		transport = baseClient.Transport
		if st, ok := transport.(*steamTransport); ok {
			// Bypass the API/Store concurrency slots so artwork fetches never block data reads.
			transport = st.base
		}
	}
	if transport == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.TLSHandshakeTimeout = 5 * time.Second
		t.ResponseHeaderTimeout = imageReadTimeout
		t.IdleConnTimeout = 45 * time.Second
		transport = t
	}
	timeout := imageReadTimeout
	if baseClient != nil && baseClient.Timeout > 0 && baseClient.Timeout < timeout {
		timeout = baseClient.Timeout
	}
	return &imageProxy{
		http: &http.Client{
			Transport: transport,
			Timeout:   timeout,
			// Never follow redirects to arbitrary hosts.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		slots:           make(chan struct{}, imageConcurrency),
		now:             now,
		artwork:         make(map[uint32]cachedArtwork),
		artworkInFlight: make(map[uint32]*artworkFlight),
		cache:           make(map[string]cachedImage),
		inFlight:        make(map[string]*imageFlight),
	}
}

func (p *imageProxy) recordArtwork(items map[uint32]appArtwork) {
	if p == nil || len(items) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for appID, art := range items {
		if appID == 0 || (art.HeaderPath == "" && art.CapsulePath == "") {
			continue
		}
		if art.HeaderPath != "" && !validStoreAssetPath(art.HeaderPath) {
			art.HeaderPath = ""
		}
		if art.CapsulePath != "" && !validStoreAssetPath(art.CapsulePath) {
			art.CapsulePath = ""
		}
		if art.HeaderPath == "" && art.CapsulePath == "" {
			continue
		}
		p.putArtworkLocked(appID, cachedArtwork{art: art})
	}
}

func (p *imageProxy) putArtworkLocked(appID uint32, entry cachedArtwork) {
	prior, exists := p.artwork[appID]
	if !exists {
		if len(p.artOrder) >= artworkRegistryCap {
			evict := p.artOrder[0]
			p.artOrder = p.artOrder[1:]
			delete(p.artwork, evict)
		}
		p.artOrder = append(p.artOrder, appID)
	}
	if entry.art != (appArtwork{}) && entry.art != prior.art {
		for _, ref := range []string{appHeaderRef(appID), appCapsuleRef(appID)} {
			if p.cache[ref].miss != nil {
				p.removeLocked(ref)
			}
		}
	}
	p.artwork[appID] = entry
}

func (p *imageProxy) fallbackArtwork(ctx context.Context, appID uint32) appArtwork {
	p.mu.Lock()
	if cached, ok := p.artwork[appID]; ok && (cached.retryAt.IsZero() || p.now().Before(cached.retryAt)) {
		p.mu.Unlock()
		return cached.art
	}
	if flight, running := p.artworkInFlight[appID]; running {
		p.mu.Unlock()
		select {
		case <-flight.done:
			return flight.art
		case <-ctx.Done():
			return appArtwork{}
		}
	}
	flight := &artworkFlight{done: make(chan struct{})}
	p.artworkInFlight[appID] = flight
	p.mu.Unlock()

	art := p.fetchStoreArtwork(ctx, appID)

	p.mu.Lock()
	defer p.mu.Unlock()
	if recorded := p.artwork[appID].art; recorded != (appArtwork{}) {
		art = recorded // A Store read registered newer metadata during the lookup.
	} else if ctx.Err() != context.Canceled {
		entry := cachedArtwork{art: art}
		if art == (appArtwork{}) {
			entry.retryAt = p.now().Add(coverMissTTL)
		}
		p.putArtworkLocked(appID, entry)
	}
	flight.art = art
	delete(p.artworkInFlight, appID)
	close(flight.done)
	return art
}

func (p *imageProxy) fetchStoreArtwork(ctx context.Context, appID uint32) appArtwork {
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return appArtwork{}
	}
	client := steamClient{http: p.http}
	items, _ := client.browseStoreBatch(ctx, []uint32{appID}, defaultCountry, "english", storeDataRequest{Assets: true})
	item := items[appID]
	if item.Success != 1 {
		return appArtwork{}
	}
	art := resolveStoreArtwork(item.Assets)
	if art == nil {
		return appArtwork{}
	}
	prefix := "store_item_assets/steam/apps/" + appIDText(appID) + "/"
	if !strings.HasPrefix(art.HeaderPath, prefix) {
		art.HeaderPath = ""
	}
	if !strings.HasPrefix(art.CapsulePath, prefix) {
		art.CapsulePath = ""
	}
	return *art
}

type imageCandidates struct {
	urls         []string
	appID        uint32
	capsule      bool
	hasStorePath bool
}

func (p *imageProxy) resolveCandidates(ref string) (imageCandidates, bool) {
	if len(ref) == 0 || len(ref) > 128 {
		return imageCandidates{}, false
	}
	kind, value, _ := strings.Cut(ref, ":")
	switch kind {
	case refAppHeader, refAppCapsule:
		appID, ok := parseStrictAppID(value)
		if !ok {
			return imageCandidates{}, false
		}
		capsule := kind == refAppCapsule
		p.mu.Lock()
		storePath := p.artwork[appID].art.path(capsule)
		p.mu.Unlock()
		candidates := imageCandidates{appID: appID, capsule: capsule, hasStorePath: storePath != ""}
		if storePath != "" {
			candidates.urls = append(candidates.urls, assetCDNBase+"/"+storePath)
		}
		if path := standardCapsulePath(appID); capsule && path != storePath {
			candidates.urls = append(candidates.urls, assetCDNBase+"/"+path)
		}
		if path := standardHeaderPath(appID); path != storePath {
			candidates.urls = append(candidates.urls, assetCDNBase+"/"+path)
		}
		return candidates, true

	case refAvatar:
		if !validAvatarHash(value) || value != strings.ToLower(value) {
			return imageCandidates{}, false
		}
		return imageCandidates{urls: []string{
			avatarCDNBase + "/" + value + "_full.jpg",
			avatarCDNBase + "/" + value + "_medium.jpg",
		}}, true

	default:
		return imageCandidates{}, false
	}
}

func parseStrictAppID(raw string) (uint32, bool) {
	if len(raw) == 0 || len(raw) > 10 || raw[0] == '0' {
		return 0, false
	}
	for i := range len(raw) {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(raw, 10, 32)
	if err != nil || n == 0 {
		return 0, false
	}
	return uint32(n), true
}

func (p *imageProxy) serve(ctx context.Context, ref string) (*wire.UIImage, error) {
	candidates, ok := p.resolveCandidates(ref)
	if !ok {
		return nil, invalid("Invalid Steam image reference.")
	}
	p.mu.Lock()
	if img, err, ok := p.getCachedLocked(ref); ok {
		p.mu.Unlock()
		return img, err
	}
	if flight, running := p.inFlight[ref]; running {
		p.mu.Unlock()
		select {
		case <-flight.done:
			return flight.img, flight.err
		case <-ctx.Done():
			return nil, &ext.Error{Code: string(sanitizeError(ctx.Err())), Message: "Steam artwork request was canceled."}
		}
	}
	flight := &imageFlight{done: make(chan struct{})}
	p.inFlight[ref] = flight
	p.mu.Unlock()

	fetchCtx, cancel := context.WithTimeout(ctx, imageReadTimeout)
	defer cancel()

	img, err := p.fetchCandidates(fetchCtx, ref, candidates)

	p.mu.Lock()
	flight.img, flight.err = img, err
	delete(p.inFlight, ref)
	close(flight.done)
	p.mu.Unlock()

	return img, err
}

func (p *imageProxy) getCachedLocked(ref string) (*wire.UIImage, error, bool) {
	entry, ok := p.cache[ref]
	if !ok {
		return nil, nil, false
	}
	ttl := imageCacheTTL
	if entry.miss != nil {
		ttl = coverMissTTL
	}
	age := p.now().Sub(entry.fetchedAt)
	if age < 0 || age >= ttl {
		p.removeLocked(ref)
		return nil, nil, false
	}
	p.touchLocked(ref)
	if entry.miss != nil {
		return nil, entry.miss, true
	}
	remaining := int((imageCacheTTL - age).Seconds())
	if remaining < 1 {
		remaining = 1
	}
	if remaining > imageMaxAge {
		remaining = imageMaxAge
	}
	return ext.Image(entry.mime, entry.data, remaining), nil, true
}

func (p *imageProxy) putCached(ref string, entry cachedImage) {
	if len(entry.data) > maxImageBytes || (len(entry.data) == 0 && entry.miss == nil) {
		return
	}
	entry.data = slices.Clone(entry.data)
	entry.fetchedAt = p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, exists := p.cache[ref]; exists {
		p.removeLocked(ref)
	}
	for len(p.order) > 0 && (len(p.cache) >= imageCacheMaxItems || p.bytes+len(entry.data) > imageCacheMaxBytes) {
		p.removeLocked(p.order[0])
	}
	p.cache[ref] = entry
	p.order = append(p.order, ref)
	p.bytes += len(entry.data)
}

func (p *imageProxy) removeLocked(ref string) {
	if entry, ok := p.cache[ref]; ok {
		p.bytes -= len(entry.data)
		delete(p.cache, ref)
	}
	for i, k := range p.order {
		if k == ref {
			p.order = append(p.order[:i], p.order[i+1:]...)
			break
		}
	}
}

func (p *imageProxy) touchLocked(ref string) {
	for i, k := range p.order {
		if k == ref {
			if i == len(p.order)-1 {
				return
			}
			p.order = append(p.order[:i], p.order[i+1:]...)
			p.order = append(p.order, ref)
			return
		}
	}
}

func (p *imageProxy) fetchCandidates(ctx context.Context, ref string, candidates imageCandidates) (*wire.UIImage, error) {
	var lastErr error
	var saw404 bool
	for _, target := range candidates.urls {
		data, mime, status, err := p.fetchOne(ctx, target)
		if err == nil {
			p.putCached(ref, cachedImage{data: data, mime: mime})
			return ext.Image(mime, data, imageMaxAge), nil
		}
		lastErr = err
		switch status {
		case http.StatusNotFound:
			saw404 = true
		case http.StatusGone:
		default:
			return nil, err
		}
	}
	if candidates.appID == 0 || ctx.Err() != nil {
		return nil, lastErr
	}
	if saw404 && !candidates.hasStorePath {
		if data, mime := p.fetchFallbackCover(ctx, candidates); data != nil {
			p.putCached(ref, cachedImage{data: data, mime: mime})
			return ext.Image(mime, data, imageMaxAge), nil
		}
	}
	if ctx.Err() == nil {
		p.putCached(ref, cachedImage{miss: lastErr})
	}
	return nil, lastErr
}

func (p *imageProxy) fetchFallbackCover(ctx context.Context, candidates imageCandidates) ([]byte, string) {
	ctx, cancel := context.WithTimeout(ctx, coverFallbackTimeout)
	defer cancel()
	art := p.fallbackArtwork(ctx, candidates.appID)
	path := art.path(candidates.capsule)
	target := assetCDNBase + "/" + path
	if path == "" || slices.Contains(candidates.urls, target) {
		return nil, ""
	}
	data, mime, _, err := p.fetchOne(ctx, target)
	if err != nil {
		return nil, ""
	}
	return data, mime
}

func (p *imageProxy) fetchOne(ctx context.Context, target string) ([]byte, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil ||
		(req.URL.Host != assetCDNHost && req.URL.Host != avatarCDNHost) {
		return nil, "", 0, invalid("Invalid Steam image target.")
	}
	req.Header.Set("Accept", "image/webp,image/jpeg,image/png,image/gif")

	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	case <-ctx.Done():
		return nil, "", 0, &ext.Error{Code: string(sanitizeError(ctx.Err())), Message: "Steam artwork request timed out."}
	}

	resp, err := p.http.Do(req)
	if err != nil {
		issue := sanitizeError(err)
		if issue == problemTimeout {
			p.http.CloseIdleConnections()
		}
		return nil, "", 0, &ext.Error{Code: string(issue), Message: "Steam artwork is temporarily unavailable."}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		code := "unavailable"
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
			code = "not_found"
		}
		return nil, "", resp.StatusCode, &ext.Error{Code: code, Message: "Steam artwork is unavailable."}
	}
	if resp.ContentLength > maxImageBytes {
		return nil, "", resp.StatusCode, &ext.Error{Code: "too_large", Message: "Steam artwork exceeds size limit."}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxImageBytes+1))
	if err != nil {
		return nil, "", resp.StatusCode, &ext.Error{Code: string(sanitizeError(err)), Message: "Steam artwork could not be read."}
	}
	if len(data) == 0 || len(data) > maxImageBytes {
		return nil, "", resp.StatusCode, &ext.Error{Code: "too_large", Message: "Steam artwork exceeds size limit."}
	}
	checked, err := wire.CheckImage(ext.Image("", data, imageMaxAge))
	if err != nil {
		return nil, "", resp.StatusCode, &ext.Error{Code: "invalid_image", Message: "Steam returned an unsupported image."}
	}
	return checked.Data, checked.Mime, resp.StatusCode, nil
}

func (a *app) image(ctx context.Context, r *ext.ImageRequest) (*wire.UIImage, error) {
	if a.images == nil {
		return nil, &ext.Error{Code: "unavailable", Message: "Steam artwork is unavailable."}
	}
	return a.images.serve(ctx, r.Ref)
}

func playerAvatar(p *player, fallbackName string) *wire.Avatar {
	initials := avatarInitials(fallbackName)
	var ref string
	if p != nil {
		ref = avatarRef(p.AvatarHash)
	}
	if ref == "" && initials == "" {
		initials = "S"
	}
	return &wire.Avatar{Ref: ref, Text: initials}
}

// avatarInitials produces 1 to 2 runes suitable for wire.Avatar.Text (maxLength 2).
func avatarInitials(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "S"
	}
	words := strings.Fields(name)
	if len(words) >= 2 {
		r1, ok1 := firstVisibleRune(words[0])
		r2, ok2 := firstVisibleRune(words[1])
		if ok1 && ok2 && r1 <= unicode.MaxASCII && r2 <= unicode.MaxASCII {
			return string([]rune{unicode.ToUpper(r1), unicode.ToUpper(r2)})
		}
	}
	if r, ok := firstVisibleRune(name); ok {
		return string(unicode.ToUpper(r))
	}
	return "S"
}

func firstVisibleRune(s string) (rune, bool) {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r, true
		}
	}
	for _, r := range s {
		if !unicode.IsSpace(r) && !unicode.IsControl(r) {
			return r, true
		}
	}
	return 0, false
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			if maxRunes > 1 {
				// Step back one rune to make room for an ellipsis when possible.
				prev := 0
				k := 0
				for j := range s {
					if k == maxRunes-1 {
						prev = j
						break
					}
					k++
				}
				return strings.TrimSpace(s[:prev]) + "…"
			}
			return s[:i]
		}
		n++
	}
	return s
}
