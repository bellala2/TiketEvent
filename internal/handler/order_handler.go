package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
	"github.com/bellala2/TiketEvent/internal/service"
)

type orderService interface {
	Create(ctx context.Context, userID, key string, req model.CreateOrderRequest) (*model.Order, bool, error)
	List(ctx context.Context, userID, role string, q model.OrderQuery) ([]model.Order, *model.Meta, error)
	Get(ctx context.Context, userID, role, id string) (*model.Order, error)
	Pay(ctx context.Context, userID, id string) (*model.Order, error)
	Cancel(ctx context.Context, userID, id string) (*model.Order, error)
}

type OrderHandler struct {
	svc orderService
}

func NewOrderHandler(svc orderService) *OrderHandler {
	return &OrderHandler{svc: svc}
}

// Create menjawab POST /orders (customer). Header Idempotency-Key WAJIB.
func (h *OrderHandler) Create(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}

	key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if key == "" || len(key) > 100 {
		response.WriteError(w, service.NewValidationError("Validasi gagal",
			model.FieldError{Field: "Idempotency-Key", Message: "wajib diisi, maksimal 100 karakter"}))
		return
	}

	var req model.CreateOrderRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}

	order, replayed, err := h.svc.Create(r.Context(), user.ID, key, req)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotent-Replayed", "true") // harus sebelum WriteHeader
	}
	response.WriteSuccess(w, http.StatusCreated, "Order berhasil dibuat, selesaikan pembayaran sebelum batas waktu", order, nil)
}

// List menjawab GET /orders (customer: miliknya, admin: semua).
func (h *OrderHandler) List(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	page, limit, err := parsePagination(r)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	qs := r.URL.Query()
	q := model.OrderQuery{
		Page:    page,
		Limit:   limit,
		Status:  qs.Get("status"),
		EventID: qs.Get("event_id"),
		UserID:  qs.Get("user_id"),
	}
	orders, meta, err := h.svc.List(r.Context(), user.ID, user.Role, q)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Daftar order berhasil diambil", orders, meta)
}

// Get menjawab GET /orders/{id}.
func (h *OrderHandler) Get(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	order, err := h.svc.Get(r.Context(), user.ID, user.Role, id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Detail order berhasil diambil", order, nil)
}

// Pay menjawab POST /orders/{id}/pay (customer).
func (h *OrderHandler) Pay(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	order, err := h.svc.Pay(r.Context(), user.ID, id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Pembayaran berhasil", order, nil)
}

// Cancel menjawab POST /orders/{id}/cancel (customer).
func (h *OrderHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	order, err := h.svc.Cancel(r.Context(), user.ID, id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Order berhasil dibatalkan", order, nil)
}
