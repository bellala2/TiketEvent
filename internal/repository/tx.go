package repository

import (
	"context"
	"database/sql"
	"fmt"
)

// DBTX adalah method yang dimiliki *sql.DB maupun *sql.Tx.
// Dengan interface ini, kode query yang sama bisa jalan di dalam atau di luar transaksi.
type DBTX interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txKey struct{}

type TxManager struct {
	db *sql.DB
}

func NewTxManager(db *sql.DB) *TxManager {
	return &TxManager{db: db}
}

// WithTx menjalankan fn di dalam satu transaksi.
// fn mengembalikan nil -> COMMIT. fn mengembalikan error -> ROLLBACK.
// Transaksi dititipkan lewat context, jadi semua repository yang dipanggil
// dengan ctx dari fn otomatis memakai transaksi yang sama.
func (m *TxManager) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	// Rollback setelah Commit tidak berbahaya (hanya mengembalikan ErrTxDone),
	// tapi menjamin transaksi ditutup kalau fn error atau panic.
	defer func() { _ = tx.Rollback() }()

	if err := fn(context.WithValue(ctx, txKey{}, tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// executor memilih transaksi (kalau ada di context) atau koneksi biasa.
func executor(ctx context.Context, db *sql.DB) DBTX {
	if tx, ok := ctx.Value(txKey{}).(*sql.Tx); ok {
		return tx
	}
	return db
}
