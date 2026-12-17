package main

import (
	"regexp"
	"strconv"
	"strings"
)

// parseWho extracts nickname/user id from `aliyunpan who` output. The exact
// layout varies by version, so match labeled lines and common patterns.
func parseWho(out string) (nickname, userID string) {
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		switch {
		case strings.Contains(lower, "nickname") || strings.Contains(line, "昵称"):
			nickname = valueAfterColon(line)
		case strings.Contains(lower, "userid") || strings.Contains(lower, "user id") || strings.Contains(line, "用户ID") || strings.Contains(line, "用户id"):
			userID = valueAfterColon(line)
		}
	}
	if nickname == "" {
		// The CLI prints e.g. "当前帐号: 张三 (xxx)".
		if m := regexp.MustCompile(`当前帐号[:：]\s*(\S+)`).FindStringSubmatch(out); len(m) == 2 {
			nickname = m[1]
		}
	}
	return strings.TrimSpace(nickname), strings.TrimSpace(userID)
}

func valueAfterColon(line string) string {
	for _, sep := range []string{":", "："} {
		if i := strings.Index(line, sep); i >= 0 {
			return strings.TrimSpace(line[i+len(sep):])
		}
	}
	return ""
}

// fileEntry is one parsed ls row.
type fileEntry struct {
	Name     string `json:"name"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size_bytes,omitempty"`
	SizeText string `json:"size_text,omitempty"`
	Modified string `json:"modified,omitempty"`
	FileID   string `json:"file_id,omitempty"`
}

// parseLsTable parses the cmdtable output of `aliyunpan ls -l` / `ll`.
//
// Non-verbose rows look like:
//
//	| 1 | - | 2026-12-17 10:00:00 | folder/ |
//	| 2 | 1.2 MB | ... | a.zip |
//
// Verbose rows include file_id and raw size columns. We parse the pipe table
// defensively and keep raw size text for display.
func parseLsTable(out string) ([]fileEntry, int, int, string) {
	var entries []fileEntry
	fileCount, dirCount := 0, 0
	currentDir := ""
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimRight(rawLine, " \t\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "当前目录:") {
			currentDir = strings.TrimSpace(strings.TrimPrefix(trimmed, "当前目录:"))
			currentDir = strings.TrimSpace(strings.TrimPrefix(currentDir, "当前目录："))
			continue
		}
		if !strings.Contains(line, "|") {
			continue
		}
		cells := splitTableRow(line)
		if len(cells) < 4 {
			continue
		}
		// Header / separator rows.
		joined := strings.Join(cells, " ")
		if strings.Contains(joined, "文件(目录)") || strings.Contains(joined, "路径") || strings.Contains(joined, "file_id") {
			continue
		}
		if isSeparatorRow(cells) {
			continue
		}
		// Summary row: "总: ..." / "文件总数: N, 目录总数: M".
		if f, d, ok := parseSummary(joined); ok {
			fileCount, dirCount = f, d
			continue
		}
		entry, ok := parseLsRow(cells)
		if !ok {
			continue
		}
		if entry.IsDir {
			dirCount++
		} else {
			fileCount++
		}
		entries = append(entries, entry)
	}
	return entries, fileCount, dirCount, currentDir
}

func splitTableRow(line string) []string {
	// Strip leading/trailing pipes then split.
	s := strings.TrimSpace(line)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, strings.TrimSpace(p))
	}
	return out
}

func isSeparatorRow(cells []string) bool {
	for _, c := range cells {
		t := strings.ReplaceAll(c, "-", "")
		t = strings.ReplaceAll(t, ":", "")
		t = strings.ReplaceAll(t, " ", "")
		if t != "" {
			return false
		}
	}
	return true
}

func parseSummary(joined string) (files, dirs int, ok bool) {
	m := regexp.MustCompile(`文件总数[:：]\s*(\d+)\s*,\s*目录总数[:：]\s*(\d+)`).FindStringSubmatch(joined)
	if len(m) == 3 {
		files, _ = strconv.Atoi(m[1])
		dirs, _ = strconv.Atoi(m[2])
		return files, dirs, true
	}
	return 0, 0, false
}

// parseLsRow handles both 4-column (non-verbose) and 8-column (verbose) tables.
func parseLsRow(cells []string) (fileEntry, bool) {
	e := fileEntry{}
	// Verbose: #, file_id, size(human), sha1, size(raw), created, modified, name
	if len(cells) >= 8 && isIndexCell(cells[0]) {
		e.FileID = cells[1]
		e.SizeText = cells[2]
		e.Size = parseSizeBytes(cells[4])
		e.Modified = cells[6]
		e.Name = strings.TrimSuffix(cells[7], "/")
		e.IsDir = strings.HasSuffix(cells[7], "/") || cells[2] == "-"
		if e.Name == "" {
			return e, false
		}
		return e, true
	}
	// Non-verbose: #, size, modified, name
	if len(cells) >= 4 && isIndexCell(cells[0]) {
		e.SizeText = cells[1]
		e.Size = parseSizeBytes(cells[1])
		e.Modified = cells[2]
		name := cells[3]
		e.IsDir = strings.HasSuffix(name, "/") || cells[1] == "-"
		e.Name = strings.TrimSuffix(name, "/")
		if e.Name == "" {
			return e, false
		}
		return e, true
	}
	return e, false
}

