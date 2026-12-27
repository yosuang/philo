package runtime

import (
	"context"
	"fmt"

	"github.com/yosuang/philo/server/internal/domain"
	"github.com/yosuang/philo/server/internal/store"
	"github.com/yosuang/philo/server/internal/vault"
)

type SecretBox struct {
	store store.Store
	vault *vault.Vault
}

func NewSecretBox(st store.Store, v *vault.Vault) *SecretBox {
	return &SecretBox{store: st, vault: v}
}

func (b *SecretBox) Put(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID, plaintext []byte) error {
	if b == nil || b.store == nil || b.vault == nil {
		return fmt.Errorf("%w: secret vault is not configured", domain.ErrInvalidInput)
	}
	nonce, ciphertext, err := b.vault.Seal(ownerID, secretID, plaintext)
	if err != nil {
		return err
	}
	return b.store.UpsertEncryptedSecret(ctx, store.EncryptedSecret{
		OwnerID:    ownerID,
		SecretID:   secretID,
		Nonce:      nonce,
		Ciphertext: ciphertext,
	})
}

func (b *SecretBox) Get(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) ([]byte, error) {
	if b == nil || b.store == nil || b.vault == nil {
		return nil, fmt.Errorf("%w: secret vault is not configured", domain.ErrInvalidInput)
	}
	sec, err := b.store.GetEncryptedSecret(ctx, ownerID, secretID)
	if err != nil {
		return nil, err
	}
	return b.vault.Open(ownerID, secretID, sec.Nonce, sec.Ciphertext)
}

func (b *SecretBox) Delete(ctx context.Context, ownerID domain.OwnerID, secretID domain.SecretID) error {
	if b == nil || b.store == nil {
		return fmt.Errorf("%w: secret store is not configured", domain.ErrInvalidInput)
	}
	return b.store.DeleteSecret(ctx, ownerID, secretID)
}
