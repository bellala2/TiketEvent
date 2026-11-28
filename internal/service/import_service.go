package service

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bellala2/TiketEvent/internal/clock"
	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/repository"
)

const (
	maxImportBytes = 5 << 20 // 5 MB
	maxImportRows  = 1000    // baris data (di luar header)
	progressEvery  = 20      // simpan kemajuan ke database tiap 20 baris
)

var utf8BOM = []byte("\xef\xbb\xbf") // Excel sering menambahkan ini di awal file CSV

type ImportJobRepository interface {
	Create(ctx context.Context, fileName, createdBy string) (*model.ImportJob, error)
	Get(ctx context.Context, id string) (*model.ImportJob, error)
	MarkProcessing(ctx context.Context, id string, at time.Time) error
	UpdateProgress(ctx context.Context, id string, total, success, failed int, errs []model.ImportRowError) error
	Finish(ctx context.Context, id, status string, total, success, failed int, errs []model.ImportRowError, at time.Time) error
	FailUnfinished(ctx context.Context, message string, at time.Time) (int, error)
	Delete(ctx context.Context, id string) error
}

// EventCreator dipenuhi EventService: tiap baris CSV dibuat lewat aturan yang SAMA
// dengan POST /events (validasi, status draft, audit log dalam satu transaksi).
type EventCreator interface {
	Create(ctx context.Context, actorID string, req model.EventRequest) (*model.Event, error)
}

type ImportService struct {
	jobs   ImportJobRepository
	events EventCreator
	queue  chan model.ImportTask // antrean berkapasitas terbatas
	clock  clock.Clock
}

func NewImportService(jobs ImportJobRepository, events EventCreator, queue chan model.ImportTask, clk clock.Clock) *ImportService {
	return &ImportService{jobs: jobs, events: events, queue: queue, clock: clk}
}

// QueueStats dipakai GET /health.
func (s *ImportService) QueueStats() (waiting, capacity int) {
	return len(s.queue), cap(s.queue)
}

func validateImportFile(fileName string, data []byte) error {
	msg := ""
	switch {
	case strings.ToLower(filepath.Ext(fileName)) != ".csv":
		msg = "harus berupa file .csv"
	case len(bytes.TrimSpace(data)) == 0:
		msg = "file tidak boleh kosong"
	case len(data) > maxImportBytes:
		msg = "ukuran maksimal 5 MB"
	case countDataRows(data) > maxImportRows:
		msg = "maksimal 1000 baris data"
	}
	if msg != "" {
		return NewValidationError("Validasi gagal", model.FieldError{Field: "file", Message: msg})
	}
	return nil
}

// countDataRows menghitung baris data (tanpa header). Berhenti begitu sudah melewati batas.
func countDataRows(data []byte) int {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, utf8BOM)))
	r.FieldsPerRecord = -1
	n := 0
	for {
		if _, err := r.Read(); err == io.EOF {
			break
		}
		n++ // baris yang rusak tetap dihitung
		if n > maxImportRows+1 {
			break
		}
	}
	if n == 0 {
		return 0
	}
	return n - 1
}

// Submit memvalidasi file, mencatat job (queued), dan memasukkannya ke antrean.
// Antrean penuh -> 503 (job yang tadi dicatat dihapus lagi).
func (s *ImportService) Submit(ctx context.Context, userID, fileName string, data []byte) (*model.ImportAccepted, error) {
	if err := validateImportFile(fileName, data); err != nil {
		return nil, err
	}
	if utf8.RuneCountInString(fileName) > 255 {
		fileName = string([]rune(fileName)[:255])
	}

	job, err := s.jobs.Create(ctx, fileName, userID)
	if err != nil {
		return nil, err
	}

	select {
	case s.queue <- model.ImportTask{JobID: job.ID, UserID: userID, FileName: fileName, Data: data}:
		return &model.ImportAccepted{JobID: job.ID, Status: model.ImportStatusQueued}, nil
	default: // channel penuh: jangan menunggu, langsung tolak
		_ = s.jobs.Delete(context.WithoutCancel(ctx), job.ID)
		return nil, NewError(CodeServiceUnavailable, "Antrean import penuh, coba lagi nanti")
	}
}

func (s *ImportService) Get(ctx context.Context, id string) (*model.ImportJob, error) {
	job, err := s.jobs.Get(ctx, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, NewError(CodeNotFound, "Import job tidak ditemukan")
		}
		return nil, err
	}
	return job, nil
}

// FailUnfinished dipanggil saat aplikasi start.
func (s *ImportService) FailUnfinished(ctx context.Context) (int, error) {
	return s.jobs.FailUnfinished(ctx, "dihentikan karena aplikasi restart", s.clock.Now())
}

