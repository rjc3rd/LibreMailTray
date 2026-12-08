package main

import (
	"errors"
	"sync"

	"github.com/zalando/go-keyring"
)

// Passwords live in the system password store: the Secret Service on Linux
// (GNOME Keyring, KWallet or KeePassXC), Keychain on macOS and Credential
// Manager on Windows. They are never written to a file by this program.

const keyringService = "Libre Mail Tray"

var errNoPassword = errors.New("no password saved")

type keyringError struct{ err error }

func (e *keyringError) Error() string { return e.err.Error() }
func (e *keyringError) Unwrap() error { return e.err }

// For tests: an in-memory store replaces the system one.
var (
	memSecrets   map[string]string
	memSecretsMu sync.Mutex
)

func getPassword(id string) (string, error) {
	if memSecrets != nil {
		memSecretsMu.Lock()
		defer memSecretsMu.Unlock()
		if p, ok := memSecrets[id]; ok {
			return p, nil
		}
		return "", errNoPassword
	}
	p, err := keyring.Get(keyringService, id)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", errNoPassword
	}
	if err != nil {
		return "", &keyringError{err}
	}
	return p, nil
}

func setPassword(id, password string) error {
	if memSecrets != nil {
		memSecretsMu.Lock()
		defer memSecretsMu.Unlock()
		memSecrets[id] = password
		return nil
	}
	if err := keyring.Set(keyringService, id, password); err != nil {
		return &keyringError{err}
	}
	return nil
}

func deletePassword(id string) error {
	if memSecrets != nil {
		memSecretsMu.Lock()
		defer memSecretsMu.Unlock()
		delete(memSecrets, id)
		return nil
	}
	err := keyring.Delete(keyringService, id)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return &keyringError{err}
	}
	return nil
}
