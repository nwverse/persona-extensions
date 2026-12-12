package store

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const testPayload = "synthetic private vault contents"

func randomKey() string {
	var key [32]byte
	rand.Read(key[:])
	return hex.EncodeToString(key[:])
}

func requireError(t *testing.T, err, want error, secrets ...string) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("expected %v, got %T", want, err)
	}
	for _, secret := range append(secrets, testPayload) {
		if secret != "" && strings.Contains(err.Error(), secret) {
			t.Fatal("error disclosed a secret")
		}
	}
}

func TestParseKey(t *testing.T) {
	keyHex := randomKey()
	for _, valid := range []string{keyHex, strings.ToUpper(keyHex)} {
		if _, err := parseKey(valid); err != nil {
			t.Fatal("valid key rejected")
		}
	}
	_, err := parseKey("")
	requireError(t, err, ErrMissingKey)
	for _, invalid := range []string{keyHex[:62], keyHex + "00", keyHex[:63] + "!", " " + keyHex, keyHex + "\n"} {
		_, err := parseKey(invalid)
		requireError(t, err, ErrInvalidKey, invalid, keyHex)
	}
}

func TestEnvelopeRoundTrip(t *testing.T) {
	keyHex := randomKey()
	key, err := parseKey(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	state := snapshot{version: 1<<40 + 3, payload: []byte(testPayload)}
	rand.Read(state.id[:])
	rand.Read(state.dek[:])
	first, err := state.encode(key)
	if err != nil {
		t.Fatal(err)
	}
	second, err := state.encode(key)
	if err != nil {
		t.Fatal(err)
	}
	const headerSize = 4 + 4 + 1 + 16 + 8
	payloadStart := headerSize + 32 + key.Overhead()
	if string(first[:4]) != "PVLT" || binary.BigEndian.Uint32(first[4:]) != 1 || first[8] != 1 ||
		!bytes.Equal(first[9:25], state.id[:]) || binary.BigEndian.Uint64(first[25:]) != state.version {
		t.Fatal("unexpected v1 header")
	}
	if bytes.Equal(first[headerSize:payloadStart], second[headerSize:payloadStart]) || bytes.Equal(first[payloadStart:], second[payloadStart:]) {
		t.Fatal("both key wrapping and payload encryption need fresh nonces")
	}
	for _, secret := range [][]byte{state.dek[:], state.payload, []byte(keyHex)} {
		if bytes.Contains(first, secret) {
			t.Fatal("secret in envelope")
		}
	}
	got, err := decodeEnvelope(key, first)
	if err != nil || got.id != state.id || got.version != state.version || got.dek != state.dek || !bytes.Equal(got.payload, state.payload) {
		t.Fatal("envelope did not round trip")
	}
	state.version++
	next, err := state.encode(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, span := range [][2]int{{headerSize, payloadStart}, {payloadStart, len(first)}} {
		mixed := bytes.Clone(next)
		copy(mixed[span[0]:span[1]], first[span[0]:span[1]])
		requireRejected(t, key, mixed, ErrCorruptedVault, keyHex)
	}
}

func requireRejected(t *testing.T, key cipher.AEAD, raw []byte, want error, keyHex string) {
	t.Helper()
	got, err := decodeEnvelope(key, raw)
	requireError(t, err, want, keyHex)
	if got != nil {
		t.Fatal("returned unauthenticated data")
	}
}

func TestEnvelopeRejectsEveryTruncationAndByteChange(t *testing.T) {
	keyHex := randomKey()
	key, err := parseKey(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	state := snapshot{version: 7, payload: []byte(testPayload)}
	rand.Read(state.id[:])
	rand.Read(state.dek[:])
	raw, err := state.encode(key)
	if err != nil {
		t.Fatal(err)
	}
	for offset := range raw {
		requireRejected(t, key, raw[:offset], ErrCorruptedVault, keyHex)
		modified := bytes.Clone(raw)
		modified[offset] ^= 0x80
		want := ErrCorruptedVault
		if offset >= 4 && offset < 8 {
			want = ErrUnsupportedFormat
		}
		requireRejected(t, key, modified, want, keyHex)
	}
	requireRejected(t, key, append(raw, 0), ErrCorruptedVault, keyHex)
}
