package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// resolvedBin resolves the configured aliyunpan binary once per call set.
func (a *app) resolveBin() (string, error) {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	bin, err := a.runner.Look(cfg.AlipanPath)
	if err != nil {
		return "", fmt.Errorf("aliyunpan binary not found: install it and/or set alipan_path")
	}
	return bin, nil
}

// runCLI executes one aliyunpan command with the private config dir.
func (a *app) runCLI(ctx context.Context, args []string, timeout time.Duration) cliResult {
	bin, err := a.resolveBin()
	if err != nil {
		return cliResult{ExitCode: -1, Stderr: err.Error()}
	}
	cfgDir := a.configDir()
	_ = ensurePrivateDir(cfgDir)
	res := a.runner.Run(ctx, bin, cfgDir, args, timeout, "")
	return res
}

// doctor reports binary and login health without touching network mutation.
func (a *app) doctor(ctx context.Context) map[string]any {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	out := map[string]any{
		"extension": about.ID,
		"version":   about.Version,
	}
	// Direct official-token login is the primary path and does not need the
	// CLI binary.
	if st, err := (&tokenStore{path: a.dataPath("official-token.json")}).load(); err == nil && st.AccessToken != "" {
		out["official_login"] = true
		out["logged_in"] = true
		out["account"] = firstNonEmpty(st.Nickname, st.UserName)
		out["state"] = "ready"
		out["ok"] = true
	} else {
		out["official_login"] = false
	}

	bin, err := a.runner.Look(cfg.AlipanPath)
	if err != nil {
		out["binary_found"] = false
		if out["logged_in"] != true {
			out["ok"] = true
			out["state"] = "binary_missing"
			out["message"] = "登录不需要 aliyunpan；但文件操作需要。安装方法（Linux amd64）：" +
				"curl -L -o /tmp/aliyunpan.zip https://github.com/tickstep/aliyunpan/releases/download/v0.4.0/aliyunpan-v0.4.0-linux-amd64.zip " +
				"&& unzip -o /tmp/aliyunpan.zip -d /tmp/ap && install -m 0755 /tmp/ap/aliyunpan-v0.4.0-linux-amd64/aliyunpan ~/.local/bin/aliyunpan"
		} else {
			out["message"] = "已通过官方直连登录；文件操作需要 aliyunpan 二进制但当前未找到。"
		}
		return out
	}
	out["binary_found"] = true
	out["binary_path"] = bin
	if v := a.cliVersion(ctx, bin); v != "" {
		out["binary_version"] = v
	}
	// Fallback: login state from the CLI config file.
	if out["logged_in"] != true {
		nick, _ := readActiveNickname(a.configDir())
		if nick != "" {
			out["logged_in"] = true
			out["account"] = nick
			out["state"] = "ready"
			out["ok"] = true
		} else {
			out["logged_in"] = false
			out["state"] = "logged_out"
			out["ok"] = true
			out["message"] = "未登录，请调用 personaalipan_login_start 用阿里云盘 App 扫码（官方直连）。"
		}
	} else {
		out["state"] = "ready"
		out["ok"] = true
	}
	return out
}

// cliVersion runs `aliyunpan -v` and extracts the version token.
func (a *app) cliVersion(ctx context.Context, bin string) string {
	cfgDir := a.configDir()
	res := a.runner.Run(ctx, bin, cfgDir, []string{"-v"}, 15*time.Second, "")
	combined := res.Combined()
	for _, line := range strings.Split(combined, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToLower(line), "version:") {
			return strings.TrimSpace(strings.TrimPrefix(strings.ToLower(line), "version:"))
		}
		if strings.HasPrefix(line, "v0.") || strings.HasPrefix(line, "v1.") {
			return line
		}
	}
	// Some builds print "VERSION: v0.4.0".
	if i := strings.Index(combined, "v0."); i >= 0 {
		j := i
		for j < len(combined) && (isVersionChar(combined[j])) {
			j++
		}
		return combined[i:j]
	}
	return ""
}

func isVersionChar(b byte) bool {
	return b >= '0' && b <= '9' || b == '.' || b == '-' || b == 'a' || b == 'b' || b == 'r' || b == 'c'
}

// whoami returns the active account nickname/user id.
func (a *app) whoami(ctx context.Context) (map[string]any, error) {
	res := a.runCLI(ctx, []string{"who"}, a.cfg.commandTimeout())
	combined := redactOutput(res.Combined())
	if !res.OK() {
		return map[string]any{"ok": false, "error": "who_failed", "message": clip(combined, 800)}, nil
	}
	nick, uid := parseWho(combined)
	out := map[string]any{"ok": true}
	if nick != "" {
		out["nickname"] = nick
	}
	if uid != "" {
		out["user_id"] = uid
	}
	if nick == "" && uid == "" {
		// Fall back to config file.
		if n, _ := readActiveNickname(a.configDir()); n != "" {
			out["nickname"] = n
		}
		out["raw"] = clip(combined, 1200)
	}
	return out, nil
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…[truncated]"
}
