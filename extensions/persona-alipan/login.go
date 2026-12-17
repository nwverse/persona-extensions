package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

// Login statuses returned by personaalipan_login_poll.
const (
	loginIdle       = "idle"
	loginStarting   = "starting"
	loginWaiting    = "waiting_scan"
	loginScanned    = "scanned"
	loginConfirming = "confirming"
	loginSuccess    = "success"
	loginFailed     = "failed"
	loginExpired    = "expired"
	loginCanceled   = "canceled"
)

// authorizeURLRe captures the openapi authorize URL the CLI prints.
var authorizeURLRe = regexp.MustCompile(`https://openapi\.alipan\.com/oauth/authorize\?[^\s]+`)

// ticketRe extracts the relay ticket id from the authorize URL. The
// redirect_uri is percent-encoded, so the slashes appear as %2F:
// ...%2Fopenapi%2F<32hex>%2Fauth2.
var ticketRe = regexp.MustCompile(`openapi(?:%2F|/)([0-9a-fA-F]{32})(?:%2F|/)auth2?`)

// loginProc is the running `aliyunpan login` process.
type loginProc struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	output *outputRing
}

type loginStarter interface {
	Start(bin, configDir string) (*loginProc, error)
}

type execLoginStarter struct{}

// loginEnv builds the environment for `aliyunpan login`. It deliberately does
// NOT set ALIYUNPAN_NONE_OPENAPI: that flag also switches the upstream login
// callback from the current /auth2 flow to the legacy /auth flow
// (internal/command/login.go RunLogin), which fails token exchange after the
// owner confirms. The flag is only needed for the hidden `sharew list` command,
// and is injected per-invocation by the generic runner instead.
func loginEnv(configDir string) []string {
	return append(os.Environ(),
		"ALIYUNPAN_CONFIG_DIR="+configDir,
		"NO_COLOR=1",
	)
}

func (execLoginStarter) Start(bin, configDir string) (*loginProc, error) {
	cmd := exec.Command(bin, "login")
	cmd.Env = loginEnv(configDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	// stderr merged into stdout so the URL and failure reason are observable.
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out := newOutputRing(16 << 10)
	go func() { _, _ = io.Copy(out, stdout) }()
	return &loginProc{cmd: cmd, stdin: stdin, stdout: stdout, output: out}, nil
}

// outputRing is a bounded goroutine-safe byte buffer for a long-lived CLI's
// combined output. The login process stays alive for minutes while the owner
// scans, so its pipe must be drained continuously.
type outputRing struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newOutputRing(max int) *outputRing { return &outputRing{max: max} }

func (r *outputRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = r.buf[len(r.buf)-r.max:]
	}
	return len(p), nil
}

func (r *outputRing) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}

