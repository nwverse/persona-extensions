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

// HomeAliases holds the Hub user's lexical home directory and its symlink-resolved real home
// directory (for example /home/alice -> /data00/home/alice) so both spellings deduplicate and
// share the exact same allowlist checks.
type HomeAliases struct {
	Home     string // slash-cleaned lexical home, e.g. "/home/alice"
	RealHome string // slash-cleaned EvalSymlinks home, e.g. "/data00/home/alice"
	// GuessMount also takes /<mount><Home> for the home. The sandbox cannot resolve the home's symlink, so it is set
	// there until an unsandboxed run has recorded the real one.
	GuessMount bool
}

// NewHomeAliases constructs HomeAliases from homeDir (defaulting to the hub user's home).
func NewHomeAliases(homeDir string) HomeAliases {
	homeDir = strings.TrimSpace(homeDir)
	if homeDir == "" {
		homeDir = hubUserHome()
	}
	if homeDir == "" {
		return HomeAliases{}
	}
	abs, err := filepath.Abs(homeDir)
	if err != nil {
		abs = homeDir
	}
	lex := strings.TrimRight(filepath.ToSlash(filepath.Clean(abs)), "/")
	realPath := lex
	if resolved, err := filepath.EvalSymlinks(abs); err == nil && resolved != "" {
		realPath = strings.TrimRight(filepath.ToSlash(filepath.Clean(resolved)), "/")
	}
	return HomeAliases{Home: lex, RealHome: realPath, GuessMount: realPath == lex && sandboxed()}
}

// WithRecordedRealHome uses the real home an unsandboxed run recorded for the same home when this process, in the
// sandbox, cannot resolve it.
func (h HomeAliases) WithRecordedRealHome(home, realHome string) HomeAliases {
	if h.GuessMount && home == h.Home && realHome != "" {
		h.RealHome, h.GuessMount = realHome, false
	}
	return h
}

// CanonicalHome returns the home prefix used for deduplication: the lexical one, the only spelling known both inside
// and outside the sandbox, so an artifact's ID (and its pin) stays the same when the sandbox is switched.
func (h HomeAliases) CanonicalHome() string {
	return h.Home
}

// below returns the part of cleanSlashPath under any spelling of the home, starting with "/".
func (h HomeAliases) below(cleanSlashPath string) (string, bool) {
	for _, prefix := range []string{h.RealHome, h.Home} {
		if prefix != "" && strings.HasPrefix(cleanSlashPath, prefix+"/") {
			return strings.TrimPrefix(cleanSlashPath, prefix), true
		}
	}
	if h.GuessMount && h.Home != "" {
		if i := strings.Index(strings.TrimPrefix(cleanSlashPath, "/"), "/"); i > 0 {
			if rest, ok := strings.CutPrefix(cleanSlashPath[i+1:], h.Home+"/"); ok {
				return "/" + rest, true
			}
		}
	}
	return "", false
}

// RelativeToHome reports whether cleanSlashPath is under ~/ or either home alias,
// returning the relative path segments beneath the home directory.
func (h HomeAliases) RelativeToHome(cleanSlashPath string) ([]string, bool) {
	if strings.HasPrefix(cleanSlashPath, "~/") {
		rest := strings.TrimPrefix(cleanSlashPath, "~/")
		if rest == "" {
			return nil, false
		}
		return strings.Split(rest, "/"), true
	}
	if rest, ok := h.below(cleanSlashPath); ok && rest != "/" {
		return strings.Split(rest[1:], "/"), true
	}
	return nil, false
}

// Artifact is one deduplicated deliverable produced in a Persona conversation or Agent session.
// Only metadata is persisted in extension storage; file contents are never stored.
type Artifact struct {
	ID                   string       `json:"id"`
	Title                string       `json:"title"`
	Path                 string       `json:"path"`
	CanonicalPath        string       `json:"canon"`
	Kind                 ArtifactKind `json:"kind"`
	Extension            string       `json:"ext"`
	MachineID            string       `json:"mid,omitempty"`
	MachineName          string       `json:"mname,omitempty"`
	IsLocal              bool         `json:"local,omitempty"`
	ConversationID       string       `json:"cid,omitempty"`
	ConversationTitle    string       `json:"ctitle,omitempty"`
	SourceTitle          string       `json:"src,omitempty"` // Empty when produced directly by Persona.
	SourceSessionMachine string       `json:"smid,omitempty"`
	SourceSessionID      string       `json:"ssid,omitempty"`
	SourceTodoID         string       `json:"tid,omitempty"`
	UpdatedAt            time.Time    `json:"at,omitzero"`
	UpdateCount          int          `json:"n,omitempty"`
	Missing              bool         `json:"-"` // Computed dynamically on local disk check.
	Unreadable           bool         `json:"-"` // The sandbox hides the file; nothing is known about it.
}

