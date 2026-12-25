package main

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ArtifactKind groups produced deliverables into everyday user-facing types.
type ArtifactKind string

const (
	KindPDF     ArtifactKind = "pdf"
	KindDoc     ArtifactKind = "doc"
	KindSheet   ArtifactKind = "sheet"
	KindSlide   ArtifactKind = "slide"
	KindImage   ArtifactKind = "image"
	KindWeb     ArtifactKind = "web"
	KindMedia   ArtifactKind = "media"
	KindArchive ArtifactKind = "archive"
)

// TabCategory maps artifacts into the top filter tabs shown on long lists.
type TabCategory string

const (
	TabAll   TabCategory = "all"
	TabDoc   TabCategory = "doc"
	TabSheet TabCategory = "sheet"
	TabImage TabCategory = "image"
	TabWeb   TabCategory = "web"
	TabOther TabCategory = "other"
)

// TabOf returns the filter tab for a deliverable kind.
func TabOf(k ArtifactKind) TabCategory {
	switch k {
	case KindPDF, KindDoc, KindSlide:
		return TabDoc
	case KindSheet:
		return TabSheet
	case KindImage:
		return TabImage
	case KindWeb:
		return TabWeb
	default:
		return TabOther
	}
}

// Artifact is one deduplicated deliverable produced in a Persona conversation or Agent session.
type Artifact struct {
	ID                   string
	Title                string
	Path                 string
	CanonicalPath        string
	Kind                 ArtifactKind
	Extension            string
	MachineID            string
	MachineName          string
	IsLocal              bool
	ConversationID       string
	ConversationTitle    string
	SourceTitle          string // Empty when produced directly by Persona.
	SourceSessionMachine string
	SourceSessionID      string
	SourceTodoID         string
	UpdatedAt            time.Time
	UpdateCount          int
}

// MakeArtifactID builds a stable opaque identifier from computer and canonical path.
// UI state and actions carry only this ID, never raw filesystem paths.
func MakeArtifactID(machineID, canonicalPath string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(machineID) + "\x00" + canonicalPath))
	return "art_" + hex.EncodeToString(sum[:10])
}

// CanonicalizePath normalizes path separators and lexical elements without touching disk.
func CanonicalizePath(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.Trim(p, "`\"'<>()")
	p = strings.TrimRight(p, ".,;:!?)")
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "file://") {
		p = strings.TrimPrefix(p, "file://")
	}
	if idx := strings.IndexAny(p, "#?"); idx >= 0 {
		p = p[:idx]
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(p, "~/") {
		cleaned := path.Clean(p[2:])
		if cleaned == "." || strings.HasPrefix(cleaned, "..") {
			return ""
		}
		return "~/" + cleaned
	}
	if !strings.HasPrefix(p, "/") {
		return ""
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") || cleaned == "/" {
		return ""
	}
	return cleaned
}

var deliverableExts = map[string]ArtifactKind{
	".pdf":      KindPDF,
	".md":       KindDoc,
	".markdown": KindDoc,
	".docx":     KindDoc,
	".doc":      KindDoc,
	".rtf":      KindDoc,
	".pages":    KindDoc,
	".txt":      KindDoc,
	".xlsx":     KindSheet,
	".xls":      KindSheet,
	".csv":      KindSheet,
	".tsv":      KindSheet,
	".numbers":  KindSheet,
	".pptx":     KindSlide,
	".ppt":      KindSlide,
	".key":      KindSlide,
	".png":      KindImage,
	".jpg":      KindImage,
	".jpeg":     KindImage,
	".webp":     KindImage,
	".gif":      KindImage,
	".svg":      KindImage,
	".heic":     KindImage,
	".html":     KindWeb,
	".htm":      KindWeb,
	".mp4":      KindMedia,
	".mov":      KindMedia,
	".webm":     KindMedia,
	".mp3":      KindMedia,
	".m4a":      KindMedia,
	".wav":      KindMedia,
	".zip":      KindArchive,
	".tgz":      KindArchive,
	".gz":       KindArchive,
}

var excludedDirSegments = map[string]bool{
	"node_modules":     true,
	"vendor":           true,
	"dist":             true,
	"build":            true,
	"target":           true,
	"testdata":         true,
	"fixtures":         true,
	"__snapshots__":    true,
	"__pycache__":      true,
	"logs":             true,
	"e2e":              true,
	"snapshots":        true,
	"visual-evidence":  true,
	"visual_evidence":  true,
	"coverage":         true,
	"artifacts-debug":  true,
	"system_generated": true,
}

var excludedMetaDocs = map[string]bool{
	"readme.md":          true,
	"readme.zh-cn.md":    true,
	"agents.md":          true,
	"claude.md":          true,
	"claude.local.md":    true,
	"skill.md":           true,
	"changelog.md":       true,
	"contributing.md":    true,
	"license.md":         true,
	"security.md":        true,
	"code_of_conduct.md": true,
	"requirements.txt":   true,
	"robots.txt":         true,
	"cmakelists.txt":     true,
}

var processScreenshotTokens = []string{
	"screenshot", "verify", "before", "after", "smoke", "debug", "snap", "e2e", "trace", "diff",
}

