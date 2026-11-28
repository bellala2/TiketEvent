package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

func (r *OrderRepository) LockExpired(ctx context.Context, now time.Time, limit int) ([]model.Order, error) {
	const query = `SELECT ` + orderColumns + orderFrom + `
		WHERE o.status = 'pending' AND o.expires_at <= $1
		ORDER BY o.expires_at, o.id
		LIMIT $2
		FOR UPDATE OF o SKIP LOCKED`

	rows, err := executor(ctx, r.db).QueryContext(ctx, query, now, limit)
	if err != nil {
		return nil, fmt.Errorf("lock expired orders: %w", err)
	}
	defer func() {
    _ = rows.Close()
}()

	orders := []model.Order{}
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, fmt.Errorf("scan expired order: %w", err)
		}
		orders = append(orders, *o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate expired orders: %w", err)
	}
	return orders, nil
}

func (r *OrderRepository) MarkExpired(ctx context.Context, id string) (*model.Order, error) {
	const query = `
		WITH upd AS (
			UPDATE orders SET status = 'expired'
			WHERE id = $1 AND status = 'pending'
			RETURNING *
		)
		SELECT ` + orderColumns + ` FROM upd o JOIN events e ON e.id = o.event_id`

	o, err := scanOrder(executor(ctx, r.db).QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("mark expired: %w", err)
	}
	return o, nil
}
