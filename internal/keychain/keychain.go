// Package keychain stores the 32-byte master key in the macOS Keychain.
package keychain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/zalando/go-keyring"
)

const (
	service = "wawow"
	account = "db-key"
)

var ErrNoKey = errors.New("no wawow key in Keychain (run `wawow login` first)")

// Get returns the master key.
func Get() ([]byte, error) {
	s, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, ErrNoKey
	}
	if err != nil {
		return nil, fmt.Errorf("keychain: %w", err)
	}
	k, err := hex.DecodeString(s)
	if err != nil || len(k) != 32 {
		return nil, errors.New("keychain: stored key is malformed")
	}
	return k, nil
}

// GetOrCreate returns the master key, generating and storing one if absent.
func GetOrCreate() (key []byte, created bool, err error) {
	k, err := Get()
	if err == nil {
		return k, false, nil
	}
	if !errors.Is(err, ErrNoKey) {
		return nil, false, err
	}
	k = make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, false, err
	}
	if err := keyring.Set(service, account, hex.EncodeToString(k)); err != nil {
		return nil, false, fmt.Errorf("keychain: %w", err)
	}
	return k, true, nil
}

func Delete() error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
