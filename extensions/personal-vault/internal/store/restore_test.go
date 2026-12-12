package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func requireRestored(t *testing.T, store *Store, info BackupInfo, want string) {
	t.Helper()
	payload, version, exists, err := store.Load()
	if err != nil || !exists || version != info.Version || string(payload) != want ||
		store.VaultID() != info.VaultID || store.FormatVersion() != info.FormatVersion {
		t.Fatal("restored vault did not preserve identity, version and payload")
	}
}

func TestRestoreToNewDirFromPortableFile(t *testing.T) {
	keyHex := randomKey()
	backup := filepath.Join(t.TempDir(), "portable.pv")
	const payload = "\x00" + testPayload + "\xff\n"
	var exported BackupInfo
	t.Run("original installation", func(t *testing.T) {
		store := openStore(t, t.TempDir(), keyHex)
		save(t, store, 0, "first version")
		save(t, store, 1, payload)
		var err error
		exported, err = store.ExportBackupFile(backup)
		if err != nil {
			t.Fatal(err)
		}
	})
	dir := filepath.Join(t.TempDir(), "new-manager", "data")
	info, err := RestoreToNewDir(dir, backup, keyHex)
	if err != nil || info != exported || info.Version != 2 {
		t.Fatal("cold restore did not reproduce the exported snapshot")
	}
	requireMode(t, dir, 0o700)
	requireMode(t, filepath.Join(dir, "vault.pv"), 0o600)
	raw, err := os.ReadFile(backup)
	if err != nil || !bytes.Equal(raw, readVault(t, dir)) {
		t.Fatal("cold restore changed the encrypted file")
	}
	requirePrivateBackup(t, raw, info, keyHex)
	restarted := openStore(t, dir, keyHex)
	requireRestored(t, restarted, exported, payload)
	save(t, restarted, 2, "newer version")
	newer := readVault(t, dir)
	_, err = RestoreToNewDir(dir, backup, keyHex)
	requireError(t, err, ErrVaultExists, keyHex)
	if !bytes.Equal(newer, readVault(t, dir)) {
		t.Fatal("cold restore overwrote a newer vault")
	}
}

func TestRestoreBackupAfterKeepData(t *testing.T) {
	dir, recoveryKey, newKey := t.TempDir(), randomKey(), randomKey()
	initial := openStore(t, dir, recoveryKey)
	save(t, initial, 0, "first version")
	save(t, initial, 1, testPayload)
	raw, exported, err := initial.ExportBackup()
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(dir, "")
	requireError(t, err, ErrMissingKey, recoveryKey)
	if !bytes.Equal(raw, readVault(t, dir)) {
		t.Fatal("missing Manager secret replaced retained data")
	}
	reinstalled := openStore(t, dir, recoveryKey)
	requireRestored(t, reinstalled, exported, testPayload)
	save(t, reinstalled, 2, "later version")
	info, err := RestoreBackup(dir, raw, recoveryKey, strings.ToUpper(recoveryKey))
	if err != nil || info != exported || !bytes.Equal(raw, readVault(t, dir)) {
		t.Fatal("same-key restore did not roll back to the backup")
	}
	requireRestored(t, reinstalled, exported, testPayload)
	_, err = Open(dir, newKey)
	requireError(t, err, ErrInvalidKey, recoveryKey, newKey)
	info, err = RestoreBackup(dir, raw, recoveryKey, newKey)
	if err != nil || info.SHA256 == exported.SHA256 {
		t.Fatal("restore under a new Manager key did not re-encrypt")
	}
	rotated := readVault(t, dir)
	verified, err := VerifyBackup(rotated, newKey)
	if err != nil || verified != info {
		t.Fatal("restore metadata does not describe the new ciphertext")
	}
	_, err = Open(dir, recoveryKey)
	requireError(t, err, ErrInvalidKey, recoveryKey, newKey)
	restarted := openStore(t, dir, newKey)
	requireRestored(t, restarted, exported, testPayload)
	original, err := decodeEnvelope(initial.key, raw)
	if err != nil {
		t.Fatal("restore modified the source backup")
	}
	restored, err := decodeEnvelope(restarted.key, rotated)
	if err != nil || original.dek == restored.dek {
		t.Fatal("restore reused the old data key")
	}
	requirePrivateBackup(t, raw, exported, recoveryKey, hex.EncodeToString(original.dek[:]))
	requirePrivateBackup(t, rotated, info, recoveryKey, newKey, hex.EncodeToString(restored.dek[:]))
	save(t, restarted, 2, "updated after restore")
}
