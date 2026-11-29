package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	cacheDirName   = "steam-cache-v1"
	cacheMaxSize   = 16 << 20
	keyedFileLimit = 2 << 20
	artworkFile    = "artwork_index.json"
	artworkMaxSize = 2 << 20
	imageCacheDir  = "images"
	imageDiskItems = 512
	imageDiskBytes = 64 << 20
	gameCacheSize  = 16
	storeCacheSize = 64
)

type cacheKind struct {
	group  string
	files  int
	size   int64
	budget int64
}

const (
	accountCacheGroup  = "account_library"
	wishlistCacheGroup = "wishlist_prices"
	gameCacheGroup     = "achievements_news"
	publicCacheGroup   = "public_store"
	friendsCacheGroup  = "friends_radar"
	artworkCacheGroup  = "artwork_index"
)

var cacheKinds = map[string]cacheKind{
	"vanity.json":         {accountCacheGroup, 1, cacheMaxSize, 0},
	"profile.json":        {accountCacheGroup, 1, cacheMaxSize, 0},
	"library.json":        {accountCacheGroup, 1, cacheMaxSize, 0},
	"recent.json":         {accountCacheGroup, 1, cacheMaxSize, 0},
	"wishlist.json":       {wishlistCacheGroup, 1, cacheMaxSize, 0},
	"wish_ids.json":       {wishlistCacheGroup, 1, cacheMaxSize, 0},
	"friend_list.json":    {friendsCacheGroup, 1, cacheMaxSize, 0},
	"friend_state.json":   {friendsCacheGroup, 1, cacheMaxSize, 0},
	"achievements":        {gameCacheGroup, gameCacheSize, keyedFileLimit, 0},
	"achievement_history": {gameCacheGroup, gameCacheSize, cacheMaxSize, 0},
	"achievement_rates":   {gameCacheGroup, gameCacheSize, cacheMaxSize, 0},
	"achievement_schema":  {gameCacheGroup, gameCacheSize, cacheMaxSize, 0},
	"news":                {gameCacheGroup, gameCacheSize, keyedFileLimit, 0},
	"news_names":          {gameCacheGroup, gameCacheSize, keyedFileLimit, 0},
	"store_highlights":    {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_search":        {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_details":       {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_tags":          {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_categories":    {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"discovery_search":    {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"discovery_details":   {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_browse":        {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	"store_reviews":       {publicCacheGroup, storeCacheSize, keyedFileLimit, 0},
	artworkFile:           {artworkCacheGroup, 1, artworkMaxSize, 0},
	imageCacheDir:         {imageCacheDir, imageDiskItems, maxImageBytes + 8, imageDiskBytes},
}

func cacheKindName(name string) string {
	kind, _, _ := strings.Cut(name, "/")
	return kind
}

func keyedCacheName(kind, key string) string {
	return fmt.Sprintf("%s/%x", kind, sha256.Sum256([]byte(key)))
}

type diskEntry struct {
	name string
	size int64
	at   time.Time
}

// cacheDisk owns only the rebuildable cache directory. File modification times
// preserve LRU order across runs. Record timestamps live inside the files.
type cacheDisk struct {
	mu      sync.Mutex
	root    string
	limit   int64
	epoch   atomic.Uint64
	files   map[string]diskEntry
	size    int64
	lastUse time.Time
}

func newCacheDisk(dataDir string, limit int64) *cacheDisk {
	d := &cacheDisk{limit: limit, files: make(map[string]diskEntry)}
	if dataDir == "" {
		return d
	}
	d.root = filepath.Join(dataDir, cacheDirName)
	if checkStoreDirectory(d.root) == nil {
		d.scan(d.root, "")
		for kind := range cacheKinds {
			d.makeRoom(kind, "", 0)
		}
	}
	return d
}

func (d *cacheDisk) scan(dir, kind string) {
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(dir, name)
		if entry.IsDir() {
			if kind == "" && cacheKinds[name].files > 1 {
				d.scan(path, name)
			}
			continue
		}
		if strings.HasPrefix(name, ".cache-") {
			_ = os.Remove(path)
			continue
		}
		if kind != "" {
			name = kind + "/" + name
		}
		spec := cacheKinds[cacheKindName(name)]
		if spec.files == 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() > spec.size {
			_ = os.Remove(path)
			continue
		}
		d.files[name] = diskEntry{name, info.Size(), info.ModTime()}
		d.size += info.Size()
		if info.ModTime().After(d.lastUse) {
			d.lastUse = info.ModTime()
		}
	}
}

func (d *cacheDisk) generation() uint64 {
	if d == nil {
		return 0
	}
	return d.epoch.Load()
}

func (d *cacheDisk) read(name string, epoch uint64) []byte {
	if d == nil || d.root == "" {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	entry, ok := d.files[name]
	if !ok || d.generation() != epoch {
		return nil
	}
	raw := readCacheFile(filepath.Join(d.root, name), cacheKinds[cacheKindName(name)].size)
	if raw == nil {
		d.removeLocked(name)
		return nil
	}
	d.touchLocked(entry)
	return raw
}

func readCacheFile(path string, limit int64) []byte {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(raw)) > limit {
		return nil
	}
	return raw
}

func (d *cacheDisk) touch(name string, epoch uint64) {
	if d == nil || d.root == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if entry, ok := d.files[name]; ok && d.generation() == epoch {
		d.touchLocked(entry)
	}
}

func (d *cacheDisk) touchLocked(entry diskEntry) {
	if !entry.at.Equal(d.lastUse) {
		at := d.useTime()
		if os.Chtimes(filepath.Join(d.root, entry.name), at, at) == nil {
			entry.at = at
			d.files[entry.name] = entry
		}
	}
}

func (d *cacheDisk) useTime() time.Time {
	at := time.Now()
	if !at.After(d.lastUse) {
		at = d.lastUse.Add(time.Nanosecond)
	}
	d.lastUse = at
	return at
}

func (d *cacheDisk) write(name string, epoch uint64, raw []byte) {
	if d == nil || d.root == "" {
		return
	}
	spec := cacheKinds[cacheKindName(name)]
	size := int64(len(raw))
	if size > spec.size || size > d.limit {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if epoch != d.generation() || !d.makeRoom(cacheKindName(name), name, size) {
		return
	}
	path := filepath.Join(d.root, name)
	if os.MkdirAll(d.root, 0o700) != nil || checkStoreDirectory(d.root) != nil ||
		os.MkdirAll(filepath.Dir(path), 0o700) != nil || checkStoreDirectory(filepath.Dir(path)) != nil {
		return
	}
	if writeCacheFile(path, raw) == nil {
		d.size += size - d.files[name].size
		at := d.useTime()
		_ = os.Chtimes(path, at, at)
		d.files[name] = diskEntry{name, size, at}
	}
}

func writeCacheFile(path string, raw []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".cache-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// makeRoom evicts the oldest files of an overflowing kind and then the oldest
// files across all kinds until the shared byte budget can fit the new record.
func (d *cacheDisk) makeRoom(kind, name string, size int64) bool {
	spec := cacheKinds[kind]
	count := 0
	if name != "" {
		count++
	}
	var kindSize int64
	for other, entry := range d.files {
		if other != name && cacheKindName(other) == kind {
			count++
			kindSize += entry.size
		}
	}
	oldSize := d.files[name].size
	kindFits := func() bool {
		return count <= spec.files && (spec.budget == 0 || kindSize+size <= spec.budget)
	}
	if kindFits() && d.size-oldSize+size <= d.limit {
		return true
	}
	var oldest []diskEntry
	for _, entry := range d.files {
		if entry.name != name {
			oldest = append(oldest, entry)
		}
	}
	slices.SortFunc(oldest, func(a, b diskEntry) int {
		if order := a.at.Compare(b.at); order != 0 {
			return order
		}
		return cmp.Compare(a.name, b.name)
	})
	for _, entry := range oldest {
		if kindFits() {
			break
		}
		if cacheKindName(entry.name) == kind && d.removeLocked(entry.name) {
			count--
			kindSize -= entry.size
		}
	}
	for _, entry := range oldest {
		if d.size-oldSize+size <= d.limit {
			break
		}
		d.removeLocked(entry.name)
	}
	return kindFits() && d.size-oldSize+size <= d.limit
}

func (d *cacheDisk) remove(name string, epoch uint64) {
	if d == nil || d.root == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.generation() == epoch {
		d.removeLocked(name)
	}
}

func (d *cacheDisk) removeLocked(name string) bool {
	entry, ok := d.files[name]
	if ok {
		if err := os.Remove(filepath.Join(d.root, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return false
		}
		delete(d.files, name)
		d.size -= entry.size
	}
	return ok
}

func (d *cacheDisk) clear() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.root != "" {
		if err := os.RemoveAll(d.root); err != nil {
			return err
		}
	}
	d.epoch.Add(1)
	clear(d.files)
	d.size, d.lastUse = 0, time.Time{}
	return nil
}
