package main

import (
	"context"
	"crypto/rand"
	"strings"
)

// Native official-web-API implementations of the read/write tools. These do
// not invoke the aliyunpan CLI and never contact tickstep.

func (a *app) nativeWhoami(ctx context.Context) (any, error) {
	u, err := a.web.getUserInfo(ctx)
	if err != nil {
		return map[string]any{"ok": false, "error": "whoami_failed", "message": clip(err.Error(), 500)}, nil
	}
	return map[string]any{
		"ok":       true,
		"nickname": firstNonEmpty(u.NickName, u.UserName),
		"user_id":  u.UserID,
		"drive_id": u.DefaultDriveID,
		"source":   "official_web_api",
	}, nil
}

func (a *app) nativeList(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		p = "/"
	}
	rec, err := a.web.token(ctx)
	if err != nil {
		return map[string]any{"ok": false, "error": "not_logged_in", "message": err.Error()}, nil
	}
	driveID := rec.DefaultDrive
	if strings.TrimSpace(driveID) == "" {
		if u, uerr := a.web.getUserInfo(ctx); uerr == nil {
			driveID = u.DefaultDriveID
		}
	}
	_, parentID, _, err := a.web.resolvePath(ctx, driveID, p)
	if err != nil {
		return map[string]any{"ok": false, "error": "not_found", "path": p, "message": err.Error()}, nil
	}
	files, marker, err := a.web.listDir(ctx, driveID, parentID, 200)
	if err != nil {
		return map[string]any{"ok": false, "error": "list_failed", "message": clip(err.Error(), 500)}, nil
	}
	entries := make([]fileEntry, 0, len(files))
	fileCount, dirCount := 0, 0
	for _, f := range files {
		isDir := f.Type == "folder"
		e := fileEntry{
			Name:     f.Name,
			IsDir:    isDir,
			Size:     f.Size,
			Modified: f.UpdatedAt,
			FileID:   f.FileID,
		}
		entries = append(entries, e)
		if isDir {
			dirCount++
		} else {
			fileCount++
		}
	}
	return map[string]any{
		"ok":          true,
		"path":        p,
		"entries":     entries,
		"file_count":  fileCount,
		"dir_count":   dirCount,
		"next_marker": marker,
		"source":      "official_web_api",
	}, nil
}

func (a *app) nativeMkdir(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		return map[string]any{"ok": false, "error": "bad_args", "message": "path is required"}, nil
	}
	if err := validateRemotePath(p); err != nil {
		return map[string]any{"ok": false, "error": "bad_path", "message": err.Error()}, nil
	}
	id, err := a.web.mkdirPath(ctx, "", p)
	if err != nil {
		return map[string]any{"ok": false, "error": "mkdir_failed", "path": p, "message": clip(err.Error(), 600)}, nil
	}
	return map[string]any{"ok": true, "path": p, "file_id": id, "source": "official_web_api"}, nil
}