// IsSensitiveName reports whether a filename looks like credentials, keys, or secrets.
func IsSensitiveName(base string) bool {
	lower := strings.ToLower(strings.TrimSpace(base))
	if lower == "" {
		return true
	}
	if lower == "hub.json" || lower == "operator.json" ||
		lower == ".env" || strings.HasPrefix(lower, ".env.") ||
		lower == ".netrc" || lower == "netrc" ||
		lower == ".npmrc" || lower == ".pypirc" || lower == ".pgpass" ||
		lower == "authorized_keys" || lower == "known_hosts" ||
		strings.HasPrefix(lower, "id_rsa") || strings.HasPrefix(lower, "id_ed25519") || strings.HasPrefix(lower, "id_ecdsa") {
		return true
	}
	for _, badExt := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".kdbx", ".ovpn", ".crt", ".csr"} {
		if strings.HasSuffix(lower, badExt) {
			return true
		}
	}
	for _, token := range []string{"secret", "token", "credential", "password", "passwd", "private_key", "privatekey", "apikey", "api_key", "shadow"} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}

// HasHiddenSegment reports whether any directory or file segment starts with a dot.
func HasHiddenSegment(cleanSlashPath string) bool {
	trimmed := strings.TrimPrefix(cleanSlashPath, "~/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" {
			continue
		}
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// IsSystemPath reports whether a slash-normalized path points into OS system directories.
func IsSystemPath(cleanSlashPath string) bool {
	lower := strings.ToLower(cleanSlashPath)
	for _, root := range []string{"/etc", "/proc", "/sys", "/dev", "/var/run", "/private/etc", "/private/var/run"} {
		if lower == root || strings.HasPrefix(lower, root+"/") {
			return true
		}
	}
	return false
}

// DeliverableExt returns the normalized deliverable extension (handling .tar.gz specially).
func DeliverableExt(cleanSlashPath string) string {
	lower := strings.ToLower(path.Base(cleanSlashPath))
	if strings.HasSuffix(lower, ".tar.gz") {
		return ".tar.gz"
	}
	return strings.ToLower(path.Ext(lower))
}

// ClassifyPath decides whether a path is a user-facing deliverable rather than code, logs, or secrets.
// When explicit is true (e.g. SendUserFile, Artifact tool, registered Todo artifact, or explicit `file:` line),
// benign screenshots and text deliverables are accepted while secrets, hidden paths, and source code remain blocked.
func ClassifyPath(raw string, explicit bool) (ArtifactKind, string, string, bool) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", "", "", false
	}
	lowerRaw := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(lowerRaw, "http://") || strings.HasPrefix(lowerRaw, "https://") ||
		strings.HasPrefix(lowerRaw, "mailto:") || strings.HasPrefix(lowerRaw, "persona://") {
		return "", "", "", false
	}

	canon := CanonicalizePath(raw)
	if canon == "" {
		return "", "", "", false
	}
	if IsSystemPath(canon) || HasHiddenSegment(canon) {
		return "", "", "", false
	}

	base := path.Base(canon)
	if base == "" || base == "." || base == "/" || IsSensitiveName(base) {
		return "", "", "", false
	}

	ext := DeliverableExt(canon)
	var kind ArtifactKind
	var ok bool
	if ext == ".tar.gz" {
		kind, ok = KindArchive, true
	} else if ext == ".gz" {
		// Reject raw .log.gz or non-tarball .gz files unless explicit.
		if !explicit || strings.HasSuffix(strings.ToLower(base), ".log.gz") {
			return "", "", "", false
		}
		kind, ok = KindArchive, true
	} else {
		kind, ok = deliverableExts[ext]
	}
	if !ok {
		return "", "", "", false
	}

	lowerBase := strings.ToLower(base)
	lowerCanon := strings.ToLower(canon)

	// Reject repo meta-docs and test files even when cited.
	if excludedMetaDocs[lowerBase] {
		return "", "", "", false
	}
	if strings.Contains(lowerBase, "_test.") || strings.Contains(lowerBase, ".test.") || strings.Contains(lowerBase, ".spec.") {
		return "", "", "", false
	}
	if strings.Contains(lowerCanon, "/docs/lessons/") || strings.Contains(lowerCanon, "/docs/archive/") {
		return "", "", "", false
	}

	// Reject build/temp/fixture directories.
	segs := strings.Split(strings.TrimPrefix(lowerCanon, "~/"), "/")
	for _, seg := range segs[:max(len(segs)-1, 0)] {
		if excludedDirSegments[seg] {
			return "", "", "", false
		}
	}

	// Plain .txt is noisy unless explicitly delivered and not a log file.
	if ext == ".txt" {
		if strings.Contains(lowerBase, "log") || strings.Contains(lowerBase, "output") || strings.Contains(lowerBase, "stdout") || strings.Contains(lowerBase, "stderr") {
			return "", "", "", false
		}
		if !explicit {
			return "", "", "", false
		}
	}

	// Filter process/verification screenshots unless explicitly delivered.
	if kind == KindImage && !explicit {
		for _, tok := range processScreenshotTokens {
			if strings.Contains(lowerBase, tok) {
				return "", "", "", false
			}
		}
	}

	return kind, ext, canon, true
}

