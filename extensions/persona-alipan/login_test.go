package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeQRClient struct {
	statuses []string
	idx      int
	imageErr error
}

func (f *fakeQRClient) Create(context.Context, string) (string, int, error) {
	return "tid123", 300, nil
}
func (f *fakeQRClient) Status(context.Context, string) (string, error) {
	if f.idx >= len(f.statuses) {
		return "CONFIRMED", nil
	}
	s := f.statuses[f.idx]
	f.idx++
	return s, nil
}
func (f *fakeQRClient) ImageDataURI(context.Context, string) (string, error) {
	if f.imageErr != nil {
		return "", f.imageErr
	}
	return "data:image/png;base64,iVBORw0KGgo=", nil
}

func TestLoginStatusTransitionToExpired(t *testing.T) {
	s := &loginSession{
		qr:        &fakeQRClient{statuses: []string{"EXPIRED"}},
		now:       time.Now,
		status:    loginWaiting,
		ticketID:  "tid",
		dirFn:     func() string { return t.TempDir() },
		qrDirFn:   func() string { return t.TempDir() },
		startedAt: time.Now(),
	}
	out, err := s.poll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if out["status"] != loginExpired {
		t.Fatalf("status = %v", out["status"])
	}
}

func TestLoginStatusScannedThenConfirmed(t *testing.T) {
	s := &loginSession{
		qr:        &fakeQRClient{statuses: []string{"SCANED", "CONFIRMED"}},
		now:       time.Now,
		status:    loginWaiting,
		ticketID:  "tid",
		dirFn:     func() string { return t.TempDir() },
		qrDirFn:   func() string { return t.TempDir() },
		startedAt: time.Now(),
	}
	out1, _ := s.poll(context.Background())
	if out1["status"] != loginScanned {
		t.Fatalf("first poll status = %v", out1["status"])
	}
	// Second poll sees CONFIRMED and attempts to write Enter; without a real
	// proc the write is guarded by nil check.
	out2, _ := s.poll(context.Background())
	if out2["status"] != loginConfirming {
		t.Fatalf("second poll status = %v, want confirming", out2["status"])
	}
}

func TestExtractTokenIDTable(t *testing.T) {
	cases := map[string]string{
		"https://x/token?tokenId=abc123&x=1": "abc123",
		"https://x/token?a=1&tokenId=zzz":    "zzz",
		"https://x/no-token":                 "",
	}
	for in, want := range cases {
		if got := extractTokenID(in); got != want {
			t.Errorf("extractTokenID(%q)=%q want %q", in, got, want)
		}
	}
}

func TestTicketReParsesEncodedRedirect(t *testing.T) {
	u := "https://openapi.alipan.com/oauth/authorize?client_id=cf9f70e8fc61430f8ec5ab5cadf31375" +
		"&redirect_uri=https%3A%2F%2Fapi.tickstep.com%2Fauth%2Ftickstep%2Faliyunpan%2Ftoken%2Fopenapi%2Fcc0dd962a9814df28c0653686e5a12d4%2Fauth2&scope=x"
	m := ticketRe.FindStringSubmatch(u)
	if len(m) != 2 || m[1] != "cc0dd962a9814df28c0653686e5a12d4" {
		t.Fatalf("ticket match = %v", m)
	}
}

func TestWaitForAuthorizeURL(t *testing.T) {
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte("请打开链接\nhttps://openapi.alipan.com/oauth/authorize?client_id=x&ticket=abc\n按Enter"))
		_ = pw.Close()
	}()
	url, raw, err := waitForAuthorizeURL(context.Background(), pr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(url, "https://openapi.alipan.com/oauth/authorize?") {
		t.Fatalf("url = %q", url)
	}
	if !strings.Contains(raw, "按Enter") {
		t.Fatal("raw output missing")
	}
}

func TestReadActiveNickname(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"activeUID":"u1","userList":[{"userId":"u1","nickname":"测试账号"}]}`
	if err := os.WriteFile(filepath.Join(dir, "aliyunpan_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	nick, err := readActiveNickname(dir)
	if err != nil {
		t.Fatal(err)
	}
	if nick != "测试账号" {
		t.Fatalf("nick = %q", nick)
	}
}

func TestLoginQRImageFallback(t *testing.T) {
	s := &loginSession{
		qr:      &fakeQRClient{imageErr: errors.New("boom")},
		now:     time.Now,
		qrDirFn: func() string { return t.TempDir() },
	}
	// fallback encoder must produce a readable PNG path.
	path, err := s.saveFallbackQR(s.qrDirFn(), "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(path, ".png") {
		t.Fatalf("path = %s", path)
	}
}
