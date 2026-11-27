//go:build !windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

// Development only (Linux/macOS): AES-GCM with a key file next to the settings.
const secretPrefix = "dev-aes:"

func devKey() ([]byte, error) {
	p := filepath.Join(DefaultPaths().DataDir, "dev-secret.key")
	if b, err := os.ReadFile(p); err == nil && len(b) == 32 {
		return b, nil
	}
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	_ = os.MkdirAll(filepath.Dir(p), 0o700)
	return k, os.WriteFile(p, k, 0o600)
}

func gcm() (cipher.AEAD, error) {
	k, err := devKey()
	if err != nil {
		return nil, err
	}
	c, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(c)
}

func protect(b []byte) ([]byte, error) {
	g, err := gcm()
	if err != nil {
		return nil, err
	}
	n := make([]byte, g.NonceSize())
	_, _ = rand.Read(n)
	return g.Seal(n, n, b, nil), nil
}

func unprotect(b []byte) ([]byte, error) {
	g, err := gcm()
	if err != nil {
		return nil, err
	}
	if len(b) < g.NonceSize() {
		return nil, errors.New("short")
	}
	return g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
}
