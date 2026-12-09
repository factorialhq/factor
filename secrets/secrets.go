// Package secrets seals secrets an app must read back later, such as API keys for other services, so the database
// only ever holds ciphertext. AES-256-GCM, keyed by a 32 byte key the app keeps outside the database.
// Losing that key loses every secret sealed with it: people enter their keys again.
package secrets

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// VERSION leads every sealed value, so a later key or algorithm can tell its values from these
const VERSION byte = 1

var ErrOpen = errors.New("secret could not be opened")

type Box struct{ aead cipher.AEAD }

// New takes the key base64 encoded (`openssl rand -base64 32`).
func New(key string) (*Box, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(key))
	if err != nil {
		return nil, errors.New("want base64")
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("want 32 bytes, got %d", len(raw))
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal binds the secret to binding (what it belongs to, say a user id): Open with any other binding fails, so a
// sealed value copied onto another row doesn't open there.
func (b *Box) Seal(secret string, binding string) []byte {
	nonce := make([]byte, b.aead.NonceSize())
	_, _ = rand.Read(nonce)
	out := append([]byte{VERSION}, nonce...)
	return b.aead.Seal(out, nonce, []byte(secret), []byte(binding))
}

func (b *Box) Open(sealed []byte, binding string) (string, error) {
	n := b.aead.NonceSize()
	if len(sealed) < 1+n || sealed[0] != VERSION {
		return "", ErrOpen
	}
	plain, err := b.aead.Open(nil, sealed[1:1+n], sealed[1+n:], []byte(binding))
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}
