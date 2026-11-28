package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Method tambahan untuk EventRepository: mengurangi dan mengembalikan stok tiket.

var ErrEventStarted = errors.New("event sudah dimulai")

// InsufficientQuotaError membawa jumlah tiket yang masih tersedia untuk pesan error.
type InsufficientQuotaError struct {
	Available int
}

func (e *InsufficientQuotaError) Error() string {
	return fmt.Sprintf("kuota tidak mencukupi, tersedia %d", e.Available)
}

type Reservation struct {
	EventID   string
	Name      string
	StartAt   time.Time
	UnitPrice string
}

// ReserveTickets mengurangi available SECARA ATOMIK dalam satu perintah UPDATE.
// Syarat (published, belum mulai, stok cukup) dicek di klausa WHERE pada saat yang sama
// dengan pengurangannya, jadi dua request bersamaan tidak mungkin sama-sama lolos
// untuk tiket terakhir: PostgreSQL mengunci baris dan request kedua menilai ulang syaratnya.
func (r *EventRepository) ReserveTickets(ctx context.Context, eventID string, qty int, now time.Time) (*Reservation, error) {
	const query = `
		UPDATE events SET available = available - $2
		WHERE id = $1
		  AND status = 'published'
		  AND start_at > $3
		  AND available >= $2
		RETURNING id, name, start_at, price::text`

	db := executor(ctx, r.db)

	var res Reservation
	err := db.QueryRowContext(ctx, query, eventID, qty, now).
		Scan(&res.EventID, &res.Name, &res.StartAt, &res.UnitPrice)
	if err == nil {
		res.StartAt = utcSecond(res.StartAt)
		return &res, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("reserve tickets: %w", err)
	}

	// Tidak ada baris yang berubah: cari tahu KENAPA supaya pesan errornya tepat.
	var status string
	var startAt time.Time
	var available int
	err = db.QueryRowContext(ctx, `SELECT status, start_at, available FROM events WHERE id = $1`, eventID).
		Scan(&status, &startAt, &available)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil, ErrNotFound
	case err != nil:
		return nil, fmt.Errorf("check event: %w", err)
	case status != "published":
		return nil, ErrNotFound // draft/cancelled dianggap tidak ada
	case !startAt.After(now):
		return nil, ErrEventStarted
	default:
		return nil, &InsufficientQuotaError{Available: available}
	}
}

// ReleaseTickets mengembalikan tiket ke available (dipanggil saat order dibatalkan).
func (r *EventRepository) ReleaseTickets(ctx context.Context, eventID string, qty int) error {
	res, err := executor(ctx, r.db).ExecContext(ctx,
		`UPDATE events SET available = available + $2 WHERE id = $1`, eventID, qty)
	if err != nil {
		return fmt.Errorf("release tickets: %w", err)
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
