package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

const importJobColumns = `id, file_name, status, total_rows, success_rows, failed_rows, errors, created_at, started_at, finished_at`

type ImportJobRepository struct {
	db *sql.DB
}

func NewImportJobRepository(db *sql.DB) *ImportJobRepository {
	return &ImportJobRepository{db: db}
}

func scanImportJob(s rowScanner) (*model.ImportJob, error) {
	var j model.ImportJob
	var errsRaw []byte
	var startedAt, finishedAt sql.NullTime
	if err := s.Scan(&j.ID, &j.FileName, &j.Status, &j.TotalRows, &j.SuccessRows, &j.FailedRows,
		&errsRaw, &j.CreatedAt, &startedAt, &finishedAt); err != nil {
		return nil, err
	}
	if len(errsRaw) > 0 {
		if err := json.Unmarshal(errsRaw, &j.Errors); err != nil {
			return nil, fmt.Errorf("decode import errors: %w", err)
		}
	}
	if j.Errors == nil {
		j.Errors = []model.ImportRowError{} // harus [] bukan null
	}
	j.CreatedAt = utcSecond(j.CreatedAt)
	j.StartedAt = nullTimePtr(startedAt)
	j.FinishedAt = nullTimePtr(finishedAt)
	return &j, nil
}

func encodeImportErrors(errs []model.ImportRowError) (string, error) {
	if len(errs) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(errs)
	if err != nil {
		return "", fmt.Errorf("encode import errors: %w", err)
	}
	return string(b), nil
}

// Create membuat job baru. Status awal queued dan hitungan 0 berasal dari default tabel.
func (r *ImportJobRepository) Create(ctx context.Context, fileName, createdBy string) (*model.ImportJob, error) {
	const query = `INSERT INTO import_jobs (file_name, created_by) VALUES ($1, $2) RETURNING ` + importJobColumns
	j, err := scanImportJob(executor(ctx, r.db).QueryRowContext(ctx, query, fileName, createdBy))
	if err != nil {
		return nil, fmt.Errorf("insert import job: %w", err)
	}
	return j, nil
}

func (r *ImportJobRepository) Get(ctx context.Context, id string) (*model.ImportJob, error) {
	j, err := scanImportJob(executor(ctx, r.db).QueryRowContext(ctx,
		`SELECT `+importJobColumns+` FROM import_jobs WHERE id = $1`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get import job: %w", err)
	}
	return j, nil
}

func (r *ImportJobRepository) MarkProcessing(ctx context.Context, id string, at time.Time) error {
	_, err := executor(ctx, r.db).ExecContext(ctx,
		`UPDATE import_jobs SET status = 'processing', started_at = $2 WHERE id = $1`, id, at)
	if err != nil {
		return fmt.Errorf("mark processing: %w", err)
	}
	return nil
}

// UpdateProgress memperbarui hitungan selama proses, supaya GET /import-jobs/{id} bisa melihat kemajuan.
func (r *ImportJobRepository) UpdateProgress(ctx context.Context, id string, total, success, failed int, errs []model.ImportRowError) error {
	encoded, err := encodeImportErrors(errs)
	if err != nil {
		return err
	}
	_, err = executor(ctx, r.db).ExecContext(ctx, `
		UPDATE import_jobs
		SET total_rows = $2, success_rows = $3, failed_rows = $4, errors = $5::jsonb
		WHERE id = $1`, id, total, success, failed, encoded)
	if err != nil {
		return fmt.Errorf("update import progress: %w", err)
	}
	return nil
}

// Finish menutup job (completed atau failed) dan mengisi finished_at.
func (r *ImportJobRepository) Finish(ctx context.Context, id, status string, total, success, failed int, errs []model.ImportRowError, at time.Time) error {
	encoded, err := encodeImportErrors(errs)
	if err != nil {
		return err
	}
	_, err = executor(ctx, r.db).ExecContext(ctx, `
		UPDATE import_jobs
		SET status = $2, total_rows = $3, success_rows = $4, failed_rows = $5, errors = $6::jsonb, finished_at = $7
		WHERE id = $1`, id, status, total, success, failed, encoded, at)
	if err != nil {
		return fmt.Errorf("finish import job: %w", err)
	}
	return nil
}

// FailUnfinished menandai SEMUA job yang masih queued/processing sebagai failed.
// Dipanggil saat aplikasi start: antrean ada di memori, jadi job yang tersisa tidak akan pernah dikerjakan.
func (r *ImportJobRepository) FailUnfinished(ctx context.Context, message string, at time.Time) (int, error) {
	encoded, err := encodeImportErrors([]model.ImportRowError{{Row: 0, Field: "file", Message: message}})
	if err != nil {
		return 0, err
	}
	res, err := executor(ctx, r.db).ExecContext(ctx, `
		UPDATE import_jobs SET status = 'failed', errors = $1::jsonb, finished_at = $2
		WHERE status IN ('queued', 'processing')`, encoded, at)
	if err != nil {
		return 0, fmt.Errorf("fail unfinished import jobs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	return int(n), nil
}

// Delete dipakai untuk membatalkan job yang gagal masuk antrean (antrean penuh).
func (r *ImportJobRepository) Delete(ctx context.Context, id string) error {
	_, err := executor(ctx, r.db).ExecContext(ctx, `DELETE FROM import_jobs WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete import job: %w", err)
	}
	return nil
}
