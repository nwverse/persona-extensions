package main

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxTextFileBytes = 2 << 20 // 2 MiB on disk
	// The hub refuses a whole page whose markdown passes 20000 characters or whose table passes 8 columns.
	maxTextDisplayChars = 19900
	maxCSVCols          = 8
	maxCSVRows          = 80
	maxImageFileBytes   = 4 << 20 // 4 MiB (matches ext.Image bound)
)

var (
	errNotIndexed       = errors.New("artifact is not in the indexed catalog")
	errRemoteFile       = errors.New("artifact is on another computer")
	errSecurityBlocked  = errors.New("path blocked by security policy")
	errFileTooLarge     = errors.New("file exceeds preview size limit")
	errUnsupportedType  = errors.New("format is not supported for inline preview")
	errNoAccess         = errors.New("the sandbox hides this file from the extension")
	errFileMissing      = errors.New("file not found on this computer")
	errInvalidImageData = errors.New("file bytes are not a supported image")
)

// PreviewKind identifies how an artifact's preview should be rendered.
type PreviewKind string

const (
	PreviewMarkdown    PreviewKind = "markdown"
	PreviewTable       PreviewKind = "table"
	PreviewImage       PreviewKind = "image"
	PreviewRemote      PreviewKind = "remote"
	PreviewUnsupported PreviewKind = "unsupported"
	PreviewBlocked     PreviewKind = "blocked"
	PreviewMissing     PreviewKind = "missing"
	PreviewNoAccess    PreviewKind = "no_access"
	PreviewEmpty       PreviewKind = "empty"
)

// PreviewResult is the safe preview payload for one indexed artifact.
type PreviewResult struct {
	Kind      PreviewKind
	Markdown  string
	Columns   []string
	Rows      [][]string
	ImageRef  string
	SizeBytes int64
	Truncated bool
}

// expandHome resolves a leading "~/" using homeDir.
func expandHome(p, homeDir string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsAny(p, "\x00\r\n") {
		return "", errSecurityBlocked
	}
	if strings.HasPrefix(p, "~/") {
		if strings.TrimSpace(homeDir) == "" {
			if homeDir = hubUserHome(); homeDir == "" {
				return "", errSecurityBlocked
			}
		}
		return filepath.Join(homeDir, p[2:]), nil
	}
	if !filepath.IsAbs(p) {
		return "", errSecurityBlocked
	}
	return p, nil
}

// ValidateLocalArtifactPath resolves symlinks and enforces the exact same hidden-directory and
// credential policy as artifact classification on both the lexical path and the resolved real path.
func ValidateLocalArtifactPath(rawPath, homeDir string) (string, os.FileInfo, error) {
	ha := NewHomeAliases(homeDir)
	expanded, err := expandHome(rawPath, ha.Home)
	if err != nil {
		return "", nil, err
	}
	absPath, err := filepath.Abs(expanded)
	if err != nil {
		return "", nil, errSecurityBlocked
	}
	if err := checkPathPolicy(absPath, ha); err != nil {
		return "", nil, err
	}

	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return "", nil, fileAccessError(err)
	}
	resolvedAbs, err := filepath.Abs(resolved)
	if err != nil {
		return "", nil, errSecurityBlocked
	}
	// Re-apply every check AFTER symlink resolution so a benign link inside an allowed folder
	// cannot escape into ~/.persona/hub.json, other hidden directories, credentials, or system paths.
	if err := checkPathPolicy(resolvedAbs, ha); err != nil {
		return "", nil, err
	}

	info, err := os.Stat(resolvedAbs)
	if err != nil {
		return "", nil, fileAccessError(err)
	}
	if !info.Mode().IsRegular() {
		return "", nil, errSecurityBlocked
	}
	return resolvedAbs, info, nil
}

func checkPathPolicy(absPath string, ha HomeAliases) error {
	slash := filepath.ToSlash(filepath.Clean(absPath))
	if !strings.HasPrefix(slash, "/") {
		return errSecurityBlocked
	}
	if IsSystemPath(slash) || HasDisallowedHiddenSegment(slash, ha, false) {
		return errSecurityBlocked
	}
	base := filepath.Base(absPath)
	if IsSensitiveName(base) {
		return errSecurityBlocked
	}
	ext := DeliverableExt(slash)
	if _, ok := deliverableExts[ext]; !ok && ext != ".tar.gz" {
		return errSecurityBlocked
	}
	return nil
}