// MakeArtifactID builds a stable opaque identifier from computer and canonical path.
// UI state and actions carry only this ID, never raw filesystem paths.
func MakeArtifactID(machineID, canonicalPath string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(machineID) + "\x00" + canonicalPath))
	return "art_" + hex.EncodeToString(sum[:10])
}

// CanonicalizePath normalizes path separators and lexical elements without touching disk.
func CanonicalizePath(raw string) string {
	return CanonicalizePathForHome(raw, HomeAliases{})
}

// CanonicalizePathForHome normalizes paths and maps ~/, Home, and RealHome aliases
// (such as /home/<user> and /data00/home/<user>) to one canonical prefix for deduplication.
func CanonicalizePathForHome(raw string, ha HomeAliases) string {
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
	var cleaned string
	if strings.HasPrefix(p, "~/") {
		rel := path.Clean(p[2:])
		if rel == "." || strings.HasPrefix(rel, "..") {
			return ""
		}
		if canonHome := ha.CanonicalHome(); canonHome != "" {
			cleaned = canonHome + "/" + rel
		} else {
			cleaned = "~/" + rel
		}
	} else {
		if !strings.HasPrefix(p, "/") {
			return ""
		}
		cleaned = path.Clean(p)
		if !strings.HasPrefix(cleaned, "/") || cleaned == "/" {
			return ""
		}
		if canonHome := ha.CanonicalHome(); canonHome != "" {
			if rest, ok := ha.below(cleaned); ok {
				cleaned = canonHome + rest
			}
		}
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

// rePageCapture matches what Agents name the captures of a page they test: <device>-<width>-….
var rePageCapture = regexp.MustCompile(`(?i)^(?:desktop|mobile|tablet|laptop)-[0-9]{3,4}-`)

// isPageCapture reports whether an image is a page-test capture. Those are evidence, not deliverables, even when a
// task registers them.
func isPageCapture(kind ArtifactKind, base string) bool {
	return kind == KindImage && rePageCapture.MatchString(base)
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

// HasDisallowedHiddenSegment enforces the unified hidden-directory policy shared by both
// artifact classification and local file preview:
//   - All dot-prefixed segments are blocked by default.
//   - Only these explicit deliverable locations are allowed:
//     1. <home>/.persona/assistant/<non-hidden...> and <home>/.persona/assistant/.scratch/<non-hidden...>
//     2. <home>/.persona/scratch/<non-hidden...>
//     3. <non-hidden-project-dir>/.scratch/<non-hidden...>
//   - Any other hidden directory inside those allowed locations, any other path under ~/.persona/
//     (such as ~/.persona/hub.json or ~/.persona/data/...), or any hidden file is still blocked.
//
// When allowRemoteHomeHeuristic is true (used only for classifying remote-computer paths that are
// never read from local disk), standard /home/<user> or /Users/<user> prefixes are also recognized
// as a remote home root for .persona/assistant and .persona/scratch. Local preview always passes false.
func HasDisallowedHiddenSegment(cleanSlashPath string, ha HomeAliases, allowRemoteHomeHeuristic bool) bool {
	// 1. Check relative to the user's home directory first for Persona's own deliverable locations.
	if relSegs, ok := ha.RelativeToHome(cleanSlashPath); ok && len(relSegs) > 0 && relSegs[0] == ".persona" {
		return !isAllowedPersonaRelative(relSegs)
	}
	if allowRemoteHomeHeuristic {
		if relSegs, ok := remoteHomeRelative(cleanSlashPath); ok && len(relSegs) > 0 && relSegs[0] == ".persona" {
			return !isAllowedPersonaRelative(relSegs)
		}
	}

	// 2. Otherwise inspect full path segments: allow at most one project-level ".scratch" directory
	// segment inside an otherwise non-hidden path (never root "/.scratch/..." and never hidden children).
	trimmed := strings.TrimPrefix(cleanSlashPath, "~/")
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return true
	}
	segs := strings.Split(trimmed, "/")
	scratchAllowedUsed := false
	for i, seg := range segs {
		if seg == "" {
			continue
		}
		if !strings.HasPrefix(seg, ".") {
			continue
		}
		// Only a directory segment literally named ".scratch" with at least one non-hidden parent
		// and not the final filename itself may be allowed, and at most once.
		if seg == ".scratch" && i > 0 && i < len(segs)-1 && !scratchAllowedUsed {
			scratchAllowedUsed = true
			continue
		}
		return true
	}
	return false
}

func isAllowedPersonaRelative(relSegs []string) bool {
	// relSegs[0] == ".persona"
	if len(relSegs) < 3 {
		return false
	}
	switch relSegs[1] {
	case "assistant":
		rest := relSegs[2:]
		if rest[0] == ".scratch" {
			if len(rest) < 2 {
				return false
			}
			return !anyDotSegment(rest[1:])
		}
		return !anyDotSegment(rest)
	case "scratch":
		return !anyDotSegment(relSegs[2:])
	default:
		// All other locations under ~/.persona/ (hub.json, operator.json, data, logs, etc.) are blocked.
		return false
	}
}

func anyDotSegment(segs []string) bool {
	for _, s := range segs {
		if s == "" || strings.HasPrefix(s, ".") {
			return true
		}
	}
	return false
}

func remoteHomeRelative(cleanSlashPath string) ([]string, bool) {
	trimmed := strings.TrimPrefix(cleanSlashPath, "/")
	segs := strings.Split(trimmed, "/")
	// /Users/<user>/.persona/... or /home/<user>/.persona/...
	if len(segs) >= 4 && (segs[0] == "Users" || segs[0] == "home") && !strings.HasPrefix(segs[1], ".") {
		return segs[2:], true
	}
	// /data00/home/<user>/.persona/...
	if len(segs) >= 5 && !strings.HasPrefix(segs[0], ".") && segs[1] == "home" && !strings.HasPrefix(segs[2], ".") {
		return segs[3:], true
	}
	return nil, false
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

// ClassifyPath classifies a path using the default empty HomeAliases (recognizing ~/ and remote home roots).
func ClassifyPath(raw string, explicit bool) (ArtifactKind, string, string, bool) {
	return ClassifyPathWithHome(raw, explicit, HomeAliases{}, true)
}

// ClassifyPathWithHome decides whether a path is a user-facing deliverable rather than code, logs, or secrets.
// It shares the exact same hidden-directory and credential policy as local file preview.
func ClassifyPathWithHome(raw string, explicit bool, ha HomeAliases, allowRemoteHome bool) (ArtifactKind, string, string, bool) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", "", "", false
	}
	lowerRaw := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(lowerRaw, "http://") || strings.HasPrefix(lowerRaw, "https://") ||
		strings.HasPrefix(lowerRaw, "mailto:") || strings.HasPrefix(lowerRaw, "persona://") {
		return "", "", "", false
	}

	canon := CanonicalizePathForHome(raw, ha)
	if canon == "" {
		return "", "", "", false
	}
	if IsSystemPath(canon) || HasDisallowedHiddenSegment(canon, ha, allowRemoteHome) {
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

	if excludedMetaDocs[lowerBase] {
		return "", "", "", false
	}
	if strings.Contains(lowerBase, "_test.") || strings.Contains(lowerBase, ".test.") || strings.Contains(lowerBase, ".spec.") {
		return "", "", "", false
	}
	if strings.Contains(lowerCanon, "/docs/lessons/") || strings.Contains(lowerCanon, "/docs/archive/") {
		return "", "", "", false
	}

	segs := strings.Split(strings.TrimPrefix(lowerCanon, "~/"), "/")
	for _, seg := range segs[:max(len(segs)-1, 0)] {
		if excludedDirSegments[seg] {
			return "", "", "", false
		}
	}

	if ext == ".txt" {
		if strings.Contains(lowerBase, "log") || strings.Contains(lowerBase, "output") || strings.Contains(lowerBase, "stdout") || strings.Contains(lowerBase, "stderr") {
			return "", "", "", false
		}
		if !explicit {
			return "", "", "", false
		}
	}

	if isPageCapture(kind, base) {
		return "", "", "", false
	}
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
	return ExtractDeliverablePathsForHome(text, HomeAliases{})
}

// ExtractDeliverablePathsForHome extracts file paths normalized with ha.
func ExtractDeliverablePathsForHome(text string, ha HomeAliases) []PathMention {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []PathMention
	add := func(raw string, explicit bool) {
		canon := CanonicalizePathForHome(raw, ha)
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
			merged.UpdateCount = max(prev.UpdateCount, c.UpdateCount) + 1
		} else {
			merged.UpdateCount = max(prev.UpdateCount, c.UpdateCount)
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
