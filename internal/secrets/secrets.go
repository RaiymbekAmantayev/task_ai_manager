// Package secrets stores integration credentials encrypted with AES-256-GCM (SECURITY_DESIGN §6).
// Values are never returned through the API.
package secrets

import (
	"context"

	"github.com/google/uuid"

	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/actor"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/crypto"
	"github.com/RaiymbekAmantayev/task_ai_manager/internal/platform/database"
)

type Store struct {
	db     *database.DB
	cipher *crypto.Cipher
}

func New(db *database.DB, c *crypto.Cipher) *Store { return &Store{db: db, cipher: c} }

func aad(ownerKind string, id uuid.UUID) []byte { return []byte(ownerKind + "|" + id.String()) }

// Put encrypts and stores a secret, returning its id.
func (s *Store) Put(ctx context.Context, ownerKind, name string, value []byte) (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, err
	}
	ct, nonce, err := s.cipher.Encrypt(value, aad(ownerKind, id))
	if err != nil {
		return uuid.Nil, err
	}
	_, err = s.db.Q(ctx).Exec(ctx, `INSERT INTO secrets (id, owner_kind, name, ciphertext, nonce, key_id, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		id, ownerKind, name, ct, nonce, s.cipher.KeyID(), actor.UserIDPtr(ctx))
	return id, err
}

// Replace re-encrypts a new value for an existing secret.
func (s *Store) Replace(ctx context.Context, id uuid.UUID, value []byte) error {
	var kind string
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT owner_kind FROM secrets WHERE id=$1`, id).Scan(&kind); err != nil {
		return database.MapError(err)
	}
	ct, nonce, err := s.cipher.Encrypt(value, aad(kind, id))
	if err != nil {
		return err
	}
	_, err = s.db.Q(ctx).Exec(ctx, `UPDATE secrets SET ciphertext=$2, nonce=$3, key_id=$4, rotated_at=now() WHERE id=$1`, id, ct, nonce, s.cipher.KeyID())
	return err
}

// Get decrypts a secret (internal use only).
func (s *Store) Get(ctx context.Context, id uuid.UUID) ([]byte, error) {
	var kind, keyID string
	var ct, nonce []byte
	if err := s.db.Q(ctx).QueryRow(ctx, `SELECT owner_kind, ciphertext, nonce, key_id FROM secrets WHERE id=$1`, id).Scan(&kind, &ct, &nonce, &keyID); err != nil {
		return nil, database.MapError(err)
	}
	return s.cipher.Decrypt(ct, nonce, aad(kind, id), keyID)
}

// Delete removes a secret.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM secrets WHERE id=$1`, id)
	return err
}
