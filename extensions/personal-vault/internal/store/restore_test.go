package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func requirePrivateBackup(t *testing.T, raw []byte, info BackupInfo, keys ...string) {
	t.Helper()
	secrets := [][]byte{[]byte(testPayload)}
	for _, keyHex := range keys {
		key, err := hex.DecodeString(keyHex)
		if err != nil {
			t.Fatal("invalid test key")
		}
		secrets = append(secrets, key, []byte(keyHex))
	}
	metadata := []byte(fmt.Sprintf("%+v", info))
	for _, secret := range secrets {
		if bytes.Contains(raw, secret) || bytes.Contains(metadata, secret) {
			t.Fatal("backup or metadata disclosed a secret")
		}
	}
}

func TestExportAndVerifyBackup(t *testing.T) {
	dir, keyHex := t.TempDir(), randomKey()
	store := openStore(t, dir, keyHex)
	save(t, store, 0, "first version")
	save(t, store, 1, testPayload)
	original := readVault(t, dir)
	want := BackupInfo{
		VaultID: store.VaultID(), FormatVersion: store.FormatVersion(), Version: 2,
		SizeBytes: int64(len(original)), SHA256: fmt.Sprintf("%x", sha256.Sum256(original)),
	}
	raw, info, err := store.ExportBackup()
	if err != nil || !bytes.Equal(raw, original) || info != want {
		t.Fatal("export did not describe the committed ciphertext")
	}
	verified, err := VerifyBackup(raw, keyHex)
	if err != nil || verified != want {
		t.Fatal("could not independently verify exported bytes")
	}
	backupDir := t.TempDir()
	path := filepath.Join(backupDir, "vault.pv")
	if err := os.WriteFile(path, []byte("previous backup"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err = store.ExportBackupFile(path)
	if err != nil || info != want || !bytes.Equal(readVault(t, backupDir), original) {
		t.Fatal("backup file did not match the vault")
	}
	current, err := os.Stat(path)
	if err != nil || os.SameFile(previous, current) {
		t.Fatal("backup destination was not atomically replaced")
	}
	requireMode(t, path, 0o600)
	requirePrivateBackup(t, raw, info, keyHex)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	verified, err = VerifyBackupFile(path, keyHex)
	if err != nil || verified != want || !bytes.Equal(readVault(t, backupDir), original) || !bytes.Equal(readVault(t, dir), original) {
		t.Fatal("verification failed or modified a file")
	}
	requireMode(t, path, 0o400)
}

func TestExportRejectsInvalidLiveVault(t *testing.T) {
	dir, keyHex := t.TempDir(), randomKey()
	store := openStore(t, dir, keyHex)
	_, _, err := store.ExportBackup()
	requireError(t, err, os.ErrNotExist, keyHex)
	save(t, store, 0, testPayload)
	backupDir := t.TempDir()
	backup := filepath.Join(backupDir, "vault.pv")
	if _, err := store.ExportBackupFile(backup); err != nil {
		t.Fatal(err)
	}
	original := readVault(t, backupDir)
	otherDir := t.TempDir()
	save(t, openStore(t, otherDir, keyHex), 0, "unrelated vault")
	unknown := bytes.Clone(original)
	binary.BigEndian.PutUint32(unknown[4:], formatVersion+1)
	for _, test := range []struct {
		raw  []byte
		want error
	}{
		{readVault(t, otherDir), ErrCorruptedVault},
		{original[:len(original)-1], ErrCorruptedVault},
		{unknown, ErrUnsupportedFormat},
	} {
		if err := os.WriteFile(store.path, test.raw, 0o600); err != nil {
			t.Fatal(err)
		}
		raw, info, err := store.ExportBackup()
		requireError(t, err, test.want, keyHex)
		if raw != nil || info != (BackupInfo{}) {
			t.Fatal("export returned unverified data")
		}
		info, err = store.ExportBackupFile(backup)
		requireError(t, err, test.want, keyHex)
		if info != (BackupInfo{}) || !bytes.Equal(original, readVault(t, backupDir)) {
			t.Fatal("failed export replaced a good backup")
		}
	}
}