func (a *app) nativeShareCreate(ctx context.Context, args toolArgs) (any, error) {
	p := strings.TrimSpace(args.Path)
	if p == "" {
		return map[string]any{"ok": false, "error": "bad_args", "message": "path is required"}, nil
	}
	if err := validateRemotePath(p); err != nil {
		return map[string]any{"ok": false, "error": "bad_path", "message": err.Error()}, nil
	}
	code := strings.TrimSpace(args.Password)
	if code == "" {
		var err error
		code, err = randomShareCode()
		if err != nil {
			return map[string]any{"ok": false, "error": "code_gen_failed", "message": err.Error()}, nil
		}
	}
	if !passwordRe.MatchString(code) {
		return map[string]any{"ok": false, "error": "bad_password", "message": "password must be exactly 4 alphanumeric chars"}, nil
	}
	rec, err := a.web.token(ctx)
	if err != nil {
		return map[string]any{"ok": false, "error": "not_logged_in", "message": err.Error()}, nil
	}
	// Resolve the shared path to a file id.
	_, fileID, driveID, err := a.web.resolvePath(ctx, rec.DefaultDrive, p)
	if err != nil {
		return map[string]any{"ok": false, "error": "not_found", "path": p, "message": err.Error()}, nil
	}
	// Prefer the formal Open Platform route when its app credentials and
	// OAuth token are available; it is the route that permits permanent
	// password shares and is not behind the web-protocol client gate.
	if a.open != nil && a.open.configured() {
		if _, oerr := a.open.loadToken(); oerr == nil {
			oc, oerr := a.open.createShare(ctx, driveID, []string{fileID}, code)
			if oerr == nil && oc != nil {
				return map[string]any{
					"ok": true, "path": p, "url": oc.ShareURL,
					"code":      firstNonEmpty(oc.SharePwd, code),
					"permanent": oc.Expiration == "" || oc.Expiration == "0001-01-01T00:00:00Z",
					"private":   true, "code_in_audit": false,
					"share_id": oc.ShareID, "source": "open_platform",
					"message": "已通过阿里云盘开放平台创建私密分享；提取码仅在本结果中返回。",
				}, nil
			}
			// Fall through to the web route and its structured gate only for
			// non-auth errors; an open-platform token failure is reported.
			if oerr != nil {
				msg := clip(oerr.Error(), 600)
				return map[string]any{"ok": false, "error": "open_share_failed", "path": p, "message": msg}, nil
			}
		}
	}

	created, err := a.web.createPrivatePermanentShare(ctx, driveID, []string{fileID}, code)
	if err != nil {
		msg := clip(err.Error(), 600)
		if isShareClientGate(msg) {
			// Live account finding (2026-12): the web /adrive/v2/share_link/create
			// path answers every non-official-client fingerprint with
			// 403 Forbidden "请升级至最新版本使用此功能" (istio gateway, deskgray
			// canary). Token scope (SHARE.ALL), secp256k1 session, device/cna
			// cookie binding and HTTP/2 headers were all ruled out; the same
			// token passes share_link/list and check_available. Do not retry
			// with more header variants.
			return map[string]any{
				"ok": false, "error": "share_client_gate", "path": p,
				"message": "阿里云盘服务端拦截了第三方网页协议的私密分享创建（403 请升级至最新版本）；这是阿里对非官方客户端的版本/风控门，不是令牌或参数问题。",
				"next":    "请在官方阿里云盘 App/网页手动创建该私密永久分享，或改用阿里开放平台 OAuth 凭据后再由扩展创建；不要反复重试本接口。",
				"detail":  msg,
			}, nil
		}
		return map[string]any{"ok": false, "error": "share_failed", "path": p, "message": msg}, nil
	}
	url := firstNonEmpty(created.ShareURL, "")
	if url == "" {
		return map[string]any{"ok": false, "error": "share_failed", "path": p, "message": "share created but no url returned"}, nil
	}
	return map[string]any{
		"ok":            true,
		"path":          p,
		"url":           url,
		"code":          firstNonEmpty(created.SharePwd, code),
		"permanent":     true,
		"private":       true,
		"code_in_audit": false,
		"share_id":      created.ShareID,
		"source":        "official_web_api",
		"message":       "私密永久分享已创建；提取码仅在本结果中返回。",
	}, nil
}

func (a *app) nativeShareList(ctx context.Context) (any, error) {
	rec, err := a.web.token(ctx)
	if err != nil {
		return map[string]any{"ok": false, "error": "not_logged_in", "message": err.Error()}, nil
	}
	items, err := a.web.listShares(ctx, rec.UserID)
	if err != nil {
		return map[string]any{"ok": false, "error": "share_list_failed", "message": clip(err.Error(), 600)}, nil
	}
	recs := make([]shareRecord, 0, len(items))
	for i, it := range items {
		recs = append(recs, shareRecord{
			Index:      i + 1,
			ShareID:    it.ShareID,
			URL:        it.ShareURL,
			Code:       it.SharePwd,
			Name:       it.ShareName,
			Expiration: firstNonEmpty(it.Expiration, "永久有效"),
			Status:     it.Status,
		})
	}
	return map[string]any{
		"ok":     true,
		"shares": recs,
		"count":  len(recs),
		"source": "official_web_api",
		"note":   "提取码仅保留在本次本地返回中，不写入审计日志。",
	}, nil
}

// nativeUpload lives in webapi_upload.go (chunked recursive upload).

// randomShareCode generates a 4-char code from the upstream charset.
func randomShareCode() (string, error) {
	const charset = "abcdefghijklmnopqrstuvwxyz1234567890"
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, 4)
	for i, v := range b {
		out[i] = charset[int(v)%len(charset)]
	}
	return string(out), nil
}
