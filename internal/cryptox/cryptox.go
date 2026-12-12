// Package cryptox derives per-purpose keys and seals media files.
package cryptox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// Purposes for key derivation. NEVER change these strings: every existing
// database and media file is encrypted under keys derived from them.
// cryptox_test.go pins the derived keys so an accidental edit fails the tests.
const (
	PurposeSession = "wawow/session-db/v1"
	PurposeData    = "wawow/data-db/v1"
	PurposeAudit   = "wawow/audit-db/v1"
	PurposeMedia   = "wawow/media/v1"
)

// Derive returns a 32-byte key for purpose from the master key.
func Derive(master []byte, purpose string) []byte {
	k, err := hkdf.Key(sha256.New, master, nil, purpose, 32)
	if err != nil {
		panic(err) // only fails on invalid lengths
	}
	return k
}

// Seal encrypts plaintext with AES-256-GCM; output is nonce||ciphertext.
func Seal(key, plaintext, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, plaintext, aad), nil
}

// Open reverses Seal.
func Open(key, sealed, aad []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("cryptox: ciphertext too short")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], aad)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