// fileAccessError names why a file that passed the path policy could not be opened. Inside the sandbox a hidden file
// and a deleted one look the same, so nothing there is ever reported as missing.
func fileAccessError(err error) error {
	switch {
	case sandboxed():
		return errNoAccess
	case errors.Is(err, os.ErrNotExist):
		return errFileMissing
	default:
		return errSecurityBlocked
	}
}

// LocalFileState reports whether an indexed local artifact's file no longer exists on disk, or cannot be seen from
// the sandbox. Security-blocked or remote paths are neither, so they are handled by their own states without leaking info.
func LocalFileState(art Artifact, homeDir string) (missing, unreadable bool) {
	if !art.IsLocal || strings.TrimSpace(art.Path) == "" {
		return false, false
	}
	_, _, err := ValidateLocalArtifactPath(art.Path, homeDir)
	return errors.Is(err, errFileMissing), errors.Is(err, errNoAccess)
}

func openValidatedRegularFile(resolved string, expected os.FileInfo, maxBytes int64) ([]byte, int64, error) {
	if expected.Size() > maxBytes {
		return nil, expected.Size(), errFileTooLarge
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, 0, fileAccessError(err)
	}
	defer f.Close()

	openedInfo, err := f.Stat()
	if err != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(expected, openedInfo) {
		return nil, 0, errSecurityBlocked
	}
	if openedInfo.Size() > maxBytes {
		return nil, openedInfo.Size(), errFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, openedInfo.Size(), err
	}
	if int64(len(data)) > maxBytes {
		return nil, int64(len(data)), errFileTooLarge
	}
	return data, openedInfo.Size(), nil
}

// ReadArtifactPreview loads a safe inline preview for an artifact strictly by its indexed catalog ID.
func ReadArtifactPreview(byID map[string]Artifact, artifactID, homeDir string) (PreviewResult, error) {
	art, ok := byID[artifactID]
	if !ok {
		return PreviewResult{Kind: PreviewBlocked}, errNotIndexed
	}
	if !art.IsLocal {
		return PreviewResult{Kind: PreviewRemote}, nil
	}

	ext := strings.ToLower(art.Extension)
	switch ext {
	case ".md", ".markdown", ".txt":
		resolved, info, err := ValidateLocalArtifactPath(art.Path, homeDir)
		if err != nil {
			return mapPreviewError(err), nil
		}
		raw, size, err := openValidatedRegularFile(resolved, info, maxTextFileBytes)
		if err != nil {
			return mapPreviewErrorWithSize(err, size), nil
		}
		text, truncated := sanitizeUTF8Excerpt(raw, maxTextDisplayChars)
		if strings.TrimSpace(text) == "" {
			return PreviewResult{Kind: PreviewEmpty}, nil
		}
		return PreviewResult{
			Kind:      PreviewMarkdown,
			Markdown:  text,
			SizeBytes: size,
			Truncated: truncated,
		}, nil

	case ".csv", ".tsv":
		resolved, info, err := ValidateLocalArtifactPath(art.Path, homeDir)
		if err != nil {
			return mapPreviewError(err), nil
		}
		raw, size, err := openValidatedRegularFile(resolved, info, maxTextFileBytes)
		if err != nil {
			return mapPreviewErrorWithSize(err, size), nil
		}
		cols, rows, truncated, err := parseDelimitedTable(raw, ext == ".tsv")
		if err != nil || len(cols) == 0 || len(rows) == 0 {
			text, textTrunc := sanitizeUTF8Excerpt(raw, maxTextDisplayChars)
			if strings.TrimSpace(text) == "" {
				return PreviewResult{Kind: PreviewEmpty}, nil
			}
			return PreviewResult{
				Kind:      PreviewMarkdown,
				Markdown:  "```\n" + text + "\n```",
				SizeBytes: size,
				Truncated: textTrunc,
			}, nil
		}
		return PreviewResult{
			Kind:      PreviewTable,
			Columns:   cols,
			Rows:      rows,
			SizeBytes: size,
			Truncated: truncated,
		}, nil

	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		resolved, info, err := ValidateLocalArtifactPath(art.Path, homeDir)
		if err != nil {
			return mapPreviewError(err), nil
		}
		if info.Size() > maxImageFileBytes {
			return PreviewResult{Kind: PreviewUnsupported, SizeBytes: info.Size()}, nil
		}
		raw, size, err := openValidatedRegularFile(resolved, info, maxImageFileBytes)
		if err != nil {
			return mapPreviewErrorWithSize(err, size), nil
		}
		if !isSupportedRasterMIME(http.DetectContentType(raw)) {
			return PreviewResult{Kind: PreviewUnsupported, SizeBytes: size}, nil
		}
		return PreviewResult{
			Kind:      PreviewImage,
			ImageRef:  "artifact:" + art.ID,
			SizeBytes: size,
		}, nil

	default:
		_, info, err := ValidateLocalArtifactPath(art.Path, homeDir)
		if err != nil {
			if errors.Is(err, errSecurityBlocked) {
				return PreviewResult{Kind: PreviewBlocked}, nil
			}
			if errors.Is(err, errFileMissing) {
				return PreviewResult{Kind: PreviewMissing}, nil
			}
			return PreviewResult{Kind: PreviewUnsupported}, nil
		}
		return PreviewResult{Kind: PreviewUnsupported, SizeBytes: info.Size()}, nil
	}
}

