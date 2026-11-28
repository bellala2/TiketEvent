package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

const orderColumns = `o.id, o.user_id, e.id, e.name, e.start_at, o.quantity,
	o.unit_price::text, o.total_price::text, o.status, o.expires_at,
	o.paid_at, o.cancelled_at, o.created_at, o.updated_at`

const orderFrom = ` FROM orders o JOIN events e ON e.id = o.event_id`

func nullTimePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	v := utcSecond(t.Time)
	return &v
}

func scanOrder(s rowScanner) (*model.Order, error) {
	var o model.Order
	var unit, total string
	var paidAt, cancelledAt sql.NullTime
	err := s.Scan(&o.ID, &o.UserID, &o.Event.ID, &o.Event.Name, &o.Event.StartAt, &o.Quantity,
		&unit, &total, &o.Status, &o.ExpiresAt, &paidAt, &cancelledAt, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.UnitPrice = json.Number(unit)
	o.TotalPrice = json.Number(total)
	o.Event.StartAt = utcSecond(o.Event.StartAt)
	o.ExpiresAt = utcSecond(o.ExpiresAt)
	o.CreatedAt = utcSecond(o.CreatedAt)
	o.UpdatedAt = utcSecond(o.UpdatedAt)
	o.PaidAt = nullTimePtr(paidAt)
	o.CancelledAt = nullTimePtr(cancelledAt)
	return &o, nil
}

func (r *OrderRepository) LockCustomer(ctx context.Context, userID string) error {
	var id string
	err := executor(ctx, r.db).QueryRowContext(ctx, `SELECT id FROM users WHERE id = $1 FOR UPDATE`, userID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("lock customer: %w", err)
	}
	return nil
}

func (r *OrderRepository) ActiveTickets(ctx context.Context, userID, eventID string) (int, error) {
	const query = `
		SELECT COALESCE(SUM(quantity), 0)::int FROM orders
		WHERE user_id = $1 AND event_id = $2 AND status IN ('pending', 'paid')`
	var n int
	if err := executor(ctx, r.db).QueryRowContext(ctx, query, userID, eventID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count active tickets: %w", err)
	}
	return n, nil
}

func (r *OrderRepository) Create(ctx context.Context, o *model.Order) error {
	const query = `
		WITH ins AS (
			INSERT INTO orders (user_id, event_id, quantity, unit_price, total_price, status, expires_at)
			VALUES ($1::uuid, $2::uuid, $3::int, $4::numeric, $4::numeric * $3::int, 'pending', $5::timestamptz)
			RETURNING *
		)
		SELECT ` + orderColumns + ` FROM ins o JOIN events e ON e.id = o.event_id`

	created, err := scanOrder(executor(ctx, r.db).QueryRowContext(ctx, query,
		o.UserID, o.Event.ID, o.Quantity, string(o.UnitPrice), o.ExpiresAt))
	if err != nil {
		return fmt.Errorf("insert order: %w", err)
	}
	*o = *created
	return nil
}

func (r *OrderRepository) GetByID(ctx context.Context, id string) (*model.Order, error) {
	return r.get(ctx, id, false)
}

func (r *OrderRepository) GetByIDForUpdate(ctx context.Context, id string) (*model.Order, error) {
	return r.get(ctx, id, true)
}

func (r *OrderRepository) get(ctx context.Context, id string, lock bool) (*model.Order, error) {
	query := `SELECT ` + orderColumns + orderFrom + ` WHERE o.id = $1`
	if lock {
		query += ` FOR UPDATE OF o`
	}
	o, err := scanOrder(executor(ctx, r.db).QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get order: %w", err)
	}
	return o, nil
}

func (r *OrderRepository) List(ctx context.Context, f model.OrderFilter) ([]model.Order, int, error) {
	var conds []string
	var args []any
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	if f.UserID != "" {
		add("o.user_id = ?::uuid", f.UserID)
	}
	if f.EventID != "" {
		add("o.event_id = ?::uuid", f.EventID)
	}
	if f.Status != "" {
		add("o.status = ?", f.Status)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	db := executor(ctx, r.db)

	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM orders o`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count orders: %w", err)
	}

	listArgs := make([]any, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, f.Limit, f.Offset)

	query := `SELECT ` + orderColumns + orderFrom + where +
		` ORDER BY o.created_at DESC, o.id DESC` + // terbaru lebih dulu
		` LIMIT $` + strconv.Itoa(len(args)+1) +
		` OFFSET $` + strconv.Itoa(len(args)+2)

	rows, err := db.QueryContext(ctx, query, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list orders: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	orders := []model.Order{}
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan order: %w", err)
		}
		orders = append(orders, *o)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate orders: %w", err)
	}
	return orders, total, nil
}

func (r *OrderRepository) MarkPaid(ctx context.Context, id string, at time.Time) (*model.Order, error) {
	const query = `
		WITH upd AS (
			UPDATE orders SET status = 'paid', paid_at = $2 WHERE id = $1 RETURNING *
		)
		SELECT ` + orderColumns + ` FROM upd o JOIN events e ON e.id = o.event_id`
	return r.runUpdate(ctx, query, id, at, "mark paid")
}

func (r *OrderRepository) MarkCancelled(ctx context.Context, id string, at time.Time) (*model.Order, error) {
	const query = `
		WITH upd AS (
			UPDATE orders SET status = 'cancelled', cancelled_at = $2 WHERE id = $1 RETURNING *
		)
		SELECT ` + orderColumns + ` FROM upd o JOIN events e ON e.id = o.event_id`
	return r.runUpdate(ctx, query, id, at, "mark cancelled")
}

func (r *OrderRepository) runUpdate(ctx context.Context, query, id string, at time.Time, label string) (*model.Order, error) {
	o, err := scanOrder(executor(ctx, r.db).QueryRowContext(ctx, query, id, at))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	return o, nil
}
