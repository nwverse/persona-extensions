package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

type BackupInfo struct {
	VaultID       string
	FormatVersion uint32
	Version       uint64
	SizeBytes     int64
	SHA256        string
}

func backupInfo(raw []byte, state *snapshot) BackupInfo {
	digest := sha256.Sum256(raw)
	return BackupInfo{
		VaultID:       hex.EncodeToString(state.id[:]),
		FormatVersion: formatVersion,
		Version:       state.version,
		SizeBytes:     int64(len(raw)),
		SHA256:        hex.EncodeToString(digest[:]),
	}
}

func readBackup(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrCorruptedVault
	}
	return os.ReadFile(path)
}

func (store *Store) exportBackup() ([]byte, BackupInfo, error) {
	raw, err := readBackup(store.path)
	if err != nil {
		return nil, BackupInfo{}, err
	}
	state, err := decodeEnvelope(store.key, raw)
	if err != nil {
		return nil, BackupInfo{}, err
	}
	if state.id != store.id {
		return nil, BackupInfo{}, ErrCorruptedVault
	}
	return raw, backupInfo(raw, state), nil
}

func (store *Store) ExportBackup() ([]byte, BackupInfo, error) {
	fileMu.RLock()
	defer fileMu.RUnlock()
	return store.exportBackup()
}

func (store *Store) ExportBackupFile(path string) (BackupInfo, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	raw, info, err := store.exportBackup()
	if err != nil {
		return BackupInfo{}, err
	}
	if err := writeAtomic(path, raw); err != nil {
		return BackupInfo{}, err
	}
	return info, nil
}

func decodeBackup(raw []byte, backupKeyHex string) (*snapshot, error) {
	key, err := parseKey(backupKeyHex)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope(key, raw)
}

func VerifyBackup(raw []byte, backupKeyHex string) (BackupInfo, error) {
	state, err := decodeBackup(raw, backupKeyHex)
	if err != nil {
		return BackupInfo{}, err
	}
	return backupInfo(raw, state), nil
}

func VerifyBackupFile(path, backupKeyHex string) (BackupInfo, error) {
	raw, err := readBackup(path)
	if err != nil {
		return BackupInfo{}, err
	}
	return VerifyBackup(raw, backupKeyHex)
}

func RestoreToNewDir(dataDir, backupPath, backupKeyHex string) (BackupInfo, error) {
	raw, err := readBackup(backupPath)
	if err != nil {
		return BackupInfo{}, err
	}
	info, err := VerifyBackup(raw, backupKeyHex)
	if err != nil {
		return BackupInfo{}, err
	}
	if err := installBackup(dataDir, raw, false); err != nil {
		return BackupInfo{}, err
	}
	return info, nil
}

func RestoreBackup(dataDir string, raw []byte, backupKeyHex, vaultKeyHex string) (BackupInfo, error) {
	state, err := decodeBackup(raw, backupKeyHex)
	if err != nil {
		return BackupInfo{}, err
	}
	if !strings.EqualFold(backupKeyHex, vaultKeyHex) {
		key, err := parseKey(vaultKeyHex)
		if err != nil {
			return BackupInfo{}, err
		}
		rand.Read(state.dek[:])
		raw, err = state.encode(key)
		if err != nil {
			return BackupInfo{}, err
		}
	}
	if err := installBackup(dataDir, raw, true); err != nil {
		return BackupInfo{}, err
	}
	return backupInfo(raw, state), nil
}

func installBackup(dataDir string, raw []byte, replace bool) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	path := filepath.Join(dataDir, "vault.pv")
	info, err := os.Lstat(path)
	if err == nil {
		if !replace {
			return ErrVaultExists
		}
		if !info.Mode().IsRegular() {
			return ErrCorruptedVault
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return err
	}
	return writeAtomic(path, raw)
}