// ReadArtifactImageBytes serves raster image bytes for ui.image, enforcing the exact same
// catalog-ID lookup, symlink resolution, security policy, and size limits.
func ReadArtifactImageBytes(byID map[string]Artifact, ref, homeDir string) ([]byte, string, error) {
	if !strings.HasPrefix(ref, "artifact:") {
		return nil, "", errNotIndexed
	}
	id := strings.TrimPrefix(ref, "artifact:")
	art, ok := byID[id]
	if !ok {
		return nil, "", errNotIndexed
	}
	if !art.IsLocal {
		return nil, "", errRemoteFile
	}
	switch strings.ToLower(art.Extension) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
	default:
		return nil, "", errUnsupportedType
	}
	resolved, info, err := ValidateLocalArtifactPath(art.Path, homeDir)
	if err != nil {
		return nil, "", err
	}
	data, _, err := openValidatedRegularFile(resolved, info, maxImageFileBytes)
	if err != nil {
		return nil, "", err
	}
	mime := http.DetectContentType(data)
	if !isSupportedRasterMIME(mime) {
		return nil, "", errInvalidImageData
	}
	return data, mime, nil
}

func isSupportedRasterMIME(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	default:
		return false
	}
}

func mapPreviewError(err error) PreviewResult {
	return mapPreviewErrorWithSize(err, 0)
}

func mapPreviewErrorWithSize(err error, size int64) PreviewResult {
	switch {
	case errors.Is(err, errFileMissing):
		return PreviewResult{Kind: PreviewMissing}
	case errors.Is(err, errNoAccess):
		return PreviewResult{Kind: PreviewNoAccess}
	case errors.Is(err, errFileTooLarge):
		return PreviewResult{Kind: PreviewUnsupported, SizeBytes: size}
	case errors.Is(err, errSecurityBlocked):
		return PreviewResult{Kind: PreviewBlocked}
	default:
		return PreviewResult{Kind: PreviewUnsupported, SizeBytes: size}
	}
}

func sanitizeUTF8Excerpt(raw []byte, maxChars int) (string, bool) {
	text := strings.ToValidUTF8(string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})), "")
	chars := 0
	for i := range text {
		if chars == maxChars {
			return text[:i], true
		}
		chars++
	}
	return text, false
}

func parseDelimitedTable(raw []byte, tsv bool) ([]string, [][]string, bool, error) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if tsv {
		r.Comma = '\t'
	}
	header, err := r.Read()
	if err != nil || len(header) == 0 {
		return nil, nil, false, err
	}
	truncated := false
	if len(header) > maxCSVCols {
		header = header[:maxCSVCols]
		truncated = true
	}
	cols := make([]string, len(header))
	for i, h := range header {
		h = strings.TrimSpace(h)
		if h == "" {
			h = fmt.Sprintf("Col %d", i+1)
		}
		cols[i] = truncatePreviewCell(h, 40)
	}
	var rows [][]string
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, false, err
		}
		if len(rows) >= maxCSVRows {
			truncated = true
			break
		}
		row := make([]string, len(cols))
		for i := range cols {
			if i < len(rec) {
				row[i] = truncatePreviewCell(strings.TrimSpace(rec[i]), 80)
			}
		}
		rows = append(rows, row)
	}
	return cols, rows, truncated, nil
}

func truncatePreviewCell(s string, maxRunes int) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes-1]) + "…"
}

func formatByteSize(n int64) string {
	switch {
	case n < 0:
		return ""
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}