// PathMention is one file path candidate extracted from reply text or closeout lines.
type PathMention struct {
	Path     string
	Explicit bool
}

var (
	reFileLine     = regexp.MustCompile(`(?im)^\s*(?:[-*]\s*)?(?:file:\s*|artifact:\s*(?:file|doc)\s+)(\S.+?)\s*$`)
	reFileURL      = regexp.MustCompile(`file://(/[^\s)\]"'<>]+)`)
	reBacktickPath = regexp.MustCompile("`((?:~/|/)[^`\\s]+\\.[A-Za-z0-9]{1,8})`")
	reInlinePath   = regexp.MustCompile(`(?:^|[\s(\[（])((?:~/|/)[A-Za-z0-9_.\-/~]+?\.(?:pdf|md|markdown|docx|doc|rtf|pages|xlsx|xls|csv|tsv|numbers|pptx|ppt|key|png|jpg|jpeg|webp|gif|svg|heic|html|htm|mp4|mov|webm|mp3|m4a|wav|zip|tar\.gz|tgz))(?:$|[\s)\].,;:!?，。；！）])`)
)

// ExtractDeliverablePaths pulls explicit and cited absolute/~ file paths from text.
func ExtractDeliverablePaths(text string) []PathMention {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []PathMention
	add := func(raw string, explicit bool) {
		canon := CanonicalizePath(raw)
		if canon == "" {
			return
		}
		if prev, ok := seen[canon]; ok {
			if explicit && !prev {
				seen[canon] = true
				for i := range out {
					if out[i].Path == canon {
						out[i].Explicit = true
						break
					}
				}
			}
			return
		}
		seen[canon] = explicit
		out = append(out, PathMention{Path: canon, Explicit: explicit})
	}

	for _, m := range reFileLine.FindAllStringSubmatch(text, -1) {
		add(m[1], true)
	}
	for _, m := range reFileURL.FindAllStringSubmatch(text, -1) {
		add(m[1], false)
	}
	for _, m := range reBacktickPath.FindAllStringSubmatch(text, -1) {
		add(m[1], false)
	}
	for _, m := range reInlinePath.FindAllStringSubmatch(text, -1) {
		add(m[1], false)
	}
	return out
}

// MergeArtifacts deduplicates candidates by (machine_id, canonical_path), keeping the latest timestamp,
// counting updates, and sorting newest first.
func MergeArtifacts(candidates []Artifact) []Artifact {
	byKey := make(map[string]Artifact, len(candidates))
	for _, c := range candidates {
		if c.CanonicalPath == "" {
			continue
		}
		if c.ID == "" {
			c.ID = MakeArtifactID(c.MachineID, c.CanonicalPath)
		}
		if c.Title == "" {
			c.Title = filepath.Base(c.CanonicalPath)
		}
		if c.UpdateCount <= 0 {
			c.UpdateCount = 1
		}
		prev, exists := byKey[c.ID]
		if !exists {
			byKey[c.ID] = c
			continue
		}
		merged := prev
		if c.UpdatedAt.After(prev.UpdatedAt) {
			merged = c
			// Preserve helpful metadata if missing on the newer mention.
			if merged.SourceTitle == "" {
				merged.SourceTitle = prev.SourceTitle
			}
			if merged.ConversationID == "" {
				merged.ConversationID = prev.ConversationID
				merged.ConversationTitle = prev.ConversationTitle
			}
			if merged.SourceSessionID == "" {
				merged.SourceSessionMachine = prev.SourceSessionMachine
				merged.SourceSessionID = prev.SourceSessionID
			}
			if merged.SourceTodoID == "" {
				merged.SourceTodoID = prev.SourceTodoID
			}
			if merged.MachineName == "" {
				merged.MachineName = prev.MachineName
			}
			if !merged.IsLocal && prev.IsLocal {
				merged.IsLocal = true
			}
		} else {
			if merged.SourceTitle == "" && c.SourceTitle != "" {
				merged.SourceTitle = c.SourceTitle
			}
			if merged.ConversationID == "" && c.ConversationID != "" {
				merged.ConversationID = c.ConversationID
				merged.ConversationTitle = c.ConversationTitle
			}
			if merged.SourceSessionID == "" && c.SourceSessionID != "" {
				merged.SourceSessionMachine = c.SourceSessionMachine
				merged.SourceSessionID = c.SourceSessionID
			}
			if merged.SourceTodoID == "" && c.SourceTodoID != "" {
				merged.SourceTodoID = c.SourceTodoID
			}
			if merged.MachineName == "" && c.MachineName != "" {
				merged.MachineName = c.MachineName
			}
		}
		if !c.UpdatedAt.Equal(prev.UpdatedAt) {
			merged.UpdateCount = prev.UpdateCount + 1
		}
		byKey[c.ID] = merged
	}

	out := make([]Artifact, 0, len(byKey))
	for _, a := range byKey {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].ID < out[j].ID
	})
	return out
}
