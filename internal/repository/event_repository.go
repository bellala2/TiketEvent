package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/bellala2/TiketEvent/internal/model"
)

const eventColumns = `id, name, COALESCE(description, ''), venue, start_at, end_at,
	price::text, quota, available, status, version, created_at, updated_at`

var eventSortColumns = map[string]string{
	"start_at":   "events.start_at",
	"price":      "events.price",
	"created_at": "events.created_at",
}

type EventRepository struct {
	db *sql.DB
}

func NewEventRepository(db *sql.DB) *EventRepository {
	return &EventRepository{db: db}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(s rowScanner) (*model.Event, error) {
	var e model.Event
	var price string
	err := s.Scan(&e.ID, &e.Name, &e.Description, &e.Venue, &e.StartAt, &e.EndAt,
		&price, &e.Quota, &e.Available, &e.Status, &e.Version, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return nil, err
	}
	e.Price = json.Number(price)
	e.StartAt = utcSecond(e.StartAt)
	e.EndAt = utcSecond(e.EndAt)
	e.CreatedAt = utcSecond(e.CreatedAt)
	e.UpdatedAt = utcSecond(e.UpdatedAt)
	return &e, nil
}

func (r *EventRepository) Create(ctx context.Context, e *model.Event, createdBy string) error {
	const query = `
		INSERT INTO events (name, description, venue, start_at, end_at, price, quota, available, status, created_by)
		VALUES ($1, NULLIF($2, ''), $3, $4, $5, $6::numeric, $7, $7, 'draft', $8)
		RETURNING ` + eventColumns

	created, err := scanEvent(executor(ctx, r.db).QueryRowContext(ctx, query,
		e.Name, e.Description, e.Venue, e.StartAt, e.EndAt, string(e.Price), e.Quota, createdBy))
	if err != nil {
		return fmt.Errorf("insert event: %w", err)
	}
	*e = *created
	return nil
}

func (r *EventRepository) GetByID(ctx context.Context, id string) (*model.Event, error) {
	return r.get(ctx, id, false)
}

func (r *EventRepository) GetByIDForUpdate(ctx context.Context, id string) (*model.Event, error) {
	return r.get(ctx, id, true)
}

func (r *EventRepository) get(ctx context.Context, id string, lock bool) (*model.Event, error) {
	query := `SELECT ` + eventColumns + ` FROM events WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	e, err := scanEvent(executor(ctx, r.db).QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get event: %w", err)
	}
	return e, nil
}

// List mengembalikan satu halaman event beserta total seluruh data yang cocok.
func (r *EventRepository) List(ctx context.Context, f model.EventFilter) ([]model.Event, int, error) {
	var conds []string
	var args []any

	// add menambah syarat WHERE. Tanda "?" diganti nomor placeholder ($1, $2, ...).
	add := func(cond string, value any) {
		args = append(args, value)
		conds = append(conds, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}

	if f.Status != "" {
		add("status = ?", f.Status)
	}
	if f.Search != "" {
		add("(name ILIKE ? OR venue ILIKE ?)", "%"+escapeLike(f.Search)+"%")
	}
	if f.StartFrom != nil {
		add("start_at >= ?", *f.StartFrom)
	}
	if f.StartTo != nil {
		add("start_at <= ?", *f.StartTo)
	}

	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	db := executor(ctx, r.db)

	var total int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM events`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count events: %w", err)
	}

	sortColumn, ok := eventSortColumns[f.Sort]
	if !ok {
		sortColumn = eventSortColumns["start_at"]
	}
	direction := "ASC"
	if f.Order == "desc" {
		direction = "DESC"
	}

	listArgs := make([]any, 0, len(args)+2)
	listArgs = append(listArgs, args...)
	listArgs = append(listArgs, f.Limit, f.Offset)

	query := `SELECT ` + eventColumns + ` FROM events` + where +
		` ORDER BY ` + sortColumn + ` ` + direction + `, events.id` +
		` LIMIT $` + strconv.Itoa(len(args)+1) +
		` OFFSET $` + strconv.Itoa(len(args)+2)

	rows, err := db.QueryContext(ctx, query, listArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list events: %w", err)
	}
	defer func() {
    _ = rows.Close()
}()

	events := []model.Event{} // bukan nil, supaya JSON-nya [] bukan null
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan event: %w", err)
		}
		events = append(events, *e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("iterate events: %w", err)
	}
	return events, total, nil
}

// Update mengubah data event. Optimistic locking: baris hanya berubah kalau
// version di database masih sama dengan expectedVersion. available ikut
// menyesuaikan selisih quota. version naik 1.
func (r *EventRepository) Update(ctx context.Context, id string, e *model.Event, expectedVersion int) (*model.Event, error) {
	const query = `
		UPDATE events SET
			name        = $2,
			description = NULLIF($3, ''),
			venue       = $4,
			start_at    = $5,
			end_at      = $6,
			price       = $7::numeric,
			quota       = $8,
			available   = available + ($8 - quota),
			version     = version + 1
		WHERE id = $1 AND version = $9
		RETURNING ` + eventColumns

	updated, err := scanEvent(executor(ctx, r.db).QueryRowContext(ctx, query,
		id, e.Name, e.Description, e.Venue, e.StartAt, e.EndAt, string(e.Price), e.Quota, expectedVersion))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrVersionConflict
		}
		return nil, fmt.Errorf("update event: %w", err)
	}
	return updated, nil
}

func (r *EventRepository) Publish(ctx context.Context, id string) (*model.Event, error) {
	const query = `
		UPDATE events SET status = 'published', version = version + 1
		WHERE id = $1
		RETURNING ` + eventColumns

	e, err := scanEvent(executor(ctx, r.db).QueryRowContext(ctx, query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("publish event: %w", err)
	}
	return e, nil
}

// Cancel menandai event cancelled dan mengembalikan tiket dari order yang ikut dibatalkan.
func (r *EventRepository) Cancel(ctx context.Context, id string, restoreTickets int) (*model.Event, error) {
	const query = `
		UPDATE events SET status = 'cancelled', available = available + $2, version = version + 1
		WHERE id = $1
		RETURNING ` + eventColumns

	e, err := scanEvent(executor(ctx, r.db).QueryRowContext(ctx, query, id, restoreTickets))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("cancel event: %w", err)
	}
	return e, nil
}
