package vault

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"

	"github.com/yosuang/philo/server/internal/domain"
)

func TestVaultKeyValidation(t *testing.T) {
	for _, size := range []int{0, 16, 24, 31, 33, 64} {
		if _, err := New(make([]byte, size)); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("New(%d bytes) err = %v, want ErrInvalidKey", size, err)
		}
	}
}

func TestVaultRoundTripAndAADBinding(t *testing.T) {
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	v, err := New(key)
	if err != nil {
		t.Fatal(err)
	}
	for i := range key {
		key[i] = 0
	}

	plaintext := []byte("sk-live-secret-value")
	nonce1, ct1, err := v.Seal("owner-1", "sec-1", plaintext)
	if err != nil {
		t.Fatal(err)
	}
	nonce2, ct2, err := v.Seal("owner-1", "sec-1", plaintext)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(nonce1, nonce2) || bytes.Equal(ct1, ct2) {
		t.Fatal("distinct seals reused nonce or produced identical ciphertext")
	}

	got, err := v.Open("owner-1", "sec-1", nonce1, ct1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("got %q, want %q", got, plaintext)
	}

	if _, err := v.Open("owner-2", "sec-1", nonce1, ct1); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("cross-owner open succeeded: %v", err)
	}
	if _, err := v.Open("owner-1", "sec-2", nonce1, ct1); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("cross-secret open succeeded: %v", err)
	}

	tampered := slicesClone(ct1)
	tampered[0] ^= 0xff
	if _, err := v.Open("owner-1", "sec-1", nonce1, tampered); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("tampered ciphertext open succeeded: %v", err)
	}

	badNonce := slicesClone(nonce1)
	badNonce[0] ^= 0xff
	if _, err := v.Open("owner-1", "sec-1", badNonce, ct1); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("tampered nonce open succeeded: %v", err)
	}
	if _, _, err := v.Seal("", "sec-1", plaintext); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("empty ownerID Seal err = %v, want ErrInvalidInput", err)
	}
}

func slicesClone(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}