// finish menulis hasil akhir memakai context terpisah, supaya tetap tersimpan
// walaupun ctx pekerjaan sudah dibatalkan (batas waktu shutdown habis).
func (s *ImportService) finish(ctx context.Context, jobID, status string, total, success, failed int, errs []model.ImportRowError) {
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.jobs.Finish(wctx, jobID, status, total, success, failed, errs, s.clock.Now()); err != nil {
		slog.Error("gagal menyimpan hasil import", "job_id", jobID, "error", err)
	}
}

func validHeader(header []string) bool {
	if len(header) != len(model.ImportColumns) {
		return false
	}
	for i, col := range model.ImportColumns {
		if strings.ToLower(strings.TrimSpace(header[i])) != col {
			return false
		}
	}
	return true
}

// Process mengerjakan SATU job. Dipanggil oleh worker pool.
// Baris yang tidak valid dicatat lalu dilewati; baris lain tetap diproses (bukan all-or-nothing).
func (s *ImportService) Process(ctx context.Context, task model.ImportTask) {
	if err := s.jobs.MarkProcessing(ctx, task.JobID, s.clock.Now()); err != nil {
		slog.Error("gagal memulai import job", "job_id", task.JobID, "error", err)
		return
	}

	reader := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(task.Data, utf8BOM)))
	reader.FieldsPerRecord = -1 // jumlah kolom diperiksa sendiri per baris
	reader.TrimLeadingSpace = true

	header, err := reader.Read()
	if err != nil || !validHeader(header) {
		s.finish(ctx, task.JobID, model.ImportStatusFailed, 0, 0, 0, []model.ImportRowError{{
			Row: 0, Field: "file", Message: "header CSV harus: " + strings.Join(model.ImportColumns, ","),
		}})
		return
	}

	total, success, failed := 0, 0, 0
	errs := []model.ImportRowError{}

	for {
		record, readErr := reader.Read()
		if readErr == io.EOF {
			break
		}
		if ctx.Err() != nil { // waktu tenggang shutdown habis
			errs = append(errs, model.ImportRowError{Row: 0, Field: "file", Message: "dihentikan karena aplikasi dimatikan"})
			s.finish(ctx, task.JobID, model.ImportStatusFailed, total, success, failed, errs)
			return
		}

		total++
		if readErr != nil { // baris CSV rusak, mis. tanda kutip tidak berpasangan
			failed++
			errs = append(errs, model.ImportRowError{Row: total, Field: "row", Message: "format CSV tidak valid"})
		} else if rowErrs := s.importRow(ctx, task.UserID, total, record); len(rowErrs) > 0 {
			failed++
			errs = append(errs, rowErrs...)
		} else {
			success++
		}

		if total%progressEvery == 0 {
			if err := s.jobs.UpdateProgress(ctx, task.JobID, total, success, failed, errs); err != nil {
				slog.Error("gagal menyimpan kemajuan import", "job_id", task.JobID, "error", err)
			}
		}
	}

	s.finish(ctx, task.JobID, model.ImportStatusCompleted, total, success, failed, errs)
}

// importRow membuat satu event draft dari satu baris. Mengembalikan daftar kesalahan (kosong = sukses).
func (s *ImportService) importRow(ctx context.Context, actorID string, row int, record []string) []model.ImportRowError {
	want := len(model.ImportColumns)
	if len(record) != want {
		return []model.ImportRowError{{Row: row, Field: "row",
			Message: fmt.Sprintf("jumlah kolom harus %d (ditemukan %d)", want, len(record))}}
	}

	quota, err := strconv.Atoi(strings.TrimSpace(record[6]))
	if err != nil {
		quota = 0 // akan ditolak validasi: quota harus 1-10000
	}

	_, err = s.events.Create(ctx, actorID, model.EventRequest{
		Name:        record[0],
		Description: record[1],
		Venue:       record[2],
		StartAt:     strings.TrimSpace(record[3]),
		EndAt:       strings.TrimSpace(record[4]),
		Price:       json.Number(strings.TrimSpace(record[5])),
		Quota:       quota,
	})
	if err == nil {
		return nil
	}

	var appErr *AppError
	if errors.As(err, &appErr) && len(appErr.Details) > 0 {
		out := make([]model.ImportRowError, 0, len(appErr.Details))
		for _, d := range appErr.Details {
			out = append(out, model.ImportRowError{Row: row, Field: d.Field, Message: d.Message})
		}
		return out
	}

	slog.Error("gagal menyimpan baris import", "row", row, "error", err) // detail teknis hanya di log
	return []model.ImportRowError{{Row: row, Field: "row", Message: "gagal menyimpan data"}}
}