// waitForURL polls the ring until the authorize URL appears or the deadline.
func waitForURL(ring *outputRing, deadline time.Duration) (string, string, error) {
	start := time.Now()
	for time.Since(start) < deadline {
		raw := ring.String()
		if m := authorizeURLRe.FindString(raw); m != "" {
			return m, raw, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", ring.String(), fmt.Errorf("timeout waiting for login URL")
}

// loginSession owns the single in-flight login.
type loginSession struct {
	mu sync.Mutex

	starter loginStarter
	qr      qrStatusClient
	now     func() time.Time
	dirFn   func() string // config dir
	qrDirFn func() string

	status       string
	ticketID     string
	authorizeURL string
	qrPath       string
	message      string
	nickname     string
	startedAt    time.Time
	enterSent    bool
	confirmAt    time.Time
	proc         *loginProc
	procDone     chan error
}

func newLoginSession(dataDir string, runner cliRunner, now func() time.Time) *loginSession {
	_ = runner
	if now == nil {
		now = time.Now
	}
	return &loginSession{
		starter:   execLoginStarter{},
		qr:        newTickstepClient(),
		now:       now,
		dirFn:     func() string { return filepath.Join(dataDir, "aliyunpan-config") },
		qrDirFn:   func() string { return filepath.Join(dataDir, "qrcode") },
		status:    loginIdle,
		startedAt: now(),
	}
}

// resetLocked kills any previous process and returns the session to idle.
// Caller holds mu.
func (s *loginSession) resetLocked() {
	if s.proc != nil {
		_ = s.proc.stdin.Close()
		_ = s.proc.cmd.Process.Kill()
		_ = s.proc.cmd.Wait()
	}
	s.proc = nil
	s.procDone = nil
	s.ticketID = ""
	s.authorizeURL = ""
	s.qrPath = ""
	s.message = ""
	s.nickname = ""
	s.enterSent = false
	s.confirmAt = time.Time{}
	s.status = loginIdle
}

// start launches the CLI login and waits for it to print the authorize URL.
func (s *loginSession) start(ctx context.Context, bin string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resetLocked()

	configDir := s.dirFn()
	if err := ensurePrivateDir(configDir); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}
	qrDir := s.qrDirFn()
	if err := ensurePrivateDir(qrDir); err != nil {
		return nil, fmt.Errorf("create qrcode dir: %w", err)
	}

	proc, err := s.starter.Start(bin, configDir)
	if err != nil {
		s.status = loginFailed
		s.message = "cannot start aliyunpan login: " + err.Error()
		return s.snapshotLocked(), nil
	}
	s.proc = proc
	s.status = loginStarting
	s.startedAt = s.now()
	s.procDone = make(chan error, 1)
	go func() {
		s.procDone <- proc.cmd.Wait()
	}()

	// The ring is drained continuously by the starter's goroutine; wait for the
	// authorize URL to appear.
	url, raw, err := waitForURL(proc.output, 30*time.Second)
	if err != nil {
		s.failLocked("login process did not print an authorize URL: " + clip(redactOutput(raw), 400))
		return s.snapshotLocked(), nil
	}
	s.authorizeURL = url
	if m := ticketRe.FindStringSubmatch(url); len(m) == 2 {
		s.ticketID = m[1]
	}
	if s.ticketID == "" {
		// Last resort: scan combined raw output.
		if m := ticketRe.FindStringSubmatch(raw); len(m) == 2 {
			s.ticketID = m[1]
		}
	}
	if s.ticketID == "" {
		s.failLocked("could not parse login ticket from CLI output")
		return s.snapshotLocked(), nil
	}

	// Fetch the official QR PNG (the same image the upstream web page shows).
	qrPath, qrErr := s.saveOfficialQR(ctx, qrDir, s.ticketID)
	if qrErr != nil {
		// Fallback: encode the authorize URL ourselves. The browser URL is
		// still usable; the official image is preferred because the Alipan app
		// scans the relay QR payload.
		qrPath, qrErr = s.saveFallbackQR(qrDir, url)
		if qrErr != nil {
			s.failLocked("could not build QR image: " + qrErr.Error())
			return s.snapshotLocked(), nil
		}
	}
	s.qrPath = qrPath
	s.status = loginWaiting
	s.message = "请用阿里云盘 App 扫描二维码并在手机上确认授权；二维码约 5 分钟有效。"
	return s.snapshotLocked(), nil
}

func (s *loginSession) saveOfficialQR(ctx context.Context, qrDir, ticketID string) (string, error) {
	dataURI, err := s.qr.ImageDataURI(ctx, ticketID)
	if err != nil {
		return "", err
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURI, prefix) {
		return "", fmt.Errorf("unexpected QR image payload")
	}
	png, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURI, prefix))
	if err != nil {
		return "", err
	}
	path := filepath.Join(qrDir, "login-"+time.Now().Format("20060102-150405")+".png")
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

