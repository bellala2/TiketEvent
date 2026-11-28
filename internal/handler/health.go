package handler

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
)

// QueueStatter dipenuhi ImportService: jumlah job yang menunggu dan kapasitas antrean.
type QueueStatter interface {
	QueueStats() (waiting, capacity int)
}

type HealthHandler struct {
	db    *sql.DB
	queue QueueStatter
}

func NewHealthHandler(db *sql.DB, queue QueueStatter) *HealthHandler {
	return &HealthHandler{db: db, queue: queue}
}

// Check menjawab GET /health.
func (h *HealthHandler) Check(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	if err := h.db.PingContext(ctx); err != nil {
		response.WriteError(w, service.NewError(service.CodeServiceUnavailable, "Database tidak dapat dihubungi"))
		return
	}

	waiting, capacity := h.queue.QueueStats()
	response.WriteSuccess(w, http.StatusOK, "Service sehat", map[string]any{
		"status":       "up",
		"database":     "up",
		"import_queue": map[string]int{"waiting": waiting, "capacity": capacity},
	}, nil)
}
