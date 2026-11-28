package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/bellala2/TiketEvent/internal/model"
)

type IdempotencyRepository struct {
	db *sql.DB
}

func NewIdempotencyRepository(db *sql.DB) *IdempotencyRepository {
	return &IdempotencyRepository{db: db}
}

func (r *IdempotencyRepository) Claim(ctx context.Context, userID, key, requestHash string) (bool, error) {
	res, err := executor(ctx, r.db).ExecContext(ctx, `
		INSERT INTO idempotency_keys (user_id, key, request_hash)
		VALUES ($1::uuid, $2, $3)
		ON CONFLICT (user_id, key) DO NOTHING`, userID, key, requestHash)
	if err != nil {
		return false, fmt.Errorf("claim idempotency key: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("rows affected: %w", err)
	}
	return n == 1, nil
}

func (r *IdempotencyRepository) Get(ctx context.Context, userID, key string) (*model.IdempotencyRecord, error) {
	var rec model.IdempotencyRecord
	var status sql.NullInt32
	var body []byte
	err := executor(ctx, r.db).QueryRowContext(ctx, `
		SELECT request_hash, response_status, response_body
		FROM idempotency_keys WHERE user_id = $1::uuid AND key = $2`, userID, key).
		Scan(&rec.RequestHash, &status, &body)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get idempotency key: %w", err)
	}
	if status.Valid {
		v := int(status.Int32)
		rec.ResponseStatus = &v
	}
	rec.ResponseBody = body
	return &rec, nil
}

func (r *IdempotencyRepository) Complete(ctx context.Context, userID, key string, status int, body any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("encode idempotency response: %w", err)
	}
	_, err = executor(ctx, r.db).ExecContext(ctx, `
		UPDATE idempotency_keys SET response_status = $3, response_body = $4::jsonb
		WHERE user_id = $1::uuid AND key = $2`, userID, key, status, string(b))
	if err != nil {
		return fmt.Errorf("complete idempotency key: %w", err)
	}
	return nil
}

func (r *IdempotencyRepository) Release(ctx context.Context, userID, key string) error {
	_, err := executor(ctx, r.db).ExecContext(ctx, `
		DELETE FROM idempotency_keys
		WHERE user_id = $1::uuid AND key = $2 AND response_status IS NULL`, userID, key)
	if err != nil {
		return fmt.Errorf("release idempotency key: %w", err)
	}
	return nil
}
