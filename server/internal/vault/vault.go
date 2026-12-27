package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"

	"github.com/yosuang/philo/server/internal/domain"
)

const KeySize = 32

var (
	ErrInvalidKey    = errors.New("vault key must be 32 bytes")
	ErrDecryptFailed = errors.New("vault authentication failed")
)

type Vault struct {
	aead cipher.AEAD
}

func New(key []byte) (*Vault, error) {
	if len(key) != KeySize {
		return nil, ErrInvalidKey
	}
	copied := make([]byte, KeySize)
	copy(copied, key)
	block, err := aes.NewCipher(copied)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

func (v *Vault) Seal(ownerID domain.OwnerID, secretID domain.SecretID, plaintext []byte) ([]byte, []byte, error) {
	if ownerID == "" || secretID == "" {
		return nil, nil, fmt.Errorf("%w: ownerID and secretID are required", domain.ErrInvalidInput)
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	ciphertext := v.aead.Seal(nil, nonce, plaintext, buildAAD(ownerID, secretID))
	return nonce, ciphertext, nil
}

func (v *Vault) Open(ownerID domain.OwnerID, secretID domain.SecretID, nonce, ciphertext []byte) ([]byte, error) {
	if ownerID == "" || secretID == "" {
		return nil, fmt.Errorf("%w: ownerID and secretID are required", domain.ErrInvalidInput)
	}
	if len(nonce) != v.aead.NonceSize() {
		return nil, ErrDecryptFailed
	}
	plaintext, err := v.aead.Open(nil, nonce, ciphertext, buildAAD(ownerID, secretID))
	if err != nil {
		return nil, ErrDecryptFailed
	}
	if plaintext == nil {
		plaintext = []byte{}
	}
	return plaintext, nil
}

func buildAAD(ownerID domain.OwnerID, secretID domain.SecretID) []byte {
	aad := make([]byte, 0, len(ownerID)+1+len(secretID))
	aad = append(aad, ownerID...)
	aad = append(aad, 0)
	aad = append(aad, secretID...)
	return aad
}
