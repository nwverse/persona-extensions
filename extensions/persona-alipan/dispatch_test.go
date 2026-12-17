package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var errLookup = errors.New("exec: not found")

type fakeRunner struct {
	lookPath string
	lookErr  error
	results  map[string]cliResult // keyed by first args token / joined args
	calls    [][]string
}

func (f *fakeRunner) Look(string) (string, error) { return f.lookPath, f.lookErr }

func (f *fakeRunner) Run(_ context.Context, _ string, _ string, args []string, _ time.Duration, _ string) cliResult {
	f.calls = append(f.calls, append([]string(nil), args...))
	key := strings.Join(args, " ")
	if r, ok := f.results[key]; ok {
		return r
	}
	// Match by command prefix for flexible fixtures.
	if len(args) > 0 {
		for k, r := range f.results {
			if strings.HasPrefix(key, k) || strings.HasPrefix(k, args[0]) {
				return r
			}
		}
	}
	return cliResult{ExitCode: 0, Stdout: ""}
}

func newTestApp(t *testing.T, r cliRunner) *app {
	t.Helper()
	dir := t.TempDir()
	a := &app{
		cfg:     hubConfig{CommandTimeoutSeconds: 10, UploadTimeoutSeconds: 60},
		dataDir: dir,
		audit:   newAuditLog(dir),
		runner:  r,
		now:     time.Now,
	}
	return a
}

func TestListDirParsesFakeCLI(t *testing.T) {
	fr := &fakeRunner{
		lookPath: "/usr/bin/aliyunpan",
		results: map[string]cliResult{
			"ls /": {ExitCode: 0, Stdout: "当前目录: /\n" +
				"| # | 文件大小 | 修改日期 | 文件(目录) |\n|---|---|---|---|\n" +
				"| 1 | - | 2026-12-17 10:00:00 | dirA/ |\n" +
				"| 2 | 100 B | 2026-12-17 10:01:00 | f.txt |\n"},
		},
	}
	a := newTestApp(t, fr)
	out, err := a.listDir(context.Background(), toolArgs{Path: "/"})
	if err != nil {
		t.Fatal(err)
	}
	m := unwrap(out).(map[string]any)
	if m["ok"] != true {
		t.Fatalf("not ok: %+v", m)
	}
	if m["dir_count"] != 1 || m["file_count"] != 1 {
		t.Fatalf("counts %v/%v", m["dir_count"], m["file_count"])
	}
}

func TestShareCreateRedactsAuditCode(t *testing.T) {
	fr := &fakeRunner{
		lookPath: "/usr/bin/aliyunpan",
		results: map[string]cliResult{
			"share set -mode 1 -time 0 /folder": {
				ExitCode: 0,
				Stdout:   "创建私密分享链接成功\n链接：https://www.alipan.com/s/xyz 提取码：9k2p\n",
			},
		},
	}
	a := newTestApp(t, fr)
	raw, _ := json.Marshal(toolArgs{Path: "/folder"})
	text, err := a.callTool(context.Background(), "personaalipan_share_create", raw, false)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatal(err)
	}
	if m["code"] != "9k2p" || m["url"] != "https://www.alipan.com/s/xyz" {
		t.Fatalf("create out = %+v", m)
	}
	// Audit argv must not include the password flag/value.
	recs := a.audit.tail(1)
	if len(recs) != 1 {
		t.Fatalf("audit records = %d", len(recs))
	}
	joined := strings.Join(recs[0].Argv, " ")
	if strings.Contains(joined, "9k2p") || strings.Contains(joined, "sharePwd") {
		t.Fatalf("audit argv leaked code: %v", recs[0].Argv)
	}
	if recs[0].OutSHA256 == "" {
		t.Fatal("expected output hash in audit")
	}
}

func TestShareCreateCustomPasswordPassed(t *testing.T) {
	fr := &fakeRunner{lookPath: "/usr/bin/aliyunpan"}
	a := newTestApp(t, fr)
	_, _ = a.shareCreate(context.Background(), toolArgs{Path: "/f", Password: "ab12"})
	if len(fr.calls) != 1 {
		t.Fatalf("calls = %d", len(fr.calls))
	}
	argv := strings.Join(fr.calls[0], " ")
	if !strings.Contains(argv, "-sharePwd ab12") {
		t.Fatalf("password not passed: %v", fr.calls[0])
	}
}

func TestShareCreateRejectsBadPassword(t *testing.T) {
	fr := &fakeRunner{lookPath: "/usr/bin/aliyunpan"}
	a := newTestApp(t, fr)
	out, _ := a.shareCreate(context.Background(), toolArgs{Path: "/f", Password: "abc"})
	if out.(map[string]any)["ok"] != false {
		t.Fatal("short password must be rejected")
	}
	if len(fr.calls) != 0 {
		t.Fatal("no CLI call expected for bad password")
	}
}

func TestMkdirFailureDetected(t *testing.T) {
	fr := &fakeRunner{
		lookPath: "/usr/bin/aliyunpan",
		results: map[string]cliResult{
			"mkdir /x": {ExitCode: 1, Stderr: "创建目录失败: 已存在"},
		},
	}
	a := newTestApp(t, fr)
	out, _ := a.mkdir(context.Background(), toolArgs{Path: "/x"})
	if out.(map[string]any)["ok"] != false {
		t.Fatalf("expected failure: %+v", out)
	}
}

func TestDoctorMissingBinary(t *testing.T) {
	a := newTestApp(t, &fakeRunner{lookErr: errLookup})
	d := a.doctor(context.Background())
	if d["binary_found"] != false || d["state"] != "binary_missing" {
		t.Fatalf("doctor = %+v", d)
	}
	if !strings.Contains(d["message"].(string), "github.com/tickstep/aliyunpan") {
		t.Fatal("install instructions missing")
	}
}

func TestToolsListContainsRequiredTools(t *testing.T) {
	names := map[string]bool{}
	for _, tl := range allTools() {
		names[tl.Name] = true
	}
	for _, want := range []string{
		"personaalipan_doctor", "personaalipan_login_start", "personaalipan_login_poll",
		"personaalipan_whoami", "personaalipan_ls", "personaalipan_mkdir",
		"personaalipan_upload", "personaalipan_share_create", "personaalipan_share_list",
	} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	for _, banned := range []string{"rm", "delete", "move", "rename", "overwrite"} {
		for n := range names {
			if strings.Contains(n, banned) {
				t.Errorf("v1 must not expose %s tool: %s", banned, n)
			}
		}
	}
}
