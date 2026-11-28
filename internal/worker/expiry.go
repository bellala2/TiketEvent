package worker

import (
	"context"
	"log/slog"
	"time"
)

type Expirer interface {
	ExpireBatch(ctx context.Context, limit int) (int, error)
}

type ExpiryWorker struct {
	svc       Expirer
	interval  time.Duration
	batchSize int
}

func NewExpiryWorker(svc Expirer, interval time.Duration, batchSize int) *ExpiryWorker {
	return &ExpiryWorker{svc: svc, interval: interval, batchSize: batchSize}
}

func (w *ExpiryWorker) Run(ctx context.Context) {
	slog.Info("worker expiry berjalan", "interval", w.interval.String(), "batch", w.batchSize)

	w.runOnce(ctx)

	//pengecekan interval
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done(): //server mati
			slog.Info("worker expiry berhenti")
			return
		case <-ticker.C:
			w.runOnce(ctx)
		}
	}
}

// runOnce memproses semua order kedaluwarsa, batch demi batch, sampai habis.
func (w *ExpiryWorker) runOnce(ctx context.Context) {
	batchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()

	for {
		n, err := w.svc.ExpireBatch(batchCtx, w.batchSize)
		if err != nil {
			slog.Error("worker expiry gagal", "error", err)
			return
		}
		if n > 0 {
			slog.Info("order kedaluwarsa diproses", "jumlah", n)
		}
		if n < w.batchSize || ctx.Err() != nil {
			return
		}
	}
}
