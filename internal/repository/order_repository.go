package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type OrderRepository struct {
	db *sql.DB
}

func NewOrderRepository(db *sql.DB) *OrderRepository {
	return &OrderRepository{db: db}
}

// CancelByEvent membatalkan semua order pending dan paid milik satu event
// dalam SATU query, sekaligus menulis audit log tiap order.
// Mengembalikan jumlah order yang dibatalkan dan total tiketnya.
// (Method order lain ditambahkan di Hari 3.)
func (r *OrderRepository) CancelByEvent(ctx context.Context, eventID, actorID string, at time.Time) (int, int, error) {
	const query = `
		WITH target AS (
			-- 1) pilih sekaligus kunci order yang masih aktif
			SELECT * FROM orders
			WHERE event_id = $1 AND status IN ('pending', 'paid')
			FOR UPDATE
		), cancelled AS (
			-- 2) ubah statusnya menjadi cancelled
			UPDATE orders o
			SET status = 'cancelled', cancelled_at = $2
			FROM target t
			WHERE o.id = t.id
			RETURNING o.id, o.quantity, to_jsonb(o) AS after_json
		), logged AS (
			-- 3) catat audit log: before = kondisi lama, after = kondisi baru
			INSERT INTO audit_logs (actor_id, actor_type, entity_type, entity_id, action, before, after)
			SELECT $3::uuid, 'user', 'order', c.id, 'cancel', to_jsonb(t), c.after_json
			FROM cancelled c
			JOIN target t ON t.id = c.id
			RETURNING id
		)
		SELECT COUNT(*)::int, COALESCE(SUM(quantity), 0)::int FROM cancelled`

	var orders, tickets int
	err := executor(ctx, r.db).QueryRowContext(ctx, query, eventID, at, actorID).Scan(&orders, &tickets)
	if err != nil {
		return 0, 0, fmt.Errorf("cancel orders by event: %w", err)
	}
	return orders, tickets, nil
}
