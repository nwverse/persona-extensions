package main

import (
	"os"
	"path/filepath"
	"testing"
)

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

func TestReadActiveNicknameFallbackFirst(t *testing.T) {
	dir := t.TempDir()
	cfg := `{"activeUID":"","userList":[{"userId":"u1","nickname":"第一个"}]}`
	if err := os.WriteFile(filepath.Join(dir, "aliyunpan_config.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	nick, err := readActiveNickname(dir)
	if err != nil || nick != "第一个" {
		t.Fatalf("nick=%q err=%v", nick, err)
	}
}

func TestStatusConstantsStable(t *testing.T) {
	if loginWaiting != "waiting_scan" || loginSuccess != "success" || loginExpired != "expired" {
		t.Fatal("status constants changed unexpectedly")
	}
}
