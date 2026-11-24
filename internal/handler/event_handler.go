package handler

import (
	"context"
	"net/http"

	"github.com/bellala2/TiketEvent/internal/model"
	"github.com/bellala2/TiketEvent/internal/response"
)

type eventService interface {
	Create(ctx context.Context, actorID string, req model.EventRequest) (*model.Event, error)
	List(ctx context.Context, role string, q model.EventQuery) ([]model.Event, *model.Meta, error)
	Get(ctx context.Context, role, id string) (*model.Event, error)
	Update(ctx context.Context, actorID, id string, req model.EventRequest) (*model.Event, error)
	Publish(ctx context.Context, actorID, id string) (*model.Event, error)
	Cancel(ctx context.Context, actorID, id string, req model.CancelEventRequest) (*model.CancelEventResult, error)
}

type EventHandler struct {
	svc eventService
}

func NewEventHandler(svc eventService) *EventHandler {
	return &EventHandler{svc: svc}
}

// Create menjawab POST /events (admin).
func (h *EventHandler) Create(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	var req model.EventRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}
	event, err := h.svc.Create(r.Context(), user.ID, req)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusCreated, "Event berhasil dibuat", event, nil)
}

// List menjawab GET /events (publik; admin melihat semua status).
func (h *EventHandler) List(w http.ResponseWriter, r *http.Request) {
	page, limit, err := parsePagination(r)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	qs := r.URL.Query()
	q := model.EventQuery{
		Page:      page,
		Limit:     limit,
		Search:    qs.Get("search"),
		Status:    qs.Get("status"),
		StartFrom: qs.Get("start_from"),
		StartTo:   qs.Get("start_to"),
		Sort:      qs.Get("sort"),
		Order:     qs.Get("order"),
	}

	events, meta, err := h.svc.List(r.Context(), currentRole(r), q)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Daftar event berhasil diambil", events, meta)
}

// Get menjawab GET /events/{id}.
func (h *EventHandler) Get(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	event, err := h.svc.Get(r.Context(), currentRole(r), id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Detail event berhasil diambil", event, nil)
}

// Update menjawab PUT /events/{id} (admin).
func (h *EventHandler) Update(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req model.EventRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}
	event, err := h.svc.Update(r.Context(), user.ID, id, req)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Event berhasil diperbarui", event, nil)
}

// Publish menjawab PATCH /events/{id}/publish (admin).
func (h *EventHandler) Publish(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	event, err := h.svc.Publish(r.Context(), user.ID, id)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Event berhasil diterbitkan", event, nil)
}

// Cancel menjawab PATCH /events/{id}/cancel (admin).
func (h *EventHandler) Cancel(w http.ResponseWriter, r *http.Request) {
	user, ok := requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req model.CancelEventRequest
	if err := decodeJSON(w, r, &req); err != nil {
		response.WriteError(w, err)
		return
	}
	result, err := h.svc.Cancel(r.Context(), user.ID, id, req)
	if err != nil {
		response.WriteError(w, err)
		return
	}
	response.WriteSuccess(w, http.StatusOK, "Event berhasil dibatalkan", result, nil)
}
