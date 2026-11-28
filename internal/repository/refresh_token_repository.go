package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type RefreshTokenRepository struct {
	db *sql.DB
}

func NewRefreshTokenRepository(db *sql.DB) *RefreshTokenRepository {
	return &RefreshTokenRepository{db: db}
}

func (r *RefreshTokenRepository) Create(ctx context.Context, userID, tokenHash string, expiresAt time.Time) error {
	_, err := executor(ctx, r.db).ExecContext(ctx, `
		INSERT INTO refresh_tokens (user_id, token_hash, expires_at)
		VALUES ($1::uuid, $2, $3)`, userID, tokenHash, expiresAt)
	if err != nil {
		return fmt.Errorf("insert refresh token: %w", err)
	}
	return nil
}

// Consume mencabut token SECARA ATOMIK (satu UPDATE) dan mengembalikan user_id-nya.
// Token yang sudah dicabut, kedaluwarsa, atau tidak ada -> ErrNotFound.
func (r *RefreshTokenRepository) Consume(ctx context.Context, tokenHash string, now time.Time) (string, error) {
	var userID string
	err := executor(ctx, r.db).QueryRowContext(ctx, `
		UPDATE refresh_tokens SET revoked_at = $2
		WHERE token_hash = $1 AND revoked_at IS NULL AND expires_at > $2
		RETURNING user_id`, tokenHash, now).Scan(&userID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("consume refresh token: %w", err)
	}
	return userID, nil
}
