package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bellala2/TiketEvent/internal/model"
)

// ErrInUse berarti data tidak bisa dihapus karena masih dirujuk tabel lain
// (mis. user yang sudah punya order atau jejak audit log).
var ErrInUse = errors.New("data masih dipakai data lain")

// Method-method berikut menambah kemampuan UserRepository (struct-nya ada di user_repository.go).

// UpdateProfile mengganti name dan email. Hanya baris ber-role customer yang bisa berubah.
func (r *UserRepository) UpdateProfile(ctx context.Context, id, name, email string) (*model.User, error) {
	const query = `
		UPDATE users SET name = $2, email = $3
		WHERE id = $1 AND role = 'customer'
		RETURNING id, name, email, password_hash, role, created_at, updated_at`

	u, err := r.scanOne(r.db.QueryRowContext(ctx, query, id, name, email))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation: email sudah dipakai orang lain
			return nil, ErrDuplicateEmail
		}
		return nil, err
	}
	return u, nil
}

// UpdatePassword mengganti hash password.
func (r *UserRepository) UpdatePassword(ctx context.Context, id, passwordHash string) error {
	res, err := r.db.ExecContext(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, id, passwordHash)
	if err != nil {
		return fmt.Errorf("update password: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete menghapus akun customer. Kalau masih dirujuk tabel lain -> ErrInUse.
func (r *UserRepository) Delete(ctx context.Context, id string) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM users WHERE id = $1 AND role = 'customer'`, id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation
			return ErrInUse
		}
		return fmt.Errorf("delete user: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
