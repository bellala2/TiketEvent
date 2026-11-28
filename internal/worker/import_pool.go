package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/bellala2/TiketEvent/internal/model"
)

// shutdownGrace adalah waktu tambahan bagi job yang SEDANG berjalan setelah shutdown dimulai.
const shutdownGrace = 30 * time.Second

type ImportProcessor interface {
	Process(ctx context.Context, task model.ImportTask)
}

// ImportPool adalah kumpulan worker (goroutine) yang mengambil job dari antrean (channel).
type ImportPool struct {
	queue   <-chan model.ImportTask // hanya bisa MEMBACA dari channel
	proc    ImportProcessor
	workers int
}

func NewImportPool(queue <-chan model.ImportTask, proc ImportProcessor, workers int) *ImportPool {
	return &ImportPool{queue: queue, proc: proc, workers: workers}
}

// Run memblokir sampai semua worker berhenti (setelah ctx dibatalkan). Panggil di goroutine.
func (p *ImportPool) Run(ctx context.Context) {
	slog.Info("worker pool import berjalan", "workers", p.workers)

	var wg sync.WaitGroup
	for i := 1; i <= p.workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			p.work(ctx, id)
		}(i)
	}
	wg.Wait()
	slog.Info("worker pool import berhenti")
}

func (p *ImportPool) work(ctx context.Context, id int) {
	for {
		if ctx.Err() != nil { // sedang shutdown: jangan ambil job baru
			return
		}
		select {
		case <-ctx.Done():
			return
		case task := <-p.queue:
			p.run(ctx, id, task)
		}
	}
}

// run mengerjakan satu job. Context job TIDAK ikut batal saat shutdown dimulai;
// ia baru dibatalkan 30 detik SETELAH shutdown dimulai (waktu tenggang).
func (p *ImportPool) run(ctx context.Context, workerID int, task model.ImportTask) {
	slog.Info("import job dimulai", "worker", workerID, "job_id", task.JobID, "file", task.FileName)

	jobCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(shutdownGrace, cancel) })

	p.proc.Process(jobCtx, task)

	stop()
	cancel()
	slog.Info("import job selesai", "worker", workerID, "job_id", task.JobID)
}
