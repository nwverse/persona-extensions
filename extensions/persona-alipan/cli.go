package main

import (
	"context"
	"time"
)

// doctor reports native official-API login health. The native backend has no
// runtime dependency on the aliyunpan CLI or any third-party relay.
func (a *app) doctor(_ context.Context) map[string]any {
	out := map[string]any{
		"extension":    about.ID,
		"version":      about.Version,
		"backend":      "official_web_api",
		"cli_required": false,
		"third_party":  "none",
	}
	if rec, err := (&tokenStore{path: a.dataPath("official-token.json")}).loadWeb(); err == nil && rec.AccessToken != "" {
		out["logged_in"] = true
		out["account"] = firstNonEmpty(rec.Nickname, rec.UserName)
		out["state"] = "ready"
		out["ok"] = true
		if !rec.ExpireAt.IsZero() {
			out["token_expires_at"] = rec.ExpireAt.Format(time.RFC3339)
		}
		return out
	}
	out["logged_in"] = false
	out["state"] = "logged_out"
	out["ok"] = true
	out["message"] = "未登录，请调用 personaalipan_login_start 用阿里云盘 App 扫码（官方直连，仅一步）。"
	return out
}
