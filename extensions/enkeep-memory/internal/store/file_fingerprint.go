package store

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"time"
)

// FileFingerprint captures both filesystem stat metadata (existence, size, nanosecond
// mtime/ctime, and Unix dev/ino when available) and the SHA-256 digest of a file's bytes.
// It reliably detects external edits, atomic renames (inode change), creation/deletion,
// and same-second in-place overwrites (via the racy-clean window content hash check).
type FileFingerprint struct {
	Exists    bool
	Size      int64
	ModNano   int64
	CtimeNano int64
	Dev       uint64
	Ino       uint64
	SHA256    [32]byte
}

// ReadFileWithFingerprint opens path once, stats and reads from the same file descriptor
// (so metadata and bytes always match even across concurrent atomic renames), and returns
// its contents and FileFingerprint. A missing file returns (nil, FileFingerprint{Exists: false}, nil).
func ReadFileWithFingerprint(path string) ([]byte, FileFingerprint, error) {
	if path == "" {
		return nil, FileFingerprint{}, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, FileFingerprint{Exists: false}, nil
	}
	if err != nil {
		return nil, FileFingerprint{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, FileFingerprint{}, err
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, FileFingerprint{}, err
	}
	dev, ino, ctimeNano := statPlatformMeta(fi)
	fp := FileFingerprint{
		Exists:    true,
		Size:      int64(len(raw)),
		ModNano:   fi.ModTime().UnixNano(),
		CtimeNano: ctimeNano,
		Dev:       dev,
		Ino:       ino,
		SHA256:    sha256.Sum256(raw),
	}
	return raw, fp, nil
}

// StatFingerprintWithHash builds a FileFingerprint for path right after this process wrote
// content to disk. If stat fails or observes a different size, it returns a zero FileFingerprint
// (Exists == false) so callers treat the cached fingerprint as unknown and re-verify on next check.
func StatFingerprintWithHash(path string, content []byte) FileFingerprint {
	if path == "" {
		return FileFingerprint{}
	}
	fi, err := os.Stat(path)
	if err != nil || fi.Size() != int64(len(content)) {
		return FileFingerprint{}
	}
	dev, ino, ctimeNano := statPlatformMeta(fi)
	return FileFingerprint{
		Exists:    true,
		Size:      int64(len(content)),
		ModNano:   fi.ModTime().UnixNano(),
		CtimeNano: ctimeNano,
		Dev:       dev,
		Ino:       ino,
		SHA256:    sha256.Sum256(content),
	}
}

// CheckFileChanged checks whether path changed relative to prev.
// When unchanged, changed is false, raw is nil, and next carries any refreshed stat metadata
// (for example after a touch with identical bytes) so callers retain their existing immutable
// in-memory pointer with zero JSON decoding. When changed is true, raw contains the new file
// bytes (or nil when the file was deleted) and next is the new FileFingerprint.
func CheckFileChanged(path string, prev FileFingerprint) (changed bool, raw []byte, next FileFingerprint, err error) {
	if path == "" {
		return false, nil, prev, nil
	}
	fi, serr := os.Stat(path)
	if errors.Is(serr, os.ErrNotExist) {
		if !prev.Exists {
			return false, nil, prev, nil
		}
		return true, nil, FileFingerprint{Exists: false}, nil
	}
	if serr != nil {
		return false, nil, prev, serr
	}

	dev, ino, ctimeNano := statPlatformMeta(fi)
	modNano := fi.ModTime().UnixNano()
	size := fi.Size()
	statMatches := prev.Exists &&
		size == prev.Size &&
		modNano == prev.ModNano &&
		ctimeNano == prev.CtimeNano &&
		dev == prev.Dev &&
		ino == prev.Ino

	now := time.Now()
	const racyWindow = 2 * time.Second
	racyClean := (dev == 0 && ino == 0) ||
		now.Sub(fi.ModTime()) < racyWindow ||
		(ctimeNano != 0 && now.UnixNano()-ctimeNano < int64(racyWindow))

	if statMatches && !racyClean {
		return false, nil, prev, nil
	}

	raw, cur, rerr := ReadFileWithFingerprint(path)
	if rerr != nil {
		return false, nil, prev, rerr
	}
	if !cur.Exists {
		if !prev.Exists {
			return false, nil, prev, nil
		}
		return true, nil, cur, nil
	}
	if prev.Exists && cur.SHA256 == prev.SHA256 {
		return false, nil, cur, nil
	}
	return true, raw, cur, nil
}
