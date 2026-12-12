package store

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
)

var (
	ErrVersionConflict = errors.New("vault version conflict")
	ErrVaultExists     = fmt.Errorf("%w: vault already exists", ErrVersionConflict)
)

var fileMu sync.RWMutex

type Store struct {
	path string
	key  cipher.AEAD
	id   [16]byte
}

func Open(dataDir, keyHex string) (*Store, error) {
	key, err := parseKey(keyHex)
	if err != nil {
		return nil, err
	}
	fileMu.Lock()
	defer fileMu.Unlock()
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return nil, err
	}
	store := &Store{path: filepath.Join(dataDir, "vault.pv"), key: key}
	state, err := store.read()
	if err != nil {
		return nil, err
	}
	if state == nil {
		rand.Read(store.id[:])
	} else {
		store.id = state.id
		if err := os.Chmod(store.path, 0o600); err != nil {
			return nil, err
		}
	}
	return store, nil
}

func (store *Store) VaultID() string {
	return hex.EncodeToString(store.id[:])
}

func (store *Store) FormatVersion() uint32 {
	return formatVersion
}

func (store *Store) read() (*snapshot, error) {
	info, err := os.Lstat(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrCorruptedVault
	}
	raw, err := os.ReadFile(store.path)
	if err != nil {
		return nil, err
	}
	return decodeEnvelope(store.key, raw)
}

func (store *Store) Load() ([]byte, uint64, bool, error) {
	fileMu.RLock()
	defer fileMu.RUnlock()
	state, err := store.read()
	if err != nil || state == nil {
		return nil, 0, false, err
	}
	if state.id != store.id {
		return nil, 0, false, ErrCorruptedVault
	}
	return state.payload, state.version, true, nil
}

func (store *Store) Save(expectedVersion uint64, payload []byte) (uint64, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	state, err := store.read()
	if err != nil {
		return 0, err
	}
	if state == nil {
		if expectedVersion != 0 {
			return 0, ErrVersionConflict
		}
		state = &snapshot{id: store.id}
		rand.Read(state.dek[:])
	} else if expectedVersion == 0 {
		return 0, ErrVaultExists
	}
	if state.id != store.id || state.version != expectedVersion || expectedVersion == math.MaxUint64 {
		return 0, ErrVersionConflict
	}
	state.version++
	state.payload = payload
	raw, err := state.encode(store.key)
	if err != nil {
		return 0, err
	}
	if err := writeAtomic(store.path, raw); err != nil {
		return 0, err
	}
	return state.version, nil
}

func writeAtomic(path string, raw []byte) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	temp, err := os.CreateTemp(dir.Name(), ".vault-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(raw); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return fmt.Errorf("vault replaced but directory sync failed; reload before retrying: %w", err)
	}
	return nil
}
