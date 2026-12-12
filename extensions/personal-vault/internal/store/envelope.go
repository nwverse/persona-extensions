package store

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
)

const (
	formatVersion uint32 = 1
	vaultKeyMode         = 1
	keySize              = 32
)

var (
	ErrMissingKey        = errors.New("missing vault key")
	ErrInvalidKey        = errors.New("invalid vault key")
	ErrCorruptedVault    = errors.New("corrupted vault")
	ErrUnsupportedFormat = errors.New("unsupported vault format")
)

var magic = [4]byte{'P', 'V', 'L', 'T'}

type header struct {
	Magic   [4]byte
	Format  uint32
	KeyMode uint8
	ID      [16]byte
	Version uint64
}

type snapshot struct {
	id      [16]byte
	version uint64
	dek     [keySize]byte
	payload []byte
}

func parseKey(keyHex string) (cipher.AEAD, error) {
	if keyHex == "" {
		return nil, ErrMissingKey
	}
	if len(keyHex) != 2*keySize {
		return nil, ErrInvalidKey
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return nil, ErrInvalidKey
	}
	return newGCM(key)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (state *snapshot) encode(key cipher.AEAD) ([]byte, error) {
	meta := header{
		Magic: magic, Format: formatVersion, KeyMode: vaultKeyMode,
		ID: state.id, Version: state.version,
	}
	aad, err := binary.Append(nil, binary.BigEndian, meta)
	if err != nil {
		return nil, err
	}
	dataKey, err := newGCM(state.dek[:])
	if err != nil {
		return nil, err
	}
	wrapped := key.Seal(nil, nil, state.dek[:], aad)
	sealed := dataKey.Seal(nil, nil, state.payload, aad)
	return slices.Concat(aad, wrapped, sealed), nil
}

func decodeEnvelope(key cipher.AEAD, raw []byte) (*snapshot, error) {
	var meta header
	size, err := binary.Decode(raw, binary.BigEndian, &meta)
	if err != nil || meta.Magic != magic {
		return nil, ErrCorruptedVault
	}
	if meta.Format != formatVersion {
		return nil, ErrUnsupportedFormat
	}
	start := size + keySize + key.Overhead()
	if meta.KeyMode != vaultKeyMode || meta.Version == 0 || len(raw) < start+key.Overhead() {
		return nil, ErrCorruptedVault
	}
	aad := raw[:size]
	dek, err := key.Open(nil, nil, raw[size:start], aad)
	if err != nil {
		return nil, fmt.Errorf("%w or %w", ErrInvalidKey, ErrCorruptedVault)
	}
	dataKey, err := newGCM(dek)
	if err != nil {
		return nil, err
	}
	payload, err := dataKey.Open(nil, nil, raw[start:], aad)
	if err != nil {
		return nil, ErrCorruptedVault
	}
	return &snapshot{id: meta.ID, version: meta.Version, dek: [keySize]byte(dek), payload: payload}, nil
}