func (s *loginSession) saveFallbackQR(qrDir, content string) (string, error) {
	var png []byte
	var err error
	png, err = qrcode.Encode(content, qrcode.Medium, 256)
	if err != nil {
		return "", err
	}
	path := filepath.Join(qrDir, "login-url-"+time.Now().Format("20060102-150405")+".png")
	if err := os.WriteFile(path, png, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

// poll checks relay status and drives the CLI past its Enter prompt once the
// owner has confirmed the scan.
func (s *loginSession) poll(ctx context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch s.status {
	case loginSuccess, loginFailed, loginExpired, loginCanceled, loginIdle:
		return s.snapshotLocked(), nil
	case loginStarting:
		return s.snapshotLocked(), nil
	}

	if s.ticketID == "" {
		return s.snapshotLocked(), nil
	}
	st, err := s.qr.Status(ctx, s.ticketID)
	if err != nil {
		// Transient relay error: report current status without failing.
		s.message = "登录状态查询暂时失败，将在下次轮询重试: " + err.Error()
		return s.snapshotLocked(), nil
	}
	switch st {
	case "CONFIRMED":
		if !s.enterSent {
			// The upstream flow performs an OpenAPI authorization and, in some
			// accounts, a second web-side confirmation. Wait a couple of
			// seconds after the relay reports CONFIRMED before releasing the
			// CLI's Enter prompt, so the token endpoint is ready.
			if s.confirmAt.IsZero() {
				s.confirmAt = s.now().Add(3 * time.Second)
				s.status = loginConfirming
				s.message = "已确认扫码授权，等待授权完成后交换登录令牌…"
				return s.snapshotLocked(), nil
			}
			if s.now().Before(s.confirmAt) {
				return s.snapshotLocked(), nil
			}
			s.enterSent = true
			s.status = loginConfirming
			// The CLI waits for Enter after the owner completes scan+auth; a
			// newline releases it to exchange tokens.
			if s.proc != nil {
				_, _ = s.proc.stdin.Write([]byte("\n"))
			}
			s.message = "已确认扫码授权，正在完成登录…"
		}
	case "SCANED":
		if s.status != loginConfirming {
			s.status = loginScanned
			s.message = "已扫码，请在手机上完成授权确认。"
		}
	case "CANCELED":
		s.status = loginCanceled
		s.message = "手机端取消了登录，请重新发起 login_start。"
		s.killProcLocked()
		return s.snapshotLocked(), nil
	case "EXPIRED":
		s.status = loginExpired
		s.message = "二维码已过期，请重新发起 login_start。"
		s.killProcLocked()
		return s.snapshotLocked(), nil
	default: // NEW or unknown
		if s.status != loginConfirming {
			s.status = loginWaiting
		}
	}

	// If we released Enter, wait briefly for the CLI to finish token exchange.
	if s.status == loginConfirming && s.procDone != nil {
		select {
		case werr := <-s.procDone:
			s.finishAfterExitLocked(werr)
		case <-time.After(8 * time.Second):
			// Still exchanging (user info / session setup); report confirming.
		}
	}
	return s.snapshotLocked(), nil
}

func (s *loginSession) finishAfterExitLocked(werr error) {
	// Lock the config files down to 0600 after the CLI writes tokens.
	_ = lockConfigDir(s.dirFn())
	nick, _ := readActiveNickname(s.dirFn())
	if nick != "" {
		s.nickname = nick
		s.status = loginSuccess
		s.message = "阿里云盘登录成功: " + nick
		return
	}
	tail := ""
	if s.proc != nil && s.proc.output != nil {
		tail = clip(redactOutput(s.proc.output.String()), 600)
	}
	if werr != nil {
		s.status = loginFailed
		s.message = "登录进程异常退出: " + werr.Error() + "；CLI 输出: " + tail
		return
	}
	s.status = loginFailed
	s.message = "登录进程已结束但未读到账号信息，请重新发起 login_start。CLI 输出: " + tail
}

func (s *loginSession) failLocked(msg string) {
	s.status = loginFailed
	s.message = msg
	s.killProcLocked()
}

func (s *loginSession) killProcLocked() {
	if s.proc != nil {
		_ = s.proc.stdin.Close()
		_ = s.proc.cmd.Process.Kill()
	}
}

func (s *loginSession) snapshotLocked() map[string]any {
	out := map[string]any{
		"status":  s.status,
		"message": s.message,
	}
	if s.qrPath != "" && (s.status == loginWaiting || s.status == loginScanned || s.status == loginStarting) {
		out["qr_image_path"] = s.qrPath
	}
	if s.authorizeURL != "" && s.status == loginWaiting {
		out["authorize_url"] = s.authorizeURL
	}
	if s.nickname != "" {
		out["nickname"] = s.nickname
	}
	if s.status == loginWaiting {
		out["expires_in_seconds"] = 300
	}
	return out
}

// waitForAuthorizeURL reads process output until the authorize URL appears or
// the deadline passes. It returns the URL and the accumulated raw output.
func waitForAuthorizeURL(ctx context.Context, r io.Reader, deadline time.Duration) (string, string, error) {
	type result struct {
		url string
		raw string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		buf := make([]byte, 0, 8192)
		tmp := make([]byte, 4096)
		for {
			n, err := r.Read(tmp)
			if n > 0 {
				buf = append(buf, tmp[:n]...)
				if len(buf) > 64<<10 {
					buf = buf[len(buf)-64<<10:]
				}
				if m := authorizeURLRe.FindString(string(buf)); m != "" {
					ch <- result{url: m, raw: string(buf)}
					return
				}
			}
			if err != nil {
				ch <- result{raw: string(buf), err: err}
				return
			}
		}
	}()
	select {
	case res := <-ch:
		if res.url != "" {
			return res.url, res.raw, nil
		}
		if res.err != nil && res.err != io.EOF {
			return "", res.raw, res.err
		}
		return "", res.raw, io.ErrUnexpectedEOF
	case <-time.After(deadline):
		return "", "", fmt.Errorf("timeout waiting for login URL")
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

// readActiveNickname reads the CLI config JSON and returns the active user's
// nickname without exposing tokens.
func readActiveNickname(configDir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(configDir, "aliyunpan_config.json"))
	if err != nil {
		return "", err
	}
	var cfg struct {
		ActiveUID string `json:"activeUID"`
		UserList  []struct {
			UserID   string `json:"userId"`
			Nickname string `json:"nickname"`
		} `json:"userList"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return "", err
	}
	for _, u := range cfg.UserList {
		if cfg.ActiveUID == "" || u.UserID == cfg.ActiveUID {
			return u.Nickname, nil
		}
	}
	if len(cfg.UserList) > 0 {
		return cfg.UserList[0].Nickname, nil
	}
	return "", nil
}
