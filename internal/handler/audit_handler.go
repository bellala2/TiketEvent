package handler

import (
	"context"
	"net/http"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
)

type auditService interface {
	List(ctx context.Context, q model.AuditQuery) ([]model.AuditLog, *model.Meta, error)
}

type AuditHandler struct {
	svc auditService
}

func NewAuditHandler(svc auditService) *AuditHandler {
	return &AuditHandler{svc: svc}
}

// List menjawab GET /audit-logs (admin).
func (h *AuditHandler) List(w http.ResponseWriter, r *http.Request) {
	page, limit, err := parsePagination(r)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	qs := r.URL.Query()
	q := model.AuditQuery{
		Page:       page,
		Limit:      limit,
		EntityType: qs.Get("entity_type"),
		EntityID:   qs.Get("entity_id"),
		ActorID:    qs.Get("actor_id"),
		Action:     qs.Get("action"),
	}

	logs, meta, err := h.svc.List(r.Context(), q)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Daftar audit log berhasil diambil", logs, meta)
}