func isIndexCell(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	_, err := strconv.Atoi(s)
	return err == nil
}

var sizePattern = regexp.MustCompile(`(?i)([\d.]+)\s*(B|KB|MB|GB|TB|K|M|G|T)?`)

// parseSizeBytes parses values like "1.23 MB", "1024", "-".
func parseSizeBytes(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return 0
	}
	m := sizePattern.FindStringSubmatch(s)
	if len(m) != 3 {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	mult := int64(1)
	switch strings.ToUpper(m[2]) {
	case "KB", "K":
		mult = 1 << 10
	case "MB", "M":
		mult = 1 << 20
	case "GB", "G":
		mult = 1 << 30
	case "TB", "T":
		mult = 1 << 40
	}
	return int64(v * float64(mult))
}

// shareRecord is one row from `sharew list`.
type shareRecord struct {
	Index      int    `json:"index"`
	ShareID    string `json:"share_id,omitempty"`
	URL        string `json:"url,omitempty"`
	Name       string `json:"name,omitempty"`
	Expiration string `json:"expiration,omitempty"`
	Status     string `json:"status,omitempty"`
	// Code is intentionally NOT parsed into audit or returned by default; the
	// list tool may include it only because the caller already owns the account
	// and explicitly asks. Per task, codes live in local results. We keep it
	// in the struct for the tool response but never log it.
	Code string `json:"code,omitempty"`
}

// parseShareList parses the `sharew list` table:
// #, SHARE_ID, 分享链接, 提取码, 文件名, 过期时间, 状态.
func parseShareList(out string) []shareRecord {
	var recs []shareRecord
	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimRight(rawLine, " \t\r")
		if !strings.Contains(line, "|") {
			continue
		}
		cells := splitTableRow(line)
		if len(cells) < 7 || !isIndexCell(cells[0]) {
			continue
		}
		if strings.Contains(strings.Join(cells, " "), "ShARE_ID") ||
			strings.Contains(strings.Join(cells, " "), "SHARE_ID") {
			continue
		}
		idx, _ := strconv.Atoi(cells[0])
		recs = append(recs, shareRecord{
			Index:      idx,
			ShareID:    cells[1],
			URL:        cells[2],
			Code:       cells[3],
			Name:       cells[4],
			Expiration: cells[5],
			Status:     cells[6],
		})
	}
	return recs
}

// shareCreateResult extracts URL + code from `share set -mode 1` output.
type shareCreateResult struct {
	URL  string
	Code string
}

var (
	shareURLRe = regexp.MustCompile(`https?://(?:www\.)?(?:alipan|aliyundrive)\.com/s/[A-Za-z0-9]+`)
	// 提取码：xxxx — the CLI prints "链接：... 提取码：xxxx" on one line.
	shareCodeRe = regexp.MustCompile(`提取码[:：]\s*([A-Za-z0-9]{4})`)
)

func parseShareCreate(out string) shareCreateResult {
	r := shareCreateResult{}
	if m := shareURLRe.FindString(out); m != "" {
		r.URL = m
	}
	if m := shareCodeRe.FindStringSubmatch(out); len(m) == 2 {
		r.Code = m[1]
	}
	return r
}

// uploadStats holds recursive upload counters parsed from CLI output.
type uploadStats struct {
	TotalBytes int64  `json:"total_bytes,omitempty"`
	TotalSize  string `json:"total_size_text,omitempty"`
	Failed     int    `json:"failed_files,omitempty"`
	Duration   string `json:"duration,omitempty"`
}

var (
	uploadEndRe  = regexp.MustCompile(`上传结束,\s*时间[:：]\s*([^,]+),\s*数据总量[:：]\s*([0-9.]+\s*[KMGTP]?B)`)
	failedLineRe = regexp.MustCompile(`以下文件上传失败`)
)

func parseUploadOutput(out string) uploadStats {
	st := uploadStats{}
	if m := uploadEndRe.FindStringSubmatch(out); len(m) == 3 {
		st.Duration = strings.TrimSpace(m[1])
		st.TotalSize = strings.TrimSpace(m[2])
		st.TotalBytes = parseSizeBytes(st.TotalSize)
	}
	if failedLineRe.MatchString(out) {
		// Count non-empty lines after the failure marker.
		idx := failedLineRe.FindStringIndex(out)
		if idx != nil {
			tail := out[idx[1]:]
			for _, ln := range strings.Split(tail, "\n") {
				ln = strings.TrimSpace(ln)
				if ln == "" {
					continue
				}
				if strings.Contains(ln, "失败") && !strings.Contains(ln, "以下") {
					continue
				}
				st.Failed++
			}
		}
	}
	return st
}

// countLocalTree walks a local directory and counts files + bytes. It is used
// to cross-check upload counts independently of CLI output.
