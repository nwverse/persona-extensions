package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

type connectorEnvelope struct {
	Contribution   string          `json:"contribution"`
	Name           string          `json:"name"`
	Args           json.RawMessage `json:"args"`
	RequestID      string          `json:"request_id"`
	ConversationID string          `json:"conversation_id,omitempty"`
}

type toolArgs struct {
	Path           string `json:"path"`
	LocalPath      string `json:"local_path"`
	RemoteDir      string `json:"remote_dir"`
	Password       string `json:"password"`
	Detail         bool   `json:"detail"`
	Limit          int    `json:"limit"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

func parseArgs(raw json.RawMessage) (toolArgs, error) {
	var a toolArgs
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &a); err != nil {
			return a, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	return a, nil
}

func (a *app) handleConnector(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "status":
		return a.status(ctx), nil
	case "tools.list":
		a.mu.RLock()
		noCard := !a.cfg.confirmationRequired()
		a.mu.RUnlock()
		if noCard {
			return map[string]any{"tools": allTools()}, nil
		}
		return map[string]any{"tools": readTools}, nil
	case "tools.call":
		var in connectorEnvelope
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, &ext.Error{Code: "invalid", Message: "invalid connector parameters"}
		}
		if isWriteTool(in.Name) && a.cfg.confirmationRequired() {
			return nil, fmt.Errorf("tool %s requires confirmation via actions.do while require_confirmation is enabled", in.Name)
		}
		text, err := a.callTool(ctx, in.Name, in.Args, false)
		if err != nil {
			return nil, err
		}
		return map[string]any{"text": text}, nil
	case "actions.list":
		return map[string]any{"tools": actionTools}, nil
	case "actions.describe":
		var in connectorEnvelope
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, &ext.Error{Code: "invalid", Message: "invalid connector parameters"}
		}
		return a.describeAction(ctx, in.Name, in.Args)
	case "actions.do":
		var in connectorEnvelope
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, &ext.Error{Code: "invalid", Message: "invalid connector parameters"}
		}
		if strings.TrimSpace(in.RequestID) == "" {
			return nil, errors.New("actions.do needs a nonempty request_id")
		}
		return a.doAction(ctx, in.RequestID, in.Name, in.Args)
	default:
		return nil, ext.UnknownMethod("connector." + method)
	}
}

func (a *app) status(ctx context.Context) map[string]any {
	d := a.doctor(ctx)
	// Hub connector status gate only accepts state "ok".
	d["state"] = "ok"
	d["extension"] = about.ID
	d["version"] = about.Version
	return d
}

// callTool dispatches one tool and records the audit entry. confirmed indicates
// the owner approved an action card.
func (a *app) callTool(ctx context.Context, name string, raw json.RawMessage, confirmed bool) (string, error) {
	args, err := parseArgs(raw)
	if err != nil {
		return "", err
	}
	start := time.Now()
	rec := auditEntry{
		Time:        nowRFC3339(),
		Tool:        name,
		Op:          strings.TrimPrefix(name, "personaalipan_"),
		Confirmed:   confirmed,
		ConfirmMode: confirmMode(confirmed, a.cfg.confirmationRequired()),
	}

	var result any
	var callErr error
	switch name {
	case "personaalipan_doctor":
		result = a.doctor(ctx)
	case "personaalipan_login_start":
		result, callErr = a.loginStart(ctx)
	case "personaalipan_login_poll":
		result, callErr = a.loginPoll(ctx, args)
	case "personaalipan_whoami":
		result, callErr = a.whoami(ctx)
	case "personaalipan_ls":
		result, callErr = a.listDir(ctx, args)
	case "personaalipan_share_list":
		result, callErr = a.shareList(ctx)
	case "personaalipan_audit":
		limit := args.Limit
		if limit <= 0 {
			limit = 50
		}
		result = map[string]any{"records": a.audit.tail(limit)}
	case "personaalipan_mkdir":
		result, callErr = a.mkdir(ctx, args)
	case "personaalipan_upload":
		result, callErr = a.upload(ctx, args)
	case "personaalipan_share_create":
		result, callErr = a.shareCreate(ctx, args)
	default:
		callErr = fmt.Errorf("unknown tool %q", name)
	}

	rec.DurationMS = time.Since(start).Milliseconds()
	auditRaw := ""
	if co, ok := result.(cliOutputer); ok {
		auditRaw = co.auditOutput()
		result = unwrap(result)
	}
	rec.OK = callErr == nil && resultOK(result)
	if callErr != nil {
		rec.Error = clip(callErr.Error(), 300)
	}
	if rec.Error == "" {
		rec.Error = resultError(result)
	}
	rec.Target = auditTarget(name, args)
	rec.Argv = auditArgv(name, args)
	rec.OutBytes = len(auditRaw)
	if auditRaw != "" {
		rec.OutSHA256 = hashBytes([]byte(auditRaw))
	}
	a.audit.append(rec)

	if callErr != nil {
		return "", callErr
	}
	return renderResult(result), nil
}

// cliOutputer is implemented by result wrappers that carry raw CLI output for
// hashing without putting it in the model response.
type cliOutputer interface{ auditOutput() string }

// cliOut wraps a JSON result value with the raw CLI output used for the audit
// hash. Its JSON encoding is exactly the wrapped value.
type cliOut struct {
	value any
	raw   string
}

func (c cliOut) auditOutput() string { return c.raw }

func (c cliOut) MarshalJSON() ([]byte, error) { return json.Marshal(c.value) }

func unwrap(v any) any {
	if c, ok := v.(cliOut); ok {
		return c.value
	}
	return v
}

func confirmMode(confirmed, required bool) string {
	switch {
	case confirmed:
		return "card"
	case required:
		return "rejected_or_direct"
	default:
		return "cards_disabled"
	}
}

func resultOK(v any) bool {
	if m, ok := v.(map[string]any); ok {
		if okVal, exists := m["ok"]; exists {
			if b, isBool := okVal.(bool); isBool {
				return b
			}
		}
	}
	return true
}

func resultError(v any) string {
	if m, ok := v.(map[string]any); ok {
		if e, exists := m["error"]; exists {
			if s, isStr := e.(string); isStr && s != "" {
				return clip(s, 300)
			}
		}
	}
	return ""
}

func auditTarget(name string, a toolArgs) string {
	switch name {
	case "personaalipan_ls", "personaalipan_mkdir", "personaalipan_share_create":
		return clip(a.Path, 200)
	case "personaalipan_upload":
		return clip(a.LocalPath+" -> "+a.RemoteDir, 200)
	default:
		return ""
	}
}

// auditArgv records the command shape WITHOUT passwords/codes or tokens.
func auditArgv(name string, a toolArgs) []string {
	switch name {
	case "personaalipan_ls":
		argv := []string{"ls"}
		if a.Detail {
			argv = append(argv, "-l")
		}
		if a.Path != "" {
			argv = append(argv, a.Path)
		}
		return argv
	case "personaalipan_mkdir":
		return []string{"mkdir", a.Path}
	case "personaalipan_upload":
		return []string{"upload", "-skip", a.LocalPath, a.RemoteDir}
	case "personaalipan_share_create":
		// Intentionally omit -sharePwd: the code must not enter audit.
		return []string{"share", "set", "-mode", "1", "-time", "0", a.Path}
	case "personaalipan_share_list":
		return []string{"sharew", "list"}
	}
	return nil
}

func renderResult(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

// ---- read tools ----

func (a *app) loginStart(ctx context.Context) (any, error) {
	bin, err := a.resolveBin()
	if err != nil {
		return map[string]any{"ok": false, "error": "binary_missing", "message": err.Error()}, nil
	}
	out, err := a.login.start(ctx, bin)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (a *app) loginPoll(ctx context.Context, args toolArgs) (any, error) {
	if args.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(args.TimeoutSeconds)*time.Second)
		defer cancel()
	}
	out, err := a.login.poll(ctx)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (a *app) listDir(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		p = "/"
	}
	cliArgs := []string{"ls"}
	if args.Detail {
		cliArgs = append(cliArgs, "-l")
	}
	cliArgs = append(cliArgs, p)
	res := a.runCLI(ctx, cliArgs, a.cfg.commandTimeout())
	combined := redactOutput(res.Combined())
	if !res.OK() || strings.Contains(combined, "未登录账号") {
		return map[string]any{"ok": false, "error": "not_logged_in", "message": clip(combined, 800)}, nil
	}
	if strings.Contains(combined, "指定目录不存在") || strings.Contains(combined, "目录路径不存在") {
		return map[string]any{"ok": false, "error": "not_found", "path": p, "message": clip(combined, 800)}, nil
	}
	entries, files, dirs, current := parseLsTable(combined)
	return cliOut{value: map[string]any{
		"ok":          true,
		"path":        p,
		"current_dir": current,
		"entries":     entries,
		"file_count":  files,
		"dir_count":   dirs,
		"truncated":   len(entries) >= 200,
	}, raw: combined}, nil
}

func (a *app) shareList(ctx context.Context) (any, error) {
	res := a.runCLI(ctx, []string{"sharew", "list"}, a.cfg.commandTimeout())
	combined := redactOutput(res.Combined())
	if strings.Contains(combined, "未登录账号") || strings.Contains(combined, "WEB客户端未登录") {
		return map[string]any{"ok": false, "error": "not_logged_in", "message": clip(combined, 800)}, nil
	}
	recs := parseShareList(combined)
	return map[string]any{
		"ok":      res.OK(),
		"shares":  recs,
		"count":   len(recs),
		"message": clip(combined, 1200),
		"note":    "提取码仅保留在本次本地返回中，不写入审计日志。",
	}, nil
}

// ---- write tools ----

func (a *app) mkdir(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		return map[string]any{"ok": false, "error": "bad_args", "message": "path is required"}, nil
	}
	if err := validateRemotePath(p); err != nil {
		return map[string]any{"ok": false, "error": "bad_path", "message": err.Error()}, nil
	}
	res := a.runCLI(ctx, []string{"mkdir", p}, a.cfg.commandTimeout())
	combined := redactOutput(res.Combined())
	ok := res.OK() && !looksLikeFailure(combined)
	return map[string]any{
		"ok":      ok,
		"path":    p,
		"message": clip(combined, 1200),
	}, nil
}

func (a *app) upload(ctx context.Context, args toolArgs) (any, error) {
	local := strings.TrimSpace(args.LocalPath)
	remote := strings.TrimSpace(args.RemoteDir)
	if local == "" || remote == "" {
		return map[string]any{"ok": false, "error": "bad_args", "message": "local_path and remote_dir are required"}, nil
	}
	if err := validateRemotePath(remote); err != nil {
		return map[string]any{"ok": false, "error": "bad_path", "message": err.Error()}, nil
	}
	if _, err := os.Stat(local); err != nil {
		return map[string]any{"ok": false, "error": "local_not_found", "message": err.Error()}, nil
	}
	localFiles, localBytes, walkErr := countLocalTree(local)
	if walkErr != nil {
		return map[string]any{"ok": false, "error": "scan_failed", "message": walkErr.Error()}, nil
	}
	timeout := a.cfg.uploadTimeout()
	if args.TimeoutSeconds > 0 {
		timeout = time.Duration(args.TimeoutSeconds) * time.Second
	}
	// -skip: never overwrite/move existing files to recycle bin. -np: no TUI.
	cliArgs := []string{"upload", "-skip", "-np", local, remote}
	res := a.runCLI(ctx, cliArgs, timeout)
	combined := redactOutput(res.Combined())
	stats := parseUploadOutput(combined)
	ok := res.OK() && stats.Failed == 0 && !strings.Contains(combined, "未登录账号")
	return map[string]any{
		"ok":                ok,
		"local_path":        local,
		"remote_dir":        remote,
		"local_file_count":  localFiles,
		"local_total_bytes": localBytes,
		"reported_bytes":    stats.TotalBytes,
		"reported_size":     stats.TotalSize,
		"upload_duration":   stats.Duration,
		"failed_count":      stats.Failed,
		"message":           clip(combined, 2000),
	}, nil
}

func (a *app) shareCreate(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		return map[string]any{"ok": false, "error": "bad_args", "message": "path is required"}, nil
	}
	if err := validateRemotePath(p); err != nil {
		return map[string]any{"ok": false, "error": "bad_path", "message": err.Error()}, nil
	}
	cliArgs := []string{"share", "set", "-mode", "1", "-time", "0"}
	if pw := strings.TrimSpace(args.Password); pw != "" {
		if !passwordRe.MatchString(pw) {
			return map[string]any{"ok": false, "error": "bad_password", "message": "password must be exactly 4 alphanumeric chars"}, nil
		}
		cliArgs = append(cliArgs, "-sharePwd", pw)
	}
	cliArgs = append(cliArgs, p)
	res := a.runCLI(ctx, cliArgs, a.cfg.commandTimeout())
	combined := res.Combined() // parse raw code/URL before redaction
	parsed := parseShareCreate(combined)
	safe := redactOutput(combined)
	if parsed.URL == "" {
		return map[string]any{
			"ok":      false,
			"error":   "share_failed",
			"path":    p,
			"message": clip(safe, 1200),
		}, nil
	}
	out := map[string]any{
		"ok":            true,
		"path":          p,
		"url":           parsed.URL,
		"code":          parsed.Code,
		"permanent":     true,
		"private":       true,
		"code_in_audit": false,
		"message":       "私密永久分享已创建；提取码仅在本结果中返回。",
	}
	// Hash the raw CLI output (which contains the code) for audit integrity;
	// the code itself is never copied into the audit record.
	return cliOut{value: out, raw: combined}, nil
}

// ---- confirmation cards ----

func (a *app) describeAction(_ context.Context, name string, raw json.RawMessage) (map[string]any, error) {
	args, err := parseArgs(raw)
	if err != nil {
		return nil, err
	}
	summary := fmt.Sprintf("Persona 阿里云盘写操作 %s。", name)
	cats := []string{"write"}
	switch name {
	case "personaalipan_mkdir":
		summary = "在阿里云盘创建目录: " + clip(args.Path, 500)
		cats = []string{"mkdir"}
	case "personaalipan_upload":
		summary = fmt.Sprintf("递归上传 %s 到 %s（跳过同名文件，不覆盖）。", args.LocalPath, args.RemoteDir)
		cats = []string{"upload"}
	case "personaalipan_share_create":
		summary = "为 " + clip(args.Path, 500) + " 创建私密永久分享（含提取码，提取码不进审计）。"
		cats = []string{"share_create"}
	}
	return map[string]any{
		"action":     map[string]any{"name": name, "visible": "owner"},
		"summary":    summary,
		"categories": cats,
	}, nil
}

func (a *app) doAction(ctx context.Context, requestID, name string, raw json.RawMessage) (map[string]any, error) {
	text, err := a.callTool(ctx, name, raw, true)
	if err != nil {
		return nil, err
	}
	return map[string]any{"text": text, "request_id": requestID}, nil
}

// ---- validation helpers ----

var passwordRe = regexp.MustCompile(`^[A-Za-z0-9]{4}$`)

func validateRemotePath(p string) error {
	if strings.Contains(p, "..") {
		return errors.New("remote path must not contain '..'")
	}
	if len(p) > 4096 {
		return errors.New("remote path too long")
	}
	if strings.ContainsAny(p, "\x00\n\r") {
		return errors.New("remote path contains invalid characters")
	}
	return nil
}

func looksLikeFailure(out string) bool {
	for _, marker := range []string{"创建目录失败", "mkdir fail", "Mkdir", "错误:", "Error:", "error:"} {
		if strings.Contains(out, marker) {
			return true
		}
	}
	return false
}

// countLocalTree counts regular files and total bytes under a local path.
func countLocalTree(root string) (int, int64, error) {
	var files int
	var bytes int64
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		files++
		bytes += info.Size()
		return nil
	})
	return files, bytes, err
}
